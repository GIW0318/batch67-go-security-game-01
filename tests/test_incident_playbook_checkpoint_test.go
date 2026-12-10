package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-incident-playbook-checkpoint"
)

func testPlaybookConfig() impl.PlaybookConfig {
	return impl.PlaybookConfig{
		MaxSteps:          12,
		RevisionWindow:    4,
		RunCap:            4,
		ConsolidateBudget: 2,
	}
}

func testPlaybookSteps(count int) []impl.Step {
	steps := make([]impl.Step, 0, count)
	for i := 0; i < count; i++ {
		steps = append(steps, impl.Step{StepID: fmt.Sprintf("step-%d", i+1), Order: i + 1})
	}
	return steps
}

func namedPlaybookSteps(stepIDs ...string) []impl.Step {
	steps := make([]impl.Step, 0, len(stepIDs))
	for i, stepID := range stepIDs {
		steps = append(steps, impl.Step{StepID: stepID, Order: i + 1})
	}
	return steps
}

func newTestPlaybookRun(t *testing.T, cfg impl.PlaybookConfig) *impl.PlaybookRun {
	t.Helper()
	return impl.NewPlaybookRun(cfg)
}

func publishPlaybook(t *testing.T, runner *impl.PlaybookRun, revision uint64, steps []impl.Step) impl.PublishReport {
	t.Helper()
	report, err := runner.PublishPlaybook(revision, steps)
	if err != nil {
		t.Fatalf("PublishPlaybook(%d, %d steps): %v", revision, len(steps), err)
	}
	return report
}

func startIncident(t *testing.T, runner *impl.PlaybookRun, incidentID string, revision uint64) impl.Incident {
	t.Helper()
	incident, err := runner.Start(incidentID, revision)
	if err != nil {
		t.Fatalf("Start(%s, %d): %v", incidentID, revision, err)
	}
	return incident
}

func completeStep(t *testing.T, runner *impl.PlaybookRun, incidentID, stepID string) impl.Checkpoint {
	t.Helper()
	checkpoint, err := runner.Complete(incidentID, stepID)
	if err != nil {
		t.Fatalf("Complete(%s, %s): %v", incidentID, stepID, err)
	}
	return checkpoint
}

func TestNewPlaybookRunStartsEmpty(t *testing.T) {
	cfg := testPlaybookConfig()
	runner := newTestPlaybookRun(t, cfg)
	if got := runner.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := runner.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh runner", got)
	}
	if got := runner.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want playbook revision 0", got)
	}
	if got := runner.IncidentCount(); got != 0 {
		t.Fatalf("IncidentCount() = %d, want no incidents", got)
	}
	if got := runner.StepCount(); got != 0 {
		t.Fatalf("StepCount() = %d, want no steps", got)
	}
	if got := runner.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() = %d, want no tickets", got)
	}
	if got := runner.CheckpointCount(); got != 0 {
		t.Fatalf("CheckpointCount() = %d, want no checkpoints", got)
	}
	if got := runner.Steps(); len(got) != 0 {
		t.Fatalf("Steps() = %+v, want no steps", got)
	}
	if _, ok := runner.Incident("inc-1"); ok {
		t.Fatal("Incident reported an incident that was never started")
	}
	if got := runner.Incidents(); len(got) != 0 {
		t.Fatalf("Incidents() = %+v, want no incidents", got)
	}
	if got := runner.CompletedSteps("inc-1"); len(got) != 0 {
		t.Fatalf("CompletedSteps(inc-1) = %+v, want no steps", got)
	}
	if got := runner.Checkpoints("inc-1"); len(got) != 0 {
		t.Fatalf("Checkpoints(inc-1) = %+v, want no checkpoints", got)
	}
	if _, ok := runner.LatestCheckpoint("inc-1"); ok {
		t.Fatal("LatestCheckpoint reported a checkpoint that was never written")
	}
	if got := runner.IncidentsByRevision(3); len(got) != 0 {
		t.Fatalf("IncidentsByRevision(3) = %+v, want no incidents", got)
	}
	if stats := runner.Stats(); stats.Incidents != 0 || stats.Open != 0 || stats.Completions != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want a fresh runner", stats)
	}
	audit, err := runner.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Incidents != 0 || audit.Steps != 0 || audit.Checkpoints != 0 || audit.Markers != 0 || audit.Orphaned != 0 {
		t.Fatalf("Audit() = %+v, want an empty runner", audit)
	}
	report := publishPlaybook(t, runner, 3, namedPlaybookSteps("step-isolate", "step-contain"))
	if report.Revision != 3 || report.Added != 2 || report.Removed != 0 || report.Kept != 0 || report.Purged != 0 || report.Generation != 2 {
		t.Fatalf("PublishPlaybook = %+v, want two added steps at revision 3 and generation 2", report)
	}
	if got := runner.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
	if got := runner.StepCount(); got != 2 {
		t.Fatalf("StepCount() = %d, want 2", got)
	}
	steps := runner.Steps()
	if len(steps) != 2 || steps[0].StepID != "step-isolate" || steps[0].Order != 1 || steps[1].StepID != "step-contain" {
		t.Fatalf("Steps() = %+v, want the two published steps in order", steps)
	}
}

