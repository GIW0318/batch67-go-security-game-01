package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-animation-state-machine"
)

func testAnimConfig() impl.AnimConfig {
	return impl.AnimConfig{
		MaxStates:      8,
		MaxTransitions: 8,
		MaxParams:      4,
		CompactBudget:  4,
	}
}

func newAnimMachine(t *testing.T, cfg impl.AnimConfig) *impl.AnimStateMachine {
	t.Helper()
	return impl.NewAnimStateMachine(cfg)
}

func addAnimState(t *testing.T, machine *impl.AnimStateMachine, stateID string) impl.AnimStateView {
	t.Helper()
	state, err := machine.AddState(stateID)
	if err != nil {
		t.Fatalf("AddState(%s): %v", stateID, err)
	}
	return state
}

func addAnimTransition(t *testing.T, machine *impl.AnimStateMachine, def impl.AnimTransition) impl.AnimTransition {
	t.Helper()
	transition, err := machine.AddTransition(def, machine.Generation())
	if err != nil {
		t.Fatalf("AddTransition(%s): %v", def.TransitionID, err)
	}
	return transition
}

func setAnimParam(t *testing.T, machine *impl.AnimStateMachine, name string, value int) impl.ParamView {
	t.Helper()
	param, err := machine.SetParam(name, value)
	if err != nil {
		t.Fatalf("SetParam(%s, %d): %v", name, value, err)
	}
	return param
}

func beginAnimStep(t *testing.T, machine *impl.AnimStateMachine) impl.StepPlan {
	t.Helper()
	plan, err := machine.BeginStep(machine.Generation())
	if err != nil {
		t.Fatalf("BeginStep: %v", err)
	}
	return plan
}

func commitAnimStep(t *testing.T, machine *impl.AnimStateMachine, plan impl.StepPlan) impl.StepReport {
	t.Helper()
	report, err := machine.CommitStep(plan)
	if err != nil {
		t.Fatalf("CommitStep: %v", err)
	}
	return report
}

func animStats(t *testing.T, machine *impl.AnimStateMachine) impl.AnimStats {
	t.Helper()
	return machine.Stats()
}

func speedTransition(transitionID, from, to string, minValue, maxValue, priority int, enabled bool) impl.AnimTransition {
	return impl.AnimTransition{
		TransitionID: transitionID,
		From:         from,
		To:           to,
		Param:        "speed",
		MinValue:     minValue,
		MaxValue:     maxValue,
		Priority:     priority,
		Enabled:      enabled,
	}
}

func TestNewMachineStartsEmpty(t *testing.T) {
	cfg := testAnimConfig()
	machine := newAnimMachine(t, cfg)
	if got := machine.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := machine.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh machine", got)
	}
	if got := machine.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh machine", got)
	}
	if got := machine.States(); len(got) != 0 {
		t.Fatalf("States() = %+v, want no states", got)
	}
	if got := machine.Transitions(); len(got) != 0 {
		t.Fatalf("Transitions() = %+v, want no transitions", got)
	}
	if got := machine.Params(); len(got) != 0 {
		t.Fatalf("Params() = %+v, want no parameters", got)
	}
	if got := machine.Candidates(); len(got) != 0 {
		t.Fatalf("Candidates() = %+v, want none", got)
	}
	if _, ok := machine.Current(); ok {
		t.Fatal("Current reported a state on a fresh machine")
	}
	if _, ok := machine.State("state-a"); ok {
		t.Fatal("State reported a state that was never defined")
	}
	if _, ok := machine.Transition("transition-a"); ok {
		t.Fatal("Transition reported a transition that was never defined")
	}
	if _, ok := machine.Param("speed"); ok {
		t.Fatal("Param reported a parameter that was never set")
	}
	if got := machine.CacheSize(); got != 0 {
		t.Fatalf("CacheSize() = %d, want 0", got)
	}
	if got := machine.CompactPending(); got != 0 {
		t.Fatalf("CompactPending() = %d, want 0", got)
	}
	stats := animStats(t, machine)
	if stats.States != 0 || stats.Transitions != 0 || stats.Params != 0 || stats.Steps != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty machine at generation 1", stats)
	}
	state := addAnimState(t, machine, "state-a")
	if state.StateID != "state-a" || !state.Current || state.Transitions != 0 {
		t.Fatalf("AddState = %+v, want the first state to be current", state)
	}
	if got, ok := machine.Current(); !ok || got != "state-a" {
		t.Fatalf("Current() = %q/%v, want state-a", got, ok)
	}
	if got := machine.Generation(); got != 2 {
		t.Fatalf("Generation() after AddState = %d, want 2", got)
	}
	if got := machine.Revision(); got != 1 {
		t.Fatalf("Revision() after AddState = %d, want 1", got)
	}
	stored, ok := machine.State("state-a")
	if !ok || !stored.Current || stored.Revision != 1 {
		t.Fatalf("State(state-a) = %+v/%v, want the current state at revision 1", stored, ok)
	}
}

