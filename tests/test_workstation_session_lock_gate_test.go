package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-safety-sys-09"
)

func baseSessionConfig() impl.SessionLockConfig {
	return impl.SessionLockConfig{
		IdleThresholdTicks: 5,
		MaxFailures:        3,
		BaseWaitTicks:      10,
		MaxWaitTicks:       100,
		MaxSessions:        8,
	}
}

func newSessionGate() *impl.WorkstationSessionLockGate {
	return impl.NewWorkstationSessionLockGate(baseSessionConfig())
}

func mustCreateSession(t *testing.T, g *impl.WorkstationSessionLockGate, id string, now uint64) {
	t.Helper()
	if err := g.CreateSession(id, now); err != nil {
		t.Fatalf("CreateSession(%q) failed: %v", id, err)
	}
}

func mustLockSession(t *testing.T, g *impl.WorkstationSessionLockGate, id string, reason impl.LockReason, now uint64) {
	t.Helper()
	if err := g.Lock(id, reason, now); err != nil {
		t.Fatalf("Lock(%q) failed: %v", id, err)
	}
}

func mustSession(t *testing.T, g *impl.WorkstationSessionLockGate, id string) impl.SessionRecord {
	t.Helper()
	rec, ok := g.Session(id)
	if !ok {
		t.Fatalf("Session(%q) not found", id)
	}
	return rec
}

func TestCreateSessionValidation(t *testing.T) {
	g := newSessionGate()
	if err := g.CreateSession("", 10); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank id error = %v, want ErrInvalidRequest", err)
	}
	mustCreateSession(t, g, "session-a", 10)
	if err := g.CreateSession("session-a", 11); !errors.Is(err, impl.ErrSessionExists) {
		t.Fatalf("duplicate session error = %v, want ErrSessionExists", err)
	}
	rec := mustSession(t, g, "session-a")
	if rec.State != impl.SessionActive || rec.LastInputTick != 10 || rec.Reason != "" {
		t.Fatalf("new session record = %+v, want an active session at tick 10", rec)
	}
	small := baseSessionConfig()
	small.MaxSessions = 2
	limited := impl.NewWorkstationSessionLockGate(small)
	mustCreateSession(t, limited, "s1", 10)
	mustCreateSession(t, limited, "s2", 10)
	if err := limited.CreateSession("s3", 10); !errors.Is(err, impl.ErrSessionBudget) {
		t.Fatalf("session budget error = %v, want ErrSessionBudget", err)
	}
}

func TestInputWhileActiveIsDelivered(t *testing.T) {
	g := newSessionGate()
	mustCreateSession(t, g, "session-a", 10)
	result, err := g.Input("session-a", 12)
	if err != nil {
		t.Fatalf("Input failed: %v", err)
	}
	if !result.Delivered || result.UnlockChannel {
		t.Fatalf("active input result = %+v, want delivered to the session", result)
	}
	rec := mustSession(t, g, "session-a")
	if rec.LastInputTick != 12 || rec.DeliveredInputs != 1 {
		t.Fatalf("record after input = %+v, want the input delivered at tick 12", rec)
	}
	if stats := g.Stats(); stats.InputsDelivered != 1 {
		t.Fatalf("delivered inputs = %d, want 1", stats.InputsDelivered)
	}
}

func TestIdleThresholdLocksSession(t *testing.T) {
	g := newSessionGate()
	mustCreateSession(t, g, "session-a", 10)
	early, err := g.EvaluateIdle("session-a", 14)
	if err != nil {
		t.Fatalf("EvaluateIdle failed: %v", err)
	}
	if early.State != impl.SessionActive {
		t.Fatalf("state one tick before threshold = %q, want active", early.State)
	}
	locked, err := g.EvaluateIdle("session-a", 15)
	if err != nil {
		t.Fatalf("EvaluateIdle failed: %v", err)
	}
	if locked.State != impl.SessionLocked || locked.Reason != impl.ReasonIdle || locked.LockedAt != 15 {
		t.Fatalf("record at threshold = %+v, want locked by idle at tick 15", locked)
	}
	again, err := g.EvaluateIdle("session-a", 20)
	if err != nil {
		t.Fatalf("second EvaluateIdle failed: %v", err)
	}
	if again.LockedAt != 15 {
		t.Fatalf("lock tick after reevaluation = %d, want 15", again.LockedAt)
	}
	if stats := g.Stats(); stats.LockEvents != 1 || stats.Locked != 1 {
		t.Fatalf("stats = %+v, want one lock event and one locked session", stats)
	}
}

