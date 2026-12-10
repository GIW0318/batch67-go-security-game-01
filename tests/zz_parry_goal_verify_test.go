package task

// Self-contained regression probes for the reported parry-board defects. They
// only rely on the public implementation API and complement the official
// fifteen cases: atomic rejection of a ticket whose guard broke after Begin,
// log order/window state across save-load, bounded sweep cursor behaviour and
// abort releasing the attack claim.

import (
	"errors"
	"fmt"
	"testing"

	impl "gsb/batch67-go-game-parry-guard-posture"
)

func zzGoalConfig() impl.GuardConfig {
	return impl.GuardConfig{
		MaxCombatants: 8,
		MaxPosture:    100,
		ParryCost:     5,
		CostStep:      3,
		ParryWindow:   8,
		RegenAmount:   6,
		RecoverTicks:  4,
		MaxLog:        6,
		SweepBudget:   2,
	}
}

func zzGoalParry(tb testing.TB, board *impl.ParryGuardBoard, cid, aid string) impl.ParryReceipt {
	tb.Helper()
	ticket, err := board.BeginParry(cid, aid)
	if err != nil {
		tb.Fatalf("BeginParry(%s,%s): %v", cid, aid, err)
	}
	receipt, err := board.CommitParry(ticket.TicketID)
	if err != nil {
		tb.Fatalf("CommitParry(%s): %v", ticket.TicketID, err)
	}
	return receipt
}

func TestZZGoalHeadlineBreakBetweenBeginAndCommit(t *testing.T) {
	board := impl.NewParryGuardBoard(zzGoalConfig())
	if _, err := board.Raise("alice", 100); err != nil {
		t.Fatal(err)
	}
	if first := zzGoalParry(t, board, "alice", "attack-1"); first.Cost != 5 || first.Posture != 95 {
		t.Fatalf("first parry = %+v", first)
	}
	if second := zzGoalParry(t, board, "alice", "attack-2"); second.Cost != 8 || second.Posture != 87 || second.Streak != 2 {
		t.Fatalf("second parry = %+v", second)
	}

	ticket, err := board.BeginParry("alice", "attack-3")
	if err != nil {
		t.Fatalf("third BeginParry: %v", err)
	}
	if ticket.Cost != 11 {
		t.Fatalf("third ticket cost = %d, want 11", ticket.Cost)
	}
	breakView, err := board.BreakGuard("alice")
	if err != nil {
		t.Fatalf("BreakGuard: %v", err)
	}
	if !breakView.Broken || breakView.Posture != 0 || breakView.WindowLeft != 0 || breakView.Streak != 0 {
		t.Fatalf("break view = %+v", breakView)
	}

	if _, err := board.CommitParry(ticket.TicketID); !errors.Is(err, impl.ErrTicketStale) {
		t.Fatalf("stale commit = %v, want ErrTicketStale", err)
	}
	if posture, _ := board.Posture("alice"); posture != 0 {
		t.Fatalf("posture after rejected commit = %d, want 0", posture)
	}
	entries := board.ParryLog("alice")
	if len(entries) != 2 || entries[0].AttackID != "attack-1" || entries[1].AttackID != "attack-2" {
		t.Fatalf("log after rejected commit = %+v", entries)
	}
	if board.ParryCount("alice") != 2 || !board.IsBroken("alice") {
		t.Fatal("count/broken state mismatch")
	}
	if got := board.Ready(); len(got) != 0 {
		t.Fatalf("Ready = %v, want empty", got)
	}
	if got := board.BrokenList(); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("BrokenList = %v, want [alice]", got)
	}
	stats := board.Stats()
	if stats.Parries != 2 || stats.Breaks != 1 || stats.Rejected != 1 || stats.PostureSpent != 13 {
		t.Fatalf("stats = %+v", stats)
	}
	if err := board.Validate(); err != nil {
		t.Fatalf("Validate after stale commit: %v", err)
	}
	if err := board.AbortParry(ticket.TicketID); err != nil {
		t.Fatalf("Abort stale ticket: %v", err)
	}
	if _, err := board.CommitParry(ticket.TicketID); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("commit after abort = %v, want ErrTicketUnknown", err)
	}

	recovered, err := board.Recover("alice", 4)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if recovered.Broken || recovered.Posture != 24 || recovered.WindowLeft != 8 ||
		recovered.Streak != 0 || recovered.NextCost != 5 {
		t.Fatalf("recovered view = %+v", recovered)
	}
	if got := board.Ready(); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("Ready after recovery = %v", got)
	}
	if after := zzGoalParry(t, board, "alice", "attack-3"); after.Cost != 5 || after.Posture != 19 || after.Streak != 1 || after.Broken {
		t.Fatalf("parry in reopened window = %+v", after)
	}
	if err := board.Validate(); err != nil {
		t.Fatalf("Validate after recovery parry: %v", err)
	}
}

