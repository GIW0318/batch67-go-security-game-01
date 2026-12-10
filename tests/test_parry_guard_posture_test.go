package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-parry-guard-posture"
)

func testGuardConfig() impl.GuardConfig {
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

func newGuardBoard(t *testing.T, cfg impl.GuardConfig) *impl.ParryGuardBoard {
	t.Helper()
	return impl.NewParryGuardBoard(cfg)
}

func raiseGuard(t *testing.T, board *impl.ParryGuardBoard, combatantID string, posture int) impl.GuardView {
	t.Helper()
	view, err := board.Raise(combatantID, posture)
	if err != nil {
		t.Fatalf("Raise(%s, %d): %v", combatantID, posture, err)
	}
	return view
}

func beginGuardParry(t *testing.T, board *impl.ParryGuardBoard, combatantID, attackID string) impl.ParryTicket {
	t.Helper()
	ticket, err := board.BeginParry(combatantID, attackID)
	if err != nil {
		t.Fatalf("BeginParry(%s, %s): %v", combatantID, attackID, err)
	}
	return ticket
}

func commitGuardParry(t *testing.T, board *impl.ParryGuardBoard, ticketID string) impl.ParryReceipt {
	t.Helper()
	receipt, err := board.CommitParry(ticketID)
	if err != nil {
		t.Fatalf("CommitParry(%s): %v", ticketID, err)
	}
	return receipt
}

func TestNewGuardBoardStartsEmpty(t *testing.T) {
	cfg := testGuardConfig()
	board := newGuardBoard(t, cfg)
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh board", got)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh board", got)
	}
	stats := board.Stats()
	if stats.Combatants != 0 || stats.Ready != 0 || stats.Broken != 0 || stats.Parries != 0 || stats.Revision != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty board at generation 1", stats)
	}
	if _, ok := board.Guard("alice"); ok {
		t.Fatal("Guard reported a combatant that was never raised")
	}
	if _, ok := board.Posture("alice"); ok {
		t.Fatal("Posture reported a combatant that was never raised")
	}
	if _, ok := board.WindowLeft("alice"); ok {
		t.Fatal("WindowLeft reported a combatant that was never raised")
	}
	if _, ok := board.Streak("alice"); ok {
		t.Fatal("Streak reported a combatant that was never raised")
	}
	if got := board.Guards(); len(got) != 0 {
		t.Fatalf("Guards() = %+v, want none", got)
	}
	if got := board.ParryLog("alice"); len(got) != 0 {
		t.Fatalf("ParryLog(alice) = %+v, want none", got)
	}
	if got := board.Ready(); len(got) != 0 {
		t.Fatalf("Ready() = %+v, want none", got)
	}
	if got := board.BrokenList(); len(got) != 0 {
		t.Fatalf("BrokenList() = %+v, want none", got)
	}
	if board.IsBroken("alice") {
		t.Fatal("IsBroken(alice) = true, want false for an untracked combatant")
	}
	if got := board.ParryCount("alice"); got != 0 {
		t.Fatalf("ParryCount(alice) = %d, want 0", got)
	}
	view := raiseGuard(t, board, "alice", 60)
	if view.CombatantID != "alice" || view.Posture != 60 || view.MaxPosture != 100 || view.Broken || view.Streak != 0 || view.WindowLeft != 8 || view.NextCost != 5 || view.Parries != 0 || view.Revision != 1 {
		t.Fatalf("Raise(alice, 60) = %+v, want 60 posture, an open window and revision 1", view)
	}
	if got := board.Guards(); len(got) != 1 || got[0].CombatantID != "alice" {
		t.Fatalf("Guards() = %+v, want alice", got)
	}
	if got := board.Ready(); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("Ready() = %+v, want alice", got)
	}
	if posture, ok := board.Posture("alice"); !ok || posture != 60 {
		t.Fatalf("Posture(alice) = %d/%v, want 60", posture, ok)
	}
	if left, ok := board.WindowLeft("alice"); !ok || left != 8 {
		t.Fatalf("WindowLeft(alice) = %d/%v, want 8", left, ok)
	}
	stats = board.Stats()
	if stats.Combatants != 1 || stats.Ready != 1 || stats.Broken != 0 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want one standing combatant", stats)
	}
}