func TestConfigureAcceptsWiderBounds(t *testing.T) {
	runner := newTestPlaybookRun(t, testPlaybookConfig())
	wider := impl.PlaybookConfig{MaxSteps: 24, RevisionWindow: 8, RunCap: 32, ConsolidateBudget: 6}
	if err := runner.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := runner.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := runner.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	publishPlaybook(t, runner, 3, namedPlaybookSteps("step-isolate"))
	startIncident(t, runner, "inc-1", 3)
	tighter := wider
	tighter.RunCap = 1
	if err := runner.Configure(tighter); err != nil {
		t.Fatalf("Configure at the current open incident count: %v", err)
	}
	if got := runner.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after the second accepted configuration", got)
	}
	if _, err := runner.Start("inc-2", 3); !errors.Is(err, impl.ErrRunLimit) {
		t.Fatalf("Start beyond the tightened capacity = %v, want ErrRunLimit", err)
	}
	if got := runner.Config(); got != tighter {
		t.Fatalf("Config() after the rejected start = %+v, want %+v", got, tighter)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testPlaybookConfig()
	runner := newTestPlaybookRun(t, cfg)
	cases := []struct {
		name string
		cfg  impl.PlaybookConfig
	}{
		{"zero steps", impl.PlaybookConfig{MaxSteps: 0, RevisionWindow: 2, RunCap: 2, ConsolidateBudget: 2}},
		{"negative steps", impl.PlaybookConfig{MaxSteps: -2, RevisionWindow: 2, RunCap: 2, ConsolidateBudget: 2}},
		{"zero window", impl.PlaybookConfig{MaxSteps: 4, RevisionWindow: 0, RunCap: 2, ConsolidateBudget: 2}},
		{"zero capacity", impl.PlaybookConfig{MaxSteps: 4, RevisionWindow: 2, RunCap: 0, ConsolidateBudget: 2}},
		{"negative budget", impl.PlaybookConfig{MaxSteps: 4, RevisionWindow: 2, RunCap: 2, ConsolidateBudget: -1}},
	}
	for _, testCase := range cases {
		if err := runner.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := runner.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := runner.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestPublishAndStartIncident(t *testing.T) {
	runner := newTestPlaybookRun(t, testPlaybookConfig())
	report := publishPlaybook(t, runner, 3, namedPlaybookSteps("step-isolate", "step-contain", "step-eradicate"))
	if report.Revision != 3 || report.Added != 3 || report.Removed != 0 || report.Kept != 0 || report.Purged != 0 || report.Generation != 2 {
		t.Fatalf("PublishPlaybook = %+v, want three added steps at revision 3", report)
	}
	if got := runner.StepCount(); got != 3 {
		t.Fatalf("StepCount() = %d, want 3", got)
	}
	incident := startIncident(t, runner, "inc-1", 3)
	if incident.IncidentID != "inc-1" || incident.PlaybookRevision != 3 || incident.State != impl.IncidentOpen || incident.Completed != 0 || incident.Revision != 1 {
		t.Fatalf("Start = %+v, want an open incident at revision 3 and clock 1", incident)
	}
	if got := runner.IncidentCount(); got != 1 {
		t.Fatalf("IncidentCount() = %d, want 1", got)
	}
	stored, ok := runner.Incident("inc-1")
	if !ok || stored.State != impl.IncidentOpen || stored.Completed != 0 {
		t.Fatalf("Incident(inc-1) = %+v/%v, want the open incident", stored, ok)
	}
	if got := runner.IncidentsByRevision(3); len(got) != 1 || got[0] != "inc-1" {
		t.Fatalf("IncidentsByRevision(3) = %+v, want inc-1", got)
	}
	if got := runner.IncidentsByRevision(2); len(got) != 0 {
		t.Fatalf("IncidentsByRevision(2) = %+v, want no incidents", got)
	}
	second := startIncident(t, runner, "inc-2", 3)
	if second.Revision != 2 {
		t.Fatalf("Start for the second incident revision = %d, want 2", second.Revision)
	}
	stats := runner.Stats()
	if stats.Incidents != 2 || stats.Open != 2 || stats.Settled != 0 || stats.Steps != 3 || stats.Publications != 1 {
		t.Fatalf("Stats() = %+v, want two open incidents and three steps", stats)
	}
}

func TestCompleteStepsInOrder(t *testing.T) {
	runner := newTestPlaybookRun(t, testPlaybookConfig())
	publishPlaybook(t, runner, 3, namedPlaybookSteps("step-isolate", "step-contain", "step-eradicate"))
	startIncident(t, runner, "inc-1", 3)
	first := completeStep(t, runner, "inc-1", "step-isolate")
	if first.Order != 1 || first.StepID != "step-isolate" || first.PlaybookRevision != 3 || first.Revision != 2 {
		t.Fatalf("first Complete = %+v, want step order 1 at clock 2", first)
	}
	second := completeStep(t, runner, "inc-1", "step-contain")
	if second.Order != 2 || second.Revision != 3 {
		t.Fatalf("second Complete = %+v, want step order 2 at clock 3", second)
	}
	pending, ok := runner.Incident("inc-1")
	if !ok || pending.Completed != 2 || pending.State != impl.IncidentOpen || pending.Revision != 3 {
		t.Fatalf("Incident(inc-1) = %+v/%v, want two completed steps at clock 3", pending, ok)
	}
	third := completeStep(t, runner, "inc-1", "step-eradicate")
	if third.Order != 3 || third.Revision != 4 {
		t.Fatalf("third Complete = %+v, want step order 3 at clock 4", third)
	}
	settled, ok := runner.Incident("inc-1")
	if !ok || settled.Completed != 3 || settled.State != impl.IncidentSettled || settled.Revision != 4 {
		t.Fatalf("Incident(inc-1) after the last step = %+v/%v, want a settled incident", settled, ok)
	}
	completed := runner.CompletedSteps("inc-1")
	if len(completed) != 3 || completed[0] != "step-isolate" || completed[1] != "step-contain" || completed[2] != "step-eradicate" {
		t.Fatalf("CompletedSteps(inc-1) = %+v, want the three steps in order", completed)
	}
	history := runner.Checkpoints("inc-1")
	if len(history) != 3 || history[0].Order != 1 || history[2].Order != 3 {
		t.Fatalf("Checkpoints(inc-1) = %+v, want three ordered checkpoints", history)
	}
	latest, ok := runner.LatestCheckpoint("inc-1")
	if !ok || latest.StepID != "step-eradicate" || latest.Order != 3 {
		t.Fatalf("LatestCheckpoint(inc-1) = %+v/%v, want the last step", latest, ok)
	}
	audit, err := runner.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Incidents != 1 || audit.Open != 0 || audit.Settled != 1 || audit.Steps != 3 || audit.Checkpoints != 3 || audit.Markers != 3 || audit.Orphaned != 0 {
		t.Fatalf("Audit() = %+v, want one settled incident with three markers", audit)
	}
	if stats := runner.Stats(); stats.Completions != 3 || stats.Settled != 1 {
		t.Fatalf("Stats() = %+v, want three completions and one settled incident", stats)
	}
}

func TestTwoPhaseStepCompletion(t *testing.T) {
	runner := newTestPlaybookRun(t, testPlaybookConfig())
	publishPlaybook(t, runner, 3, namedPlaybookSteps("step-isolate", "step-contain"))
	startIncident(t, runner, "inc-1", 3)
	ticket, err := runner.BeginStep("inc-1", "step-isolate")
	if err != nil {
		t.Fatalf("BeginStep: %v", err)
	}
	if ticket.TicketID == "" || ticket.IncidentID != "inc-1" || ticket.StepID != "step-isolate" || ticket.Order != 1 || ticket.PlaybookRevision != 3 {
		t.Fatalf("BeginStep = %+v, want a staged step order 1 at revision 3", ticket)
	}
	if got := runner.TicketCount(); got != 1 {
		t.Fatalf("TicketCount() = %d, want 1", got)
	}
	if got := runner.CheckpointCount(); got != 0 {
		t.Fatalf("CheckpointCount() = %d, want no checkpoints before the commit", got)
	}
	committed, err := runner.CommitStep(ticket.TicketID)
	if err != nil {
		t.Fatalf("CommitStep: %v", err)
	}
	if committed.Order != 1 || committed.Revision != 2 {
		t.Fatalf("CommitStep = %+v, want step order 1 at clock 2", committed)
	}
	if got := runner.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() after the commit = %d, want 0", got)
	}
	aborted, err := runner.BeginStep("inc-1", "step-contain")
	if err != nil {
		t.Fatalf("BeginStep for the abort: %v", err)
	}
	if err := runner.AbortStep(aborted.TicketID); err != nil {
		t.Fatalf("AbortStep: %v", err)
	}
	if got := runner.CheckpointCount(); got != 1 {
		t.Fatalf("CheckpointCount() after the abort = %d, want 1", got)
	}
	if _, err := runner.CommitStep("ticket-unknown"); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("CommitStep on an unknown ticket = %v, want ErrTicketMissing", err)
	}
	if incident, ok := runner.Incident("inc-1"); !ok || incident.Completed != 1 {
		t.Fatalf("Incident(inc-1) = %+v/%v, want one completed step", incident, ok)
	}
}

