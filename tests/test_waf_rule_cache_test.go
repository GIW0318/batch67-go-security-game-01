package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-waf-rule-cache"
)

func wafTestConfig() impl.CacheConfig {
	return impl.CacheConfig{
		MaxRules:       8,
		MaxRequests:    8,
		RuleRetention:  1,
		EntryRetention: 1,
	}
}

func mustInstallRule(t *testing.T, c *impl.WAFRuleCache, ruleID, pattern, action string, priority int) impl.RuleRecord {
	t.Helper()
	record, err := c.InstallRule(impl.RuleSpec{
		RuleID:   ruleID,
		Pattern:  pattern,
		Action:   action,
		Priority: priority,
	})
	if err != nil {
		t.Fatalf("InstallRule(%q, %q, %q, %d): %v", ruleID, pattern, action, priority, err)
	}
	return record
}

func mustAdmitRequest(t *testing.T, c *impl.WAFRuleCache, requestID, sample string) impl.Decision {
	t.Helper()
	decision, err := c.Admit(requestID, sample)
	if err != nil {
		t.Fatalf("Admit(%q, %q): %v", requestID, sample, err)
	}
	return decision
}

func TestConfigureRejectsDegenerateCacheBounds(t *testing.T) {
	c := impl.NewWAFRuleCache(wafTestConfig())
	if err := c.Configure(impl.CacheConfig{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	if got := c.Config(); got != wafTestConfig() {
		t.Fatalf("Config after rejected configure = %+v, want the original bounds", got)
	}
}

func TestConfigureAppliesTighterRuleAndEntryCaps(t *testing.T) {
	c := impl.NewWAFRuleCache(wafTestConfig())
	cfg := impl.CacheConfig{
		MaxRules:       3,
		MaxRequests:    2,
		RuleRetention:  2,
		EntryRetention: 2,
	}
	if err := c.Configure(cfg); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	if got := c.Config(); got != cfg {
		t.Fatalf("Config after configure = %+v, want %+v", got, cfg)
	}
	mustInstallRule(t, c, "rule-a", "/a", impl.ActionAllow, 1)
	mustInstallRule(t, c, "rule-b", "/b", impl.ActionAllow, 1)
	mustInstallRule(t, c, "rule-c", "/c", impl.ActionAllow, 1)
	if _, err := c.InstallRule(impl.RuleSpec{RuleID: "rule-d", Pattern: "/d", Action: impl.ActionAllow, Priority: 1}); !errors.Is(err, impl.ErrRuleCapacity) {
		t.Fatalf("over-capacity install error = %v, want ErrRuleCapacity", err)
	}
	mustAdmitRequest(t, c, "request-a", "/a/one")
	mustAdmitRequest(t, c, "request-b", "/b/two")
	if _, err := c.Admit("request-c", "/c/three"); !errors.Is(err, impl.ErrEntryCapacity) {
		t.Fatalf("over-capacity admit error = %v, want ErrEntryCapacity", err)
	}
	if got := c.RuleCount(); got != 3 {
		t.Fatalf("RuleCount = %d, want 3", got)
	}
	if got := c.RequestCount(); got != 2 {
		t.Fatalf("RequestCount = %d, want 2", got)
	}
	if stats := c.Stats(); stats.Installs != 3 || stats.Requests != 2 {
		t.Fatalf("stats = %+v, want three installs and two requests", stats)
	}
}

func TestRotateGenerationStampsRulesAndRequests(t *testing.T) {
	c := impl.NewWAFRuleCache(wafTestConfig())
	first := mustInstallRule(t, c, "rule-first", "/first", impl.ActionAllow, 1)
	if first.Generation != 1 || first.Revision != 1 || !first.Enabled {
		t.Fatalf("first rule = %+v, want an enabled rule at generation 1", first)
	}
	mustAdmitRequest(t, c, "request-first", "/first/one")
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	if got := c.Generation(); got != 2 {
		t.Fatalf("Generation = %d, want 2", got)
	}
	second := mustInstallRule(t, c, "rule-second", "/second", impl.ActionAllow, 1)
	if second.Generation != 2 {
		t.Fatalf("second rule generation = %d, want 2", second.Generation)
	}
	if stored, ok := c.Rule("rule-first"); !ok || stored.Generation != 1 {
		t.Fatalf("first rule after rotation = %+v/%v, want generation 1", stored, ok)
	}
	if stored, ok := c.Decision("request-first"); !ok || stored.Generation != 1 {
		t.Fatalf("first decision after rotation = %+v/%v, want generation 1", stored, ok)
	}
	if stats := c.Stats(); stats.Rules != 2 || stats.Requests != 1 || stats.Generation != 2 {
		t.Fatalf("stats = %+v, want two rules and one request at generation 2", stats)
	}
}

func TestInstallRuleStartsEnabledAndCounts(t *testing.T) {
	c := impl.NewWAFRuleCache(wafTestConfig())
	record := mustInstallRule(t, c, "rule-install", "/admin", impl.ActionBlock, 10)
	if record.RuleID != "rule-install" || record.Pattern != "/admin" || record.Action != impl.ActionBlock || record.Priority != 10 {
		t.Fatalf("installed rule = %+v, want the installed configuration", record)
	}
	if !record.Enabled || record.Revision != 1 || record.Generation != 1 {
		t.Fatalf("installed rule = %+v, want enabled at revision 1 and generation 1", record)
	}
	if got := c.RuleCount(); got != 1 {
		t.Fatalf("RuleCount = %d, want 1", got)
	}
	if got := c.EnabledCount(); got != 1 {
		t.Fatalf("EnabledCount = %d, want 1", got)
	}
	stored, ok := c.Rule("rule-install")
	if !ok || stored.Pattern != "/admin" || stored.Action != impl.ActionBlock {
		t.Fatalf("stored rule = %+v/%v, want the installed rule", stored, ok)
	}
	if rules := c.Rules(); len(rules) != 1 || rules[0].RuleID != "rule-install" {
		t.Fatalf("Rules = %+v, want the single rule", rules)
	}
	if got := c.RuleRevision(); got != 1 {
		t.Fatalf("RuleRevision = %d, want 1", got)
	}
	stats := c.Stats()
	if stats.Rules != 1 || stats.Enabled != 1 || stats.Installs != 1 || stats.RuleRevision != 1 {
		t.Fatalf("stats = %+v, want one enabled installed rule", stats)
	}
}

func TestAdmitMatchesHighestPriorityRule(t *testing.T) {
	c := impl.NewWAFRuleCache(wafTestConfig())
	mustInstallRule(t, c, "rule-root", "/", impl.ActionAllow, 1)
	mustInstallRule(t, c, "rule-z-allow", "/admin", impl.ActionAllow, 10)
	mustInstallRule(t, c, "rule-a-block", "/admin", impl.ActionBlock, 10)
	decision := mustAdmitRequest(t, c, "request-match", "/admin/users")
	if decision.RequestID != "request-match" || decision.Action != impl.ActionBlock || decision.Priority != 10 {
		t.Fatalf("decision = %+v, want the block rule with priority 10", decision)
	}
	if len(decision.Matched) != 1 || decision.Matched[0] != "rule-a-block" {
		t.Fatalf("matched = %+v, want the lexicographically smaller rule on a priority tie", decision.Matched)
	}
	if decision.Revision != 1 || decision.RuleRevision != 3 || decision.Generation != 1 {
		t.Fatalf("decision = %+v, want revision 1 at rule revision 3", decision)
	}
	if got := c.RequestCount(); got != 1 {
		t.Fatalf("RequestCount = %d, want 1", got)
	}
	if stats := c.Stats(); stats.Requests != 1 || stats.Rules != 3 || stats.Enabled != 3 {
		t.Fatalf("stats = %+v, want three rules and one request", stats)
	}
}

func TestAdmitDefaultAllowWhenNothingMatches(t *testing.T) {
	c := impl.NewWAFRuleCache(wafTestConfig())
	mustInstallRule(t, c, "rule-block", "/admin", impl.ActionBlock, 10)
	decision := mustAdmitRequest(t, c, "request-open", "/public/index")
	if decision.Action != impl.ActionAllow || decision.Priority != 0 {
		t.Fatalf("decision = %+v, want the default allow action", decision)
	}
	if len(decision.Matched) != 0 {
		t.Fatalf("matched = %+v, want no matched rule", decision.Matched)
	}
	if decision.Revision != 1 || decision.RuleRevision != 1 || decision.Generation != 1 {
		t.Fatalf("decision = %+v, want revision 1 at rule revision 1", decision)
	}
	if stats := c.Stats(); stats.Requests != 1 || stats.Recomputes != 0 {
		t.Fatalf("stats = %+v, want one request and no recompute", stats)
	}
}

func TestUpdateRuleBumpsRevisionAndDecisionBecomesStale(t *testing.T) {
	c := impl.NewWAFRuleCache(wafTestConfig())
	mustInstallRule(t, c, "rule-update", "/admin", impl.ActionBlock, 10)
	before := mustAdmitRequest(t, c, "request-update", "/admin/panel")
	if before.Action != impl.ActionBlock || before.Revision != 1 || before.RuleRevision != 1 {
		t.Fatalf("decision before update = %+v, want a block at revision 1", before)
	}
	updated, err := c.UpdateRule("rule-update", "/admin", impl.ActionAllow, 10)
	if err != nil {
		t.Fatalf("UpdateRule: %v", err)
	}
	if updated.Action != impl.ActionAllow || updated.Revision != 2 || !updated.Enabled {
		t.Fatalf("updated rule = %+v, want revision 2 with the allow action", updated)
	}
	if got := c.RuleRevision(); got != 2 {
		t.Fatalf("RuleRevision after update = %d, want 2", got)
	}
	stale, ok := c.Decision("request-update")
	if !ok || stale.Action != impl.ActionBlock || stale.Revision != 1 || stale.RuleRevision != 1 {
		t.Fatalf("cached decision = %+v/%v, want it still at rule revision 1", stale, ok)
	}
	revised, err := c.Revise("request-update")
	if err != nil {
		t.Fatalf("Revise: %v", err)
	}
	if revised.Action != impl.ActionAllow || revised.Revision != 2 || revised.RuleRevision != 2 {
		t.Fatalf("revised decision = %+v, want the allow action at revision 2", revised)
	}
	if len(revised.Matched) != 1 || revised.Matched[0] != "rule-update" {
		t.Fatalf("revised matched = %+v, want the updated rule", revised.Matched)
	}
	if _, err := c.Revise("request-update"); err != nil {
		t.Fatalf("repeated Revise: %v", err)
	}
	stats := c.Stats()
	if stats.Updates != 1 || stats.Recomputes != 1 || stats.Requests != 1 {
		t.Fatalf("stats = %+v, want one update and one recompute", stats)
	}
	if stored, ok := c.Decision("request-update"); !ok || stored.Revision != 2 || stored.RuleRevision != 2 {
		t.Fatalf("stored decision = %+v/%v, want revision 2 after one recompute", stored, ok)
	}
}

func TestSetRuleEnabledIdempotentAndStopsMatching(t *testing.T) {
	c := impl.NewWAFRuleCache(wafTestConfig())
	mustInstallRule(t, c, "rule-toggle", "/admin", impl.ActionBlock, 10)
	disabled, err := c.SetRuleEnabled("rule-toggle", false)
	if err != nil {
		t.Fatalf("SetRuleEnabled(false): %v", err)
	}
	if disabled.Enabled || disabled.Revision != 2 {
		t.Fatalf("disabled rule = %+v, want a disabled rule at revision 2", disabled)
	}
	if got := c.EnabledCount(); got != 0 {
		t.Fatalf("EnabledCount = %d, want 0", got)
	}
	decision := mustAdmitRequest(t, c, "request-toggle", "/admin/panel")
	if decision.Action != impl.ActionAllow || len(decision.Matched) != 0 || decision.RuleRevision != 2 {
		t.Fatalf("decision with a disabled rule = %+v, want the default allow at rule revision 2", decision)
	}
	if _, err := c.Revise("request-toggle"); err != nil {
		t.Fatalf("Revise at the current rule revision: %v", err)
	}
	if stats := c.Stats(); stats.Recomputes != 0 {
		t.Fatalf("stats = %+v, want no recompute at the current rule revision", stats)
	}
	again, err := c.SetRuleEnabled("rule-toggle", false)
	if err != nil {
		t.Fatalf("repeated SetRuleEnabled(false): %v", err)
	}
	if again.Revision != 2 {
		t.Fatalf("repeated disable revision = %d, want 2", again.Revision)
	}
	if got := c.RuleRevision(); got != 2 {
		t.Fatalf("RuleRevision after repeated disable = %d, want 2", got)
	}
	enabled, err := c.SetRuleEnabled("rule-toggle", true)
	if err != nil {
		t.Fatalf("SetRuleEnabled(true): %v", err)
	}
	if !enabled.Enabled || enabled.Revision != 3 {
		t.Fatalf("re-enabled rule = %+v, want an enabled rule at revision 3", enabled)
	}
	revised, err := c.Revise("request-toggle")
	if err != nil {
		t.Fatalf("Revise after enable: %v", err)
	}
	if revised.Action != impl.ActionBlock || revised.Revision != 2 || revised.RuleRevision != 3 {
		t.Fatalf("revised decision = %+v, want a block at revision 2", revised)
	}
	if stats := c.Stats(); stats.Updates != 2 || stats.Recomputes != 1 {
		t.Fatalf("stats = %+v, want two updates and one recompute", stats)
	}
}

func TestRemoveRuleRejectsUnknownAndStopsMatching(t *testing.T) {
	c := impl.NewWAFRuleCache(wafTestConfig())
	mustInstallRule(t, c, "rule-remove", "/admin", impl.ActionBlock, 10)
	if err := c.RemoveRule("rule-remove"); err != nil {
		t.Fatalf("RemoveRule: %v", err)
	}
	if _, ok := c.Rule("rule-remove"); ok {
		t.Fatal("removed rule is still reported as live")
	}
	if got := c.RuleCount(); got != 0 {
		t.Fatalf("RuleCount after removal = %d, want 0", got)
	}
	if rules := c.Rules(); len(rules) != 0 {
		t.Fatalf("Rules after removal = %+v, want none", rules)
	}
	if got := c.RuleRevision(); got != 2 {
		t.Fatalf("RuleRevision after removal = %d, want 2", got)
	}
	if err := c.RemoveRule("rule-remove"); !errors.Is(err, impl.ErrRuleNotFound) {
		t.Fatalf("repeated removal error = %v, want ErrRuleNotFound", err)
	}
	if err := c.RemoveRule("rule-missing"); !errors.Is(err, impl.ErrRuleNotFound) {
		t.Fatalf("unknown removal error = %v, want ErrRuleNotFound", err)
	}
	decision := mustAdmitRequest(t, c, "request-removed", "/admin/panel")
	if decision.Action != impl.ActionAllow || len(decision.Matched) != 0 {
		t.Fatalf("decision after removal = %+v, want the default allow", decision)
	}
	if stats := c.Stats(); stats.Removals != 1 || stats.Requests != 1 || stats.Rules != 0 {
		t.Fatalf("stats = %+v, want one removal and one request", stats)
	}
}

func TestRejectEmptyAndDuplicateRuleSpecs(t *testing.T) {
	c := impl.NewWAFRuleCache(wafTestConfig())
	badSpecs := []impl.RuleSpec{
		{RuleID: "", Pattern: "/x", Action: impl.ActionAllow, Priority: 1},
		{RuleID: "rule-empty-pattern", Pattern: "", Action: impl.ActionAllow, Priority: 1},
		{RuleID: "rule-bad-action", Pattern: "/x", Action: "log", Priority: 1},
		{RuleID: "rule-empty-action", Pattern: "/x", Action: "", Priority: 1},
		{RuleID: "rule-negative", Pattern: "/x", Action: impl.ActionAllow, Priority: -1},
	}
	for _, spec := range badSpecs {
		if _, err := c.InstallRule(spec); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("InstallRule(%+v) error = %v, want ErrInvalidArgument", spec, err)
		}
	}
	mustInstallRule(t, c, "rule-dup", "/admin", impl.ActionBlock, 10)
	if _, err := c.InstallRule(impl.RuleSpec{RuleID: "rule-dup", Pattern: "/other", Action: impl.ActionAllow, Priority: 1}); !errors.Is(err, impl.ErrRuleExists) {
		t.Fatalf("duplicate rule error = %v, want ErrRuleExists", err)
	}
	if _, err := c.Admit("", "/admin/panel"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty request id error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.Admit("request-empty-sample", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty sample error = %v, want ErrInvalidArgument", err)
	}
	mustAdmitRequest(t, c, "request-dup", "/admin/panel")
	if _, err := c.Admit("request-dup", "/admin/other"); !errors.Is(err, impl.ErrRequestExists) {
		t.Fatalf("duplicate request error = %v, want ErrRequestExists", err)
	}
	if got := c.RuleCount(); got != 1 {
		t.Fatalf("RuleCount after rejected specs = %d, want 1", got)
	}
	if got := c.RequestCount(); got != 1 {
		t.Fatalf("RequestCount after rejected admits = %d, want 1", got)
	}
	if stats := c.Stats(); stats.Installs != 1 || stats.Requests != 1 {
		t.Fatalf("stats = %+v, want one install and one request", stats)
	}
}

func TestCompactReclaimsRecordsOutsideWindows(t *testing.T) {
	c := impl.NewWAFRuleCache(wafTestConfig())
	mustInstallRule(t, c, "rule-compact-block", "/admin", impl.ActionBlock, 10)
	mustInstallRule(t, c, "rule-compact-allow", "/public", impl.ActionAllow, 5)
	mustAdmitRequest(t, c, "request-compact-one", "/admin/one")
	mustAdmitRequest(t, c, "request-compact-two", "/public/one")
	mustAdmitRequest(t, c, "request-compact-three", "/admin/two")
	if err := c.RemoveRule("rule-compact-block"); err != nil {
		t.Fatalf("RemoveRule: %v", err)
	}
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	report, err := c.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.ReclaimedRules != 0 || report.ReclaimedEntries != 0 || report.RemainingRules != 1 || report.RemainingEntries != 3 || report.Generation != 2 {
		t.Fatalf("compaction report at the retention boundary = %+v, want nothing reclaimed", report)
	}
	if got := c.RuleCount(); got != 1 {
		t.Fatalf("RuleCount = %d, want 1", got)
	}
	if got := c.RequestCount(); got != 3 {
		t.Fatalf("RequestCount = %d, want 3", got)
	}
	if last := c.LastCompaction(); last != report {
		t.Fatalf("LastCompaction = %+v, want %+v", last, report)
	}
	if got := c.RotateGeneration(); got != 3 {
		t.Fatalf("second RotateGeneration = %d, want 3", got)
	}
	report, err = c.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if report.ReclaimedRules != 1 || report.ReclaimedEntries != 3 || report.RemainingRules != 1 || report.RemainingEntries != 0 || report.Generation != 3 {
		t.Fatalf("compaction report past the retention window = %+v, want one rule and three entries reclaimed", report)
	}
	if got := c.RuleCount(); got != 1 {
		t.Fatalf("RuleCount after compaction = %d, want 1", got)
	}
	if got := c.RequestCount(); got != 0 {
		t.Fatalf("RequestCount after compaction = %d, want 0", got)
	}
	if _, ok := c.Decision("request-compact-one"); ok {
		t.Fatal("compaction kept a decision outside the retention window")
	}
	if rules := c.Rules(); len(rules) != 1 || rules[0].RuleID != "rule-compact-allow" {
		t.Fatalf("Rules after compaction = %+v, want the surviving allow rule", rules)
	}
	stats := c.Stats()
	if stats.Compactions != 2 || stats.ReclaimedRules != 1 || stats.ReclaimedEntries != 3 || stats.Rules != 1 || stats.Requests != 3 {
		t.Fatalf("stats = %+v, want two compactions reclaiming one rule and three entries", stats)
	}
	if last := c.LastCompaction(); last.ReclaimedRules != 1 || last.ReclaimedEntries != 3 || last.Generation != 3 {
		t.Fatalf("LastCompaction after second pass = %+v, want the latest pass", last)
	}
	reinstalled := mustInstallRule(t, c, "rule-compact-block", "/admin", impl.ActionAllow, 10)
	if reinstalled.Revision != 1 || reinstalled.Generation != 3 || reinstalled.Action != impl.ActionAllow {
		t.Fatalf("reinstalled rule = %+v, want a fresh allow rule at generation 3", reinstalled)
	}
	decision := mustAdmitRequest(t, c, "request-compact-four", "/admin/three")
	if decision.Action != impl.ActionAllow || len(decision.Matched) != 1 || decision.Matched[0] != "rule-compact-block" {
		t.Fatalf("decision after reinstall = %+v, want the reinstalled allow rule", decision)
	}
	if got := c.RuleCount(); got != 2 {
		t.Fatalf("RuleCount after reinstall = %d, want 2", got)
	}
	if stats := c.Stats(); stats.Installs != 3 || stats.Rules != 2 || stats.Requests != 4 {
		t.Fatalf("stats after reinstall = %+v, want three installs and four requests", stats)
	}
}

func TestRuleCapacityStopsAtLimit(t *testing.T) {
	cfg := wafTestConfig()
	cfg.MaxRules = 3
	c := impl.NewWAFRuleCache(cfg)
	mustInstallRule(t, c, "rule-cap-a", "/a", impl.ActionAllow, 1)
	mustInstallRule(t, c, "rule-cap-b", "/b", impl.ActionAllow, 1)
	mustInstallRule(t, c, "rule-cap-c", "/c", impl.ActionAllow, 1)
	if _, err := c.InstallRule(impl.RuleSpec{RuleID: "rule-cap-d", Pattern: "/d", Action: impl.ActionAllow, Priority: 1}); !errors.Is(err, impl.ErrRuleCapacity) {
		t.Fatalf("over-capacity install error = %v, want ErrRuleCapacity", err)
	}
	if got := c.RuleCount(); got != 3 {
		t.Fatalf("RuleCount = %d, want 3", got)
	}
	if err := c.RemoveRule("rule-cap-a"); err != nil {
		t.Fatalf("RemoveRule: %v", err)
	}
	if got := c.RuleCount(); got != 2 {
		t.Fatalf("RuleCount after removal = %d, want 2", got)
	}
	mustInstallRule(t, c, "rule-cap-d", "/d", impl.ActionAllow, 1)
	if got := c.RuleCount(); got != 3 {
		t.Fatalf("RuleCount after reinstall = %d, want 3", got)
	}
	if _, ok := c.Rule("rule-cap-a"); ok {
		t.Fatal("removed rule is still reported as live")
	}
	if stats := c.Stats(); stats.Installs != 4 || stats.Removals != 1 {
		t.Fatalf("stats = %+v, want four installs and one removal", stats)
	}
}

func TestRequestCapacityStopsAtLimit(t *testing.T) {
	cfg := wafTestConfig()
	cfg.MaxRequests = 3
	c := impl.NewWAFRuleCache(cfg)
	mustInstallRule(t, c, "rule-cap-request", "/admin", impl.ActionBlock, 10)
	mustAdmitRequest(t, c, "request-cap-a", "/admin/a")
	mustAdmitRequest(t, c, "request-cap-b", "/admin/b")
	mustAdmitRequest(t, c, "request-cap-c", "/admin/c")
	if _, err := c.Admit("request-cap-d", "/admin/d"); !errors.Is(err, impl.ErrEntryCapacity) {
		t.Fatalf("over-capacity admit error = %v, want ErrEntryCapacity", err)
	}
	if got := c.RequestCount(); got != 3 {
		t.Fatalf("RequestCount = %d, want 3", got)
	}
	if err := c.Invalidate("request-cap-a"); err != nil {
		t.Fatalf("Invalidate: %v", err)
	}
	if _, ok := c.Decision("request-cap-a"); ok {
		t.Fatal("invalidated request is still cached")
	}
	if err := c.Invalidate("request-cap-a"); !errors.Is(err, impl.ErrRequestNotFound) {
		t.Fatalf("repeated invalidation error = %v, want ErrRequestNotFound", err)
	}
	if err := c.Invalidate("request-missing"); !errors.Is(err, impl.ErrRequestNotFound) {
		t.Fatalf("unknown invalidation error = %v, want ErrRequestNotFound", err)
	}
	if got := c.RequestCount(); got != 2 {
		t.Fatalf("RequestCount after invalidation = %d, want 2", got)
	}
	mustAdmitRequest(t, c, "request-cap-d", "/admin/d")
	if got := c.RequestCount(); got != 3 {
		t.Fatalf("RequestCount after re-admit = %d, want 3", got)
	}
	if stats := c.Stats(); stats.Requests != 4 || stats.Invalidations != 1 {
		t.Fatalf("stats = %+v, want four requests and one invalidation", stats)
	}
}

func TestSnapshotRestorePreservesRuleCache(t *testing.T) {
	c := impl.NewWAFRuleCache(wafTestConfig())
	mustInstallRule(t, c, "rule-snap-block", "/admin", impl.ActionBlock, 10)
	mustInstallRule(t, c, "rule-snap-allow", "/public", impl.ActionAllow, 5)
	blocked := mustAdmitRequest(t, c, "request-snap-blocked", "/admin/panel")
	if blocked.Action != impl.ActionBlock || blocked.RuleRevision != 2 {
		t.Fatalf("blocked decision = %+v, want a block at rule revision 2", blocked)
	}
	allowed := mustAdmitRequest(t, c, "request-snap-allowed", "/public/index")
	if allowed.Action != impl.ActionAllow || allowed.RuleRevision != 2 {
		t.Fatalf("allowed decision = %+v, want an allow at rule revision 2", allowed)
	}
	if err := c.RemoveRule("rule-snap-allow"); err != nil {
		t.Fatalf("RemoveRule: %v", err)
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
	restored := impl.NewWAFRuleCache(wafTestConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.Generation(); got != 2 {
		t.Fatalf("restored generation = %d, want 2", got)
	}
	if got := restored.RuleRevision(); got != 3 {
		t.Fatalf("restored rule revision = %d, want 3", got)
	}
	if got := restored.RuleCount(); got != 1 {
		t.Fatalf("restored RuleCount = %d, want 1", got)
	}
	if got := restored.RequestCount(); got != 2 {
		t.Fatalf("restored RequestCount = %d, want 2", got)
	}
	if stored, ok := restored.Rule("rule-snap-block"); !ok || !stored.Enabled || stored.Revision != 1 || stored.Generation != 1 {
		t.Fatalf("restored block rule = %+v/%v, want the live rule", stored, ok)
	}
	if _, ok := restored.Rule("rule-snap-allow"); ok {
		t.Fatal("restored cache reports the removed rule as live")
	}
	stored, ok := restored.Decision("request-snap-blocked")
	if !ok || stored.Action != impl.ActionBlock || stored.RuleRevision != 2 || len(stored.Matched) != 1 || stored.Matched[0] != "rule-snap-block" {
		t.Fatalf("restored blocked decision = %+v/%v, want the original block", stored, ok)
	}
	stored, ok = restored.Decision("request-snap-allowed")
	if !ok || stored.Action != impl.ActionAllow || len(stored.Matched) != 1 || stored.Matched[0] != "rule-snap-allow" {
		t.Fatalf("restored allowed decision = %+v/%v, want the original allow", stored, ok)
	}
	updated, err := restored.UpdateRule("rule-snap-block", "/admin", impl.ActionAllow, 10)
	if err != nil {
		t.Fatalf("UpdateRule after restore: %v", err)
	}
	if updated.Revision != 2 || updated.Action != impl.ActionAllow {
		t.Fatalf("updated rule after restore = %+v, want revision 2 with the allow action", updated)
	}
	revised, err := restored.Revise("request-snap-blocked")
	if err != nil {
		t.Fatalf("Revise after restore: %v", err)
	}
	if revised.Action != impl.ActionAllow || revised.Revision != 2 || revised.RuleRevision != 4 {
		t.Fatalf("revised decision after restore = %+v, want the allow action at revision 2", revised)
	}
	stats := restored.Stats()
	if stats.Installs != 2 || stats.Removals != 1 || stats.Requests != 2 || stats.Updates != 1 || stats.Recomputes != 1 {
		t.Fatalf("restored stats = %+v, want the snapshotted counters plus one update and one recompute", stats)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(garbage) error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.RuleCount(); got != 1 {
		t.Fatalf("RuleCount after rejected restore = %d, want 1", got)
	}
	if got := restored.RequestCount(); got != 2 {
		t.Fatalf("RequestCount after rejected restore = %d, want 2", got)
	}
	if got := restored.Generation(); got != 2 {
		t.Fatalf("generation after rejected restore = %d, want 2", got)
	}
	if stored, ok := restored.Decision("request-snap-blocked"); !ok || stored.Revision != 2 || stored.Action != impl.ActionAllow {
		t.Fatalf("decision after rejected restore = %+v/%v, want the revised decision", stored, ok)
	}
}

func TestConcurrentReviseDistinctRequests(t *testing.T) {
	c := impl.NewWAFRuleCache(wafTestConfig())
	mustInstallRule(t, c, "rule-concurrent", "/admin", impl.ActionBlock, 10)
	const count = 8
	requestIDs := make([]string, count)
	for i := 0; i < count; i++ {
		requestIDs[i] = fmt.Sprintf("request-concurrent-%d", i)
		mustAdmitRequest(t, c, requestIDs[i], "/admin/panel")
	}
	if _, err := c.UpdateRule("rule-concurrent", "/admin", impl.ActionAllow, 10); err != nil {
		t.Fatalf("UpdateRule: %v", err)
	}
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for _, requestID := range requestIDs {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			decision, err := c.Revise(id)
			if err != nil {
				failures <- fmt.Errorf("Revise(%q): %w", id, err)
				return
			}
			if decision.Action != impl.ActionAllow || decision.Revision != 2 || decision.RuleRevision != 2 {
				failures <- fmt.Errorf("Revise(%q) decision = %+v", id, decision)
			}
		}(requestID)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent revise: %v", err)
	}
	if got := c.RequestCount(); got != count {
		t.Fatalf("RequestCount = %d, want %d", got, count)
	}
	stats := c.Stats()
	if stats.Recomputes != count || stats.Requests != count || stats.Updates != 1 {
		t.Fatalf("stats = %+v, want %d recomputes after one update", stats, count)
	}
	for _, requestID := range requestIDs {
		if stored, ok := c.Decision(requestID); !ok || stored.Revision != 2 || stored.RuleRevision != 2 || stored.Action != impl.ActionAllow {
			t.Fatalf("decision %q = %+v/%v, want the recomputed allow", requestID, stored, ok)
		}
	}
}
