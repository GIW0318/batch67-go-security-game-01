package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-saml-attribute-filter"
)

func testSAMLFilterConfig() impl.SAMLFilterConfig {
	return impl.SAMLFilterConfig{
		MaxRules:             64,
		MaxRulesPerAttribute: 8,
		MaxValuesPerRule:     8,
		MaxAttributes:        8,
		MaxDecisions:         128,
		MaxPerSubject:        4,
		AuditBudget:          4,
	}
}

func newSAMLFilter(t *testing.T) *impl.SAMLAttributeFilter {
	t.Helper()
	return impl.NewSAMLAttributeFilter(testSAMLFilterConfig())
}

func sameValues(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func sameRule(got, want impl.Rule) bool {
	return got.RuleID == want.RuleID &&
		got.Attribute == want.Attribute &&
		got.Effect == want.Effect &&
		got.Priority == want.Priority &&
		got.Version == want.Version &&
		got.Sequence == want.Sequence &&
		got.Generation == want.Generation &&
		sameValues(got.Values, want.Values)
}

func registerRule(t *testing.T, filter *impl.SAMLAttributeFilter, spec impl.RuleSpec) impl.Rule {
	t.Helper()
	rule, err := filter.RegisterRule(spec)
	if err != nil {
		t.Fatalf("RegisterRule(%s): %v", spec.RuleID, err)
	}
	return rule
}

func reviseRule(t *testing.T, filter *impl.SAMLAttributeFilter, ruleID string, values []string, effect string, priority int) impl.Rule {
	t.Helper()
	rule, err := filter.ReviseRule(ruleID, values, effect, priority)
	if err != nil {
		t.Fatalf("ReviseRule(%s): %v", ruleID, err)
	}
	return rule
}

func filterAssertion(t *testing.T, filter *impl.SAMLAttributeFilter, spec impl.AssertionSpec) impl.Decision {
	t.Helper()
	decision, err := filter.Filter(spec)
	if err != nil {
		t.Fatalf("Filter(%s): %v", spec.AssertionID, err)
	}
	return decision
}

func TestNewSAMLFilterReportsEmptyState(t *testing.T) {
	filter := newSAMLFilter(t)
	if got := filter.Config(); got != testSAMLFilterConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, testSAMLFilterConfig())
	}
	if got := filter.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh filter", got)
	}
	if got := filter.RuleCount(); got != 0 {
		t.Fatalf("RuleCount() = %d, want 0", got)
	}
	if got := filter.Rules(); len(got) != 0 {
		t.Fatalf("Rules() = %+v, want no rule", got)
	}
	if _, ok := filter.Rule("r1"); ok {
		t.Fatal("Rule(r1) reported a rule that was never registered")
	}
	if got := filter.RulesFor("profile"); len(got) != 0 {
		t.Fatalf("RulesFor(profile) = %+v, want no rule", got)
	}
	if _, ok := filter.AttributeSummary("profile"); ok {
		t.Fatal("AttributeSummary(profile) reported an attribute without rules")
	}
	if got := filter.DecisionCount(); got != 0 {
		t.Fatalf("DecisionCount() = %d, want 0", got)
	}
	if got := filter.Decisions(); len(got) != 0 {
		t.Fatalf("Decisions() = %+v, want no decision", got)
	}
	if _, ok := filter.Decision("a1"); ok {
		t.Fatal("Decision(a1) reported a decision that was never made")
	}
	if got := filter.SubjectDecisions("s1"); len(got) != 0 {
		t.Fatalf("SubjectDecisions(s1) = %+v, want no decision", got)
	}
	if got := filter.SubjectDecisionCount("s1"); got != 0 {
		t.Fatalf("SubjectDecisionCount(s1) = %d, want 0", got)
	}
	if got := filter.LastAudit(); got != (impl.AuditReport{}) {
		t.Fatalf("LastAudit() = %+v, want a zero report", got)
	}
	stats := filter.Stats()
	if stats.Rules != 0 || stats.Attributes != 0 || stats.Decisions != 0 || stats.Accepted != 0 {
		t.Fatalf("Stats() = %+v, want an empty filter", stats)
	}
	if stats.AllowedValues != 0 || stats.DroppedValues != 0 || stats.DeniedDecisions != 0 {
		t.Fatalf("Stats() = %+v, want zero counters", stats)
	}
	if stats.Registered != 0 || stats.Revised != 0 || stats.Filters != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want zero counters", stats)
	}
	if stats.Generation != 1 {
		t.Fatalf("Stats().Generation = %d, want 1", stats.Generation)
	}
	rule := registerRule(t, filter, impl.RuleSpec{
		RuleID: "r1", Attribute: "profile", Values: []string{"basic", "premium"},
		Effect: impl.RuleAllow, Priority: 1,
	})
	wantRule := impl.Rule{
		RuleID: "r1", Attribute: "profile", Values: []string{"basic", "premium"},
		Effect: impl.RuleAllow, Priority: 1, Version: 1, Sequence: 1, Generation: 1,
	}
	if !sameRule(rule, wantRule) {
		t.Fatalf("RegisterRule(r1) = %+v, want %+v", rule, wantRule)
	}
	if got := filter.RulesFor("profile"); len(got) != 1 || !sameRule(got[0], wantRule) {
		t.Fatalf("RulesFor(profile) = %+v, want the registered rule", got)
	}
	summary, ok := filter.AttributeSummary("profile")
	if !ok {
		t.Fatal("AttributeSummary(profile) did not report the attribute")
	}
	wantSummary := impl.AttributeSummary{Attribute: "profile", Rules: 1, Allow: 1, Generation: 1}
	if summary != wantSummary {
		t.Fatalf("AttributeSummary(profile) = %+v, want %+v", summary, wantSummary)
	}
	stats = filter.Stats()
	if stats.Rules != 1 || stats.Attributes != 1 || stats.Registered != 1 {
		t.Fatalf("Stats() = %+v, want one registered rule", stats)
	}
}