func TestPublishNewRevisionAdvances(t *testing.T) {
	runner := newTestPlaybookRun(t, testPlaybookConfig())
	publishPlaybook(t, runner, 3, namedPlaybookSteps("step-isolate", "step-contain", "step-eradicate"))
	startIncident(t, runner, "inc-1", 3)
	completeStep(t, runner, "inc-1", "step-isolate")
	report := publishPlaybook(t, runner, 4, namedPlaybookSteps("step-isolate", "step-contain"))
	if report.Revision != 4 || report.Added != 0 || report.Removed != 1 || report.Kept != 2 || report.Purged != 0 || report.Generation != 3 {
		t.Fatalf("PublishPlaybook = %+v, want one removed and two kept steps at generation 3", report)
	}
	if got := runner.Revision(); got != 4 {
		t.Fatalf("Revision() = %d, want 4", got)
	}
	if got := runner.StepCount(); got != 2 {
		t.Fatalf("StepCount() = %d, want 2", got)
	}
	steps := runner.Steps()
	if len(steps) != 2 || steps[0].StepID != "step-isolate" || steps[1].StepID != "step-contain" {
		t.Fatalf("Steps() = %+v, want the two surviving steps", steps)
	}
	incident, ok := runner.Incident("inc-1")
	if !ok || incident.Completed != 1 || incident.State != impl.IncidentOpen {
		t.Fatalf("Incident(inc-1) = %+v/%v, want the surviving marker kept", incident, ok)
	}
	next := completeStep(t, runner, "inc-1", "step-contain")
	if next.Order != 2 || next.PlaybookRevision != 4 {
		t.Fatalf("Complete on the new revision = %+v, want step order 2 at revision 4", next)
	}
	if settled, ok := runner.Incident("inc-1"); !ok || settled.State != impl.IncidentSettled || settled.Completed != 2 {
		t.Fatalf("Incident(inc-1) after the last step = %+v/%v, want a settled incident", settled, ok)
	}
	if stats := runner.Stats(); stats.Publications != 2 || stats.Completions != 2 {
		t.Fatalf("Stats() = %+v, want two publications and two completions", stats)
	}
}