func TestConfigureRaisesGeneration(t *testing.T) {
	cfg := testGuardConfig()
	board := newGuardBoard(t, cfg)
	wider := cfg
	wider.MaxCombatants = 12
	wider.MaxLog = 8
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 because configuration is not guard activity", got)
	}
	if err := board.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after two accepted configurations", got)
	}
	raiseGuard(t, board, "alice", 40)
	narrow := cfg
	narrow.MaxCombatants = 1
	if err := board.Configure(narrow); err != nil {
		t.Fatalf("Configure with a narrower combatant bound: %v", err)
	}
	if got := board.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4", got)
	}
	if _, err := board.Raise("bob", 40); !errors.Is(err, impl.ErrCombatantLimit) {
		t.Fatalf("Raise beyond the narrowed combatant bound = %v, want ErrCombatantLimit", err)
	}
	view := raiseGuard(t, board, "alice", 50)
	if view.Posture != 50 || view.Revision != 2 {
		t.Fatalf("Raise of a tracked combatant = %+v, want posture 50 at revision 2", view)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testGuardConfig()
	board := newGuardBoard(t, cfg)
	cases := []struct {
		name string
		cfg  impl.GuardConfig
	}{
		{"zero combatants", impl.GuardConfig{MaxCombatants: 0, MaxPosture: 100, ParryCost: 5, CostStep: 3, ParryWindow: 8, RegenAmount: 6, RecoverTicks: 4, MaxLog: 6, SweepBudget: 2}},
		{"negative posture", impl.GuardConfig{MaxCombatants: 8, MaxPosture: -1, ParryCost: 5, CostStep: 3, ParryWindow: 8, RegenAmount: 6, RecoverTicks: 4, MaxLog: 6, SweepBudget: 2}},
		{"zero parry cost", impl.GuardConfig{MaxCombatants: 8, MaxPosture: 100, ParryCost: 0, CostStep: 3, ParryWindow: 8, RegenAmount: 6, RecoverTicks: 4, MaxLog: 6, SweepBudget: 2}},
		{"zero cost step", impl.GuardConfig{MaxCombatants: 8, MaxPosture: 100, ParryCost: 5, CostStep: 0, ParryWindow: 8, RegenAmount: 6, RecoverTicks: 4, MaxLog: 6, SweepBudget: 2}},
		{"negative window", impl.GuardConfig{MaxCombatants: 8, MaxPosture: 100, ParryCost: 5, CostStep: 3, ParryWindow: -2, RegenAmount: 6, RecoverTicks: 4, MaxLog: 6, SweepBudget: 2}},
		{"zero regen", impl.GuardConfig{MaxCombatants: 8, MaxPosture: 100, ParryCost: 5, CostStep: 3, ParryWindow: 8, RegenAmount: 0, RecoverTicks: 4, MaxLog: 6, SweepBudget: 2}},
		{"zero recover ticks", impl.GuardConfig{MaxCombatants: 8, MaxPosture: 100, ParryCost: 5, CostStep: 3, ParryWindow: 8, RegenAmount: 6, RecoverTicks: 0, MaxLog: 6, SweepBudget: 2}},
		{"zero log budget", impl.GuardConfig{MaxCombatants: 8, MaxPosture: 100, ParryCost: 5, CostStep: 3, ParryWindow: 8, RegenAmount: 6, RecoverTicks: 4, MaxLog: 0, SweepBudget: 2}},
		{"zero sweep budget", impl.GuardConfig{MaxCombatants: 8, MaxPosture: 100, ParryCost: 5, CostStep: 3, ParryWindow: 8, RegenAmount: 6, RecoverTicks: 4, MaxLog: 6, SweepBudget: 0}},
	}
	for _, testCase := range cases {
		if err := board.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := board.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestRaiseHandlesPostureCeiling(t *testing.T) {
	board := newGuardBoard(t, testGuardConfig())
	first := raiseGuard(t, board, "alice", 40)
	if first.Posture != 40 || first.WindowLeft != 8 || first.Revision != 1 {
		t.Fatalf("Raise = %+v, want posture 40 and an open window at revision 1", first)
	}
	second := raiseGuard(t, board, "alice", 70)
	if second.Posture != 70 || second.Streak != 0 || second.WindowLeft != 8 || second.Revision != 2 {
		t.Fatalf("raised combatant = %+v, want posture 70 and a refilled window at revision 2", second)
	}
	lower := raiseGuard(t, board, "alice", 30)
	if lower.Posture != 70 || lower.Revision != 3 {
		t.Fatalf("Raise below the current posture = %+v, want posture kept at 70", lower)
	}
	capped := raiseGuard(t, board, "alice", 150)
	if capped.Posture != 100 || capped.MaxPosture != 100 || capped.Revision != 4 {
		t.Fatalf("Raise above the ceiling = %+v, want posture capped at 100", capped)
	}
	stats := board.Stats()
	if stats.Combatants != 1 || stats.Ready != 1 || stats.Rejected != 0 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want one standing combatant at revision 4", stats)
	}
}

func TestConsecutiveParryCostRises(t *testing.T) {
	board := newGuardBoard(t, testGuardConfig())
	raiseGuard(t, board, "alice", 100)
	first := commitGuardParry(t, board, beginGuardParry(t, board, "alice", "attack-1").TicketID)
	if first.Cost != 5 || first.Posture != 95 || first.Streak != 1 || first.Broken || first.Revision != 1 {
		t.Fatalf("first parry = %+v, want cost 5 leaving posture 95 at revision 1", first)
	}
	if left, _ := board.WindowLeft("alice"); left != 7 {
		t.Fatalf("WindowLeft(alice) = %d, want 7", left)
	}
	second := commitGuardParry(t, board, beginGuardParry(t, board, "alice", "attack-2").TicketID)
	if second.Cost != 8 || second.Posture != 87 || second.Streak != 2 || second.Revision != 2 {
		t.Fatalf("second parry = %+v, want cost 8 leaving posture 87 at revision 2", second)
	}
	third := commitGuardParry(t, board, beginGuardParry(t, board, "alice", "attack-3").TicketID)
	if third.Cost != 11 || third.Posture != 76 || third.Streak != 3 || third.Revision != 3 {
		t.Fatalf("third parry = %+v, want cost 11 leaving posture 76 at revision 3", third)
	}
	view, ok := board.Guard("alice")
	if !ok || view.NextCost != 14 || view.WindowLeft != 5 || view.Parries != 3 {
		t.Fatalf("Guard(alice) = %+v/%v, want a next cost of 14 and five window slots", view, ok)
	}
	entries := board.ParryLog("alice")
	if len(entries) != 3 {
		t.Fatalf("ParryLog(alice) = %+v, want three entries", entries)
	}
	for index, entry := range entries {
		if entry.Sequence != uint64(index+1) || entry.AttackID != fmt.Sprintf("attack-%d", index+1) {
			t.Fatalf("ParryLog entry %d = %+v, want sequence %d for attack-%d", index, entry, index+1, index+1)
		}
	}
	if entries[0].Cost != 5 || entries[1].Cost != 8 || entries[2].Cost != 11 || entries[2].Posture != 76 {
		t.Fatalf("ParryLog costs = %+v, want the rising cost curve and posture 76", entries)
	}
	stats := board.Stats()
	if stats.Parries != 3 || stats.PostureSpent != 24 || stats.Rejected != 0 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want three parries spending 24 posture", stats)
	}
	if got := board.ParryCount("alice"); got != 3 {
		t.Fatalf("ParryCount(alice) = %d, want 3", got)
	}
}

