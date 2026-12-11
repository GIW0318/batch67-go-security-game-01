package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-otp-seed-drift"
)

func testOTPConfig() impl.OTPConfig {
	return impl.OTPConfig{
		MaxSeedsPerUser: 2,
		WindowSteps:     8,
		MaxAttempts:     3,
		MaxComparisons:  8,
	}
}

func provisionTestSeed(t *testing.T, w *impl.OTPWindow, user string) impl.OTPSeed {
	t.Helper()
	seed, err := w.ProvisionSeed(user)
	if err != nil {
		t.Fatalf("ProvisionSeed(%q) failed: %v", user, err)
	}
	return seed
}

func generateTestCode(t *testing.T, w *impl.OTPWindow, user string, generation, step uint64) string {
	t.Helper()
	code, err := w.GenerateCode(user, generation, step)
	if err != nil {
		t.Fatalf("GenerateCode(%q, %d, %d) failed: %v", user, generation, step, err)
	}
	return code
}

func verifyTestCode(t *testing.T, w *impl.OTPWindow, user string, generation uint64, code string, step uint64) impl.OTPResult {
	t.Helper()
	result, err := w.Verify(user, generation, code, step)
	if err != nil {
		t.Fatalf("Verify(%q, %d, %d) failed: %v", user, generation, step, err)
	}
	return result
}

func TestProvisionSeedRecordsActiveGeneration(t *testing.T) {
	w := impl.NewOTPWindow(testOTPConfig())
	seed := provisionTestSeed(t, w, "alice")
	if seed.User != "alice" || seed.Generation != 1 || seed.State != impl.SeedActive {
		t.Fatalf("seed = %+v, want the first active generation for alice", seed)
	}
	active, err := w.ActiveSeed("alice")
	if err != nil {
		t.Fatalf("ActiveSeed failed: %v", err)
	}
	if active.Generation != 1 || active.State != impl.SeedActive {
		t.Fatalf("active seed = %+v, want generation one", active)
	}
	view, ok := w.SeedView("alice", 1)
	if !ok || view.State != impl.SeedActive {
		t.Fatalf("SeedView = %+v/%v, want the active seed", view, ok)
	}
	count, err := w.SeedCount("alice")
	if err != nil {
		t.Fatalf("SeedCount failed: %v", err)
	}
	if count != 1 {
		t.Fatalf("seed count = %d, want 1", count)
	}
	if stats := w.Stats(); stats.Seeds != 1 || stats.ActiveSeeds != 1 {
		t.Fatalf("stats = %+v, want one active seed", stats)
	}
}

func TestConfigureReplacesWindowLimits(t *testing.T) {
	w := impl.NewOTPWindow(testOTPConfig())
	cfg := impl.OTPConfig{
		MaxSeedsPerUser: 3,
		WindowSteps:     16,
		MaxAttempts:     5,
		MaxComparisons:  12,
	}
	if err := w.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := w.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	provisionTestSeed(t, w, "alice")
	if _, err := w.RotateSeed("alice"); err != nil {
		t.Fatalf("first RotateSeed failed: %v", err)
	}
	if _, err := w.RotateSeed("alice"); err != nil {
		t.Fatalf("second RotateSeed failed: %v", err)
	}
	if stats := w.Stats(); stats.Seeds != 3 {
		t.Fatalf("stats = %+v, want three retained seed generations", stats)
	}
}

func TestGenerateCodeIsStableForStep(t *testing.T) {
	w := impl.NewOTPWindow(testOTPConfig())
	provisionTestSeed(t, w, "alice")
	first := generateTestCode(t, w, "alice", 1, 100)
	second := generateTestCode(t, w, "alice", 1, 100)
	if first == "" || first != second {
		t.Fatalf("codes = %q/%q, want a stable non-empty code for the same step", first, second)
	}
}

