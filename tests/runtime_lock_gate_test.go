package task

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-safety-sys-09"
)

func runtimeConfig() impl.SessionLockConfig {
	return impl.SessionLockConfig{
		IdleThresholdTicks: 5,
		MaxFailures:        3,
		BaseWaitTicks:      10,
		MaxWaitTicks:       100,
		MaxSessions:        1024,
	}
}

func TestRuntimeLockedInputRoutingIsExact(t *testing.T) {
	g := impl.NewWorkstationSessionLockGate(runtimeConfig())
	if err := g.CreateSession("locked-session", 10); err != nil {
		t.Fatal(err)
	}
	if err := g.Lock("locked-session", impl.ReasonRemote, 11); err != nil {
		t.Fatal(err)
	}

	const inputWorkers = 48
	const inputsPerWorker = 500
	const resumeWorkers = 16
	const resumesPerWorker = 100

	var delivered atomic.Int64
	var unlockChannel atomic.Int64
	var inputErrors atomic.Int64
	var resumeErrors atomic.Int64
	var start sync.WaitGroup
	start.Add(1)
	var wg sync.WaitGroup

	for worker := 0; worker < inputWorkers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			start.Wait()
			for i := 0; i < inputsPerWorker; i++ {
				result, err := g.Input("locked-session", uint64(2000+i+worker))
				if err != nil {
					inputErrors.Add(1)
					continue
				}
				if result.Delivered {
					delivered.Add(1)
				}
				if result.UnlockChannel {
					unlockChannel.Add(1)
				}
			}
		}(worker)
	}
	for worker := 0; worker < resumeWorkers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			start.Wait()
			for i := 0; i < resumesPerWorker; i++ {
				source := []impl.ResumeSource{impl.ResumeSleep, impl.ResumeDisplay, impl.ResumeMigration}[(worker+i)%3]
				if err := g.Resume("locked-session", source, uint64(3000+i)); err != nil {
					resumeErrors.Add(1)
				}
			}
		}(worker)
	}

	start.Done()
	wg.Wait()

	totalInputs := int64(inputWorkers * inputsPerWorker)
	totalResumes := int64(resumeWorkers * resumesPerWorker)
	if got := delivered.Load(); got != 0 {
		t.Fatalf("locked inputs delivered to ordinary windows = %d, want 0", got)
	}
	if got := unlockChannel.Load(); got != totalInputs {
		t.Fatalf("unlock-channel inputs = %d, want %d", got, totalInputs)
	}
	if got := inputErrors.Load(); got != 0 {
		t.Fatalf("input errors = %d, want 0", got)
	}
	if got := resumeErrors.Load(); got != 0 {
		t.Fatalf("resume errors = %d, want 0", got)
	}

	rec := mustSession(t, g, "locked-session")
	if rec.State != impl.SessionLocked || rec.DeliveredInputs != 0 ||
		rec.UnlockChannelInputs != int(totalInputs) || rec.LastInputTick != 10 ||
		rec.ResumeEvents != int(totalResumes) {
		t.Fatalf("locked record after stress = %+v", rec)
	}
	stats := g.Stats()
	if stats.InputsDelivered != 0 || stats.InputsHeld != int(totalInputs) ||
		stats.ResumeEvents != int(totalResumes) || stats.Locked != 1 {
		t.Fatalf("locked stats after stress = %+v", stats)
	}
	t.Logf("sampled locked routing: delivered=%d unlock_channel=%d total=%d resume_events=%d",
		stats.InputsDelivered, stats.InputsHeld, totalInputs, stats.ResumeEvents)
}