func TestZZGoalSnapshotRestoreOrderAndWindow(t *testing.T) {
	cfg := zzGoalConfig()
	cfg.MaxLog = 10
	board := impl.NewParryGuardBoard(cfg)
	if _, err := board.Raise("alice", 100); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		zzGoalParry(t, board, "alice", fmt.Sprintf("attack-%d", i))
	}
	if _, err := board.Raise("bob", 50); err != nil {
		t.Fatal(err)
	}
	if _, err := board.BreakGuard("bob"); err != nil {
		t.Fatal(err)
	}
	data, err := board.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	fresh := impl.NewParryGuardBoard(cfg)
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	entries := fresh.ParryLog("alice")
	if len(entries) != 5 {
		t.Fatalf("restored log len = %d", len(entries))
	}
	for i, entry := range entries {
		if entry.Sequence != uint64(i+1) || entry.AttackID != fmt.Sprintf("attack-%d", i+1) {
			t.Fatalf("restored order shuffled at %d: %+v", i, entry)
		}
	}
	if got := fresh.BrokenList(); len(got) != 1 || got[0] != "bob" {
		t.Fatalf("BrokenList restored = %v", got)
	}
	if got := fresh.Ready(); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("Ready restored = %v", got)
	}
	if err := fresh.Validate(); err != nil {
		t.Fatalf("Validate restored: %v", err)
	}
	if _, err := fresh.BeginParry("alice", "attack-1"); !errors.Is(err, impl.ErrParryExists) {
		t.Fatalf("duplicate after restore = %v, want ErrParryExists", err)
	}
	view, ok := fresh.Guard("alice")
	if !ok || view.Streak != 5 || view.WindowLeft != 3 || view.NextCost != 20 || view.Parries != 5 {
		t.Fatalf("alice view after restore = %+v/%v", view, ok)
	}
	receipt := zzGoalParry(t, fresh, "alice", "attack-6")
	if receipt.Cost != 20 || receipt.Posture != 25 || receipt.Streak != 6 {
		t.Fatalf("post-restore parry = %+v", receipt)
	}
}

func TestZZGoalSweepBudgetCursorWrap(t *testing.T) {
	cfg := zzGoalConfig()
	cfg.MaxCombatants = 100
	cfg.RecoverTicks = 1
	cfg.RegenAmount = 6
	cfg.SweepBudget = 32
	board := impl.NewParryGuardBoard(cfg)
	ids := make([]string, 100)
	for i := range ids {
		ids[i] = fmt.Sprintf("g%03d", i)
		if _, err := board.Raise(ids[i], 100); err != nil {
			t.Fatal(err)
		}
		if _, err := board.BreakGuard(ids[i]); err != nil {
			t.Fatal(err)
		}
	}
	reports := []impl.GuardSweepReport{}
	for range 4 {
		report, err := board.Sweep()
		if err != nil {
			t.Fatal(err)
		}
		reports = append(reports, report)
	}
	want := []impl.GuardSweepReport{
		{Examined: 32, Recovered: 32, Remaining: 68, BudgetLeft: 0, Generation: 2},
		{Examined: 32, Recovered: 32, Remaining: 36, BudgetLeft: 0, Generation: 3},
		{Examined: 32, Recovered: 32, Remaining: 4, BudgetLeft: 0, Generation: 4},
		{Examined: 4, Recovered: 4, Remaining: 0, BudgetLeft: 28, Generation: 5},
	}
	for i, wantReport := range want {
		if reports[i] != wantReport {
			t.Fatalf("sweep %d = %+v, want %+v", i+1, reports[i], wantReport)
		}
	}
	if len(board.Ready()) != 100 || len(board.BrokenList()) != 0 {
		t.Fatal("indexes did not converge after sweep")
	}
	stats := board.Stats()
	if stats.Recoveries != 100 || stats.Breaks != 100 || stats.Generation != 5 {
		t.Fatalf("stats = %+v", stats)
	}
	if err := board.Validate(); err != nil {
		t.Fatalf("Validate after sweeps: %v", err)
	}
}

