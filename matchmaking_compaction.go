package task

import (
	"container/heap"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
)

// errNotImplemented is retained for compatibility with the original scaffold.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the matchmaking compaction queue.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrTicketExists    = errors.New("ticket or player already queued")
	ErrTicketMissing   = errors.New("ticket not found")
	ErrTicketLimit     = errors.New("ticket limit reached")
	ErrBucketLimit     = errors.New("rating bucket limit reached")
	ErrNoCandidate     = errors.New("no candidate available")
	ErrTicketState     = errors.New("ticket is not in a usable state")
	ErrMatchMissing    = errors.New("match not found")
	ErrCycleBackwards  = errors.New("cycle does not move forward")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Ticket states kept by the queue.
const (
	TicketWaiting   = "waiting"
	TicketReserved  = "reserved"
	TicketMatched   = "matched"
	TicketCancelled = "cancelled"
	TicketReclaimed = "reclaimed"
)

// Match states kept by the queue.
const (
	MatchReserved = "reserved"
	MatchSettled  = "settled"
	MatchAborted  = "aborted"
)

const (
	maxBoundedCandidates = 32
	snapshotMagic        = "gsb/batch67-go-game-matchmaking-compaction"
	snapshotVersion      = 1
)

// MatchQueueConfig bounds one queue.
type MatchQueueConfig struct {
	MaxTickets    int
	MaxBuckets    int
	BucketWidth   int
	MatchBudget   int
	ReclaimBudget int
	TicketTTL     int
}

// TicketRequest asks to enqueue one ticket.
type TicketRequest struct {
	TicketID string
	PlayerID string
	Rating   int
}

// Ticket is the handle of one queued ticket. Sequence is the acceptance
// order inside the queue; every accepted enqueue advances it.
type Ticket struct {
	TicketID string
	PlayerID string
	Rating   int
	Bucket   int
	Sequence uint64
	Enqueued uint64
	Expires  uint64
	State    string
}

// BucketView reports the live counts of one rating bucket.
type BucketView struct {
	Bucket     int
	Waiting    int // tickets waiting in the bucket
	Reserved   int // tickets held by a reserved match
	Generation uint64
}

// MatchPair is the disposition of one pairing attempt.
type MatchPair struct {
	MatchID    string
	Bucket     int
	State      string
	First      Ticket
	Second     Ticket
	Generation uint64
}

// ReclaimReport is the outcome of one bounded reclaim pass.
type ReclaimReport struct {
	Cycle      uint64
	Examined   int // candidates inspected in this pass
	Reclaimed  int // expired tickets moved to the terminal state
	Retained   int // inspected tickets that stayed live
	BudgetLeft int // candidates the pass was allowed to inspect but did not
	Generation uint64
}

// CompactionReport is the outcome of one bucket index compaction pass.
type CompactionReport struct {
	BucketsBefore int
	BucketsAfter  int
	TicketsMoved  int // live tickets carried through the pass
	Reclaimed     int // terminal ticket entries dropped from the index
	Generation    uint64
}

// MatchQueueStats counts the activity of one queue.
type MatchQueueStats struct {
	Tickets    int // active tickets, waiting plus reserved
	Waiting    int
	Reserved   int
	Enqueued   int64 // accepted tickets over the queue lifetime
	Matches    int64 // issued matches, including aborted ones
	Confirmed  int64 // settled matches
	Matched    int64 // tickets settled by confirmed matches
	Cancelled  int64
	Reclaimed  int64
	Aborted    int64 // aborted matches
	Examined   int   // candidates inspected by the last match or reclaim pass
	Rejected   int64
	Generation uint64
}

// queuedTicket is one ticket plus its order and linked-list bookkeeping.
type queuedTicket struct {
	ticket    Ticket
	order     uint64
	closed    bool
	heapIndex int
	prev      *queuedTicket
	next      *queuedTicket
}

// matchBucket holds the current waiting order of one rating bucket.
type matchBucket struct {
	id       int
	head     *queuedTicket
	tail     *queuedTicket
	waiting  int
	reserved int
}

// matchRecord is one issued pairing and its two ticket identifiers.
type matchRecord struct {
	pair     MatchPair
	firstID  string
	secondID string
	closed   bool
}

// expiryHeap orders waiting tickets by their absolute expiry cycle.
type expiryHeap []*queuedTicket

func (h expiryHeap) Len() int { return len(h) }

func (h expiryHeap) Less(left, right int) bool {
	a := h[left]
	b := h[right]
	if a.ticket.Expires != b.ticket.Expires {
		return a.ticket.Expires < b.ticket.Expires
	}
	if a.order != b.order {
		return a.order < b.order
	}
	return a.ticket.TicketID < b.ticket.TicketID
}

func (h expiryHeap) Swap(left, right int) {
	h[left], h[right] = h[right], h[left]
	h[left].heapIndex = left
	h[right].heapIndex = right
}

