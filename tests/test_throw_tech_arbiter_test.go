package task

import (
	"errors"
	"fmt"
	"testing"

	impl "gsb/batch67-go-game-dev-13"
)

func throwConfig() impl.ThrowConfig {
	return impl.ThrowConfig{
		WindupFrames:         2,
		BaseEscapeWindow:     3,
		MaxEscapeWindow:      10,
		WindowGrowthPerCombo: 2,
		ThrowDamage:          40,
		DamageStepPerCombo:   5,
		MinThrowDamage:       20,
		CooldownFrames:       6,
		ComboWindowFrames:    20,
		SeparationFrames:     2,
		EscapeCharges:        2,
	}
}

func newArbiter(t *testing.T) *impl.ThrowTechArbiter {
	t.Helper()
	arbiter, err := impl.NewThrowTechArbiter(throwConfig())
	if err != nil {
		t.Fatalf("new arbiter: %v", err)
	}
	return arbiter
}

func beginThrow(t *testing.T, arbiter *impl.ThrowTechArbiter, id, attacker, target string) impl.ThrowSession {
	t.Helper()
	session, err := arbiter.Begin(impl.ThrowRequest{
		SessionID:       id,
		AttackerID:      attacker,
		TargetID:        target,
		TargetGrabbable: true,
	})
	if err != nil {
		t.Fatalf("begin %s: %v", id, err)
	}
	return session
}

func advanceToGrab(t *testing.T, arbiter *impl.ThrowTechArbiter, id string) impl.ThrowSession {
	t.Helper()
	arbiter.Advance(2)
	session, ok := arbiter.Session(id)
	if !ok {
		t.Fatalf("session %s missing", id)
	}
	return session
}

func TestNewRejectsZeroWindup(t *testing.T) {
	cfg := throwConfig()
	cfg.WindupFrames = 0
	if _, err := impl.NewThrowTechArbiter(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig, got %v", err)
	}
}

func TestBeginStartsWindup(t *testing.T) {
	arbiter := newArbiter(t)
	session := beginThrow(t, arbiter, "s1", "a1", "t1")
	if session.State != "windup" || session.WindupRemaining != 2 {
		t.Fatalf("unexpected session %+v", session)
	}
	if got := arbiter.Cooldown("a1"); got != 0 {
		t.Fatalf("cooldown %d, want 0", got)
	}
}

func TestWindupOpensEscapeWindow(t *testing.T) {
	arbiter := newArbiter(t)
	beginThrow(t, arbiter, "s1", "a1", "t1")
	session := advanceToGrab(t, arbiter, "s1")
	if session.State != "grabbed" || session.EscapeWindowRemaining != 3 || session.ComboCount != 1 {
		t.Fatalf("unexpected grabbed session %+v", session)
	}
}

func TestWindowExpiresWithoutEscape(t *testing.T) {
	arbiter := newArbiter(t)
	beginThrow(t, arbiter, "s1", "a1", "t1")
	arbiter.Advance(5)
	session, ok := arbiter.Session("s1")
	if !ok || session.State != "expired" || session.EscapeWindowRemaining != 0 {
		t.Fatalf("session not expired: %+v ok=%v", session, ok)
	}
}

func TestEscapeWithinWindowSucceeds(t *testing.T) {
	arbiter := newArbiter(t)
	beginThrow(t, arbiter, "s1", "a1", "t1")
	advanceToGrab(t, arbiter, "s1")
	outcome, err := arbiter.SubmitEscape("s1")
	if err != nil {
		t.Fatalf("escape: %v", err)
	}
	if !outcome.Escaped || outcome.ChargesRemaining != 1 {
		t.Fatalf("unexpected escape outcome %+v", outcome)
	}
	session, _ := arbiter.Session("s1")
	if session.State != "separation" || session.SeparationRemaining != 2 {
		t.Fatalf("unexpected session after escape %+v", session)
	}
}

func TestResolveAppliesThrowDamage(t *testing.T) {
	arbiter := newArbiter(t)
	beginThrow(t, arbiter, "s1", "a1", "t1")
	arbiter.Advance(5)
	outcome, err := arbiter.Resolve("s1")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if !outcome.Resolved || outcome.Damage != 40 || outcome.ComboCount != 1 {
		t.Fatalf("unexpected outcome %+v", outcome)
	}
	if got := arbiter.Cooldown("a1"); got != 6 {
		t.Fatalf("cooldown %d, want 6", got)
	}
}

func TestResolveRequiresClosedWindow(t *testing.T) {
	arbiter := newArbiter(t)
	beginThrow(t, arbiter, "s1", "a1", "t1")
	advanceToGrab(t, arbiter, "s1")
	if _, err := arbiter.Resolve("s1"); !errors.Is(err, impl.ErrWindowOpen) {
		t.Fatalf("want ErrWindowOpen, got %v", err)
	}
}