func TestVerifyAcceptsFreshStep(t *testing.T) {
	w := impl.NewOTPWindow(testOTPConfig())
	provisionTestSeed(t, w, "alice")
	code := generateTestCode(t, w, "alice", 1, 100)
	result := verifyTestCode(t, w, "alice", 1, code, 100)
	if !result.Accepted || result.User != "alice" || result.Generation != 1 || result.Step != 100 {
		t.Fatalf("result = %+v, want an accepted step 100 of generation one", result)
	}
	used, err := w.UsedSteps("alice")
	if err != nil {
		t.Fatalf("UsedSteps failed: %v", err)
	}
	if len(used) != 1 || used[0] != 100 {
		t.Fatalf("used steps = %v, want [100]", used)
	}
	if stats := w.Stats(); stats.Accepted != 1 || stats.Comparisons == 0 || stats.Comparisons > w.Config().MaxComparisons {
		t.Fatalf("stats = %+v, want one acceptance within the comparison budget", stats)
	}
}

func TestVerifyAcceptsSequentialSteps(t *testing.T) {
	w := impl.NewOTPWindow(testOTPConfig())
	provisionTestSeed(t, w, "alice")
	for _, step := range []uint64{100, 101} {
		code := generateTestCode(t, w, "alice", 1, step)
		if _, err := w.Verify("alice", 1, code, step); err != nil {
			t.Fatalf("Verify at step %d failed: %v", step, err)
		}
	}
	used, err := w.UsedSteps("alice")
	if err != nil {
		t.Fatalf("UsedSteps failed: %v", err)
	}
	if len(used) != 2 {
		t.Fatalf("used steps = %v, want two steps", used)
	}
	if stats := w.Stats(); stats.Accepted != 2 {
		t.Fatalf("stats = %+v, want two acceptances", stats)
	}
}

func TestRotateSeedRetiresOldGeneration(t *testing.T) {
	w := impl.NewOTPWindow(testOTPConfig())
	provisionTestSeed(t, w, "alice")
	oldCode := generateTestCode(t, w, "alice", 1, 100)
	rotated, err := w.RotateSeed("alice")
	if err != nil {
		t.Fatalf("RotateSeed failed: %v", err)
	}
	if rotated.Generation != 2 || rotated.State != impl.SeedActive {
		t.Fatalf("rotated seed = %+v, want active generation two", rotated)
	}
	oldView, ok := w.SeedView("alice", 1)
	if !ok || oldView.State != impl.SeedRetired {
		t.Fatalf("old seed = %+v/%v, want the retired state", oldView, ok)
	}
	if _, err := w.Verify("alice", 1, oldCode, 101); !errors.Is(err, impl.ErrSeedRetired) {
		t.Fatalf("old generation error = %v, want ErrSeedRetired", err)
	}
	newCode := generateTestCode(t, w, "alice", 2, 100)
	verifyTestCode(t, w, "alice", 2, newCode, 100)
}

func TestPurgeUserRemovesSeeds(t *testing.T) {
	w := impl.NewOTPWindow(testOTPConfig())
	provisionTestSeed(t, w, "alice")
	code := generateTestCode(t, w, "alice", 1, 100)
	verifyTestCode(t, w, "alice", 1, code, 100)
	removed, err := w.PurgeUser("alice")
	if err != nil {
		t.Fatalf("PurgeUser failed: %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed seeds = %d, want 1", removed)
	}
	seeds, err := w.UserSeeds("alice")
	if err != nil {
		t.Fatalf("UserSeeds failed: %v", err)
	}
	if len(seeds) != 0 {
		t.Fatalf("seeds = %+v, want none after purge", seeds)
	}
	if _, err := w.Verify("alice", 1, code, 101); !errors.Is(err, impl.ErrSeedNotFound) {
		t.Fatalf("verify after purge error = %v, want ErrSeedNotFound", err)
	}
}