func TestConfigureAppliesBoundsAndAdvancesGeneration(t *testing.T) {
	machine := newAnimMachine(t, testAnimConfig())
	addAnimState(t, machine, "state-a")
	wider := impl.AnimConfig{MaxStates: 16, MaxTransitions: 12, MaxParams: 6, CompactBudget: 8}
	if err := machine.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := machine.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := machine.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after a registration and one accepted configuration", got)
	}
	if got := machine.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 because configuration leaves the revision alone", got)
	}
	if got := machine.States(); len(got) != 1 {
		t.Fatalf("States() = %+v, want the state preserved", got)
	}
	narrow := wider
	narrow.MaxStates = 1
	narrow.MaxTransitions = 1
	narrow.MaxParams = 1
	narrow.CompactBudget = 2
	if err := machine.Configure(narrow); err != nil {
		t.Fatalf("Configure narrow: %v", err)
	}
	if got := machine.Config(); got != narrow {
		t.Fatalf("Config() = %+v, want %+v", got, narrow)
	}
	if got := machine.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after two accepted configurations", got)
	}
	if _, err := machine.AddState("state-b"); !errors.Is(err, impl.ErrStateLimit) {
		t.Fatalf("AddState beyond the narrowed state bound = %v, want ErrStateLimit", err)
	}
	if got := machine.States(); len(got) != 1 {
		t.Fatalf("States() = %+v, want the accepted state only", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testAnimConfig()
	machine := newAnimMachine(t, cfg)
	cases := []struct {
		name string
		cfg  impl.AnimConfig
	}{
		{"zero states", impl.AnimConfig{MaxStates: 0, MaxTransitions: 4, MaxParams: 2, CompactBudget: 2}},
		{"negative transitions", impl.AnimConfig{MaxStates: 4, MaxTransitions: -1, MaxParams: 2, CompactBudget: 2}},
		{"zero params", impl.AnimConfig{MaxStates: 4, MaxTransitions: 4, MaxParams: 0, CompactBudget: 2}},
		{"negative budget", impl.AnimConfig{MaxStates: 4, MaxTransitions: 4, MaxParams: 2, CompactBudget: -3}},
	}
	for _, testCase := range cases {
		if err := machine.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := machine.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := machine.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.CompactBudget = 8
	if err := machine.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := machine.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestAddStatesAndTransitions(t *testing.T) {
	machine := newAnimMachine(t, testAnimConfig())
	first := addAnimState(t, machine, "state-a")
	if !first.Current || first.StateID != "state-a" {
		t.Fatalf("AddState(state-a) = %+v, want the current state", first)
	}
	addAnimState(t, machine, "state-b")
	addAnimState(t, machine, "state-c")
	states := machine.States()
	if len(states) != 3 || states[0].StateID != "state-a" || states[1].StateID != "state-b" || states[2].StateID != "state-c" {
		t.Fatalf("States() = %+v, want ascending identifiers", states)
	}
	one := addAnimTransition(t, machine, speedTransition("transition-1", "state-a", "state-b", 1, 10, 1, true))
	if one.TransitionID != "transition-1" || one.From != "state-a" || one.To != "state-b" || !one.Enabled || one.Generation != 4 {
		t.Fatalf("AddTransition = %+v, want the first transition at generation 4", one)
	}
	addAnimTransition(t, machine, speedTransition("transition-2", "state-a", "state-c", 5, 20, 5, true))
	addAnimTransition(t, machine, speedTransition("transition-3", "state-b", "state-c", 0, 100, 2, true))
	addAnimTransition(t, machine, speedTransition("transition-4", "state-c", "state-a", 0, 100, 1, false))
	transitions := machine.Transitions()
	if len(transitions) != 4 || transitions[0].TransitionID != "transition-1" || transitions[3].TransitionID != "transition-4" {
		t.Fatalf("Transitions() = %+v, want ascending identifiers", transitions)
	}
	second, ok := machine.Transition("transition-2")
	if !ok || second.Param != "speed" || second.MinValue != 5 || second.MaxValue != 20 || second.Priority != 5 {
		t.Fatalf("Transition(transition-2) = %+v/%v, want its condition", second, ok)
	}
	fourth, ok := machine.Transition("transition-4")
	if !ok || fourth.Enabled {
		t.Fatalf("Transition(transition-4) = %+v/%v, want a disabled transition", fourth, ok)
	}
	entry, ok := machine.State("state-a")
	if !ok || entry.Transitions != 2 || !entry.Current {
		t.Fatalf("State(state-a) = %+v/%v, want two outgoing transitions", entry, ok)
	}
	stats := animStats(t, machine)
	if stats.States != 3 || stats.Transitions != 4 || stats.Enabled != 3 || stats.Params != 0 || stats.Generation != 8 || stats.Revision != 7 {
		t.Fatalf("Stats() = %+v, want three states and four transitions at generation 8", stats)
	}
}

func TestParamAndStepSelectHighestPriority(t *testing.T) {
	machine := newAnimMachine(t, testAnimConfig())
	addAnimState(t, machine, "state-a")
	addAnimState(t, machine, "state-b")
	addAnimState(t, machine, "state-c")
	addAnimTransition(t, machine, speedTransition("transition-1", "state-a", "state-b", 1, 10, 1, true))
	addAnimTransition(t, machine, speedTransition("transition-2", "state-a", "state-c", 5, 20, 5, true))
	param := setAnimParam(t, machine, "speed", 6)
	if param.Name != "speed" || param.Value != 6 || param.Revision != 6 {
		t.Fatalf("SetParam = %+v, want speed 6 at revision 6", param)
	}
	if got := machine.Generation(); got != 6 {
		t.Fatalf("Generation() after SetParam = %d, want 6 because parameters do not move the graph", got)
	}
	if got := machine.Candidates(); len(got) != 2 || got[0] != "transition-2" || got[1] != "transition-1" {
		t.Fatalf("Candidates() = %+v, want transition-2 before transition-1", got)
	}
	if got := machine.CacheSize(); got < 1 {
		t.Fatalf("CacheSize() = %d, want the candidate list cached", got)
	}
	plan := beginAnimStep(t, machine)
	if plan.From != "state-a" || plan.To != "state-c" || plan.TransitionID != "transition-2" || plan.Priority != 5 || plan.Generation != 6 || plan.Revision != 6 {
		t.Fatalf("BeginStep = %+v, want transition-2 from state-a at revision 6", plan)
	}
	report := commitAnimStep(t, machine, plan)
	if report.TransitionID != "transition-2" || report.From != "state-a" || report.To != "state-c" || report.Revision != 7 || report.Generation != 6 {
		t.Fatalf("CommitStep = %+v, want transition-2 at revision 7", report)
	}
	if got, ok := machine.Current(); !ok || got != "state-c" {
		t.Fatalf("Current() = %q/%v, want state-c", got, ok)
	}
	stats := animStats(t, machine)
	if stats.Steps != 1 || stats.ParamSets != 1 || stats.Rejected != 0 || stats.Revision != 7 {
		t.Fatalf("Stats() = %+v, want one step and one parameter set", stats)
	}
}

func TestParamChangeSelectsOtherTransition(t *testing.T) {
	machine := newAnimMachine(t, testAnimConfig())
	addAnimState(t, machine, "state-a")
	addAnimState(t, machine, "state-b")
	addAnimState(t, machine, "state-c")
	addAnimTransition(t, machine, speedTransition("transition-1", "state-a", "state-b", 1, 10, 1, true))
	addAnimTransition(t, machine, speedTransition("transition-2", "state-b", "state-c", 0, 100, 1, true))
	setAnimParam(t, machine, "speed", 3)
	first := commitAnimStep(t, machine, beginAnimStep(t, machine))
	if first.TransitionID != "transition-1" || first.To != "state-b" {
		t.Fatalf("first step = %+v, want transition-1 into state-b", first)
	}
	setAnimParam(t, machine, "speed", 7)
	if got := machine.Candidates(); len(got) != 1 || got[0] != "transition-2" {
		t.Fatalf("Candidates() after the parameter change = %+v, want transition-2", got)
	}
	second := commitAnimStep(t, machine, beginAnimStep(t, machine))
	if second.TransitionID != "transition-2" || second.From != "state-b" || second.To != "state-c" {
		t.Fatalf("second step = %+v, want transition-2 into state-c", second)
	}
	if got, ok := machine.Current(); !ok || got != "state-c" {
		t.Fatalf("Current() = %q/%v, want state-c", got, ok)
	}
	stats := animStats(t, machine)
	if stats.Steps != 2 || stats.ParamSets != 2 || stats.Revision != 9 {
		t.Fatalf("Stats() = %+v, want two steps and two parameter sets", stats)
	}
}

func TestPlanRevalidation(t *testing.T) {
	machine := newAnimMachine(t, testAnimConfig())
	addAnimState(t, machine, "state-a")
	addAnimState(t, machine, "state-b")
	addAnimTransition(t, machine, speedTransition("transition-1", "state-a", "state-b", 1, 10, 1, true))
	setAnimParam(t, machine, "speed", 5)
	plan := beginAnimStep(t, machine)
	setAnimParam(t, machine, "speed", 6)
	if _, err := machine.CommitStep(plan); !errors.Is(err, impl.ErrPlanStale) {
		t.Fatalf("CommitStep after a parameter change = %v, want ErrPlanStale", err)
	}
	if got, ok := machine.Current(); !ok || got != "state-a" {
		t.Fatalf("Current() after the stale commit = %q/%v, want state-a", got, ok)
	}
	second := beginAnimStep(t, machine)
	if err := machine.AbortStep(second); err != nil {
		t.Fatalf("AbortStep: %v", err)
	}
	if _, err := machine.CommitStep(second); !errors.Is(err, impl.ErrPlanUnknown) {
		t.Fatalf("CommitStep after abort = %v, want ErrPlanUnknown", err)
	}
	if _, err := machine.CommitStep(impl.StepPlan{PlanID: "missing"}); !errors.Is(err, impl.ErrPlanUnknown) {
		t.Fatalf("CommitStep on an unknown plan = %v, want ErrPlanUnknown", err)
	}
	third := beginAnimStep(t, machine)
	report := commitAnimStep(t, machine, third)
	if report.To != "state-b" || report.Revision != 6 {
		t.Fatalf("CommitStep = %+v, want state-b at revision 6", report)
	}
	stats := animStats(t, machine)
	if stats.Steps != 1 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want one accepted step and three rejections", stats)
	}
}

func TestAddTransitionRejectsInvalidDefinition(t *testing.T) {
	cfg := testAnimConfig()
	cfg.MaxTransitions = 2
	machine := newAnimMachine(t, cfg)
	addAnimState(t, machine, "state-a")
	addAnimState(t, machine, "state-b")
	addAnimState(t, machine, "state-c")
	cases := []struct {
		name string
		def  impl.AnimTransition
		want error
	}{
		{"empty id", speedTransition("", "state-a", "state-b", 1, 10, 1, true), impl.ErrInvalidArgument},
		{"unknown from", speedTransition("transition-1", "state-x", "state-b", 1, 10, 1, true), impl.ErrStateUnknown},
		{"unknown to", speedTransition("transition-1", "state-a", "state-x", 1, 10, 1, true), impl.ErrStateUnknown},
		{"same ends", speedTransition("transition-1", "state-a", "state-a", 1, 10, 1, true), impl.ErrInvalidArgument},
		{"empty param", impl.AnimTransition{TransitionID: "transition-1", From: "state-a", To: "state-b", Param: "", MinValue: 1, MaxValue: 10, Priority: 1, Enabled: true}, impl.ErrInvalidArgument},
		{"reversed bounds", speedTransition("transition-1", "state-a", "state-b", 10, 1, 1, true), impl.ErrInvalidArgument},
		{"negative priority", speedTransition("transition-1", "state-a", "state-b", 1, 10, -1, true), impl.ErrInvalidArgument},
	}
	for _, testCase := range cases {
		if _, err := machine.AddTransition(testCase.def, machine.Generation()); !errors.Is(err, testCase.want) {
			t.Fatalf("AddTransition(%s) = %v, want %v", testCase.name, err, testCase.want)
		}
	}
	addAnimTransition(t, machine, speedTransition("transition-1", "state-a", "state-b", 1, 10, 1, true))
	if _, err := machine.AddTransition(speedTransition("transition-1", "state-a", "state-c", 1, 10, 3, true), machine.Generation()); !errors.Is(err, impl.ErrTransitionExists) {
		t.Fatalf("AddTransition with a used identifier = %v, want ErrTransitionExists", err)
	}
	addAnimTransition(t, machine, speedTransition("transition-2", "state-a", "state-c", 1, 10, 2, true))
	if _, err := machine.AddTransition(speedTransition("transition-3", "state-b", "state-c", 1, 10, 1, true), machine.Generation()); !errors.Is(err, impl.ErrTransitionLimit) {
		t.Fatalf("AddTransition beyond the transition bound = %v, want ErrTransitionLimit", err)
	}
	if got := machine.Generation(); got != 6 {
		t.Fatalf("Generation() = %d, want 6 after three states and two accepted transitions", got)
	}
	stats := animStats(t, machine)
	if stats.Transitions != 2 || stats.Rejected != 9 {
		t.Fatalf("Stats() = %+v, want two transitions and nine rejections", stats)
	}
}

func TestRemoveAndEnableRejectUnknown(t *testing.T) {
	machine := newAnimMachine(t, testAnimConfig())
	addAnimState(t, machine, "state-a")
	addAnimState(t, machine, "state-b")
	addAnimState(t, machine, "state-c")
	addAnimTransition(t, machine, speedTransition("transition-1", "state-a", "state-b", 1, 10, 1, true))
	addAnimTransition(t, machine, speedTransition("transition-2", "state-b", "state-c", 1, 10, 1, true))
	addAnimTransition(t, machine, speedTransition("transition-3", "state-a", "state-c", 1, 10, 2, true))
	if err := machine.RemoveTransition("transition-x", machine.Generation()); !errors.Is(err, impl.ErrTransitionUnknown) {
		t.Fatalf("RemoveTransition on an unknown transition = %v, want ErrTransitionUnknown", err)
	}
	if err := machine.RemoveState("state-x", machine.Generation()); !errors.Is(err, impl.ErrStateUnknown) {
		t.Fatalf("RemoveState on an unknown state = %v, want ErrStateUnknown", err)
	}
	if err := machine.SetEnabled("transition-x", false, machine.Generation()); !errors.Is(err, impl.ErrTransitionUnknown) {
		t.Fatalf("SetEnabled on an unknown transition = %v, want ErrTransitionUnknown", err)
	}
	if err := machine.RemoveTransition("transition-3", machine.Generation()); err != nil {
		t.Fatalf("RemoveTransition: %v", err)
	}
	if got := machine.Transitions(); len(got) != 2 || got[0].TransitionID != "transition-1" || got[1].TransitionID != "transition-2" {
		t.Fatalf("Transitions() after removal = %+v, want transition-1 and transition-2", got)
	}
	entry, ok := machine.State("state-a")
	if !ok || entry.Transitions != 1 {
		t.Fatalf("State(state-a) = %+v/%v, want one remaining transition", entry, ok)
	}
	if err := machine.SetEnabled("transition-1", false, machine.Generation()); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}
	disabled, ok := machine.Transition("transition-1")
	if !ok || disabled.Enabled {
		t.Fatalf("Transition(transition-1) = %+v/%v, want a disabled transition", disabled, ok)
	}
	if err := machine.RemoveState("state-b", machine.Generation()); err != nil {
		t.Fatalf("RemoveState: %v", err)
	}
	if got := machine.Transitions(); len(got) != 0 {
		t.Fatalf("Transitions() after removing the middle state = %+v, want none", got)
	}
	medium, ok := machine.State("state-a")
	if !ok || medium.Transitions != 0 {
		t.Fatalf("State(state-a) = %+v/%v, want no outgoing transitions", medium, ok)
	}
	if got, ok := machine.Current(); !ok || got != "state-a" {
		t.Fatalf("Current() = %q/%v, want state-a", got, ok)
	}
	stats := animStats(t, machine)
	if stats.States != 2 || stats.Transitions != 0 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want two states and three rejections", stats)
	}
}

