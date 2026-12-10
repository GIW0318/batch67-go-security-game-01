package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-firewall-rule-commit"
)

func testCommitConfig() impl.CommitConfig {
	return impl.CommitConfig{
		MaxPending:     8,
		RevisionWindow: 4,
		RuleCap:        8,
	}
}

func newCommitGate(t *testing.T, cfg impl.CommitConfig) *impl.CommitGate {
	t.Helper()
	return impl.NewCommitGate(cfg)
}

func publishPolicy(t *testing.T, gate *impl.CommitGate, revision uint64) impl.PolicyReport {
	t.Helper()
	report, err := gate.PublishPolicy(revision)
	if err != nil {
		t.Fatalf("PublishPolicy(%d): %v", revision, err)
	}
	return report
}

func stageRule(t *testing.T, gate *impl.CommitGate, ruleID, action string, port int) impl.Rule {
	t.Helper()
	rule, err := gate.StageRule(ruleID, action, port)
	if err != nil {
		t.Fatalf("StageRule(%s, %s, %d): %v", ruleID, action, port, err)
	}
	return rule
}

func validateRule(t *testing.T, gate *impl.CommitGate, ruleID string, revision uint64) impl.Rule {
	t.Helper()
	rule, err := gate.Validate(ruleID, revision)
	if err != nil {
		t.Fatalf("Validate(%s, %d): %v", ruleID, revision, err)
	}
	return rule
}

func commitRule(t *testing.T, gate *impl.CommitGate, ruleID string, revision uint64) impl.CommitReport {
	t.Helper()
	report, err := gate.Commit(ruleID, revision)
	if err != nil {
		t.Fatalf("Commit(%s, %d): %v", ruleID, revision, err)
	}
	return report
}

func TestNewCommitGateStartsEmpty(t *testing.T) {
	cfg := testCommitConfig()
	gate := newCommitGate(t, cfg)
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh gate", got)
	}
	if got := gate.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh gate", got)
	}
	if got := gate.PolicyRevision(); got != 0 {
		t.Fatalf("PolicyRevision() = %d, want 0 before the first publication", got)
	}
	if got := gate.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	if got := gate.ValidatedCount(); got != 0 {
		t.Fatalf("ValidatedCount() = %d, want 0", got)
	}
	if got := gate.RuleCount(); got != 0 {
		t.Fatalf("RuleCount() = %d, want 0", got)
	}
	if got := gate.PortCount(); got != 0 {
		t.Fatalf("PortCount() = %d, want 0", got)
	}
	if got := gate.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want 0", got)
	}
	if _, ok := gate.Rule("rule-a"); ok {
		t.Fatal("Rule reported a rule that was never staged")
	}
	if got := gate.Rules(); len(got) != 0 {
		t.Fatalf("Rules() = %+v, want none", got)
	}
	if got := gate.Pending(); len(got) != 0 {
		t.Fatalf("Pending() = %+v, want none", got)
	}
	if got := gate.RulesByPort(22); len(got) != 0 {
		t.Fatalf("RulesByPort(22) = %+v, want none", got)
	}
	if got := gate.Ports(); len(got) != 0 {
		t.Fatalf("Ports() = %+v, want none", got)
	}
	if got := gate.Conflicts("rule-a"); len(got) != 0 {
		t.Fatalf("Conflicts(rule-a) = %+v, want none", got)
	}
	stats := gate.Stats()
	if stats.Pending != 0 || stats.Committed != 0 || stats.Staged != 0 || stats.Published != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty gate at generation 1", stats)
	}
	published := publishPolicy(t, gate, 1)
	if published.Previous != 0 || published.Current != 1 || published.Committed != 0 {
		t.Fatalf("PublishPolicy(1) = %+v, want a move from policy 0 to 1", published)
	}
	if published.Revision != 1 || published.Generation != 2 {
		t.Fatalf("PublishPolicy(1) = %+v, want revision 1 and generation 2", published)
	}
	staged := stageRule(t, gate, "rule-a", impl.RuleDeny, 22)
	if staged.State != impl.RulePending || staged.Action != impl.RuleDeny || staged.Port != 22 {
		t.Fatalf("StageRule = %+v, want a pending deny rule on port 22", staged)
	}
	if staged.PolicyRevision != 1 || staged.ValidatedRevision != 0 {
		t.Fatalf("StageRule = %+v, want policy revision 1 and no validation yet", staged)
	}
	if staged.Revision != 2 || staged.Generation != 2 {
		t.Fatalf("StageRule = %+v, want revision 2 and generation 2", staged)
	}
	if got := gate.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() = %d, want 1", got)
	}
}

