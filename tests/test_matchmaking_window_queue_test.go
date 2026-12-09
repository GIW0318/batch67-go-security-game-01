package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-matchmaking-window-queue"
)

func testQueueConfig() impl.Config {
	return impl.Config{
		MaxTickets:  16,
		BucketWidth: 100,
		MaxMmrGap:   150,
		ScanBudget:  32,
	}
}

func joinTicket(t *testing.T, q *impl.MatchmakingWindowQueue, player string, mmr int) impl.Ticket {
	t.Helper()
	ticket, err := q.Join(player, mmr)
	if err != nil {
		t.Fatalf("Join(%q, %d) failed: %v", player, mmr, err)
	}
	return ticket
}

func TestJoinAssignsSequentialTickets(t *testing.T) {
	q := impl.NewMatchmakingWindowQueue(testQueueConfig())
	first := joinTicket(t, q, "player-a", 1000)
	second := joinTicket(t, q, "player-b", 1020)
	third := joinTicket(t, q, "player-c", 1040)
	if first.Seq != 1 || second.Seq != 2 || third.Seq != 3 {
		t.Fatalf("sequence numbers = %d/%d/%d, want 1/2/3", first.Seq, second.Seq, third.Seq)
	}
	if first.TicketID == "" || first.TicketID == second.TicketID || second.TicketID == third.TicketID {
		t.Fatalf("ticket ids are not distinct: %q %q %q", first.TicketID, second.TicketID, third.TicketID)
	}
	if first.PlayerID != "player-a" || first.Mmr != 1000 || second.PlayerID != "player-b" {
		t.Fatalf("tickets = %+v / %+v, want the booked player and MMR", first, second)
	}
	if depth := q.QueueDepth(); depth != 3 {
		t.Fatalf("queue depth = %d, want 3", depth)
	}
	if stats := q.Stats(); stats.Joins != 3 || stats.Waiters != 3 {
		t.Fatalf("stats = %+v, want three joins and three waiters", stats)
	}
}

func TestConfigureRejectsZeroBounds(t *testing.T) {
	q := impl.NewMatchmakingWindowQueue(testQueueConfig())
	zeroTickets := impl.Config{MaxTickets: 0, BucketWidth: 100, MaxMmrGap: 100, ScanBudget: 32}
	if err := q.Configure(zeroTickets); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero ticket bound error = %v, want ErrInvalidArgument", err)
	}
	zeroBucket := impl.Config{MaxTickets: 8, BucketWidth: 0, MaxMmrGap: 100, ScanBudget: 32}
	if err := q.Configure(zeroBucket); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero bucket width error = %v, want ErrInvalidArgument", err)
	}
	good := impl.Config{MaxTickets: 8, BucketWidth: 100, MaxMmrGap: 120, ScanBudget: 32}
	if err := q.Configure(good); err != nil {
		t.Fatalf("Configure(good) failed: %v", err)
	}
	if cfg := q.Config(); cfg.MaxTickets != 8 || cfg.MaxMmrGap != 120 {
		t.Fatalf("config = %+v, want the configured bounds", cfg)
	}
}

func TestCancelUnknownTicketReportsMissing(t *testing.T) {
	q := impl.NewMatchmakingWindowQueue(testQueueConfig())
	waiting := joinTicket(t, q, "player-a", 1000)
	if err := q.Cancel("tk-absent"); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("unknown cancel error = %v, want ErrTicketMissing", err)
	}
	if err := q.Cancel(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty ticket cancel error = %v, want ErrInvalidArgument", err)
	}
	if err := q.Cancel(waiting.TicketID); err != nil {
		t.Fatalf("Cancel(%q) failed: %v", waiting.TicketID, err)
	}
	if err := q.Cancel(waiting.TicketID); !errors.Is(err, impl.ErrTicketDone) {
		t.Fatalf("repeat cancel error = %v, want ErrTicketDone", err)
	}
	state, ok := q.Peek(waiting.TicketID)
	if !ok || state.State != impl.TicketCanceled || state.PlayerID != "player-a" {
		t.Fatalf("ticket after cancel = %+v/%v, want a canceled ticket", state, ok)
	}
}

