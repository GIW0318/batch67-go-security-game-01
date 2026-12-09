package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"sync"
)

// Errors reported by the matchmaking window.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrQueueFull       = errors.New("ticket queue is full")
	ErrPlayerQueued    = errors.New("player already queued")
	ErrNoMatch         = errors.New("no match available")
	ErrTicketMissing   = errors.New("ticket not found")
	ErrTicketDone      = errors.New("ticket already finished")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Ticket states kept by the window.
const (
	TicketWaiting  = "waiting"
	TicketMatched  = "matched"
	TicketCanceled = "canceled"
)

const (
	windowMaxTickets  = 4096
	windowMaxScanStep = 32

	snapshotFormat  = "matchmaking-window-queue/v1"
	snapshotVersion = 1
)

// Config bounds one matchmaking window.
type Config struct {
	MaxTickets  int
	BucketWidth int
	MaxMmrGap   int
	ScanBudget  int
}

// Ticket is one queued matchmaking request.
type Ticket struct {
	TicketID string
	PlayerID string
	Mmr      int
	Seq      uint64
}

// Match is one produced pairing.
type Match struct {
	TicketIDs  []string
	Players    []string
	AvgMmr     int
	ScanSteps  int
	Generation uint64
}

// TicketState is the externally visible state of one ticket.
type TicketState struct {
	TicketID string
	PlayerID string
	Mmr      int
	Seq      uint64
	State    string
}

// Stats counts the activity of one window.
type Stats struct {
	Generation     uint64
	Joins          int
	Matches        int
	Cancels        int
	DuplicateJoins int
	QueueFull      int
	NoMatch        int
	Waiters        int
	LastScanSteps  int
	MaxScanSteps   int
}

// MatchmakingWindowQueue keeps waiting players ordered by arrival inside MMR
// buckets.
type MatchmakingWindowQueue struct {
	mu         sync.Mutex
	cfg        Config
	generation uint64
	seq        uint64
	tickets    map[string]*queueTicket
	buckets    map[int][]string
	order      []string
	waiting    map[string]string
	stats      Stats
}

// queueTicket is one ticket plus its booking state.
type queueTicket struct {
	ticket Ticket
	state  string
}

// NewMatchmakingWindowQueue builds an empty window with the given bounds.
func NewMatchmakingWindowQueue(cfg Config) *MatchmakingWindowQueue {
	if !validWindowConfig(cfg) {
		cfg = Config{
			MaxTickets:  windowMaxTickets,
			BucketWidth: 100,
			MaxMmrGap:   100,
			ScanBudget:  windowMaxScanStep,
		}
	}
	return &MatchmakingWindowQueue{
		cfg:        cfg,
		generation: 1,
		tickets:    make(map[string]*queueTicket),
		buckets:    make(map[int][]string),
		waiting:    make(map[string]string),
	}
}

// Config returns the bounds the window was built with.
func (q *MatchmakingWindowQueue) Config() Config {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.cfg
}