func TestConfigureAppliesWiderBounds(t *testing.T) {
	cfg := testCommitConfig()
	cfg.MaxPending = 2
	cfg.RevisionWindow = 2
	cfg.RuleCap = 2
	gate := newCommitGate(t, cfg)
	publishPolicy(t, gate, 2)
	stageRule(t, gate, "rule-a", impl.RuleDeny, 22)
	stageRule(t, gate, "rule-b", impl.RuleAllow, 80)
	wider := cfg
	wider.MaxPending = 8
	wider.RevisionWindow = 4
	wider.RuleCap = 8
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := gate.Revision(); got != 4 {
		t.Fatalf("Revision() = %d, want 4 after one accepted configuration", got)
	}
	if got := gate.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after one accepted configuration", got)
	}
	for _, name := range []string{"rule-c", "rule-d", "rule-e", "rule-f"} {
		stageRule(t, gate, name, impl.RuleAllow, 1000)
	}
	if got := gate.PendingCount(); got != 6 {
		t.Fatalf("PendingCount() = %d, want the six rules the widened table allows", got)
	}
	validateRule(t, gate, "rule-a", 2)
	report := commitRule(t, gate, "rule-a", 2)
	if report.Committed != 1 || report.Revision != 10 || report.Generation != 4 {
		t.Fatalf("Commit = %+v, want one committed rule at revision 10 and generation 4", report)
	}
	if got := gate.PendingCount(); got != 5 {
		t.Fatalf("PendingCount() = %d, want 5", got)
	}
	if got := gate.RuleCount(); got != 1 {
		t.Fatalf("RuleCount() = %d, want 1", got)
	}
	if got := gate.ValidatedCount(); got != 0 {
		t.Fatalf("ValidatedCount() = %d, want 0", got)
	}
	stats := gate.Stats()
	if stats.Staged != 6 || stats.Published != 1 || stats.Committed != 1 {
		t.Fatalf("Stats() = %+v, want six staged, one published and one committed rule", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testCommitConfig()
	cfg.MaxPending = 2
	cfg.RevisionWindow = 2
	cfg.RuleCap = 1
	gate := newCommitGate(t, cfg)
	publishPolicy(t, gate, 1)
	stageRule(t, gate, "rule-a", impl.RuleDeny, 22)
	validateRule(t, gate, "rule-a", 1)
	commitRule(t, gate, "rule-a", 1)
	stageRule(t, gate, "rule-b", impl.RuleAllow, 80)
	stageRule(t, gate, "rule-c", impl.RuleAllow, 443)
	cases := []struct {
		name string
		cfg  impl.CommitConfig
	}{
		{"zero pending", impl.CommitConfig{MaxPending: 0, RevisionWindow: 2, RuleCap: 2}},
		{"zero window", impl.CommitConfig{MaxPending: 2, RevisionWindow: 0, RuleCap: 2}},
		{"negative rule cap", impl.CommitConfig{MaxPending: 2, RevisionWindow: 2, RuleCap: -1}},
		{"rule cap below the committed rules", impl.CommitConfig{MaxPending: 2, RevisionWindow: 2, RuleCap: 0}},
		{"pending below the waiting rules", impl.CommitConfig{MaxPending: 1, RevisionWindow: 2, RuleCap: 2}},
	}
	for _, testCase := range cases {
		if err := gate.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := gate.Revision(); got != 6 {
		t.Fatalf("Revision() after rejected configurations = %d, want 6", got)
	}
	if got := gate.Generation(); got != 3 {
		t.Fatalf("Generation() after rejected configurations = %d, want 3", got)
	}
}

func TestStageValidateAndCommitRule(t *testing.T) {
	gate := newCommitGate(t, testCommitConfig())
	publishPolicy(t, gate, 1)
	staged := stageRule(t, gate, "rule-deny-ssh", impl.RuleDeny, 22)
	if staged.State != impl.RulePending || staged.PolicyRevision != 1 || staged.Revision != 2 {
		t.Fatalf("StageRule = %+v, want a pending rule staged against policy 1 at revision 2", staged)
	}
	validated := validateRule(t, gate, "rule-deny-ssh", 1)
	if validated.State != impl.RuleValidated || validated.ValidatedRevision != 1 || validated.Revision != 3 {
		t.Fatalf("Validate = %+v, want a validated rule at revision 3", validated)
	}
	if got := gate.ValidatedCount(); got != 1 {
		t.Fatalf("ValidatedCount() = %d, want 1", got)
	}
	report := commitRule(t, gate, "rule-deny-ssh", 1)
	if report.RuleID != "rule-deny-ssh" || report.Action != impl.RuleDeny || report.Port != 22 {
		t.Fatalf("Commit = %+v, want the deny rule on port 22", report)
	}
	if report.PolicyRevision != 1 || report.Committed != 1 || report.Revision != 4 || report.Generation != 3 {
		t.Fatalf("Commit = %+v, want one committed rule at revision 4 and generation 3", report)
	}
	stored, ok := gate.Rule("rule-deny-ssh")
	if !ok || stored.State != impl.RuleCommitted || stored.Port != 22 {
		t.Fatalf("Rule(rule-deny-ssh) = %+v/%v, want a committed rule", stored, ok)
	}
	if got := gate.RuleCount(); got != 1 {
		t.Fatalf("RuleCount() = %d, want 1", got)
	}
	if got := gate.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	if got := gate.ValidatedCount(); got != 0 {
		t.Fatalf("ValidatedCount() = %d, want 0", got)
	}
	if got := gate.PortCount(); got != 1 {
		t.Fatalf("PortCount() = %d, want 1", got)
	}
	if got := gate.RulesByPort(22); len(got) != 1 || got[0].RuleID != "rule-deny-ssh" {
		t.Fatalf("RulesByPort(22) = %+v, want rule-deny-ssh", got)
	}
	if got := gate.Ports(); len(got) != 1 || got[0] != 22 {
		t.Fatalf("Ports() = %+v, want port 22", got)
	}
	if got := gate.Rules(); len(got) != 1 || got[0].RuleID != "rule-deny-ssh" {
		t.Fatalf("Rules() = %+v, want rule-deny-ssh", got)
	}
	if got := gate.Pending(); len(got) != 0 {
		t.Fatalf("Pending() = %+v, want none", got)
	}
	stats := gate.Stats()
	if stats.Committed != 1 || stats.Staged != 1 || stats.Published != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one staged, one published and one committed rule", stats)
	}
}

func TestPublishPolicyStaysInsideWindow(t *testing.T) {
	gate := newCommitGate(t, testCommitConfig())
	published := publishPolicy(t, gate, 2)
	if published.Current != 2 || published.Revision != 1 || published.Generation != 2 {
		t.Fatalf("PublishPolicy(2) = %+v, want policy 2 at revision 1 and generation 2", published)
	}
	if _, err := gate.PublishPolicy(2); !errors.Is(err, impl.ErrPolicyOrder) {
		t.Fatalf("PublishPolicy to the same revision = %v, want ErrPolicyOrder", err)
	}
	if _, err := gate.PublishPolicy(7); !errors.Is(err, impl.ErrPolicyOrder) {
		t.Fatalf("PublishPolicy beyond the window = %v, want ErrPolicyOrder", err)
	}
	if got := gate.PolicyRevision(); got != 2 {
		t.Fatalf("PolicyRevision() = %d, want 2", got)
	}
	next := publishPolicy(t, gate, 6)
	if next.Previous != 2 || next.Current != 6 || next.Revision != 2 || next.Generation != 3 {
		t.Fatalf("PublishPolicy(6) = %+v, want policy 6 at revision 2 and generation 3", next)
	}
	if _, err := gate.PublishPolicy(1); !errors.Is(err, impl.ErrPolicyOrder) {
		t.Fatalf("PublishPolicy backwards = %v, want ErrPolicyOrder", err)
	}
	stats := gate.Stats()
	if stats.Published != 2 || stats.Rejected != 3 || stats.Revision != 2 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want two publications and three rejections", stats)
	}
}

