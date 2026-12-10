package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-login-queue-priority"
)

func testQueueConfig() impl.LoginQueueConfig {
	return impl.LoginQueueConfig{
		MaxQueue:    4,
		BatchLimit:  3,
		MaxLevels:   3,
		SweepBudget: 2,
		WaitTicks:   50,
	}
}

func newLoginQueue(t *testing.T, cfg impl.LoginQueueConfig) *impl.LoginQueueArbiter {
	t.Helper()
	return impl.NewLoginQueueArbiter(cfg)
}

func enqueuePlayer(t *testing.T, queue *impl.LoginQueueArbiter, playerID string, priority int) impl.QueueTicket {
	t.Helper()
	ticket, err := queue.Enqueue(playerID, priority)
	if err != nil {
		t.Fatalf("Enqueue(%s, %d): %v", playerID, priority, err)
	}
	return ticket
}

func openQueueBatch(t *testing.T, queue *impl.LoginQueueArbiter, batchID string, capacity int) impl.QueueBatch {
	t.Helper()
	batch, err := queue.OpenBatch(batchID, capacity)
	if err != nil {
		t.Fatalf("OpenBatch(%s, %d): %v", batchID, capacity, err)
	}
	return batch
}

func queuePlayers(t *testing.T, queue *impl.LoginQueueArbiter) []string {
	t.Helper()
	waiting := queue.Queue()
	players := make([]string, 0, len(waiting))
	for _, ticket := range waiting {
		players = append(players, ticket.PlayerID)
	}
	return players
}

func TestNewLoginQueueStartsEmpty(t *testing.T) {
	cfg := testQueueConfig()
	queue := newLoginQueue(t, cfg)
	if got := queue.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := queue.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh queue", got)
	}
	if got := queue.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh queue", got)
	}
	if got := queue.Queue(); len(got) != 0 {
		t.Fatalf("Queue() = %+v, want nobody waiting", got)
	}
	if got := queue.Tickets(); len(got) != 0 {
		t.Fatalf("Tickets() = %+v, want no ticket", got)
	}
	if got := queue.Batches(); len(got) != 0 {
		t.Fatalf("Batches() = %+v, want no batch", got)
	}
	if _, ok := queue.Ticket("ticket-a"); ok {
		t.Fatal("Ticket reported a ticket that was never issued")
	}
	if _, ok := queue.Position("ticket-a"); ok {
		t.Fatal("Position reported a ticket that was never issued")
	}
	if _, ok := queue.Batch("batch-a"); ok {
		t.Fatal("Batch reported a batch that was never opened")
	}
	if got := queue.Admitted("batch-a"); len(got) != 0 {
		t.Fatalf("Admitted(batch-a) = %+v, want nobody", got)
	}
	if _, ok := queue.Oldest(); ok {
		t.Fatal("Oldest reported a waiter in an empty queue")
	}
	stats := queue.Stats()
	if stats.Queued != 0 || stats.Batches != 0 || stats.Issued != 0 || stats.Admitted != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty queue at generation 1", stats)
	}
	if err := queue.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want the empty queue to agree with itself", err)
	}
	if err := queue.SetNow(1000); err != nil {
		t.Fatalf("SetNow(1000): %v", err)
	}
	if got := queue.Now(); got != 1000 {
		t.Fatalf("Now() = %d, want 1000", got)
	}
	if err := queue.SetNow(999); !errors.Is(err, impl.ErrClockOrder) {
		t.Fatalf("SetNow(999) = %v, want ErrClockOrder", err)
	}
	if got := queue.Now(); got != 1000 {
		t.Fatalf("Now() after the rejected clock = %d, want 1000", got)
	}
	ticket := enqueuePlayer(t, queue, "player-a", 1)
	if ticket.PlayerID != "player-a" || ticket.Priority != 1 || ticket.Sequence != 1 || ticket.Enqueued != 1000 || ticket.Position != 1 || ticket.Revision != 1 {
		t.Fatalf("Enqueue = %+v, want the first waiter at tick 1000 on revision 1", ticket)
	}
	if got := queuePlayers(t, queue); len(got) != 1 || got[0] != "player-a" {
		t.Fatalf("Queue() = %+v, want player-a", got)
	}
	if stored, ok := queue.Ticket(ticket.TicketID); !ok || stored.PlayerID != "player-a" {
		t.Fatalf("Ticket(%s) = %+v/%v, want player-a", ticket.TicketID, stored, ok)
	}
	if position, ok := queue.Position(ticket.TicketID); !ok || position != 1 {
		t.Fatalf("Position(%s) = %d/%v, want 1", ticket.TicketID, position, ok)
	}
	stats = queue.Stats()
	if stats.Queued != 1 || stats.Issued != 1 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want one waiting player", stats)
	}
}