func TestRuntimeIdleThresholdPrecisionAtScale(t *testing.T) {
	cfg := runtimeConfig()
	cfg.MaxSessions = 10000
	g := impl.NewWorkstationSessionLockGate(cfg)

	const samples = 5000
	for i := 0; i < samples; i++ {
		id := fmt.Sprintf("idle-%d", i)
		base := uint64(1000 + i*20)
		if err := g.CreateSession(id, base); err != nil {
			t.Fatal(err)
		}
		early, err := g.EvaluateIdle(id, base+4)
		if err != nil {
			t.Fatal(err)
		}
		if early.State != impl.SessionActive {
			t.Fatalf("false lock below threshold: %+v", early)
		}
		atThreshold, err := g.EvaluateIdle(id, base+5)
		if err != nil {
			t.Fatal(err)
		}
		if atThreshold.State != impl.SessionLocked || atThreshold.LockedAt != base+5 ||
			atThreshold.Reason != impl.ReasonIdle {
			t.Fatalf("threshold evaluation did not lock exactly once: %+v", atThreshold)
		}
		repeated, err := g.EvaluateIdle(id, base+6)
		if err != nil {
			t.Fatal(err)
		}
		if repeated.LockedAt != base+5 {
			t.Fatalf("repeated evaluation moved the lock: %+v", repeated)
		}
	}

	stats := g.Stats()
	if stats.LockEvents != samples || stats.Locked != samples {
		t.Fatalf("sampled idle stats = %+v, want %d locks", stats, samples)
	}

	zeroCfg := runtimeConfig()
	zeroCfg.IdleThresholdTicks = 0
	zeroCfg.MaxSessions = 2
	zero := impl.NewWorkstationSessionLockGate(zeroCfg)
	if err := zero.CreateSession("zero", 100); err != nil {
		t.Fatal(err)
	}
	if rec, err := zero.EvaluateIdle("zero", 99); err != nil || rec.State != impl.SessionActive {
		t.Fatalf("regressed tick with zero threshold = %+v/%v", rec, err)
	}
	if rec, err := zero.EvaluateIdle("zero", 100); err != nil || rec.State != impl.SessionLocked {
		t.Fatalf("zero threshold at creation tick = %+v/%v", rec, err)
	}

	maxCfg := runtimeConfig()
	maxCfg.IdleThresholdTicks = math.MaxUint64
	maxCfg.MaxSessions = 1
	edge := impl.NewWorkstationSessionLockGate(maxCfg)
	if err := edge.CreateSession("edge", 0); err != nil {
		t.Fatal(err)
	}
	if rec, err := edge.EvaluateIdle("edge", math.MaxUint64); err != nil || rec.State != impl.SessionLocked {
		t.Fatalf("max-uint threshold = %+v/%v", rec, err)
	}

	t.Logf("sampled idle precision: below_threshold_false_locks=0 threshold_locks=%d",
		stats.LockEvents)
}

func TestRuntimeUnlockBudgetResumeAndElevationIsolation(t *testing.T) {
	cfg := runtimeConfig()
	cfg.MaxFailures = 1
	cfg.BaseWaitTicks = 10
	cfg.MaxWaitTicks = 25
	cfg.MaxSessions = 2
	g := impl.NewWorkstationSessionLockGate(cfg)

	if err := g.CreateSession("budget", 10); err != nil {
		t.Fatal(err)
	}
	if err := g.RaiseElevation("budget"); err != nil {
		t.Fatal(err)
	}
	if rec := mustSession(t, g, "budget"); !rec.Elevation {
		t.Fatalf("elevation was not granted: %+v", rec)
	}
	if err := g.Lock("budget", impl.ReasonLid, 10); err != nil {
		t.Fatal(err)
	}
	if rec := mustSession(t, g, "budget"); rec.Elevation {
		t.Fatalf("elevation survived lock: %+v", rec)
	}

	if err := g.Unlock("budget", false, 10); !errors.Is(err, impl.ErrUnlockFailed) {
		t.Fatalf("first failure = %v", err)
	}
	if rec := mustSession(t, g, "budget"); rec.WaitUntil != 20 {
		t.Fatalf("first wait = %+v", rec)
	}
	if err := g.Resume("budget", impl.ResumeSleep, 12); err != nil {
		t.Fatal(err)
	}
	if rec := mustSession(t, g, "budget"); rec.State != impl.SessionLocked || rec.WaitUntil != 20 {
		t.Fatalf("resume changed lock budget: %+v", rec)
	}
	if err := g.Unlock("budget", true, 19); !errors.Is(err, impl.ErrUnlockWait) {
		t.Fatalf("early unlock = %v", err)
	}
	if err := g.Unlock("budget", false, 20); !errors.Is(err, impl.ErrUnlockFailed) {
		t.Fatalf("second failure = %v", err)
	}
	if rec := mustSession(t, g, "budget"); rec.WaitUntil != 40 {
		t.Fatalf("second wait = %+v", rec)
	}
	if err := g.Unlock("budget", false, 40); !errors.Is(err, impl.ErrUnlockFailed) {
		t.Fatalf("third failure = %v", err)
	}
	if rec := mustSession(t, g, "budget"); rec.WaitUntil != 65 {
		t.Fatalf("capped wait = %+v", rec)
	}
	if err := g.Unlock("budget", true, 65); err != nil {
		t.Fatal(err)
	}
	rec := mustSession(t, g, "budget")
	if rec.State != impl.SessionActive || rec.Elevation || rec.Failures != 0 ||
		rec.WaitUntil != 0 || rec.Reason != "" || rec.LockedAt != 0 ||
		rec.LastInputTick != 65 {
		t.Fatalf("record after successful unlock = %+v", rec)
	}
	if locked, err := g.EvaluateIdle("budget", 70); err != nil || locked.State != impl.SessionLocked {
		t.Fatalf("idle timer after unlock = %+v/%v", locked, err)
	}

	overflowCfg := runtimeConfig()
	overflowCfg.MaxFailures = 1
	overflowCfg.BaseWaitTicks = math.MaxUint64
	overflowCfg.MaxWaitTicks = math.MaxUint64
	overflowCfg.MaxSessions = 1
	overflow := impl.NewWorkstationSessionLockGate(overflowCfg)
	if err := overflow.CreateSession("overflow", math.MaxUint64-6); err != nil {
		t.Fatal(err)
	}
	if err := overflow.Lock("overflow", impl.ReasonLid, math.MaxUint64-6); err != nil {
		t.Fatal(err)
	}
	if err := overflow.Unlock("overflow", false, math.MaxUint64-5); !errors.Is(err, impl.ErrUnlockFailed) {
		t.Fatalf("overflow failure = %v", err)
	}
	if rec := mustSession(t, overflow, "overflow"); rec.WaitUntil != math.MaxUint64 {
		t.Fatalf("overflow wait = %+v", rec)
	}
	if err := overflow.Unlock("overflow", true, math.MaxUint64-1); !errors.Is(err, impl.ErrUnlockWait) {
		t.Fatalf("overflow early unlock = %v", err)
	}
	if err := overflow.Unlock("overflow", true, math.MaxUint64); err != nil {
		t.Fatalf("overflow deadline unlock = %v", err)
	}

	t.Logf("sampled unlock budget: capped_wait=65, overflow_deadline=%d", uint64(math.MaxUint64))
}

