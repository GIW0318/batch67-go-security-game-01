package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-assurance-stepup"
)

func testLadderConfig() impl.LadderConfig {
	return impl.LadderConfig{
		MaxFactors:     8,
		MaxPermits:     8,
		MaxLevel:       4,
		MaxComparisons: 8,
	}
}

func registerTestFactor(t *testing.T, l *impl.AssuranceLadder, id, kind string, weight int) impl.Factor {
	t.Helper()
	factor, err := l.RegisterFactor(id, kind, weight)
	if err != nil {
		t.Fatalf("RegisterFactor(%q) failed: %v", id, err)
	}
	return factor
}

func authenticateTestFactor(t *testing.T, l *impl.AssuranceLadder, principal, factorID string) int {
	t.Helper()
	level, err := l.Authenticate(principal, factorID)
	if err != nil {
		t.Fatalf("Authenticate(%q, %q) failed: %v", principal, factorID, err)
	}
	return level
}

func TestRegisterFactorRecordsWeight(t *testing.T) {
	l := impl.NewAssuranceLadder(testLadderConfig())
	factor := registerTestFactor(t, l, "pw", "password", 1)
	if factor.ID != "pw" || factor.Kind != "password" || factor.Weight != 1 || factor.State != impl.FactorActive {
		t.Fatalf("factor = %+v, want an active password factor of weight one", factor)
	}
	view, ok := l.FactorView("pw")
	if !ok || view.Weight != 1 {
		t.Fatalf("FactorView = %+v/%v, want the registered factor", view, ok)
	}
	if stats := l.Stats(); stats.Factors != 1 || stats.ActiveFactors != 1 {
		t.Fatalf("stats = %+v, want one active factor", stats)
	}
}

func TestConfigureReplacesLadderLimits(t *testing.T) {
	l := impl.NewAssuranceLadder(testLadderConfig())
	cfg := impl.LadderConfig{
		MaxFactors:     12,
		MaxPermits:     16,
		MaxLevel:       5,
		MaxComparisons: 10,
	}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 10; i++ {
		registerTestFactor(t, l, fmt.Sprintf("factor-%02d", i), "otp", 1)
	}
	if stats := l.Stats(); stats.Factors != 10 {
		t.Fatalf("stats = %+v, want ten factors under the new limits", stats)
	}
}

func TestSetActionLevelIsVisible(t *testing.T) {
	l := impl.NewAssuranceLadder(testLadderConfig())
	if err := l.SetActionLevel("transfer", 2); err != nil {
		t.Fatalf("SetActionLevel failed: %v", err)
	}
	level, err := l.ActionLevel("transfer")
	if err != nil {
		t.Fatalf("ActionLevel failed: %v", err)
	}
	if level != 2 {
		t.Fatalf("action level = %d, want 2", level)
	}
	if err := l.SetActionLevel("transfer", 3); err != nil {
		t.Fatalf("SetActionLevel update failed: %v", err)
	}
	level, _ = l.ActionLevel("transfer")
	if level != 3 {
		t.Fatalf("action level after update = %d, want 3", level)
	}
}

func TestAuthenticateRaisesLevel(t *testing.T) {
	l := impl.NewAssuranceLadder(testLadderConfig())
	registerTestFactor(t, l, "pw", "password", 1)
	registerTestFactor(t, l, "otp", "otp", 2)
	if level := authenticateTestFactor(t, l, "alice", "pw"); level != 1 {
		t.Fatalf("level after password = %d, want 1", level)
	}
	if level := authenticateTestFactor(t, l, "alice", "otp"); level != 3 {
		t.Fatalf("level after otp = %d, want 3", level)
	}
	current, err := l.CurrentLevel("alice")
	if err != nil {
		t.Fatalf("CurrentLevel failed: %v", err)
	}
	if current != 3 {
		t.Fatalf("current level = %d, want 3", current)
	}
	if stats := l.Stats(); stats.HighestLevel != 3 {
		t.Fatalf("stats = %+v, want a highest level of three", stats)
	}
}

func TestRepeatedFactorIsIdempotent(t *testing.T) {
	l := impl.NewAssuranceLadder(testLadderConfig())
	registerTestFactor(t, l, "pw", "password", 1)
	if level := authenticateTestFactor(t, l, "alice", "pw"); level != 1 {
		t.Fatalf("first level = %d, want 1", level)
	}
	if level := authenticateTestFactor(t, l, "alice", "pw"); level != 1 {
		t.Fatalf("level after replaying the same factor = %d, want 1", level)
	}
	if stats := l.Stats(); stats.HighestLevel != 1 {
		t.Fatalf("stats = %+v, want the factor to count once", stats)
	}
}