func TestConfigureNarrowsQueueBound(t *testing.T) {
	cfg := testQueueConfig()
	queue := newLoginQueue(t, cfg)
	if err := queue.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	enqueuePlayer(t, queue, "player-a", 1)
	enqueuePlayer(t, queue, "player-b", 2)
	tight := cfg
	tight.MaxQueue = 2
	if err := queue.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := queue.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := queue.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := queue.Revision(); got != 2 {
		t.Fatalf("Revision() = %d, want the configuration to leave revision 2", got)
	}
	if _, err := queue.Enqueue("player-c", 1); !errors.Is(err, impl.ErrQueueFull) {
		t.Fatalf("Enqueue at the queue bound = %v, want ErrQueueFull", err)
	}
	if got := queuePlayers(t, queue); len(got) != 2 {
		t.Fatalf("Queue() = %+v, want the two accepted waiters kept", got)
	}
	wider := cfg
	wider.MaxQueue = 6
	if err := queue.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := queue.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3", got)
	}
	third := enqueuePlayer(t, queue, "player-c", 1)
	if third.Revision != 3 || third.Sequence != 3 {
		t.Fatalf("Enqueue after the widening = %+v, want revision 3 and the third ticket", third)
	}
	stats := queue.Stats()
	if stats.Queued != 3 || stats.Rejected != 1 || stats.Issued != 3 {
		t.Fatalf("Stats() = %+v, want three waiters and one rejection", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testQueueConfig()
	queue := newLoginQueue(t, cfg)
	cases := []struct {
		name string
		cfg  impl.LoginQueueConfig
	}{
		{"zero queue bound", impl.LoginQueueConfig{MaxQueue: 0, BatchLimit: 3, MaxLevels: 3, SweepBudget: 2, WaitTicks: 50}},
		{"negative batch limit", impl.LoginQueueConfig{MaxQueue: 4, BatchLimit: -1, MaxLevels: 3, SweepBudget: 2, WaitTicks: 50}},
		{"zero priority levels", impl.LoginQueueConfig{MaxQueue: 4, BatchLimit: 3, MaxLevels: 0, SweepBudget: 2, WaitTicks: 50}},
		{"zero sweep budget", impl.LoginQueueConfig{MaxQueue: 4, BatchLimit: 3, MaxLevels: 3, SweepBudget: 0, WaitTicks: 50}},
		{"negative wait window", impl.LoginQueueConfig{MaxQueue: 4, BatchLimit: 3, MaxLevels: 3, SweepBudget: 2, WaitTicks: -5}},
	}
	for _, testCase := range cases {
		if err := queue.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := queue.Config(); got != cfg {
		t.Fatalf("Config() after the rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := queue.Generation(); got != 1 {
		t.Fatalf("Generation() after the rejected configurations = %d, want 1", got)
	}
	if got := queue.Revision(); got != 0 {
		t.Fatalf("Revision() after the rejected configurations = %d, want 0", got)
	}
	wider := cfg
	wider.BatchLimit = 5
	if err := queue.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := queue.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := queue.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestEnqueueOrdersByPriority(t *testing.T) {
	queue := newLoginQueue(t, testQueueConfig())
	if err := queue.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	third := enqueuePlayer(t, queue, "player-c", 1)
	first := enqueuePlayer(t, queue, "player-b", 2)
	second := enqueuePlayer(t, queue, "player-a", 1)
	if first.Sequence != 1 || second.Sequence != 2 || third.Sequence != 3 {
		t.Fatalf("ticket sequences = %d/%d/%d, want 1, 2 and 3 in arrival order", first.Sequence, second.Sequence, third.Sequence)
	}
	if got := queuePlayers(t, queue); len(got) != 3 || got[0] != "player-c" || got[1] != "player-b" || got[2] != "player-a" {
		t.Fatalf("Queue() = %+v, want player-b first, then player-c and player-a", got)
	}
	if position, ok := queue.Position(third.TicketID); !ok || position != 3 {
		t.Fatalf("Position(player-a) = %d/%v, want 3", position, ok)
	}
	if position, ok := queue.Position(first.TicketID); !ok || position != 1 {
		t.Fatalf("Position(player-b) = %d/%v, want 1", position, ok)
	}
	waiting := queue.Tickets()
	if len(waiting) != 3 || waiting[0].PlayerID != "player-c" || waiting[1].PlayerID != "player-b" || waiting[2].PlayerID != "player-a" {
		t.Fatalf("Tickets() = %+v, want player-b, player-c and player-a in queue order", waiting)
	}
	if oldest, ok := queue.Oldest(); !ok || oldest.PlayerID != "player-c" {
		t.Fatalf("Oldest() = %+v/%v, want player-c", oldest, ok)
	}
	if _, err := queue.Enqueue("player-c", 1); !errors.Is(err, impl.ErrTicketExists) {
		t.Fatalf("duplicate Enqueue = %v, want ErrTicketExists", err)
	}
	stats := queue.Stats()
	if stats.Queued != 3 || stats.Issued != 3 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want three waiters and one rejection", stats)
	}
	if err := queue.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want the queue order to agree with the ticket table", err)
	}
}

func TestAdmitBatchReleasesWaitingPlayers(t *testing.T) {
	queue := newLoginQueue(t, testQueueConfig())
	if err := queue.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	enqueuePlayer(t, queue, "player-a", 1)
	enqueuePlayer(t, queue, "player-b", 2)
	enqueuePlayer(t, queue, "player-c", 1)
	enqueuePlayer(t, queue, "player-d", 1)
	batch := openQueueBatch(t, queue, "batch-a", 2)
	if batch.Capacity != 2 || batch.Admitted != 0 || batch.Sealed || batch.Generation != 1 || batch.Revision != 5 {
		t.Fatalf("OpenBatch = %+v, want an empty batch of two at revision 5", batch)
	}
	if _, err := queue.Admit("batch-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Admit with capacity zero = %v, want ErrInvalidArgument", err)
	}
	report, err := queue.Admit("batch-a", 2)
	if err != nil {
		t.Fatalf("Admit: %v", err)
	}
	if report.Admitted != 2 || report.Remaining != 2 || report.Capacity != 2 || report.Generation != 1 || report.Revision != 6 {
		t.Fatalf("Admit = %+v, want two released and two left at revision 6", report)
	}
	if got := len(queuePlayers(t, queue)); got != 2 {
		t.Fatalf("Queue() holds %d waiters, want 2", got)
	}
	admitted := queue.Admitted("batch-a")
	if len(admitted) != 2 {
		t.Fatalf("Admitted(batch-a) = %+v, want two players", admitted)
	}
	seen := map[string]bool{}
	for _, playerID := range admitted {
		seen[playerID] = true
	}
	if !seen["player-a"] || !seen["player-b"] || seen["player-c"] || seen["player-d"] {
		t.Fatalf("Admitted(batch-a) = %+v, want player-a and player-b", admitted)
	}
	stored, ok := queue.Batch("batch-a")
	if !ok || stored.Admitted != 2 || stored.Capacity != 2 || stored.Sealed {
		t.Fatalf("Batch(batch-a) = %+v/%v, want two released of two", stored, ok)
	}
	sealed, err := queue.Seal("batch-a")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if !sealed.Sealed {
		t.Fatalf("Seal = %+v, want a sealed batch", sealed)
	}
	if _, err := queue.Admit("batch-a", 1); !errors.Is(err, impl.ErrBatchSealed) {
		t.Fatalf("Admit on a sealed batch = %v, want ErrBatchSealed", err)
	}
	stats := queue.Stats()
	if stats.Queued != 2 || stats.Admitted != 2 || stats.Sealed != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want two released, two left and two rejections", stats)
	}
}