func TestBeginStepRejects(t *testing.T) {
	machine := newAnimMachine(t, testAnimConfig())
	if _, err := machine.BeginStep(machine.Generation()); !errors.Is(err, impl.ErrNoCurrentState) {
		t.Fatalf("BeginStep without a current state = %v, want ErrNoCurrentState", err)
	}
	addAnimState(t, machine, "state-a")
	addAnimState(t, machine, "state-b")
	setAnimParam(t, machine, "speed", 5)
	if _, err := machine.BeginStep(machine.Generation()); !errors.Is(err, impl.ErrNoTransition) {
		t.Fatalf("BeginStep without a candidate = %v, want ErrNoTransition", err)
	}
	addAnimTransition(t, machine, speedTransition("transition-1", "state-a", "state-b", 1, 10, 1, true))
	first := beginAnimStep(t, machine)
	second := beginAnimStep(t, machine)
	if first.PlanID == second.PlanID {
		t.Fatalf("two BeginStep calls returned the same plan %q", first.PlanID)
	}
	commitAnimStep(t, machine, first)
	if _, err := machine.CommitStep(second); !errors.Is(err, impl.ErrPlanStale) {
		t.Fatalf("CommitStep of the older plan = %v, want ErrPlanStale", err)
	}
	if err := machine.AbortStep(second); err != nil {
		t.Fatalf("AbortStep of the stale plan: %v", err)
	}
	if err := machine.AbortStep(second); !errors.Is(err, impl.ErrPlanUnknown) {
		t.Fatalf("repeated AbortStep = %v, want ErrPlanUnknown", err)
	}
	stats := animStats(t, machine)
	if stats.Steps != 1 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want one step and four rejections", stats)
	}
}

