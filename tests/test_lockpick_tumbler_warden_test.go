package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-dev-20"
)

func defaultLockpickConfig() impl.LockpickConfig {
	return impl.LockpickConfig{ToolAttemptLimit: 100, AlertThreshold: 50}
}

func mustRegisterLock(t *testing.T, w *impl.LockpickTumblerWarden, id string, count, required int) {
	t.Helper()
	if err := w.RegisterLock(id, count, required); err != nil {
		t.Fatalf("RegisterLock(%q, %d, %d) failed: %v", id, count, required, err)
	}
}

func mustRegisterPickTool(t *testing.T, w *impl.LockpickTumblerWarden, id string) {
	t.Helper()
	if err := w.RegisterTool(id); err != nil {
		t.Fatalf("RegisterTool(%q) failed: %v", id, err)
	}
}

func mustBeginPick(t *testing.T, w *impl.LockpickTumblerWarden, lockID, toolID string) {
	t.Helper()
	if err := w.Begin(lockID, toolID); err != nil {
		t.Fatalf("Begin(%q, %q) failed: %v", lockID, toolID, err)
	}
}

func mustPick(t *testing.T, w *impl.LockpickTumblerWarden, lockID string, attemptSeq int) impl.PickResult {
	t.Helper()
	result, err := w.Pick(lockID, attemptSeq)
	if err != nil {
		t.Fatalf("Pick(%q, %d) failed: %v", lockID, attemptSeq, err)
	}
	return result
}

func findPickKind(t *testing.T, w *impl.LockpickTumblerWarden, lockID string, from int, want string) int {
	t.Helper()
	for sequence := from; sequence < from+2000; sequence++ {
		outcome, err := w.PreviewAttempt(lockID, sequence)
		if err != nil {
			t.Fatalf("PreviewAttempt(%q, %d) failed: %v", lockID, sequence, err)
		}
		if outcome.Kind == want {
			return sequence
		}
	}
	t.Fatalf("no %s attempt found for lock %q", want, lockID)
	return 0
}

func TestRegisterLockAndToolValidation(t *testing.T) {
	w := impl.NewLockpickTumblerWarden(defaultLockpickConfig())
	if err := w.RegisterLock("", 3, 2); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank lock error = %v, want ErrInvalidRequest", err)
	}
	if err := w.RegisterLock("vault", 0, 2); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero tumblers error = %v, want ErrInvalidRequest", err)
	}
	if err := w.RegisterLock("vault", 3, 0); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero required offset error = %v, want ErrInvalidRequest", err)
	}
	mustRegisterLock(t, w, "vault", 3, 2)
	if err := w.RegisterLock("vault", 3, 2); !errors.Is(err, impl.ErrLockExists) {
		t.Fatalf("duplicate lock error = %v, want ErrLockExists", err)
	}
	if err := w.RegisterTool(" "); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank tool error = %v, want ErrInvalidRequest", err)
	}
	mustRegisterPickTool(t, w, "pick")
	if err := w.RegisterTool("pick"); !errors.Is(err, impl.ErrToolExists) {
		t.Fatalf("duplicate tool error = %v, want ErrToolExists", err)
	}
	if stats := w.Stats(); stats.Locks != 1 || stats.Tools != 1 {
		t.Fatalf("stats after registration = %+v, want one lock and one tool", stats)
	}
}

func TestBeginRequiresKnownLockAndTool(t *testing.T) {
	w := impl.NewLockpickTumblerWarden(defaultLockpickConfig())
	mustRegisterLock(t, w, "vault", 3, 2)
	mustRegisterPickTool(t, w, "pick")
	if err := w.Begin("ghost", "pick"); !errors.Is(err, impl.ErrLockUnknown) {
		t.Fatalf("unknown lock error = %v, want ErrLockUnknown", err)
	}
	if err := w.Begin("vault", "ghost"); !errors.Is(err, impl.ErrToolUnknown) {
		t.Fatalf("unknown tool error = %v, want ErrToolUnknown", err)
	}
}