func TestWithdrawAndPosition(t *testing.T) {
	queue := newLoginQueue(t, testQueueConfig())
	if err := queue.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	enqueuePlayer(t, queue, "player-a", 1)
	priority := enqueuePlayer(t, queue, "player-b", 3)
	tail := enqueuePlayer(t, queue, "player-c", 1)
	if position, ok := queue.Position(priority.TicketID); !ok || position != 1 {
		t.Fatalf("Position(player-b) = %d/%v, want 1", position, ok)
	}
	withdrawn, err := queue.Withdraw(tail.TicketID)
	if err != nil {
		t.Fatalf("Withdraw: %v", err)
	}
	if withdrawn.PlayerID != "player-c" || withdrawn.TicketID != tail.TicketID {
		t.Fatalf("Withdraw = %+v, want player-c", withdrawn)
	}
	if got := queuePlayers(t, queue); len(got) != 2 || got[0] != "player-b" || got[1] != "player-a" {
		t.Fatalf("Queue() = %+v, want player-b then player-a", got)
	}
	if position, ok := queue.Position(priority.TicketID); !ok || position != 1 {
		t.Fatalf("Position(player-b) = %d/%v, want 1", position, ok)
	}
	if _, err := queue.Withdraw(tail.TicketID); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("repeated Withdraw = %v, want ErrTicketMissing", err)
	}
	if err := func() error { _, err := queue.Withdraw(""); return err }(); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Withdraw with an empty ticket = %v, want ErrInvalidArgument", err)
	}
	if _, ok := queue.Position(tail.TicketID); ok {
		t.Fatal("Position still reports the withdrawn ticket")
	}
	again := enqueuePlayer(t, queue, "player-c", 1)
	if again.Sequence != 4 || again.Revision != 4 {
		t.Fatalf("Enqueue after the withdrawal = %+v, want sequence 4 at revision 4", again)
	}
	if position, ok := queue.Position(again.TicketID); !ok || position != 3 {
		t.Fatalf("Position(player-c) = %d/%v, want 3", position, ok)
	}
	stats := queue.Stats()
	if stats.Queued != 3 || stats.Withdrawn != 1 || stats.Issued != 4 {
		t.Fatalf("Stats() = %+v, want one withdrawal and three waiters", stats)
	}
}