func TestStartRejectsInvalidAndStale(t *testing.T) {
	cfg := testPlaybookConfig()
	cfg.RunCap = 2
	runner := newTestPlaybookRun(t, cfg)
	publishPlaybook(t, runner, 3, namedPlaybookSteps("step-isolate"))
	if _, err := runner.Start("", 3); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Start with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := runner.Start("inc-1", 2); !errors.Is(err, impl.ErrRevisionStale) {
		t.Fatalf("Start against an older revision = %v, want ErrRevisionStale", err)
	}
	if _, err := runner.Start("inc-1", 4); !errors.Is(err, impl.ErrRevisionStale) {
		t.Fatalf("Start against a newer revision = %v, want ErrRevisionStale", err)
	}
	startIncident(t, runner, "inc-1", 3)
	if _, err := runner.Start("inc-1", 3); !errors.Is(err, impl.ErrIncidentExists) {
		t.Fatalf("duplicate Start = %v, want ErrIncidentExists", err)
	}
	startIncident(t, runner, "inc-2", 3)
	if _, err := runner.Start("inc-3", 3); !errors.Is(err, impl.ErrRunLimit) {
		t.Fatalf("Start beyond the run capacity = %v, want ErrRunLimit", err)
	}
	if got := runner.IncidentCount(); got != 2 {
		t.Fatalf("IncidentCount() after the rejected starts = %d, want 2", got)
	}
	if stats := runner.Stats(); stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want five rejections", stats)
	}
}

