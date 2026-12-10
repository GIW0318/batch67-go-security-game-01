package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-abac-attribute-index"
)

func abacTestConfig() impl.Config {
	return impl.Config{
		MaxAttributes:           8,
		MaxAttributesPerSubject: 4,
		MaxPolicies:             8,
		RetentionGenerations:    1,
	}
}

func mustSetAttribute(t *testing.T, c *impl.ABACAttributeIndex, subjectID, key, value string) impl.AttributeRecord {
	t.Helper()
	record, err := c.SetAttribute(subjectID, key, value)
	if err != nil {
		t.Fatalf("SetAttribute(%q, %q, %q): %v", subjectID, key, value, err)
	}
	return record
}

func mustDefinePolicy(t *testing.T, c *impl.ABACAttributeIndex, spec impl.PolicySpec) impl.PolicyRecord {
	t.Helper()
	record, err := c.DefinePolicy(spec)
	if err != nil {
		t.Fatalf("DefinePolicy(%+v): %v", spec, err)
	}
	return record
}

func mustEvaluate(t *testing.T, c *impl.ABACAttributeIndex, subjectID, resource string) impl.Decision {
	t.Helper()
	decision, err := c.Evaluate(subjectID, resource)
	if err != nil {
		t.Fatalf("Evaluate(%q, %q): %v", subjectID, resource, err)
	}
	return decision
}