func TestBatchQueriesAndCounters(t *testing.T) {
	queue := newLoginQueue(t, testQueueConfig())
	if err := queue.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	enqueuePlayer(t, queue, "player-a", 1)
	enqueuePlayer(t, queue, "player-b", 2)
	enqueuePlayer(t, queue, "player-c", 1)
	openQueueBatch(t, queue, "batch-b", 2)
	openQueueBatch(t, queue, "batch-a", 3)
	batches := queue.Batches()
	if len(batches) != 2 || batches[0].BatchID != "batch-a" || batches[1].BatchID != "batch-b" {
		t.Fatalf("Batches() = %+v, want batch-a then batch-b", batches)
	}
	if batches[0].Capacity != 3 || batches[1].Capacity != 2 {
		t.Fatalf("Batches() = %+v, want capacities three and two", batches)
	}
	if stored, ok := queue.Batch("batch-a"); !ok || stored.Capacity != 3 || stored.Admitted != 0 {
		t.Fatalf("Batch(batch-a) = %+v/%v, want an empty batch of three", stored, ok)
	}
	if _, ok := queue.Batch("batch-z"); ok {
		t.Fatal("Batch reported a batch that was never opened")
	}
	if got := queue.Admitted("batch-z"); len(got) != 0 {
		t.Fatalf("Admitted(batch-z) = %+v, want nobody", got)
	}
	report, err := queue.Admit("batch-a", 1)
	if err != nil {
		t.Fatalf("Admit: %v", err)
	}
	if report.Admitted != 1 || report.Remaining != 2 || report.Capacity != 3 {
		t.Fatalf("Admit = %+v, want one released and two left", report)
	}
	if got := queue.Admitted("batch-z"); len(got) != 0 {
		t.Fatalf("Admitted(batch-z) after the admission = %+v, want nobody", got)
	}
	if got := len(queue.Admitted("batch-a")); got != 1 {
		t.Fatalf("Admitted(batch-a) holds %d players, want 1", got)
	}
	stats := queue.Stats()
	if stats.Batches != 2 || stats.Admitted != 1 || stats.Queued != 2 || stats.Issued != 3 {
		t.Fatalf("Stats() = %+v, want two batches, one admission and two waiters", stats)
	}
}

