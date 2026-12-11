package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-quest-chain-progress"
)

func testQuestConfig() impl.QuestConfig {
	return impl.QuestConfig{
		MaxChains: 8,
		MaxSteps:  5,
		MaxActive: 6,
		StepCap:   100,
	}
}

func defineTestChain(t *testing.T, l *impl.QuestChainLedger, id, owner string) impl.QuestChain {
	t.Helper()
	chain, err := l.DefineChain(id, owner, "chapter-1")
	if err != nil {
		t.Fatalf("DefineChain(%q) failed: %v", id, err)
	}
	return chain
}

func addTestStep(t *testing.T, l *impl.QuestChainLedger, chainID, objective string, required int64) impl.QuestStep {
	t.Helper()
	step, err := l.AddStep(chainID, objective, required)
	if err != nil {
		t.Fatalf("AddStep(%q, %q) failed: %v", chainID, objective, err)
	}
	return step
}

func TestDefineChainStartsDraft(t *testing.T) {
	l := impl.NewQuestChainLedger(testQuestConfig())
	chain := defineTestChain(t, l, "chain-1", "alice")
	if chain.ID != "chain-1" || chain.Owner != "alice" || chain.Chapter != "chapter-1" ||
		chain.Step != 0 || chain.Steps != 0 || chain.State != impl.QuestDraft {
		t.Fatalf("chain = %+v, want a fresh draft chain for alice", chain)
	}
	stored, ok := l.Chain("chain-1")
	if !ok || stored.State != impl.QuestDraft || stored.Owner != "alice" {
		t.Fatalf("stored chain = %+v/%v, want the draft chain", stored, ok)
	}
	if chains := l.Chains("alice"); len(chains) != 1 || chains[0] != "chain-1" {
		t.Fatalf("alice chains = %v, want only chain-1", chains)
	}
	if stats := l.Stats(); stats.Chains != 1 || stats.Active != 0 || stats.Steps != 0 {
		t.Fatalf("stats = %+v, want one draft chain without steps", stats)
	}
}

func TestConfigureReplacesQuestBounds(t *testing.T) {
	l := impl.NewQuestChainLedger(testQuestConfig())
	cfg := impl.QuestConfig{
		MaxChains: 12,
		MaxSteps:  10,
		MaxActive: 10,
		StepCap:   200,
	}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 12; i++ {
		defineTestChain(t, l, fmt.Sprintf("chain-cfg-%02d", i), "alice")
	}
	if stats := l.Stats(); stats.Chains != 12 {
		t.Fatalf("stats = %+v, want twelve chains under the new bound", stats)
	}
}