func (h *expiryHeap) Push(value any) {
	ticket := value.(*queuedTicket)
	ticket.heapIndex = len(*h)
	*h = append(*h, ticket)
}

func (h *expiryHeap) Pop() any {
	old := *h
	length := len(old)
	ticket := old[length-1]
	old[length-1] = nil
	ticket.heapIndex = -1
	*h = old[:length-1]
	return ticket
}

// MatchmakingCompactionQueue arbitrates ticket order, rating buckets, pairing
// and the reclaim and compaction passes that keep the index small.
type MatchmakingCompactionQueue struct {
	cfg MatchQueueConfig

	mu          sync.Mutex
	generation  uint64
	sequence    uint64
	orderSeq    uint64
	cycle       uint64
	nextMatch   uint64
	liveTickets int

	tickets  map[string]*queuedTicket
	byPlayer map[string]string
	buckets  map[int]*matchBucket
	matches  map[string]*matchRecord
	expiry   expiryHeap
	stats    MatchQueueStats
}

// NewMatchmakingCompactionQueue builds a usable, empty queue with the given
// bounds. The queue starts at generation 1 and sequence 0.
func NewMatchmakingCompactionQueue(cfg MatchQueueConfig) *MatchmakingCompactionQueue {
	return &MatchmakingCompactionQueue{
		cfg:        cfg,
		generation: 1,
		tickets:    make(map[string]*queuedTicket),
		byPlayer:   make(map[string]string),
		buckets:    make(map[int]*matchBucket),
		matches:    make(map[string]*matchRecord),
		expiry:     make(expiryHeap, 0),
		stats:      MatchQueueStats{Generation: 1},
	}
}

// Config returns the bounds the queue was built with.
func (q *MatchmakingCompactionQueue) Config() MatchQueueConfig {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.cfg
}

// Configure replaces the bounds without touching the live tickets.
func (q *MatchmakingCompactionQueue) Configure(cfg MatchQueueConfig) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !validConfig(cfg) {
		return q.reject(ErrInvalidArgument)
	}
	q.cfg = cfg
	q.reviseLocked()
	return nil
}

// Cycle reports the current queue cycle.
func (q *MatchmakingCompactionQueue) Cycle() uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.cycle
}

// AdvanceTo moves the queue to a cycle that is not earlier than the current
// one.
func (q *MatchmakingCompactionQueue) AdvanceTo(cycle uint64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if cycle < q.cycle {
		return q.reject(ErrCycleBackwards)
	}
	q.cycle = cycle
	q.reviseLocked()
	return nil
}

// Enqueue appends one ticket to its rating bucket. A player may hold only one
// active ticket at a time. An accepted enqueue advances the queue sequence
// and the book revision.
func (q *MatchmakingCompactionQueue) Enqueue(req TicketRequest) (Ticket, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if req.TicketID == "" || req.PlayerID == "" {
		return Ticket{}, q.reject(ErrInvalidArgument)
	}
	bucketID, err := q.bucketForRatingLocked(req.Rating)
	if err != nil {
		return Ticket{}, q.reject(err)
	}
	if _, exists := q.tickets[req.TicketID]; exists {
		return Ticket{}, q.reject(ErrTicketExists)
	}
	if _, exists := q.byPlayer[req.PlayerID]; exists {
		return Ticket{}, q.reject(ErrTicketExists)
	}
	if q.liveTickets >= q.cfg.MaxTickets {
		return Ticket{}, q.reject(ErrTicketLimit)
	}

	q.sequence++
	q.orderSeq++
	ticket := Ticket{
		TicketID: req.TicketID,
		PlayerID: req.PlayerID,
		Rating:   req.Rating,
		Bucket:   bucketID,
		Sequence: q.sequence,
		Enqueued: q.cycle,
		Expires:  addTTL(q.cycle, q.cfg.TicketTTL),
		State:    TicketWaiting,
	}
	node := &queuedTicket{ticket: ticket, order: q.orderSeq, heapIndex: -1}
	q.tickets[req.TicketID] = node
	q.byPlayer[req.PlayerID] = req.TicketID

	bucket := q.buckets[bucketID]
	if bucket == nil {
		bucket = &matchBucket{id: bucketID}
		q.buckets[bucketID] = bucket
	}
	bucket.appendWaiting(node)
	q.pushExpiryLocked(node)

	q.liveTickets++
	q.stats.Tickets = q.liveTickets
	q.stats.Waiting++
	q.stats.Enqueued++
	q.reviseLocked()
	return node.ticket, nil
}