func TestCommitRejectsConflictingRule(t *testing.T) {
	gate := newCommitGate(t, testCommitConfig())
	publishPolicy(t, gate, 1)
	stageRule(t, gate, "rule-a", impl.RuleDeny, 443)
	validateRule(t, gate, "rule-a", 1)
	commitRule(t, gate, "rule-a", 1)
	stageRule(t, gate, "rule-b", impl.RuleAllow, 443)
	validateRule(t, gate, "rule-b", 1)
	if _, err := gate.Commit("rule-b", 1); !errors.Is(err, impl.ErrRuleConflict) {
		t.Fatalf("Commit of a conflicting rule = %v, want ErrRuleConflict", err)
	}
	if got := gate.RuleCount(); got != 1 {
		t.Fatalf("RuleCount() = %d, want 1", got)
	}
	if stored, ok := gate.Rule("rule-b"); !ok || stored.State != impl.RuleValidated {
		t.Fatalf("Rule(rule-b) = %+v/%v, want the rule kept as validated", stored, ok)
	}
	if got := gate.Conflicts("rule-b"); len(got) != 1 || got[0] != "rule-a" {
		t.Fatalf("Conflicts(rule-b) = %+v, want rule-a", got)
	}
	stageRule(t, gate, "rule-c", impl.RuleDeny, 443)
	validateRule(t, gate, "rule-c", 1)
	commitRule(t, gate, "rule-c", 1)
	if got := gate.RuleCount(); got != 2 {
		t.Fatalf("RuleCount() = %d, want 2", got)
	}
	if got := gate.RulesByPort(443); len(got) != 2 || got[0].RuleID != "rule-a" || got[1].RuleID != "rule-c" {
		t.Fatalf("RulesByPort(443) = %+v, want rule-a and rule-c", got)
	}
	if got := gate.PortCount(); got != 1 {
		t.Fatalf("PortCount() = %d, want 1", got)
	}
	if got := gate.Revision(); got != 9 {
		t.Fatalf("Revision() = %d, want 9", got)
	}
	if got := gate.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4", got)
	}
	if got := gate.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
}