func TestPickRequiresActiveSession(t *testing.T) {
	w := impl.NewLockpickTumblerWarden(defaultLockpickConfig())
	mustRegisterLock(t, w, "vault", 3, 2)
	mustRegisterPickTool(t, w, "pick")
	if _, err := w.Pick("vault", 1); !errors.Is(err, impl.ErrNoSession) {
		t.Fatalf("inactive pick error = %v, want ErrNoSession", err)
	}
	if _, err := w.AlertOf("ghost"); !errors.Is(err, impl.ErrLockUnknown) {
		t.Fatalf("unknown alert error = %v, want ErrLockUnknown", err)
	}
	if _, err := w.ToolWear("ghost"); !errors.Is(err, impl.ErrToolUnknown) {
		t.Fatalf("unknown wear error = %v, want ErrToolUnknown", err)
	}
}

func TestAttemptSequenceMustIncrease(t *testing.T) {
	w := impl.NewLockpickTumblerWarden(defaultLockpickConfig())
	mustRegisterLock(t, w, "vault", 3, 10)
	mustRegisterPickTool(t, w, "pick")
	mustBeginPick(t, w, "vault", "pick")
	result := mustPick(t, w, "vault", 2)
	if result.Wear != 1 {
		t.Fatalf("wear after first pick = %d, want 1", result.Wear)
	}
	if _, err := w.Pick("vault", 2); !errors.Is(err, impl.ErrAttemptOrder) {
		t.Fatalf("repeated sequence error = %v, want ErrAttemptOrder", err)
	}
	if _, err := w.Pick("vault", 1); !errors.Is(err, impl.ErrAttemptOrder) {
		t.Fatalf("older sequence error = %v, want ErrAttemptOrder", err)
	}
	if wear, err := w.ToolWear("pick"); err != nil || wear != 1 {
		t.Fatalf("wear after rejected picks = %d, %v, want 1", wear, err)
	}
}

func TestPreviewMatchesAppliedAttempt(t *testing.T) {
	w := impl.NewLockpickTumblerWarden(defaultLockpickConfig())
	mustRegisterLock(t, w, "vault", 3, 3)
	mustRegisterPickTool(t, w, "pick")
	mustBeginPick(t, w, "vault", "pick")
	outcome, err := w.PreviewAttempt("vault", 1)
	if err != nil {
		t.Fatalf("PreviewAttempt failed: %v", err)
	}
	if wear, err := w.ToolWear("pick"); err != nil || wear != 0 {
		t.Fatalf("wear after preview = %d, %v, want 0", wear, err)
	}
	result := mustPick(t, w, "vault", 1)
	if result.Tumbler != outcome.Tumbler || result.Kind != outcome.Kind {
		t.Fatalf("applied result = %+v, want tumbler %d and kind %q", result, outcome.Tumbler, outcome.Kind)
	}
	if outcome.WouldLock {
		if !result.Locked {
			t.Fatalf("applied result = %+v, want the previewed lock", result)
		}
	} else if result.Offset != outcome.NextOffset {
		t.Fatalf("applied offset = %d, want previewed %d", result.Offset, outcome.NextOffset)
	}
}

func TestAdvanceIncrementsOffset(t *testing.T) {
	w := impl.NewLockpickTumblerWarden(defaultLockpickConfig())
	mustRegisterLock(t, w, "vault", 3, 3)
	mustRegisterPickTool(t, w, "pick")
	mustBeginPick(t, w, "vault", "pick")
	sequence := findPickKind(t, w, "vault", 1, "advance")
	outcome, err := w.PreviewAttempt("vault", sequence)
	if err != nil {
		t.Fatalf("PreviewAttempt failed: %v", err)
	}
	result := mustPick(t, w, "vault", sequence)
	if result.Kind != "advance" || result.Offset != outcome.NextOffset || result.Offset == 0 {
		t.Fatalf("advance result = %+v, want offset %d and kind advance", result, outcome.NextOffset)
	}
	if result.Alert != 0 || result.Wear != 1 {
		t.Fatalf("advance result = %+v, want alert 0 and wear 1", result)
	}
}

func TestStuckKeepsOffsetAndRaisesAlert(t *testing.T) {
	w := impl.NewLockpickTumblerWarden(defaultLockpickConfig())
	mustRegisterLock(t, w, "vault", 3, 3)
	mustRegisterPickTool(t, w, "pick")
	mustBeginPick(t, w, "vault", "pick")
	sequence := findPickKind(t, w, "vault", 1, "stuck")
	result := mustPick(t, w, "vault", sequence)
	if result.Kind != "stuck" || result.Offset != 0 {
		t.Fatalf("stuck result = %+v, want kind stuck and offset 0", result)
	}
	if result.Alert != 1 || result.Wear != 1 {
		t.Fatalf("stuck result = %+v, want alert 1 and wear 1", result)
	}
}