func TestZZGoalAbortReleasesAttackClaim(t *testing.T) {
	cfg := zzGoalConfig()
	cfg.ParryWindow = 1
	board := impl.NewParryGuardBoard(cfg)
	if _, err := board.Raise("alice", 100); err != nil {
		t.Fatal(err)
	}
	ticket, err := board.BeginParry("alice", "attack-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := board.AbortParry(ticket.TicketID); err != nil {
		t.Fatal(err)
	}
	retry, err := board.BeginParry("alice", "attack-1")
	if err != nil {
		t.Fatalf("re-Begin after abort: %v", err)
	}
	if _, err := board.CommitParry(retry.TicketID); err != nil {
		t.Fatal(err)
	}
	if len(board.Ready()) != 0 {
		t.Fatalf("Ready with a full one-slot window = %v, want empty", board.Ready())
	}
	if _, err := board.BeginParry("alice", "attack-2"); !errors.Is(err, impl.ErrWindowClosed) {
		t.Fatalf("Begin after full window = %v, want ErrWindowClosed", err)
	}
	if posture, _ := board.Posture("alice"); posture != 95 {
		t.Fatalf("posture = %d, want 95", posture)
	}
	if err := board.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestZZGoalSnapshotRestoreExhaustedWindowStillStanding(t *testing.T) {
	cfg := zzGoalConfig()
	cfg.ParryWindow = 1
	board := impl.NewParryGuardBoard(cfg)
	if _, err := board.Raise("alice", 100); err != nil {
		t.Fatal(err)
	}
	zzGoalParry(t, board, "alice", "attack-1")

	windowLeft, ok := board.WindowLeft("alice")
	if !ok || windowLeft != 0 {
		t.Fatalf("WindowLeft = %d/%v, want 0", windowLeft, ok)
	}
	if board.IsBroken("alice") {
		t.Fatal("exhausted window without lethal cost must remain standing")
	}
	if got := board.Ready(); len(got) != 0 {
		t.Fatalf("Ready after exhausted window = %v, want empty", got)
	}

	data, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	fresh := impl.NewParryGuardBoard(cfg)
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore exhausted-window snapshot: %v", err)
	}
	if err := fresh.Validate(); err != nil {
		t.Fatalf("Validate restored exhausted-window board: %v", err)
	}
	view, ok := fresh.Guard("alice")
	if !ok || view.Posture != 95 || view.Streak != 1 || view.WindowLeft != 0 || view.Broken {
		t.Fatalf("restored view = %+v/%v", view, ok)
	}
	if got := fresh.Ready(); len(got) != 0 {
		t.Fatalf("Ready after restore = %v, want empty", got)
	}
	if got := fresh.BrokenList(); len(got) != 0 {
		t.Fatalf("BrokenList after restore = %v, want empty", got)
	}
}

func TestZZGoalAbortStaleTicketKeepsNewWindowClaim(t *testing.T) {
	cfg := zzGoalConfig()
	cfg.ParryWindow = 2
	cfg.RegenAmount = 100
	cfg.RecoverTicks = 1
	board := impl.NewParryGuardBoard(cfg)
	if _, err := board.Raise("alice", 100); err != nil {
		t.Fatal(err)
	}

	staleTicket, err := board.BeginParry("alice", "attack-reuse")
	if err != nil {
		t.Fatalf("old Begin: %v", err)
	}
	if _, err := board.BreakGuard("alice"); err != nil {
		t.Fatalf("BreakGuard: %v", err)
	}
	if _, err := board.Recover("alice", 1); err != nil {
		t.Fatalf("Recover: %v", err)
	}

	zzGoalParry(t, board, "alice", "attack-reuse")
	if err := board.AbortParry(staleTicket.TicketID); err != nil {
		t.Fatalf("Abort stale ticket: %v", err)
	}
	if _, err := board.BeginParry("alice", "attack-reuse"); !errors.Is(err, impl.ErrParryExists) {
		t.Fatalf("duplicate attack after stale abort = %v, want ErrParryExists", err)
	}
	if err := board.Validate(); err != nil {
		t.Fatalf("Validate after stale abort: %v", err)
	}
}