func TestDiscardAndRestageRule(t *testing.T) {
	gate := newCommitGate(t, testCommitConfig())
	publishPolicy(t, gate, 1)
	stageRule(t, gate, "rule-a", impl.RuleDeny, 22)
	validateRule(t, gate, "rule-a", 1)
	if err := gate.Discard("rule-a"); err != nil {
		t.Fatalf("Discard: %v", err)
	}
	if _, ok := gate.Rule("rule-a"); ok {
		t.Fatal("Rule(rule-a) after the discard succeeded, want the rule removed")
	}
	if got := gate.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	restaged := stageRule(t, gate, "rule-a", impl.RuleAllow, 8080)
	if restaged.State != impl.RulePending || restaged.Port != 8080 || restaged.PolicyRevision != 1 {
		t.Fatalf("StageRule after the discard = %+v, want a fresh allow rule on port 8080", restaged)
	}
	if err := gate.Discard("rule-x"); !errors.Is(err, impl.ErrRuleMissing) {
		t.Fatalf("Discard of an unknown rule = %v, want ErrRuleMissing", err)
	}
	validateRule(t, gate, "rule-a", 1)
	commitRule(t, gate, "rule-a", 1)
	if err := gate.Discard("rule-a"); !errors.Is(err, impl.ErrRuleState) {
		t.Fatalf("Discard of a committed rule = %v, want ErrRuleState", err)
	}
	if got := gate.Revision(); got != 7 {
		t.Fatalf("Revision() = %d, want 7", got)
	}
	if got := gate.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3", got)
	}
	if got := gate.RuleCount(); got != 1 {
		t.Fatalf("RuleCount() = %d, want 1", got)
	}
	stats := gate.Stats()
	if stats.Discarded != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one discard and two rejections", stats)
	}
}