func TestEnqueueRejectsInvalidInput(t *testing.T) {
	queue := newLoginQueue(t, testQueueConfig())
	if err := queue.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	if _, err := queue.Enqueue("", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enqueue with an empty player = %v, want ErrInvalidArgument", err)
	}
	if _, err := queue.Enqueue("player-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enqueue at priority zero = %v, want ErrInvalidArgument", err)
	}
	if _, err := queue.Enqueue("player-a", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enqueue at a negative priority = %v, want ErrInvalidArgument", err)
	}
	if _, err := queue.Enqueue("player-a", 4); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enqueue above the highest priority = %v, want ErrInvalidArgument", err)
	}
	first := enqueuePlayer(t, queue, "player-a", 1)
	if _, err := queue.Enqueue("player-a", 2); !errors.Is(err, impl.ErrTicketExists) {
		t.Fatalf("Enqueue for a waiting player = %v, want ErrTicketExists", err)
	}
	enqueuePlayer(t, queue, "player-b", 2)
	enqueuePlayer(t, queue, "player-c", 3)
	enqueuePlayer(t, queue, "player-d", 1)
	if _, err := queue.Enqueue("player-e", 1); !errors.Is(err, impl.ErrQueueFull) {
		t.Fatalf("Enqueue on a full queue = %v, want ErrQueueFull", err)
	}
	stats := queue.Stats()
	if stats.Rejected != 6 {
		t.Fatalf("Stats().Rejected = %d, want 6", stats.Rejected)
	}
	if stats.Queued != 4 || stats.Issued != 4 {
		t.Fatalf("Stats() = %+v, want four waiting players", stats)
	}
	if position, ok := queue.Position(first.TicketID); !ok || position != 3 {
		t.Fatalf("Position(player-a) = %d/%v, want 3 behind the two higher priorities", position, ok)
	}
}