func TestRuntimeSnapshotIsTransactional(t *testing.T) {
	cfg := runtimeConfig()
	cfg.MaxSessions = 3
	g := impl.NewWorkstationSessionLockGate(cfg)
	if err := g.CreateSession("first", 10); err != nil {
		t.Fatal(err)
	}
	if err := g.CreateSession("second", 20); err != nil {
		t.Fatal(err)
	}
	if err := g.Lock("second", impl.ReasonLid, 21); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Input("second", 22); err != nil {
		t.Fatal(err)
	}
	if err := g.Unlock("second", false, 22); !errors.Is(err, impl.ErrUnlockFailed) {
		t.Fatal(err)
	}

	data, err := g.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if err := g.EndSession("first"); err != nil {
		t.Fatal(err)
	}
	if err := g.Unlock("second", true, 30); err != nil {
		t.Fatal(err)
	}

	replacementCfg := cfg
	replacementCfg.MaxSessions = 1
	restored := impl.NewWorkstationSessionLockGate(replacementCfg)
	if err := restored.Restore(data); err != nil {
		t.Fatal(err)
	}
	if got := restored.Config(); got != replacementCfg {
		t.Fatalf("restore changed construction limits: %+v", got)
	}
	sessions := restored.Sessions()
	if len(sessions) != 2 || sessions[0].ID != "first" || sessions[1].ID != "second" {
		t.Fatalf("restored order = %+v", sessions)
	}
	second := mustSession(t, restored, "second")
	if second.State != impl.SessionLocked || second.Failures != 1 ||
		second.UnlockChannelInputs != 1 || second.DeliveredInputs != 0 {
		t.Fatalf("restored locked record = %+v", second)
	}
	if stats := restored.Stats(); stats.Sessions != 2 || stats.Locked != 1 ||
		stats.InputsHeld != 1 || stats.Created != 2 {
		t.Fatalf("restored stats = %+v", stats)
	}

	before := restored.Sessions()
	for _, bad := range [][]byte{
		nil,
		[]byte("{"),
		[]byte("not-json"),
		bytes.Replace(data, []byte(`"version":1`), []byte(`"version":2`), 1),
		bytes.Replace(data, []byte(`"State":"locked"`), []byte(`"State":"active"`), 1),
		append(append([]byte{}, data...), []byte(" trailing")...),
	} {
		if err := restored.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("malformed snapshot accepted: %q -> %v", bad, err)
		}
		if after := restored.Sessions(); !recordsEqual(before, after) {
			t.Fatalf("malformed snapshot changed state: before=%+v after=%+v", before, after)
		}
	}

	emptySnapshot, err := impl.NewWorkstationSessionLockGate(cfg).Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if err := restored.Restore(emptySnapshot); err != nil {
		t.Fatal(err)
	}
	if stats := restored.Stats(); stats.Sessions != 0 || stats.Locked != 0 {
		t.Fatalf("empty snapshot restore = %+v", stats)
	}
}