func TestStageRuleRejectsInvalidInput(t *testing.T) {
	gate := newCommitGate(t, testCommitConfig())
	if _, err := gate.StageRule("", impl.RuleDeny, 22); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("StageRule with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.StageRule("rule-a", "drop", 22); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("StageRule with an unknown action = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.StageRule("rule-a", impl.RuleDeny, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("StageRule with port 0 = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.StageRule("rule-a", impl.RuleDeny, 70000); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("StageRule with an out of range port = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.StageRule("rule-a", impl.RuleAllow, 65535); err != nil {
		t.Fatalf("StageRule with the highest port: %v", err)
	}
	if _, err := gate.StageRule("rule-a", impl.RuleDeny, 22); !errors.Is(err, impl.ErrRuleExists) {
		t.Fatalf("duplicate StageRule = %v, want ErrRuleExists", err)
	}
	stats := gate.Stats()
	if stats.Rejected != 5 || stats.Staged != 1 || stats.Pending != 1 {
		t.Fatalf("Stats() = %+v, want one staged rule and five rejections", stats)
	}
	if got := gate.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() = %d, want 1", got)
	}
}

func TestValidateAndCommitRejectWrongState(t *testing.T) {
	gate := newCommitGate(t, testCommitConfig())
	stageRule(t, gate, "rule-a", impl.RuleDeny, 22)
	if _, err := gate.Commit("rule-a", 0); !errors.Is(err, impl.ErrRuleState) {
		t.Fatalf("Commit before a validation = %v, want ErrRuleState", err)
	}
	if _, err := gate.Validate("rule-a", 5); !errors.Is(err, impl.ErrRevisionStale) {
		t.Fatalf("Validate against a future policy revision = %v, want ErrRevisionStale", err)
	}
	validateRule(t, gate, "rule-a", 0)
	revalidated := validateRule(t, gate, "rule-a", 0)
	if revalidated.Revision != 3 {
		t.Fatalf("second Validate = %+v, want revision 3", revalidated)
	}
	commitRule(t, gate, "rule-a", 0)
	if _, err := gate.Validate("rule-a", 0); !errors.Is(err, impl.ErrRuleState) {
		t.Fatalf("Validate of a committed rule = %v, want ErrRuleState", err)
	}
	if _, err := gate.Commit("rule-a", 0); !errors.Is(err, impl.ErrRuleState) {
		t.Fatalf("second Commit = %v, want ErrRuleState", err)
	}
	if _, err := gate.Validate("rule-x", 0); !errors.Is(err, impl.ErrRuleMissing) {
		t.Fatalf("Validate of an unknown rule = %v, want ErrRuleMissing", err)
	}
	if _, err := gate.Commit("rule-x", 0); !errors.Is(err, impl.ErrRuleMissing) {
		t.Fatalf("Commit of an unknown rule = %v, want ErrRuleMissing", err)
	}
	stats := gate.Stats()
	if stats.Rejected != 6 || stats.Revision != 4 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want six rejections at revision 4 and generation 2", stats)
	}
}

func TestPolicyAndRetireRejectInvalidTargets(t *testing.T) {
	gate := newCommitGate(t, testCommitConfig())
	if _, err := gate.PublishPolicy(0); !errors.Is(err, impl.ErrPolicyOrder) {
		t.Fatalf("PublishPolicy(0) = %v, want ErrPolicyOrder", err)
	}
	publishPolicy(t, gate, 1)
	if _, err := gate.PublishPolicy(6); !errors.Is(err, impl.ErrPolicyOrder) {
		t.Fatalf("PublishPolicy beyond the window = %v, want ErrPolicyOrder", err)
	}
	if _, err := gate.RetireRule("rule-x"); !errors.Is(err, impl.ErrRuleMissing) {
		t.Fatalf("RetireRule of an unknown rule = %v, want ErrRuleMissing", err)
	}
	if err := gate.Discard("rule-x"); !errors.Is(err, impl.ErrRuleMissing) {
		t.Fatalf("Discard of an unknown rule = %v, want ErrRuleMissing", err)
	}
	stageRule(t, gate, "rule-a", impl.RuleDeny, 22)
	if _, err := gate.RetireRule("rule-a"); !errors.Is(err, impl.ErrRuleState) {
		t.Fatalf("RetireRule of a pending rule = %v, want ErrRuleState", err)
	}
	stats := gate.Stats()
	if stats.Published != 1 || stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want one publication and five rejections", stats)
	}
}

func TestPendingCapacityIsEnforced(t *testing.T) {
	cfg := testCommitConfig()
	cfg.MaxPending = 3
	gate := newCommitGate(t, cfg)
	for index := 0; index < 3; index++ {
		stageRule(t, gate, fmt.Sprintf("rule-%d", index), impl.RuleAllow, 1000+index)
	}
	if got := gate.PendingCount(); got != 3 {
		t.Fatalf("PendingCount() = %d, want 3", got)
	}
	if _, err := gate.StageRule("rule-3", impl.RuleAllow, 2000); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("StageRule beyond the pending cap = %v, want ErrPendingLimit", err)
	}
	validateRule(t, gate, "rule-0", 0)
	if got := gate.ValidatedCount(); got != 1 {
		t.Fatalf("ValidatedCount() = %d, want 1", got)
	}
	if got := gate.PendingCount(); got != 3 {
		t.Fatalf("PendingCount() = %d, want the three waiting rules", got)
	}
	stats := gate.Stats()
	if stats.Pending != 3 || stats.Validated != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want three pending rules and one rejection", stats)
	}
}