func TestReboundResetsOffset(t *testing.T) {
	w := impl.NewLockpickTumblerWarden(defaultLockpickConfig())
	mustRegisterLock(t, w, "vault", 3, 3)
	mustRegisterPickTool(t, w, "pick")
	mustBeginPick(t, w, "vault", "pick")
	advanceSeq := findPickKind(t, w, "vault", 1, "advance")
	advanced := mustPick(t, w, "vault", advanceSeq)
	if advanced.Offset != 1 {
		t.Fatalf("advanced offset = %d, want 1", advanced.Offset)
	}
	reboundSeq := findPickKind(t, w, "vault", advanceSeq+1, "rebound")
	result := mustPick(t, w, "vault", reboundSeq)
	if result.Kind != "rebound" || result.Offset != 0 {
		t.Fatalf("rebound result = %+v, want kind rebound and offset 0", result)
	}
	if result.Alert != 1 || result.Wear != 2 {
		t.Fatalf("rebound result = %+v, want alert 1 and wear 2", result)
	}
}

func TestAllTumblersLockedReportsUnlocked(t *testing.T) {
	w := impl.NewLockpickTumblerWarden(defaultLockpickConfig())
	mustRegisterLock(t, w, "vault", 2, 1)
	mustRegisterPickTool(t, w, "pick")
	mustBeginPick(t, w, "vault", "pick")
	unlocked := false
	for sequence := 1; sequence <= 200; sequence++ {
		result := mustPick(t, w, "vault", sequence)
		if result.Unlocked {
			unlocked = true
			break
		}
	}
	if !unlocked {
		t.Fatalf("lock did not open within 200 attempts")
	}
	locked, err := w.LockedTumblers("vault")
	if err != nil {
		t.Fatalf("LockedTumblers failed: %v", err)
	}
	if locked != 2 {
		t.Fatalf("locked tumblers = %d, want 2", locked)
	}
	if stats := w.Stats(); stats.LocksOpened != 1 {
		t.Fatalf("opened locks = %d, want 1", stats.LocksOpened)
	}
}

func TestToolBreakResetsWholeLock(t *testing.T) {
	cfg := impl.LockpickConfig{ToolAttemptLimit: 1, AlertThreshold: 50}
	w := impl.NewLockpickTumblerWarden(cfg)
	mustRegisterLock(t, w, "vault", 3, 3)
	mustRegisterPickTool(t, w, "pick")
	mustBeginPick(t, w, "vault", "pick")
	result := mustPick(t, w, "vault", 1)
	if !result.Broken {
		t.Fatalf("first pick = %+v, want the tool to break at its limit", result)
	}
	if result.Wear != 1 {
		t.Fatalf("wear = %d, want 1", result.Wear)
	}
	locked, err := w.LockedTumblers("vault")
	if err != nil {
		t.Fatalf("LockedTumblers failed: %v", err)
	}
	if locked != 0 {
		t.Fatalf("locked tumblers after break = %d, want 0", locked)
	}
	if err := w.Begin("vault", "pick"); !errors.Is(err, impl.ErrToolBroken) {
		t.Fatalf("begin with broken tool error = %v, want ErrToolBroken", err)
	}
	if stats := w.Stats(); stats.Breaks != 1 {
		t.Fatalf("breaks = %d, want 1", stats.Breaks)
	}
}

func TestAlertThresholdForcesExit(t *testing.T) {
	cfg := impl.LockpickConfig{ToolAttemptLimit: 100, AlertThreshold: 2}
	w := impl.NewLockpickTumblerWarden(cfg)
	mustRegisterLock(t, w, "vault", 3, 1000)
	mustRegisterPickTool(t, w, "pick")
	mustBeginPick(t, w, "vault", "pick")
	forced := false
	for sequence := 1; sequence <= 100; sequence++ {
		result := mustPick(t, w, "vault", sequence)
		if result.Forced {
			forced = true
			break
		}
	}
	if !forced {
		t.Fatalf("alert threshold did not force an exit within 100 attempts")
	}
	alert, err := w.AlertOf("vault")
	if err != nil {
		t.Fatalf("AlertOf failed: %v", err)
	}
	if alert != 0 {
		t.Fatalf("alert after forced exit = %d, want 0", alert)
	}
	if _, err := w.Pick("vault", 200); !errors.Is(err, impl.ErrNoSession) {
		t.Fatalf("pick after forced exit error = %v, want ErrNoSession", err)
	}
}