func TestRequireLevelIssuesSingleUsePermit(t *testing.T) {
	l := impl.NewAssuranceLadder(testLadderConfig())
	registerTestFactor(t, l, "pw", "password", 1)
	registerTestFactor(t, l, "otp", "otp", 2)
	if err := l.SetActionLevel("transfer", 3); err != nil {
		t.Fatalf("SetActionLevel failed: %v", err)
	}
	authenticateTestFactor(t, l, "alice", "pw")
	authenticateTestFactor(t, l, "alice", "otp")
	permit, err := l.RequireLevel("alice", "transfer")
	if err != nil {
		t.Fatalf("RequireLevel failed: %v", err)
	}
	if permit.Principal != "alice" || permit.Action != "transfer" || permit.Level != 3 || permit.State != impl.PermitActive {
		t.Fatalf("permit = %+v, want an active level-three transfer permit", permit)
	}
	consumed, err := l.Consume("alice", permit.ID)
	if err != nil {
		t.Fatalf("Consume failed: %v", err)
	}
	if consumed.State != impl.PermitConsumed {
		t.Fatalf("consumed permit = %+v, want the consumed state", consumed)
	}
	if stats := l.Stats(); stats.Permits != 1 || stats.Consumed != 1 {
		t.Fatalf("stats = %+v, want one permit and one consumption", stats)
	}
}

func TestResetPrincipalDropsLevelAndPermits(t *testing.T) {
	l := impl.NewAssuranceLadder(testLadderConfig())
	registerTestFactor(t, l, "pw", "password", 1)
	registerTestFactor(t, l, "otp", "otp", 2)
	if err := l.SetActionLevel("transfer", 1); err != nil {
		t.Fatalf("SetActionLevel failed: %v", err)
	}
	authenticateTestFactor(t, l, "alice", "pw")
	authenticateTestFactor(t, l, "alice", "otp")
	permit, err := l.RequireLevel("alice", "transfer")
	if err != nil {
		t.Fatalf("RequireLevel failed: %v", err)
	}
	revoked, err := l.ResetPrincipal("alice")
	if err != nil {
		t.Fatalf("ResetPrincipal failed: %v", err)
	}
	if revoked != 1 {
		t.Fatalf("revoked permits = %d, want 1", revoked)
	}
	current, err := l.CurrentLevel("alice")
	if err != nil {
		t.Fatalf("CurrentLevel failed: %v", err)
	}
	if current != 0 {
		t.Fatalf("current level = %d, want 0 after reset", current)
	}
	view, ok := l.PermitView(permit.ID)
	if !ok || view.State != impl.PermitRevoked {
		t.Fatalf("permit = %+v/%v, want revoked", view, ok)
	}
	if _, err := l.RequireLevel("alice", "transfer"); !errors.Is(err, impl.ErrInsufficientLevel) {
		t.Fatalf("require after reset error = %v, want ErrInsufficientLevel", err)
	}
}

func TestAuthenticateRejectsRetiredFactor(t *testing.T) {
	l := impl.NewAssuranceLadder(testLadderConfig())
	registerTestFactor(t, l, "pw", "password", 1)
	if err := l.RetireFactor("pw"); err != nil {
		t.Fatalf("RetireFactor failed: %v", err)
	}
	if _, err := l.Authenticate("alice", "pw"); !errors.Is(err, impl.ErrFactorRetired) {
		t.Fatalf("retired factor error = %v, want ErrFactorRetired", err)
	}
	if current, _ := l.CurrentLevel("alice"); current != 0 {
		t.Fatalf("current level = %d, want 0", current)
	}
	if err := l.ReactivateFactor("pw"); err != nil {
		t.Fatalf("ReactivateFactor failed: %v", err)
	}
	if level := authenticateTestFactor(t, l, "alice", "pw"); level != 1 {
		t.Fatalf("level after reactivation = %d, want 1", level)
	}
}

func TestRequireLevelRejectsInsufficientLevel(t *testing.T) {
	l := impl.NewAssuranceLadder(testLadderConfig())
	registerTestFactor(t, l, "pw", "password", 1)
	if err := l.SetActionLevel("transfer", 2); err != nil {
		t.Fatalf("SetActionLevel failed: %v", err)
	}
	authenticateTestFactor(t, l, "alice", "pw")
	if _, err := l.RequireLevel("alice", "transfer"); !errors.Is(err, impl.ErrInsufficientLevel) {
		t.Fatalf("insufficient level error = %v, want ErrInsufficientLevel", err)
	}
	permits, err := l.PrincipalPermits("alice")
	if err != nil {
		t.Fatalf("PrincipalPermits failed: %v", err)
	}
	if len(permits) != 0 {
		t.Fatalf("permits = %+v, want none", permits)
	}
	if stats := l.Stats(); stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want one rejection", stats)
	}
}

func TestConsumeRejectsUsedPermit(t *testing.T) {
	l := impl.NewAssuranceLadder(testLadderConfig())
	registerTestFactor(t, l, "pw", "password", 3)
	if err := l.SetActionLevel("transfer", 1); err != nil {
		t.Fatalf("SetActionLevel failed: %v", err)
	}
	authenticateTestFactor(t, l, "alice", "pw")
	permit, err := l.RequireLevel("alice", "transfer")
	if err != nil {
		t.Fatalf("RequireLevel failed: %v", err)
	}
	if _, err := l.Consume("alice", permit.ID); err != nil {
		t.Fatalf("first Consume failed: %v", err)
	}
	if _, err := l.Consume("alice", permit.ID); !errors.Is(err, impl.ErrPermitConsumed) {
		t.Fatalf("second Consume error = %v, want ErrPermitConsumed", err)
	}
	if stats := l.Stats(); stats.Consumed != 1 {
		t.Fatalf("stats = %+v, want one consumption", stats)
	}
}