func TestBreakGuardClosesWindow(t *testing.T) {
	board := newGuardBoard(t, testGuardConfig())
	raiseGuard(t, board, "alice", 100)
	commitGuardParry(t, board, beginGuardParry(t, board, "alice", "attack-1").TicketID)
	view, err := board.BreakGuard("alice")
	if err != nil {
		t.Fatalf("BreakGuard: %v", err)
	}
	if !view.Broken || view.Posture != 0 || view.WindowLeft != 0 || view.Streak != 0 || view.Revision != 3 {
		t.Fatalf("BreakGuard = %+v, want a broken guard at posture 0 and revision 3", view)
	}
	if got := board.BrokenList(); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("BrokenList() = %+v, want alice", got)
	}
	if !board.IsBroken("alice") {
		t.Fatal("IsBroken(alice) = false, want true")
	}
	if _, err := board.BeginParry("alice", "attack-2"); !errors.Is(err, impl.ErrGuardBroken) {
		t.Fatalf("BeginParry on a broken guard = %v, want ErrGuardBroken", err)
	}
	if _, err := board.BreakGuard("alice"); !errors.Is(err, impl.ErrAlreadyBroken) {
		t.Fatalf("second BreakGuard = %v, want ErrAlreadyBroken", err)
	}
	if entries := board.ParryLog("alice"); len(entries) != 1 {
		t.Fatalf("ParryLog(alice) = %+v, want the pre-break parry preserved", entries)
	}
	stats := board.Stats()
	if stats.Breaks != 1 || stats.Broken != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one break and two rejections", stats)
	}
}

