package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-game-dev-15"
)

func finisherConfig() impl.FinisherConfig {
	return impl.FinisherConfig{
		ThresholdPercent: 25,
		InterruptBudget:  100,
		MaxFrames:        30,
		CooldownFrames:   8,
		MaxSessions:      3,
	}
}

func newWarden(t *testing.T) *impl.FinisherSyncWarden {
	t.Helper()
	warden, err := impl.NewFinisherSyncWarden(finisherConfig())
	if err != nil {
		t.Fatalf("new warden: %v", err)
	}
	return warden
}

func beginFinisher(t *testing.T, warden *impl.FinisherSyncWarden, id, attacker, target string) impl.FinisherSession {
	t.Helper()
	session, existing, err := warden.Begin(impl.FinisherRequest{
		SessionID:   id,
		AttackerID:  attacker,
		TargetID:    target,
		TargetHP:    20,
		TargetMaxHP: 100,
		TargetState: "finishable",
	})
	if err != nil {
		t.Fatalf("begin %s: %v", id, err)
	}
	if existing {
		t.Fatalf("session %s reported existing", id)
	}
	return session
}

func TestNewRejectsZeroThreshold(t *testing.T) {
	cfg := finisherConfig()
	cfg.ThresholdPercent = 0
	if _, err := impl.NewFinisherSyncWarden(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig, got %v", err)
	}
}

func TestNewRejectsZeroBudget(t *testing.T) {
	cfg := finisherConfig()
	cfg.InterruptBudget = 0
	if _, err := impl.NewFinisherSyncWarden(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig, got %v", err)
	}
}

func TestBeginBelowThresholdLocks(t *testing.T) {
	warden := newWarden(t)
	session := beginFinisher(t, warden, "f1", "a1", "t1")
	if session.State != "locked" || session.BudgetRemaining != 100 || session.TargetHPAtStart != 20 {
		t.Fatalf("unexpected session %+v", session)
	}
}

func TestBeginAboveThresholdRejected(t *testing.T) {
	warden := newWarden(t)
	_, _, err := warden.Begin(impl.FinisherRequest{
		SessionID:   "f1",
		AttackerID:  "a1",
		TargetID:    "t1",
		TargetHP:    40,
		TargetMaxHP: 100,
		TargetState: "finishable",
	})
	if !errors.Is(err, impl.ErrNotFinishable) {
		t.Fatalf("want ErrNotFinishable, got %v", err)
	}
}

func TestBeginRequiresFinishableState(t *testing.T) {
	warden := newWarden(t)
	_, _, err := warden.Begin(impl.FinisherRequest{
		SessionID:   "f1",
		AttackerID:  "a1",
		TargetID:    "t1",
		TargetHP:    20,
		TargetMaxHP: 100,
		TargetState: "staggered",
	})
	if !errors.Is(err, impl.ErrNotFinishable) {
		t.Fatalf("want ErrNotFinishable, got %v", err)
	}
}

func TestGenerationIncrements(t *testing.T) {
	warden := newWarden(t)
	first := beginFinisher(t, warden, "f1", "a1", "t1")
	second := beginFinisher(t, warden, "f2", "a2", "t2")
	if second.Generation != first.Generation+1 {
		t.Fatalf("generations %d then %d", first.Generation, second.Generation)
	}
}

func TestExternalDamageReducesBudget(t *testing.T) {
	warden := newWarden(t)
	beginFinisher(t, warden, "f1", "a1", "t1")
	session, err := warden.ExternalDamage("f1", 40)
	if err != nil {
		t.Fatalf("external damage: %v", err)
	}
	if session.State != "locked" || session.BudgetRemaining != 60 || session.BudgetUsed != 40 {
		t.Fatalf("unexpected session %+v", session)
	}
}

func TestExternalDamageOverBudgetInterrupts(t *testing.T) {
	warden := newWarden(t)
	beginFinisher(t, warden, "f1", "a1", "t1")
	session, err := warden.ExternalDamage("f1", 101)
	if err != nil {
		t.Fatalf("external damage: %v", err)
	}
	if session.State != "interrupted" {
		t.Fatalf("state %q, want interrupted", session.State)
	}
	if session.Kill || session.LootOwner != "" {
		t.Fatalf("interrupted session wrote kill or loot: %+v", session)
	}
}

func TestControlInitiatorInterrupts(t *testing.T) {
	warden := newWarden(t)
	beginFinisher(t, warden, "f1", "a1", "t1")
	session, err := warden.ControlInitiator("f1")
	if err != nil {
		t.Fatalf("control initiator: %v", err)
	}
	if session.State != "interrupted" {
		t.Fatalf("state %q, want interrupted", session.State)
	}
}

func TestMaxFramesInterrupts(t *testing.T) {
	warden := newWarden(t)
	beginFinisher(t, warden, "f1", "a1", "t1")
	events := warden.Advance(30)
	session, _ := warden.Session("f1")
	if session.State != "interrupted" || session.ElapsedFrames != 30 {
		t.Fatalf("unexpected session %+v", session)
	}
	if len(events) == 0 {
		t.Fatal("expected interrupt event")
	}
}

func TestCompleteWritesKillAndLoot(t *testing.T) {
	warden := newWarden(t)
	beginFinisher(t, warden, "f1", "a1", "t1")
	warden.Advance(5)
	result, err := warden.Complete("f1")
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if !result.Completed || !result.Kill || result.LootOwner != "a1" || result.Cooldown != 8 {
		t.Fatalf("unexpected result %+v", result)
	}
	if got := warden.Cooldown("a1"); got != 8 {
		t.Fatalf("cooldown %d, want 8", got)
	}
}

func TestCompleteClosedSessionRejected(t *testing.T) {
	warden := newWarden(t)
	beginFinisher(t, warden, "f1", "a1", "t1")
	warden.ControlInitiator("f1")
	if _, err := warden.Complete("f1"); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("want ErrSessionClosed, got %v", err)
	}
}

func TestCooldownBlocksNextBegin(t *testing.T) {
	warden := newWarden(t)
	beginFinisher(t, warden, "f1", "a1", "t1")
	if _, err := warden.Complete("f1"); err != nil {
		t.Fatalf("complete: %v", err)
	}
	_, _, err := warden.Begin(impl.FinisherRequest{
		SessionID:   "f2",
		AttackerID:  "a1",
		TargetID:    "t2",
		TargetHP:    20,
		TargetMaxHP: 100,
		TargetState: "finishable",
	})
	if !errors.Is(err, impl.ErrAttackerCooling) {
		t.Fatalf("want ErrAttackerCooling, got %v", err)
	}
}

func TestSnapshotRestoreKeepsBudget(t *testing.T) {
	warden := newWarden(t)
	beginFinisher(t, warden, "f1", "a1", "t1")
	if _, err := warden.ExternalDamage("f1", 30); err != nil {
		t.Fatalf("external damage: %v", err)
	}
	snap, err := warden.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	restored := newWarden(t)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("restore: %v", err)
	}
	session, ok := restored.Session("f1")
	if !ok || session.BudgetRemaining != 70 || session.State != "locked" {
		t.Fatalf("restored session %+v ok=%v", session, ok)
	}
}

func TestRestoreRejectsCorruptData(t *testing.T) {
	warden := newWarden(t)
	beginFinisher(t, warden, "f1", "a1", "t1")
	if err := warden.Restore([]byte("{}x")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("want ErrBadSnapshot, got %v", err)
	}
	if _, ok := warden.Session("f1"); !ok {
		t.Fatal("session lost after bad restore")
	}
}
