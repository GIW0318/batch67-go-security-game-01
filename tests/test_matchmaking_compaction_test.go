package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-matchmaking-compaction"
)

func testMatchQueueConfig() impl.MatchQueueConfig {
	return impl.MatchQueueConfig{
		MaxTickets:    64,
		MaxBuckets:    8,
		BucketWidth:   100,
		MatchBudget:   32,
		ReclaimBudget: 32,
		TicketTTL:     3,
	}
}

func newMatchQueue(t *testing.T) *impl.MatchmakingCompactionQueue {
	t.Helper()
	return impl.NewMatchmakingCompactionQueue(testMatchQueueConfig())
}

func enqueueTicket(t *testing.T, queue *impl.MatchmakingCompactionQueue, ticketID, playerID string, rating int) impl.Ticket {
	t.Helper()
	ticket, err := queue.Enqueue(impl.TicketRequest{TicketID: ticketID, PlayerID: playerID, Rating: rating})
	if err != nil {
		t.Fatalf("Enqueue(%s, %s, %d): %v", ticketID, playerID, rating, err)
	}
	return ticket
}

func matchAt(t *testing.T, queue *impl.MatchmakingCompactionQueue, rating int) impl.MatchPair {
	t.Helper()
	pair, err := queue.Match(rating)
	if err != nil {
		t.Fatalf("Match(%d): %v", rating, err)
	}
	return pair
}

func TestNewMatchQueueAdvertisesEmptyBuckets(t *testing.T) {
	queue := newMatchQueue(t)
	if got := queue.Config(); got != testMatchQueueConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, testMatchQueueConfig())
	}
	if got := queue.Cycle(); got != 0 {
		t.Fatalf("Cycle() = %d, want 0 before any advance", got)
	}
	if got := queue.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh queue", got)
	}
	if got := queue.Buckets(); len(got) != 0 {
		t.Fatalf("Buckets() = %+v, want no buckets", got)
	}
	if _, ok := queue.Bucket(0); ok {
		t.Fatal("Bucket reported a bucket that was never occupied")
	}
	if _, ok := queue.Peek(0); ok {
		t.Fatal("Peek reported a waiting ticket in an empty bucket")
	}
	if _, ok := queue.Lookup("ticket-1"); ok {
		t.Fatal("Lookup reported a ticket that was never enqueued")
	}
	if _, ok := queue.PlayerTicket("alice"); ok {
		t.Fatal("PlayerTicket reported a player that was never enqueued")
	}
	stats := queue.Stats()
	if stats.Tickets != 0 || stats.Waiting != 0 || stats.Reserved != 0 || stats.Enqueued != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty queue at generation 1", stats)
	}
	ticket, err := queue.Enqueue(impl.TicketRequest{TicketID: "ticket-1", PlayerID: "alice", Rating: 50})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if ticket.TicketID != "ticket-1" || ticket.PlayerID != "alice" || ticket.Bucket != 0 || ticket.Sequence != 1 || ticket.State != impl.TicketWaiting || ticket.Enqueued != 0 || ticket.Expires != 3 {
		t.Fatalf("Enqueue = %+v, want ticket-1 in bucket 0 at sequence 1", ticket)
	}
}

func TestConfigureShrinksTicketHeadroom(t *testing.T) {
	queue := newMatchQueue(t)
	tight := testMatchQueueConfig()
	tight.MaxTickets = 2
	if err := queue.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := queue.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	enqueueTicket(t, queue, "ticket-1", "alice", 50)
	enqueueTicket(t, queue, "ticket-2", "bob", 60)
	if _, err := queue.Enqueue(impl.TicketRequest{TicketID: "ticket-3", PlayerID: "carol", Rating: 70}); !errors.Is(err, impl.ErrTicketLimit) {
		t.Fatalf("Enqueue past the configured headroom = %v, want ErrTicketLimit", err)
	}
	if got := queue.Pending(0); got != 2 {
		t.Fatalf("Pending(0) = %d, want the two accepted tickets", got)
	}
	stats := queue.Stats()
	if stats.Tickets != 2 || stats.Waiting != 2 || stats.Enqueued != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two waiting tickets and one rejection", stats)
	}
}