func TestMatchPairsClosestMmr(t *testing.T) {
	q := impl.NewMatchmakingWindowQueue(testQueueConfig())
	first := joinTicket(t, q, "player-a", 1000)
	joinTicket(t, q, "player-b", 1400)
	closest := joinTicket(t, q, "player-c", 1030)
	match, err := q.Match()
	if err != nil {
		t.Fatalf("Match failed: %v", err)
	}
	if len(match.Players) != 2 || match.Players[0] != "player-a" || match.Players[1] != "player-c" {
		t.Fatalf("match players = %v, want player-a and player-c", match.Players)
	}
	if len(match.TicketIDs) != 2 || match.TicketIDs[0] != first.TicketID || match.TicketIDs[1] != closest.TicketID {
		t.Fatalf("match tickets = %v, want the two closest tickets", match.TicketIDs)
	}
	if match.AvgMmr != 1015 {
		t.Fatalf("average MMR = %d, want 1015", match.AvgMmr)
	}
	if match.ScanSteps <= 0 || match.ScanSteps > 32 {
		t.Fatalf("scan steps = %d, want between 1 and 32", match.ScanSteps)
	}
	if depth := q.QueueDepth(); depth != 1 {
		t.Fatalf("queue depth after match = %d, want 1", depth)
	}
	if stats := q.Stats(); stats.Matches != 1 || stats.Waiters != 1 {
		t.Fatalf("stats = %+v, want one match and one waiter", stats)
	}
}

func TestMatchRespectsMmrGap(t *testing.T) {
	cfg := testQueueConfig()
	cfg.MaxMmrGap = 50
	q := impl.NewMatchmakingWindowQueue(cfg)
	first := joinTicket(t, q, "player-a", 1000)
	joinTicket(t, q, "player-b", 1200)
	if _, err := q.Match(); !errors.Is(err, impl.ErrNoMatch) {
		t.Fatalf("wide gap match error = %v, want ErrNoMatch", err)
	}
	joinTicket(t, q, "player-c", 1040)
	match, err := q.Match()
	if err != nil {
		t.Fatalf("Match after close ticket failed: %v", err)
	}
	if match.Players[0] != "player-a" || match.Players[1] != "player-c" {
		t.Fatalf("match players = %v, want player-a and player-c", match.Players)
	}
	if match.TicketIDs[0] != first.TicketID {
		t.Fatalf("first matched ticket = %q, want the earlier ticket %q", match.TicketIDs[0], first.TicketID)
	}
	if depth := q.QueueDepth(); depth != 1 {
		t.Fatalf("queue depth = %d, want the distant player still waiting", depth)
	}
	if stats := q.Stats(); stats.NoMatch != 1 || stats.Matches != 1 {
		t.Fatalf("stats = %+v, want one miss and one match", stats)
	}
}

func TestMatchPrefersClosestWithinBucket(t *testing.T) {
	cfg := testQueueConfig()
	cfg.BucketWidth = 200
	cfg.MaxMmrGap = 200
	q := impl.NewMatchmakingWindowQueue(cfg)
	joinTicket(t, q, "player-a", 1000)
	joinTicket(t, q, "player-b", 1010)
	third := joinTicket(t, q, "player-c", 1040)
	match, err := q.Match()
	if err != nil {
		t.Fatalf("Match failed: %v", err)
	}
	if match.Players[0] != "player-a" || match.Players[1] != "player-b" {
		t.Fatalf("match players = %v, want the pair with the smallest MMR gap", match.Players)
	}
	if depth := q.QueueDepth(); depth != 1 {
		t.Fatalf("queue depth = %d, want 1", depth)
	}
	state, ok := q.Peek(third.TicketID)
	if !ok || state.State != impl.TicketWaiting || state.PlayerID != "player-c" {
		t.Fatalf("remaining ticket = %+v/%v, want player-c still waiting", state, ok)
	}
}

func TestMatchBatchDrainsQueue(t *testing.T) {
	q := impl.NewMatchmakingWindowQueue(testQueueConfig())
	pairs := [][2]int{{1000, 1005}, {1200, 1205}, {1400, 1405}}
	for i, pair := range pairs {
		joinTicket(t, q, fmt.Sprintf("player-%d", i*2), pair[0])
		joinTicket(t, q, fmt.Sprintf("player-%d", i*2+1), pair[1])
	}
	matches, err := q.MatchBatch(3)
	if err != nil {
		t.Fatalf("MatchBatch failed: %v", err)
	}
	if len(matches) != 3 {
		t.Fatalf("match count = %d, want 3", len(matches))
	}
	wanted := make(map[string]bool, len(pairs))
	for i := range pairs {
		wanted[fmt.Sprintf("player-%d/player-%d", i*2, i*2+1)] = true
	}
	seen := make(map[string]bool, len(matches))
	for i, match := range matches {
		if len(match.Players) != 2 || len(match.TicketIDs) != 2 {
			t.Fatalf("match %d = %+v, want a pair", i, match)
		}
		key := match.Players[0] + "/" + match.Players[1]
		if match.Players[1] < match.Players[0] {
			key = match.Players[1] + "/" + match.Players[0]
		}
		if !wanted[key] {
			t.Fatalf("match %d players = %v, want one of the forced pairs", i, match.Players)
		}
		if seen[key] {
			t.Fatalf("pair %q was produced twice", key)
		}
		seen[key] = true
	}
	if len(seen) != 3 {
		t.Fatalf("distinct matches = %d, want 3", len(seen))
	}
	if depth := q.QueueDepth(); depth != 0 {
		t.Fatalf("queue depth = %d, want an empty queue", depth)
	}
	if stats := q.Stats(); stats.Matches != 3 || stats.Waiters != 0 {
		t.Fatalf("stats = %+v, want three matches and no waiters", stats)
	}
}

