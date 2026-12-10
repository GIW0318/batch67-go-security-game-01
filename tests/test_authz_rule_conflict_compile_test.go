package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-authz-rule-conflict-compile"
)

func testAuthzConfig() impl.AuthzConfig {
	return impl.AuthzConfig{
		MaxRules:       64,
		PriorityLevels: 8,
		VersionWindow:  4,
		SealBudget:     4,
	}
}

func newRuleCompiler(t *testing.T, cfg impl.AuthzConfig) *impl.AuthzRuleCompiler {
	t.Helper()
	return impl.NewAuthzRuleCompiler(cfg)
}

func addRule(t *testing.T, compiler *impl.AuthzRuleCompiler, ruleID string, priority int, action, match string) impl.AuthzRule {
	t.Helper()
	rule, err := compiler.AddRule(ruleID, priority, action, match)
	if err != nil {
		t.Fatalf("AddRule(%s, %d): %v", ruleID, priority, err)
	}
	return rule
}

func compileRules(t *testing.T, compiler *impl.AuthzRuleCompiler) impl.AuthzCompileReport {
	t.Helper()
	report, err := compiler.Compile()
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	return report
}

func reprioritizeRule(t *testing.T, compiler *impl.AuthzRuleCompiler, ruleID string, priority int) impl.AuthzRule {
	t.Helper()
	rule, err := compiler.Reprioritize(ruleID, priority)
	if err != nil {
		t.Fatalf("Reprioritize(%s, %d): %v", ruleID, priority, err)
	}
	return rule
}

func TestNewRuleCompilerStartsEmpty(t *testing.T) {
	cfg := testAuthzConfig()
	compiler := impl.NewAuthzRuleCompiler(cfg)
	if got := compiler.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := compiler.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh compiler", got)
	}
	if got := compiler.CompiledVersion(); got != 0 {
		t.Fatalf("CompiledVersion() = %d, want no compiled version", got)
	}
	if got := compiler.RuleCount(); got != 0 {
		t.Fatalf("RuleCount() = %d, want no rules", got)
	}
	if got := compiler.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount() = %d, want no active rules", got)
	}
	if got := compiler.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want an empty table", got)
	}
	if _, ok := compiler.Rule("rule-a"); ok {
		t.Fatal("Rule reported a rule that was never added")
	}
	if got := compiler.Rules(); len(got) != 0 {
		t.Fatalf("Rules() = %+v, want none", got)
	}
	if got := compiler.DeletedRules(); len(got) != 0 {
		t.Fatalf("DeletedRules() = %+v, want none", got)
	}
	if got := compiler.Priorities(); len(got) != 0 {
		t.Fatalf("Priorities() = %+v, want none", got)
	}
	if got := compiler.Conflicts(); len(got) != 0 {
		t.Fatalf("Conflicts() = %+v, want an empty conflict set", got)
	}
	stats := compiler.Stats()
	if stats.Rules != 0 || stats.Active != 0 || stats.Deleted != 0 || stats.Compiles != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty compiler at generation 1", stats)
	}
	rule := addRule(t, compiler, "rule-a", 5, impl.RuleAllow, "GET /items")
	if rule.RuleID != "rule-a" || rule.Priority != 5 || rule.Action != impl.RuleAllow || rule.Match != "GET /items" || rule.Version != 1 || rule.State != impl.RuleActive {
		t.Fatalf("AddRule = %+v, want the first active rule at version 1", rule)
	}
	if got := compiler.Generation(); got != 2 {
		t.Fatalf("Generation() after the first rule = %d, want 2", got)
	}
	if got := compiler.RuleCount(); got != 1 {
		t.Fatalf("RuleCount() = %d, want 1", got)
	}
	priorities := compiler.Priorities()
	if len(priorities) != 1 || priorities[0] != 5 {
		t.Fatalf("Priorities() = %+v, want priority 5", priorities)
	}
}