func TestConfigureWidensBucketCapacity(t *testing.T) {
	cfg := testMatchQueueConfig()
	cfg.MaxBuckets = 1
	queue := impl.NewMatchmakingCompactionQueue(cfg)
	first := enqueueTicket(t, queue, "ticket-1", "alice", 50)
	if first.Bucket != 0 {
		t.Fatalf("first ticket bucket = %d, want 0", first.Bucket)
	}
	if _, err := queue.Enqueue(impl.TicketRequest{TicketID: "ticket-2", PlayerID: "bob", Rating: 150}); !errors.Is(err, impl.ErrBucketLimit) {
		t.Fatalf("Enqueue beyond the bucket capacity = %v, want ErrBucketLimit", err)
	}
	wider := cfg
	wider.MaxBuckets = 3
	if err := queue.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := queue.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	second := enqueueTicket(t, queue, "ticket-2", "bob", 150)
	if second.Bucket != 1 {
		t.Fatalf("second ticket bucket = %d, want 1 after widening", second.Bucket)
	}
	if got := queue.Buckets(); len(got) != 2 {
		t.Fatalf("Buckets() has %d entries, want 2", len(got))
	}
	if queue.Pending(0) != 1 || queue.Pending(1) != 1 {
		t.Fatalf("Pending(0)=%d Pending(1)=%d, want one ticket in each bucket", queue.Pending(0), queue.Pending(1))
	}
	if stats := queue.Stats(); stats.Tickets != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two tickets and one rejection", stats)
	}
}

func TestEnqueueOrdersWaitingTickets(t *testing.T) {
	queue := newMatchQueue(t)
	first := enqueueTicket(t, queue, "ticket-1", "alice", 50)
	second := enqueueTicket(t, queue, "ticket-2", "bob", 60)
	third := enqueueTicket(t, queue, "ticket-3", "carol", 40)
	if first.Sequence != 1 || second.Sequence != 2 || third.Sequence != 3 {
		t.Fatalf("sequences = %d/%d/%d, want 1/2/3", first.Sequence, second.Sequence, third.Sequence)
	}
	for _, ticket := range []impl.Ticket{first, second, third} {
		if ticket.Bucket != 0 || ticket.State != impl.TicketWaiting || ticket.Enqueued != 0 || ticket.Expires != 3 {
			t.Fatalf("ticket %s = %+v, want waiting in bucket 0 until cycle 3", ticket.TicketID, ticket)
		}
	}
	if got := queue.Pending(0); got != 3 {
		t.Fatalf("Pending(0) = %d, want 3", got)
	}
	view, ok := queue.Bucket(0)
	if !ok || view.Bucket != 0 || view.Waiting != 3 || view.Reserved != 0 {
		t.Fatalf("Bucket(0) = %+v/%v, want three waiting tickets", view, ok)
	}
	oldest, ok := queue.Peek(0)
	if !ok || oldest.TicketID != "ticket-1" {
		t.Fatalf("Peek(0) = %+v/%v, want ticket-1", oldest, ok)
	}
	if stored, ok := queue.PlayerTicket("bob"); !ok || stored.TicketID != "ticket-2" {
		t.Fatalf("PlayerTicket(bob) = %+v/%v, want ticket-2", stored, ok)
	}
	stats := queue.Stats()
	if stats.Tickets != 3 || stats.Waiting != 3 || stats.Enqueued != 3 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want three waiting tickets", stats)
	}
}

