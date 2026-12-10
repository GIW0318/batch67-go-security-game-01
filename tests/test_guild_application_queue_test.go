package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-guild-application-queue"
)

func guildTestConfig() impl.QueueConfig {
	return impl.QueueConfig{
		MaxApplications: 32,
		MaxPending:      12,
		MaxGuildQueue:   8,
		MaxSeats:        4,
		MaxBatch:        4,
		TerminalKeep:    2,
		PruneBudget:     3,
	}
}

func newGuildQueue(t *testing.T) *impl.GuildApplicationQueue {
	t.Helper()
	return impl.NewGuildApplicationQueue(guildTestConfig())
}

func mustApplyGuild(t *testing.T, q *impl.GuildApplicationQueue, applicationID, guildID, playerID string) impl.Application {
	t.Helper()
	app, err := q.Apply(impl.ApplicationRequest{ApplicationID: applicationID, GuildID: guildID, PlayerID: playerID})
	if err != nil {
		t.Fatalf("Apply(%s, %s, %s): %v", applicationID, guildID, playerID, err)
	}
	return app
}

func mustApproveGuild(t *testing.T, q *impl.GuildApplicationQueue, applicationID string) impl.Application {
	t.Helper()
	app, err := q.Approve(applicationID)
	if err != nil {
		t.Fatalf("Approve(%s): %v", applicationID, err)
	}
	return app
}