func TestConfigureFilterBoundsTakeEffect(t *testing.T) {
	filter := newSAMLFilter(t)
	tight := testSAMLFilterConfig()
	tight.MaxRules = 5
	tight.MaxRulesPerAttribute = 1
	tight.MaxValuesPerRule = 2
	tight.MaxAttributes = 2
	tight.MaxDecisions = 2
	tight.MaxPerSubject = 2
	tight.AuditBudget = 1
	if err := filter.Configure(tight); err != nil {
		t.Fatalf("Configure(tight): %v", err)
	}
	if got := filter.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := filter.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	first := registerRule(t, filter, impl.RuleSpec{
		RuleID: "r1", Attribute: "profile", Values: []string{"basic"}, Effect: impl.RuleAllow, Priority: 1,
	})
	if first.Sequence != 1 || first.Generation != 2 {
		t.Fatalf("RegisterRule(r1) = %+v, want sequence 1 at generation 2", first)
	}
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r2", Attribute: "email", Values: []string{"work"}, Effect: impl.RuleAllow, Priority: 1,
	})
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r3", Attribute: "phone", Values: []string{"sms"}, Effect: impl.RuleAllow, Priority: 1,
	})
	if _, err := filter.RegisterRule(impl.RuleSpec{
		RuleID: "r4", Attribute: "profile", Values: []string{"blocked"}, Effect: impl.RuleDeny, Priority: 2,
	}); !errors.Is(err, impl.ErrAttributeLimit) {
		t.Fatalf("RegisterRule past the attribute limit = %v, want ErrAttributeLimit", err)
	}
	if _, err := filter.RegisterRule(impl.RuleSpec{
		RuleID: "r5", Attribute: "email", Values: []string{"home"}, Effect: impl.RuleDeny, Priority: 2,
	}); !errors.Is(err, impl.ErrAttributeLimit) {
		t.Fatalf("RegisterRule past the attribute limit = %v, want ErrAttributeLimit", err)
	}
	accepted := filterAssertion(t, filter, impl.AssertionSpec{
		AssertionID: "a1", SubjectID: "s1",
		Attributes: []impl.AttributeValue{{Name: "profile", Value: "basic"}},
	})
	wantAccepted := impl.Decision{
		DecisionID: accepted.DecisionID, AssertionID: "a1", SubjectID: "s1",
		Attributes: 1, Matched: 1, Allowed: 1, Accepted: true, Sequence: 4, Generation: 2,
	}
	if accepted != wantAccepted {
		t.Fatalf("Filter(a1) = %+v, want %+v", accepted, wantAccepted)
	}
	dropped := filterAssertion(t, filter, impl.AssertionSpec{
		AssertionID: "a2", SubjectID: "s2",
		Attributes: []impl.AttributeValue{{Name: "profile", Value: "premium"}},
	})
	if dropped.Dropped != 1 || dropped.Accepted {
		t.Fatalf("Filter(a2) = %+v, want one dropped value and a rejected assertion", dropped)
	}
	if _, err := filter.Filter(impl.AssertionSpec{
		AssertionID: "a3", SubjectID: "s2",
		Attributes: []impl.AttributeValue{{Name: "profile", Value: "basic"}},
	}); !errors.Is(err, impl.ErrDecisionLimit) {
		t.Fatalf("Filter past the decision limit = %v, want ErrDecisionLimit", err)
	}
	stats := filter.Stats()
	if stats.Rules != 3 || stats.Filters != 2 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want three rules, two filters and three rejections", stats)
	}
	wide := testSAMLFilterConfig()
	if err := filter.Configure(wide); err != nil {
		t.Fatalf("Configure(wide): %v", err)
	}
	if got := filter.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after the second reconfiguration", got)
	}
	continued := filterAssertion(t, filter, impl.AssertionSpec{
		AssertionID: "a3", SubjectID: "s3",
		Attributes: []impl.AttributeValue{{Name: "profile", Value: "basic"}},
	})
	if !continued.Accepted || continued.Generation != 3 || continued.Sequence != 6 {
		t.Fatalf("Filter(a3) = %+v, want an accepted decision at generation 3", continued)
	}
	if got := filter.DecisionCount(); got != 3 {
		t.Fatalf("DecisionCount() = %d, want 3", got)
	}
}