func TestMatchPairsOldestTickets(t *testing.T) {
	queue := newMatchQueue(t)
	enqueueTicket(t, queue, "ticket-1", "alice", 50)
	enqueueTicket(t, queue, "ticket-2", "bob", 60)
	enqueueTicket(t, queue, "ticket-3", "carol", 40)
	pair := matchAt(t, queue, 0)
	if pair.MatchID != "match-1" || pair.Bucket != 0 || pair.State != impl.MatchReserved {
		t.Fatalf("Match(0) = %+v, want match-1 reserved in bucket 0", pair)
	}
	if pair.First.TicketID != "ticket-1" || pair.Second.TicketID != "ticket-2" {
		t.Fatalf("matched tickets = %s/%s, want the two oldest tickets", pair.First.TicketID, pair.Second.TicketID)
	}
	if pair.First.State != impl.TicketReserved || pair.Second.State != impl.TicketReserved {
		t.Fatalf("matched ticket states = %s/%s, want reserved", pair.First.State, pair.Second.State)
	}
	if got := queue.Pending(0); got != 1 {
		t.Fatalf("Pending(0) = %d, want only ticket-3 left", got)
	}
	view, ok := queue.Bucket(0)
	if !ok || view.Waiting != 1 || view.Reserved != 2 {
		t.Fatalf("Bucket(0) = %+v/%v, want one waiting and two reserved", view, ok)
	}
	if oldest, ok := queue.Peek(0); !ok || oldest.TicketID != "ticket-3" {
		t.Fatalf("Peek(0) = %+v/%v, want ticket-3", oldest, ok)
	}
	if _, err := queue.Match(0); !errors.Is(err, impl.ErrNoCandidate) {
		t.Fatalf("second Match(0) = %v, want ErrNoCandidate", err)
	}
	stats := queue.Stats()
	if stats.Matches != 1 || stats.Waiting != 1 || stats.Reserved != 2 {
		t.Fatalf("Stats() = %+v, want one issued match", stats)
	}
	if stats.Examined < 2 || stats.Examined > testMatchQueueConfig().MatchBudget {
		t.Fatalf("Match examined %d candidates, want between 2 and the configured budget", stats.Examined)
	}
}

func TestConfirmSettlesReservedMatch(t *testing.T) {
	queue := newMatchQueue(t)
	enqueueTicket(t, queue, "ticket-1", "alice", 50)
	enqueueTicket(t, queue, "ticket-2", "bob", 60)
	matchAt(t, queue, 0)
	if err := queue.Confirm("match-1"); err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if stored, ok := queue.Lookup("ticket-1"); !ok || stored.State != impl.TicketMatched {
		t.Fatalf("Lookup(ticket-1) = %+v/%v, want a matched ticket", stored, ok)
	}
	if stored, ok := queue.Lookup("ticket-2"); !ok || stored.State != impl.TicketMatched {
		t.Fatalf("Lookup(ticket-2) = %+v/%v, want a matched ticket", stored, ok)
	}
	if got := queue.Pending(0); got != 0 {
		t.Fatalf("Pending(0) = %d, want no waiting tickets", got)
	}
	view, ok := queue.Bucket(0)
	if !ok || view.Waiting != 0 || view.Reserved != 0 {
		t.Fatalf("Bucket(0) = %+v/%v, want the match fully settled", view, ok)
	}
	if _, ok := queue.PlayerTicket("alice"); ok {
		t.Fatal("PlayerTicket(alice) still reports the settled ticket")
	}
	if err := queue.Confirm("match-1"); !errors.Is(err, impl.ErrMatchMissing) {
		t.Fatalf("repeated Confirm = %v, want ErrMatchMissing", err)
	}
	next := enqueueTicket(t, queue, "ticket-3", "alice", 50)
	if next.Sequence != 3 {
		t.Fatalf("ticket-3 sequence = %d, want 3 after the settled match", next.Sequence)
	}
	stats := queue.Stats()
	if stats.Tickets != 1 || stats.Waiting != 1 || stats.Confirmed != 1 || stats.Matched != 2 {
		t.Fatalf("Stats() = %+v, want one confirmed match of two tickets", stats)
	}
}

func TestAbortReturnsTicketsToWaiting(t *testing.T) {
	queue := newMatchQueue(t)
	enqueueTicket(t, queue, "ticket-1", "alice", 50)
	enqueueTicket(t, queue, "ticket-2", "bob", 60)
	enqueueTicket(t, queue, "ticket-3", "carol", 70)
	matchAt(t, queue, 0)
	if err := queue.Abort("match-1"); err != nil {
		t.Fatalf("Abort: %v", err)
	}
	if got := queue.Pending(0); got != 3 {
		t.Fatalf("Pending(0) = %d, want all three tickets waiting", got)
	}
	view, ok := queue.Bucket(0)
	if !ok || view.Waiting != 3 || view.Reserved != 0 {
		t.Fatalf("Bucket(0) = %+v/%v, want three waiting tickets", view, ok)
	}
	if oldest, ok := queue.Peek(0); !ok || oldest.TicketID != "ticket-1" {
		t.Fatalf("Peek(0) = %+v/%v, want ticket-1 back at the front", oldest, ok)
	}
	again := matchAt(t, queue, 0)
	if again.MatchID != "match-2" || again.First.TicketID != "ticket-1" || again.Second.TicketID != "ticket-2" {
		t.Fatalf("second match = %+v, want match-2 pairing the original order", again)
	}
	stats := queue.Stats()
	if stats.Matches != 2 || stats.Aborted != 1 || stats.Matched != 0 || stats.Waiting != 1 || stats.Reserved != 2 {
		t.Fatalf("Stats() = %+v, want one aborted and one live match", stats)
	}
}