func TestLockReasonsAreRecorded(t *testing.T) {
	g := newSessionGate()
	mustCreateSession(t, g, "session-a", 10)
	mustLockSession(t, g, "session-a", impl.ReasonScreensaver, 11)
	rec := mustSession(t, g, "session-a")
	if rec.State != impl.SessionLocked || rec.Reason != impl.ReasonScreensaver || rec.LockedAt != 11 {
		t.Fatalf("record after screensaver lock = %+v, want the screensaver reason", rec)
	}
	mustLockSession(t, g, "session-a", impl.ReasonLid, 12)
	rec = mustSession(t, g, "session-a")
	if rec.Reason != impl.ReasonScreensaver || rec.LockedAt != 11 {
		t.Fatalf("record after second lock = %+v, want the first lock kept", rec)
	}
	if err := g.Lock("session-a", impl.LockReason("unknown"), 13); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("unknown reason error = %v, want ErrInvalidRequest", err)
	}
	if err := g.Lock("session-missing", impl.ReasonRemote, 13); !errors.Is(err, impl.ErrSessionNotFound) {
		t.Fatalf("unknown session error = %v, want ErrSessionNotFound", err)
	}
}

func TestLockedInputGoesToUnlockChannel(t *testing.T) {
	g := newSessionGate()
	mustCreateSession(t, g, "session-a", 10)
	mustLockSession(t, g, "session-a", impl.ReasonRemote, 11)
	result, err := g.Input("session-a", 12)
	if err != nil {
		t.Fatalf("Input failed: %v", err)
	}
	if result.Delivered || !result.UnlockChannel {
		t.Fatalf("locked input result = %+v, want the unlock channel only", result)
	}
	rec := mustSession(t, g, "session-a")
	if rec.UnlockChannelInputs != 1 || rec.DeliveredInputs != 0 || rec.LastInputTick != 10 {
		t.Fatalf("record after locked input = %+v, want no delivered input", rec)
	}
	if stats := g.Stats(); stats.InputsHeld != 1 {
		t.Fatalf("held inputs = %d, want 1", stats.InputsHeld)
	}
}

func TestUnlockWithValidCredential(t *testing.T) {
	g := newSessionGate()
	mustCreateSession(t, g, "session-a", 10)
	mustLockSession(t, g, "session-a", impl.ReasonLid, 11)
	if err := g.Unlock("session-a", true, 20); err != nil {
		t.Fatalf("Unlock failed: %v", err)
	}
	rec := mustSession(t, g, "session-a")
	if rec.State != impl.SessionActive || rec.Reason != "" || rec.Failures != 0 || rec.WaitUntil != 0 {
		t.Fatalf("record after unlock = %+v, want a clean active session", rec)
	}
	if err := g.Unlock("session-a", true, 21); !errors.Is(err, impl.ErrWrongState) {
		t.Fatalf("unlock on active session error = %v, want ErrWrongState", err)
	}
	if stats := g.Stats(); stats.UnlockSuccess != 1 {
		t.Fatalf("unlock successes = %d, want 1", stats.UnlockSuccess)
	}
}