func TestConfigureFilterRejectsInvalidBounds(t *testing.T) {
	filter := newSAMLFilter(t)
	base := filter.Config()
	invalid := []impl.SAMLFilterConfig{
		{MaxRules: 0, MaxRulesPerAttribute: 8, MaxValuesPerRule: 8, MaxAttributes: 8, MaxDecisions: 128, MaxPerSubject: 4, AuditBudget: 4},
		{MaxRules: 64, MaxRulesPerAttribute: 0, MaxValuesPerRule: 8, MaxAttributes: 8, MaxDecisions: 128, MaxPerSubject: 4, AuditBudget: 4},
		{MaxRules: 64, MaxRulesPerAttribute: 8, MaxValuesPerRule: 0, MaxAttributes: 8, MaxDecisions: 128, MaxPerSubject: 4, AuditBudget: 4},
		{MaxRules: 64, MaxRulesPerAttribute: 8, MaxValuesPerRule: 8, MaxAttributes: 0, MaxDecisions: 128, MaxPerSubject: 4, AuditBudget: 4},
		{MaxRules: 64, MaxRulesPerAttribute: 8, MaxValuesPerRule: 8, MaxAttributes: 8, MaxDecisions: 0, MaxPerSubject: 4, AuditBudget: 4},
		{MaxRules: 64, MaxRulesPerAttribute: 8, MaxValuesPerRule: 8, MaxAttributes: 8, MaxDecisions: 128, MaxPerSubject: 0, AuditBudget: 4},
		{MaxRules: 64, MaxRulesPerAttribute: 8, MaxValuesPerRule: 8, MaxAttributes: 8, MaxDecisions: 128, MaxPerSubject: 4, AuditBudget: 0},
	}
	for i, cfg := range invalid {
		if err := filter.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := filter.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := filter.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
	if got := filter.Stats().Generation; got != 1 {
		t.Fatalf("Stats().Generation after rejected bounds = %d, want 1", got)
	}
}

func TestRegisterRuleValidatesRule(t *testing.T) {
	filter := newSAMLFilter(t)
	rule := registerRule(t, filter, impl.RuleSpec{
		RuleID: "r1", Attribute: "profile", Values: []string{"basic", "premium"},
		Effect: impl.RuleAllow, Priority: 1,
	})
	wantRule := impl.Rule{
		RuleID: "r1", Attribute: "profile", Values: []string{"basic", "premium"},
		Effect: impl.RuleAllow, Priority: 1, Version: 1, Sequence: 1, Generation: 1,
	}
	if !sameRule(rule, wantRule) {
		t.Fatalf("RegisterRule(r1) = %+v, want %+v", rule, wantRule)
	}
	if _, err := filter.RegisterRule(impl.RuleSpec{
		RuleID: "r1", Attribute: "email", Values: []string{"work"}, Effect: impl.RuleAllow, Priority: 1,
	}); !errors.Is(err, impl.ErrRuleExists) {
		t.Fatalf("duplicate RegisterRule(r1) = %v, want ErrRuleExists", err)
	}
	invalid := []impl.RuleSpec{
		{RuleID: "", Attribute: "profile", Values: []string{"basic"}, Effect: impl.RuleAllow, Priority: 2},
		{RuleID: "r2", Attribute: "", Values: []string{"basic"}, Effect: impl.RuleAllow, Priority: 2},
		{RuleID: "r3", Attribute: "profile", Values: nil, Effect: impl.RuleAllow, Priority: 2},
		{RuleID: "r4", Attribute: "profile", Values: []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"}, Effect: impl.RuleAllow, Priority: 2},
		{RuleID: "r5", Attribute: "profile", Values: []string{"basic", ""}, Effect: impl.RuleAllow, Priority: 2},
		{RuleID: "r6", Attribute: "profile", Values: []string{"basic", "basic"}, Effect: impl.RuleAllow, Priority: 2},
		{RuleID: "r7", Attribute: "profile", Values: []string{"basic"}, Effect: "audit", Priority: 2},
		{RuleID: "r8", Attribute: "profile", Values: []string{"basic"}, Effect: impl.RuleAllow, Priority: 0},
	}
	for i, spec := range invalid {
		if _, err := filter.RegisterRule(spec); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("RegisterRule(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	stats := filter.Stats()
	if stats.Rules != 1 || stats.Registered != 1 || stats.Rejected != 9 {
		t.Fatalf("Stats() = %+v, want one rule and nine rejections", stats)
	}
	if got := filter.RuleCount(); got != 1 {
		t.Fatalf("RuleCount() = %d, want 1", got)
	}
	if got := filter.Rules(); len(got) != 1 || !sameRule(got[0], wantRule) {
		t.Fatalf("Rules() = %+v, want the registered rule", got)
	}
}

func TestRegisterRuleRejectsConflictingPriority(t *testing.T) {
	filter := newSAMLFilter(t)
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r1", Attribute: "profile", Values: []string{"basic"}, Effect: impl.RuleAllow, Priority: 1,
	})
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r2", Attribute: "profile", Values: []string{"premium"}, Effect: impl.RuleDeny, Priority: 2,
	})
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r3", Attribute: "profile", Values: []string{"gold"}, Effect: impl.RuleAllow, Priority: 3,
	})
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r4", Attribute: "email", Values: []string{"work"}, Effect: impl.RuleAllow, Priority: 1,
	})
	if _, err := filter.RegisterRule(impl.RuleSpec{
		RuleID: "r5", Attribute: "profile", Values: []string{"vip"}, Effect: impl.RuleAllow, Priority: 2,
	}); !errors.Is(err, impl.ErrRuleConflict) {
		t.Fatalf("RegisterRule with a taken priority = %v, want ErrRuleConflict", err)
	}
	revised := reviseRule(t, filter, "r2", []string{"premium"}, impl.RuleDeny, 4)
	if revised.Version != 2 || revised.Priority != 4 || revised.Sequence != 5 {
		t.Fatalf("ReviseRule(r2) = %+v, want version 2 at priority 4", revised)
	}
	if _, err := filter.ReviseRule("r2", []string{"premium"}, impl.RuleDeny, 1); !errors.Is(err, impl.ErrRuleConflict) {
		t.Fatalf("ReviseRule onto a taken priority = %v, want ErrRuleConflict", err)
	}
	if _, err := filter.ReviseRule("r1", nil, impl.RuleAllow, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ReviseRule without values = %v, want ErrInvalidArgument", err)
	}
	if _, err := filter.ReviseRule("r1", []string{"basic"}, "block", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ReviseRule with an unknown effect = %v, want ErrInvalidArgument", err)
	}
	if _, err := filter.ReviseRule("r1", []string{"basic"}, impl.RuleAllow, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ReviseRule with priority zero = %v, want ErrInvalidArgument", err)
	}
	stats := filter.Stats()
	if stats.Registered != 4 || stats.Revised != 1 || stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want four rules, one revision and five rejections", stats)
	}
	stored, ok := filter.Rule("r2")
	if !ok || stored.Version != 2 || stored.Priority != 4 {
		t.Fatalf("Rule(r2) = %+v/%v, want the revised rule", stored, ok)
	}
}