func TestEnqueueRejectsDuplicateActiveTicket(t *testing.T) {
	queue := newMatchQueue(t)
	enqueueTicket(t, queue, "ticket-1", "alice", 50)
	if _, err := queue.Enqueue(impl.TicketRequest{TicketID: "ticket-2", PlayerID: "alice", Rating: 60}); !errors.Is(err, impl.ErrTicketExists) {
		t.Fatalf("second ticket for the same player = %v, want ErrTicketExists", err)
	}
	if _, err := queue.Enqueue(impl.TicketRequest{TicketID: "ticket-1", PlayerID: "bob", Rating: 70}); !errors.Is(err, impl.ErrTicketExists) {
		t.Fatalf("reused ticket identifier = %v, want ErrTicketExists", err)
	}
	if got := queue.Pending(0); got != 1 {
		t.Fatalf("Pending(0) = %d, want only the first ticket", got)
	}
	if stats := queue.Stats(); stats.Tickets != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one active ticket and two rejections", stats)
	}
	if err := queue.Cancel("ticket-1"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	replacement := enqueueTicket(t, queue, "ticket-2", "alice", 60)
	if replacement.Sequence != 2 {
		t.Fatalf("replacement sequence = %d, want 2", replacement.Sequence)
	}
	if stats := queue.Stats(); stats.Tickets != 1 || stats.Cancelled != 1 {
		t.Fatalf("Stats() = %+v, want the cancelled slot reused", stats)
	}
}

func TestEnqueueRejectsInvalidRequest(t *testing.T) {
	queue := newMatchQueue(t)
	cases := []impl.TicketRequest{
		{TicketID: "", PlayerID: "alice", Rating: 50},
		{TicketID: "ticket-1", PlayerID: "", Rating: 50},
		{TicketID: "ticket-2", PlayerID: "bob", Rating: -1},
	}
	for _, req := range cases {
		if _, err := queue.Enqueue(req); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Enqueue(%+v) = %v, want ErrInvalidArgument", req, err)
		}
	}
	if _, err := queue.Enqueue(impl.TicketRequest{TicketID: "ticket-3", PlayerID: "carol", Rating: 800}); !errors.Is(err, impl.ErrBucketLimit) {
		t.Fatalf("Enqueue at an out of range rating = %v, want ErrBucketLimit", err)
	}
	if got := queue.Buckets(); len(got) != 0 {
		t.Fatalf("Buckets() = %+v, want no buckets from rejected requests", got)
	}
	if stats := queue.Stats(); stats.Tickets != 0 || stats.Enqueued != 0 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want four rejections and no tickets", stats)
	}
}

func TestCancelRejectsUnknownAndReservedTicket(t *testing.T) {
	queue := newMatchQueue(t)
	enqueueTicket(t, queue, "ticket-1", "alice", 50)
	enqueueTicket(t, queue, "ticket-2", "bob", 60)
	matchAt(t, queue, 0)
	if err := queue.Cancel("ticket-1"); !errors.Is(err, impl.ErrTicketState) {
		t.Fatalf("Cancel on a reserved ticket = %v, want ErrTicketState", err)
	}
	if err := queue.Cancel("ticket-9"); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("Cancel on an unknown ticket = %v, want ErrTicketMissing", err)
	}
	if err := queue.Abort("match-1"); err != nil {
		t.Fatalf("Abort: %v", err)
	}
	if err := queue.Cancel("ticket-1"); err != nil {
		t.Fatalf("Cancel after abort: %v", err)
	}
	if got := queue.Pending(0); got != 1 {
		t.Fatalf("Pending(0) = %d, want only ticket-2 still waiting", got)
	}
	if err := queue.Cancel("ticket-1"); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("repeated Cancel = %v, want ErrTicketMissing", err)
	}
	stats := queue.Stats()
	if stats.Cancelled != 1 || stats.Aborted != 1 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want one cancellation and three rejections", stats)
	}
}