func TestCompleteRejectsUnknownAndDuplicate(t *testing.T) {
	runner := newTestPlaybookRun(t, testPlaybookConfig())
	publishPlaybook(t, runner, 3, namedPlaybookSteps("step-isolate", "step-contain"))
	if _, err := runner.Complete("inc-unknown", "step-isolate"); !errors.Is(err, impl.ErrIncidentMissing) {
		t.Fatalf("Complete on an unknown incident = %v, want ErrIncidentMissing", err)
	}
	startIncident(t, runner, "inc-1", 3)
	if _, err := runner.Complete("inc-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Complete with an empty step = %v, want ErrInvalidArgument", err)
	}
	if _, err := runner.Complete("inc-1", "step-unknown"); !errors.Is(err, impl.ErrStepUnknown) {
		t.Fatalf("Complete on an unknown step = %v, want ErrStepUnknown", err)
	}
	completeStep(t, runner, "inc-1", "step-isolate")
	if _, err := runner.Complete("inc-1", "step-isolate"); !errors.Is(err, impl.ErrCheckpointExists) {
		t.Fatalf("repeated Complete = %v, want ErrCheckpointExists", err)
	}
	completeStep(t, runner, "inc-1", "step-contain")
	if _, err := runner.Complete("inc-1", "step-contain"); !errors.Is(err, impl.ErrIncidentState) {
		t.Fatalf("Complete on a settled incident = %v, want ErrIncidentState", err)
	}
	if got := runner.CheckpointCount(); got != 2 {
		t.Fatalf("CheckpointCount() = %d, want 2", got)
	}
	if stats := runner.Stats(); stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want five rejections", stats)
	}
}