func TestRulesForAttributeFollowPriority(t *testing.T) {
	filter := newSAMLFilter(t)
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r1", Attribute: "profile", Values: []string{"gold"}, Effect: impl.RuleAllow, Priority: 3,
	})
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r2", Attribute: "profile", Values: []string{"blocked"}, Effect: impl.RuleDeny, Priority: 1,
	})
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r3", Attribute: "profile", Values: []string{"basic", "premium"}, Effect: impl.RuleAllow, Priority: 2,
	})
	ordered := filter.RulesFor("profile")
	if len(ordered) != 3 {
		t.Fatalf("RulesFor(profile) has %d rules, want 3", len(ordered))
	}
	if ordered[0].RuleID != "r2" || ordered[1].RuleID != "r3" || ordered[2].RuleID != "r1" {
		t.Fatalf("RulesFor(profile) = %+v, want r2 then r3 then r1", ordered)
	}
	registered := filter.Rules()
	if len(registered) != 3 {
		t.Fatalf("Rules() has %d rules, want 3", len(registered))
	}
	if registered[0].RuleID != "r1" || registered[1].RuleID != "r2" || registered[2].RuleID != "r3" {
		t.Fatalf("Rules() = %+v, want registration order r1 then r2 then r3", registered)
	}
	summary, ok := filter.AttributeSummary("profile")
	if !ok {
		t.Fatal("AttributeSummary(profile) did not report the attribute")
	}
	wantSummary := impl.AttributeSummary{Attribute: "profile", Rules: 3, Allow: 2, Deny: 1, Generation: 1}
	if summary != wantSummary {
		t.Fatalf("AttributeSummary(profile) = %+v, want %+v", summary, wantSummary)
	}
	if got := filter.RulesFor("email"); len(got) != 0 {
		t.Fatalf("RulesFor(email) = %+v, want no rule", got)
	}
	if _, ok := filter.AttributeSummary("email"); ok {
		t.Fatal("AttributeSummary(email) reported an attribute without rules")
	}
	stored, ok := filter.Rule("r2")
	if !ok || !sameValues(stored.Values, []string{"blocked"}) || stored.Effect != impl.RuleDeny {
		t.Fatalf("Rule(r2) = %+v/%v, want the deny rule", stored, ok)
	}
}

func TestFilterAllowsDeniesAndDropsValues(t *testing.T) {
	filter := newSAMLFilter(t)
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r1", Attribute: "profile", Values: []string{"basic", "premium"}, Effect: impl.RuleAllow, Priority: 1,
	})
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r2", Attribute: "profile", Values: []string{"blocked"}, Effect: impl.RuleDeny, Priority: 2,
	})
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r3", Attribute: "email", Values: []string{"work"}, Effect: impl.RuleAllow, Priority: 1,
	})
	decision := filterAssertion(t, filter, impl.AssertionSpec{
		AssertionID: "a1",
		SubjectID:   "s1",
		Attributes: []impl.AttributeValue{
			{Name: "profile", Value: "basic"},
			{Name: "profile", Value: "blocked"},
			{Name: "email", Value: "work"},
			{Name: "phone", Value: "123"},
		},
	})
	if decision.DecisionID == "" {
		t.Fatal("Filter(a1) reported an empty decision identifier")
	}
	if decision.Attributes != 4 || decision.Matched != 3 || decision.Allowed != 2 {
		t.Fatalf("Filter(a1) = %+v, want four attributes with three matches and two allowed", decision)
	}
	if decision.Denied != 1 || decision.Dropped != 1 || decision.Accepted {
		t.Fatalf("Filter(a1) = %+v, want one denied and one dropped value with a rejected assertion", decision)
	}
	if decision.Sequence != 4 || decision.Generation != 1 {
		t.Fatalf("Filter(a1) = %+v, want sequence 4 at generation 1", decision)
	}
	accepted := filterAssertion(t, filter, impl.AssertionSpec{
		AssertionID: "a2",
		SubjectID:   "s2",
		Attributes:  []impl.AttributeValue{{Name: "email", Value: "work"}},
	})
	if accepted.Attributes != 1 || accepted.Matched != 1 || accepted.Allowed != 1 {
		t.Fatalf("Filter(a2) = %+v, want one allowed value", accepted)
	}
	if !accepted.Accepted || accepted.Sequence != 5 {
		t.Fatalf("Filter(a2) = %+v, want an accepted decision at sequence 5", accepted)
	}
	dropped := filterAssertion(t, filter, impl.AssertionSpec{
		AssertionID: "a3",
		SubjectID:   "s3",
		Attributes:  []impl.AttributeValue{{Name: "profile", Value: "gold"}},
	})
	if dropped.Dropped != 1 || dropped.Accepted || dropped.Sequence != 6 {
		t.Fatalf("Filter(a3) = %+v, want one dropped value at sequence 6", dropped)
	}
	if got := filter.DecisionCount(); got != 3 {
		t.Fatalf("DecisionCount() = %d, want 3", got)
	}
	decisions := filter.Decisions()
	if len(decisions) != 3 || decisions[0].AssertionID != "a1" || decisions[1].AssertionID != "a2" || decisions[2].AssertionID != "a3" {
		t.Fatalf("Decisions() = %+v, want a1 then a2 then a3", decisions)
	}
	if got := filter.SubjectDecisions("s1"); len(got) != 1 || got[0] != decision {
		t.Fatalf("SubjectDecisions(s1) = %+v, want the first decision", got)
	}
	if got := filter.SubjectDecisionCount("s1"); got != 1 {
		t.Fatalf("SubjectDecisionCount(s1) = %d, want 1", got)
	}
	if got := filter.SubjectDecisionCount("s9"); got != 0 {
		t.Fatalf("SubjectDecisionCount(s9) = %d, want 0", got)
	}
	stats := filter.Stats()
	if stats.Rules != 3 || stats.Attributes != 2 || stats.Decisions != 3 || stats.Accepted != 1 {
		t.Fatalf("Stats() = %+v, want three rules over two attributes and one accepted decision", stats)
	}
	if stats.DeniedDecisions != 1 || stats.AllowedValues != 3 || stats.DroppedValues != 2 || stats.Filters != 3 {
		t.Fatalf("Stats() = %+v, want one denied decision, three allowed values and two dropped values", stats)
	}
}