func TestTicketCapacityStopsAtConfiguredLimit(t *testing.T) {
	cfg := testMatchQueueConfig()
	cfg.MaxTickets = 3
	queue := impl.NewMatchmakingCompactionQueue(cfg)
	enqueueTicket(t, queue, "ticket-1", "alice", 50)
	enqueueTicket(t, queue, "ticket-2", "bob", 60)
	enqueueTicket(t, queue, "ticket-3", "carol", 70)
	if _, err := queue.Enqueue(impl.TicketRequest{TicketID: "ticket-4", PlayerID: "dave", Rating: 80}); !errors.Is(err, impl.ErrTicketLimit) {
		t.Fatalf("Enqueue past the configured capacity = %v, want ErrTicketLimit", err)
	}
	if stats := queue.Stats(); stats.Tickets != 3 || stats.Enqueued != 3 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want three tickets and one rejection", stats)
	}
	if err := queue.Cancel("ticket-2"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	replacement := enqueueTicket(t, queue, "ticket-4", "dave", 80)
	if replacement.Sequence != 4 {
		t.Fatalf("replacement sequence = %d, want 4", replacement.Sequence)
	}
	if got := queue.Pending(0); got != 3 {
		t.Fatalf("Pending(0) = %d, want the freed slot reused", got)
	}
	if stats := queue.Stats(); stats.Tickets != 3 || stats.Cancelled != 1 {
		t.Fatalf("Stats() = %+v, want three live tickets after one cancellation", stats)
	}
}