func TestBatchRejections(t *testing.T) {
	queue := newLoginQueue(t, testQueueConfig())
	if err := queue.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	enqueuePlayer(t, queue, "player-a", 1)
	enqueuePlayer(t, queue, "player-b", 2)
	if _, err := queue.OpenBatch("", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("OpenBatch with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := queue.OpenBatch("batch-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("OpenBatch with capacity zero = %v, want ErrInvalidArgument", err)
	}
	if _, err := queue.OpenBatch("batch-a", 4); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("OpenBatch above the batch limit = %v, want ErrInvalidArgument", err)
	}
	openQueueBatch(t, queue, "batch-a", 2)
	if _, err := queue.OpenBatch("batch-a", 2); !errors.Is(err, impl.ErrBatchExists) {
		t.Fatalf("duplicate OpenBatch = %v, want ErrBatchExists", err)
	}
	if _, err := queue.Admit("batch-z", 1); !errors.Is(err, impl.ErrBatchMissing) {
		t.Fatalf("Admit for an unknown batch = %v, want ErrBatchMissing", err)
	}
	if _, err := queue.Admit("batch-a", 3); !errors.Is(err, impl.ErrBatchFull) {
		t.Fatalf("Admit above the batch capacity = %v, want ErrBatchFull", err)
	}
	report, err := queue.Admit("batch-a", 2)
	if err != nil {
		t.Fatalf("Admit: %v", err)
	}
	if report.Admitted != 2 || report.Remaining != 0 {
		t.Fatalf("Admit = %+v, want both waiters released", report)
	}
	if _, err := queue.Seal("batch-z"); !errors.Is(err, impl.ErrBatchMissing) {
		t.Fatalf("Seal for an unknown batch = %v, want ErrBatchMissing", err)
	}
	if _, err := queue.Seal("batch-a"); err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if _, err := queue.Seal("batch-a"); !errors.Is(err, impl.ErrBatchSealed) {
		t.Fatalf("repeated Seal = %v, want ErrBatchSealed", err)
	}
	if _, err := queue.Admit("batch-a", 1); !errors.Is(err, impl.ErrBatchSealed) {
		t.Fatalf("Admit on a sealed batch = %v, want ErrBatchSealed", err)
	}
	stats := queue.Stats()
	if stats.Rejected != 9 {
		t.Fatalf("Stats().Rejected = %d, want 9", stats.Rejected)
	}
	if stats.Queued != 0 || stats.Admitted != 2 || stats.Sealed != 1 {
		t.Fatalf("Stats() = %+v, want an empty queue after the release", stats)
	}
}

func TestTicketAndClockRejections(t *testing.T) {
	queue := newLoginQueue(t, testQueueConfig())
	if err := queue.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	if err := queue.SetNow(900); !errors.Is(err, impl.ErrClockOrder) {
		t.Fatalf("SetNow backwards = %v, want ErrClockOrder", err)
	}
	if got := queue.Now(); got != 1000 {
		t.Fatalf("Now() = %d, want the rejected clock to leave 1000", got)
	}
	ticket := enqueuePlayer(t, queue, "player-a", 1)
	if _, ok := queue.Ticket("ticket-x"); ok {
		t.Fatal("Ticket reported an unknown ticket")
	}
	if _, ok := queue.Position("ticket-x"); ok {
		t.Fatal("Position reported an unknown ticket")
	}
	if _, err := queue.Withdraw("ticket-x"); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("Withdraw for an unknown ticket = %v, want ErrTicketMissing", err)
	}
	if _, err := queue.Withdraw(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Withdraw with an empty ticket = %v, want ErrInvalidArgument", err)
	}
	if _, err := queue.Withdraw(ticket.TicketID); err != nil {
		t.Fatalf("Withdraw: %v", err)
	}
	if _, err := queue.Withdraw(ticket.TicketID); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("repeated Withdraw = %v, want ErrTicketMissing", err)
	}
	rejoined := enqueuePlayer(t, queue, "player-a", 2)
	if rejoined.Sequence != 2 || rejoined.Priority != 2 {
		t.Fatalf("Enqueue after the withdrawal = %+v, want a fresh ticket at sequence 2", rejoined)
	}
	if _, ok := queue.Oldest(); !ok {
		t.Fatal("Oldest reported no waiter while one player waits")
	}
	stats := queue.Stats()
	if stats.Rejected != 4 || stats.Withdrawn != 1 || stats.Queued != 1 {
		t.Fatalf("Stats() = %+v, want four rejections and one withdrawal", stats)
	}
}

func TestQueueCapacityEnforced(t *testing.T) {
	cfg := testQueueConfig()
	cfg.MaxQueue = 3
	queue := newLoginQueue(t, cfg)
	if err := queue.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	enqueuePlayer(t, queue, "player-a", 1)
	enqueuePlayer(t, queue, "player-b", 1)
	enqueuePlayer(t, queue, "player-c", 2)
	if _, err := queue.Enqueue("player-d", 1); !errors.Is(err, impl.ErrQueueFull) {
		t.Fatalf("Enqueue on a full queue = %v, want ErrQueueFull", err)
	}
	if got := queue.Stats().Queued; got != 3 {
		t.Fatalf("Stats().Queued = %d, want 3", got)
	}
	waiting := queue.Queue()
	if len(waiting) != 3 {
		t.Fatalf("Queue() = %+v, want three waiters", waiting)
	}
	if _, err := queue.Withdraw(waiting[0].TicketID); err != nil {
		t.Fatalf("Withdraw: %v", err)
	}
	if _, err := queue.Enqueue("player-d", 1); err != nil {
		t.Fatalf("Enqueue after a withdrawal: %v", err)
	}
	if got := queue.Stats().Queued; got != 3 {
		t.Fatalf("Stats().Queued = %d, want 3 after the replacement", got)
	}
	stats := queue.Stats()
	if stats.Issued != 4 || stats.Withdrawn != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want four issued tickets and one rejection", stats)
	}
}