func TestFilterRejectsInvalidAssertion(t *testing.T) {
	filter := newSAMLFilter(t)
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r1", Attribute: "profile", Values: []string{"basic"}, Effect: impl.RuleAllow, Priority: 1,
	})
	invalid := []impl.AssertionSpec{
		{AssertionID: "", SubjectID: "s1", Attributes: []impl.AttributeValue{{Name: "profile", Value: "basic"}}},
		{AssertionID: "a1", SubjectID: "", Attributes: []impl.AttributeValue{{Name: "profile", Value: "basic"}}},
		{AssertionID: "a2", SubjectID: "s1"},
		{AssertionID: "a3", SubjectID: "s1", Attributes: []impl.AttributeValue{
			{Name: "a", Value: "1"}, {Name: "b", Value: "1"}, {Name: "c", Value: "1"}, {Name: "d", Value: "1"},
			{Name: "e", Value: "1"}, {Name: "f", Value: "1"}, {Name: "g", Value: "1"}, {Name: "h", Value: "1"},
			{Name: "i", Value: "1"},
		}},
		{AssertionID: "a4", SubjectID: "s1", Attributes: []impl.AttributeValue{{Name: "", Value: "basic"}}},
		{AssertionID: "a5", SubjectID: "s1", Attributes: []impl.AttributeValue{{Name: "profile", Value: ""}}},
		{AssertionID: "a6", SubjectID: "s1", Attributes: []impl.AttributeValue{
			{Name: "profile", Value: "basic"}, {Name: "profile", Value: "basic"},
		}},
	}
	for i, spec := range invalid {
		if _, err := filter.Filter(spec); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Filter(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	filterAssertion(t, filter, impl.AssertionSpec{
		AssertionID: "a1",
		SubjectID:   "s1",
		Attributes:  []impl.AttributeValue{{Name: "profile", Value: "basic"}},
	})
	if _, err := filter.Filter(impl.AssertionSpec{
		AssertionID: "a1",
		SubjectID:   "s1",
		Attributes:  []impl.AttributeValue{{Name: "profile", Value: "basic"}},
	}); !errors.Is(err, impl.ErrAssertionSeen) {
		t.Fatalf("duplicate Filter(a1) = %v, want ErrAssertionSeen", err)
	}
	stats := filter.Stats()
	if stats.Decisions != 1 || stats.Filters != 1 || stats.Rejected != 8 {
		t.Fatalf("Stats() = %+v, want one decision and eight rejections", stats)
	}
	if got := filter.DecisionCount(); got != 1 {
		t.Fatalf("DecisionCount() = %d, want 1", got)
	}
}

func TestFilterRecordsDecisionOnce(t *testing.T) {
	filter := newSAMLFilter(t)
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r1", Attribute: "profile", Values: []string{"basic"}, Effect: impl.RuleAllow, Priority: 1,
	})
	decision := filterAssertion(t, filter, impl.AssertionSpec{
		AssertionID: "a1",
		SubjectID:   "s1",
		Attributes:  []impl.AttributeValue{{Name: "profile", Value: "basic"}},
	})
	wantDecision := impl.Decision{
		DecisionID: decision.DecisionID, AssertionID: "a1", SubjectID: "s1",
		Attributes: 1, Matched: 1, Allowed: 1, Accepted: true, Sequence: 2, Generation: 1,
	}
	if decision != wantDecision {
		t.Fatalf("Filter(a1) = %+v, want %+v", decision, wantDecision)
	}
	if _, err := filter.Filter(impl.AssertionSpec{
		AssertionID: "a1",
		SubjectID:   "s1",
		Attributes:  []impl.AttributeValue{{Name: "profile", Value: "basic"}},
	}); !errors.Is(err, impl.ErrAssertionSeen) {
		t.Fatalf("repeated Filter(a1) = %v, want ErrAssertionSeen", err)
	}
	stored, ok := filter.Decision("a1")
	if !ok || stored != decision {
		t.Fatalf("Decision(a1) = %+v/%v, want the first decision", stored, ok)
	}
	if got := filter.DecisionCount(); got != 1 {
		t.Fatalf("DecisionCount() = %d, want 1", got)
	}
	stats := filter.Stats()
	if stats.Decisions != 1 || stats.Accepted != 1 || stats.Filters != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one accepted decision and one rejection", stats)
	}
}

func TestSubjectDecisionIndex(t *testing.T) {
	filter := newSAMLFilter(t)
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r1", Attribute: "profile", Values: []string{"basic"}, Effect: impl.RuleAllow, Priority: 1,
	})
	for i := 0; i < 4; i++ {
		filterAssertion(t, filter, impl.AssertionSpec{
			AssertionID: fmt.Sprintf("a%d", i),
			SubjectID:   "s1",
			Attributes:  []impl.AttributeValue{{Name: "profile", Value: "basic"}},
		})
	}
	if _, err := filter.Filter(impl.AssertionSpec{
		AssertionID: "a4",
		SubjectID:   "s1",
		Attributes:  []impl.AttributeValue{{Name: "profile", Value: "basic"}},
	}); !errors.Is(err, impl.ErrSubjectLimit) {
		t.Fatalf("Filter past the subject limit = %v, want ErrSubjectLimit", err)
	}
	decisions := filter.SubjectDecisions("s1")
	if len(decisions) != 4 {
		t.Fatalf("SubjectDecisions(s1) has %d decisions, want 4", len(decisions))
	}
	for i, decision := range decisions {
		if decision.AssertionID != fmt.Sprintf("a%d", i) {
			t.Fatalf("SubjectDecisions(s1) = %+v, want a0 through a3", decisions)
		}
	}
	if got := filter.SubjectDecisionCount("s1"); got != 4 {
		t.Fatalf("SubjectDecisionCount(s1) = %d, want 4", got)
	}
	other := filterAssertion(t, filter, impl.AssertionSpec{
		AssertionID: "a5",
		SubjectID:   "s2",
		Attributes:  []impl.AttributeValue{{Name: "profile", Value: "basic"}},
	})
	if other.SubjectID != "s2" || other.Sequence != 6 {
		t.Fatalf("Filter(a5) = %+v, want subject s2 at sequence 6", other)
	}
	if got := filter.SubjectDecisions("s2"); len(got) != 1 || got[0] != other {
		t.Fatalf("SubjectDecisions(s2) = %+v, want the fifth decision", got)
	}
	stats := filter.Stats()
	if stats.Decisions != 5 || stats.Filters != 5 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want five decisions and one rejection", stats)
	}
}