func TestConfigureAdoptsTighterBounds(t *testing.T) {
	compiler := newRuleCompiler(t, testAuthzConfig())
	tight := impl.AuthzConfig{MaxRules: 2, PriorityLevels: 4, VersionWindow: 2, SealBudget: 2}
	if err := compiler.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := compiler.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := compiler.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	addRule(t, compiler, "rule-a", 1, impl.RuleAllow, "GET /a")
	addRule(t, compiler, "rule-b", 2, impl.RuleDeny, "GET /b")
	if _, err := compiler.AddRule("rule-c", 3, impl.RuleAllow, "GET /c"); !errors.Is(err, impl.ErrRuleLimit) {
		t.Fatalf("AddRule beyond the configured capacity = %v, want ErrRuleLimit", err)
	}
	if got := compiler.ActiveCount(); got != 2 {
		t.Fatalf("ActiveCount() = %d, want the two accepted rules", got)
	}
	if got := compiler.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after two accepted rules", got)
	}
	stats := compiler.Stats()
	if stats.Rules != 2 || stats.Active != 2 || stats.Deleted != 0 || stats.Priorities != 2 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want two active rules at generation 4", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testAuthzConfig()
	compiler := impl.NewAuthzRuleCompiler(cfg)
	cases := []struct {
		name string
		cfg  impl.AuthzConfig
	}{
		{"zero rules", impl.AuthzConfig{MaxRules: 0, PriorityLevels: 4, VersionWindow: 2, SealBudget: 2}},
		{"negative rules", impl.AuthzConfig{MaxRules: -2, PriorityLevels: 4, VersionWindow: 2, SealBudget: 2}},
		{"zero levels", impl.AuthzConfig{MaxRules: 2, PriorityLevels: 0, VersionWindow: 2, SealBudget: 2}},
		{"zero window", impl.AuthzConfig{MaxRules: 2, PriorityLevels: 4, VersionWindow: 0, SealBudget: 2}},
		{"negative budget", impl.AuthzConfig{MaxRules: 2, PriorityLevels: 4, VersionWindow: 2, SealBudget: -1}},
	}
	for _, testCase := range cases {
		if err := compiler.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := compiler.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := compiler.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxRules = 80
	if err := compiler.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := compiler.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := compiler.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	addRule(t, compiler, "rule-a", 1, impl.RuleAllow, "GET /a")
	if got := compiler.Generation(); got != 3 {
		t.Fatalf("Generation() after the first rule = %d, want 3", got)
	}
}

func TestAddRuleAndCompileConflict(t *testing.T) {
	compiler := newRuleCompiler(t, testAuthzConfig())
	first := addRule(t, compiler, "rule-a", 5, impl.RuleAllow, "GET /items")
	second := addRule(t, compiler, "rule-b", 5, impl.RuleDeny, "GET /items")
	if first.Version != 1 || second.Version != 2 {
		t.Fatalf("add versions = %d/%d, want 1 and 2", first.Version, second.Version)
	}
	report := compileRules(t, compiler)
	if report.Version != 2 || report.Rules != 2 || report.Conflicts != 1 || report.Checked != 2 || report.Generation != 4 {
		t.Fatalf("Compile = %+v, want one conflict at version 2 and generation 4", report)
	}
	if got := compiler.CompiledVersion(); got != 2 {
		t.Fatalf("CompiledVersion() = %d, want 2", got)
	}
	conflicts := compiler.Conflicts()
	if len(conflicts) != 1 || conflicts[0].RuleA != "rule-a" || conflicts[0].RuleB != "rule-b" || conflicts[0].Priority != 5 || conflicts[0].Reason != impl.ConflictSamePriority || conflicts[0].Version != 2 {
		t.Fatalf("Conflicts() = %+v, want the rule-a and rule-b overlap", conflicts)
	}
	if conflict, ok := compiler.ConflictBetween("rule-a", "rule-b"); !ok || conflict.Priority != 5 {
		t.Fatalf("ConflictBetween(rule-a, rule-b) = %+v/%v, want the overlap", conflict, ok)
	}
	if _, ok := compiler.ConflictBetween("rule-a", "rule-c"); ok {
		t.Fatal("ConflictBetween(rule-a, rule-c) reported an overlap that does not exist")
	}
	stats := compiler.Stats()
	if stats.Compiles != 1 || stats.Conflicts != 1 || stats.Active != 2 || stats.Priorities != 1 {
		t.Fatalf("Stats() = %+v, want one compile and one conflict", stats)
	}
}

func TestCompileSeparatesPriorities(t *testing.T) {
	compiler := newRuleCompiler(t, testAuthzConfig())
	addRule(t, compiler, "rule-a", 3, impl.RuleAllow, "GET /items")
	addRule(t, compiler, "rule-b", 7, impl.RuleDeny, "GET /items")
	report := compileRules(t, compiler)
	if report.Version != 2 || report.Rules != 2 || report.Conflicts != 0 || report.Checked != 2 || report.Generation != 4 {
		t.Fatalf("Compile = %+v, want no conflict across priorities", report)
	}
	if got := compiler.Conflicts(); len(got) != 0 {
		t.Fatalf("Conflicts() = %+v, want none", got)
	}
	if _, ok := compiler.ConflictBetween("rule-a", "rule-b"); ok {
		t.Fatal("ConflictBetween reported an overlap across different priorities")
	}
}

