package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-dev-13"
)

func TestAcceptanceEscapeAtLastFrameIsImmediate(t *testing.T) {
	arbiter := newArbiter(t)
	beginThrow(t, arbiter, "last-frame", "a-last", "t-last")
	arbiter.Advance(throwConfig().WindupFrames)
	arbiter.Advance(throwConfig().BaseEscapeWindow - 1)

	session, ok := arbiter.Session("last-frame")
	if !ok || session.State != "grabbed" || session.EscapeWindowRemaining != 1 {
		t.Fatalf("expected last open frame, got %+v ok=%v", session, ok)
	}

	outcome, err := arbiter.SubmitEscape("last-frame")
	if err != nil {
		t.Fatalf("last-frame escape rejected: %v", err)
	}
	if !outcome.Escaped || outcome.ChargesRemaining != 1 {
		t.Fatalf("unexpected escape outcome: %+v", outcome)
	}
	session, ok = arbiter.Session("last-frame")
	if !ok || session.State != "separation" || session.EscapeWindowRemaining != 0 {
		t.Fatalf("escape did not take effect in the same frame: %+v ok=%v", session, ok)
	}
}

func TestAcceptanceEscapeOutsideWindowAlwaysRejected(t *testing.T) {
	arbiter := newArbiter(t)
	beginThrow(t, arbiter, "outside", "a-outside", "t-outside")
	if _, err := arbiter.SubmitEscape("outside"); !errors.Is(err, impl.ErrNotGrabbed) {
		t.Fatalf("pre-grab escape: %v", err)
	}
	arbiter.Advance(throwConfig().WindupFrames + throwConfig().BaseEscapeWindow)
	if _, err := arbiter.SubmitEscape("outside"); !errors.Is(err, impl.ErrEscapeWindowClosed) {
		t.Fatalf("post-window escape: %v", err)
	}
	for i := 0; i < 1000; i++ {
		session, _ := arbiter.Session("outside")
		if _, err := arbiter.SubmitEscape("outside"); !errors.Is(err, impl.ErrEscapeWindowClosed) {
			t.Fatalf("post-window rejection %d: %v", i, err)
		}
		after, _ := arbiter.Session("outside")
		if after.State != session.State || after.EscapeWindowRemaining != session.EscapeWindowRemaining {
			t.Fatalf("rejected escape mutated state: before=%+v after=%+v", session, after)
		}
	}
	if _, err := arbiter.SubmitEscape("missing"); !errors.Is(err, impl.ErrUnknownSession) {
		t.Fatalf("unknown escape: %v", err)
	}
}

func TestAcceptanceThreeThrowGrowthAndDamageExact(t *testing.T) {
	arbiter := newArbiter(t)
	cfg := throwConfig()
	wantWindow := []int{3, 5, 7}
	wantDamage := []int{40, 35, 30}

	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("combo-%d", i+1)
		beginThrow(t, arbiter, id, "a-combo", "t-combo")
		arbiter.Advance(cfg.WindupFrames)
		session, ok := arbiter.Session(id)
		if !ok {
			t.Fatalf("missing session %s", id)
		}
		if session.ComboCount != i+1 || session.EscapeWindowRemaining != wantWindow[i] || session.Damage != wantDamage[i] {
			t.Fatalf("throw %d mismatch: %+v", i+1, session)
		}
		arbiter.Advance(session.EscapeWindowRemaining)
		outcome, err := arbiter.Resolve(id)
		if err != nil {
			t.Fatalf("resolve %d: %v", i+1, err)
		}
		if outcome.ComboCount != i+1 || outcome.Damage != wantDamage[i] {
			t.Fatalf("outcome %d mismatch: %+v", i+1, outcome)
		}
		arbiter.Advance(cfg.CooldownFrames)
	}

	if got := arbiter.TargetCombo("t-combo"); got != 3 {
		t.Fatalf("target combo %d, want 3", got)
	}
}