func TestRuleAndDecisionQuotas(t *testing.T) {
	perAttribute := testSAMLFilterConfig()
	perAttribute.MaxRulesPerAttribute = 2
	perAttribute.MaxRules = 10
	first := impl.NewSAMLAttributeFilter(perAttribute)
	registerRule(t, first, impl.RuleSpec{
		RuleID: "r1", Attribute: "profile", Values: []string{"basic"}, Effect: impl.RuleAllow, Priority: 1,
	})
	registerRule(t, first, impl.RuleSpec{
		RuleID: "r2", Attribute: "profile", Values: []string{"gold"}, Effect: impl.RuleAllow, Priority: 2,
	})
	if _, err := first.RegisterRule(impl.RuleSpec{
		RuleID: "r3", Attribute: "profile", Values: []string{"vip"}, Effect: impl.RuleAllow, Priority: 3,
	}); !errors.Is(err, impl.ErrAttributeLimit) {
		t.Fatalf("RegisterRule past the attribute limit = %v, want ErrAttributeLimit", err)
	}
	registerRule(t, first, impl.RuleSpec{
		RuleID: "r4", Attribute: "email", Values: []string{"work"}, Effect: impl.RuleAllow, Priority: 1,
	})
	if got := first.Stats().Rules; got != 3 {
		t.Fatalf("Stats().Rules = %d, want 3", got)
	}

	global := testSAMLFilterConfig()
	global.MaxRules = 2
	global.MaxRulesPerAttribute = 2
	second := impl.NewSAMLAttributeFilter(global)
	registerRule(t, second, impl.RuleSpec{
		RuleID: "r1", Attribute: "profile", Values: []string{"basic"}, Effect: impl.RuleAllow, Priority: 1,
	})
	registerRule(t, second, impl.RuleSpec{
		RuleID: "r2", Attribute: "email", Values: []string{"work"}, Effect: impl.RuleAllow, Priority: 1,
	})
	if _, err := second.RegisterRule(impl.RuleSpec{
		RuleID: "r3", Attribute: "phone", Values: []string{"sms"}, Effect: impl.RuleAllow, Priority: 1,
	}); !errors.Is(err, impl.ErrRuleLimit) {
		t.Fatalf("RegisterRule past the rule limit = %v, want ErrRuleLimit", err)
	}

	decisions := testSAMLFilterConfig()
	decisions.MaxDecisions = 3
	decisions.MaxPerSubject = 2
	third := impl.NewSAMLAttributeFilter(decisions)
	registerRule(t, third, impl.RuleSpec{
		RuleID: "r1", Attribute: "profile", Values: []string{"basic"}, Effect: impl.RuleAllow, Priority: 1,
	})
	filterAssertion(t, third, impl.AssertionSpec{
		AssertionID: "a1", SubjectID: "s1",
		Attributes: []impl.AttributeValue{{Name: "profile", Value: "basic"}},
	})
	filterAssertion(t, third, impl.AssertionSpec{
		AssertionID: "a2", SubjectID: "s1",
		Attributes: []impl.AttributeValue{{Name: "profile", Value: "basic"}},
	})
	filterAssertion(t, third, impl.AssertionSpec{
		AssertionID: "a3", SubjectID: "s2",
		Attributes: []impl.AttributeValue{{Name: "profile", Value: "basic"}},
	})
	if _, err := third.Filter(impl.AssertionSpec{
		AssertionID: "a4", SubjectID: "s3",
		Attributes: []impl.AttributeValue{{Name: "profile", Value: "basic"}},
	}); !errors.Is(err, impl.ErrDecisionLimit) {
		t.Fatalf("Filter past the decision limit = %v, want ErrDecisionLimit", err)
	}
	if got := third.Stats().Decisions; got != 3 {
		t.Fatalf("Stats().Decisions = %d, want 3", got)
	}

	perSubject := testSAMLFilterConfig()
	perSubject.MaxPerSubject = 1
	fourth := impl.NewSAMLAttributeFilter(perSubject)
	registerRule(t, fourth, impl.RuleSpec{
		RuleID: "r1", Attribute: "profile", Values: []string{"basic"}, Effect: impl.RuleAllow, Priority: 1,
	})
	filterAssertion(t, fourth, impl.AssertionSpec{
		AssertionID: "a1", SubjectID: "s1",
		Attributes: []impl.AttributeValue{{Name: "profile", Value: "basic"}},
	})
	if _, err := fourth.Filter(impl.AssertionSpec{
		AssertionID: "a2", SubjectID: "s1",
		Attributes: []impl.AttributeValue{{Name: "profile", Value: "basic"}},
	}); !errors.Is(err, impl.ErrSubjectLimit) {
		t.Fatalf("Filter past the subject limit = %v, want ErrSubjectLimit", err)
	}
}

func TestAuditStaysWithinBudget(t *testing.T) {
	cfg := testSAMLFilterConfig()
	cfg.MaxRules = 100
	cfg.MaxRulesPerAttribute = 8
	cfg.MaxValuesPerRule = 8
	cfg.MaxAttributes = 8
	cfg.MaxDecisions = 100
	cfg.MaxPerSubject = 2
	cfg.AuditBudget = 16
	filter := impl.NewSAMLAttributeFilter(cfg)
	for i := 0; i < 40; i++ {
		registerRule(t, filter, impl.RuleSpec{
			RuleID:    fmt.Sprintf("rule-%02d", i),
			Attribute: fmt.Sprintf("attr-%02d", i),
			Values:    []string{"v"},
			Effect:    impl.RuleAllow,
			Priority:  1,
		})
	}
	if got := filter.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration() = %d, want 2", got)
	}
	if got := filter.Generation(); got != 2 {
		t.Fatalf("Generation() after rotation = %d, want 2", got)
	}
	examined := 0
	rounds := 0
	var last impl.AuditReport
	for examined < 40 && rounds < 8 {
		report, err := filter.Audit()
		if err != nil {
			t.Fatalf("Audit round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.AuditBudget {
			t.Fatalf("Audit round %d examined %d entries, want at most %d", rounds, report.Examined, cfg.AuditBudget)
		}
		if report.Repaired != report.Examined || report.Retained != 0 {
			t.Fatalf("Audit round %d = %+v, want every stale entry rebuilt", rounds, report)
		}
		if report.BudgetLeft != cfg.AuditBudget-report.Examined {
			t.Fatalf("Audit round %d left %d entries of budget, want %d", rounds, report.BudgetLeft, cfg.AuditBudget-report.Examined)
		}
		if report.Generation != 2 {
			t.Fatalf("Audit round %d generation = %d, want 2", rounds, report.Generation)
		}
		examined += report.Examined
		rounds++
		last = report
	}
	if examined != 40 {
		t.Fatalf("audited %d entries over %d passes, want 40", examined, rounds)
	}
	if rounds < 3 {
		t.Fatalf("40 entries were audited in %d passes, want at least 3 bounded passes", rounds)
	}
	if got := filter.LastAudit(); got != last {
		t.Fatalf("LastAudit() = %+v, want the latest pass %+v", got, last)
	}
	if got := filter.Stats().Repaired; got != 40 {
		t.Fatalf("Stats().Repaired = %d, want 40", got)
	}
	summary, ok := filter.AttributeSummary("attr-00")
	if !ok {
		t.Fatal("AttributeSummary(attr-00) did not report the attribute")
	}
	wantSummary := impl.AttributeSummary{Attribute: "attr-00", Rules: 1, Allow: 1, Generation: 2}
	if summary != wantSummary {
		t.Fatalf("AttributeSummary(attr-00) = %+v, want %+v", summary, wantSummary)
	}
}