func TestTwoPhaseAddRule(t *testing.T) {
	compiler := newRuleCompiler(t, testAuthzConfig())
	addRule(t, compiler, "rule-a", 5, impl.RuleAllow, "GET /items")
	ticket, err := compiler.BeginRule("rule-b", 5, impl.RuleDeny, "GET /items")
	if err != nil {
		t.Fatalf("BeginRule: %v", err)
	}
	if ticket.TicketID == "" || ticket.RuleID != "rule-b" || ticket.BaseVersion != 1 || ticket.Serial != 1 {
		t.Fatalf("BeginRule = %+v, want a ticket against version 1", ticket)
	}
	if got := compiler.Generation(); got != 2 {
		t.Fatalf("Generation() after BeginRule = %d, want 2", got)
	}
	rule, err := compiler.CommitRule(ticket.TicketID)
	if err != nil {
		t.Fatalf("CommitRule: %v", err)
	}
	if rule.RuleID != "rule-b" || rule.Priority != 5 || rule.Version != 2 || rule.State != impl.RuleActive {
		t.Fatalf("CommitRule = %+v, want the second active rule", rule)
	}
	if got := compiler.Generation(); got != 3 {
		t.Fatalf("Generation() after the commit = %d, want 3", got)
	}
	report := compileRules(t, compiler)
	if report.Version != 2 || report.Conflicts != 1 || report.Checked != 2 || report.Generation != 4 {
		t.Fatalf("Compile after the commit = %+v, want one conflict", report)
	}
	second, err := compiler.BeginRule("rule-c", 6, impl.RuleAllow, "GET /other")
	if err != nil {
		t.Fatalf("second BeginRule: %v", err)
	}
	if second.BaseVersion != 2 || second.Serial != 2 {
		t.Fatalf("second BeginRule = %+v, want a ticket against version 2", second)
	}
	if err := compiler.AbortRule(second.TicketID); err != nil {
		t.Fatalf("AbortRule: %v", err)
	}
	if got := compiler.RuleCount(); got != 2 {
		t.Fatalf("RuleCount() after the abort = %d, want 2", got)
	}
	stats := compiler.Stats()
	if stats.Active != 2 || stats.Reprioritized != 0 || stats.Removals != 0 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want two active rules at generation 4", stats)
	}
}

func TestReprioritizeUpdatesRule(t *testing.T) {
	compiler := newRuleCompiler(t, testAuthzConfig())
	addRule(t, compiler, "rule-a", 5, impl.RuleAllow, "GET /items")
	addRule(t, compiler, "rule-b", 5, impl.RuleDeny, "GET /items")
	changed := reprioritizeRule(t, compiler, "rule-a", 7)
	if changed.RuleID != "rule-a" || changed.Priority != 7 || changed.Version != 3 || changed.State != impl.RuleActive {
		t.Fatalf("Reprioritize = %+v, want priority 7 at version 3", changed)
	}
	untouched, ok := compiler.Rule("rule-b")
	if !ok || untouched.Priority != 5 || untouched.Version != 2 {
		t.Fatalf("Rule(rule-b) = %+v/%v, want the unchanged rule", untouched, ok)
	}
	priorities := compiler.Priorities()
	if len(priorities) != 2 || priorities[0] != 5 || priorities[1] != 7 {
		t.Fatalf("Priorities() = %+v, want 5 and 7", priorities)
	}
	if got := compiler.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after the reprioritization", got)
	}
	stats := compiler.Stats()
	if stats.Reprioritized != 1 || stats.Active != 2 || stats.Rules != 2 {
		t.Fatalf("Stats() = %+v, want one reprioritization", stats)
	}
}