func TestFailedUnlockAccumulates(t *testing.T) {
	cfg := baseSessionConfig()
	cfg.MaxFailures = 3
	g := impl.NewWorkstationSessionLockGate(cfg)
	mustCreateSession(t, g, "session-a", 10)
	mustLockSession(t, g, "session-a", impl.ReasonLid, 10)
	if err := g.Unlock("session-a", false, 10); !errors.Is(err, impl.ErrUnlockFailed) {
		t.Fatalf("first failure error = %v, want ErrUnlockFailed", err)
	}
	if rec := mustSession(t, g, "session-a"); rec.Failures != 1 || rec.WaitUntil != 0 {
		t.Fatalf("record after first failure = %+v, want one failure and no wait", rec)
	}
	if err := g.Unlock("session-a", false, 11); !errors.Is(err, impl.ErrUnlockFailed) {
		t.Fatalf("second failure error = %v, want ErrUnlockFailed", err)
	}
	if err := g.Unlock("session-a", false, 12); !errors.Is(err, impl.ErrUnlockFailed) {
		t.Fatalf("third failure error = %v, want ErrUnlockFailed", err)
	}
	rec := mustSession(t, g, "session-a")
	if rec.Failures != 3 || rec.WaitUntil != 22 {
		t.Fatalf("record at threshold = %+v, want three failures and a wait until 22", rec)
	}
	if err := g.Unlock("session-a", true, 12); !errors.Is(err, impl.ErrUnlockWait) {
		t.Fatalf("credential during wait error = %v, want ErrUnlockWait", err)
	}
	if err := g.Unlock("session-a", true, 22); err != nil {
		t.Fatalf("unlock at wait deadline failed: %v", err)
	}
	if stats := g.Stats(); stats.UnlockFailures != 3 || stats.UnlockSuccess != 1 {
		t.Fatalf("unlock counters = %+v, want three failures and one success", stats)
	}
}

func TestUnlockWaitGrowsAndIsCapped(t *testing.T) {
	cfg := baseSessionConfig()
	cfg.MaxFailures = 1
	cfg.BaseWaitTicks = 10
	cfg.MaxWaitTicks = 25
	g := impl.NewWorkstationSessionLockGate(cfg)
	mustCreateSession(t, g, "session-a", 10)
	mustLockSession(t, g, "session-a", impl.ReasonLid, 10)
	if err := g.Unlock("session-a", false, 10); !errors.Is(err, impl.ErrUnlockFailed) {
		t.Fatalf("first failure error = %v, want ErrUnlockFailed", err)
	}
	if rec := mustSession(t, g, "session-a"); rec.WaitUntil != 20 {
		t.Fatalf("first wait deadline = %d, want 20", rec.WaitUntil)
	}
	if err := g.Unlock("session-a", false, 20); !errors.Is(err, impl.ErrUnlockFailed) {
		t.Fatalf("second failure error = %v, want ErrUnlockFailed", err)
	}
	if rec := mustSession(t, g, "session-a"); rec.WaitUntil != 40 {
		t.Fatalf("second wait deadline = %d, want 40", rec.WaitUntil)
	}
	if err := g.Unlock("session-a", false, 40); !errors.Is(err, impl.ErrUnlockFailed) {
		t.Fatalf("third failure error = %v, want ErrUnlockFailed", err)
	}
	if rec := mustSession(t, g, "session-a"); rec.WaitUntil != 65 {
		t.Fatalf("capped wait deadline = %d, want 65", rec.WaitUntil)
	}
	if err := g.Unlock("session-a", true, 65); err != nil {
		t.Fatalf("unlock at capped deadline failed: %v", err)
	}
}