func TestRuleCapacityIsEnforced(t *testing.T) {
	cfg := testCommitConfig()
	cfg.RuleCap = 2
	gate := newCommitGate(t, cfg)
	for index, port := range []int{22, 80} {
		ruleID := fmt.Sprintf("rule-%d", index)
		stageRule(t, gate, ruleID, impl.RuleAllow, port)
		validateRule(t, gate, ruleID, 0)
		commitRule(t, gate, ruleID, 0)
	}
	if got := gate.RuleCount(); got != 2 {
		t.Fatalf("RuleCount() = %d, want 2", got)
	}
	stageRule(t, gate, "rule-2", impl.RuleAllow, 443)
	validateRule(t, gate, "rule-2", 0)
	if _, err := gate.Commit("rule-2", 0); !errors.Is(err, impl.ErrRuleLimit) {
		t.Fatalf("Commit beyond the rule cap = %v, want ErrRuleLimit", err)
	}
	if got := gate.RuleCount(); got != 2 {
		t.Fatalf("RuleCount() = %d, want 2", got)
	}
	if got := gate.Ports(); len(got) != 2 || got[0] != 22 || got[1] != 80 {
		t.Fatalf("Ports() = %+v, want 22 and 80", got)
	}
	stats := gate.Stats()
	if stats.Committed != 2 || stats.Rejected != 1 || stats.Pending != 1 {
		t.Fatalf("Stats() = %+v, want two committed rules, one waiting rule and one rejection", stats)
	}
}

func TestSnapshotRoundTripKeepsRulesAndPolicy(t *testing.T) {
	cfg := testCommitConfig()
	gate := newCommitGate(t, cfg)
	publishPolicy(t, gate, 2)
	stageRule(t, gate, "rule-a", impl.RuleDeny, 22)
	validateRule(t, gate, "rule-a", 2)
	stageRule(t, gate, "rule-b", impl.RuleAllow, 80)
	commitRule(t, gate, "rule-a", 2)
	stageRule(t, gate, "rule-c", impl.RuleDeny, 443)
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewCommitGate(impl.CommitConfig{MaxPending: 1, RevisionWindow: 1, RuleCap: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.PolicyRevision(); got != 2 {
		t.Fatalf("PolicyRevision() after restore = %d, want 2", got)
	}
	if got := fresh.Revision(); got != 6 {
		t.Fatalf("Revision() after restore = %d, want 6", got)
	}
	if got := fresh.Generation(); got != 3 {
		t.Fatalf("Generation() after restore = %d, want 3", got)
	}
	if got := fresh.RuleCount(); got != 1 {
		t.Fatalf("RuleCount() after restore = %d, want 1", got)
	}
	if got := fresh.PendingCount(); got != 2 {
		t.Fatalf("PendingCount() after restore = %d, want 2", got)
	}
	if got := fresh.ValidatedCount(); got != 0 {
		t.Fatalf("ValidatedCount() after restore = %d, want 0", got)
	}
	if stored, ok := fresh.Rule("rule-a"); !ok || stored.State != impl.RuleCommitted {
		t.Fatalf("Rule(rule-a) after restore = %+v/%v, want committed", stored, ok)
	}
	if stored, ok := fresh.Rule("rule-b"); !ok || stored.State != impl.RulePending {
		t.Fatalf("Rule(rule-b) after restore = %+v/%v, want pending", stored, ok)
	}
	if got := fresh.Rules(); len(got) != 1 || got[0].RuleID != "rule-a" {
		t.Fatalf("Rules() after restore = %+v, want rule-a", got)
	}
	stats := fresh.Stats()
	if stats.Staged != 3 || stats.Committed != 1 || stats.Published != 1 {
		t.Fatalf("Stats() after restore = %+v, want the saved counters", stats)
	}
	validateRule(t, fresh, "rule-b", 2)
	commitRule(t, fresh, "rule-b", 2)
	if got := fresh.RulesByPort(80); len(got) != 1 || got[0].RuleID != "rule-b" {
		t.Fatalf("RulesByPort(80) after restore = %+v, want rule-b", got)
	}
	if got := fresh.PortCount(); got != 2 {
		t.Fatalf("PortCount() after restore = %d, want 2", got)
	}
	publishPolicy(t, fresh, 3)
	validateRule(t, fresh, "rule-c", 3)
	report := commitRule(t, fresh, "rule-c", 3)
	if report.Revision != 11 || report.Generation != 6 || report.Committed != 3 {
		t.Fatalf("Commit after restore = %+v, want three committed rules at revision 11 and generation 6", report)
	}
	if got := fresh.RuleCount(); got != 3 {
		t.Fatalf("RuleCount() after restore = %d, want 3", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	gate := newCommitGate(t, testCommitConfig())
	publishPolicy(t, gate, 1)
	stageRule(t, gate, "rule-a", impl.RuleDeny, 22)
	validateRule(t, gate, "rule-a", 1)
	good, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-firewall-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for index, payload := range payloads {
		if err := gate.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(payload), err)
		}
		if got := gate.Revision(); got != 3 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 3", index, got)
		}
		if got := gate.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", index, got)
		}
		if got := gate.PolicyRevision(); got != 1 {
			t.Fatalf("PolicyRevision() after rejected payload %d = %d, want 1", index, got)
		}
		if got := gate.RuleCount(); got != 0 {
			t.Fatalf("RuleCount() after rejected payload %d = %d, want 0", index, got)
		}
		if stored, ok := gate.Rule("rule-a"); !ok || stored.State != impl.RuleValidated {
			t.Fatalf("Rule after rejected payload %d = %+v/%v, want the live validation", index, stored, ok)
		}
	}
	if got := gate.Stats().Rejected; got != 0 {
		t.Fatalf("Stats().Rejected = %d, want unreadable payloads to stay out of the business counters", got)
	}
	report := commitRule(t, gate, "rule-a", 1)
	if report.Committed != 1 || report.Revision != 4 || report.Generation != 3 {
		t.Fatalf("Commit after rejected payloads = %+v, want one committed rule at revision 4", report)
	}
}