func TestSnapshotRestoresFilter(t *testing.T) {
	filter := newSAMLFilter(t)
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r1", Attribute: "profile", Values: []string{"basic", "premium"}, Effect: impl.RuleAllow, Priority: 1,
	})
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r2", Attribute: "profile", Values: []string{"blocked"}, Effect: impl.RuleDeny, Priority: 2,
	})
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r3", Attribute: "email", Values: []string{"work"}, Effect: impl.RuleAllow, Priority: 1,
	})
	accepted := filterAssertion(t, filter, impl.AssertionSpec{
		AssertionID: "a1", SubjectID: "s1",
		Attributes: []impl.AttributeValue{
			{Name: "profile", Value: "basic"},
			{Name: "email", Value: "work"},
		},
	})
	denied := filterAssertion(t, filter, impl.AssertionSpec{
		AssertionID: "a2", SubjectID: "s1",
		Attributes: []impl.AttributeValue{{Name: "profile", Value: "blocked"}},
	})
	data, err := filter.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewSAMLAttributeFilter(impl.SAMLFilterConfig{
		MaxRules:             1,
		MaxRulesPerAttribute: 1,
		MaxValuesPerRule:     1,
		MaxAttributes:        1,
		MaxDecisions:         1,
		MaxPerSubject:        1,
		AuditBudget:          1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != testSAMLFilterConfig() {
		t.Fatalf("Config() after restore = %+v, want the checkpointed bounds", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.RuleCount(); got != 3 {
		t.Fatalf("RuleCount() after restore = %d, want 3", got)
	}
	ordered := fresh.RulesFor("profile")
	if len(ordered) != 2 || ordered[0].RuleID != "r1" || ordered[1].RuleID != "r2" {
		t.Fatalf("RulesFor(profile) after restore = %+v, want r1 then r2", ordered)
	}
	stored, ok := fresh.Decision("a1")
	if !ok || stored != accepted {
		t.Fatalf("Decision(a1) after restore = %+v/%v, want the checkpointed decision", stored, ok)
	}
	second, ok := fresh.Decision("a2")
	if !ok || second != denied || second.Accepted {
		t.Fatalf("Decision(a2) after restore = %+v/%v, want the denied decision", second, ok)
	}
	if got := fresh.SubjectDecisionCount("s1"); got != 2 {
		t.Fatalf("SubjectDecisionCount(s1) after restore = %d, want 2", got)
	}
	stats := fresh.Stats()
	if stats.Rules != 3 || stats.Decisions != 2 || stats.Filters != 2 {
		t.Fatalf("Stats() after restore = %+v, want three rules and two decisions", stats)
	}
	registerRule(t, fresh, impl.RuleSpec{
		RuleID: "r4", Attribute: "phone", Values: []string{"mobile"}, Effect: impl.RuleAllow, Priority: 1,
	})
	continued := filterAssertion(t, fresh, impl.AssertionSpec{
		AssertionID: "a3", SubjectID: "s2",
		Attributes: []impl.AttributeValue{{Name: "phone", Value: "mobile"}},
	})
	if !continued.Accepted || continued.Sequence != 7 || continued.Generation != 1 {
		t.Fatalf("Filter(a3) after restore = %+v, want an accepted decision at sequence 7", continued)
	}
	if got := fresh.DecisionCount(); got != 3 {
		t.Fatalf("DecisionCount() after restore = %d, want 3", got)
	}
	payloads := [][]byte{
		nil,
		{},
		[]byte("not-a-snapshot"),
		data[:len(data)/2],
		append(append([]byte{}, data...), 0),
	}
	for i, payload := range payloads {
		if err := fresh.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d) = %v, want ErrBadSnapshot", i, err)
		}
		if got := fresh.RuleCount(); got != 4 {
			t.Fatalf("RuleCount() after payload %d = %d, want 4", i, got)
		}
		if got := fresh.DecisionCount(); got != 3 {
			t.Fatalf("DecisionCount() after payload %d = %d, want 3", i, got)
		}
		if got := fresh.Generation(); got != 1 {
			t.Fatalf("Generation() after payload %d = %d, want 1", i, got)
		}
	}
}

func TestReviseRuleUpdatesIndex(t *testing.T) {
	filter := newSAMLFilter(t)
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r1", Attribute: "profile", Values: []string{"basic"}, Effect: impl.RuleAllow, Priority: 1,
	})
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r2", Attribute: "email", Values: []string{"work"}, Effect: impl.RuleAllow, Priority: 1,
	})
	original := filterAssertion(t, filter, impl.AssertionSpec{
		AssertionID: "a1", SubjectID: "s1",
		Attributes: []impl.AttributeValue{{Name: "profile", Value: "basic"}},
	})
	if !original.Accepted {
		t.Fatalf("Filter(a1) = %+v, want an accepted decision", original)
	}
	revised := reviseRule(t, filter, "r1", []string{"premium"}, impl.RuleDeny, 2)
	if revised.Version != 2 || revised.Sequence != 4 || revised.Effect != impl.RuleDeny || revised.Priority != 2 {
		t.Fatalf("ReviseRule(r1) = %+v, want version 2 at priority 2", revised)
	}
	dropped := filterAssertion(t, filter, impl.AssertionSpec{
		AssertionID: "a2", SubjectID: "s2",
		Attributes: []impl.AttributeValue{{Name: "profile", Value: "basic"}},
	})
	if dropped.Dropped != 1 || dropped.Accepted {
		t.Fatalf("Filter(a2) = %+v, want the old value to be dropped", dropped)
	}
	denied := filterAssertion(t, filter, impl.AssertionSpec{
		AssertionID: "a3", SubjectID: "s3",
		Attributes: []impl.AttributeValue{{Name: "profile", Value: "premium"}},
	})
	if denied.Denied != 1 || denied.Accepted {
		t.Fatalf("Filter(a3) = %+v, want the revised value to be denied", denied)
	}
	ordered := filter.RulesFor("profile")
	if len(ordered) != 1 || ordered[0].RuleID != "r1" {
		t.Fatalf("RulesFor(profile) = %+v, want only the revised rule", ordered)
	}
	if !sameValues(ordered[0].Values, []string{"premium"}) || ordered[0].Effect != impl.RuleDeny {
		t.Fatalf("RulesFor(profile) = %+v, want the revised values and effect", ordered)
	}
	summary, ok := filter.AttributeSummary("profile")
	if !ok {
		t.Fatal("AttributeSummary(profile) did not report the attribute")
	}
	wantSummary := impl.AttributeSummary{Attribute: "profile", Rules: 1, Deny: 1, Generation: 1}
	if summary != wantSummary {
		t.Fatalf("AttributeSummary(profile) = %+v, want %+v", summary, wantSummary)
	}
	stored, ok := filter.Decision("a1")
	if !ok || stored != original {
		t.Fatalf("Decision(a1) after revision = %+v/%v, want the first decision to stand", stored, ok)
	}
	reversed := reviseRule(t, filter, "r1", []string{"premium"}, impl.RuleAllow, 2)
	if reversed.Version != 3 {
		t.Fatalf("second ReviseRule(r1) = %+v, want version 3", reversed)
	}
	accepted := filterAssertion(t, filter, impl.AssertionSpec{
		AssertionID: "a4", SubjectID: "s4",
		Attributes: []impl.AttributeValue{{Name: "profile", Value: "premium"}},
	})
	if !accepted.Accepted || accepted.Allowed != 1 {
		t.Fatalf("Filter(a4) = %+v, want the revised allow rule to accept", accepted)
	}
	if _, err := filter.ReviseRule("ghost", []string{"premium"}, impl.RuleAllow, 2); !errors.Is(err, impl.ErrRuleMissing) {
		t.Fatalf("ReviseRule of an unknown rule = %v, want ErrRuleMissing", err)
	}
	stats := filter.Stats()
	if stats.Revised != 2 || stats.Rejected != 1 || stats.Decisions != 4 {
		t.Fatalf("Stats() = %+v, want two revisions and four decisions", stats)
	}
}