// Cancel removes one waiting ticket from its bucket.
func (q *MatchmakingCompactionQueue) Cancel(ticketID string) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	if ticketID == "" {
		return q.reject(ErrInvalidArgument)
	}
	node, exists := q.tickets[ticketID]
	if !exists {
		return q.reject(ErrTicketMissing)
	}
	switch node.ticket.State {
	case TicketWaiting:
	case TicketReserved:
		return q.reject(ErrTicketState)
	default:
		return q.reject(ErrTicketMissing)
	}

	bucket := q.buckets[node.ticket.Bucket]
	if bucket != nil {
		bucket.unlinkWaiting(node)
	}
	q.removeExpiryLocked(node)

	node.ticket.State = TicketCancelled
	node.closed = true
	delete(q.byPlayer, node.ticket.PlayerID)
	q.liveTickets--
	q.stats.Tickets = q.liveTickets
	q.stats.Waiting--
	q.stats.Cancelled++
	q.reviseLocked()
	return nil
}

// Renew extends the expiry of one waiting ticket to the given cycle plus the
// configured time to live.
func (q *MatchmakingCompactionQueue) Renew(ticketID string, cycle uint64) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	if ticketID == "" {
		return q.reject(ErrInvalidArgument)
	}
	node, exists := q.tickets[ticketID]
	if !exists {
		return q.reject(ErrTicketMissing)
	}
	if node.ticket.State != TicketWaiting {
		return q.reject(ErrTicketState)
	}
	if cycle < q.cycle {
		return q.reject(ErrCycleBackwards)
	}

	node.ticket.Expires = addTTL(cycle, q.cfg.TicketTTL)
	if node.heapIndex < 0 {
		q.pushExpiryLocked(node)
	} else {
		heap.Fix(&q.expiry, node.heapIndex)
	}
	q.reviseLocked()
	return nil
}

// Lookup reports one ticket, including terminal entries that have not been
// compacted yet.
func (q *MatchmakingCompactionQueue) Lookup(ticketID string) (Ticket, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	node, exists := q.tickets[ticketID]
	if !exists {
		return Ticket{}, false
	}
	return node.ticket, true
}

// PlayerTicket reports the active ticket of one player.
func (q *MatchmakingCompactionQueue) PlayerTicket(playerID string) (Ticket, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	ticketID, exists := q.byPlayer[playerID]
	if !exists {
		return Ticket{}, false
	}
	node := q.tickets[ticketID]
	if node == nil || (node.ticket.State != TicketWaiting && node.ticket.State != TicketReserved) {
		return Ticket{}, false
	}
	return node.ticket, true
}

// Bucket reports the counts of one existing rating bucket. A bucket that has
// been emptied stays visible until a compaction pass removes it.
func (q *MatchmakingCompactionQueue) Bucket(rating int) (BucketView, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	bucketID, err := q.bucketForRatingLocked(rating)
	if err != nil {
		return BucketView{}, false
	}
	bucket := q.buckets[bucketID]
	if bucket == nil {
		return BucketView{}, false
	}
	return BucketView{
		Bucket:     bucketID,
		Waiting:    bucket.waiting,
		Reserved:   bucket.reserved,
		Generation: q.generation,
	}, true
}

// Buckets reports every live bucket in ascending order.
func (q *MatchmakingCompactionQueue) Buckets() []BucketView {
	q.mu.Lock()
	defer q.mu.Unlock()
	ids := make([]int, 0, len(q.buckets))
	for bucketID := range q.buckets {
		ids = append(ids, bucketID)
	}
	sort.Ints(ids)

	views := make([]BucketView, 0, len(ids))
	for _, bucketID := range ids {
		bucket := q.buckets[bucketID]
		views = append(views, BucketView{
			Bucket:     bucketID,
			Waiting:    bucket.waiting,
			Reserved:   bucket.reserved,
			Generation: q.generation,
		})
	}
	return views
}

// Peek reports the oldest waiting ticket of one rating bucket.
func (q *MatchmakingCompactionQueue) Peek(rating int) (Ticket, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	bucketID, err := q.bucketForRatingLocked(rating)
	if err != nil {
		return Ticket{}, false
	}
	bucket := q.buckets[bucketID]
	if bucket == nil || bucket.head == nil {
		return Ticket{}, false
	}
	return bucket.head.ticket, true
}