func TestReplaySameStepRejected(t *testing.T) {
	w := impl.NewOTPWindow(testOTPConfig())
	provisionTestSeed(t, w, "alice")
	code := generateTestCode(t, w, "alice", 1, 100)
	verifyTestCode(t, w, "alice", 1, code, 100)
	if _, err := w.Verify("alice", 1, code, 100); !errors.Is(err, impl.ErrStepReused) {
		t.Fatalf("replayed step error = %v, want ErrStepReused", err)
	}
	if stats := w.Stats(); stats.Replays != 1 || stats.Accepted != 1 {
		t.Fatalf("stats = %+v, want one replay and one acceptance", stats)
	}
}

func TestDriftWindowRejectsOldStep(t *testing.T) {
	w := impl.NewOTPWindow(testOTPConfig())
	provisionTestSeed(t, w, "alice")
	for _, step := range []uint64{100, 101} {
		code := generateTestCode(t, w, "alice", 1, step)
		verifyTestCode(t, w, "alice", 1, code, step)
	}
	oldCode := generateTestCode(t, w, "alice", 1, 90)
	if _, err := w.Verify("alice", 1, oldCode, 90); !errors.Is(err, impl.ErrStepOutOfWindow) {
		t.Fatalf("old step error = %v, want ErrStepOutOfWindow", err)
	}
	if stats := w.Stats(); stats.DriftRejections != 1 {
		t.Fatalf("stats = %+v, want one drift rejection", stats)
	}
}

func TestWrongCodeLocksAndUnlocks(t *testing.T) {
	cfg := testOTPConfig()
	cfg.MaxAttempts = 2
	w := impl.NewOTPWindow(cfg)
	provisionTestSeed(t, w, "alice")
	for i := 0; i < 2; i++ {
		if _, err := w.Verify("alice", 1, "wrong-code", 100); !errors.Is(err, impl.ErrCodeMismatch) {
			t.Fatalf("wrong code %d error = %v, want ErrCodeMismatch", i, err)
		}
	}
	remaining, err := w.RemainingAttempts("alice")
	if err != nil {
		t.Fatalf("RemainingAttempts failed: %v", err)
	}
	if remaining != 0 || !w.Locked("alice") {
		t.Fatalf("remaining = %d locked = %v, want zero remaining and locked", remaining, w.Locked("alice"))
	}
	code := generateTestCode(t, w, "alice", 1, 100)
	if _, err := w.Verify("alice", 1, code, 100); !errors.Is(err, impl.ErrUserLocked) {
		t.Fatalf("locked verify error = %v, want ErrUserLocked", err)
	}
	if err := w.Unlock("alice"); err != nil {
		t.Fatalf("Unlock failed: %v", err)
	}
	verifyTestCode(t, w, "alice", 1, code, 100)
}

func TestUnknownSeedAndSuspendedUserRejected(t *testing.T) {
	w := impl.NewOTPWindow(testOTPConfig())
	if _, err := w.Verify("ghost", 1, "123456", 100); !errors.Is(err, impl.ErrSeedNotFound) {
		t.Fatalf("unknown user error = %v, want ErrSeedNotFound", err)
	}
	provisionTestSeed(t, w, "alice")
	if _, err := w.Verify("alice", 99, "123456", 100); !errors.Is(err, impl.ErrSeedNotFound) {
		t.Fatalf("unknown generation error = %v, want ErrSeedNotFound", err)
	}
	if err := w.SuspendUser("alice"); err != nil {
		t.Fatalf("SuspendUser failed: %v", err)
	}
	code := generateTestCode(t, w, "alice", 1, 100)
	if _, err := w.Verify("alice", 1, code, 100); !errors.Is(err, impl.ErrUserSuspended) {
		t.Fatalf("suspended verify error = %v, want ErrUserSuspended", err)
	}
	if err := w.ResumeUser("alice"); err != nil {
		t.Fatalf("ResumeUser failed: %v", err)
	}
	verifyTestCode(t, w, "alice", 1, code, 100)
}