func TestResumeKeepsLockAndRecordsSource(t *testing.T) {
	g := newSessionGate()
	mustCreateSession(t, g, "session-a", 10)
	mustLockSession(t, g, "session-a", impl.ReasonLid, 11)
	if err := g.Resume("session-a", impl.ResumeSleep, 12); err != nil {
		t.Fatalf("Resume(sleep) failed: %v", err)
	}
	rec := mustSession(t, g, "session-a")
	if rec.State != impl.SessionLocked || rec.ResumeSource != impl.ResumeSleep || rec.ResumeEvents != 1 {
		t.Fatalf("record after sleep resume = %+v, want the lock kept with the source recorded", rec)
	}
	if err := g.Resume("session-a", impl.ResumeDisplay, 13); err != nil {
		t.Fatalf("Resume(display) failed: %v", err)
	}
	rec = mustSession(t, g, "session-a")
	if rec.State != impl.SessionLocked || rec.ResumeSource != impl.ResumeDisplay || rec.ResumeEvents != 2 {
		t.Fatalf("record after display resume = %+v, want the second source recorded", rec)
	}
	if result, err := g.Input("session-a", 14); err != nil || result.Delivered {
		t.Fatalf("input after resume = %+v/%v, want the unlock channel", result, err)
	}
	if err := g.Resume("session-a", impl.ResumeSource("power-cycle"), 15); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("unknown resume source error = %v, want ErrInvalidRequest", err)
	}
}

func TestResumeOnActiveSessionStaysActive(t *testing.T) {
	g := newSessionGate()
	mustCreateSession(t, g, "session-a", 10)
	if err := g.Resume("session-a", impl.ResumeMigration, 11); err != nil {
		t.Fatalf("Resume failed: %v", err)
	}
	rec := mustSession(t, g, "session-a")
	if rec.State != impl.SessionActive || rec.ResumeSource != impl.ResumeMigration || rec.ResumeEvents != 1 {
		t.Fatalf("record after migration = %+v, want an active session with the source recorded", rec)
	}
	if early, err := g.EvaluateIdle("session-a", 14); err != nil || early.State != impl.SessionActive {
		t.Fatalf("idle evaluation after resume = %+v/%v, want still active", early, err)
	}
	if locked, err := g.EvaluateIdle("session-a", 15); err != nil || locked.State != impl.SessionLocked {
		t.Fatalf("idle evaluation at threshold = %+v/%v, want locked", locked, err)
	}
}

func TestLockedNotificationsOnlyCounted(t *testing.T) {
	g := newSessionGate()
	mustCreateSession(t, g, "session-a", 10)
	mustLockSession(t, g, "session-a", impl.ReasonLid, 11)
	first, err := g.PostNotification("session-a", "budget report ready")
	if err != nil {
		t.Fatalf("PostNotification failed: %v", err)
	}
	if first.Delivered || first.Held != 1 {
		t.Fatalf("locked notification result = %+v, want it held as one", first)
	}
	second, err := g.PostNotification("session-a", "another message")
	if err != nil {
		t.Fatalf("second PostNotification failed: %v", err)
	}
	if second.Held != 2 {
		t.Fatalf("second hold count = %d, want 2", second.Held)
	}
	if rec := mustSession(t, g, "session-a"); rec.PendingNotifications != 2 {
		t.Fatalf("pending notifications = %d, want 2", rec.PendingNotifications)
	}
	mustCreateSession(t, g, "session-b", 12)
	delivered, err := g.PostNotification("session-b", "welcome")
	if err != nil {
		t.Fatalf("active PostNotification failed: %v", err)
	}
	if !delivered.Delivered || delivered.Held != 0 {
		t.Fatalf("active notification result = %+v, want it delivered", delivered)
	}
	if stats := g.Stats(); stats.NotificationsHeld != 2 {
		t.Fatalf("held notifications = %d, want 2", stats.NotificationsHeld)
	}
}

func TestElevationOnlyWhileActive(t *testing.T) {
	g := newSessionGate()
	mustCreateSession(t, g, "session-a", 10)
	if err := g.RaiseElevation("session-a"); err != nil {
		t.Fatalf("RaiseElevation failed: %v", err)
	}
	if rec := mustSession(t, g, "session-a"); !rec.Elevation {
		t.Fatalf("active elevation = %v, want true", rec.Elevation)
	}
	mustLockSession(t, g, "session-a", impl.ReasonLid, 11)
	if err := g.RaiseElevation("session-a"); !errors.Is(err, impl.ErrWrongState) {
		t.Fatalf("locked elevation error = %v, want ErrWrongState", err)
	}
}