func TestRecoverReopensWindow(t *testing.T) {
	board := newGuardBoard(t, testGuardConfig())
	raiseGuard(t, board, "alice", 100)
	if _, err := board.BreakGuard("alice"); err != nil {
		t.Fatalf("BreakGuard: %v", err)
	}
	partial, err := board.Recover("alice", 2)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if !partial.Broken || partial.Posture != 12 || partial.WindowLeft != 0 || partial.Revision != 3 {
		t.Fatalf("partial Recover = %+v, want posture 12 while still broken", partial)
	}
	if _, err := board.BeginParry("alice", "attack-1"); !errors.Is(err, impl.ErrGuardBroken) {
		t.Fatalf("BeginParry during recovery = %v, want ErrGuardBroken", err)
	}
	full, err := board.Recover("alice", 2)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if full.Broken || full.Posture != 24 || full.WindowLeft != 8 || full.Streak != 0 || full.Revision != 4 {
		t.Fatalf("completed Recover = %+v, want a standing guard at posture 24 and an open window", full)
	}
	receipt := commitGuardParry(t, board, beginGuardParry(t, board, "alice", "attack-1").TicketID)
	if receipt.Cost != 5 || receipt.Posture != 19 || receipt.Streak != 1 || receipt.Revision != 5 {
		t.Fatalf("parry after recovery = %+v, want cost 5 leaving posture 19", receipt)
	}
	if _, err := board.Recover("alice", 1); !errors.Is(err, impl.ErrGuardStanding) {
		t.Fatalf("Recover on a standing guard = %v, want ErrGuardStanding", err)
	}
	if _, err := board.Recover("alice", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Recover with zero ticks = %v, want ErrInvalidArgument", err)
	}
	stats := board.Stats()
	if stats.Recoveries != 1 || stats.Breaks != 1 || stats.Parries != 1 {
		t.Fatalf("Stats() = %+v, want one recovery, one break and one parry", stats)
	}
}