func TestNewGuildQueueReportsEmptyState(t *testing.T) {
	q := newGuildQueue(t)
	if got := q.Config(); got != guildTestConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, guildTestConfig())
	}
	if got := q.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := q.TotalCount(); got != 0 {
		t.Fatalf("TotalCount() = %d, want 0", got)
	}
	if got := q.PendingTotal(); got != 0 {
		t.Fatalf("PendingTotal() = %d, want 0", got)
	}
	if got := q.ApprovedTotal(); got != 0 {
		t.Fatalf("ApprovedTotal() = %d, want 0", got)
	}
	if _, ok := q.Application("app-1"); ok {
		t.Fatal("Application reported a record that was never applied")
	}
	if got := q.Queue("guild-1"); len(got) != 0 {
		t.Fatalf("Queue(guild-1) = %+v, want no applications", got)
	}
	if got := q.Members("guild-1"); len(got) != 0 {
		t.Fatalf("Members(guild-1) = %+v, want no members", got)
	}
	if _, err := q.Position("app-1"); !errors.Is(err, impl.ErrApplicationMissing) {
		t.Fatalf("Position(unknown) = %v, want ErrApplicationMissing", err)
	}
	status, err := q.GuildStatus("guild-1")
	if err != nil {
		t.Fatalf("GuildStatus(guild-1): %v", err)
	}
	if status.GuildID != "guild-1" || status.Pending != 0 || status.Approved != 0 || status.Seats != 4 || status.SeatsLeft != 4 || status.OldestSequence != 0 {
		t.Fatalf("GuildStatus(guild-1) = %+v, want an empty guild with four seats", status)
	}
	if got := q.SeatLeft("guild-1"); got != 4 {
		t.Fatalf("SeatLeft(guild-1) = %d, want 4", got)
	}
	if _, ok := q.PlayerGuild("player-a"); ok {
		t.Fatal("PlayerGuild reported a player without a guild")
	}
	stats := q.Stats()
	if stats.Records != 0 || stats.Pending != 0 || stats.Approved != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty queue", stats)
	}
	first := mustApplyGuild(t, q, "app-1", "guild-1", "player-a")
	if first.ApplicationID != "app-1" || first.GuildID != "guild-1" || first.PlayerID != "player-a" {
		t.Fatalf("first application = %+v, want app-1 for player-a in guild-1", first)
	}
	if first.Status != impl.ApplicationPending || first.Sequence != 1 || first.Decision != 0 || first.Generation != 1 {
		t.Fatalf("first application = %+v, want a pending first sequence", first)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	q := newGuildQueue(t)
	base := q.Config()
	invalid := []impl.QueueConfig{
		{MaxApplications: 0, MaxPending: 12, MaxGuildQueue: 8, MaxSeats: 4, MaxBatch: 4, TerminalKeep: 2, PruneBudget: 3},
		{MaxApplications: 32, MaxPending: 0, MaxGuildQueue: 8, MaxSeats: 4, MaxBatch: 4, TerminalKeep: 2, PruneBudget: 3},
		{MaxApplications: 32, MaxPending: 12, MaxGuildQueue: 0, MaxSeats: 4, MaxBatch: 4, TerminalKeep: 2, PruneBudget: 3},
		{MaxApplications: 32, MaxPending: 12, MaxGuildQueue: 13, MaxSeats: 4, MaxBatch: 4, TerminalKeep: 2, PruneBudget: 3},
		{MaxApplications: 32, MaxPending: 12, MaxGuildQueue: 8, MaxSeats: 0, MaxBatch: 4, TerminalKeep: 2, PruneBudget: 3},
		{MaxApplications: 32, MaxPending: 12, MaxGuildQueue: 8, MaxSeats: 4, MaxBatch: 0, TerminalKeep: 2, PruneBudget: 3},
		{MaxApplications: 32, MaxPending: 12, MaxGuildQueue: 8, MaxSeats: 4, MaxBatch: 4, TerminalKeep: -1, PruneBudget: 3},
		{MaxApplications: 32, MaxPending: 12, MaxGuildQueue: 8, MaxSeats: 4, MaxBatch: 4, TerminalKeep: 2, PruneBudget: 0},
	}
	for i, cfg := range invalid {
		if err := q.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := q.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := q.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
}

func TestConfigureAppliesBoundsAndKeepsApplications(t *testing.T) {
	q := newGuildQueue(t)
	mustApplyGuild(t, q, "app-1", "guild-1", "player-a")
	tight := impl.QueueConfig{
		MaxApplications: 16,
		MaxPending:      4,
		MaxGuildQueue:   2,
		MaxSeats:        2,
		MaxBatch:        2,
		TerminalKeep:    1,
		PruneBudget:     1,
	}
	if err := q.Configure(tight); err != nil {
		t.Fatalf("Configure(tight): %v", err)
	}
	if got := q.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := q.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	stored, ok := q.Application("app-1")
	if !ok || stored.Status != impl.ApplicationPending || stored.GuildID != "guild-1" {
		t.Fatalf("Application(app-1) = %+v/%v, want the pending record", stored, ok)
	}
	mustApplyGuild(t, q, "app-2", "guild-1", "player-b")
	if _, err := q.Apply(impl.ApplicationRequest{ApplicationID: "app-3", GuildID: "guild-1", PlayerID: "player-c"}); !errors.Is(err, impl.ErrGuildQueueBudget) {
		t.Fatalf("Apply past the guild queue budget = %v, want ErrGuildQueueBudget", err)
	}
	mustApproveGuild(t, q, "app-1")
	mustApproveGuild(t, q, "app-2")
	if got := q.SeatLeft("guild-1"); got != 0 {
		t.Fatalf("SeatLeft(guild-1) = %d, want the two seats used", got)
	}
	third := mustApplyGuild(t, q, "app-3", "guild-1", "player-c")
	if third.Sequence != 3 || third.Status != impl.ApplicationPending {
		t.Fatalf("application after seats filled = %+v, want a pending sequence three", third)
	}
	if _, err := q.Approve("app-3"); !errors.Is(err, impl.ErrSeatBudget) {
		t.Fatalf("Approve without a free seat = %v, want ErrSeatBudget", err)
	}
}

func TestApplyEnqueuesApplications(t *testing.T) {
	q := newGuildQueue(t)
	first := mustApplyGuild(t, q, "app-1", "guild-1", "player-a")
	second := mustApplyGuild(t, q, "app-2", "guild-2", "player-b")
	if first.Status != impl.ApplicationPending || first.Sequence != 1 || first.Decision != 0 {
		t.Fatalf("first application = %+v, want pending at sequence 1", first)
	}
	if second.Sequence != 2 || second.GuildID != "guild-2" {
		t.Fatalf("second application = %+v, want guild-2 at sequence 2", second)
	}
	queue := q.Queue("guild-1")
	if len(queue) != 1 || queue[0].ApplicationID != "app-1" {
		t.Fatalf("Queue(guild-1) = %+v, want app-1", queue)
	}
	if got := q.PendingCount("guild-1"); got != 1 {
		t.Fatalf("PendingCount(guild-1) = %d, want 1", got)
	}
	position, err := q.Position("app-1")
	if err != nil {
		t.Fatalf("Position(app-1): %v", err)
	}
	if position != 1 {
		t.Fatalf("Position(app-1) = %d, want 1", position)
	}
	status, err := q.GuildStatus("guild-1")
	if err != nil {
		t.Fatalf("GuildStatus(guild-1): %v", err)
	}
	if status.Pending != 1 || status.Approved != 0 || status.Seats != 4 || status.SeatsLeft != 4 || status.OldestSequence != 1 {
		t.Fatalf("GuildStatus(guild-1) = %+v, want one pending application", status)
	}
	status, err = q.GuildStatus("guild-2")
	if err != nil {
		t.Fatalf("GuildStatus(guild-2): %v", err)
	}
	if status.Pending != 1 || status.OldestSequence != 2 {
		t.Fatalf("GuildStatus(guild-2) = %+v, want one pending application at sequence 2", status)
	}
	if got := q.TotalCount(); got != 2 {
		t.Fatalf("TotalCount() = %d, want 2", got)
	}
	if got := q.PendingTotal(); got != 2 {
		t.Fatalf("PendingTotal() = %d, want 2", got)
	}
	if got := q.ApprovedTotal(); got != 0 {
		t.Fatalf("ApprovedTotal() = %d, want 0", got)
	}
	if _, err := q.Apply(impl.ApplicationRequest{ApplicationID: "app-1", GuildID: "guild-3", PlayerID: "player-c"}); !errors.Is(err, impl.ErrApplicationExists) {
		t.Fatalf("duplicate application identifier = %v, want ErrApplicationExists", err)
	}
	if _, err := q.Apply(impl.ApplicationRequest{ApplicationID: "app-3", GuildID: "guild-1", PlayerID: "player-a"}); !errors.Is(err, impl.ErrDuplicateApplication) {
		t.Fatalf("duplicate player and guild = %v, want ErrDuplicateApplication", err)
	}
	for i, req := range []impl.ApplicationRequest{
		{ApplicationID: "", GuildID: "guild-1", PlayerID: "player-c"},
		{ApplicationID: "app-4", GuildID: "", PlayerID: "player-c"},
		{ApplicationID: "app-4", GuildID: "guild-1", PlayerID: ""},
	} {
		if _, err := q.Apply(req); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Apply(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	stats := q.Stats()
	if stats.Records != 2 || stats.Pending != 2 || stats.Approved != 0 || stats.Guilds != 2 || stats.AppliedTotal != 2 {
		t.Fatalf("Stats() = %+v, want two pending applications in two guilds", stats)
	}
}

func TestApplyBatchValidatesAndEnqueues(t *testing.T) {
	q := newGuildQueue(t)
	report, err := q.ApplyBatch([]impl.ApplicationRequest{
		{ApplicationID: "app-1", GuildID: "guild-1", PlayerID: "player-a"},
		{ApplicationID: "app-2", GuildID: "guild-1", PlayerID: "player-b"},
		{ApplicationID: "app-3", GuildID: "guild-1", PlayerID: "player-c"},
	})
	if err != nil {
		t.Fatalf("ApplyBatch(valid): %v", err)
	}
	if report.Accepted != 3 {
		t.Fatalf("ApplyBatch(valid) = %+v, want three accepted", report)
	}
	queue := q.Queue("guild-1")
	if len(queue) != 3 || queue[0].ApplicationID != "app-1" || queue[1].ApplicationID != "app-2" || queue[2].ApplicationID != "app-3" {
		t.Fatalf("Queue(guild-1) = %+v, want the batch in order", queue)
	}
	if queue[0].Sequence != 1 || queue[1].Sequence != 2 || queue[2].Sequence != 3 {
		t.Fatalf("queue sequences = %d, %d, %d, want 1, 2, 3", queue[0].Sequence, queue[1].Sequence, queue[2].Sequence)
	}
	over := make([]impl.ApplicationRequest, 5)
	for i := range over {
		over[i] = impl.ApplicationRequest{ApplicationID: fmt.Sprintf("app-x%d", i), GuildID: "guild-2", PlayerID: fmt.Sprintf("player-x%d", i)}
	}
	if _, err := q.ApplyBatch(over); !errors.Is(err, impl.ErrBatchBudget) {
		t.Fatalf("oversized batch = %v, want ErrBatchBudget", err)
	}
	if _, err := q.ApplyBatch([]impl.ApplicationRequest{
		{ApplicationID: "app-4", GuildID: "guild-2", PlayerID: "player-d"},
		{ApplicationID: "app-4", GuildID: "guild-2", PlayerID: "player-e"},
	}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("batch with a duplicated identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := q.ApplyBatch([]impl.ApplicationRequest{
		{ApplicationID: "app-5", GuildID: "guild-2", PlayerID: "player-f"},
		{ApplicationID: "app-6", GuildID: "guild-2", PlayerID: "player-f"},
	}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("batch with a duplicated player and guild = %v, want ErrInvalidArgument", err)
	}
	if got := q.PendingCount("guild-2"); got != 0 {
		t.Fatalf("PendingCount(guild-2) = %d, want no records from rejected batches", got)
	}
	if got := q.TotalCount(); got != 3 {
		t.Fatalf("TotalCount() = %d, want 3", got)
	}
	if got := q.Stats().AppliedTotal; got != 3 {
		t.Fatalf("AppliedTotal = %d, want 3", got)
	}
}

func TestApproveMovesApplicationIntoMembers(t *testing.T) {
	q := newGuildQueue(t)
	mustApplyGuild(t, q, "app-1", "guild-1", "player-a")
	mustApplyGuild(t, q, "app-2", "guild-1", "player-b")
	first := mustApproveGuild(t, q, "app-1")
	if first.Status != impl.ApplicationApproved || first.Decision != 1 || first.GuildID != "guild-1" {
		t.Fatalf("Approve(app-1) = %+v, want approved at decision 1", first)
	}
	status, err := q.GuildStatus("guild-1")
	if err != nil {
		t.Fatalf("GuildStatus(guild-1): %v", err)
	}
	if status.Pending != 1 || status.Approved != 1 || status.SeatsLeft != 3 {
		t.Fatalf("GuildStatus(guild-1) = %+v, want one approved and one pending", status)
	}
	members := q.Members("guild-1")
	if len(members) != 1 || members[0].ApplicationID != "app-1" {
		t.Fatalf("Members(guild-1) = %+v, want app-1", members)
	}
	if guildID, ok := q.PlayerGuild("player-a"); !ok || guildID != "guild-1" {
		t.Fatalf("PlayerGuild(player-a) = %q/%v, want guild-1", guildID, ok)
	}
	if got := q.SeatLeft("guild-1"); got != 3 {
		t.Fatalf("SeatLeft(guild-1) = %d, want 3", got)
	}
	if _, err := q.Approve("app-1"); !errors.Is(err, impl.ErrApplicationState) {
		t.Fatalf("second Approve(app-1) = %v, want ErrApplicationState", err)
	}
	second := mustApproveGuild(t, q, "app-2")
	if second.Decision != 2 {
		t.Fatalf("Approve(app-2) = %+v, want decision 2", second)
	}
	members = q.Members("guild-1")
	if len(members) != 2 || members[0].ApplicationID != "app-1" || members[1].ApplicationID != "app-2" {
		t.Fatalf("Members(guild-1) = %+v, want app-1 then app-2", members)
	}
	if got := q.ApprovedTotal(); got != 2 {
		t.Fatalf("ApprovedTotal() = %d, want 2", got)
	}
	if got := q.Stats().ApprovedTotal; got != 2 {
		t.Fatalf("Stats().ApprovedTotal = %d, want 2", got)
	}
}

func TestApproveBatchApprovesInOrder(t *testing.T) {
	q := newGuildQueue(t)
	mustApplyGuild(t, q, "app-1", "guild-1", "player-a")
	mustApplyGuild(t, q, "app-2", "guild-1", "player-b")
	mustApplyGuild(t, q, "app-3", "guild-1", "player-c")
	report, err := q.ApproveBatch([]string{"app-1", "app-3"})
	if err != nil {
		t.Fatalf("ApproveBatch: %v", err)
	}
	if report.Approved != 2 {
		t.Fatalf("ApproveBatch = %+v, want two approved", report)
	}
	members := q.Members("guild-1")
	if len(members) != 2 || members[0].ApplicationID != "app-1" || members[1].ApplicationID != "app-3" {
		t.Fatalf("Members(guild-1) = %+v, want app-1 then app-3", members)
	}
	if members[0].Decision != 1 || members[1].Decision != 2 {
		t.Fatalf("member decisions = %d, %d, want 1, 2", members[0].Decision, members[1].Decision)
	}
	if got := q.PendingCount("guild-1"); got != 1 {
		t.Fatalf("PendingCount(guild-1) = %d, want 1", got)
	}
	if got := q.SeatLeft("guild-1"); got != 2 {
		t.Fatalf("SeatLeft(guild-1) = %d, want 2", got)
	}
	if _, err := q.ApproveBatch([]string{"app-2", "app-2"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("batch with a duplicated identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := q.ApproveBatch([]string{"app-2", "app-1", "app-2", "app-3", "app-1"}); !errors.Is(err, impl.ErrBatchBudget) {
		t.Fatalf("oversized approve batch = %v, want ErrBatchBudget", err)
	}
	if _, err := q.ApproveBatch(nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty approve batch = %v, want ErrInvalidArgument", err)
	}
	if _, err := q.ApproveBatch([]string{"app-2", "app-1"}); !errors.Is(err, impl.ErrApplicationState) {
		t.Fatalf("batch with a non-pending application = %v, want ErrApplicationState", err)
	}
	if stored, ok := q.Application("app-2"); !ok || stored.Status != impl.ApplicationPending {
		t.Fatalf("Application(app-2) = %+v/%v, want it still pending", stored, ok)
	}
	report, err = q.ApproveBatch([]string{"app-2"})
	if err != nil {
		t.Fatalf("ApproveBatch(single): %v", err)
	}
	if report.Approved != 1 || q.PendingCount("guild-1") != 0 {
		t.Fatalf("ApproveBatch(single) = %+v, want the last pending application approved", report)
	}
}

func TestQueueKeepsFIFOAndSeekSteps(t *testing.T) {
	q := newGuildQueue(t)
	players := []string{"player-a", "player-b", "player-c", "player-d", "player-e"}
	for i, playerID := range players {
		mustApplyGuild(t, q, fmt.Sprintf("app-%d", i+1), "guild-1", playerID)
	}
	queue := q.Queue("guild-1")
	if len(queue) != 5 {
		t.Fatalf("Queue(guild-1) has %d applications, want 5", len(queue))
	}
	for i, app := range queue {
		if app.ApplicationID != fmt.Sprintf("app-%d", i+1) || app.Sequence != uint64(i+1) {
			t.Fatalf("Queue(guild-1)[%d] = %+v, want app-%d at sequence %d", i, app, i+1, i+1)
		}
	}
	position, err := q.Position("app-3")
	if err != nil {
		t.Fatalf("Position(app-3): %v", err)
	}
	if position != 3 {
		t.Fatalf("Position(app-3) = %d, want 3", position)
	}
	first, err := q.Seek("guild-1", 0, 2)
	if err != nil {
		t.Fatalf("Seek(0, 2): %v", err)
	}
	if len(first) != 2 || first[0].ApplicationID != "app-1" || first[1].ApplicationID != "app-2" {
		t.Fatalf("Seek(0, 2) = %+v, want app-1 and app-2", first)
	}
	second, err := q.Seek("guild-1", 2, 2)
	if err != nil {
		t.Fatalf("Seek(2, 2): %v", err)
	}
	if len(second) != 2 || second[0].ApplicationID != "app-3" || second[1].ApplicationID != "app-4" {
		t.Fatalf("Seek(2, 2) = %+v, want app-3 and app-4", second)
	}
	empty, err := q.Seek("guild-1", 5, 2)
	if err != nil {
		t.Fatalf("Seek(5, 2): %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("Seek(5, 2) = %+v, want no applications", empty)
	}
	if _, err := q.Seek("guild-1", 0, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Seek(0, 0) = %v, want ErrInvalidArgument", err)
	}
	if _, err := q.Seek("guild-1", 0, 5); !errors.Is(err, impl.ErrBatchBudget) {
		t.Fatalf("Seek(0, 5) = %v, want ErrBatchBudget", err)
	}
}

func TestRejectAndWithdrawReleasePending(t *testing.T) {
	q := newGuildQueue(t)
	mustApplyGuild(t, q, "app-1", "guild-1", "player-a")
	mustApplyGuild(t, q, "app-2", "guild-1", "player-b")
	mustApplyGuild(t, q, "app-3", "guild-1", "player-c")
	rejected, err := q.Reject("app-1")
	if err != nil {
		t.Fatalf("Reject(app-1): %v", err)
	}
	if rejected.Status != impl.ApplicationRejected || rejected.Decision != 1 {
		t.Fatalf("Reject(app-1) = %+v, want rejected at decision 1", rejected)
	}
	if _, err := q.Withdraw("app-2", "player-c"); !errors.Is(err, impl.ErrForbidden) {
		t.Fatalf("Withdraw by the wrong player = %v, want ErrForbidden", err)
	}
	withdrawn, err := q.Withdraw("app-2", "player-b")
	if err != nil {
		t.Fatalf("Withdraw(app-2): %v", err)
	}
	if withdrawn.Status != impl.ApplicationWithdrawn || withdrawn.Decision != 2 {
		t.Fatalf("Withdraw(app-2) = %+v, want withdrawn at decision 2", withdrawn)
	}
	queue := q.Queue("guild-1")
	if len(queue) != 1 || queue[0].ApplicationID != "app-3" {
		t.Fatalf("Queue(guild-1) = %+v, want only app-3", queue)
	}
	if got := q.PendingTotal(); got != 1 {
		t.Fatalf("PendingTotal() = %d, want 1", got)
	}
	stats := q.Stats()
	if stats.RejectedTotal != 1 || stats.WithdrawnTotal != 1 || stats.Pending != 1 {
		t.Fatalf("Stats() = %+v, want one rejection and one withdrawal", stats)
	}
	if _, err := q.Approve("app-1"); !errors.Is(err, impl.ErrApplicationState) {
		t.Fatalf("Approve(rejected) = %v, want ErrApplicationState", err)
	}
	if _, err := q.Approve("app-2"); !errors.Is(err, impl.ErrApplicationState) {
		t.Fatalf("Approve(withdrawn) = %v, want ErrApplicationState", err)
	}
	again := mustApplyGuild(t, q, "app-4", "guild-1", "player-b")
	if again.Sequence != 4 || again.Status != impl.ApplicationPending {
		t.Fatalf("reapplication = %+v, want a fresh pending sequence 4", again)
	}
	if got := q.PendingCount("guild-1"); got != 2 {
		t.Fatalf("PendingCount(guild-1) = %d, want 2", got)
	}
}

func TestApplyRejectsInvalidAndBusyPlayers(t *testing.T) {
	q := newGuildQueue(t)
	for i, req := range []impl.ApplicationRequest{
		{ApplicationID: "", GuildID: "guild-1", PlayerID: "player-a"},
		{ApplicationID: "app-1", GuildID: "", PlayerID: "player-a"},
		{ApplicationID: "app-1", GuildID: "guild-1", PlayerID: ""},
	} {
		if _, err := q.Apply(req); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Apply(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	mustApplyGuild(t, q, "app-1", "guild-1", "player-a")
	mustApproveGuild(t, q, "app-1")
	if _, err := q.Apply(impl.ApplicationRequest{ApplicationID: "app-2", GuildID: "guild-2", PlayerID: "player-a"}); !errors.Is(err, impl.ErrPlayerBusy) {
		t.Fatalf("Apply for a player already in a guild = %v, want ErrPlayerBusy", err)
	}
	mustApplyGuild(t, q, "app-3", "guild-1", "player-b")
	if _, err := q.Apply(impl.ApplicationRequest{ApplicationID: "app-4", GuildID: "guild-1", PlayerID: "player-b"}); !errors.Is(err, impl.ErrDuplicateApplication) {
		t.Fatalf("second pending application for the same guild = %v, want ErrDuplicateApplication", err)
	}
	if _, err := q.Apply(impl.ApplicationRequest{ApplicationID: "app-3", GuildID: "guild-2", PlayerID: "player-c"}); !errors.Is(err, impl.ErrApplicationExists) {
		t.Fatalf("duplicate identifier = %v, want ErrApplicationExists", err)
	}
	if got := q.TotalCount(); got != 2 {
		t.Fatalf("TotalCount() = %d, want 2", got)
	}
	if got := q.PendingTotal(); got != 1 {
		t.Fatalf("PendingTotal() = %d, want 1", got)
	}
	if got := q.ApprovedTotal(); got != 1 {
		t.Fatalf("ApprovedTotal() = %d, want 1", got)
	}
}

func TestApproveRejectsNonPendingAndFullSeats(t *testing.T) {
	q := newGuildQueue(t)
	if _, err := q.Approve("app-ghost"); !errors.Is(err, impl.ErrApplicationMissing) {
		t.Fatalf("Approve(unknown) = %v, want ErrApplicationMissing", err)
	}
	mustApplyGuild(t, q, "app-1", "guild-1", "player-a")
	mustApplyGuild(t, q, "app-2", "guild-1", "player-b")
	mustApplyGuild(t, q, "app-3", "guild-1", "player-c")
	mustApplyGuild(t, q, "app-4", "guild-1", "player-d")
	if _, err := q.Reject("app-1"); err != nil {
		t.Fatalf("Reject(app-1): %v", err)
	}
	if _, err := q.Approve("app-1"); !errors.Is(err, impl.ErrApplicationState) {
		t.Fatalf("Approve(rejected) = %v, want ErrApplicationState", err)
	}
	if _, err := q.ApproveBatch([]string{"app-2", "app-1"}); !errors.Is(err, impl.ErrApplicationState) {
		t.Fatalf("batch with a rejected application = %v, want ErrApplicationState", err)
	}
	if stored, ok := q.Application("app-2"); !ok || stored.Status != impl.ApplicationPending {
		t.Fatalf("Application(app-2) = %+v/%v, want it still pending", stored, ok)
	}
	mustApproveGuild(t, q, "app-2")
	mustApproveGuild(t, q, "app-3")
	if got := q.SeatLeft("guild-1"); got != 2 {
		t.Fatalf("SeatLeft(guild-1) = %d, want 2", got)
	}
	mustApproveGuild(t, q, "app-4")
	if got := q.SeatLeft("guild-1"); got != 1 {
		t.Fatalf("SeatLeft(guild-1) = %d, want 1", got)
	}
	mustApplyGuild(t, q, "app-5", "guild-1", "player-e")
	mustApproveGuild(t, q, "app-5")
	if got := q.SeatLeft("guild-1"); got != 0 {
		t.Fatalf("SeatLeft(guild-1) = %d, want the four seats used", got)
	}
	mustApplyGuild(t, q, "app-6", "guild-1", "player-f")
	if _, err := q.Approve("app-6"); !errors.Is(err, impl.ErrSeatBudget) {
		t.Fatalf("Approve without a free seat = %v, want ErrSeatBudget", err)
	}
	if stored, ok := q.Application("app-6"); !ok || stored.Status != impl.ApplicationPending {
		t.Fatalf("Application(app-6) = %+v/%v, want it still pending", stored, ok)
	}
}

func TestPendingGuildAndRecordCapacityLimits(t *testing.T) {
	cfg := impl.QueueConfig{
		MaxApplications: 4,
		MaxPending:      3,
		MaxGuildQueue:   1,
		MaxSeats:        1,
		MaxBatch:        3,
		TerminalKeep:    0,
		PruneBudget:     1,
	}
	q := impl.NewGuildApplicationQueue(cfg)
	mustApplyGuild(t, q, "app-1", "guild-1", "player-a")
	mustApplyGuild(t, q, "app-2", "guild-2", "player-b")
	mustApplyGuild(t, q, "app-3", "guild-3", "player-c")
	if _, err := q.Apply(impl.ApplicationRequest{ApplicationID: "app-4", GuildID: "guild-4", PlayerID: "player-d"}); !errors.Is(err, impl.ErrPendingBudget) {
		t.Fatalf("Apply past the pending budget = %v, want ErrPendingBudget", err)
	}
	mustApproveGuild(t, q, "app-1")
	mustApplyGuild(t, q, "app-4", "guild-4", "player-d")
	if _, err := q.Apply(impl.ApplicationRequest{ApplicationID: "app-5", GuildID: "guild-4", PlayerID: "player-e"}); !errors.Is(err, impl.ErrGuildQueueBudget) {
		t.Fatalf("Apply past the guild queue budget = %v, want ErrGuildQueueBudget", err)
	}
	if _, err := q.Reject("app-2"); err != nil {
		t.Fatalf("Reject(app-2): %v", err)
	}
	if _, err := q.Apply(impl.ApplicationRequest{ApplicationID: "app-5", GuildID: "guild-5", PlayerID: "player-e"}); !errors.Is(err, impl.ErrQueueCapacity) {
		t.Fatalf("Apply past the record capacity = %v, want ErrQueueCapacity", err)
	}
	if got := q.TotalCount(); got != 4 {
		t.Fatalf("TotalCount() = %d, want 4", got)
	}
	if got := q.PendingTotal(); got != 2 {
		t.Fatalf("PendingTotal() = %d, want 2", got)
	}
	if got := q.SeatLeft("guild-1"); got != 0 {
		t.Fatalf("SeatLeft(guild-1) = %d, want 0", got)
	}
	mustApproveGuild(t, q, "app-3")
	mustApproveGuild(t, q, "app-4")
	if got := q.ApprovedTotal(); got != 3 {
		t.Fatalf("ApprovedTotal() = %d, want 3", got)
	}
}

func TestPruneRetainsRecentTerminalRecords(t *testing.T) {
	cfg := guildTestConfig()
	cfg.MaxApplications = 8
	cfg.TerminalKeep = 1
	cfg.PruneBudget = 2
	q := impl.NewGuildApplicationQueue(cfg)
	for i := 1; i <= 4; i++ {
		applicationID := fmt.Sprintf("app-%d", i)
		mustApplyGuild(t, q, applicationID, "guild-1", fmt.Sprintf("player-%d", i))
		if _, err := q.Reject(applicationID); err != nil {
			t.Fatalf("Reject(%s): %v", applicationID, err)
		}
	}
	first, err := q.Prune()
	if err != nil {
		t.Fatalf("Prune(first): %v", err)
	}
	if first.Examined != 2 || first.Removed != 2 || first.Retained != 2 || first.Generation != 1 {
		t.Fatalf("first Prune = %+v, want two removed and two retained", first)
	}
	if got := q.LastPrune(); got != first {
		t.Fatalf("LastPrune() = %+v, want the first pass", got)
	}
	if _, ok := q.Application("app-1"); ok {
		t.Fatal("Application(app-1) survived the first prune")
	}
	if _, ok := q.Application("app-2"); ok {
		t.Fatal("Application(app-2) survived the first prune")
	}
	second, err := q.Prune()
	if err != nil {
		t.Fatalf("Prune(second): %v", err)
	}
	if second.Examined != 1 || second.Removed != 1 || second.Retained != 1 {
		t.Fatalf("second Prune = %+v, want one removed and one retained", second)
	}
	if _, ok := q.Application("app-3"); ok {
		t.Fatal("Application(app-3) survived the second prune")
	}
	third, err := q.Prune()
	if err != nil {
		t.Fatalf("Prune(third): %v", err)
	}
	if third.Examined != 1 || third.Removed != 0 || third.Retained != 1 {
		t.Fatalf("third Prune = %+v, want only the retained record examined", third)
	}
	if _, ok := q.Application("app-4"); !ok {
		t.Fatal("Application(app-4) was removed while inside the retained count")
	}
	if got := q.TotalCount(); got != 1 {
		t.Fatalf("TotalCount() = %d, want 1", got)
	}
	if got := q.Stats().PrunedTotal; got != 3 {
		t.Fatalf("PrunedTotal = %d, want 3", got)
	}
}

func TestSnapshotRestorePreservesQueuesAndSeats(t *testing.T) {
	q := newGuildQueue(t)
	mustApplyGuild(t, q, "app-1", "guild-1", "player-a")
	mustApproveGuild(t, q, "app-1")
	mustApplyGuild(t, q, "app-2", "guild-1", "player-b")
	mustApplyGuild(t, q, "app-3", "guild-1", "player-c")
	if _, err := q.Reject("app-3"); err != nil {
		t.Fatalf("Reject(app-3): %v", err)
	}
	mustApplyGuild(t, q, "app-4", "guild-2", "player-d")
	data, err := q.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	fresh := impl.NewGuildApplicationQueue(impl.QueueConfig{
		MaxApplications: 2,
		MaxPending:      1,
		MaxGuildQueue:   1,
		MaxSeats:        1,
		MaxBatch:        1,
		TerminalKeep:    0,
		PruneBudget:     1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != guildTestConfig() {
		t.Fatalf("Config() after restore = %+v, want the snapshotted bounds", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.TotalCount(); got != 4 {
		t.Fatalf("TotalCount() after restore = %d, want 4", got)
	}
	if got := fresh.PendingTotal(); got != 2 {
		t.Fatalf("PendingTotal() after restore = %d, want 2", got)
	}
	if got := fresh.ApprovedTotal(); got != 1 {
		t.Fatalf("ApprovedTotal() after restore = %d, want 1", got)
	}
	queue := fresh.Queue("guild-1")
	if len(queue) != 1 || queue[0].ApplicationID != "app-2" {
		t.Fatalf("Queue(guild-1) after restore = %+v, want app-2", queue)
	}
	members := fresh.Members("guild-1")
	if len(members) != 1 || members[0].ApplicationID != "app-1" {
		t.Fatalf("Members(guild-1) after restore = %+v, want app-1", members)
	}
	status, err := fresh.GuildStatus("guild-1")
	if err != nil {
		t.Fatalf("GuildStatus(guild-1) after restore: %v", err)
	}
	if status.Pending != 1 || status.Approved != 1 || status.SeatsLeft != 3 {
		t.Fatalf("GuildStatus(guild-1) after restore = %+v, want one pending and one approved", status)
	}
	if guildID, ok := fresh.PlayerGuild("player-a"); !ok || guildID != "guild-1" {
		t.Fatalf("PlayerGuild(player-a) after restore = %q/%v, want guild-1", guildID, ok)
	}
	approved := mustApproveGuild(t, fresh, "app-2")
	if approved.Decision != 2 {
		t.Fatalf("Approve(app-2) after restore = %+v, want decision 2", approved)
	}
	next := mustApplyGuild(t, fresh, "app-5", "guild-1", "player-e")
	if next.Sequence != 5 {
		t.Fatalf("Apply after restore = %+v, want sequence 5", next)
	}
	if err := fresh.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(corrupt) = %v, want ErrBadSnapshot", err)
	}
	if got := fresh.TotalCount(); got != 5 {
		t.Fatalf("TotalCount after rejected restore = %d, want 5", got)
	}
	if got := fresh.PendingTotal(); got != 2 {
		t.Fatalf("PendingTotal after rejected restore = %d, want 2", got)
	}
	if err := fresh.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(nil) = %v, want ErrBadSnapshot", err)
	}
	if got := fresh.ApprovedTotal(); got != 2 {
		t.Fatalf("ApprovedTotal after rejected restores = %d, want 2", got)
	}
}

func TestConcurrentApproveDistinctApplications(t *testing.T) {
	cfg := guildTestConfig()
	cfg.MaxSeats = 8
	cfg.MaxApplications = 16
	cfg.MaxPending = 8
	cfg.MaxGuildQueue = 8
	q := impl.NewGuildApplicationQueue(cfg)
	const count = 6
	for i := 0; i < count; i++ {
		mustApplyGuild(t, q, fmt.Sprintf("app-%d", i), "guild-1", fmt.Sprintf("player-%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			applicationID := fmt.Sprintf("app-%d", index)
			app, err := q.Approve(applicationID)
			if err != nil {
				failures <- fmt.Errorf("Approve(%s): %w", applicationID, err)
				return
			}
			if app.Status != impl.ApplicationApproved {
				failures <- fmt.Errorf("Approve(%s) = %+v, want approved", applicationID, app)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent approve: %v", err)
	}
	if got := q.ApprovedTotal(); got != count {
		t.Fatalf("ApprovedTotal() = %d, want %d", got, count)
	}
	if got := q.PendingTotal(); got != 0 {
		t.Fatalf("PendingTotal() = %d, want 0", got)
	}
	if got := len(q.Members("guild-1")); got != count {
		t.Fatalf("Members(guild-1) has %d rows, want %d", got, count)
	}
	if got := q.SeatLeft("guild-1"); got != 2 {
		t.Fatalf("SeatLeft(guild-1) = %d, want 2", got)
	}
	if got := q.Stats().ApprovedTotal; got != count {
		t.Fatalf("Stats().ApprovedTotal = %d, want %d", got, count)
	}
}