func TestRuntimeConcurrentOnlineStability(t *testing.T) {
	cfg := runtimeConfig()
	cfg.MaxSessions = 4
	g := impl.NewWorkstationSessionLockGate(cfg)
	ids := []string{"s0", "s1", "s2", "s3"}
	for i, id := range ids {
		if err := g.CreateSession(id, uint64(100+i)); err != nil {
			t.Fatal(err)
		}
	}

	const workers = 32
	const operations = 300
	var failures atomic.Int64
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < operations; i++ {
				id := ids[(worker+i)%len(ids)]
				now := uint64(1000 + worker*operations + i)
				switch (worker + i) % 9 {
				case 0:
					if _, err := g.Input(id, now); err != nil {
						failures.Add(1)
					}
				case 1:
					if _, err := g.EvaluateIdle(id, now); err != nil {
						failures.Add(1)
					}
				case 2:
					if err := g.RaiseElevation(id); err != nil && !errors.Is(err, impl.ErrWrongState) {
						failures.Add(1)
					}
				case 3:
					if err := g.Resume(id, impl.ResumeSleep, now); err != nil {
						failures.Add(1)
					}
				case 4:
					if _, err := g.PostNotification(id, "held body"); err != nil {
						failures.Add(1)
					}
				case 5:
					err := g.Unlock(id, false, now)
					if err != nil && !errors.Is(err, impl.ErrUnlockFailed) &&
						!errors.Is(err, impl.ErrUnlockWait) && !errors.Is(err, impl.ErrWrongState) {
						failures.Add(1)
					}
				case 6:
					err := g.Lock(id, impl.ReasonRemote, now)
					if err != nil {
						failures.Add(1)
					}
				case 7:
					if _, ok := g.Session(id); !ok {
						failures.Add(1)
					}
					_ = g.Stats()
				case 8:
					if _, err := g.Snapshot(); err != nil {
						failures.Add(1)
					}
				}
			}
		}(worker)
	}
	wg.Wait()
	if failures.Load() != 0 {
		t.Fatalf("unexpected concurrent operation errors = %d", failures.Load())
	}

	for _, id := range ids {
		if err := g.Lock(id, impl.ReasonRemote, math.MaxUint64-10); err != nil {
			t.Fatal(err)
		}
		result, err := g.Input(id, math.MaxUint64-9)
		if err != nil || result.Delivered || !result.UnlockChannel {
			t.Fatalf("final locked routing for %s = %+v/%v", id, result, err)
		}
	}

	records := g.Sessions()
	stats := g.Stats()
	var delivered, held, notifications, resumes int
	locked := 0
	for _, rec := range records {
		if rec.State == impl.SessionLocked {
			locked++
			if rec.Elevation || !runtimeValidReason(rec.Reason) {
				t.Fatalf("locked invariant violated: %+v", rec)
			}
		} else if rec.State == impl.SessionActive && (rec.Reason != "" || rec.Failures != 0 || rec.WaitUntil != 0) {
			t.Fatalf("active invariant violated: %+v", rec)
		}
		delivered += rec.DeliveredInputs
		held += rec.UnlockChannelInputs
		notifications += rec.PendingNotifications
		resumes += rec.ResumeEvents
	}
	if stats.Sessions != len(records) || stats.Locked != locked ||
		stats.InputsDelivered != delivered || stats.InputsHeld != held ||
		stats.NotificationsHeld != notifications || stats.ResumeEvents != resumes ||
		stats.Created != len(records) {
		t.Fatalf("aggregate invariants: stats=%+v delivered=%d held=%d notifications=%d resumes=%d",
			stats, delivered, held, notifications, resumes)
	}
	t.Logf("sampled concurrent state: workers=%d operations=%d sessions=%d locked=%d delivered=%d held=%d notifications=%d resumes=%d",
		workers, workers*operations, stats.Sessions, stats.Locked, stats.InputsDelivered,
		stats.InputsHeld, stats.NotificationsHeld, stats.ResumeEvents)
}

func recordsEqual(a, b []impl.SessionRecord) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func runtimeValidReason(reason impl.LockReason) bool {
	switch reason {
	case impl.ReasonIdle, impl.ReasonScreensaver, impl.ReasonLid, impl.ReasonRemote:
		return true
	default:
		return false
	}
}

func BenchmarkLockedInputRouting(b *testing.B) {
	g := impl.NewWorkstationSessionLockGate(runtimeConfig())
	if err := g.CreateSession("locked", 10); err != nil {
		b.Fatal(err)
	}
	if err := g.Lock("locked", impl.ReasonRemote, 11); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		tick := uint64(12)
		for pb.Next() {
			result, err := g.Input("locked", tick)
			if err != nil || result.Delivered || !result.UnlockChannel {
				b.Fatal("locked input escaped the unlock channel")
			}
			tick++
		}
	})
}

func BenchmarkIdleThresholdEvaluation(b *testing.B) {
	g := impl.NewWorkstationSessionLockGate(runtimeConfig())
	if err := g.CreateSession("active", 10); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := g.EvaluateIdle("active", 14); err != nil {
				b.Fatal(err)
			}
		}
	})
}