func TestRaiseRejectsInvalidInput(t *testing.T) {
	board := newGuardBoard(t, testGuardConfig())
	if _, err := board.Raise("", 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Raise with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Raise("alice", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Raise with zero posture = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Raise("alice", -4); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Raise with negative posture = %v, want ErrInvalidArgument", err)
	}
	raiseGuard(t, board, "alice", 100)
	if _, err := board.BreakGuard("alice"); err != nil {
		t.Fatalf("BreakGuard: %v", err)
	}
	if _, err := board.Raise("alice", 100); !errors.Is(err, impl.ErrGuardBroken) {
		t.Fatalf("Raise on a broken guard = %v, want ErrGuardBroken", err)
	}
	stats := board.Stats()
	if stats.Rejected != 4 || stats.Combatants != 1 || stats.Broken != 1 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want four rejections and revision 2", stats)
	}
}

func TestBeginParryRejectsClosedWindow(t *testing.T) {
	cfg := testGuardConfig()
	cfg.ParryWindow = 3
	cfg.ParryCost = 5
	cfg.CostStep = 2
	board := newGuardBoard(t, cfg)
	raiseGuard(t, board, "alice", 100)
	if _, err := board.BeginParry("", "attack-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginParry with an empty combatant = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.BeginParry("alice", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginParry with an empty attack = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.BeginParry("bob", "attack-1"); !errors.Is(err, impl.ErrCombatantUnknown) {
		t.Fatalf("BeginParry for an unknown combatant = %v, want ErrCombatantUnknown", err)
	}
	first := beginGuardParry(t, board, "alice", "attack-1")
	if first.Cost != 5 {
		t.Fatalf("first ticket = %+v, want cost 5", first)
	}
	if _, err := board.BeginParry("alice", "attack-1"); !errors.Is(err, impl.ErrParryExists) {
		t.Fatalf("BeginParry for an attack already parried = %v, want ErrParryExists", err)
	}
	commitGuardParry(t, board, first.TicketID)
	commitGuardParry(t, board, beginGuardParry(t, board, "alice", "attack-2").TicketID)
	commitGuardParry(t, board, beginGuardParry(t, board, "alice", "attack-3").TicketID)
	if left, _ := board.WindowLeft("alice"); left != 0 {
		t.Fatalf("WindowLeft(alice) = %d, want a closed window", left)
	}
	if _, err := board.BeginParry("alice", "attack-4"); !errors.Is(err, impl.ErrWindowClosed) {
		t.Fatalf("BeginParry after the last window slot = %v, want ErrWindowClosed", err)
	}
	stats := board.Stats()
	if stats.Parries != 3 || stats.PostureSpent != 21 || stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want three parries, 21 posture and five rejections", stats)
	}
}

func TestCommitParryRejectsUnknownTicket(t *testing.T) {
	board := newGuardBoard(t, testGuardConfig())
	if _, err := board.CommitParry(""); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitParry with an empty ticket = %v, want ErrTicketUnknown", err)
	}
	if _, err := board.CommitParry("ticket-404"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitParry with an unknown ticket = %v, want ErrTicketUnknown", err)
	}
	raiseGuard(t, board, "alice", 100)
	ticket := beginGuardParry(t, board, "alice", "attack-1")
	receipt := commitGuardParry(t, board, ticket.TicketID)
	if receipt.Posture != 95 || receipt.Revision != 2 {
		t.Fatalf("CommitParry = %+v, want posture 95 at revision 2", receipt)
	}
	if _, err := board.CommitParry(ticket.TicketID); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("repeated CommitParry = %v, want ErrTicketUnknown", err)
	}
	aborted := beginGuardParry(t, board, "alice", "attack-2")
	if err := board.AbortParry(aborted.TicketID); err != nil {
		t.Fatalf("AbortParry: %v", err)
	}
	if _, err := board.CommitParry(aborted.TicketID); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitParry after an abort = %v, want ErrTicketUnknown", err)
	}
	if posture, _ := board.Posture("alice"); posture != 95 {
		t.Fatalf("Posture(alice) = %d, want 95 after the rejected commits", posture)
	}
	stats := board.Stats()
	if stats.Parries != 1 || stats.PostureSpent != 5 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want one parry and four rejections", stats)
	}
}