// Configure replaces the bounds after validating them.
func (q *MatchmakingWindowQueue) Configure(cfg Config) error {
	if !validWindowConfig(cfg) {
		return ErrInvalidArgument
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	q.cfg = cfg
	q.rebuildBucketsLocked()
	return nil
}

// Join books one player into the matching queue.
func (q *MatchmakingWindowQueue) Join(playerID string, mmr int) (Ticket, error) {
	if playerID == "" || mmr < 0 {
		return Ticket{}, ErrInvalidArgument
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	if _, ok := q.waiting[playerID]; ok {
		q.stats.DuplicateJoins++
		return Ticket{}, ErrPlayerQueued
	}
	if len(q.order) >= effectiveMaxTickets(q.cfg) {
		q.stats.QueueFull++
		return Ticket{}, ErrQueueFull
	}

	q.seq++
	ticket := Ticket{
		TicketID: "tk-" + strconv.FormatUint(q.seq, 10),
		PlayerID: playerID,
		Mmr:      mmr,
		Seq:      q.seq,
	}
	q.tickets[ticket.TicketID] = &queueTicket{ticket: ticket, state: TicketWaiting}
	bucket := bucketOf(mmr, q.cfg.BucketWidth)
	q.buckets[bucket] = append(q.buckets[bucket], ticket.TicketID)
	q.order = append(q.order, ticket.TicketID)
	q.waiting[playerID] = ticket.TicketID
	q.stats.Joins++
	q.stats.Waiters = len(q.order)

	return ticket, nil
}

// Cancel withdraws one waiting ticket.
func (q *MatchmakingWindowQueue) Cancel(ticketID string) error {
	if ticketID == "" {
		return ErrInvalidArgument
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	ticket, ok := q.tickets[ticketID]
	if !ok {
		return ErrTicketMissing
	}
	if ticket.state != TicketWaiting {
		return ErrTicketDone
	}

	ticket.state = TicketCanceled
	q.removeWaitingLocked(ticketID)
	q.stats.Cancels++
	q.stats.Waiters = len(q.order)
	return nil
}

// Match pairs the closest two waiting players inside the allowed MMR gap.
func (q *MatchmakingWindowQueue) Match() (Match, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.matchLocked()
}

// MatchBatch produces up to limit matches in one call.
func (q *MatchmakingWindowQueue) MatchBatch(limit int) ([]Match, error) {
	if limit <= 0 {
		return nil, ErrInvalidArgument
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	capacity := limit
	if waiting := len(q.order) / 2; waiting < capacity {
		capacity = waiting
	}
	matches := make([]Match, 0, capacity)
	for len(matches) < limit {
		match, err := q.matchLocked()
		if errors.Is(err, ErrNoMatch) {
			break
		}
		if err != nil {
			return matches, err
		}
		matches = append(matches, match)
	}
	return matches, nil
}

// Peek reports one ticket without removing it.
func (q *MatchmakingWindowQueue) Peek(ticketID string) (TicketState, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()

	ticket, ok := q.tickets[ticketID]
	if !ok {
		return TicketState{}, false
	}
	return TicketState{
		TicketID: ticket.ticket.TicketID,
		PlayerID: ticket.ticket.PlayerID,
		Mmr:      ticket.ticket.Mmr,
		Seq:      ticket.ticket.Seq,
		State:    ticket.state,
	}, true
}

// QueueDepth reports how many tickets are waiting.
func (q *MatchmakingWindowQueue) QueueDepth() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.order)
}

// BucketDepth reports how many waiting tickets sit in the bucket that holds
// mmr.
func (q *MatchmakingWindowQueue) BucketDepth(mmr int) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.buckets[bucketOf(mmr, q.cfg.BucketWidth)])
}

// Generation reports the leader generation.
func (q *MatchmakingWindowQueue) Generation() uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.generation
}

// Stats reports the counters of the window.
func (q *MatchmakingWindowQueue) Stats() Stats {
	q.mu.Lock()
	defer q.mu.Unlock()

	stats := q.stats
	stats.Generation = q.generation
	stats.Waiters = len(q.order)
	return stats
}