func TestAddRuleRejectsInvalidInput(t *testing.T) {
	compiler := newRuleCompiler(t, testAuthzConfig())
	cases := []struct {
		name     string
		ruleID   string
		priority int
		action   string
		match    string
		expect   error
	}{
		{"empty id", "", 5, impl.RuleAllow, "GET /a", impl.ErrInvalidArgument},
		{"empty action", "rule-a", 5, "", "GET /a", impl.ErrInvalidArgument},
		{"empty match", "rule-a", 5, impl.RuleAllow, "", impl.ErrInvalidArgument},
		{"unknown action", "rule-a", 5, "audit", "GET /a", impl.ErrInvalidAction},
		{"zero priority", "rule-a", 0, impl.RuleAllow, "GET /a", impl.ErrInvalidArgument},
		{"priority above levels", "rule-a", 9, impl.RuleAllow, "GET /a", impl.ErrInvalidArgument},
	}
	for _, testCase := range cases {
		if _, err := compiler.AddRule(testCase.ruleID, testCase.priority, testCase.action, testCase.match); !errors.Is(err, testCase.expect) {
			t.Fatalf("AddRule(%s) = %v, want %v", testCase.name, err, testCase.expect)
		}
	}
	addRule(t, compiler, "rule-a", 5, impl.RuleAllow, "GET /a")
	if _, err := compiler.AddRule("rule-a", 6, impl.RuleDeny, "GET /b"); !errors.Is(err, impl.ErrRuleExists) {
		t.Fatalf("duplicate AddRule = %v, want ErrRuleExists", err)
	}
	if got := compiler.RuleCount(); got != 1 {
		t.Fatalf("RuleCount() = %d, want the single accepted rule", got)
	}
	if got := compiler.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestCompileAndRuleRejectInvalidInput(t *testing.T) {
	compiler := newRuleCompiler(t, testAuthzConfig())
	addRule(t, compiler, "rule-a", 5, impl.RuleAllow, "GET /items")
	first := compileRules(t, compiler)
	if first.Conflicts != 0 || first.Checked != 1 || first.Generation != 3 {
		t.Fatalf("first Compile = %+v, want one checked rule at generation 3", first)
	}
	second := compileRules(t, compiler)
	if second.Version != 1 || second.Conflicts != 0 || second.Checked != 0 || second.Generation != 3 {
		t.Fatalf("unchanged Compile = %+v, want no checked rule and no new generation", second)
	}
	if _, err := compiler.Reprioritize("rule-x", 6); !errors.Is(err, impl.ErrRuleUnknown) {
		t.Fatalf("Reprioritize for an unknown rule = %v, want ErrRuleUnknown", err)
	}
	if _, err := compiler.Reprioritize("rule-a", 5); !errors.Is(err, impl.ErrPrioritySame) {
		t.Fatalf("Reprioritize to the same priority = %v, want ErrPrioritySame", err)
	}
	if _, err := compiler.Reprioritize("rule-a", 9); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Reprioritize above the priority levels = %v, want ErrInvalidArgument", err)
	}
	if _, err := compiler.RemoveRule("rule-x"); !errors.Is(err, impl.ErrRuleUnknown) {
		t.Fatalf("RemoveRule for an unknown rule = %v, want ErrRuleUnknown", err)
	}
	if _, ok := compiler.ConflictBetween("rule-a", "rule-x"); ok {
		t.Fatal("ConflictBetween reported an overlap with an unknown rule")
	}
	if _, err := compiler.BeginRule("rule-x", 5, "audit", "GET /x"); !errors.Is(err, impl.ErrInvalidAction) {
		t.Fatalf("BeginRule with an unknown action = %v, want ErrInvalidAction", err)
	}
	if _, err := compiler.CommitRule(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CommitRule with an empty ticket = %v, want ErrInvalidArgument", err)
	}
	if _, err := compiler.CommitRule("ticket-x"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitRule for an unknown ticket = %v, want ErrTicketUnknown", err)
	}
	if err := compiler.AbortRule("ticket-x"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("AbortRule for an unknown ticket = %v, want ErrTicketUnknown", err)
	}
	stored, ok := compiler.Rule("rule-a")
	if !ok || stored.Priority != 5 || stored.Version != 1 || stored.State != impl.RuleActive {
		t.Fatalf("Rule(rule-a) = %+v/%v, want the untouched rule", stored, ok)
	}
	stats := compiler.Stats()
	if stats.Compiles != 2 || stats.Active != 1 || stats.Reprioritized != 0 || stats.Removals != 0 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want two compiles and no accepted change", stats)
	}
}