func TestAcceptanceSnapshotKeepsWindowAndComboForNextThrow(t *testing.T) {
	arbiter := newArbiter(t)
	cfg := throwConfig()
	for i := 0; i < 2; i++ {
		id := fmt.Sprintf("snap-%d", i+1)
		beginThrow(t, arbiter, id, "a-snap", "t-snap")
		arbiter.Advance(cfg.WindupFrames)
		session, _ := arbiter.Session(id)
		arbiter.Advance(session.EscapeWindowRemaining)
		if _, err := arbiter.Resolve(id); err != nil {
			t.Fatalf("resolve %d: %v", i+1, err)
		}
		arbiter.Advance(cfg.CooldownFrames)
	}

	beginThrow(t, arbiter, "snap-3", "a-snap", "t-snap")
	arbiter.Advance(cfg.WindupFrames)
	before, _ := arbiter.Session("snap-3")
	if before.ComboCount != 3 || before.EscapeWindowRemaining != 7 || before.Damage != 30 {
		t.Fatalf("unexpected third throw before snapshot: %+v", before)
	}
	snap, err := arbiter.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	restored, err := impl.NewThrowTechArbiter(cfg)
	if err != nil {
		t.Fatalf("new restored: %v", err)
	}
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("restore: %v", err)
	}
	after, ok := restored.Session("snap-3")
	if !ok || after.ComboCount != 3 || after.EscapeWindowRemaining != 7 || after.Damage != 30 {
		t.Fatalf("snapshot regressed session: %+v ok=%v", after, ok)
	}
	if got := restored.TargetCombo("t-snap"); got != 2 {
		t.Fatalf("snapshot target combo %d, want 2", got)
	}
	restored.Advance(6)
	last, _ := restored.Session("snap-3")
	if last.EscapeWindowRemaining != 1 {
		t.Fatalf("restored window remaining %d, want 1", last.EscapeWindowRemaining)
	}
	outcome, err := restored.SubmitEscape("snap-3")
	if err != nil || !outcome.Escaped {
		t.Fatalf("restored last-frame escape: %+v err=%v", outcome, err)
	}
}

func TestAcceptanceBoundariesAndAtomicRestore(t *testing.T) {
	arbiter := newArbiter(t)
	if _, err := arbiter.Begin(impl.ThrowRequest{}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty request: %v", err)
	}
	beginThrow(t, arbiter, "bound", "a-bound", "t-bound")
	if got := arbiter.Advance(0); len(got) != 0 {
		t.Fatalf("zero advance returned events: %+v", got)
	}
	if got := arbiter.Advance(-1); len(got) != 0 {
		t.Fatalf("negative advance returned events: %+v", got)
	}
	if _, err := arbiter.Begin(impl.ThrowRequest{SessionID: "bound", AttackerID: "a2", TargetID: "t2", TargetGrabbable: true}); !errors.Is(err, impl.ErrDuplicateSession) {
		t.Fatalf("duplicate session: %v", err)
	}
	if _, err := arbiter.Begin(impl.ThrowRequest{SessionID: "busy", AttackerID: "a2", TargetID: "t-bound", TargetGrabbable: true}); !errors.Is(err, impl.ErrTargetBusy) {
		t.Fatalf("busy target: %v", err)
	}
	for _, data := range [][]byte{nil, {}, []byte("::bad::"), []byte(`{"version":1}`), []byte(`{"version":1,"config":{"windup_frames":2},"tick":-1}`)} {
		if err := arbiter.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("bad snapshot %q accepted: %v", data, err)
		}
		if _, ok := arbiter.Session("bound"); !ok {
			t.Fatal("bad restore replaced live state")
		}
	}
}

func TestAcceptanceConcurrentMixedOperations(t *testing.T) {
	arbiter := newArbiter(t)
	cfg := throwConfig()
	const workers = 32
	const iterations = 10

	errorsCh := make(chan error, workers*iterations)
	for iteration := 0; iteration < iterations; iteration++ {
		var beginWG sync.WaitGroup
		var advanceWG sync.WaitGroup
		var resolveWG sync.WaitGroup
		advancePhase := make(chan struct{})
		resolvePhase := make(chan struct{})
		beginWG.Add(workers)
		advanceWG.Add(workers)
		resolveWG.Add(workers)

		for worker := 0; worker < workers; worker++ {
			go func(worker int) {
				id := fmt.Sprintf("c-%d-%d", worker, iteration)
				attacker := fmt.Sprintf("ca-%d-%d", worker, iteration)
				target := fmt.Sprintf("ct-%d-%d", worker, iteration)
				if _, err := arbiter.Begin(impl.ThrowRequest{
					SessionID:       id,
					AttackerID:      attacker,
					TargetID:        target,
					TargetGrabbable: true,
				}); err != nil {
					errorsCh <- err
				}
				beginWG.Done()

				<-advancePhase
				arbiter.Advance(cfg.WindupFrames + cfg.BaseEscapeWindow)
				advanceWG.Done()

				<-resolvePhase
				if _, err := arbiter.Resolve(id); err != nil {
					errorsCh <- err
				}
				if _, err := arbiter.Snapshot(); err != nil {
					errorsCh <- err
				}
				_, _ = arbiter.Session(id)
				_ = arbiter.Cooldown(attacker)
				_ = arbiter.TargetCombo(target)
				_ = arbiter.Stats()
				resolveWG.Done()
			}(worker)
		}
		beginWG.Wait()
		close(advancePhase)
		advanceWG.Wait()
		close(resolvePhase)
		resolveWG.Wait()
	}
	close(errorsCh)
	for err := range errorsCh {
		t.Fatalf("concurrent operation failed: %v", err)
	}
}