func TestEndSessionRemovesRecord(t *testing.T) {
	g := newSessionGate()
	mustCreateSession(t, g, "session-a", 10)
	mustLockSession(t, g, "session-a", impl.ReasonLid, 11)
	if err := g.EndSession("session-a"); err != nil {
		t.Fatalf("EndSession failed: %v", err)
	}
	if _, ok := g.Session("session-a"); ok {
		t.Fatalf("session still present after EndSession")
	}
	if err := g.EndSession("session-a"); !errors.Is(err, impl.ErrSessionNotFound) {
		t.Fatalf("second EndSession error = %v, want ErrSessionNotFound", err)
	}
	mustCreateSession(t, g, "session-a", 20)
	rec := mustSession(t, g, "session-a")
	if rec.State != impl.SessionActive || rec.LastInputTick != 20 || rec.Failures != 0 || rec.ResumeEvents != 0 {
		t.Fatalf("recreated record = %+v, want a fresh active session", rec)
	}
	if stats := g.Stats(); stats.Sessions != 1 || stats.Locked != 0 {
		t.Fatalf("stats after recreation = %+v, want one active session", stats)
	}
}

func TestSnapshotRestoreKeepsLockAndFailures(t *testing.T) {
	cfg := baseSessionConfig()
	cfg.MaxFailures = 3
	g := impl.NewWorkstationSessionLockGate(cfg)
	mustCreateSession(t, g, "session-a", 10)
	mustLockSession(t, g, "session-a", impl.ReasonLid, 11)
	if err := g.Unlock("session-a", false, 12); !errors.Is(err, impl.ErrUnlockFailed) {
		t.Fatalf("first failure error = %v, want ErrUnlockFailed", err)
	}
	if err := g.Unlock("session-a", false, 13); !errors.Is(err, impl.ErrUnlockFailed) {
		t.Fatalf("second failure error = %v, want ErrUnlockFailed", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewWorkstationSessionLockGate(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	rec := mustSession(t, restored, "session-a")
	if rec.State != impl.SessionLocked || rec.Reason != impl.ReasonLid || rec.LockedAt != 11 || rec.Failures != 2 {
		t.Fatalf("restored record = %+v, want the lock and failure count kept", rec)
	}
	if err := restored.Unlock("session-a", false, 15); !errors.Is(err, impl.ErrUnlockFailed) {
		t.Fatalf("third failure error = %v, want ErrUnlockFailed", err)
	}
	if rec := mustSession(t, restored, "session-a"); rec.WaitUntil != 25 {
		t.Fatalf("wait deadline after restore = %d, want 25", rec.WaitUntil)
	}
	if err := restored.Unlock("session-a", true, 24); !errors.Is(err, impl.ErrUnlockWait) {
		t.Fatalf("early unlock after restore error = %v, want ErrUnlockWait", err)
	}
	if err := restored.Unlock("session-a", true, 25); err != nil {
		t.Fatalf("unlock at deadline failed: %v", err)
	}
}

func TestRestoreRejectsBadSnapshotAndStats(t *testing.T) {
	g := newSessionGate()
	mustCreateSession(t, g, "session-a", 10)
	mustLockSession(t, g, "session-a", impl.ReasonLid, 11)
	if _, err := g.Input("session-a", 12); err != nil {
		t.Fatalf("Input failed: %v", err)
	}
	before := mustSession(t, g, "session-a")
	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage restore error = %v, want ErrBadSnapshot", err)
	}
	if after := mustSession(t, g, "session-a"); after != before {
		t.Fatalf("record changed after bad restore:\n%+v\n%+v", before, after)
	}
	stats := g.Stats()
	if stats.Sessions != 1 || stats.Locked != 1 || stats.InputsHeld != 1 {
		t.Fatalf("stats = %+v, want one locked session with one held input", stats)
	}
}