func TestRemoveRuleReleasesActiveSlot(t *testing.T) {
	compiler := newRuleCompiler(t, testAuthzConfig())
	addRule(t, compiler, "rule-a", 5, impl.RuleAllow, "GET /items")
	addRule(t, compiler, "rule-b", 5, impl.RuleDeny, "GET /items")
	compileRules(t, compiler)
	removed, err := compiler.RemoveRule("rule-a")
	if err != nil || !removed {
		t.Fatalf("RemoveRule(rule-a) = %v/%v, want a removal", removed, err)
	}
	stored, ok := compiler.Rule("rule-a")
	if !ok || stored.State != impl.RuleDeleted {
		t.Fatalf("Rule(rule-a) = %+v/%v, want the deleted record retained", stored, ok)
	}
	if got := compiler.ActiveCount(); got != 1 {
		t.Fatalf("ActiveCount() = %d, want rule-b only", got)
	}
	deleted := compiler.DeletedRules()
	if len(deleted) != 1 || deleted[0].RuleID != "rule-a" {
		t.Fatalf("DeletedRules() = %+v, want rule-a", deleted)
	}
	if _, err := compiler.RemoveRule("rule-a"); !errors.Is(err, impl.ErrRuleUnknown) {
		t.Fatalf("repeated RemoveRule = %v, want ErrRuleUnknown", err)
	}
	if got := compiler.RuleCount(); got != 2 {
		t.Fatalf("RuleCount() = %d, want the active and the deleted record", got)
	}
	if got := compiler.Generation(); got != 5 {
		t.Fatalf("Generation() = %d, want 5 after the removal", got)
	}
	stats := compiler.Stats()
	if stats.Active != 1 || stats.Deleted != 1 || stats.Removals != 1 {
		t.Fatalf("Stats() = %+v, want one active and one deleted rule", stats)
	}
}

func TestRuleCapacityRejectsExtraRule(t *testing.T) {
	cfg := testAuthzConfig()
	cfg.MaxRules = 2
	compiler := impl.NewAuthzRuleCompiler(cfg)
	addRule(t, compiler, "rule-a", 1, impl.RuleAllow, "GET /a")
	addRule(t, compiler, "rule-b", 2, impl.RuleAllow, "GET /b")
	if _, err := compiler.AddRule("rule-c", 3, impl.RuleAllow, "GET /c"); !errors.Is(err, impl.ErrRuleLimit) {
		t.Fatalf("AddRule beyond the rule capacity = %v, want ErrRuleLimit", err)
	}
	if got := compiler.ActiveCount(); got != 2 {
		t.Fatalf("ActiveCount() after the rejected add = %d, want 2", got)
	}
	report := compileRules(t, compiler)
	if report.Rules != 2 || report.Conflicts != 0 || report.Checked != 2 {
		t.Fatalf("Compile = %+v, want the two accepted rules", report)
	}
	stats := compiler.Stats()
	if stats.Rules != 2 || stats.Active != 2 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want two active rules at generation 4", stats)
	}
}

func TestVersionWindowAndSealBudget(t *testing.T) {
	cfg := impl.AuthzConfig{MaxRules: 4, PriorityLevels: 8, VersionWindow: 2, SealBudget: 2}
	compiler := impl.NewAuthzRuleCompiler(cfg)
	addRule(t, compiler, "rule-a", 5, impl.RuleAllow, "GET /a")
	addRule(t, compiler, "rule-b", 5, impl.RuleAllow, "GET /b")
	reprioritizeRule(t, compiler, "rule-a", 7)
	reprioritizeRule(t, compiler, "rule-a", 8)
	report, err := compiler.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if report.Examined != 2 || report.Dropped != 2 || report.Sealed != 1 || report.BudgetLeft != 0 || report.Generation != 6 {
		t.Fatalf("Seal = %+v, want two old fragments dropped at generation 6", report)
	}
	empty, err := compiler.Seal()
	if err != nil {
		t.Fatalf("empty Seal: %v", err)
	}
	if empty.Examined != 0 || empty.Dropped != 0 || empty.Sealed != 0 || empty.BudgetLeft != 2 || empty.Generation != 6 {
		t.Fatalf("empty Seal = %+v, want no change at generation 6", empty)
	}
	if got := compiler.ActiveCount(); got != 2 {
		t.Fatalf("ActiveCount() after the seals = %d, want 2", got)
	}
	stats := compiler.Stats()
	if stats.Seals != 1 || stats.Active != 2 || stats.Reprioritized != 2 || stats.Generation != 6 {
		t.Fatalf("Stats() = %+v, want two reprioritizations and one seal", stats)
	}
}