func TestJoinRejectsEmptyPlayerAndDuplicate(t *testing.T) {
	q := impl.NewMatchmakingWindowQueue(testQueueConfig())
	if _, err := q.Join("", 1000); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty player error = %v, want ErrInvalidArgument", err)
	}
	if _, err := q.Join("player-negative", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("negative MMR error = %v, want ErrInvalidArgument", err)
	}
	joinTicket(t, q, "player-a", 1000)
	if _, err := q.Join("player-a", 1000); !errors.Is(err, impl.ErrPlayerQueued) {
		t.Fatalf("duplicate player error = %v, want ErrPlayerQueued", err)
	}
	if depth := q.QueueDepth(); depth != 1 {
		t.Fatalf("queue depth = %d, want 1", depth)
	}
	if stats := q.Stats(); stats.DuplicateJoins != 1 || stats.Waiters != 1 {
		t.Fatalf("stats = %+v, want one duplicate rejection and one waiter", stats)
	}
}

func TestMatchWithoutCandidatesReportsNone(t *testing.T) {
	q := impl.NewMatchmakingWindowQueue(testQueueConfig())
	if _, err := q.Match(); !errors.Is(err, impl.ErrNoMatch) {
		t.Fatalf("empty queue match error = %v, want ErrNoMatch", err)
	}
	joinTicket(t, q, "player-a", 1000)
	if _, err := q.Match(); !errors.Is(err, impl.ErrNoMatch) {
		t.Fatalf("single ticket match error = %v, want ErrNoMatch", err)
	}
	if depth := q.QueueDepth(); depth != 1 {
		t.Fatalf("queue depth = %d, want the lone ticket still waiting", depth)
	}
	if stats := q.Stats(); stats.NoMatch != 2 {
		t.Fatalf("no-match count = %d, want 2", stats.NoMatch)
	}
}

func TestPeekReportsTicketWithoutRemoving(t *testing.T) {
	q := impl.NewMatchmakingWindowQueue(testQueueConfig())
	booked := joinTicket(t, q, "player-a", 1000)
	state, ok := q.Peek(booked.TicketID)
	if !ok {
		t.Fatalf("Peek(%q) did not find the ticket", booked.TicketID)
	}
	if state.TicketID != booked.TicketID || state.PlayerID != "player-a" || state.Mmr != 1000 || state.Seq != 1 {
		t.Fatalf("ticket state = %+v, want the booked ticket", state)
	}
	if state.State != impl.TicketWaiting {
		t.Fatalf("ticket state = %q, want %q", state.State, impl.TicketWaiting)
	}
	if _, ok := q.Peek("tk-absent"); ok {
		t.Fatal("Peek found a ticket that was never booked")
	}
	if depth := q.QueueDepth(); depth != 1 {
		t.Fatalf("queue depth = %d, want 1", depth)
	}
}

func TestMatchComparisonBudgetHolds(t *testing.T) {
	cfg := testQueueConfig()
	cfg.MaxTickets = 64
	cfg.MaxMmrGap = 200
	cfg.ScanBudget = 32
	q := impl.NewMatchmakingWindowQueue(cfg)
	joinTicket(t, q, "left-0", 1000)
	joinTicket(t, q, "left-1", 1002)
	for i := 2; i < 20; i++ {
		joinTicket(t, q, fmt.Sprintf("left-%d", i), 1100+(i-2)*10)
	}
	for i := 0; i < 20; i++ {
		joinTicket(t, q, fmt.Sprintf("right-%d", i), 1400+i*10)
	}
	match, err := q.Match()
	if err != nil {
		t.Fatalf("Match failed: %v", err)
	}
	if match.ScanSteps <= 0 || match.ScanSteps > 32 {
		t.Fatalf("scan steps = %d, want between 1 and 32", match.ScanSteps)
	}
	if match.Players[0] != "left-0" || match.Players[1] != "left-1" {
		t.Fatalf("match players = %v, want the two closest tickets", match.Players)
	}
	if depth := q.QueueDepth(); depth != 38 {
		t.Fatalf("queue depth = %d, want 38", depth)
	}
	stats := q.Stats()
	if stats.LastScanSteps > 32 || stats.MaxScanSteps > 32 {
		t.Fatalf("stats = %+v, want scan steps within 32", stats)
	}
}