func TestSeedGenerationCapacityIsEnforced(t *testing.T) {
	cfg := testOTPConfig()
	cfg.MaxSeedsPerUser = 2
	w := impl.NewOTPWindow(cfg)
	provisionTestSeed(t, w, "alice")
	if _, err := w.RotateSeed("alice"); err != nil {
		t.Fatalf("first RotateSeed failed: %v", err)
	}
	if _, err := w.RotateSeed("alice"); !errors.Is(err, impl.ErrSeedCap) {
		t.Fatalf("rotation over capacity error = %v, want ErrSeedCap", err)
	}
	if count, _ := w.SeedCount("alice"); count != 2 {
		t.Fatalf("seed count = %d, want 2", count)
	}
	if err := w.RetireSeed("alice", 1); err != nil {
		t.Fatalf("RetireSeed failed: %v", err)
	}
	if _, err := w.RotateSeed("alice"); err != nil {
		t.Fatalf("rotation after retirement failed: %v", err)
	}
	if count, _ := w.SeedCount("alice"); count != 3 {
		t.Fatalf("seed count = %d, want 3 retained generations", count)
	}
}

func TestAttemptBudgetResetsOnSuccess(t *testing.T) {
	cfg := testOTPConfig()
	cfg.MaxAttempts = 4
	w := impl.NewOTPWindow(cfg)
	provisionTestSeed(t, w, "alice")
	if _, err := w.Verify("alice", 1, "wrong-code", 100); !errors.Is(err, impl.ErrCodeMismatch) {
		t.Fatalf("wrong code error = %v, want ErrCodeMismatch", err)
	}
	remaining, err := w.RemainingAttempts("alice")
	if err != nil {
		t.Fatalf("RemainingAttempts failed: %v", err)
	}
	if remaining != 3 {
		t.Fatalf("remaining attempts = %d, want 3", remaining)
	}
	code := generateTestCode(t, w, "alice", 1, 100)
	verifyTestCode(t, w, "alice", 1, code, 100)
	remaining, err = w.RemainingAttempts("alice")
	if err != nil {
		t.Fatalf("RemainingAttempts after success failed: %v", err)
	}
	if remaining != 4 {
		t.Fatalf("remaining attempts after success = %d, want 4", remaining)
	}
	if stats := w.Stats(); stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestSnapshotRestoresUsedSteps(t *testing.T) {
	w := impl.NewOTPWindow(testOTPConfig())
	provisionTestSeed(t, w, "alice")
	code := generateTestCode(t, w, "alice", 1, 100)
	verifyTestCode(t, w, "alice", 1, code, 100)
	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewOTPWindow(testOTPConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if _, err := restored.Verify("alice", 1, code, 100); !errors.Is(err, impl.ErrStepReused) {
		t.Fatalf("replayed step after restore error = %v, want ErrStepReused", err)
	}
	next := generateTestCode(t, restored, "alice", 1, 101)
	verifyTestCode(t, restored, "alice", 1, next, 101)
	active, err := restored.ActiveSeed("alice")
	if err != nil || active.Generation != 1 {
		t.Fatalf("active seed = %+v/%v, want generation one", active, err)
	}
}

func TestConcurrentVerificationsOnDistinctUsers(t *testing.T) {
	cfg := testOTPConfig()
	cfg.MaxSeedsPerUser = 4
	w := impl.NewOTPWindow(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			user := fmt.Sprintf("user-%02d", i)
			seed, err := w.ProvisionSeed(user)
			if err != nil {
				errs[i] = err
				return
			}
			code, err := w.GenerateCode(user, seed.Generation, 50)
			if err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = w.Verify(user, seed.Generation, code, 50)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("verification %d failed: %v", i, err)
		}
	}
	if stats := w.Stats(); stats.Users != workers || stats.Accepted != workers {
		t.Fatalf("stats = %+v, want %d accepted users", stats, workers)
	}
	for i := 0; i < workers; i++ {
		user := fmt.Sprintf("user-%02d", i)
		used, err := w.UsedSteps(user)
		if err != nil {
			t.Fatalf("UsedSteps(%q) failed: %v", user, err)
		}
		if len(used) != 1 || used[0] != 50 {
			t.Fatalf("used steps of %q = %v, want [50]", user, used)
		}
	}
}