func TestSweepStaysWithinBudget(t *testing.T) {
	cfg := testQueueConfig()
	cfg.MaxQueue = 6
	cfg.SweepBudget = 2
	cfg.WaitTicks = 50
	queue := newLoginQueue(t, cfg)
	if err := queue.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	for index := 0; index < 5; index++ {
		enqueuePlayer(t, queue, fmt.Sprintf("player-%d", index), 1)
	}
	if err := queue.SetNow(1030); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	early, err := queue.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if early.Examined != 0 || early.Dropped != 0 || early.BudgetLeft != cfg.SweepBudget || early.Generation != 1 || early.Revision != 5 {
		t.Fatalf("Sweep before the wait window = %+v, want no change at generation 1", early)
	}
	if err := queue.SetNow(1100); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	first, err := queue.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if first.Examined != 2 || first.Dropped != 2 || first.BudgetLeft != 0 || first.Generation != 2 || first.Revision != 6 {
		t.Fatalf("first Sweep = %+v, want two dropped at generation 2 and revision 6", first)
	}
	second, err := queue.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if second.Examined != 2 || second.Dropped != 2 || second.BudgetLeft != 0 || second.Generation != 3 || second.Revision != 7 {
		t.Fatalf("second Sweep = %+v, want two dropped at generation 3 and revision 7", second)
	}
	third, err := queue.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if third.Examined != 1 || third.Dropped != 1 || third.BudgetLeft != 1 || third.Generation != 4 || third.Revision != 8 {
		t.Fatalf("third Sweep = %+v, want the last waiter dropped at generation 4", third)
	}
	fourth, err := queue.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if fourth.Examined != 0 || fourth.Dropped != 0 || fourth.BudgetLeft != cfg.SweepBudget || fourth.Generation != 4 || fourth.Revision != 8 {
		t.Fatalf("empty Sweep = %+v, want no change at generation 4", fourth)
	}
	if got := queue.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after three changing passes", got)
	}
	if got := queue.Stats().Swept; got != 5 {
		t.Fatalf("Stats().Swept = %d, want 5", got)
	}
	if _, ok := queue.Oldest(); ok {
		t.Fatal("Oldest reported a waiter after the sweep")
	}
}

