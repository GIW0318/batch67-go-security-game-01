package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-ebpf-verify-budget"
)

func testVerifyConfig() impl.VerifyConfig {
	return impl.VerifyConfig{
		MaxPrograms:     8,
		MaxInstructions: 100,
		MaxComplexity:   50,
		MaxHelpers:      4,
		MaxComparisons:  32,
		AllowPrivileged: false,
	}
}

func submitTestProgram(t *testing.T, b *impl.VerifyBudget, id, hash string) impl.Program {
	t.Helper()
	program, err := b.SubmitProgram(id, hash, "socket", 20, 10, false, []string{"map_lookup"})
	if err != nil {
		t.Fatalf("SubmitProgram(%q) failed: %v", id, err)
	}
	return program
}

func verifyTestProgram(t *testing.T, b *impl.VerifyBudget, id string) impl.Verdict {
	t.Helper()
	verdict, err := b.Verify(id)
	if err != nil {
		t.Fatalf("Verify(%q) failed: %v", id, err)
	}
	return verdict
}

func TestSubmitProgramStartsSubmitted(t *testing.T) {
	b := impl.NewVerifyBudget(testVerifyConfig())
	program := submitTestProgram(t, b, "prog-1", "hash-1")
	if program.ID != "prog-1" || program.Hash != "hash-1" || program.Type != "socket" || program.Instructions != 20 || program.Complexity != 10 || program.Privileged || program.State != impl.ProgSubmitted || len(program.Helpers) != 1 || program.Helpers[0] != "map_lookup" {
		t.Fatalf("program = %+v, want a submitted socket program", program)
	}
	view, ok := b.ProgramView("prog-1")
	if !ok || view.State != impl.ProgSubmitted {
		t.Fatalf("ProgramView = %+v/%v, want the submitted program", view, ok)
	}
	if stats := b.Stats(); stats.Programs != 1 || stats.Verified != 0 {
		t.Fatalf("stats = %+v, want one submitted program", stats)
	}
}

func TestConfigureReplacesVerifyLimits(t *testing.T) {
	b := impl.NewVerifyBudget(testVerifyConfig())
	cfg := impl.VerifyConfig{
		MaxPrograms:     6,
		MaxInstructions: 200,
		MaxComplexity:   80,
		MaxHelpers:      6,
		MaxComparisons:  40,
		AllowPrivileged: true,
	}
	if err := b.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := b.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 5; i++ {
		submitTestProgram(t, b, fmt.Sprintf("prog-%d", i), fmt.Sprintf("hash-%d", i))
	}
	if count := b.ProgramCount(); count != 5 {
		t.Fatalf("ProgramCount = %d, want 5", count)
	}
}