func TestSuperArmorImmuneToGrab(t *testing.T) {
	arbiter := newArbiter(t)
	if _, err := arbiter.Begin(impl.ThrowRequest{
		SessionID:        "s1",
		AttackerID:       "a1",
		TargetID:         "t1",
		TargetGrabbable:  true,
		TargetSuperArmor: true,
	}); err != nil {
		t.Fatalf("begin: %v", err)
	}
	arbiter.Advance(2)
	session, _ := arbiter.Session("s1")
	if session.State != "immune" {
		t.Fatalf("state %q, want immune", session.State)
	}
}

func TestNotGrabbableRejected(t *testing.T) {
	arbiter := newArbiter(t)
	if _, err := arbiter.Begin(impl.ThrowRequest{
		SessionID:  "s1",
		AttackerID: "a1",
		TargetID:   "t1",
	}); err != nil {
		t.Fatalf("begin: %v", err)
	}
	arbiter.Advance(2)
	session, _ := arbiter.Session("s1")
	if session.State != "rejected" {
		t.Fatalf("state %q, want rejected", session.State)
	}
}

func TestComboGrowsWindowAndLowersDamage(t *testing.T) {
	arbiter := newArbiter(t)
	beginThrow(t, arbiter, "s1", "a1", "t1")
	arbiter.Advance(5)
	if _, err := arbiter.Resolve("s1"); err != nil {
		t.Fatalf("resolve first: %v", err)
	}
	arbiter.Advance(6)
	beginThrow(t, arbiter, "s2", "a1", "t1")
	session := advanceToGrab(t, arbiter, "s2")
	if session.ComboCount != 2 || session.EscapeWindowRemaining != 5 || session.Damage != 35 {
		t.Fatalf("unexpected second throw %+v", session)
	}
}

func TestComboDamageFloorAndWindowCap(t *testing.T) {
	arbiter := newArbiter(t)
	var last impl.ThrowSession
	for i := 1; i <= 6; i++ {
		beginThrow(t, arbiter, fmt.Sprintf("s%d", i), "a1", "t1")
		last = advanceToGrab(t, arbiter, fmt.Sprintf("s%d", i))
		arbiter.Advance(3)
		if _, err := arbiter.Resolve(fmt.Sprintf("s%d", i)); err != nil {
			t.Fatalf("resolve %d: %v", i, err)
		}
		arbiter.Advance(6)
	}
	if last.ComboCount != 6 || last.EscapeWindowRemaining != 10 || last.Damage != 20 {
		t.Fatalf("unexpected capped session %+v", last)
	}
}

func TestCooldownBlocksNextBegin(t *testing.T) {
	arbiter := newArbiter(t)
	beginThrow(t, arbiter, "s1", "a1", "t1")
	arbiter.Advance(5)
	if _, err := arbiter.Resolve("s1"); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	_, err := arbiter.Begin(impl.ThrowRequest{
		SessionID:       "s2",
		AttackerID:      "a1",
		TargetID:        "t2",
		TargetGrabbable: true,
	})
	if !errors.Is(err, impl.ErrAttackerCooling) {
		t.Fatalf("want ErrAttackerCooling, got %v", err)
	}
}

func TestDuplicateSessionRejected(t *testing.T) {
	arbiter := newArbiter(t)
	beginThrow(t, arbiter, "s1", "a1", "t1")
	_, err := arbiter.Begin(impl.ThrowRequest{
		SessionID:       "s1",
		AttackerID:      "a2",
		TargetID:        "t2",
		TargetGrabbable: true,
	})
	if !errors.Is(err, impl.ErrDuplicateSession) {
		t.Fatalf("want ErrDuplicateSession, got %v", err)
	}
}

func TestSnapshotRestoreKeepsWindow(t *testing.T) {
	arbiter := newArbiter(t)
	beginThrow(t, arbiter, "s1", "a1", "t1")
	advanceToGrab(t, arbiter, "s1")
	snap, err := arbiter.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	restored := newArbiter(t)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("restore: %v", err)
	}
	session, ok := restored.Session("s1")
	if !ok || session.State != "grabbed" || session.EscapeWindowRemaining != 3 {
		t.Fatalf("restored session %+v ok=%v", session, ok)
	}
	outcome, err := restored.SubmitEscape("s1")
	if err != nil || !outcome.Escaped {
		t.Fatalf("escape after restore: %+v err=%v", outcome, err)
	}
}

func TestRestoreRejectsCorruptData(t *testing.T) {
	arbiter := newArbiter(t)
	beginThrow(t, arbiter, "s1", "a1", "t1")
	if err := arbiter.Restore([]byte("::bad::")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("want ErrBadSnapshot, got %v", err)
	}
	if _, ok := arbiter.Session("s1"); !ok {
		t.Fatal("session lost after bad restore")
	}
}