func TestUnknownFactorAndActionRejected(t *testing.T) {
	l := impl.NewAssuranceLadder(testLadderConfig())
	if _, err := l.Authenticate("alice", "ghost"); !errors.Is(err, impl.ErrFactorNotFound) {
		t.Fatalf("unknown factor error = %v, want ErrFactorNotFound", err)
	}
	registerTestFactor(t, l, "pw", "password", 1)
	authenticateTestFactor(t, l, "alice", "pw")
	if _, err := l.RequireLevel("alice", "ghost-action"); !errors.Is(err, impl.ErrActionUnknown) {
		t.Fatalf("unknown action error = %v, want ErrActionUnknown", err)
	}
}

func TestFactorCapacityIsEnforced(t *testing.T) {
	cfg := testLadderConfig()
	cfg.MaxFactors = 2
	l := impl.NewAssuranceLadder(cfg)
	registerTestFactor(t, l, "one", "password", 1)
	registerTestFactor(t, l, "two", "otp", 1)
	if _, err := l.RegisterFactor("three", "push", 1); !errors.Is(err, impl.ErrFactorCap) {
		t.Fatalf("factor over capacity error = %v, want ErrFactorCap", err)
	}
	if stats := l.Stats(); stats.Factors != 2 {
		t.Fatalf("stats = %+v, want two factors", stats)
	}
	if err := l.RetireFactor("one"); err != nil {
		t.Fatalf("RetireFactor failed: %v", err)
	}
	registerTestFactor(t, l, "three", "push", 1)
	if stats := l.Stats(); stats.Factors != 2 {
		t.Fatalf("stats = %+v, want the retired factor's slot reused", stats)
	}
}

func TestLevelCheckHonorsComparisonBudget(t *testing.T) {
	l := impl.NewAssuranceLadder(testLadderConfig())
	for i := 0; i < 5; i++ {
		registerTestFactor(t, l, fmt.Sprintf("f%d", i), "otp", 1)
	}
	for i := 0; i < 3; i++ {
		authenticateTestFactor(t, l, "alice", fmt.Sprintf("f%d", i))
	}
	if _, err := l.CurrentLevel("alice"); err != nil {
		t.Fatalf("CurrentLevel failed: %v", err)
	}
	if err := l.SetActionLevel("read", 1); err != nil {
		t.Fatalf("SetActionLevel failed: %v", err)
	}
	if _, err := l.RequireLevel("alice", "read"); err != nil {
		t.Fatalf("RequireLevel failed: %v", err)
	}
	stats := l.Stats()
	if stats.Comparisons == 0 || stats.Comparisons > l.Config().MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, l.Config().MaxComparisons)
	}
}

func TestSnapshotRestoresLevelsAndPermits(t *testing.T) {
	l := impl.NewAssuranceLadder(testLadderConfig())
	registerTestFactor(t, l, "pw", "password", 1)
	registerTestFactor(t, l, "otp", "otp", 2)
	if err := l.SetActionLevel("transfer", 2); err != nil {
		t.Fatalf("SetActionLevel failed: %v", err)
	}
	authenticateTestFactor(t, l, "alice", "pw")
	authenticateTestFactor(t, l, "alice", "otp")
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewAssuranceLadder(testLadderConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	current, err := restored.CurrentLevel("alice")
	if err != nil {
		t.Fatalf("CurrentLevel after restore failed: %v", err)
	}
	if current != 3 {
		t.Fatalf("current level = %d, want 3", current)
	}
	if level := authenticateTestFactor(t, restored, "alice", "pw"); level != 3 {
		t.Fatalf("replayed factor after restore = %d, want the level unchanged", level)
	}
	level, err := restored.ActionLevel("transfer")
	if err != nil || level != 2 {
		t.Fatalf("ActionLevel = %d/%v, want 2", level, err)
	}
	if _, err := restored.RequireLevel("alice", "transfer"); err != nil {
		t.Fatalf("RequireLevel after restore failed: %v", err)
	}
	if stats := restored.Stats(); stats.Factors != 2 || stats.HighestLevel != 3 {
		t.Fatalf("stats = %+v, want two factors and a highest level of three", stats)
	}
}

func TestConcurrentStepsOnDistinctPrincipals(t *testing.T) {
	l := impl.NewAssuranceLadder(testLadderConfig())
	registerTestFactor(t, l, "pw", "password", 1)
	registerTestFactor(t, l, "otp", "otp", 2)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			principal := fmt.Sprintf("user-%02d", i)
			if _, err := l.Authenticate(principal, "pw"); err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = l.Authenticate(principal, "otp")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("step-up %d failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		level, err := l.CurrentLevel(fmt.Sprintf("user-%02d", i))
		if err != nil {
			t.Fatalf("CurrentLevel(%d) failed: %v", i, err)
		}
		if level != 3 {
			t.Fatalf("level of user-%02d = %d, want 3", i, level)
		}
	}
}