// Snapshot exports an opaque copy of the window.
func (q *MatchmakingWindowQueue) Snapshot() ([]byte, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	tickets := make([]snapshotTicket, 0, len(q.tickets))
	for _, ticket := range q.tickets {
		tickets = append(tickets, snapshotTicket{Ticket: ticket.ticket, State: ticket.state})
	}
	sort.Slice(tickets, func(i, j int) bool {
		if tickets[i].Ticket.Seq == tickets[j].Ticket.Seq {
			return tickets[i].Ticket.TicketID < tickets[j].Ticket.TicketID
		}
		return tickets[i].Ticket.Seq < tickets[j].Ticket.Seq
	})

	stats := q.stats
	stats.Generation = q.generation
	stats.Waiters = len(q.order)
	payload := windowSnapshot{
		Format:     snapshotFormat,
		Version:    snapshotVersion,
		Generation: q.generation,
		Seq:        q.seq,
		Config:     q.cfg,
		Stats:      stats,
		Tickets:    tickets,
		Order:      append([]string(nil), q.order...),
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	sum := sha256.Sum256(payloadBytes)
	envelopeBytes, err := json.Marshal(snapshotEnvelope{
		Payload:  payloadBytes,
		Checksum: hex.EncodeToString(sum[:]),
	})
	if err != nil {
		return nil, err
	}
	return envelopeBytes, nil
}

// Restore replaces the window state with a snapshot.
func (q *MatchmakingWindowQueue) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if len(envelope.Payload) == 0 || bytes.Equal(bytes.TrimSpace(envelope.Payload), []byte("null")) {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var payload windowSnapshot
	if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
		return ErrBadSnapshot
	}
	restored, err := validateSnapshot(payload)
	if err != nil {
		return ErrBadSnapshot
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	q.cfg = restored.cfg
	q.generation = restored.generation
	q.seq = restored.seq
	q.tickets = restored.tickets
	q.buckets = restored.buckets
	q.order = restored.order
	q.waiting = restored.waiting
	q.stats = restored.stats
	return nil
}

// validWindowConfig reports whether the bounds are usable.
func validWindowConfig(cfg Config) bool {
	return cfg.MaxTickets > 0 &&
		cfg.BucketWidth > 0 &&
		cfg.MaxMmrGap >= 0 &&
		cfg.ScanBudget > 0
}

// bucketOf maps one MMR value onto its bucket.
func bucketOf(mmr int, width int) int {
	return mmr / width
}

func effectiveMaxTickets(cfg Config) int {
	if cfg.MaxTickets > windowMaxTickets {
		return windowMaxTickets
	}
	return cfg.MaxTickets
}

func effectiveScanBudget(cfg Config) int {
	if cfg.ScanBudget > windowMaxScanStep {
		return windowMaxScanStep
	}
	return cfg.ScanBudget
}

func (q *MatchmakingWindowQueue) rebuildBucketsLocked() {
	q.buckets = make(map[int][]string)
	for _, ticketID := range q.order {
		ticket, ok := q.tickets[ticketID]
		if !ok || ticket.state != TicketWaiting {
			continue
		}
		bucket := bucketOf(ticket.ticket.Mmr, q.cfg.BucketWidth)
		q.buckets[bucket] = append(q.buckets[bucket], ticketID)
	}
}

func (q *MatchmakingWindowQueue) removeWaitingLocked(ticketID string) {
	ticket, ok := q.tickets[ticketID]
	if !ok {
		return
	}

	bucket := bucketOf(ticket.ticket.Mmr, q.cfg.BucketWidth)
	ids := q.buckets[bucket]
	for i, id := range ids {
		if id == ticketID {
			ids = append(ids[:i], ids[i+1:]...)
			break
		}
	}
	if len(ids) == 0 {
		delete(q.buckets, bucket)
	} else {
		q.buckets[bucket] = ids
	}

	for i, id := range q.order {
		if id == ticketID {
			q.order = append(q.order[:i], q.order[i+1:]...)
			break
		}
	}

	if q.waiting[ticket.ticket.PlayerID] == ticketID {
		delete(q.waiting, ticket.ticket.PlayerID)
	}
}

func (q *MatchmakingWindowQueue) matchLocked() (Match, error) {
	steps := 0
	bestGap := -1
	var bestA, bestB *queueTicket
	budget := effectiveScanBudget(q.cfg)

scan:
	for _, aID := range q.order {
		if steps >= budget {
			break
		}
		a := q.tickets[aID]
		if a == nil || a.state != TicketWaiting {
			continue
		}

		aBucket := bucketOf(a.ticket.Mmr, q.cfg.BucketWidth)
		bucketCandidates := [3]int{aBucket, aBucket - 1, aBucket + 1}
		for _, bucket := range bucketCandidates {
			for _, bID := range q.buckets[bucket] {
				b := q.tickets[bID]
				if b == nil || b.state != TicketWaiting || b.ticket.Seq <= a.ticket.Seq {
					continue
				}

				steps++
				gap := a.ticket.Mmr - b.ticket.Mmr
				if gap < 0 {
					gap = -gap
				}
				if gap <= q.cfg.MaxMmrGap && betterPair(bestGap, bestA, bestB, a, b, gap) {
					bestGap = gap
					bestA, bestB = a, b
				}
				if steps >= budget {
					break scan
				}
			}
		}
	}

	q.stats.LastScanSteps = steps
	if steps > q.stats.MaxScanSteps {
		q.stats.MaxScanSteps = steps
	}
	if bestA == nil || bestB == nil {
		q.stats.NoMatch++
		return Match{}, ErrNoMatch
	}

	if bestB.ticket.Seq < bestA.ticket.Seq {
		bestA, bestB = bestB, bestA
	}
	bestA.state = TicketMatched
	bestB.state = TicketMatched
	q.removeWaitingLocked(bestA.ticket.TicketID)
	q.removeWaitingLocked(bestB.ticket.TicketID)

	q.stats.Matches++
	q.stats.Waiters = len(q.order)
	return Match{
		TicketIDs:  []string{bestA.ticket.TicketID, bestB.ticket.TicketID},
		Players:    []string{bestA.ticket.PlayerID, bestB.ticket.PlayerID},
		AvgMmr:     averageMmr(bestA.ticket.Mmr, bestB.ticket.Mmr),
		ScanSteps:  steps,
		Generation: q.generation,
	}, nil
}

func betterPair(bestGap int, bestA, bestB, a, b *queueTicket, gap int) bool {
	if bestA == nil || bestB == nil {
		return true
	}
	if gap != bestGap {
		return gap < bestGap
	}

	aFirst, aSecond := a, b
	if aSecond.ticket.Seq < aFirst.ticket.Seq {
		aFirst, aSecond = aSecond, aFirst
	}
	bFirst, bSecond := bestA, bestB
	if bSecond.ticket.Seq < bFirst.ticket.Seq {
		bFirst, bSecond = bSecond, bFirst
	}
	if aFirst.ticket.Seq != bFirst.ticket.Seq {
		return aFirst.ticket.Seq < bFirst.ticket.Seq
	}
	return aSecond.ticket.Seq < bSecond.ticket.Seq
}

func averageMmr(a, b int) int {
	return a/2 + b/2 + (a%2+b%2)/2
}

type snapshotTicket struct {
	Ticket Ticket `json:"ticket"`
	State  string `json:"state"`
}

type windowSnapshot struct {
	Format     string           `json:"format"`
	Version    int              `json:"version"`
	Generation uint64           `json:"generation"`
	Seq        uint64           `json:"seq"`
	Config     Config           `json:"config"`
	Stats      Stats            `json:"stats"`
	Tickets    []snapshotTicket `json:"tickets"`
	Order      []string         `json:"order"`
}

type snapshotEnvelope struct {
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

type restoredWindow struct {
	cfg        Config
	generation uint64
	seq        uint64
	tickets    map[string]*queueTicket
	buckets    map[int][]string
	order      []string
	waiting    map[string]string
	stats      Stats
}

func validateSnapshot(payload windowSnapshot) (*restoredWindow, error) {
	if payload.Format != snapshotFormat || payload.Version != snapshotVersion {
		return nil, ErrBadSnapshot
	}
	if !validWindowConfig(payload.Config) {
		return nil, ErrBadSnapshot
	}
	if payload.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	if payload.Generation == ^uint64(0) {
		return nil, ErrBadSnapshot
	}
	if !validStats(payload.Stats, payload.Generation) {
		return nil, ErrBadSnapshot
	}

	tickets := make(map[string]*queueTicket, len(payload.Tickets))
	seenSeq := make(map[uint64]bool, len(payload.Tickets))
	var maxSeq uint64
	for _, snap := range payload.Tickets {
		ticket := snap.Ticket
		if ticket.TicketID == "" || ticket.PlayerID == "" || ticket.Mmr < 0 || ticket.Seq == 0 {
			return nil, ErrBadSnapshot
		}
		if snap.State != TicketWaiting && snap.State != TicketMatched && snap.State != TicketCanceled {
			return nil, ErrBadSnapshot
		}
		if _, ok := tickets[ticket.TicketID]; ok || seenSeq[ticket.Seq] {
			return nil, ErrBadSnapshot
		}
		tickets[ticket.TicketID] = &queueTicket{ticket: ticket, state: snap.State}
		seenSeq[ticket.Seq] = true
		if ticket.Seq > maxSeq {
			maxSeq = ticket.Seq
		}
	}
	if payload.Seq < maxSeq {
		return nil, ErrBadSnapshot
	}

	order := append([]string(nil), payload.Order...)
	buckets := make(map[int][]string)
	waiting := make(map[string]string)
	seenOrder := make(map[string]bool, len(order))
	for _, ticketID := range order {
		ticket, ok := tickets[ticketID]
		if !ok || ticket.state != TicketWaiting || seenOrder[ticketID] {
			return nil, ErrBadSnapshot
		}
		if _, ok := waiting[ticket.ticket.PlayerID]; ok {
			return nil, ErrBadSnapshot
		}
		seenOrder[ticketID] = true
		waiting[ticket.ticket.PlayerID] = ticketID
		bucket := bucketOf(ticket.ticket.Mmr, payload.Config.BucketWidth)
		buckets[bucket] = append(buckets[bucket], ticketID)
	}

	waitingTickets := 0
	for _, ticket := range tickets {
		if ticket.state == TicketWaiting {
			waitingTickets++
		}
	}
	if waitingTickets != len(order) || payload.Stats.Waiters != waitingTickets {
		return nil, ErrBadSnapshot
	}
	if waitingTickets > windowMaxTickets {
		return nil, ErrBadSnapshot
	}

	stats := payload.Stats
	stats.Generation = payload.Generation + 1
	stats.Waiters = waitingTickets
	return &restoredWindow{
		cfg:        payload.Config,
		generation: payload.Generation + 1,
		seq:        payload.Seq,
		tickets:    tickets,
		buckets:    buckets,
		order:      order,
		waiting:    waiting,
		stats:      stats,
	}, nil
}

func validStats(stats Stats, generation uint64) bool {
	return stats.Generation == generation &&
		stats.Joins >= 0 &&
		stats.Matches >= 0 &&
		stats.Cancels >= 0 &&
		stats.DuplicateJoins >= 0 &&
		stats.QueueFull >= 0 &&
		stats.NoMatch >= 0 &&
		stats.Waiters >= 0 &&
		stats.LastScanSteps >= 0 &&
		stats.LastScanSteps <= windowMaxScanStep &&
		stats.MaxScanSteps >= 0 &&
		stats.MaxScanSteps <= windowMaxScanStep
}