func TestReclaimStaysWithinConfiguredBudget(t *testing.T) {
	cfg := testMatchQueueConfig()
	cfg.MaxTickets = 100
	cfg.ReclaimBudget = 32
	cfg.TicketTTL = 1
	queue := impl.NewMatchmakingCompactionQueue(cfg)
	for i := 0; i < 40; i++ {
		enqueueTicket(t, queue, fmt.Sprintf("ticket-%02d", i), fmt.Sprintf("player-%02d", i), i)
	}
	if err := queue.AdvanceTo(1); err != nil {
		t.Fatalf("AdvanceTo(1): %v", err)
	}
	total := 0
	rounds := 0
	for total < 40 && rounds < 8 {
		report, err := queue.Reclaim(1)
		if err != nil {
			t.Fatalf("Reclaim(1) round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.ReclaimBudget {
			t.Fatalf("Reclaim round %d examined %d candidates, want at most %d", rounds, report.Examined, cfg.ReclaimBudget)
		}
		if report.Reclaimed > report.Examined {
			t.Fatalf("Reclaim round %d reclaimed %d of %d examined", rounds, report.Reclaimed, report.Examined)
		}
		total += report.Reclaimed
		rounds++
	}
	if total != 40 {
		t.Fatalf("reclaimed %d tickets over %d passes, want all 40", total, rounds)
	}
	if rounds < 2 {
		t.Fatalf("40 expired tickets were reclaimed in %d pass(es), want at least 2 bounded passes", rounds)
	}
	if got := queue.Pending(0); got != 0 {
		t.Fatalf("Pending(0) = %d, want no waiting tickets", got)
	}
	if stats := queue.Stats(); stats.Reclaimed != 40 || stats.Tickets != 0 {
		t.Fatalf("Stats() = %+v, want 40 reclaimed tickets", stats)
	}
	report, err := queue.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.BucketsBefore != 1 || report.BucketsAfter != 0 || report.TicketsMoved != 0 || report.Reclaimed != 40 {
		t.Fatalf("Compact = %+v, want one empty bucket removed and 40 terminal entries dropped", report)
	}
	if got := queue.Buckets(); len(got) != 0 {
		t.Fatalf("Buckets() = %+v, want no buckets after compaction", got)
	}
}

func TestCheckpointKeepsQueueOrderAndMatch(t *testing.T) {
	queue := newMatchQueue(t)
	enqueueTicket(t, queue, "ticket-1", "alice", 50)
	enqueueTicket(t, queue, "ticket-2", "bob", 60)
	enqueueTicket(t, queue, "ticket-3", "carol", 70)
	data, err := queue.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewMatchmakingCompactionQueue(impl.MatchQueueConfig{
		MaxTickets:    8,
		MaxBuckets:    2,
		BucketWidth:   100,
		MatchBudget:   4,
		ReclaimBudget: 4,
		TicketTTL:     5,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Pending(0); got != 3 {
		t.Fatalf("Pending(0) after restore = %d, want 3", got)
	}
	if oldest, ok := fresh.Peek(0); !ok || oldest.TicketID != "ticket-1" || oldest.Sequence != 1 {
		t.Fatalf("Peek(0) after restore = %+v/%v, want ticket-1 first", oldest, ok)
	}
	if stored, ok := fresh.PlayerTicket("bob"); !ok || stored.TicketID != "ticket-2" {
		t.Fatalf("PlayerTicket(bob) after restore = %+v/%v, want ticket-2", stored, ok)
	}
	pair := matchAt(t, fresh, 0)
	if pair.First.TicketID != "ticket-1" || pair.Second.TicketID != "ticket-2" {
		t.Fatalf("match after restore = %s/%s, want the checkpointed order", pair.First.TicketID, pair.Second.TicketID)
	}
	if err := fresh.Confirm(pair.MatchID); err != nil {
		t.Fatalf("Confirm after restore: %v", err)
	}
	next := enqueueTicket(t, fresh, "ticket-4", "alice", 50)
	if next.Sequence != 4 {
		t.Fatalf("next sequence after restore = %d, want 4", next.Sequence)
	}
	stats := fresh.Stats()
	if stats.Tickets != 2 || stats.Waiting != 2 || stats.Enqueued != 4 || stats.Matched != 2 || stats.Confirmed != 1 {
		t.Fatalf("Stats() after restore and new ticket = %+v, want one settled match and two waiting tickets", stats)
	}
}

func TestQueueCheckpointRejectsUnreadablePayload(t *testing.T) {
	queue := newMatchQueue(t)
	enqueueTicket(t, queue, "ticket-1", "alice", 50)
	enqueueTicket(t, queue, "ticket-2", "bob", 60)
	good, err := queue.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := queue.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := queue.Pending(0); got != 2 {
			t.Fatalf("Pending(0) after rejected payload %d = %d, want the live tickets", i, got)
		}
		if oldest, ok := queue.Peek(0); !ok || oldest.TicketID != "ticket-1" {
			t.Fatalf("Peek(0) after rejected payload %d = %+v/%v, want ticket-1", i, oldest, ok)
		}
	}
	pair := matchAt(t, queue, 0)
	if pair.First.TicketID != "ticket-1" || pair.Second.TicketID != "ticket-2" {
		t.Fatalf("match after rejected payloads = %s/%s, want the live queue still usable", pair.First.TicketID, pair.Second.TicketID)
	}
}

func TestParallelEnqueuesForSeparatePlayers(t *testing.T) {
	cfg := testMatchQueueConfig()
	cfg.MaxTickets = 64
	cfg.MaxBuckets = 8
	cfg.BucketWidth = 100
	queue := impl.NewMatchmakingCompactionQueue(cfg)
	ratings := []int{0, 100, 200, 300, 400, 500}
	var wg sync.WaitGroup
	failures := make(chan error, len(ratings))
	for i, rating := range ratings {
		wg.Add(1)
		go func(index int, value int) {
			defer wg.Done()
			_, err := queue.Enqueue(impl.TicketRequest{
				TicketID: fmt.Sprintf("ticket-%d", index),
				PlayerID: fmt.Sprintf("player-%d", index),
				Rating:   value,
			})
			if err != nil {
				failures <- err
			}
		}(i, rating)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("Enqueue: %v", err)
	}
	for i := range ratings {
		if got := queue.Pending(i); got != 1 {
			t.Fatalf("Pending(%d) = %d, want one ticket", i, got)
		}
	}
	if got := queue.Buckets(); len(got) != len(ratings) {
		t.Fatalf("Buckets() has %d entries, want %d", len(got), len(ratings))
	}
	stats := queue.Stats()
	if stats.Tickets != 6 || stats.Waiting != 6 || stats.Enqueued != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six waiting tickets and no rejections", stats)
	}
}