// Match pairs the two oldest waiting tickets of one bucket. One attempt
// compares at most MatchBudget candidates.
func (q *MatchmakingCompactionQueue) Match(rating int) (MatchPair, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	bucketID, err := q.bucketForRatingLocked(rating)
	if err != nil {
		return MatchPair{}, q.reject(err)
	}
	bucket := q.buckets[bucketID]
	if bucket == nil || bucket.waiting < 2 || bucket.head == nil || bucket.head.next == nil {
		return MatchPair{}, q.reject(ErrNoCandidate)
	}

	first := bucket.head
	second := first.next
	q.stats.Examined = 2

	third := second.next
	if third != nil {
		third.prev = nil
	}
	bucket.head = third
	if third == nil {
		bucket.tail = nil
	}
	first.prev = nil
	first.next = nil
	second.prev = nil
	second.next = nil
	bucket.waiting -= 2
	bucket.reserved += 2

	first.ticket.State = TicketReserved
	second.ticket.State = TicketReserved
	q.removeExpiryLocked(first)
	q.removeExpiryLocked(second)

	q.nextMatch++
	matchID := fmt.Sprintf("match-%d", q.nextMatch)
	q.stats.Matches++
	q.stats.Waiting -= 2
	q.stats.Reserved += 2
	q.reviseLocked()

	pair := MatchPair{
		MatchID:    matchID,
		Bucket:     bucketID,
		State:      MatchReserved,
		First:      first.ticket,
		Second:     second.ticket,
		Generation: q.generation,
	}
	q.matches[matchID] = &matchRecord{
		pair:     pair,
		firstID:  first.ticket.TicketID,
		secondID: second.ticket.TicketID,
	}
	return pair, nil
}

// Confirm settles one reserved match and releases both players.
func (q *MatchmakingCompactionQueue) Confirm(matchID string) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	record, exists := q.matches[matchID]
	if !exists || record.closed || record.pair.State != MatchReserved {
		return q.reject(ErrMatchMissing)
	}
	first := q.tickets[record.firstID]
	second := q.tickets[record.secondID]
	if first == nil || second == nil ||
		first.ticket.State != TicketReserved || second.ticket.State != TicketReserved {
		return q.reject(ErrMatchMissing)
	}

	record.closed = true
	record.pair.State = MatchSettled
	record.pair.First.State = TicketMatched
	record.pair.Second.State = TicketMatched
	q.settleTicketLocked(first)
	q.settleTicketLocked(second)
	if bucket := q.buckets[record.pair.Bucket]; bucket != nil {
		bucket.reserved -= 2
	}

	q.stats.Confirmed++
	q.stats.Matched += 2
	q.reviseLocked()
	return nil
}

// Abort returns the two tickets of one reserved match to their bucket in
// their original order.
func (q *MatchmakingCompactionQueue) Abort(matchID string) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	record, exists := q.matches[matchID]
	if !exists || record.closed || record.pair.State != MatchReserved {
		return q.reject(ErrMatchMissing)
	}
	first := q.tickets[record.firstID]
	second := q.tickets[record.secondID]
	if first == nil || second == nil ||
		first.ticket.State != TicketReserved || second.ticket.State != TicketReserved {
		return q.reject(ErrMatchMissing)
	}
	bucket := q.buckets[record.pair.Bucket]
	if bucket == nil {
		return q.reject(ErrMatchMissing)
	}

	record.closed = true
	record.pair.State = MatchAborted
	record.pair.First.State = TicketWaiting
	record.pair.Second.State = TicketWaiting

	first.ticket.State = TicketWaiting
	second.ticket.State = TicketWaiting
	bucket.reserved -= 2
	q.stats.Reserved -= 2
	q.stats.Waiting += 2
	q.stats.Aborted++

	bucket.insertWaitingOrdered(first)
	bucket.insertWaitingOrdered(second)
	q.pushExpiryLocked(first)
	q.pushExpiryLocked(second)
	q.reviseLocked()
	return nil
}

// Reclaim removes waiting tickets whose expiry is at or before the given
// cycle. One pass examines at most ReclaimBudget candidates. Reclaimed tickets
// become terminal and their emptied bucket stays until a compaction pass.
func (q *MatchmakingCompactionQueue) Reclaim(cycle uint64) (ReclaimReport, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	budget := boundedReclaimBudget(q.cfg.ReclaimBudget)
	report := ReclaimReport{Cycle: cycle, BudgetLeft: budget, Generation: q.generation}

	for report.Examined < budget && q.expiry.Len() > 0 {
		root := q.expiry[0]
		if root.ticket.Expires > cycle {
			report.Examined++
			report.Retained++
			break
		}

		node := heap.Pop(&q.expiry).(*queuedTicket)
		report.Examined++
		node.heapIndex = -1

		if node.ticket.State != TicketWaiting || node.ticket.Expires > cycle {
			continue
		}

		if bucket := q.buckets[node.ticket.Bucket]; bucket != nil {
			bucket.unlinkWaiting(node)
		}
		node.ticket.State = TicketReclaimed
		node.closed = true
		delete(q.byPlayer, node.ticket.PlayerID)

		q.liveTickets--
		q.stats.Tickets = q.liveTickets
		q.stats.Waiting--
		q.stats.Reclaimed++
		report.Reclaimed++
	}

	report.Retained = report.Examined - report.Reclaimed
	report.BudgetLeft = budget - report.Examined
	q.stats.Examined = report.Examined
	q.reviseLocked()
	report.Generation = q.generation
	return report, nil
}