func TestParallelCommitDistinctPorts(t *testing.T) {
	cfg := testCommitConfig()
	cfg.RuleCap = 16
	gate := newCommitGate(t, cfg)
	publishPolicy(t, gate, 1)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(ruleIndex int) {
			defer wg.Done()
			ruleID := fmt.Sprintf("rule-%d", ruleIndex)
			port := 2000 + ruleIndex
			if _, err := gate.StageRule(ruleID, impl.RuleAllow, port); err != nil {
				failures <- fmt.Errorf("StageRule(%s): %w", ruleID, err)
				return
			}
			if _, err := gate.Validate(ruleID, 1); err != nil {
				failures <- fmt.Errorf("Validate(%s): %w", ruleID, err)
				return
			}
			if _, err := gate.Commit(ruleID, 1); err != nil {
				failures <- fmt.Errorf("Commit(%s): %w", ruleID, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel commit: %v", err)
	}
	if got := gate.RuleCount(); got != 6 {
		t.Fatalf("RuleCount() = %d, want 6", got)
	}
	if got := gate.PortCount(); got != 6 {
		t.Fatalf("PortCount() = %d, want 6", got)
	}
	if got := gate.Revision(); got != 19 {
		t.Fatalf("Revision() = %d, want 19", got)
	}
	if got := gate.Generation(); got != 8 {
		t.Fatalf("Generation() = %d, want 8", got)
	}
	audit, err := gate.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if audit.Committed != 6 || audit.Ports != 6 || audit.Indexed != 6 || audit.Pending != 0 || audit.Mismatched != 0 {
		t.Fatalf("Reconcile = %+v, want six indexed rules on six ports and no mismatch", audit)
	}
	if audit.Bytes <= 0 || audit.Bytes != gate.ResidentBytes() {
		t.Fatalf("Reconcile bytes = %d, want a positive size equal to ResidentBytes() %d", audit.Bytes, gate.ResidentBytes())
	}
	if audit.PolicyRevision != 1 || audit.Revision != 19 || audit.Generation != 8 {
		t.Fatalf("Reconcile = %+v, want the live counters", audit)
	}
}