func TestRejectsInvalidVerifyConfigAndInput(t *testing.T) {
	b := impl.NewVerifyBudget(testVerifyConfig())
	if err := b.Configure(impl.VerifyConfig{MaxPrograms: 0, MaxInstructions: 100, MaxComplexity: 50, MaxHelpers: 4, MaxComparisons: 32}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero program limit error = %v, want ErrInvalidArgument", err)
	}
	if err := b.Configure(impl.VerifyConfig{MaxPrograms: 4, MaxInstructions: 0, MaxComplexity: 50, MaxHelpers: 4, MaxComparisons: 32}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero instruction limit error = %v, want ErrInvalidArgument", err)
	}
	if _, err := b.SubmitProgram("", "hash", "socket", 10, 5, false, nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty id error = %v, want ErrInvalidArgument", err)
	}
	if _, err := b.SubmitProgram("prog", "", "socket", 10, 5, false, nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty hash error = %v, want ErrInvalidArgument", err)
	}
	if _, err := b.SubmitProgram("prog", "hash", "", 10, 5, false, nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty type error = %v, want ErrInvalidArgument", err)
	}
	if _, err := b.SubmitProgram("prog", "hash", "socket", 0, 5, false, nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero instructions error = %v, want ErrInvalidArgument", err)
	}
	if got := b.Config(); got != testVerifyConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestVerifyAllowsProgramWithinBudget(t *testing.T) {
	b := impl.NewVerifyBudget(testVerifyConfig())
	if err := b.AllowHelper("socket", "map_lookup"); err != nil {
		t.Fatalf("AllowHelper failed: %v", err)
	}
	submitTestProgram(t, b, "prog-ok", "hash-ok")
	verdict := verifyTestProgram(t, b, "prog-ok")
	if !verdict.Allowed || verdict.ProgramID != "prog-ok" || verdict.Reason != "" || verdict.Generation != 1 {
		t.Fatalf("verdict = %+v, want an allowed first-generation verdict", verdict)
	}
	if verdict.Checks <= 0 || verdict.Checks > b.Config().MaxComparisons {
		t.Fatalf("checks = %d, want within the comparison budget", verdict.Checks)
	}
	program, ok := b.ProgramView("prog-ok")
	if !ok || program.State != impl.ProgVerified || program.Generation != 1 {
		t.Fatalf("program = %+v/%v, want the verified state at generation one", program, ok)
	}
	if stats := b.Stats(); stats.Verified != 1 || stats.RejectedPrograms != 0 {
		t.Fatalf("stats = %+v, want one verified program", stats)
	}
}

func TestLoadConsumesVerifiedProgramOnce(t *testing.T) {
	b := impl.NewVerifyBudget(testVerifyConfig())
	if err := b.AllowHelper("socket", "map_lookup"); err != nil {
		t.Fatalf("AllowHelper failed: %v", err)
	}
	submitTestProgram(t, b, "prog-load", "hash-load")
	verifyTestProgram(t, b, "prog-load")
	loaded, err := b.Load("prog-load")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if loaded.State != impl.ProgLoaded {
		t.Fatalf("program = %+v, want the loaded state", loaded)
	}
	if count := b.LoadedCount(); count != 1 {
		t.Fatalf("LoadedCount = %d, want 1", count)
	}
	if _, err := b.Load("prog-load"); !errors.Is(err, impl.ErrAlreadyLoaded) {
		t.Fatalf("second load error = %v, want ErrAlreadyLoaded", err)
	}
}

func TestGenerationBumpInvalidatesVerdict(t *testing.T) {
	b := impl.NewVerifyBudget(testVerifyConfig())
	if err := b.AllowHelper("socket", "map_lookup"); err != nil {
		t.Fatalf("AllowHelper failed: %v", err)
	}
	submitTestProgram(t, b, "prog-gen", "hash-gen")
	verifyTestProgram(t, b, "prog-gen")
	if generation := b.BumpGeneration(); generation != 2 {
		t.Fatalf("BumpGeneration = %d, want 2", generation)
	}
	if _, err := b.Load("prog-gen"); !errors.Is(err, impl.ErrStaleVerdict) {
		t.Fatalf("load with stale verdict error = %v, want ErrStaleVerdict", err)
	}
	verdict := verifyTestProgram(t, b, "prog-gen")
	if !verdict.Allowed || verdict.Generation != 2 {
		t.Fatalf("verdict = %+v, want an allowed second-generation verdict", verdict)
	}
	if _, err := b.Load("prog-gen"); err != nil {
		t.Fatalf("Load after re-verification failed: %v", err)
	}
}

func TestRevokeReleasesLoadedSlot(t *testing.T) {
	b := impl.NewVerifyBudget(testVerifyConfig())
	if err := b.AllowHelper("socket", "map_lookup"); err != nil {
		t.Fatalf("AllowHelper failed: %v", err)
	}
	submitTestProgram(t, b, "prog-revoke", "hash-revoke")
	verifyTestProgram(t, b, "prog-revoke")
	if _, err := b.Load("prog-revoke"); err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	revoked, err := b.Revoke("prog-revoke")
	if err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	if revoked.State != impl.ProgRevoked {
		t.Fatalf("program = %+v, want the revoked state", revoked)
	}
	if count := b.LoadedCount(); count != 0 {
		t.Fatalf("LoadedCount = %d, want 0", count)
	}
	if _, err := b.Load("prog-revoke"); !errors.Is(err, impl.ErrProgramRevoked) {
		t.Fatalf("load after revoke error = %v, want ErrProgramRevoked", err)
	}
	if _, err := b.Verify("prog-revoke"); !errors.Is(err, impl.ErrProgramState) {
		t.Fatalf("verify after revoke error = %v, want ErrProgramState", err)
	}
}

func TestVerifyRejectsOverBudgetProgram(t *testing.T) {
	b := impl.NewVerifyBudget(testVerifyConfig())
	if _, err := b.SubmitProgram("prog-long", "hash-long", "socket", 101, 10, false, nil); err != nil {
		t.Fatalf("SubmitProgram failed: %v", err)
	}
	if _, err := b.Verify("prog-long"); !errors.Is(err, impl.ErrComplexity) {
		t.Fatalf("instruction over budget error = %v, want ErrComplexity", err)
	}
	if _, err := b.SubmitProgram("prog-deep", "hash-deep", "socket", 10, 51, false, nil); err != nil {
		t.Fatalf("SubmitProgram failed: %v", err)
	}
	if _, err := b.Verify("prog-deep"); !errors.Is(err, impl.ErrComplexity) {
		t.Fatalf("complexity over budget error = %v, want ErrComplexity", err)
	}
	if _, err := b.SubmitProgram("prog-edge", "hash-edge", "socket", 100, 50, false, nil); err != nil {
		t.Fatalf("SubmitProgram failed: %v", err)
	}
	if verdict := verifyTestProgram(t, b, "prog-edge"); !verdict.Allowed {
		t.Fatalf("verdict = %+v, want the exact budget to be allowed", verdict)
	}
	if stats := b.Stats(); stats.RejectedPrograms != 2 {
		t.Fatalf("stats = %+v, want two rejected programs", stats)
	}
}

func TestVerifyRejectsPrivilegedProgramWithoutAllowance(t *testing.T) {
	b := impl.NewVerifyBudget(testVerifyConfig())
	if _, err := b.SubmitProgram("prog-priv", "hash-priv", "sched", 10, 5, true, nil); err != nil {
		t.Fatalf("SubmitProgram failed: %v", err)
	}
	if _, err := b.Verify("prog-priv"); !errors.Is(err, impl.ErrPrivilege) {
		t.Fatalf("privileged program error = %v, want ErrPrivilege", err)
	}
	cfg := testVerifyConfig()
	cfg.AllowPrivileged = true
	if err := b.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if _, err := b.SubmitProgram("prog-priv-2", "hash-priv-2", "sched", 10, 5, true, nil); err != nil {
		t.Fatalf("SubmitProgram failed: %v", err)
	}
	if verdict := verifyTestProgram(t, b, "prog-priv-2"); !verdict.Allowed {
		t.Fatalf("verdict = %+v, want the privileged program allowed", verdict)
	}
}

func TestVerifyRejectsUnknownHelperAndUnknownProgram(t *testing.T) {
	b := impl.NewVerifyBudget(testVerifyConfig())
	if _, err := b.Verify("ghost"); !errors.Is(err, impl.ErrProgramNotFound) {
		t.Fatalf("unknown program error = %v, want ErrProgramNotFound", err)
	}
	if _, err := b.SubmitProgram("prog-helper", "hash-helper", "socket", 10, 5, false, []string{"bogus_helper"}); err != nil {
		t.Fatalf("SubmitProgram failed: %v", err)
	}
	if _, err := b.Verify("prog-helper"); !errors.Is(err, impl.ErrHelperUnknown) {
		t.Fatalf("unknown helper error = %v, want ErrHelperUnknown", err)
	}
	if err := b.AllowHelper("socket", "map_lookup"); err != nil {
		t.Fatalf("AllowHelper failed: %v", err)
	}
	if err := b.AllowHelper("socket", "map_lookup"); !errors.Is(err, impl.ErrHelperExists) {
		t.Fatalf("duplicate helper error = %v, want ErrHelperExists", err)
	}
	if err := b.RevokeHelper("socket", "ghost"); !errors.Is(err, impl.ErrHelperNotFound) {
		t.Fatalf("unknown helper revoke error = %v, want ErrHelperNotFound", err)
	}
	if allowed, err := b.HelperAllowed("socket", "map_lookup"); err != nil || !allowed {
		t.Fatalf("HelperAllowed = %v/%v, want true", allowed, err)
	}
}

func TestProgramCapacityIsEnforced(t *testing.T) {
	cfg := testVerifyConfig()
	cfg.MaxPrograms = 2
	b := impl.NewVerifyBudget(cfg)
	first := submitTestProgram(t, b, "prog-a", "hash-a")
	submitTestProgram(t, b, "prog-b", "hash-b")
	if _, err := b.SubmitProgram("prog-c", "hash-c", "socket", 10, 5, false, nil); !errors.Is(err, impl.ErrProgramCap) {
		t.Fatalf("program over capacity error = %v, want ErrProgramCap", err)
	}
	if _, err := b.Revoke(first.ID); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	submitTestProgram(t, b, "prog-c", "hash-c")
	if count := b.ProgramCount(); count != 3 {
		t.Fatalf("ProgramCount = %d, want three registered programs", count)
	}
}

func TestHelperCapacityIsEnforced(t *testing.T) {
	cfg := testVerifyConfig()
	cfg.MaxHelpers = 2
	b := impl.NewVerifyBudget(cfg)
	if err := b.AllowHelper("socket", "helper-a"); err != nil {
		t.Fatalf("AllowHelper failed: %v", err)
	}
	if err := b.AllowHelper("socket", "helper-b"); err != nil {
		t.Fatalf("AllowHelper failed: %v", err)
	}
	if err := b.AllowHelper("socket", "helper-c"); !errors.Is(err, impl.ErrHelperCap) {
		t.Fatalf("helper over capacity error = %v, want ErrHelperCap", err)
	}
	helpers, err := b.Helpers("socket")
	if err != nil || len(helpers) != 2 {
		t.Fatalf("Helpers = %+v/%v, want two helpers", helpers, err)
	}
}

func TestDuplicateProgramAndHashAreRejected(t *testing.T) {
	b := impl.NewVerifyBudget(testVerifyConfig())
	submitTestProgram(t, b, "prog-dup", "hash-dup")
	if _, err := b.SubmitProgram("prog-dup", "hash-other", "socket", 10, 5, false, nil); !errors.Is(err, impl.ErrProgramExists) {
		t.Fatalf("duplicate program error = %v, want ErrProgramExists", err)
	}
	if _, err := b.SubmitProgram("prog-other", "hash-dup", "socket", 10, 5, false, nil); !errors.Is(err, impl.ErrHashExists) {
		t.Fatalf("duplicate hash error = %v, want ErrHashExists", err)
	}
	if _, err := b.Load("prog-dup"); !errors.Is(err, impl.ErrProgramState) {
		t.Fatalf("load before verify error = %v, want ErrProgramState", err)
	}
}

func TestSnapshotRestoresProgramsAndGeneration(t *testing.T) {
	b := impl.NewVerifyBudget(testVerifyConfig())
	if err := b.AllowHelper("socket", "map_lookup"); err != nil {
		t.Fatalf("AllowHelper failed: %v", err)
	}
	submitTestProgram(t, b, "prog-p1", "hash-p1")
	verifyTestProgram(t, b, "prog-p1")
	submitTestProgram(t, b, "prog-p2", "hash-p2")
	verifyTestProgram(t, b, "prog-p2")
	if _, err := b.Load("prog-p2"); err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	submitTestProgram(t, b, "prog-p3", "hash-p3")
	if _, err := b.Revoke("prog-p3"); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	if generation := b.BumpGeneration(); generation != 2 {
		t.Fatalf("BumpGeneration = %d, want 2", generation)
	}
	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewVerifyBudget(testVerifyConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if generation := restored.Generation(); generation != 2 {
		t.Fatalf("Generation = %d, want 2", generation)
	}
	if view, ok := restored.ProgramView("prog-p1"); !ok || view.State != impl.ProgVerified {
		t.Fatalf("program = %+v/%v, want the verified program", view, ok)
	}
	if view, ok := restored.ProgramView("prog-p2"); !ok || view.State != impl.ProgLoaded {
		t.Fatalf("program = %+v/%v, want the loaded program", view, ok)
	}
	if view, ok := restored.ProgramView("prog-p3"); !ok || view.State != impl.ProgRevoked {
		t.Fatalf("program = %+v/%v, want the revoked program", view, ok)
	}
	if _, err := restored.Load("prog-p1"); !errors.Is(err, impl.ErrStaleVerdict) {
		t.Fatalf("load with restored stale verdict error = %v, want ErrStaleVerdict", err)
	}
	if verdict := verifyTestProgram(t, restored, "prog-p1"); !verdict.Allowed || verdict.Generation != 2 {
		t.Fatalf("verdict = %+v, want an allowed second-generation verdict", verdict)
	}
	if _, err := restored.Load("prog-p1"); err != nil {
		t.Fatalf("Load after re-verification failed: %v", err)
	}
	if err := restored.Restore([]byte("{bad")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if view, ok := restored.ProgramView("prog-p2"); !ok || view.State != impl.ProgLoaded {
		t.Fatalf("program after rejected restore = %+v/%v, want it intact", view, ok)
	}
}

func TestConcurrentDistinctPrograms(t *testing.T) {
	cfg := testVerifyConfig()
	cfg.MaxPrograms = 8
	b := impl.NewVerifyBudget(cfg)
	if err := b.AllowHelper("socket", "map_lookup"); err != nil {
		t.Fatalf("AllowHelper failed: %v", err)
	}
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("prog-%02d", i)
			if _, err := b.SubmitProgram(id, fmt.Sprintf("hash-%02d", i), "socket", 20, 10, false, []string{"map_lookup"}); err != nil {
				errs[i] = err
				return
			}
			if _, err := b.Verify(id); err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = b.Load(id)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("program %d failed: %v", i, err)
		}
	}
	if count := b.LoadedCount(); count != workers {
		t.Fatalf("LoadedCount = %d, want %d", count, workers)
	}
	if stats := b.Stats(); stats.Verified != workers || stats.Loaded != workers {
		t.Fatalf("stats = %+v, want %d verified and loaded programs", stats, workers)
	}
}