func TestConfigureRejectsDegenerateBounds(t *testing.T) {
	c := impl.NewABACAttributeIndex(abacTestConfig())
	if err := c.Configure(impl.Config{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	if got := c.Config(); got != abacTestConfig() {
		t.Fatalf("Config after rejected configure = %+v, want the original bounds", got)
	}
}

func TestConfigureAppliesTighterAttributeAndPolicyCaps(t *testing.T) {
	c := impl.NewABACAttributeIndex(abacTestConfig())
	cfg := impl.Config{
		MaxAttributes:           3,
		MaxAttributesPerSubject: 2,
		MaxPolicies:             2,
		RetentionGenerations:    1,
	}
	if err := c.Configure(cfg); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	if got := c.Config(); got != cfg {
		t.Fatalf("Config after configure = %+v, want %+v", got, cfg)
	}
	mustSetAttribute(t, c, "subject-one", "key-one", "value-one")
	mustSetAttribute(t, c, "subject-one", "key-two", "value-two")
	if _, err := c.SetAttribute("subject-one", "key-three", "value-three"); !errors.Is(err, impl.ErrSubjectCapacity) {
		t.Fatalf("over-budget attribute error = %v, want ErrSubjectCapacity", err)
	}
	mustSetAttribute(t, c, "subject-two", "key-one", "value-one")
	if _, err := c.SetAttribute("subject-three", "key-one", "value-one"); !errors.Is(err, impl.ErrAttributeCapacity) {
		t.Fatalf("over-capacity attribute error = %v, want ErrAttributeCapacity", err)
	}
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-one", AttributeKey: "key-one", AttributeValue: "value-one", Effect: impl.EffectAllow, Priority: 1})
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-two", AttributeKey: "key-two", AttributeValue: "value-two", Effect: impl.EffectAllow, Priority: 1})
	if _, err := c.DefinePolicy(impl.PolicySpec{PolicyID: "policy-three", AttributeKey: "key-one", AttributeValue: "value-one", Effect: impl.EffectAllow, Priority: 1}); !errors.Is(err, impl.ErrPolicyCapacity) {
		t.Fatalf("over-capacity policy error = %v, want ErrPolicyCapacity", err)
	}
	if err := c.DeleteAttribute("subject-one", "key-one"); err != nil {
		t.Fatalf("DeleteAttribute: %v", err)
	}
	mustSetAttribute(t, c, "subject-three", "key-one", "value-one")
	if got := c.AttributeCount("subject-one"); got != 1 {
		t.Fatalf("AttributeCount(subject-one) = %d, want 1", got)
	}
	if got := c.SubjectCount(); got != 3 {
		t.Fatalf("SubjectCount = %d, want 3", got)
	}
	if got := c.PolicyCount(); got != 2 {
		t.Fatalf("PolicyCount = %d, want 2", got)
	}
	stats := c.Stats()
	if stats.Attributes != 3 || stats.Policies != 2 || stats.Sets != 4 || stats.Removals != 1 || stats.Defines != 2 || stats.AttributeRevision != 5 || stats.PolicyRevision != 2 {
		t.Fatalf("stats = %+v, want three attributes and two policies", stats)
	}
}

func TestRotateGenerationStampsAttributesAndDecisions(t *testing.T) {
	c := impl.NewABACAttributeIndex(abacTestConfig())
	attribute := mustSetAttribute(t, c, "subject-first", "department", "finance")
	if attribute.Revision != 1 || attribute.Generation != 1 {
		t.Fatalf("attribute = %+v, want revision 1 at generation 1", attribute)
	}
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-one", AttributeKey: "department", AttributeValue: "finance", Effect: impl.EffectAllow, Priority: 1})
	first := mustEvaluate(t, c, "subject-first", "doc/one")
	if first.Effect != impl.EffectAllow || first.MatchedPolicy != "policy-one" || first.Revision != 1 || first.AttributeRevision != 1 || first.PolicyRevision != 1 || first.Generation != 1 {
		t.Fatalf("first decision = %+v, want the allow at generation 1", first)
	}
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	if got := c.Generation(); got != 2 {
		t.Fatalf("Generation = %d, want 2", got)
	}
	second := mustSetAttribute(t, c, "subject-first", "environment", "prod")
	if second.Revision != 2 || second.Generation != 2 {
		t.Fatalf("second attribute = %+v, want revision 2 at generation 2", second)
	}
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-two", AttributeKey: "environment", AttributeValue: "prod", Effect: impl.EffectAllow, Priority: 1})
	revised := mustEvaluate(t, c, "subject-first", "doc/one")
	if revised.Effect != impl.EffectAllow || revised.MatchedPolicy != "policy-one" || revised.Revision != 2 || revised.AttributeRevision != 2 || revised.PolicyRevision != 2 || revised.Generation != 2 {
		t.Fatalf("revised decision = %+v, want a recomputed allow at generation 2", revised)
	}
	if stored, ok := c.Attribute("subject-first", "department"); !ok || stored.Generation != 1 || stored.Revision != 1 {
		t.Fatalf("first attribute after rotation = %+v/%v, want generation 1", stored, ok)
	}
	stats := c.Stats()
	if stats.AttributeRevision != 2 || stats.PolicyRevision != 2 || stats.Generation != 2 || stats.Recomputes != 2 {
		t.Fatalf("stats = %+v, want both revisions at 2 and two recomputes", stats)
	}
}

func TestSetAttributeAndEvaluateAllow(t *testing.T) {
	c := impl.NewABACAttributeIndex(abacTestConfig())
	attribute := mustSetAttribute(t, c, "subject-main", "department", "finance")
	if attribute.SubjectID != "subject-main" || attribute.Key != "department" || attribute.Value != "finance" || attribute.Revision != 1 || attribute.Generation != 1 {
		t.Fatalf("attribute = %+v, want the stored attribute at revision 1", attribute)
	}
	if stored, ok := c.Attribute("subject-main", "department"); !ok || stored.Value != "finance" {
		t.Fatalf("stored attribute = %+v/%v, want the stored value", stored, ok)
	}
	if attributes := c.Attributes("subject-main"); len(attributes) != 1 || attributes[0].Key != "department" {
		t.Fatalf("Attributes = %+v, want the single attribute", attributes)
	}
	if subjects := c.SubjectsByAttribute("department", "finance"); len(subjects) != 1 || subjects[0] != "subject-main" {
		t.Fatalf("SubjectsByAttribute = %+v, want subject-main", subjects)
	}
	policy := mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-main", AttributeKey: "department", AttributeValue: "finance", ResourcePrefix: "doc/", Effect: impl.EffectAllow, Priority: 10})
	if policy.PolicyID != "policy-main" || !policy.Enabled || policy.Revision != 1 || policy.Generation != 1 {
		t.Fatalf("defined policy = %+v, want an enabled policy at revision 1", policy)
	}
	decision := mustEvaluate(t, c, "subject-main", "doc/report")
	if decision.Effect != impl.EffectAllow || decision.MatchedPolicy != "policy-main" || decision.Priority != 10 {
		t.Fatalf("decision = %+v, want the allow through policy-main", decision)
	}
	if decision.Revision != 1 || decision.AttributeRevision != 1 || decision.PolicyRevision != 1 || decision.Generation != 1 {
		t.Fatalf("decision = %+v, want revision 1 at both revisions 1", decision)
	}
	stats := c.Stats()
	if stats.Subjects != 1 || stats.Attributes != 1 || stats.Policies != 1 || stats.EnabledPolicies != 1 || stats.Evaluations != 1 || stats.Recomputes != 1 {
		t.Fatalf("stats = %+v, want one subject, one attribute, one policy and one evaluation", stats)
	}
}

func TestEvaluatePicksHighestPriorityAndSmallestPolicy(t *testing.T) {
	c := impl.NewABACAttributeIndex(abacTestConfig())
	mustSetAttribute(t, c, "subject-tie", "department", "finance")
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-b", AttributeKey: "department", AttributeValue: "finance", Effect: impl.EffectAllow, Priority: 10})
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-a", AttributeKey: "department", AttributeValue: "finance", Effect: impl.EffectDeny, Priority: 10})
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-c", AttributeKey: "department", AttributeValue: "finance", ResourcePrefix: "admin/", Effect: impl.EffectAllow, Priority: 20})
	tied := mustEvaluate(t, c, "subject-tie", "doc/one")
	if tied.Effect != impl.EffectDeny || tied.MatchedPolicy != "policy-a" || tied.Priority != 10 {
		t.Fatalf("tied decision = %+v, want the lexicographically smaller deny policy", tied)
	}
	if tied.PolicyRevision != 3 {
		t.Fatalf("tied decision policy revision = %d, want 3", tied.PolicyRevision)
	}
	admin := mustEvaluate(t, c, "subject-tie", "admin/one")
	if admin.Effect != impl.EffectAllow || admin.MatchedPolicy != "policy-c" || admin.Priority != 20 {
		t.Fatalf("admin decision = %+v, want the higher priority allow policy", admin)
	}
	unmatched := mustEvaluate(t, c, "subject-other", "doc/one")
	if unmatched.Effect != impl.EffectDeny || unmatched.MatchedPolicy != "" || unmatched.Priority != 0 {
		t.Fatalf("unmatched decision = %+v, want the default denial", unmatched)
	}
	stats := c.Stats()
	if stats.Evaluations != 3 || stats.Recomputes != 3 {
		t.Fatalf("stats = %+v, want three evaluations", stats)
	}
}

func TestUpdatePolicyRecomputesOnce(t *testing.T) {
	c := impl.NewABACAttributeIndex(abacTestConfig())
	mustSetAttribute(t, c, "subject-update", "department", "finance")
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-update", AttributeKey: "department", AttributeValue: "finance", Effect: impl.EffectAllow, Priority: 10})
	before := mustEvaluate(t, c, "subject-update", "doc/one")
	if before.Effect != impl.EffectAllow || before.Revision != 1 || before.PolicyRevision != 1 {
		t.Fatalf("decision before update = %+v, want an allow at revision 1", before)
	}
	updated, err := c.UpdatePolicy("policy-update", "department", "finance", "", impl.EffectDeny, 10)
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}
	if updated.Effect != impl.EffectDeny || updated.Revision != 2 || !updated.Enabled {
		t.Fatalf("updated policy = %+v, want a deny policy at revision 2", updated)
	}
	if got := c.PolicyRevision(); got != 2 {
		t.Fatalf("PolicyRevision after update = %d, want 2", got)
	}
	stale, ok := c.Decision("subject-update", "doc/one")
	if !ok || stale.Effect != impl.EffectAllow || stale.Revision != 1 || stale.PolicyRevision != 1 {
		t.Fatalf("cached decision = %+v/%v, want it still at policy revision 1", stale, ok)
	}
	revised := mustEvaluate(t, c, "subject-update", "doc/one")
	if revised.Effect != impl.EffectDeny || revised.Revision != 2 || revised.PolicyRevision != 2 {
		t.Fatalf("revised decision = %+v, want the deny at revision 2", revised)
	}
	again := mustEvaluate(t, c, "subject-update", "doc/one")
	if again.Revision != 2 || again.Effect != impl.EffectDeny {
		t.Fatalf("repeated decision = %+v, want the cached revision 2", again)
	}
	stats := c.Stats()
	if stats.Updates != 1 || stats.Recomputes != 2 || stats.Evaluations != 3 {
		t.Fatalf("stats = %+v, want one update and two recomputes", stats)
	}
}

func TestSetPolicyEnabledIdempotent(t *testing.T) {
	c := impl.NewABACAttributeIndex(abacTestConfig())
	mustSetAttribute(t, c, "subject-toggle", "department", "finance")
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-toggle", AttributeKey: "department", AttributeValue: "finance", Effect: impl.EffectAllow, Priority: 1})
	if decision := mustEvaluate(t, c, "subject-toggle", "doc/one"); decision.Effect != impl.EffectAllow {
		t.Fatalf("decision before disable = %+v, want an allow", decision)
	}
	disabled, err := c.SetPolicyEnabled("policy-toggle", false)
	if err != nil {
		t.Fatalf("SetPolicyEnabled(false): %v", err)
	}
	if disabled.Enabled || disabled.Revision != 2 {
		t.Fatalf("disabled policy = %+v, want a disabled policy at revision 2", disabled)
	}
	if decision := mustEvaluate(t, c, "subject-toggle", "doc/one"); decision.Effect != impl.EffectDeny || decision.Revision != 2 {
		t.Fatalf("decision with disabled policy = %+v, want the default denial at revision 2", decision)
	}
	again, err := c.SetPolicyEnabled("policy-toggle", false)
	if err != nil {
		t.Fatalf("repeated SetPolicyEnabled(false): %v", err)
	}
	if again.Revision != 2 {
		t.Fatalf("repeated disable revision = %d, want 2", again.Revision)
	}
	if got := c.PolicyRevision(); got != 2 {
		t.Fatalf("policy revision after repeated disable = %d, want 2", got)
	}
	enabled, err := c.SetPolicyEnabled("policy-toggle", true)
	if err != nil {
		t.Fatalf("SetPolicyEnabled(true): %v", err)
	}
	if !enabled.Enabled || enabled.Revision != 3 {
		t.Fatalf("enabled policy = %+v, want an enabled policy at revision 3", enabled)
	}
	if decision := mustEvaluate(t, c, "subject-toggle", "doc/one"); decision.Effect != impl.EffectAllow || decision.Revision != 3 {
		t.Fatalf("decision after enable = %+v, want an allow at revision 3", decision)
	}
	if stats := c.Stats(); stats.Updates != 2 || stats.Recomputes != 3 {
		t.Fatalf("stats = %+v, want two updates and three recomputes", stats)
	}
}

func TestDeletePolicyStopsMatching(t *testing.T) {
	c := impl.NewABACAttributeIndex(abacTestConfig())
	mustSetAttribute(t, c, "subject-delete", "department", "finance")
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-delete", AttributeKey: "department", AttributeValue: "finance", Effect: impl.EffectAllow, Priority: 1})
	if decision := mustEvaluate(t, c, "subject-delete", "doc/one"); decision.Effect != impl.EffectAllow {
		t.Fatalf("decision before delete = %+v, want an allow", decision)
	}
	if err := c.DeletePolicy("policy-delete"); err != nil {
		t.Fatalf("DeletePolicy: %v", err)
	}
	if _, ok := c.Policy("policy-delete"); ok {
		t.Fatal("deleted policy is still reported as live")
	}
	if got := c.PolicyCount(); got != 0 {
		t.Fatalf("PolicyCount after delete = %d, want 0", got)
	}
	if decision := mustEvaluate(t, c, "subject-delete", "doc/one"); decision.Effect != impl.EffectDeny || decision.Revision != 2 {
		t.Fatalf("decision after delete = %+v, want the default denial at revision 2", decision)
	}
	if err := c.DeletePolicy("policy-delete"); !errors.Is(err, impl.ErrPolicyNotFound) {
		t.Fatalf("repeated delete error = %v, want ErrPolicyNotFound", err)
	}
	if stats := c.Stats(); stats.Removals != 1 || stats.Policies != 0 || stats.Recomputes != 2 {
		t.Fatalf("stats = %+v, want one removal and two recomputes", stats)
	}
}

func TestDeleteAttributeStopsMatching(t *testing.T) {
	c := impl.NewABACAttributeIndex(abacTestConfig())
	mustSetAttribute(t, c, "subject-attr", "department", "finance")
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-attr", AttributeKey: "department", AttributeValue: "finance", Effect: impl.EffectAllow, Priority: 1})
	if decision := mustEvaluate(t, c, "subject-attr", "doc/one"); decision.Effect != impl.EffectAllow {
		t.Fatalf("decision before delete = %+v, want an allow", decision)
	}
	if err := c.DeleteAttribute("subject-attr", "department"); err != nil {
		t.Fatalf("DeleteAttribute: %v", err)
	}
	if _, ok := c.Attribute("subject-attr", "department"); ok {
		t.Fatal("deleted attribute is still reported as live")
	}
	if decision := mustEvaluate(t, c, "subject-attr", "doc/one"); decision.Effect != impl.EffectDeny || decision.Revision != 2 {
		t.Fatalf("decision after delete = %+v, want the default denial at revision 2", decision)
	}
	restored := mustSetAttribute(t, c, "subject-attr", "department", "finance")
	if restored.Revision != 3 {
		t.Fatalf("restored attribute revision = %d, want 3", restored.Revision)
	}
	if decision := mustEvaluate(t, c, "subject-attr", "doc/one"); decision.Effect != impl.EffectAllow || decision.Revision != 3 {
		t.Fatalf("decision after restore = %+v, want an allow at revision 3", decision)
	}
	if stats := c.Stats(); stats.Removals != 1 || stats.Sets != 2 || stats.Recomputes != 3 {
		t.Fatalf("stats = %+v, want one removal and three recomputes", stats)
	}
}

func TestRejectEmptyAndDuplicateInputs(t *testing.T) {
	c := impl.NewABACAttributeIndex(abacTestConfig())
	if _, err := c.SetAttribute("", "key", "value"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty subject error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.SetAttribute("subject", "", "value"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty key error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.SetAttribute("subject", "key", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty value error = %v, want ErrInvalidArgument", err)
	}
	if err := c.DeleteAttribute("subject-missing", "key"); !errors.Is(err, impl.ErrAttributeNotFound) {
		t.Fatalf("unknown delete error = %v, want ErrAttributeNotFound", err)
	}
	badPolicies := []impl.PolicySpec{
		{PolicyID: "", AttributeKey: "key", AttributeValue: "value", Effect: impl.EffectAllow},
		{PolicyID: "policy-bad", AttributeKey: "", AttributeValue: "value", Effect: impl.EffectAllow},
		{PolicyID: "policy-bad", AttributeKey: "key", AttributeValue: "", Effect: impl.EffectAllow},
		{PolicyID: "policy-bad", AttributeKey: "key", AttributeValue: "value", Effect: "permit"},
		{PolicyID: "policy-bad", AttributeKey: "key", AttributeValue: "value", Effect: impl.EffectAllow, Priority: -1},
	}
	for _, spec := range badPolicies {
		if _, err := c.DefinePolicy(spec); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("DefinePolicy(%+v) error = %v, want ErrInvalidArgument", spec, err)
		}
	}
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-dup", AttributeKey: "key", AttributeValue: "value", Effect: impl.EffectAllow})
	if _, err := c.DefinePolicy(impl.PolicySpec{PolicyID: "policy-dup", AttributeKey: "key", AttributeValue: "value", Effect: impl.EffectDeny}); !errors.Is(err, impl.ErrPolicyExists) {
		t.Fatalf("duplicate policy error = %v, want ErrPolicyExists", err)
	}
	if _, err := c.UpdatePolicy("policy-missing", "key", "value", "", impl.EffectAllow, 1); !errors.Is(err, impl.ErrPolicyNotFound) {
		t.Fatalf("unknown update error = %v, want ErrPolicyNotFound", err)
	}
	if _, err := c.SetPolicyEnabled("policy-missing", false); !errors.Is(err, impl.ErrPolicyNotFound) {
		t.Fatalf("unknown toggle error = %v, want ErrPolicyNotFound", err)
	}
	if err := c.DeletePolicy("policy-missing"); !errors.Is(err, impl.ErrPolicyNotFound) {
		t.Fatalf("unknown delete error = %v, want ErrPolicyNotFound", err)
	}
	if _, err := c.Evaluate("", "doc/one"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty evaluate subject error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.Evaluate("subject", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty evaluate resource error = %v, want ErrInvalidArgument", err)
	}
	if err := c.InvalidateDecision("subject", "doc/one"); !errors.Is(err, impl.ErrDecisionNotFound) {
		t.Fatalf("unknown invalidate error = %v, want ErrDecisionNotFound", err)
	}
	if got := c.PolicyCount(); got != 1 {
		t.Fatalf("PolicyCount after rejected inputs = %d, want 1", got)
	}
	if got := c.AttributeCount("subject"); got != 0 {
		t.Fatalf("AttributeCount after rejected inputs = %d, want 0", got)
	}
	if stats := c.Stats(); stats.Sets != 0 || stats.Defines != 1 || stats.Removals != 0 {
		t.Fatalf("stats = %+v, want one define and no writes", stats)
	}
}

func TestAttributeCapacityStopsAtLimit(t *testing.T) {
	cfg := abacTestConfig()
	cfg.MaxAttributes = 3
	cfg.MaxAttributesPerSubject = 2
	c := impl.NewABACAttributeIndex(cfg)
	mustSetAttribute(t, c, "subject-one", "key-one", "value-one")
	mustSetAttribute(t, c, "subject-one", "key-two", "value-two")
	if _, err := c.SetAttribute("subject-one", "key-three", "value-three"); !errors.Is(err, impl.ErrSubjectCapacity) {
		t.Fatalf("over-budget attribute error = %v, want ErrSubjectCapacity", err)
	}
	mustSetAttribute(t, c, "subject-two", "key-one", "value-one")
	if _, err := c.SetAttribute("subject-three", "key-one", "value-one"); !errors.Is(err, impl.ErrAttributeCapacity) {
		t.Fatalf("over-capacity attribute error = %v, want ErrAttributeCapacity", err)
	}
	if err := c.DeleteAttribute("subject-one", "key-one"); err != nil {
		t.Fatalf("DeleteAttribute: %v", err)
	}
	mustSetAttribute(t, c, "subject-three", "key-one", "value-one")
	if got := c.AttributeCount("subject-one"); got != 1 {
		t.Fatalf("AttributeCount(subject-one) = %d, want 1", got)
	}
	if got := c.AttributeCount("subject-three"); got != 1 {
		t.Fatalf("AttributeCount(subject-three) = %d, want 1", got)
	}
	if got := c.SubjectCount(); got != 3 {
		t.Fatalf("SubjectCount = %d, want 3", got)
	}
	if subjects := c.SubjectsByAttribute("key-one", "value-one"); len(subjects) != 2 || subjects[0] != "subject-two" || subjects[1] != "subject-three" {
		t.Fatalf("SubjectsByAttribute = %+v, want subject-two and subject-three", subjects)
	}
	stats := c.Stats()
	if stats.Attributes != 3 || stats.Sets != 4 || stats.Removals != 1 || stats.AttributeRevision != 5 {
		t.Fatalf("stats = %+v, want three live attributes at revision 5", stats)
	}
}

func TestPolicyCapacityStopsAtLimit(t *testing.T) {
	cfg := abacTestConfig()
	cfg.MaxPolicies = 3
	c := impl.NewABACAttributeIndex(cfg)
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-cap-a", AttributeKey: "key", AttributeValue: "a", Effect: impl.EffectAllow})
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-cap-b", AttributeKey: "key", AttributeValue: "b", Effect: impl.EffectAllow})
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-cap-c", AttributeKey: "key", AttributeValue: "c", Effect: impl.EffectAllow})
	if _, err := c.DefinePolicy(impl.PolicySpec{PolicyID: "policy-cap-d", AttributeKey: "key", AttributeValue: "d", Effect: impl.EffectAllow}); !errors.Is(err, impl.ErrPolicyCapacity) {
		t.Fatalf("over-capacity policy error = %v, want ErrPolicyCapacity", err)
	}
	if err := c.DeletePolicy("policy-cap-b"); err != nil {
		t.Fatalf("DeletePolicy: %v", err)
	}
	if got := c.PolicyCount(); got != 2 {
		t.Fatalf("PolicyCount after delete = %d, want 2", got)
	}
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-cap-d", AttributeKey: "key", AttributeValue: "d", Effect: impl.EffectAllow})
	if got := c.PolicyCount(); got != 3 {
		t.Fatalf("PolicyCount after reinstall = %d, want 3", got)
	}
	if _, err := c.DefinePolicy(impl.PolicySpec{PolicyID: "policy-cap-b", AttributeKey: "key", AttributeValue: "b", Effect: impl.EffectAllow}); !errors.Is(err, impl.ErrPolicyExists) {
		t.Fatalf("redefine over a tombstone error = %v, want ErrPolicyExists", err)
	}
	stats := c.Stats()
	if stats.Defines != 4 || stats.Removals != 1 || stats.Policies != 3 || stats.PolicyRevision != 5 {
		t.Fatalf("stats = %+v, want four defines and one removal at revision 5", stats)
	}
}

func TestCompactReclaimsTombstonesAndStaleDecisions(t *testing.T) {
	c := impl.NewABACAttributeIndex(abacTestConfig())
	mustSetAttribute(t, c, "subject-compact", "department", "finance")
	mustSetAttribute(t, c, "subject-compact", "environment", "prod")
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-compact-one", AttributeKey: "department", AttributeValue: "finance", Effect: impl.EffectAllow, Priority: 1})
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-compact-two", AttributeKey: "environment", AttributeValue: "prod", Effect: impl.EffectAllow, Priority: 1})
	decision := mustEvaluate(t, c, "subject-compact", "doc/one")
	if decision.Effect != impl.EffectAllow || decision.MatchedPolicy != "policy-compact-one" || decision.Revision != 1 {
		t.Fatalf("initial decision = %+v, want the allow through policy-compact-one", decision)
	}
	if err := c.DeleteAttribute("subject-compact", "department"); err != nil {
		t.Fatalf("DeleteAttribute: %v", err)
	}
	if err := c.DeletePolicy("policy-compact-one"); err != nil {
		t.Fatalf("DeletePolicy: %v", err)
	}
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	report, err := c.Compact()
	if err != nil {
		t.Fatalf("Compact at the retention boundary: %v", err)
	}
	if report.ReclaimedAttributes != 0 || report.ReclaimedPolicies != 0 || report.ReclaimedDecisions != 0 {
		t.Fatalf("compaction report at the boundary = %+v, want nothing reclaimed", report)
	}
	if report.RemainingAttributes != 1 || report.RemainingPolicies != 1 || report.RemainingDecisions != 1 || report.Generation != 2 {
		t.Fatalf("compaction report at the boundary = %+v, want the live records kept", report)
	}
	if got := c.RotateGeneration(); got != 3 {
		t.Fatalf("second RotateGeneration = %d, want 3", got)
	}
	report, err = c.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if report.ReclaimedAttributes != 1 || report.ReclaimedPolicies != 1 || report.ReclaimedDecisions != 1 {
		t.Fatalf("compaction report past the window = %+v, want both tombstones and the stale decision reclaimed", report)
	}
	if report.RemainingAttributes != 1 || report.RemainingPolicies != 1 || report.RemainingDecisions != 0 || report.Generation != 3 {
		t.Fatalf("compaction report past the window = %+v, want one live record each", report)
	}
	if _, ok := c.Decision("subject-compact", "doc/one"); ok {
		t.Fatal("compaction kept the stale decision")
	}
	if got := c.AttributeCount("subject-compact"); got != 1 {
		t.Fatalf("AttributeCount after compaction = %d, want 1", got)
	}
	restored := mustSetAttribute(t, c, "subject-compact", "department", "finance")
	if restored.Revision != 4 || restored.Generation != 3 {
		t.Fatalf("reinstalled attribute = %+v, want revision 4 at generation 3", restored)
	}
	redefined := mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-compact-one", AttributeKey: "department", AttributeValue: "finance", Effect: impl.EffectAllow, Priority: 1})
	if redefined.Revision != 4 || redefined.Generation != 3 {
		t.Fatalf("redefined policy = %+v, want revision 4 at generation 3", redefined)
	}
	stats := c.Stats()
	if stats.Compactions != 2 || stats.ReclaimedAttributes != 1 || stats.ReclaimedPolicies != 1 || stats.ReclaimedDecisions != 1 || stats.Attributes != 2 || stats.Policies != 2 || stats.AttributeRevision != 4 || stats.PolicyRevision != 4 {
		t.Fatalf("stats = %+v, want two compactions and two live records each", stats)
	}
	if last := c.LastCompaction(); last.ReclaimedAttributes != 1 || last.ReclaimedPolicies != 1 || last.ReclaimedDecisions != 1 || last.Generation != 3 {
		t.Fatalf("LastCompaction = %+v, want the latest pass", last)
	}
}

func TestSnapshotRestorePreservesAttributeIndex(t *testing.T) {
	c := impl.NewABACAttributeIndex(abacTestConfig())
	mustSetAttribute(t, c, "subject-snap", "department", "finance")
	mustSetAttribute(t, c, "subject-snap", "environment", "prod")
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-snap-allow", AttributeKey: "department", AttributeValue: "finance", Effect: impl.EffectAllow, Priority: 10})
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-snap-deny", AttributeKey: "environment", AttributeValue: "prod", Effect: impl.EffectDeny, Priority: 5})
	before := mustEvaluate(t, c, "subject-snap", "doc/one")
	if before.Effect != impl.EffectAllow || before.MatchedPolicy != "policy-snap-allow" || before.Revision != 1 || before.AttributeRevision != 2 || before.PolicyRevision != 2 {
		t.Fatalf("decision before snapshot = %+v, want the snapshotted allow", before)
	}
	if _, err := c.SetPolicyEnabled("policy-snap-deny", false); err != nil {
		t.Fatalf("SetPolicyEnabled: %v", err)
	}
	if err := c.DeleteAttribute("subject-snap", "environment"); err != nil {
		t.Fatalf("DeleteAttribute: %v", err)
	}
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	restored := impl.NewABACAttributeIndex(abacTestConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.Generation(); got != 2 {
		t.Fatalf("restored generation = %d, want 2", got)
	}
	if got := restored.AttributeRevision(); got != 3 {
		t.Fatalf("restored attribute revision = %d, want 3", got)
	}
	if got := restored.PolicyRevision(); got != 3 {
		t.Fatalf("restored policy revision = %d, want 3", got)
	}
	if got := restored.AttributeCount("subject-snap"); got != 1 {
		t.Fatalf("restored AttributeCount = %d, want 1", got)
	}
	if got := restored.PolicyCount(); got != 2 {
		t.Fatalf("restored PolicyCount = %d, want 2", got)
	}
	if got := restored.EnabledPolicyCount(); got != 1 {
		t.Fatalf("restored EnabledPolicyCount = %d, want 1", got)
	}
	if got := restored.DecisionCount(); got != 1 {
		t.Fatalf("restored DecisionCount = %d, want 1", got)
	}
	attribute, ok := restored.Attribute("subject-snap", "department")
	if !ok || attribute.Value != "finance" || attribute.Revision != 1 || attribute.Generation != 1 {
		t.Fatalf("restored attribute = %+v/%v, want the snapshotted attribute", attribute, ok)
	}
	allow, ok := restored.Policy("policy-snap-allow")
	if !ok || !allow.Enabled || allow.Revision != 1 || allow.Generation != 1 {
		t.Fatalf("restored allow policy = %+v/%v, want the snapshotted policy", allow, ok)
	}
	deny, ok := restored.Policy("policy-snap-deny")
	if !ok || deny.Enabled || deny.Revision != 3 || deny.Generation != 1 {
		t.Fatalf("restored deny policy = %+v/%v, want the snapshotted disabled policy", deny, ok)
	}
	cached, ok := restored.Decision("subject-snap", "doc/one")
	if !ok || cached.Effect != impl.EffectAllow || cached.Revision != 1 || cached.AttributeRevision != 2 || cached.PolicyRevision != 2 {
		t.Fatalf("restored decision = %+v/%v, want the snapshotted allow", cached, ok)
	}
	added := mustSetAttribute(t, restored, "subject-snap", "team", "security")
	if added.Revision != 4 || added.Generation != 2 {
		t.Fatalf("attribute after restore = %+v, want revision 4 at generation 2", added)
	}
	mustDefinePolicy(t, restored, impl.PolicySpec{PolicyID: "policy-snap-team", AttributeKey: "team", AttributeValue: "security", Effect: impl.EffectAllow, Priority: 1})
	after := mustEvaluate(t, restored, "subject-snap", "doc/one")
	if after.Effect != impl.EffectAllow || after.MatchedPolicy != "policy-snap-allow" || after.Revision != 2 || after.AttributeRevision != 4 || after.PolicyRevision != 4 {
		t.Fatalf("decision after restore = %+v, want a recomputed allow at revision 2", after)
	}
	stats := restored.Stats()
	if stats.Sets != 3 || stats.Removals != 1 || stats.Defines != 3 || stats.Updates != 1 || stats.Evaluations != 2 || stats.Recomputes != 2 {
		t.Fatalf("restored stats = %+v, want the snapshotted counters plus one attribute and one policy", stats)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(garbage) error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.AttributeCount("subject-snap"); got != 2 {
		t.Fatalf("AttributeCount after rejected restore = %d, want 2", got)
	}
	if got := restored.AttributeRevision(); got != 4 {
		t.Fatalf("attribute revision after rejected restore = %d, want 4", got)
	}
	if cached, ok := restored.Decision("subject-snap", "doc/one"); !ok || cached.Revision != 2 {
		t.Fatalf("decision after rejected restore = %+v/%v, want the recomputed decision", cached, ok)
	}
}

func TestConcurrentEvaluateDistinctSubjects(t *testing.T) {
	c := impl.NewABACAttributeIndex(abacTestConfig())
	const count = 8
	for i := 0; i < count; i++ {
		mustSetAttribute(t, c, fmt.Sprintf("subject-concurrent-%d", i), "team", "alpha")
	}
	mustDefinePolicy(t, c, impl.PolicySpec{PolicyID: "policy-concurrent", AttributeKey: "team", AttributeValue: "alpha", Effect: impl.EffectAllow, Priority: 1})
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			decision, err := c.Evaluate(fmt.Sprintf("subject-concurrent-%d", index), "doc/one")
			if err != nil {
				failures <- fmt.Errorf("Evaluate(%d): %w", index, err)
				return
			}
			if decision.Effect != impl.EffectAllow || decision.MatchedPolicy != "policy-concurrent" || decision.Revision != 1 || decision.AttributeRevision != count || decision.PolicyRevision != 1 {
				failures <- fmt.Errorf("decision %d = %+v", index, decision)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent evaluate: %v", err)
	}
	if got := c.DecisionCount(); got != count {
		t.Fatalf("DecisionCount = %d, want %d", got, count)
	}
	for i := 0; i < count; i++ {
		subjectID := fmt.Sprintf("subject-concurrent-%d", i)
		stored, ok := c.Decision(subjectID, "doc/one")
		if !ok || stored.Effect != impl.EffectAllow || stored.Revision != 1 || stored.AttributeRevision != count {
			t.Fatalf("decision %q = %+v/%v, want a fresh allow", subjectID, stored, ok)
		}
	}
	stats := c.Stats()
	if stats.Sets != count || stats.Defines != 1 || stats.Evaluations != count || stats.Recomputes != count {
		t.Fatalf("stats = %+v, want %d evaluations with one recompute each", stats, count)
	}
}