// Compact rebuilds the bucket index, drops terminal entries and keeps every
// waiting or reserved ticket usable.
func (q *MatchmakingCompactionQueue) Compact() (CompactionReport, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.compactLocked(-1), nil
}

// CompactBucket is Compact restricted to one rating bucket.
func (q *MatchmakingCompactionQueue) CompactBucket(rating int) (CompactionReport, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	bucketID, err := q.bucketForRatingLocked(rating)
	if err != nil {
		return CompactionReport{}, q.reject(err)
	}
	return q.compactLocked(bucketID), nil
}

// MoveTicket moves one waiting ticket to the tail of another rating bucket.
func (q *MatchmakingCompactionQueue) MoveTicket(ticketID string, rating int) (Ticket, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if ticketID == "" {
		return Ticket{}, q.reject(ErrInvalidArgument)
	}
	node, exists := q.tickets[ticketID]
	if !exists {
		return Ticket{}, q.reject(ErrTicketMissing)
	}
	if node.ticket.State != TicketWaiting {
		return Ticket{}, q.reject(ErrTicketState)
	}
	targetBucketID, err := q.bucketForRatingLocked(rating)
	if err != nil {
		return Ticket{}, q.reject(err)
	}

	sourceBucket := q.buckets[node.ticket.Bucket]
	if sourceBucket != nil {
		sourceBucket.unlinkWaiting(node)
	}
	q.removeExpiryLocked(node)

	q.orderSeq++
	node.order = q.orderSeq
	node.ticket.Bucket = targetBucketID

	targetBucket := q.buckets[targetBucketID]
	if targetBucket == nil {
		targetBucket = &matchBucket{id: targetBucketID}
		q.buckets[targetBucketID] = targetBucket
	}
	targetBucket.appendWaiting(node)
	q.pushExpiryLocked(node)
	q.reviseLocked()
	return node.ticket, nil
}

// Pending reports how many waiting tickets one rating bucket holds.
func (q *MatchmakingCompactionQueue) Pending(rating int) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	bucketID, err := q.bucketForRatingLocked(rating)
	if err != nil {
		return 0
	}
	bucket := q.buckets[bucketID]
	if bucket == nil {
		return 0
	}
	return bucket.waiting
}

// Stats reports the counters of the queue.
func (q *MatchmakingCompactionQueue) Stats() MatchQueueStats {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.stats
}

// Generation reports the current queue generation.
func (q *MatchmakingCompactionQueue) Generation() uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.generation
}

// Snapshot exports the queue as opaque bytes.
func (q *MatchmakingCompactionQueue) Snapshot() ([]byte, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	snapshot := snapshotData{
		Magic:         snapshotMagic,
		Version:       snapshotVersion,
		Config:        q.cfg,
		Generation:    q.generation,
		Sequence:      q.sequence,
		OrderSequence: q.orderSeq,
		Cycle:         q.cycle,
		NextMatch:     q.nextMatch,
		LiveTickets:   q.liveTickets,
		Stats:         q.stats,
		Players:       make(map[string]string, len(q.byPlayer)),
	}
	for playerID, ticketID := range q.byPlayer {
		snapshot.Players[playerID] = ticketID
	}

	ticketIDs := make([]string, 0, len(q.tickets))
	for ticketID := range q.tickets {
		ticketIDs = append(ticketIDs, ticketID)
	}
	sort.Strings(ticketIDs)
	for _, ticketID := range ticketIDs {
		node := q.tickets[ticketID]
		snapshot.Tickets = append(snapshot.Tickets, ticketSnapshot{
			Ticket: node.ticket,
			Order:  node.order,
			Closed: node.closed,
		})
	}

	bucketIDs := make([]int, 0, len(q.buckets))
	for bucketID := range q.buckets {
		bucketIDs = append(bucketIDs, bucketID)
	}
	sort.Ints(bucketIDs)
	for _, bucketID := range bucketIDs {
		bucket := q.buckets[bucketID]
		item := bucketSnapshot{
			Bucket:   bucketID,
			Waiting:  bucket.waiting,
			Reserved: bucket.reserved,
			Order:    make([]string, 0, bucket.waiting),
		}
		for node := bucket.head; node != nil; node = node.next {
			item.Order = append(item.Order, node.ticket.TicketID)
		}
		snapshot.Buckets = append(snapshot.Buckets, item)
	}

	matchIDs := make([]string, 0, len(q.matches))
	for matchID := range q.matches {
		matchIDs = append(matchIDs, matchID)
	}
	sort.Strings(matchIDs)
	for _, matchID := range matchIDs {
		record := q.matches[matchID]
		snapshot.Matches = append(snapshot.Matches, matchSnapshot{
			MatchID:  record.pair.MatchID,
			Bucket:   record.pair.Bucket,
			State:    record.pair.State,
			FirstID:  record.firstID,
			SecondID: record.secondID,
			Closed:   record.closed,
			Pair:     record.pair,
		})
	}

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the whole queue state with one snapshot atomically.
func (q *MatchmakingCompactionQueue) Restore(data []byte) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	var snapshot snapshotData
	if err := json.Unmarshal(data, &snapshot); err != nil ||
		snapshot.Magic != snapshotMagic || snapshot.Version != snapshotVersion {
		return q.reject(ErrBadSnapshot)
	}
	restored, err := buildRestoredState(&snapshot)
	if err != nil {
		return q.reject(ErrBadSnapshot)
	}

	q.cfg = snapshot.Config
	q.generation = snapshot.Generation
	q.sequence = snapshot.Sequence
	q.orderSeq = snapshot.OrderSequence
	q.cycle = snapshot.Cycle
	q.nextMatch = snapshot.NextMatch
	q.liveTickets = snapshot.LiveTickets
	q.stats = snapshot.Stats
	q.stats.Generation = snapshot.Generation
	q.tickets = restored.tickets
	q.byPlayer = restored.players
	q.buckets = restored.buckets
	q.matches = restored.matches
	q.expiry = restored.expiry
	return nil
}