func TestCombatantCapacityLimit(t *testing.T) {
	cfg := testGuardConfig()
	cfg.MaxCombatants = 3
	board := newGuardBoard(t, cfg)
	for _, combatantID := range []string{"alpha", "bravo", "charlie"} {
		raiseGuard(t, board, combatantID, 20)
	}
	if _, err := board.Raise("delta", 20); !errors.Is(err, impl.ErrCombatantLimit) {
		t.Fatalf("Raise beyond the combatant bound = %v, want ErrCombatantLimit", err)
	}
	view := raiseGuard(t, board, "alpha", 30)
	if view.Posture != 30 || view.Revision != 4 {
		t.Fatalf("Raise of a tracked combatant at the bound = %+v, want posture 30 at revision 4", view)
	}
	stats := board.Stats()
	if stats.Combatants != 3 || stats.Ready != 3 || stats.Rejected != 1 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want three standing combatants and one rejection", stats)
	}
}

func TestParryLogKeepsNewestEntries(t *testing.T) {
	cfg := testGuardConfig()
	cfg.MaxLog = 4
	cfg.ParryWindow = 8
	cfg.ParryCost = 5
	cfg.CostStep = 1
	board := newGuardBoard(t, cfg)
	raiseGuard(t, board, "alice", 100)
	for index := 1; index <= 6; index++ {
		commitGuardParry(t, board, beginGuardParry(t, board, "alice", fmt.Sprintf("attack-%02d", index)).TicketID)
	}
	entries := board.ParryLog("alice")
	if len(entries) != 4 {
		t.Fatalf("ParryLog(alice) = %+v, want four entries kept by the log budget", entries)
	}
	for offset, entry := range entries {
		sequence := uint64(offset + 3)
		if entry.Sequence != sequence || entry.AttackID != fmt.Sprintf("attack-%02d", sequence) {
			t.Fatalf("ParryLog entry %d = %+v, want sequence %d", offset, entry, sequence)
		}
	}
	if got := board.ParryCount("alice"); got != 6 {
		t.Fatalf("ParryCount(alice) = %d, want the six parries behind the trimmed log", got)
	}
	if posture, _ := board.Posture("alice"); posture != 55 {
		t.Fatalf("Posture(alice) = %d, want 55", posture)
	}
	stats := board.Stats()
	if stats.Truncated != 2 || stats.Parries != 6 || stats.PostureSpent != 45 {
		t.Fatalf("Stats() = %+v, want two trimmed entries and six parries", stats)
	}
	if left, _ := board.WindowLeft("alice"); left != 2 {
		t.Fatalf("WindowLeft(alice) = %d, want 2", left)
	}
}