func TestSnapshotRoundTripKeepsRuleState(t *testing.T) {
	cfg := testAuthzConfig()
	compiler := impl.NewAuthzRuleCompiler(cfg)
	addRule(t, compiler, "rule-a", 5, impl.RuleAllow, "GET /a")
	addRule(t, compiler, "rule-b", 7, impl.RuleDeny, "GET /b")
	compileRules(t, compiler)
	addRule(t, compiler, "rule-c", 3, impl.RuleAllow, "GET /c")
	data, err := compiler.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewAuthzRuleCompiler(impl.AuthzConfig{MaxRules: 1, PriorityLevels: 1, VersionWindow: 1, SealBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 5 {
		t.Fatalf("Generation() after restore = %d, want 5", got)
	}
	if got := fresh.RuleCount(); got != 3 {
		t.Fatalf("RuleCount() after restore = %d, want 3", got)
	}
	if got := fresh.CompiledVersion(); got != 2 {
		t.Fatalf("CompiledVersion() after restore = %d, want 2", got)
	}
	stored, ok := fresh.Rule("rule-c")
	if !ok || stored.Priority != 3 || stored.Version != 3 || stored.State != impl.RuleActive {
		t.Fatalf("Rule(rule-c) after restore = %+v/%v, want the third active rule", stored, ok)
	}
	priorities := fresh.Priorities()
	if len(priorities) != 3 || priorities[0] != 3 || priorities[1] != 5 || priorities[2] != 7 {
		t.Fatalf("Priorities() after restore = %+v, want 3, 5 and 7", priorities)
	}
	addRule(t, fresh, "rule-d", 3, impl.RuleDeny, "GET /c")
	report := compileRules(t, fresh)
	if report.Version != 4 || report.Rules != 4 || report.Conflicts != 1 || report.Checked != 2 || report.Generation != 7 {
		t.Fatalf("Compile after restore = %+v, want the rule-c and rule-d overlap", report)
	}
	conflicts := fresh.Conflicts()
	if len(conflicts) != 1 || conflicts[0].RuleA != "rule-c" || conflicts[0].RuleB != "rule-d" || conflicts[0].Priority != 3 {
		t.Fatalf("Conflicts() after restore = %+v, want the rule-c and rule-d overlap", conflicts)
	}
	stats := fresh.Stats()
	if stats.Rules != 4 || stats.Active != 4 || stats.Compiles != 2 || stats.Generation != 7 {
		t.Fatalf("Stats() after restore = %+v, want four rules and two compiles", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	compiler := newRuleCompiler(t, testAuthzConfig())
	addRule(t, compiler, "rule-a", 5, impl.RuleAllow, "GET /a")
	compileRules(t, compiler)
	good, err := compiler.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-rule-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for index, payload := range payloads {
		if err := compiler.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(payload), err)
		}
		stored, ok := compiler.Rule("rule-a")
		if !ok || stored.Priority != 5 || stored.Version != 1 || stored.State != impl.RuleActive {
			t.Fatalf("Rule(rule-a) after rejected payload %d = %+v/%v, want the live rule", index, stored, ok)
		}
		if got := compiler.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", index, got)
		}
	}
	addRule(t, compiler, "rule-b", 6, impl.RuleDeny, "GET /b")
	if got := compiler.Generation(); got != 4 {
		t.Fatalf("Generation() after the new rule = %d, want 4", got)
	}
}

func TestParallelRulesAddAndCompile(t *testing.T) {
	cfg := testAuthzConfig()
	compiler := impl.NewAuthzRuleCompiler(cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(position int) {
			defer wg.Done()
			ruleID := fmt.Sprintf("rule-%d", position)
			if _, err := compiler.AddRule(ruleID, position+1, impl.RuleAllow, fmt.Sprintf("GET /m%d", position)); err != nil {
				failures <- fmt.Errorf("AddRule(%s): %w", ruleID, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel rule: %v", err)
	}
	if got := compiler.ActiveCount(); got != 6 {
		t.Fatalf("ActiveCount() = %d, want six independent rules", got)
	}
	report := compileRules(t, compiler)
	if report.Version != 6 || report.Rules != 6 || report.Conflicts != 0 || report.Checked != 6 || report.Generation != 8 {
		t.Fatalf("Compile = %+v, want six rules with no conflict at generation 8", report)
	}
	stats := compiler.Stats()
	if stats.Rules != 6 || stats.Active != 6 || stats.Priorities != 6 || stats.Compiles != 1 || stats.Conflicts != 0 || stats.Generation != 8 {
		t.Fatalf("Stats() = %+v, want six independent rules", stats)
	}
}