func TestStateAndParamCapacity(t *testing.T) {
	cfg := testAnimConfig()
	cfg.MaxStates = 3
	cfg.MaxTransitions = 2
	cfg.MaxParams = 2
	machine := newAnimMachine(t, cfg)
	addAnimState(t, machine, "state-a")
	addAnimState(t, machine, "state-b")
	addAnimState(t, machine, "state-c")
	if _, err := machine.AddState("state-d"); !errors.Is(err, impl.ErrStateLimit) {
		t.Fatalf("AddState beyond the state bound = %v, want ErrStateLimit", err)
	}
	addAnimTransition(t, machine, speedTransition("transition-1", "state-a", "state-b", 1, 10, 1, true))
	addAnimTransition(t, machine, speedTransition("transition-2", "state-b", "state-c", 1, 10, 2, true))
	if _, err := machine.AddTransition(speedTransition("transition-3", "state-a", "state-c", 1, 10, 3, true), machine.Generation()); !errors.Is(err, impl.ErrTransitionLimit) {
		t.Fatalf("AddTransition beyond the transition bound = %v, want ErrTransitionLimit", err)
	}
	setAnimParam(t, machine, "speed", 3)
	setAnimParam(t, machine, "mass", 4)
	if _, err := machine.SetParam("drag", 5); !errors.Is(err, impl.ErrParamLimit) {
		t.Fatalf("SetParam beyond the parameter bound = %v, want ErrParamLimit", err)
	}
	if err := machine.RemoveState("state-c", machine.Generation()); err != nil {
		t.Fatalf("RemoveState: %v", err)
	}
	addAnimState(t, machine, "state-d")
	if _, err := machine.AddTransition(speedTransition("transition-3", "state-a", "state-d", 1, 10, 3, true), machine.Generation()); err != nil {
		t.Fatalf("AddTransition after freeing a slot: %v", err)
	}
	stats := animStats(t, machine)
	if stats.States != 3 || stats.Transitions != 2 || stats.Params != 2 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want three states, two transitions and three rejections", stats)
	}
}