func (q *MatchmakingCompactionQueue) reject(err error) error {
	q.stats.Rejected++
	return err
}

func (q *MatchmakingCompactionQueue) reviseLocked() {
	q.generation++
	q.stats.Generation = q.generation
}

func (q *MatchmakingCompactionQueue) bucketForRatingLocked(rating int) (int, error) {
	if rating < 0 {
		return 0, ErrInvalidArgument
	}
	width := q.cfg.BucketWidth
	if width <= 0 {
		width = 1
	}
	bucketID := rating / width
	if q.cfg.MaxBuckets <= 0 || bucketID >= q.cfg.MaxBuckets {
		return bucketID, ErrBucketLimit
	}
	return bucketID, nil
}

func validConfig(cfg MatchQueueConfig) bool {
	return cfg.MaxTickets > 0 &&
		cfg.MaxBuckets > 0 &&
		cfg.BucketWidth > 0 &&
		cfg.MatchBudget > 0 &&
		cfg.ReclaimBudget > 0 &&
		cfg.TicketTTL >= 0
}

func boundedMatchBudget(configured int) int {
	if configured <= 0 {
		return maxBoundedCandidates
	}
	if configured > maxBoundedCandidates {
		return maxBoundedCandidates
	}
	return configured
}

func boundedReclaimBudget(configured int) int {
	return boundedMatchBudget(configured)
}

func addTTL(base uint64, ttl int) uint64 {
	if ttl <= 0 {
		return base
	}
	value := uint64(ttl)
	if base > math.MaxUint64-value {
		return math.MaxUint64
	}
	return base + value
}

func isTerminalTicket(state string) bool {
	return state == TicketMatched || state == TicketCancelled || state == TicketReclaimed
}

func (b *matchBucket) appendWaiting(node *queuedTicket) {
	node.prev = b.tail
	node.next = nil
	if b.tail != nil {
		b.tail.next = node
	} else {
		b.head = node
	}
	b.tail = node
	b.waiting++
}

func (b *matchBucket) unlinkWaiting(node *queuedTicket) {
	if node.prev != nil {
		node.prev.next = node.next
	} else if b.head == node {
		b.head = node.next
	}
	if node.next != nil {
		node.next.prev = node.prev
	} else if b.tail == node {
		b.tail = node.prev
	}
	node.prev = nil
	node.next = nil
	b.waiting--
}

func (b *matchBucket) insertWaitingOrdered(node *queuedTicket) {
	node.prev = nil
	node.next = nil
	var successor *queuedTicket
	for current := b.head; current != nil; current = current.next {
		if current.order > node.order {
			successor = current
			break
		}
	}
	if successor == nil {
		b.appendWaiting(node)
		return
	}
	predecessor := successor.prev
	node.next = successor
	node.prev = predecessor
	successor.prev = node
	if predecessor != nil {
		predecessor.next = node
	} else {
		b.head = node
	}
	b.waiting++
}

func (q *MatchmakingCompactionQueue) pushExpiryLocked(node *queuedTicket) {
	node.heapIndex = -1
	heap.Push(&q.expiry, node)
}

func (q *MatchmakingCompactionQueue) removeExpiryLocked(node *queuedTicket) {
	if node.heapIndex >= 0 && node.heapIndex < len(q.expiry) && q.expiry[node.heapIndex] == node {
		heap.Remove(&q.expiry, node.heapIndex)
	}
	node.heapIndex = -1
}

func (q *MatchmakingCompactionQueue) settleTicketLocked(node *queuedTicket) {
	node.ticket.State = TicketMatched
	node.closed = true
	delete(q.byPlayer, node.ticket.PlayerID)
	q.liveTickets--
	q.stats.Tickets = q.liveTickets
	q.stats.Reserved--
}