func TestLeaveEndsSessionAndClearsAlert(t *testing.T) {
	w := impl.NewLockpickTumblerWarden(defaultLockpickConfig())
	mustRegisterLock(t, w, "vault", 3, 1000)
	mustRegisterPickTool(t, w, "pick")
	mustBeginPick(t, w, "vault", "pick")
	raised := false
	for sequence := 1; sequence <= 100; sequence++ {
		mustPick(t, w, "vault", sequence)
		alert, err := w.AlertOf("vault")
		if err != nil {
			t.Fatalf("AlertOf failed: %v", err)
		}
		if alert > 0 {
			raised = true
			break
		}
	}
	if !raised {
		t.Fatalf("alert was never raised")
	}
	if err := w.Leave("vault"); err != nil {
		t.Fatalf("Leave failed: %v", err)
	}
	alert, err := w.AlertOf("vault")
	if err != nil {
		t.Fatalf("AlertOf failed: %v", err)
	}
	if alert != 0 {
		t.Fatalf("alert after leave = %d, want 0", alert)
	}
	if _, err := w.Pick("vault", 200); !errors.Is(err, impl.ErrNoSession) {
		t.Fatalf("pick after leave error = %v, want ErrNoSession", err)
	}
}

func TestSnapshotRestorePreservesLockedAndWear(t *testing.T) {
	w := impl.NewLockpickTumblerWarden(defaultLockpickConfig())
	mustRegisterLock(t, w, "vault", 2, 1)
	mustRegisterPickTool(t, w, "pick")
	mustBeginPick(t, w, "vault", "pick")
	for sequence := 1; sequence <= 100; sequence++ {
		mustPick(t, w, "vault", sequence)
		locked, err := w.LockedTumblers("vault")
		if err != nil {
			t.Fatalf("LockedTumblers failed: %v", err)
		}
		if locked >= 1 {
			break
		}
	}
	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	wearBefore, err := w.ToolWear("pick")
	if err != nil {
		t.Fatalf("ToolWear failed: %v", err)
	}
	restored := impl.NewLockpickTumblerWarden(defaultLockpickConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	locked, err := restored.LockedTumblers("vault")
	if err != nil {
		t.Fatalf("LockedTumblers failed: %v", err)
	}
	if locked != 1 {
		t.Fatalf("restored locked tumblers = %d, want 1", locked)
	}
	wear, err := restored.ToolWear("pick")
	if err != nil {
		t.Fatalf("ToolWear failed: %v", err)
	}
	if wear != wearBefore {
		t.Fatalf("restored wear = %d, want %d", wear, wearBefore)
	}
	outcome, err := restored.PreviewAttempt("vault", 999)
	if err != nil {
		t.Fatalf("PreviewAttempt failed: %v", err)
	}
	if outcome.Tumbler != 1 {
		t.Fatalf("next tumbler after restore = %d, want 1", outcome.Tumbler)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	w := impl.NewLockpickTumblerWarden(defaultLockpickConfig())
	mustRegisterLock(t, w, "vault", 3, 3)
	mustRegisterPickTool(t, w, "pick")
	mustBeginPick(t, w, "vault", "pick")
	mustPick(t, w, "vault", 1)
	wear, err := w.ToolWear("pick")
	if err != nil {
		t.Fatalf("ToolWear failed: %v", err)
	}
	if err := w.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := w.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	after, err := w.ToolWear("pick")
	if err != nil {
		t.Fatalf("ToolWear failed: %v", err)
	}
	if after != wear {
		t.Fatalf("wear after bad restore = %d, want %d", after, wear)
	}
}

func TestConcurrentBeginOnlyOneSession(t *testing.T) {
	w := impl.NewLockpickTumblerWarden(defaultLockpickConfig())
	mustRegisterLock(t, w, "vault", 3, 3)
	mustRegisterPickTool(t, w, "pick")
	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- w.Begin("vault", "pick")
		}()
	}
	wg.Wait()
	close(errs)
	wins := 0
	for err := range errs {
		if err == nil {
			wins++
			continue
		}
		if !errors.Is(err, impl.ErrSessionActive) {
			t.Fatalf("concurrent begin error = %v, want ErrSessionActive", err)
		}
	}
	if wins != 1 {
		t.Fatalf("winning sessions = %d, want exactly 1", wins)
	}
}