func TestCompactRespectsBudget(t *testing.T) {
	cfg := testAnimConfig()
	cfg.CompactBudget = 1
	machine := newAnimMachine(t, cfg)
	addAnimState(t, machine, "state-a")
	addAnimState(t, machine, "state-b")
	addAnimState(t, machine, "state-c")
	addAnimTransition(t, machine, speedTransition("transition-1", "state-a", "state-b", 1, 10, 1, true))
	addAnimTransition(t, machine, speedTransition("transition-2", "state-b", "state-c", 1, 10, 1, true))
	setAnimParam(t, machine, "speed", 5)
	if got := machine.Candidates(); len(got) != 1 || got[0] != "transition-1" {
		t.Fatalf("Candidates() = %+v, want transition-1", got)
	}
	commitAnimStep(t, machine, beginAnimStep(t, machine))
	if got := machine.Candidates(); len(got) != 1 || got[0] != "transition-2" {
		t.Fatalf("Candidates() from the second state = %+v, want transition-2", got)
	}
	if got := machine.CompactPending(); got != 0 {
		t.Fatalf("CompactPending() = %d, want 0 while the graph is unchanged", got)
	}
	if got := machine.CacheSize(); got != 2 {
		t.Fatalf("CacheSize() = %d, want two cached candidate lists", got)
	}
	setAnimParam(t, machine, "speed", 7)
	if got := machine.CompactPending(); got != 2 {
		t.Fatalf("CompactPending() after the parameter change = %d, want 2", got)
	}
	generation := machine.Generation()
	revision := machine.Revision()
	before := machine.CacheSize()
	dropped := 0
	passes := 0
	for dropped < before && passes < 6 {
		report, err := machine.Compact()
		if err != nil {
			t.Fatalf("Compact pass %d: %v", passes, err)
		}
		if report.Examined < 1 || report.Examined > cfg.CompactBudget {
			t.Fatalf("Compact pass %d examined %d entries, want between 1 and %d", passes, report.Examined, cfg.CompactBudget)
		}
		if report.BudgetLeft != cfg.CompactBudget-report.Examined {
			t.Fatalf("Compact pass %d budget left = %d, want %d", passes, report.BudgetLeft, cfg.CompactBudget-report.Examined)
		}
		if report.Generation != generation {
			t.Fatalf("Compact pass %d generation = %d, want %d", passes, report.Generation, generation)
		}
		dropped += report.Dropped
		passes++
	}
	if dropped != before || passes != 2 || machine.CacheSize() != 0 {
		t.Fatalf("dropped %d entries over %d passes with %d cached, want %d over 2 with none cached", dropped, passes, machine.CacheSize(), before)
	}
	if got := machine.Generation(); got != generation {
		t.Fatalf("Generation() after compaction = %d, want %d", got, generation)
	}
	if got := machine.Revision(); got != revision {
		t.Fatalf("Revision() after compaction = %d, want %d", got, revision)
	}
	stats := animStats(t, machine)
	if stats.Compactions != 2 {
		t.Fatalf("Stats() = %+v, want two compaction passes", stats)
	}
}