func TestSnapshotRoundTripKeepsGuard(t *testing.T) {
	cfg := testGuardConfig()
	board := newGuardBoard(t, cfg)
	raiseGuard(t, board, "alice", 90)
	commitGuardParry(t, board, beginGuardParry(t, board, "alice", "attack-1").TicketID)
	raiseGuard(t, board, "bob", 50)
	if _, err := board.BreakGuard("bob"); err != nil {
		t.Fatalf("BreakGuard: %v", err)
	}
	data, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewParryGuardBoard(impl.GuardConfig{
		MaxCombatants: 2,
		MaxPosture:    10,
		ParryCost:     1,
		CostStep:      1,
		ParryWindow:   1,
		RegenAmount:   1,
		RecoverTicks:  1,
		MaxLog:        1,
		SweepBudget:   1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.Revision(); got != 4 {
		t.Fatalf("Revision() after restore = %d, want 4", got)
	}
	alice, ok := fresh.Guard("alice")
	if !ok || alice.Posture != 85 || alice.Streak != 1 || alice.WindowLeft != 7 || alice.Parries != 1 || alice.Broken {
		t.Fatalf("Guard(alice) after restore = %+v/%v, want posture 85 after one parry", alice, ok)
	}
	bob, ok := fresh.Guard("bob")
	if !ok || !bob.Broken || bob.Posture != 0 {
		t.Fatalf("Guard(bob) after restore = %+v/%v, want the broken guard", bob, ok)
	}
	if got := fresh.BrokenList(); len(got) != 1 || got[0] != "bob" {
		t.Fatalf("BrokenList() after restore = %+v, want bob", got)
	}
	receipt := commitGuardParry(t, fresh, beginGuardParry(t, fresh, "alice", "attack-2").TicketID)
	if receipt.Cost != 8 || receipt.Posture != 77 || receipt.Streak != 2 || receipt.Revision != 5 {
		t.Fatalf("parry after restore = %+v, want cost 8 leaving posture 77 at revision 5", receipt)
	}
	stats := fresh.Stats()
	if stats.Combatants != 2 || stats.Parries != 2 || stats.Breaks != 1 || stats.PostureSpent != 13 || stats.Broken != 1 {
		t.Fatalf("Stats() after restore = %+v, want two combatants and two parries", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	board := newGuardBoard(t, testGuardConfig())
	raiseGuard(t, board, "alice", 100)
	commitGuardParry(t, board, beginGuardParry(t, board, "alice", "attack-1").TicketID)
	good, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-guard-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for index, payload := range payloads {
		if err := board.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(payload), err)
		}
		if posture, ok := board.Posture("alice"); !ok || posture != 95 {
			t.Fatalf("Posture(alice) after rejected payload %d = %d/%v, want 95", index, posture, ok)
		}
		if got := board.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", index, got)
		}
		if got := board.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", index, got)
		}
	}
	receipt := commitGuardParry(t, board, beginGuardParry(t, board, "alice", "attack-2").TicketID)
	if receipt.Cost != 8 || receipt.Posture != 87 || receipt.Revision != 3 {
		t.Fatalf("parry after rejected payloads = %+v, want cost 8 leaving posture 87", receipt)
	}
	stats := board.Stats()
	if stats.Combatants != 1 || stats.Parries != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live combatant untouched", stats)
	}
}

func TestParallelCombatantsParryIndependently(t *testing.T) {
	cfg := testGuardConfig()
	cfg.MaxCombatants = 6
	board := newGuardBoard(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(position int) {
			defer wg.Done()
			combatantID := fmt.Sprintf("combatant-%d", position)
			if _, err := board.Raise(combatantID, 60); err != nil {
				failures <- fmt.Errorf("Raise(%s): %w", combatantID, err)
				return
			}
			ticket, err := board.BeginParry(combatantID, fmt.Sprintf("attack-%d", position))
			if err != nil {
				failures <- fmt.Errorf("BeginParry(%s): %w", combatantID, err)
				return
			}
			if _, err := board.CommitParry(ticket.TicketID); err != nil {
				failures <- fmt.Errorf("CommitParry(%s): %w", combatantID, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel combatant: %v", err)
	}
	for index := 0; index < 6; index++ {
		combatantID := fmt.Sprintf("combatant-%d", index)
		view, ok := board.Guard(combatantID)
		if !ok || view.Posture != 55 || view.Streak != 1 || view.WindowLeft != 7 || view.Parries != 1 {
			t.Fatalf("Guard(%s) = %+v/%v, want posture 55 after one parry", combatantID, view, ok)
		}
	}
	stats := board.Stats()
	if stats.Combatants != 6 || stats.Ready != 6 || stats.Parries != 6 || stats.PostureSpent != 30 || stats.Rejected != 0 || stats.Revision != 12 {
		t.Fatalf("Stats() = %+v, want six independent parries at revision 12", stats)
	}
	if got := board.Ready(); len(got) != 6 || got[0] != "combatant-0" || got[5] != "combatant-5" {
		t.Fatalf("Ready() = %+v, want six sorted combatants", got)
	}
}