func TestParallelFiltersForSeparateAssertions(t *testing.T) {
	filter := newSAMLFilter(t)
	registerRule(t, filter, impl.RuleSpec{
		RuleID: "r1", Attribute: "profile", Values: []string{"basic"}, Effect: impl.RuleAllow, Priority: 1,
	})
	const assertions = 6
	var wg sync.WaitGroup
	results := make(chan impl.Decision, assertions)
	failures := make(chan error, assertions)
	for i := 0; i < assertions; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			decision, err := filter.Filter(impl.AssertionSpec{
				AssertionID: fmt.Sprintf("assertion-%d", index),
				SubjectID:   fmt.Sprintf("subject-%d", index),
				Attributes:  []impl.AttributeValue{{Name: "profile", Value: "basic"}},
			})
			if err != nil {
				failures <- err
				return
			}
			results <- decision
		}(i)
	}
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Fatalf("Filter: %v", err)
	}
	seen := make(map[string]bool)
	for decision := range results {
		if decision.DecisionID == "" {
			t.Fatalf("parallel decision = %+v, want a decision identifier", decision)
		}
		if !decision.Accepted || decision.Matched != 1 || decision.Allowed != 1 {
			t.Fatalf("parallel decision = %+v, want one allowed value", decision)
		}
		if seen[decision.AssertionID] {
			t.Fatalf("duplicate decision for assertion %s", decision.AssertionID)
		}
		seen[decision.AssertionID] = true
	}
	if len(seen) != assertions {
		t.Fatalf("collected %d decisions, want %d", len(seen), assertions)
	}
	if got := filter.DecisionCount(); got != assertions {
		t.Fatalf("DecisionCount() = %d, want %d", got, assertions)
	}
	if got := filter.Stats().Filters; got != assertions {
		t.Fatalf("Stats().Filters = %d, want %d", got, assertions)
	}
	if got := filter.Stats().Rejected; got != 0 {
		t.Fatalf("Stats().Rejected = %d, want 0", got)
	}
	for i := 0; i < assertions; i++ {
		if got := filter.SubjectDecisionCount(fmt.Sprintf("subject-%d", i)); got != 1 {
			t.Fatalf("SubjectDecisionCount(subject-%d) = %d, want 1", i, got)
		}
	}
	summary, ok := filter.AttributeSummary("profile")
	if !ok {
		t.Fatal("AttributeSummary(profile) did not report the attribute")
	}
	wantSummary := impl.AttributeSummary{Attribute: "profile", Rules: 1, Allow: 1, Generation: 1}
	if summary != wantSummary {
		t.Fatalf("AttributeSummary(profile) = %+v, want %+v", summary, wantSummary)
	}
}