func (q *MatchmakingCompactionQueue) compactLocked(onlyBucket int) CompactionReport {
	report := CompactionReport{Generation: q.generation}
	before := len(q.buckets)
	if onlyBucket >= 0 {
		if _, exists := q.buckets[onlyBucket]; exists {
			before = 1
		} else {
			before = 0
		}
	}

	for ticketID, node := range q.tickets {
		if onlyBucket >= 0 && node.ticket.Bucket != onlyBucket {
			continue
		}
		if isTerminalTicket(node.ticket.State) {
			delete(q.tickets, ticketID)
			report.Reclaimed++
		} else if onlyBucket < 0 || node.ticket.Bucket == onlyBucket {
			report.TicketsMoved++
		}
	}

	for matchID, record := range q.matches {
		if onlyBucket >= 0 && record.pair.Bucket != onlyBucket {
			continue
		}
		if record.closed || record.pair.State != MatchReserved {
			delete(q.matches, matchID)
		}
	}

	q.expiry = nil
	for ticketID, node := range q.tickets {
		_ = ticketID
		if node.ticket.State == TicketWaiting {
			node.heapIndex = -1
			q.expiry = append(q.expiry, node)
		}
	}
	heap.Init(&q.expiry)

	for bucketID, bucket := range q.buckets {
		if onlyBucket >= 0 && bucketID != onlyBucket {
			continue
		}
		ordered := make([]*queuedTicket, 0, bucket.waiting)
		for node := bucket.head; node != nil; node = node.next {
			ordered = append(ordered, node)
		}
		bucket.head = nil
		bucket.tail = nil
		bucket.waiting = 0
		for _, node := range ordered {
			node.prev = nil
			node.next = nil
			bucket.appendWaiting(node)
		}
		if bucket.waiting == 0 && bucket.reserved == 0 {
			delete(q.buckets, bucketID)
		}
	}

	report.BucketsBefore = before
	if onlyBucket >= 0 {
		if _, exists := q.buckets[onlyBucket]; exists {
			report.BucketsAfter = 1
		} else {
			report.BucketsAfter = 0
		}
	} else {
		report.BucketsAfter = len(q.buckets)
	}
	q.reviseLocked()
	report.Generation = q.generation
	return report
}

// Snapshot wire format.
type snapshotData struct {
	Magic         string            `json:"magic"`
	Version       int               `json:"version"`
	Config        MatchQueueConfig  `json:"config"`
	Generation    uint64            `json:"generation"`
	Sequence      uint64            `json:"sequence"`
	OrderSequence uint64            `json:"order_sequence"`
	Cycle         uint64            `json:"cycle"`
	NextMatch     uint64            `json:"next_match"`
	LiveTickets   int               `json:"live_tickets"`
	Stats         MatchQueueStats   `json:"stats"`
	Tickets       []ticketSnapshot  `json:"tickets"`
	Players       map[string]string `json:"players"`
	Buckets       []bucketSnapshot  `json:"buckets"`
	Matches       []matchSnapshot   `json:"matches"`
}

type ticketSnapshot struct {
	Ticket Ticket `json:"ticket"`
	Order  uint64 `json:"order"`
	Closed bool   `json:"closed"`
}

type bucketSnapshot struct {
	Bucket   int      `json:"bucket"`
	Waiting  int      `json:"waiting"`
	Reserved int      `json:"reserved"`
	Order    []string `json:"order"`
}

type matchSnapshot struct {
	MatchID  string    `json:"match_id"`
	Bucket   int       `json:"bucket"`
	State    string    `json:"state"`
	FirstID  string    `json:"first_id"`
	SecondID string    `json:"second_id"`
	Closed   bool      `json:"closed"`
	Pair     MatchPair `json:"pair"`
}

type restoredState struct {
	tickets map[string]*queuedTicket
	players map[string]string
	buckets map[int]*matchBucket
	matches map[string]*matchRecord
	expiry  expiryHeap
}