func TestSnapshotRoundTripKeepsMachine(t *testing.T) {
	cfg := testAnimConfig()
	machine := newAnimMachine(t, cfg)
	addAnimState(t, machine, "state-a")
	addAnimState(t, machine, "state-b")
	addAnimState(t, machine, "state-c")
	addAnimTransition(t, machine, speedTransition("transition-1", "state-a", "state-b", 1, 10, 2, true))
	addAnimTransition(t, machine, speedTransition("transition-2", "state-a", "state-c", 5, 20, 1, true))
	setAnimParam(t, machine, "speed", 7)
	first := commitAnimStep(t, machine, beginAnimStep(t, machine))
	if first.TransitionID != "transition-1" || first.To != "state-b" {
		t.Fatalf("first step = %+v, want transition-1 into state-b", first)
	}
	addAnimTransition(t, machine, speedTransition("transition-3", "state-b", "state-c", 0, 100, 1, true))
	data, err := machine.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewAnimStateMachine(impl.AnimConfig{MaxStates: 2, MaxTransitions: 2, MaxParams: 2, CompactBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 7 {
		t.Fatalf("Generation() after restore = %d, want 7", got)
	}
	if got := fresh.Revision(); got != 8 {
		t.Fatalf("Revision() after restore = %d, want 8", got)
	}
	if got := fresh.States(); len(got) != 3 || got[0].StateID != "state-a" || got[2].StateID != "state-c" {
		t.Fatalf("States() after restore = %+v, want the three states", got)
	}
	if got := fresh.Transitions(); len(got) != 3 {
		t.Fatalf("Transitions() after restore = %+v, want three transitions", got)
	}
	param, ok := fresh.Param("speed")
	if !ok || param.Value != 7 {
		t.Fatalf("Param(speed) after restore = %+v/%v, want 7", param, ok)
	}
	if got, ok := fresh.Current(); !ok || got != "state-b" {
		t.Fatalf("Current() after restore = %q/%v, want state-b", got, ok)
	}
	stats := fresh.Stats()
	if stats.Steps != 1 || stats.ParamSets != 1 || stats.States != 3 || stats.Transitions != 3 {
		t.Fatalf("Stats() after restore = %+v, want the snapshot counters", stats)
	}
	setAnimParam(t, fresh, "speed", 50)
	second := commitAnimStep(t, fresh, beginAnimStep(t, fresh))
	if second.TransitionID != "transition-3" || second.From != "state-b" || second.To != "state-c" || second.Revision != 10 {
		t.Fatalf("step after restore = %+v, want transition-3 into state-c at revision 10", second)
	}
	if got, ok := fresh.Current(); !ok || got != "state-c" {
		t.Fatalf("Current() after the step = %q/%v, want state-c", got, ok)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	machine := newAnimMachine(t, testAnimConfig())
	addAnimState(t, machine, "state-a")
	addAnimState(t, machine, "state-b")
	addAnimTransition(t, machine, speedTransition("transition-1", "state-a", "state-b", 1, 10, 1, true))
	good, err := machine.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-an-animation-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := machine.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := machine.States(); len(got) != 2 {
			t.Fatalf("States() after rejected payload %d = %+v, want the live states", i, got)
		}
		if got := machine.Generation(); got != 4 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 4", i, got)
		}
		if got := machine.Revision(); got != 3 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 3", i, got)
		}
	}
	addAnimState(t, machine, "state-c")
	stats := animStats(t, machine)
	if stats.States != 3 || stats.Rejected != 0 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live machine untouched", stats)
	}
}

func TestParallelSetParams(t *testing.T) {
	cfg := testAnimConfig()
	cfg.MaxParams = 8
	machine := newAnimMachine(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			name := fmt.Sprintf("param-%d", index)
			if _, err := machine.SetParam(name, index*10); err != nil {
				failures <- fmt.Errorf("SetParam(%s): %w", name, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel SetParam: %v", err)
	}
	if got := machine.Params(); len(got) != 6 {
		t.Fatalf("Params() = %+v, want six parameters", got)
	}
	for i := 0; i < 6; i++ {
		name := fmt.Sprintf("param-%d", i)
		param, ok := machine.Param(name)
		if !ok || param.Value != i*10 {
			t.Fatalf("Param(%s) = %+v/%v, want %d", name, param, ok, i*10)
		}
	}
	stats := animStats(t, machine)
	if stats.ParamSets != 6 || stats.Rejected != 0 || stats.Revision != 6 {
		t.Fatalf("Stats() = %+v, want six parameter sets at revision 6", stats)
	}
}