func TestDefineChainRejectsEmptyAndDuplicate(t *testing.T) {
	l := impl.NewQuestChainLedger(testQuestConfig())
	if _, err := l.DefineChain("", "alice", "chapter-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty identifier error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.DefineChain("chain-bad", "", "chapter-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty owner error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.DefineChain("chain-bad", "alice", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty chapter error = %v, want ErrInvalidArgument", err)
	}
	defineTestChain(t, l, "chain-1", "alice")
	if _, err := l.DefineChain("chain-1", "bob", "chapter-2"); !errors.Is(err, impl.ErrChainExists) {
		t.Fatalf("duplicate chain error = %v, want ErrChainExists", err)
	}
	if stats := l.Stats(); stats.Chains != 1 {
		t.Fatalf("stats = %+v, want one chain after rejected definitions", stats)
	}
}

func TestAddStepsAndStartActivateFirstObjective(t *testing.T) {
	l := impl.NewQuestChainLedger(testQuestConfig())
	defineTestChain(t, l, "chain-1", "alice")
	first := addTestStep(t, l, "chain-1", "gather", 10)
	second := addTestStep(t, l, "chain-1", "deliver", 20)
	if first.Index != 0 || first.Objective != "gather" || first.Required != 10 || first.State != impl.StepLocked {
		t.Fatalf("first step = %+v, want a locked ten-count gather", first)
	}
	if second.Index != 1 || second.Objective != "deliver" || second.State != impl.StepLocked {
		t.Fatalf("second step = %+v, want a locked deliver step", second)
	}
	chain, err := l.Start("chain-1")
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if chain.State != impl.QuestActive || chain.Step != 0 || chain.Steps != 2 {
		t.Fatalf("chain = %+v, want an active two-step chain at step zero", chain)
	}
	firstStored, ok := l.Step("chain-1", 0)
	if !ok || firstStored.State != impl.StepActive {
		t.Fatalf("first step after start = %+v/%v, want active", firstStored, ok)
	}
	secondStored, ok := l.Step("chain-1", 1)
	if !ok || secondStored.State != impl.StepLocked {
		t.Fatalf("second step after start = %+v/%v, want locked", secondStored, ok)
	}
	if count := l.StepCount("chain-1"); count != 2 {
		t.Fatalf("step count = %d, want 2", count)
	}
}

func TestAdvanceCompletesStepAndActivatesNext(t *testing.T) {
	l := impl.NewQuestChainLedger(testQuestConfig())
	defineTestChain(t, l, "chain-1", "alice")
	addTestStep(t, l, "chain-1", "gather", 10)
	addTestStep(t, l, "chain-1", "deliver", 20)
	if _, err := l.Start("chain-1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	advance, err := l.Advance("chain-1", "gather", 4)
	if err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if advance.Progress != 4 || advance.Completed || advance.Index != 0 {
		t.Fatalf("advance = %+v, want four of ten on the first step", advance)
	}
	advance, err = l.Advance("chain-1", "gather", 6)
	if err != nil {
		t.Fatalf("second Advance failed: %v", err)
	}
	if advance.Progress != 10 || !advance.Completed {
		t.Fatalf("advance = %+v, want the first step completed", advance)
	}
	chain, ok := l.Chain("chain-1")
	if !ok || chain.Step != 1 || chain.State != impl.QuestActive {
		t.Fatalf("chain = %+v/%v, want the second step active", chain, ok)
	}
	first, _ := l.Step("chain-1", 0)
	second, _ := l.Step("chain-1", 1)
	if first.State != impl.StepDone || second.State != impl.StepActive {
		t.Fatalf("steps = %+v / %+v, want done then active", first, second)
	}
	if progress := l.Progress("chain-1", 0); progress != 10 {
		t.Fatalf("first progress = %d, want 10", progress)
	}
}

func TestCompleteAfterAllSteps(t *testing.T) {
	l := impl.NewQuestChainLedger(testQuestConfig())
	defineTestChain(t, l, "chain-1", "alice")
	addTestStep(t, l, "chain-1", "gather", 5)
	addTestStep(t, l, "chain-1", "deliver", 5)
	if _, err := l.Start("chain-1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if _, err := l.Advance("chain-1", "gather", 5); err != nil {
		t.Fatalf("first advance failed: %v", err)
	}
	if _, err := l.Advance("chain-1", "deliver", 5); err != nil {
		t.Fatalf("second advance failed: %v", err)
	}
	chain, err := l.Complete("chain-1")
	if err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if chain.State != impl.QuestCompleted || chain.Step != 2 {
		t.Fatalf("chain = %+v, want the completed two-step chain", chain)
	}
	if completed := l.CompletedSteps("chain-1"); len(completed) != 2 || completed[0] != 0 || completed[1] != 1 {
		t.Fatalf("completed steps = %v, want both steps", completed)
	}
	if stats := l.Stats(); stats.Completed != 1 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want one completed chain", stats)
	}
}

func TestAbandonStopsFurtherAdvances(t *testing.T) {
	l := impl.NewQuestChainLedger(testQuestConfig())
	defineTestChain(t, l, "chain-1", "alice")
	addTestStep(t, l, "chain-1", "gather", 10)
	if _, err := l.Start("chain-1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if _, err := l.Advance("chain-1", "gather", 3); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	chain, err := l.Abandon("chain-1")
	if err != nil {
		t.Fatalf("Abandon failed: %v", err)
	}
	if chain.State != impl.QuestAbandoned {
		t.Fatalf("chain = %+v, want the abandoned state", chain)
	}
	if _, err := l.Advance("chain-1", "gather", 1); !errors.Is(err, impl.ErrChainClosed) {
		t.Fatalf("advance after abandon error = %v, want ErrChainClosed", err)
	}
	if progress := l.Progress("chain-1", 0); progress != 3 {
		t.Fatalf("progress = %d, want the original 3", progress)
	}
	if stats := l.Stats(); stats.Abandoned != 1 {
		t.Fatalf("stats = %+v, want one abandoned chain", stats)
	}
}

func TestAdvanceRejectsOutOfOrderObjective(t *testing.T) {
	l := impl.NewQuestChainLedger(testQuestConfig())
	defineTestChain(t, l, "chain-1", "alice")
	addTestStep(t, l, "chain-1", "gather", 10)
	addTestStep(t, l, "chain-1", "deliver", 10)
	if _, err := l.Start("chain-1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if _, err := l.Advance("chain-1", "deliver", 5); !errors.Is(err, impl.ErrObjectiveOrder) {
		t.Fatalf("out of order error = %v, want ErrObjectiveOrder", err)
	}
	if progress := l.Progress("chain-1", 1); progress != 0 {
		t.Fatalf("deliver progress = %d, want 0", progress)
	}
	if progress := l.Progress("chain-1", 0); progress != 0 {
		t.Fatalf("gather progress = %d, want 0", progress)
	}
	first, _ := l.Step("chain-1", 0)
	if first.State != impl.StepActive {
		t.Fatalf("first step = %+v, want still active", first)
	}
}

func TestAdvanceRejectsUnknownObjectiveAndChain(t *testing.T) {
	l := impl.NewQuestChainLedger(testQuestConfig())
	defineTestChain(t, l, "chain-1", "alice")
	addTestStep(t, l, "chain-1", "gather", 10)
	if _, err := l.Start("chain-1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if _, err := l.Advance("chain-1", "missing", 5); !errors.Is(err, impl.ErrObjectiveUnknown) {
		t.Fatalf("unknown objective error = %v, want ErrObjectiveUnknown", err)
	}
	if _, err := l.Advance("chain-missing", "gather", 5); !errors.Is(err, impl.ErrChainNotFound) {
		t.Fatalf("unknown chain error = %v, want ErrChainNotFound", err)
	}
	if stats := l.Stats(); stats.Advances != 0 || stats.Rejections != 2 {
		t.Fatalf("stats = %+v, want two rejections and no advances", stats)
	}
}

func TestAdvanceRejectsCompletedChain(t *testing.T) {
	l := impl.NewQuestChainLedger(testQuestConfig())
	defineTestChain(t, l, "chain-1", "alice")
	addTestStep(t, l, "chain-1", "gather", 5)
	if _, err := l.Start("chain-1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if _, err := l.Advance("chain-1", "gather", 5); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if _, err := l.Complete("chain-1"); err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if _, err := l.Advance("chain-1", "gather", 1); !errors.Is(err, impl.ErrChainClosed) {
		t.Fatalf("advance after complete error = %v, want ErrChainClosed", err)
	}
	if progress := l.Progress("chain-1", 0); progress != 5 {
		t.Fatalf("progress = %d, want the finished 5", progress)
	}
}

func TestAddStepEnforcesStepLimits(t *testing.T) {
	cfg := testQuestConfig()
	cfg.MaxSteps = 2
	cfg.StepCap = 100
	l := impl.NewQuestChainLedger(cfg)
	defineTestChain(t, l, "chain-1", "alice")
	addTestStep(t, l, "chain-1", "gather", 10)
	addTestStep(t, l, "chain-1", "deliver", 10)
	if _, err := l.AddStep("chain-1", "escort", 10); !errors.Is(err, impl.ErrStepLimit) {
		t.Fatalf("step limit error = %v, want ErrStepLimit", err)
	}
	defineTestChain(t, l, "chain-2", "bob")
	if _, err := l.AddStep("chain-2", "over", 101); !errors.Is(err, impl.ErrStepCap) {
		t.Fatalf("step cap error = %v, want ErrStepCap", err)
	}
	if count := l.StepCount("chain-1"); count != 2 {
		t.Fatalf("step count = %d, want 2", count)
	}
}

func TestDefineChainEnforcesChainCap(t *testing.T) {
	cfg := testQuestConfig()
	cfg.MaxChains = 2
	l := impl.NewQuestChainLedger(cfg)
	defineTestChain(t, l, "chain-1", "alice")
	defineTestChain(t, l, "chain-2", "bob")
	if _, err := l.DefineChain("chain-3", "carol", "chapter-1"); !errors.Is(err, impl.ErrChainCap) {
		t.Fatalf("chain cap error = %v, want ErrChainCap", err)
	}
	if stats := l.Stats(); stats.Chains != 2 {
		t.Fatalf("stats = %+v, want two chains", stats)
	}
	if chains := l.Chains("carol"); len(chains) != 0 {
		t.Fatalf("carol chains = %v, want none", chains)
	}
}

func TestSnapshotRestoresProgressAndCurrentStep(t *testing.T) {
	l := impl.NewQuestChainLedger(testQuestConfig())
	defineTestChain(t, l, "chain-1", "alice")
	addTestStep(t, l, "chain-1", "gather", 10)
	addTestStep(t, l, "chain-1", "deliver", 10)
	if _, err := l.Start("chain-1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if _, err := l.Advance("chain-1", "gather", 5); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewQuestChainLedger(testQuestConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stored, ok := restored.Chain("chain-1")
	if !ok || stored.State != impl.QuestActive || stored.Step != 0 || stored.Steps != 2 {
		t.Fatalf("restored chain = %+v/%v, want the active first step", stored, ok)
	}
	if progress := restored.Progress("chain-1", 0); progress != 5 {
		t.Fatalf("restored progress = %d, want 5", progress)
	}
	if chains := restored.Chains("alice"); len(chains) != 1 || chains[0] != "chain-1" {
		t.Fatalf("restored alice chains = %v, want chain-1", chains)
	}
	if _, err := restored.Advance("chain-1", "gather", 5); err != nil {
		t.Fatalf("Advance after restore failed: %v", err)
	}
	if _, err := restored.Advance("chain-1", "deliver", 10); err != nil {
		t.Fatalf("second advance after restore failed: %v", err)
	}
	if _, err := restored.Complete("chain-1"); err != nil {
		t.Fatalf("Complete after restore failed: %v", err)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	l := impl.NewQuestChainLedger(testQuestConfig())
	defineTestChain(t, l, "chain-1", "alice")
	addTestStep(t, l, "chain-1", "gather", 10)
	if _, err := l.Start("chain-1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if _, err := l.Advance("chain-1", "gather", 4); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := l.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken snapshot error = %v, want ErrBadSnapshot", err)
	}
	if progress := l.Progress("chain-1", 0); progress != 4 {
		t.Fatalf("progress after rejected restore = %d, want 4", progress)
	}
	if chain, ok := l.Chain("chain-1"); !ok || chain.State != impl.QuestActive || chain.Step != 0 {
		t.Fatalf("chain after rejected restore = %+v/%v, want the untouched active chain", chain, ok)
	}
}

func TestConcurrentDistinctChainsAreIsolated(t *testing.T) {
	cfg := testQuestConfig()
	cfg.MaxChains = 16
	cfg.MaxActive = 16
	l := impl.NewQuestChainLedger(cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		defineTestChain(t, l, fmt.Sprintf("chain-%02d", i), fmt.Sprintf("owner-%02d", i))
		addTestStep(t, l, fmt.Sprintf("chain-%02d", i), "gather", 10)
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			chainID := fmt.Sprintf("chain-%02d", i)
			if _, err := l.Start(chainID); err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = l.Advance(chainID, "gather", 10)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("chain %d failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		chainID := fmt.Sprintf("chain-%02d", i)
		if completed := l.CompletedSteps(chainID); len(completed) != 1 || completed[0] != 0 {
			t.Fatalf("chain %s completed = %v, want only step 0", chainID, completed)
		}
		if progress := l.Progress(chainID, 0); progress != 10 {
			t.Fatalf("chain %s progress = %d, want 10", chainID, progress)
		}
	}
	if stats := l.Stats(); stats.Advances != workers || stats.Active != workers {
		t.Fatalf("stats = %+v, want %d advances on %d active chains", stats, workers, workers)
	}
}