func TestSnapshotRoundTripKeepsQueue(t *testing.T) {
	cfg := testQueueConfig()
	queue := newLoginQueue(t, cfg)
	if err := queue.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	enqueuePlayer(t, queue, "player-c", 1)
	enqueuePlayer(t, queue, "player-b", 2)
	enqueuePlayer(t, queue, "player-a", 1)
	openQueueBatch(t, queue, "batch-a", 3)
	data, err := queue.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewLoginQueueArbiter(impl.LoginQueueConfig{MaxQueue: 1, BatchLimit: 1, MaxLevels: 1, SweepBudget: 1, WaitTicks: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after the restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after the restore = %d, want 1", got)
	}
	if got := fresh.Revision(); got != 4 {
		t.Fatalf("Revision() after the restore = %d, want 4", got)
	}
	if got := fresh.Now(); got != 1000 {
		t.Fatalf("Now() after the restore = %d, want 1000", got)
	}
	if got := queuePlayers(t, fresh); len(got) != 3 || got[0] != "player-b" || got[1] != "player-c" || got[2] != "player-a" {
		t.Fatalf("Queue() after the restore = %+v, want player-b, player-c and player-a", got)
	}
	if stored, ok := fresh.Batch("batch-a"); !ok || stored.Capacity != 3 || stored.Admitted != 0 || stored.Generation != 1 {
		t.Fatalf("Batch(batch-a) after the restore = %+v/%v, want an empty batch of three", stored, ok)
	}
	if got := fresh.Stats(); got.Queued != 3 || got.Batches != 1 || got.Revision != 4 {
		t.Fatalf("Stats() after the restore = %+v, want three waiters and one batch", got)
	}
	next := enqueuePlayer(t, fresh, "player-d", 3)
	if next.Sequence != 4 || next.Revision != 5 || next.Priority != 3 {
		t.Fatalf("Enqueue after the restore = %+v, want sequence 4 at revision 5", next)
	}
	openQueueBatch(t, fresh, "batch-b", 2)
	report, err := fresh.Admit("batch-b", 1)
	if err != nil {
		t.Fatalf("Admit after the restore: %v", err)
	}
	if report.Admitted != 1 || report.Remaining != 3 {
		t.Fatalf("Admit after the restore = %+v, want one released and three left", report)
	}
	if got := fresh.Stats().Admitted; got != 1 {
		t.Fatalf("Stats().Admitted = %d, want 1", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	queue := newLoginQueue(t, testQueueConfig())
	if err := queue.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	ticket := enqueuePlayer(t, queue, "player-a", 2)
	good, err := queue.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		{},
		[]byte("not-a-login-queue-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for index, payload := range payloads {
		if err := queue.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(payload), err)
		}
		if _, ok := queue.Ticket(ticket.TicketID); !ok {
			t.Fatalf("Ticket after the rejected payload %d is gone, want the live waiter", index)
		}
		if got, ok := queue.Position(ticket.TicketID); !ok || got != 1 {
			t.Fatalf("Position after the rejected payload %d = %d/%v, want 1", index, got, ok)
		}
		if got := queue.Generation(); got != 1 {
			t.Fatalf("Generation() after the rejected payload %d = %d, want 1", index, got)
		}
		if got := queue.Stats().Queued; got != 1 {
			t.Fatalf("Stats().Queued after the rejected payload %d = %d, want 1", index, got)
		}
	}
	next := enqueuePlayer(t, queue, "player-b", 1)
	if next.Revision != 3 || next.Sequence != 2 {
		t.Fatalf("Enqueue after the rejected payloads = %+v, want revision 3 and sequence 2", next)
	}
	if got := queue.Stats().Rejected; got != 0 {
		t.Fatalf("Stats().Rejected = %d, want the rejected payloads not to count as operations", got)
	}
}

func TestParallelEnqueueDistinctPlayers(t *testing.T) {
	cfg := testQueueConfig()
	cfg.MaxQueue = 8
	queue := newLoginQueue(t, cfg)
	if err := queue.SetNow(1000); err != nil {
		t.Fatalf("SetNow: %v", err)
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(position int) {
			defer wg.Done()
			playerID := fmt.Sprintf("player-%d", position)
			priority := position%cfg.MaxLevels + 1
			if _, err := queue.Enqueue(playerID, priority); err != nil {
				failures <- fmt.Errorf("Enqueue(%s, %d): %w", playerID, priority, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel enqueue: %v", err)
	}
	for index := 0; index < 6; index++ {
		playerID := fmt.Sprintf("player-%d", index)
		position, ok := queue.Position(ticketOf(queue.Tickets(), playerID))
		if !ok || position < 1 || position > 6 {
			t.Fatalf("Position(%s) = %d/%v, want a place between one and six", playerID, position, ok)
		}
	}
	stats := queue.Stats()
	if stats.Queued != 6 || stats.Issued != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent waiters", stats)
	}
	if err := queue.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want the queue order to agree with the ticket table", err)
	}
}

func ticketOf(tickets []impl.QueueTicket, playerID string) string {
	for _, ticket := range tickets {
		if ticket.PlayerID == playerID {
			return ticket.TicketID
		}
	}
	return ""
}