func buildRestoredState(snapshot *snapshotData) (*restoredState, error) {
	if !validConfig(snapshot.Config) || snapshot.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	if snapshot.Stats.Generation != snapshot.Generation {
		return nil, ErrBadSnapshot
	}
	if snapshot.LiveTickets != snapshot.Stats.Tickets ||
		snapshot.Stats.Tickets != snapshot.Stats.Waiting+snapshot.Stats.Reserved {
		return nil, ErrBadSnapshot
	}

	state := &restoredState{
		tickets: make(map[string]*queuedTicket, len(snapshot.Tickets)),
		players: make(map[string]string, len(snapshot.Players)),
		buckets: make(map[int]*matchBucket, len(snapshot.Buckets)),
		matches: make(map[string]*matchRecord, len(snapshot.Matches)),
		expiry:  make(expiryHeap, 0),
	}

	for _, item := range snapshot.Tickets {
		ticket := item.Ticket
		if ticket.TicketID == "" || ticket.PlayerID == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := state.tickets[ticket.TicketID]; exists {
			return nil, ErrBadSnapshot
		}
		switch ticket.State {
		case TicketWaiting, TicketReserved, TicketMatched, TicketCancelled, TicketReclaimed:
		default:
			return nil, ErrBadSnapshot
		}
		if item.Order == 0 {
			return nil, ErrBadSnapshot
		}
		state.tickets[ticket.TicketID] = &queuedTicket{
			ticket:    ticket,
			order:     item.Order,
			closed:    item.Closed,
			heapIndex: -1,
		}
	}

	for playerID, ticketID := range snapshot.Players {
		if playerID == "" {
			return nil, ErrBadSnapshot
		}
		node, exists := state.tickets[ticketID]
		if !exists || (node.ticket.State != TicketWaiting && node.ticket.State != TicketReserved) {
			return nil, ErrBadSnapshot
		}
		if node.ticket.PlayerID != playerID {
			return nil, ErrBadSnapshot
		}
		state.players[playerID] = ticketID
	}

	var waitingCount, reservedCount int
	for _, item := range snapshot.Buckets {
		if item.Bucket < 0 || item.Bucket >= snapshot.Config.MaxBuckets {
			return nil, ErrBadSnapshot
		}
		if _, exists := state.buckets[item.Bucket]; exists {
			return nil, ErrBadSnapshot
		}
		if len(item.Order) != item.Waiting {
			return nil, ErrBadSnapshot
		}
		bucket := &matchBucket{id: item.Bucket, reserved: item.Reserved}
		var previousOrder uint64
		for _, ticketID := range item.Order {
			node, exists := state.tickets[ticketID]
			if !exists || node.ticket.State != TicketWaiting || node.ticket.Bucket != item.Bucket {
				return nil, ErrBadSnapshot
			}
			if node.order <= previousOrder {
				return nil, ErrBadSnapshot
			}
			previousOrder = node.order
			bucket.appendWaiting(node)
		}
		state.buckets[item.Bucket] = bucket
		waitingCount += item.Waiting
		reservedCount += item.Reserved
	}

	for _, item := range snapshot.Matches {
		if item.MatchID == "" || item.FirstID == "" || item.SecondID == "" || item.FirstID == item.SecondID {
			return nil, ErrBadSnapshot
		}
		if _, exists := state.matches[item.MatchID]; exists {
			return nil, ErrBadSnapshot
		}
		first := state.tickets[item.FirstID]
		second := state.tickets[item.SecondID]
		if first == nil || second == nil {
			return nil, ErrBadSnapshot
		}
		if item.Pair.MatchID != item.MatchID || item.Pair.Bucket != item.Bucket {
			return nil, ErrBadSnapshot
		}
		switch item.State {
		case MatchReserved:
			if item.Closed || item.Pair.State != MatchReserved ||
				first.ticket.State != TicketReserved || second.ticket.State != TicketReserved ||
				first.ticket.Bucket != item.Bucket || second.ticket.Bucket != item.Bucket {
				return nil, ErrBadSnapshot
			}
		case MatchSettled:
			if !item.Closed || item.Pair.State != MatchSettled ||
				first.ticket.State != TicketMatched || second.ticket.State != TicketMatched {
				return nil, ErrBadSnapshot
			}
		case MatchAborted:
			if !item.Closed || item.Pair.State != MatchAborted ||
				first.ticket.State != TicketWaiting || second.ticket.State != TicketWaiting ||
				first.ticket.Bucket != item.Bucket || second.ticket.Bucket != item.Bucket {
				return nil, ErrBadSnapshot
			}
		default:
			return nil, ErrBadSnapshot
		}
		state.matches[item.MatchID] = &matchRecord{
			pair:     item.Pair,
			firstID:  item.FirstID,
			secondID: item.SecondID,
			closed:   item.Closed,
		}
	}

	if waitingCount != snapshot.Stats.Waiting || reservedCount != snapshot.Stats.Reserved {
		return nil, ErrBadSnapshot
	}
	for _, node := range state.tickets {
		switch node.ticket.State {
		case TicketWaiting:
			if _, ok := state.buckets[node.ticket.Bucket]; !ok {
				return nil, ErrBadSnapshot
			}
			state.expiry = append(state.expiry, node)
		case TicketReserved:
			if _, ok := state.buckets[node.ticket.Bucket]; !ok || state.players[node.ticket.PlayerID] != node.ticket.TicketID {
				return nil, ErrBadSnapshot
			}
		default:
			if state.players[node.ticket.PlayerID] == node.ticket.TicketID {
				return nil, ErrBadSnapshot
			}
		}
	}
	if len(state.players) != snapshot.Stats.Tickets {
		return nil, ErrBadSnapshot
	}
	heap.Init(&state.expiry)
	return state, nil
}