func TestQueueRejectsTicketsOverCapacity(t *testing.T) {
	cfg := testQueueConfig()
	cfg.MaxTickets = 4
	q := impl.NewMatchmakingWindowQueue(cfg)
	for i := 0; i < 4; i++ {
		joinTicket(t, q, fmt.Sprintf("player-%d", i), 1000+i*10)
	}
	if _, err := q.Join("player-overflow", 1000); !errors.Is(err, impl.ErrQueueFull) {
		t.Fatalf("overflow join error = %v, want ErrQueueFull", err)
	}
	if depth := q.QueueDepth(); depth != 4 {
		t.Fatalf("queue depth = %d, want the original 4 tickets untouched", depth)
	}
	if stats := q.Stats(); stats.QueueFull != 1 || stats.Joins != 4 {
		t.Fatalf("stats = %+v, want one overflow rejection and four joins", stats)
	}
}

func TestTakeoverKeepsQueueContents(t *testing.T) {
	cfg := testQueueConfig()
	q := impl.NewMatchmakingWindowQueue(cfg)
	first := joinTicket(t, q, "player-a", 1000)
	second := joinTicket(t, q, "player-b", 1020)
	data, err := q.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	next := impl.NewMatchmakingWindowQueue(cfg)
	if err := next.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if generation := next.Generation(); generation != 2 {
		t.Fatalf("generation after takeover = %d, want 2", generation)
	}
	if depth := next.QueueDepth(); depth != 2 {
		t.Fatalf("queue depth = %d, want the two taken over tickets", depth)
	}
	state, ok := next.Peek(first.TicketID)
	if !ok || state.PlayerID != "player-a" || state.Mmr != 1000 || state.Seq != 1 || state.State != impl.TicketWaiting {
		t.Fatalf("taken over ticket = %+v/%v, want the original booking", state, ok)
	}
	if _, ok := next.Peek(second.TicketID); !ok {
		t.Fatalf("taken over queue lost ticket %q", second.TicketID)
	}
	third := joinTicket(t, next, "player-c", 1040)
	if third.Seq != 3 {
		t.Fatalf("new ticket sequence = %d, want 3", third.Seq)
	}
	if depth := next.QueueDepth(); depth != 3 {
		t.Fatalf("queue depth after new join = %d, want 3", depth)
	}
}

func TestMalformedStateKeepsQueueIntact(t *testing.T) {
	q := impl.NewMatchmakingWindowQueue(testQueueConfig())
	booked := joinTicket(t, q, "player-a", 1000)
	data, err := q.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	cut := data[:len(data)/2]
	if err := q.Restore(cut); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated state error = %v, want ErrBadSnapshot", err)
	}
	if err := q.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil state error = %v, want ErrBadSnapshot", err)
	}
	if err := q.Restore([]byte("not-a-window-state")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage state error = %v, want ErrBadSnapshot", err)
	}
	if depth := q.QueueDepth(); depth != 1 {
		t.Fatalf("queue depth after rejected states = %d, want 1", depth)
	}
	state, ok := q.Peek(booked.TicketID)
	if !ok || state.PlayerID != "player-a" || state.State != impl.TicketWaiting {
		t.Fatalf("ticket after rejected states = %+v/%v, want it still waiting", state, ok)
	}
}

func TestConcurrentJoinsKeepDistinctOrder(t *testing.T) {
	cfg := testQueueConfig()
	cfg.MaxTickets = 64
	q := impl.NewMatchmakingWindowQueue(cfg)
	const workers = 8
	seqs := make([]uint64, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ticket, err := q.Join(fmt.Sprintf("racer-%d", idx), 1000+idx*5)
			if err != nil {
				errs[idx] = err
				return
			}
			seqs[idx] = ticket.Seq
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent Join(%d) failed: %v", i, err)
		}
	}
	if depth := q.QueueDepth(); depth != workers {
		t.Fatalf("queue depth = %d, want %d", depth, workers)
	}
	seen := make(map[uint64]bool, workers)
	for i, seq := range seqs {
		if seq == 0 {
			t.Fatalf("racer-%d got no sequence", i)
		}
		if seen[seq] {
			t.Fatalf("sequence %d was issued twice", seq)
		}
		seen[seq] = true
	}
	if stats := q.Stats(); stats.Joins != workers || stats.Waiters != workers {
		t.Fatalf("stats = %+v, want %d joins and waiters", stats, workers)
	}
}