func TestPublishRejectsInvalidSteps(t *testing.T) {
	runner := newTestPlaybookRun(t, testPlaybookConfig())
	publishPlaybook(t, runner, 3, namedPlaybookSteps("step-isolate"))
	if _, err := runner.PublishPlaybook(3, namedPlaybookSteps("step-isolate")); !errors.Is(err, impl.ErrRevisionOrder) {
		t.Fatalf("PublishPlaybook with the same revision = %v, want ErrRevisionOrder", err)
	}
	if _, err := runner.PublishPlaybook(2, namedPlaybookSteps("step-isolate")); !errors.Is(err, impl.ErrRevisionOrder) {
		t.Fatalf("PublishPlaybook with an older revision = %v, want ErrRevisionOrder", err)
	}
	if _, err := runner.PublishPlaybook(4, nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("PublishPlaybook without steps = %v, want ErrInvalidArgument", err)
	}
	if _, err := runner.PublishPlaybook(4, []impl.Step{{StepID: "", Order: 1}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("PublishPlaybook with an empty step identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := runner.PublishPlaybook(4, []impl.Step{{StepID: "step-a", Order: 1}, {StepID: "step-a", Order: 2}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("PublishPlaybook with a duplicate step identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := runner.PublishPlaybook(4, []impl.Step{{StepID: "step-a", Order: 1}, {StepID: "step-b", Order: 3}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("PublishPlaybook with a gap in the order = %v, want ErrInvalidArgument", err)
	}
	if got := runner.Revision(); got != 3 {
		t.Fatalf("Revision() after rejected publications = %d, want 3", got)
	}
	if got := runner.StepCount(); got != 1 {
		t.Fatalf("StepCount() after rejected publications = %d, want 1", got)
	}
	if got := runner.Generation(); got != 2 {
		t.Fatalf("Generation() after rejected publications = %d, want 2", got)
	}
	if stats := runner.Stats(); stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want six rejections", stats)
	}
}

func TestRunCapacityAndStepLimit(t *testing.T) {
	cfg := testPlaybookConfig()
	cfg.RunCap = 2
	cfg.MaxSteps = 2
	runner := newTestPlaybookRun(t, cfg)
	publishPlaybook(t, runner, 3, namedPlaybookSteps("step-isolate", "step-contain"))
	startIncident(t, runner, "inc-1", 3)
	startIncident(t, runner, "inc-2", 3)
	if _, err := runner.Start("inc-3", 3); !errors.Is(err, impl.ErrRunLimit) {
		t.Fatalf("Start beyond the run capacity = %v, want ErrRunLimit", err)
	}
	if _, err := runner.PublishPlaybook(4, namedPlaybookSteps("step-a", "step-b", "step-c")); !errors.Is(err, impl.ErrStepLimit) {
		t.Fatalf("PublishPlaybook beyond the step capacity = %v, want ErrStepLimit", err)
	}
	if err := runner.Configure(impl.PlaybookConfig{MaxSteps: 1, RevisionWindow: 4, RunCap: 2, ConsolidateBudget: 2}); !errors.Is(err, impl.ErrStepLimit) {
		t.Fatalf("Configure below the current step count = %v, want ErrStepLimit", err)
	}
	if err := runner.Configure(impl.PlaybookConfig{MaxSteps: 2, RevisionWindow: 4, RunCap: 1, ConsolidateBudget: 2}); !errors.Is(err, impl.ErrRunLimit) {
		t.Fatalf("Configure below the open incident count = %v, want ErrRunLimit", err)
	}
	if got := runner.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := runner.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after the single accepted publication", got)
	}
	if stats := runner.Stats(); stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want four rejections", stats)
	}
}

func TestConsolidateStaysWithinBudget(t *testing.T) {
	cfg := testPlaybookConfig()
	cfg.RevisionWindow = 2
	cfg.ConsolidateBudget = 2
	runner := newTestPlaybookRun(t, cfg)
	publishPlaybook(t, runner, 3, testPlaybookSteps(4))
	startIncident(t, runner, "inc-1", 3)
	for i := 1; i <= 4; i++ {
		completeStep(t, runner, "inc-1", fmt.Sprintf("step-%d", i))
	}
	if got := runner.CheckpointCount(); got != 4 {
		t.Fatalf("CheckpointCount() = %d, want 4", got)
	}
	first, err := runner.Consolidate()
	if err != nil {
		t.Fatalf("first Consolidate: %v", err)
	}
	if first.Examined != 2 || first.Dropped != 2 || first.Kept != 0 || first.BudgetLeft != 0 || first.Generation != 3 {
		t.Fatalf("first Consolidate = %+v, want the two oldest entries dropped at generation 3", first)
	}
	second, err := runner.Consolidate()
	if err != nil {
		t.Fatalf("second Consolidate: %v", err)
	}
	if second.Examined != 2 || second.Dropped != 0 || second.Kept != 2 || second.BudgetLeft != 0 || second.Generation != 3 {
		t.Fatalf("second Consolidate = %+v, want the retained entries kept", second)
	}
	empty, err := runner.Consolidate()
	if err != nil {
		t.Fatalf("empty Consolidate: %v", err)
	}
	if empty.Examined != 0 || empty.Dropped != 0 || empty.Kept != 0 || empty.BudgetLeft != cfg.ConsolidateBudget || empty.Generation != 3 {
		t.Fatalf("empty Consolidate = %+v, want no change at generation 3", empty)
	}
	if got := runner.CheckpointCount(); got != 2 {
		t.Fatalf("CheckpointCount() after the passes = %d, want 2", got)
	}
	history := runner.Checkpoints("inc-1")
	if len(history) != 2 || history[0].Order != 3 || history[1].Order != 4 {
		t.Fatalf("Checkpoints(inc-1) = %+v, want the two retained entries", history)
	}
	completed := runner.CompletedSteps("inc-1")
	if len(completed) != 4 {
		t.Fatalf("CompletedSteps(inc-1) = %+v, want all four markers retained", completed)
	}
	if incident, ok := runner.Incident("inc-1"); !ok || incident.Completed != 4 || incident.State != impl.IncidentSettled {
		t.Fatalf("Incident(inc-1) = %+v/%v, want a settled incident with four steps", incident, ok)
	}
	if stats := runner.Stats(); stats.Consolidations != 3 {
		t.Fatalf("Stats() = %+v, want three consolidation passes", stats)
	}
}

func TestSnapshotRoundTripKeepsCheckpoints(t *testing.T) {
	cfg := testPlaybookConfig()
	runner := newTestPlaybookRun(t, cfg)
	publishPlaybook(t, runner, 3, namedPlaybookSteps("step-isolate", "step-contain", "step-eradicate"))
	startIncident(t, runner, "inc-1", 3)
	completeStep(t, runner, "inc-1", "step-isolate")
	data, err := runner.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewPlaybookRun(impl.PlaybookConfig{MaxSteps: 2, RevisionWindow: 1, RunCap: 1, ConsolidateBudget: 1})
	publishPlaybook(t, fresh, 3, namedPlaybookSteps("step-isolate", "step-contain", "step-eradicate"))
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Revision(); got != 3 {
		t.Fatalf("Revision() after restore = %d, want 3", got)
	}
	if got := fresh.Generation(); got != 2 {
		t.Fatalf("Generation() after restore = %d, want 2", got)
	}
	if got := fresh.IncidentCount(); got != 1 {
		t.Fatalf("IncidentCount() after restore = %d, want 1", got)
	}
	restored, ok := fresh.Incident("inc-1")
	if !ok || restored.State != impl.IncidentOpen || restored.Completed != 1 || restored.Revision != 2 {
		t.Fatalf("Incident(inc-1) after restore = %+v/%v, want the open incident at clock 2", restored, ok)
	}
	completed := fresh.CompletedSteps("inc-1")
	if len(completed) != 1 || completed[0] != "step-isolate" {
		t.Fatalf("CompletedSteps(inc-1) after restore = %+v, want step-isolate", completed)
	}
	if got := fresh.Checkpoints("inc-1"); len(got) != 1 || got[0].Order != 1 {
		t.Fatalf("Checkpoints(inc-1) after restore = %+v, want the first checkpoint", got)
	}
	next := completeStep(t, fresh, "inc-1", "step-contain")
	if next.Order != 2 || next.Revision != 3 {
		t.Fatalf("Complete after restore = %+v, want step order 2 at clock 3", next)
	}
	second := startIncident(t, fresh, "inc-2", 3)
	if second.Revision != 4 || second.State != impl.IncidentOpen {
		t.Fatalf("Start after restore = %+v, want an open incident at clock 4", second)
	}
	if got := fresh.IncidentsByRevision(3); len(got) != 2 || got[0] != "inc-1" || got[1] != "inc-2" {
		t.Fatalf("IncidentsByRevision(3) after restore = %+v, want both incidents", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	runner := newTestPlaybookRun(t, testPlaybookConfig())
	publishPlaybook(t, runner, 3, namedPlaybookSteps("step-isolate", "step-contain"))
	startIncident(t, runner, "inc-1", 3)
	completeStep(t, runner, "inc-1", "step-isolate")
	good, err := runner.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-playbook-checkpoint"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := runner.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		incident, ok := runner.Incident("inc-1")
		if !ok || incident.Completed != 1 || incident.State != impl.IncidentOpen {
			t.Fatalf("Incident after rejected payload %d = %+v/%v, want the live incident", i, incident, ok)
		}
		if got := runner.CheckpointCount(); got != 1 {
			t.Fatalf("CheckpointCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := runner.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
	}
	next := completeStep(t, runner, "inc-1", "step-contain")
	if next.Revision != 3 {
		t.Fatalf("Complete after the rejected payloads revision = %d, want 3", next.Revision)
	}
	if got := runner.IncidentCount(); got != 1 {
		t.Fatalf("IncidentCount() after the rejected payloads = %d, want 1", got)
	}
}

func TestParallelIncidentsStartDistinct(t *testing.T) {
	cfg := testPlaybookConfig()
	cfg.RunCap = 8
	runner := newTestPlaybookRun(t, cfg)
	publishPlaybook(t, runner, 3, namedPlaybookSteps("step-isolate"))
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			incidentID := fmt.Sprintf("inc-%d", index)
			if _, err := runner.Start(incidentID, 3); err != nil {
				failures <- fmt.Errorf("Start(%s): %w", incidentID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel start: %v", err)
	}
	if got := runner.IncidentCount(); got != 6 {
		t.Fatalf("IncidentCount() = %d, want 6", got)
	}
	seen := make(map[uint64]bool, 6)
	for i := 0; i < 6; i++ {
		incidentID := fmt.Sprintf("inc-%d", i)
		incident, ok := runner.Incident(incidentID)
		if !ok || incident.State != impl.IncidentOpen || incident.PlaybookRevision != 3 {
			t.Fatalf("Incident(%s) = %+v/%v, want an open incident", incidentID, incident, ok)
		}
		if seen[incident.Revision] {
			t.Fatalf("clock %d was handed out twice", incident.Revision)
		}
		seen[incident.Revision] = true
	}
	if got := runner.IncidentsByRevision(3); len(got) != 6 {
		t.Fatalf("IncidentsByRevision(3) = %+v, want six incidents", got)
	}
	if stats := runner.Stats(); stats.Incidents != 6 || stats.Open != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent incidents", stats)
	}
}
