package task

import (
	"errors"
	"fmt"
	"sort"
	"testing"
	"time"

	impl "gsb/batch67-go-security-incident-playbook-checkpoint"
)

func TestManualRevisionPurgesAndReorders(t *testing.T) {
	runner := impl.NewPlaybookRun(testPlaybookConfig())
	publishPlaybook(t, runner, 3, namedPlaybookSteps("a", "b", "c"))
	startIncident(t, runner, "inc-1", 3)
	completeStep(t, runner, "inc-1", "a")
	completeStep(t, runner, "inc-1", "b")
	report := publishPlaybook(t, runner, 4, namedPlaybookSteps("b", "c"))
	if report.Purged != 1 || report.Removed != 1 || report.Kept != 2 {
		t.Fatalf("report = %+v", report)
	}
	incident, _ := runner.Incident("inc-1")
	if incident.Completed != 1 || incident.State != impl.IncidentOpen {
		t.Fatalf("incident = %+v", incident)
	}
	if got := runner.CompletedSteps("inc-1"); len(got) != 1 || got[0] != "b" {
		t.Fatalf("completed = %v", got)
	}
	if got := runner.CheckpointCount(); got != 1 {
		t.Fatalf("checkpoints = %d", got)
	}
	next := completeStep(t, runner, "inc-1", "c")
	if next.Order != 2 || next.PlaybookRevision != 4 {
		t.Fatalf("next = %+v", next)
	}
	audit, err := runner.Audit()
	if err != nil || audit.Orphaned != 0 {
		t.Fatalf("audit = %+v, err=%v", audit, err)
	}
}

func TestManualOrderRejectionIsAtomic(t *testing.T) {
	runner := impl.NewPlaybookRun(testPlaybookConfig())
	publishPlaybook(t, runner, 3, namedPlaybookSteps("a", "b", "c"))
	startIncident(t, runner, "inc-1", 3)
	before, _ := runner.Incident("inc-1")
	statsBefore := runner.Stats()
	if _, err := runner.Complete("inc-1", "b"); !errors.Is(err, impl.ErrStepOrder) {
		t.Fatalf("err = %v", err)
	}
	after, _ := runner.Incident("inc-1")
	if after != before || runner.CheckpointCount() != 0 || runner.Generation() != 2 {
		t.Fatalf("state changed: before=%+v after=%+v cp=%d gen=%d", before, after, runner.CheckpointCount(), runner.Generation())
	}
	statsAfter := runner.Stats()
	if statsAfter.Rejected != statsBefore.Rejected+1 || statsAfter.Completions != statsBefore.Completions {
		t.Fatalf("stats before=%+v after=%+v", statsBefore, statsAfter)
	}
}

func TestManualConsolidateKeepsDrainingInterleavedGrowth(t *testing.T) {
	cfg := testPlaybookConfig()
	cfg.RevisionWindow = 2
	cfg.ConsolidateBudget = 1
	runner := impl.NewPlaybookRun(cfg)
	publishPlaybook(t, runner, 3, testPlaybookSteps(12))
	startIncident(t, runner, "inc-1", 3)
	for i := 1; i <= 12; i++ {
		completeStep(t, runner, "inc-1", fmt.Sprintf("step-%d", i))
		if i >= 3 {
			report, err := runner.Consolidate()
			if err != nil {
				t.Fatal(err)
			}
			if report.Examined > cfg.ConsolidateBudget {
				t.Fatalf("examined %d", report.Examined)
			}
		}
	}
	deadline := 0
	for runner.CheckpointCount() > cfg.RevisionWindow && deadline < 12 {
		report, err := runner.Consolidate()
		if err != nil {
			t.Fatal(err)
		}
		if report.Examined > cfg.ConsolidateBudget {
			t.Fatalf("examined %d", report.Examined)
		}
		deadline++
	}
	if runner.CheckpointCount() > cfg.RevisionWindow {
		t.Fatalf("stale checkpoints remain: %d", runner.CheckpointCount())
	}
	history := runner.Checkpoints("inc-1")
	if len(history) != cfg.RevisionWindow || history[len(history)-1].Order != 12 {
		t.Fatalf("history = %+v", history)
	}
	audit, err := runner.Audit()
	if err != nil || audit.Orphaned != 0 || audit.Markers != 12 {
		t.Fatalf("audit = %+v err=%v", audit, err)
	}
}

func TestManualRestoreOldSnapshotDropsDeletedStep(t *testing.T) {
	old := impl.NewPlaybookRun(testPlaybookConfig())
	publishPlaybook(t, old, 3, namedPlaybookSteps("a", "b", "c"))
	startIncident(t, old, "inc-1", 3)
	completeStep(t, old, "inc-1", "a")
	completeStep(t, old, "inc-1", "b")
	completeStep(t, old, "inc-1", "c")
	data, err := old.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	current := impl.NewPlaybookRun(impl.PlaybookConfig{MaxSteps: 2, RevisionWindow: 1, RunCap: 1, ConsolidateBudget: 1})
	publishPlaybook(t, current, 4, namedPlaybookSteps("a", "b"))
	if err := current.Restore(data); err != nil {
		t.Fatal(err)
	}
	incident, _ := current.Incident("inc-1")
	if incident.Completed != 2 || incident.State != impl.IncidentSettled {
		t.Fatalf("incident = %+v", incident)
	}
	if got := current.CompletedSteps("inc-1"); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("completed = %v", got)
	}
	history := current.Checkpoints("inc-1")
	if len(history) != 2 || history[0].StepID != "a" || history[1].StepID != "b" {
		t.Fatalf("history = %+v", history)
	}
	if current.Config().MaxSteps != testPlaybookConfig().MaxSteps {
		t.Fatalf("config = %+v", current.Config())
	}
	audit, err := current.Audit()
	if err != nil || audit.Orphaned != 0 {
		t.Fatalf("audit = %+v err=%v", audit, err)
	}
}

func TestManualPrependStepPreservesValidMarkers(t *testing.T) {
	runner := impl.NewPlaybookRun(testPlaybookConfig())
	publishPlaybook(t, runner, 3, namedPlaybookSteps("a", "b"))
	startIncident(t, runner, "inc-1", 3)
	completeStep(t, runner, "inc-1", "a")
	completeStep(t, runner, "inc-1", "b")
	publishPlaybook(t, runner, 4, namedPlaybookSteps("x", "a", "b"))
	incident, _ := runner.Incident("inc-1")
	if incident.Completed != 2 || incident.State != impl.IncidentOpen {
		t.Fatalf("incident = %+v", incident)
	}
	if got := runner.CompletedSteps("inc-1"); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("completed = %v", got)
	}
	next := completeStep(t, runner, "inc-1", "x")
	if next.Order != 1 {
		t.Fatalf("next = %+v", next)
	}
	incident, _ = runner.Incident("inc-1")
	if incident.Completed != 3 || incident.State != impl.IncidentSettled {
		t.Fatalf("incident = %+v", incident)
	}
	history := runner.Checkpoints("inc-1")
	if len(history) != 3 || history[0].StepID != "x" || history[1].StepID != "a" || history[2].StepID != "b" {
		t.Fatalf("history = %+v", history)
	}
	if latest, ok := runner.LatestCheckpoint("inc-1"); !ok || latest.StepID != "b" {
		t.Fatalf("latest = %+v/%v", latest, ok)
	}
}

func TestManualLargeCheckpointLatencyAndMemory(t *testing.T) {
	const count = 50000
	cfg := impl.PlaybookConfig{MaxSteps: count, RevisionWindow: 4, RunCap: 4, ConsolidateBudget: 120}
	runner := impl.NewPlaybookRun(cfg)
	steps := make([]impl.Step, count)
	for i := range steps {
		steps[i] = impl.Step{StepID: fmt.Sprintf("s-%05d", i), Order: i + 1}
	}
	publishPlaybook(t, runner, 3, steps)
	startIncident(t, runner, "inc-1", 3)

	completeTimes := make([]time.Duration, 0, count)
	for i := range steps {
		start := time.Now()
		completeStep(t, runner, "inc-1", steps[i].StepID)
		completeTimes = append(completeTimes, time.Since(start))
	}
	historyTimes := make([]time.Duration, 0, 100)
	for i := 0; i < 100; i++ {
		start := time.Now()
		_ = runner.Checkpoints("inc-1")
		historyTimes = append(historyTimes, time.Since(start))
	}
	consolidateTimes := make([]time.Duration, 0, 100)
	for i := 0; i < 100; i++ {
		start := time.Now()
		_, _ = runner.Consolidate()
		consolidateTimes = append(consolidateTimes, time.Since(start))
	}
	p99 := func(values []time.Duration) time.Duration {
		sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
		return values[(len(values)*99)/100]
	}
	t.Logf("complete p99=%v history p99=%v consolidate p99=%v resident=%d cp=%d", p99(completeTimes), p99(historyTimes), p99(consolidateTimes), runner.ResidentBytes(), runner.CheckpointCount())
	if p99(completeTimes) > 2*time.Millisecond {
		t.Fatalf("complete p99 = %v", p99(completeTimes))
	}
	if p99(historyTimes) > 2*time.Millisecond {
		t.Fatalf("history p99 = %v", p99(historyTimes))
	}
	if p99(consolidateTimes) > 5*time.Millisecond {
		t.Fatalf("consolidate p99 = %v", p99(consolidateTimes))
	}
	if runner.ResidentBytes() > 64<<20 {
		t.Fatalf("resident = %d", runner.ResidentBytes())
	}
}

func TestManualManyIncidentsStayUnderMemoryBound(t *testing.T) {
	const count = 30000
	cfg := impl.PlaybookConfig{MaxSteps: 1, RevisionWindow: 4, RunCap: count, ConsolidateBudget: 128}
	runner := impl.NewPlaybookRun(cfg)
	publishPlaybook(t, runner, 3, namedPlaybookSteps("done"))
	for i := 0; i < count; i++ {
		startIncident(t, runner, fmt.Sprintf("inc-%05d", i), 3)
		completeStep(t, runner, fmt.Sprintf("inc-%05d", i), "done")
	}
	if got := runner.CheckpointCount(); got != count {
		t.Fatalf("checkpoints = %d", got)
	}
	if got := runner.ResidentBytes(); got > 64<<20 {
		t.Fatalf("resident = %d", got)
	}
	for i := 0; i < 10; i++ {
		report, err := runner.Consolidate()
		if err != nil {
			t.Fatal(err)
		}
		if report.Examined > cfg.ConsolidateBudget {
			t.Fatalf("examined = %d", report.Examined)
		}
	}
}
