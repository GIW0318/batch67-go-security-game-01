package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-attack-surface-inventory"
)

func testInventoryConfig() impl.Config {
	return impl.Config{
		MaxHosts:     8,
		MaxServices:  16,
		ScanRevision: 4,
		SealBudget:   4,
	}
}

func newTestInventory(t *testing.T, cfg impl.Config) *impl.Inventory {
	t.Helper()
	return impl.NewInventory(cfg)
}

func addTestRule(t *testing.T, inv *impl.Inventory, host string, port int, action string) impl.SurfaceRule {
	t.Helper()
	rule, err := inv.AddRule(host, port, action)
	if err != nil {
		t.Fatalf("AddRule(%s, %d, %s): %v", host, port, action, err)
	}
	return rule
}

func scanTestHost(t *testing.T, inv *impl.Inventory, host string, revision int) impl.ScanReport {
	t.Helper()
	report, err := inv.Scan(host, revision)
	if err != nil {
		t.Fatalf("Scan(%s, %d): %v", host, revision, err)
	}
	return report
}

func TestNewInventoryStartsEmpty(t *testing.T) {
	cfg := testInventoryConfig()
	inv := newTestInventory(t, cfg)
	if got := inv.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := inv.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh inventory", got)
	}
	if got := inv.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh inventory", got)
	}
	if got := inv.HostCount(); got != 0 {
		t.Fatalf("HostCount() = %d, want no hosts", got)
	}
	if got := inv.ServiceCount(); got != 0 {
		t.Fatalf("ServiceCount() = %d, want no services", got)
	}
	if got := inv.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() = %d, want no open tickets", got)
	}
	if _, ok := inv.Rule("h-1", 443); ok {
		t.Fatal("Rule(h-1, 443) reported a rule that was never added")
	}
	if got := inv.Rules("h-1"); len(got) != 0 {
		t.Fatalf("Rules(h-1) = %+v, want no rules", got)
	}
	if got := inv.Exposed("h-1"); len(got) != 0 {
		t.Fatalf("Exposed(h-1) = %+v, want no services", got)
	}
	if got := inv.Exposure(); len(got) != 0 {
		t.Fatalf("Exposure() = %+v, want no services", got)
	}
	if stats := inv.Stats(); stats.Hosts != 0 || stats.Rules != 0 || stats.Scans != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want a fresh inventory", stats)
	}
	audit, err := inv.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Hosts != 0 || audit.Services != 0 || audit.Rules != 0 || audit.Open != 0 || audit.Mismatched != 0 || audit.Generation != 1 {
		t.Fatalf("Audit() = %+v, want an empty inventory at generation 1", audit)
	}
	rule := addTestRule(t, inv, "h-1", 443, impl.ActionAllow)
	if rule.Generation != 2 || inv.Generation() != 2 {
		t.Fatalf("AddRule generation = %d and inventory generation = %d, want 2", rule.Generation, inv.Generation())
	}
	if got := inv.HostCount(); got != 1 {
		t.Fatalf("HostCount() = %d, want 1", got)
	}
	if got := inv.Rules("h-1"); len(got) != 1 || got[0].Port != 443 || got[0].Action != impl.ActionAllow {
		t.Fatalf("Rules(h-1) = %+v, want the allow rule on port 443", got)
	}
	stored, ok := inv.Rule("h-1", 443)
	if !ok || stored.Action != impl.ActionAllow || stored.Generation != 2 {
		t.Fatalf("Rule(h-1, 443) = %+v/%v, want the added rule", stored, ok)
	}
	if got := inv.ServiceCount(); got != 0 {
		t.Fatalf("ServiceCount() = %d, want no services before a scan", got)
	}
}

func TestConfigureAppliesBounds(t *testing.T) {
	inv := newTestInventory(t, testInventoryConfig())
	addTestRule(t, inv, "h-1", 443, impl.ActionAllow)
	addTestRule(t, inv, "h-2", 80, impl.ActionAllow)
	wider := impl.Config{MaxHosts: 8, MaxServices: 32, ScanRevision: 6, SealBudget: 6}
	if err := inv.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := inv.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := inv.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after two rules and one configuration", got)
	}
	scanTestHost(t, inv, "h-1", 4)
	if got := inv.Generation(); got != 5 {
		t.Fatalf("Generation() after the scan = %d, want 5", got)
	}
	backwards := wider
	backwards.ScanRevision = 3
	if err := inv.Configure(backwards); !errors.Is(err, impl.ErrRevisionOrder) {
		t.Fatalf("Configure below the applied revision = %v, want ErrRevisionOrder", err)
	}
	tooFewHosts := wider
	tooFewHosts.MaxHosts = 1
	if err := inv.Configure(tooFewHosts); !errors.Is(err, impl.ErrHostLimit) {
		t.Fatalf("Configure below the host count = %v, want ErrHostLimit", err)
	}
	if got := inv.Config(); got != wider {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, wider)
	}
	if got := inv.Generation(); got != 5 {
		t.Fatalf("Generation() after rejected configurations = %d, want 5", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testInventoryConfig()
	inv := newTestInventory(t, cfg)
	cases := []struct {
		name string
		cfg  impl.Config
	}{
		{"zero hosts", impl.Config{MaxHosts: 0, MaxServices: 8, ScanRevision: 4, SealBudget: 4}},
		{"negative hosts", impl.Config{MaxHosts: -2, MaxServices: 8, ScanRevision: 4, SealBudget: 4}},
		{"zero services", impl.Config{MaxHosts: 4, MaxServices: 0, ScanRevision: 4, SealBudget: 4}},
		{"zero revision", impl.Config{MaxHosts: 4, MaxServices: 8, ScanRevision: 0, SealBudget: 4}},
		{"negative revision", impl.Config{MaxHosts: 4, MaxServices: 8, ScanRevision: -3, SealBudget: 4}},
		{"zero seal budget", impl.Config{MaxHosts: 4, MaxServices: 8, ScanRevision: 4, SealBudget: 0}},
	}
	for _, testCase := range cases {
		if err := inv.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := inv.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := inv.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestAddAndQueryRules(t *testing.T) {
	inv := newTestInventory(t, testInventoryConfig())
	first := addTestRule(t, inv, "h-1", 443, impl.ActionAllow)
	if first.Generation != 2 {
		t.Fatalf("first AddRule generation = %d, want 2", first.Generation)
	}
	second := addTestRule(t, inv, "h-1", 22, impl.ActionDeny)
	if second.Generation != 3 {
		t.Fatalf("second AddRule generation = %d, want 3", second.Generation)
	}
	third := addTestRule(t, inv, "h-1", 80, impl.ActionAllow)
	if third.Generation != 4 {
		t.Fatalf("third AddRule generation = %d, want 4", third.Generation)
	}
	rules := inv.Rules("h-1")
	if len(rules) != 3 || rules[0].Port != 22 || rules[1].Port != 80 || rules[2].Port != 443 {
		t.Fatalf("Rules(h-1) = %+v, want ports 22, 80 and 443", rules)
	}
	stored, ok := inv.Rule("h-1", 80)
	if !ok || stored.Action != impl.ActionAllow || stored.Generation != 4 {
		t.Fatalf("Rule(h-1, 80) = %+v/%v, want the third rule", stored, ok)
	}
	if got := inv.HostCount(); got != 1 {
		t.Fatalf("HostCount() = %d, want 1", got)
	}
	if got := inv.ServiceCount(); got != 0 {
		t.Fatalf("ServiceCount() = %d, want no services before a scan", got)
	}
	if got := inv.Exposure(); len(got) != 0 {
		t.Fatalf("Exposure() = %+v, want no services before a scan", got)
	}
	if stats := inv.Stats(); stats.Hosts != 1 || stats.Rules != 3 || stats.Services != 0 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want one host with three rules", stats)
	}
}

func TestScanOpensAllowedServices(t *testing.T) {
	inv := newTestInventory(t, testInventoryConfig())
	addTestRule(t, inv, "h-1", 443, impl.ActionAllow)
	addTestRule(t, inv, "h-1", 22, impl.ActionDeny)
	addTestRule(t, inv, "h-1", 80, impl.ActionAllow)
	report := scanTestHost(t, inv, "h-1", 4)
	if report.Host != "h-1" || report.Revision != 4 || report.Opened != 2 || report.Closed != 1 || report.Services != 3 {
		t.Fatalf("Scan = %+v, want two open, one closed and three services at revision 4", report)
	}
	if report.Generation != 5 {
		t.Fatalf("Scan generation = %d, want 5", report.Generation)
	}
	if got := inv.Revision(); got != 4 {
		t.Fatalf("Revision() = %d, want 4", got)
	}
	if got := inv.ServiceCount(); got != 3 {
		t.Fatalf("ServiceCount() = %d, want 3", got)
	}
	exposed := inv.Exposed("h-1")
	if len(exposed) != 2 || exposed[0].Port != 80 || exposed[1].Port != 443 {
		t.Fatalf("Exposed(h-1) = %+v, want ports 80 and 443", exposed)
	}
	for _, entry := range exposed {
		if entry.State != impl.SurfaceOpen || entry.Host != "h-1" || entry.Revision != 4 {
			t.Fatalf("Exposed entry = %+v, want an open service of h-1 at revision 4", entry)
		}
	}
	if got := inv.Exposure(); len(got) != 2 {
		t.Fatalf("Exposure() = %+v, want two open services", got)
	}
	audit, err := inv.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Hosts != 1 || audit.Services != 3 || audit.Rules != 3 || audit.Open != 2 || audit.Mismatched != 0 || audit.Revision != 4 {
		t.Fatalf("Audit() = %+v, want two open services and no mismatch", audit)
	}
	if stats := inv.Stats(); stats.Open != 2 || stats.Closed != 1 || stats.Scans != 1 {
		t.Fatalf("Stats() = %+v, want two open, one closed and one scan", stats)
	}
}

func TestSealReconcilesAndDropsClosedServices(t *testing.T) {
	inv := newTestInventory(t, testInventoryConfig())
	addTestRule(t, inv, "h-1", 443, impl.ActionAllow)
	addTestRule(t, inv, "h-1", 22, impl.ActionDeny)
	addTestRule(t, inv, "h-1", 80, impl.ActionAllow)
	scanTestHost(t, inv, "h-1", 4)
	report, err := inv.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if report.Examined != 3 || report.Sealed != 1 || report.Open != 2 || report.Mismatched != 0 {
		t.Fatalf("Seal = %+v, want three examined, one sealed and two open", report)
	}
	if report.BudgetLeft != 1 {
		t.Fatalf("Seal budget left = %d, want 1", report.BudgetLeft)
	}
	if report.Generation != 6 {
		t.Fatalf("Seal generation = %d, want 6", report.Generation)
	}
	if got := inv.ServiceCount(); got != 2 {
		t.Fatalf("ServiceCount() after sealing = %d, want 2", got)
	}
	if got := inv.Exposed("h-1"); len(got) != 2 {
		t.Fatalf("Exposed(h-1) after sealing = %+v, want two open services", got)
	}
	again, err := inv.Seal()
	if err != nil {
		t.Fatalf("repeated Seal: %v", err)
	}
	if again.Examined != 2 || again.Sealed != 0 || again.Open != 2 || again.BudgetLeft != 2 || again.Generation != 6 {
		t.Fatalf("repeated Seal = %+v, want no change at generation 6", again)
	}
	if stats := inv.Stats(); stats.Seals != 2 || stats.Open != 2 {
		t.Fatalf("Stats() = %+v, want two seals and two open services", stats)
	}
}

func TestTwoPhaseScanCommitAndAbort(t *testing.T) {
	inv := newTestInventory(t, testInventoryConfig())
	addTestRule(t, inv, "h-1", 443, impl.ActionAllow)
	addTestRule(t, inv, "h-1", 22, impl.ActionDeny)
	ticket, err := inv.BeginScan("h-1", 4)
	if err != nil {
		t.Fatalf("BeginScan: %v", err)
	}
	if ticket.TicketID == "" || ticket.Host != "h-1" || ticket.Revision != 4 || ticket.Rules != 2 {
		t.Fatalf("BeginScan = %+v, want an open ticket for h-1 at revision 4", ticket)
	}
	if got := inv.TicketCount(); got != 1 {
		t.Fatalf("TicketCount() = %d, want 1", got)
	}
	if got := inv.ServiceCount(); got != 0 {
		t.Fatalf("ServiceCount() = %d, want no services before the commit", got)
	}
	if got := inv.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 before the commit", got)
	}
	report, err := inv.CommitScan(ticket.TicketID)
	if err != nil {
		t.Fatalf("CommitScan: %v", err)
	}
	if report.Opened != 1 || report.Closed != 1 || report.Services != 2 || report.Revision != 4 {
		t.Fatalf("CommitScan = %+v, want one open and one closed service at revision 4", report)
	}
	if got := inv.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() after the commit = %d, want 0", got)
	}
	if got := inv.ServiceCount(); got != 2 {
		t.Fatalf("ServiceCount() after the commit = %d, want 2", got)
	}
	second, err := inv.BeginScan("h-1", 4)
	if err != nil {
		t.Fatalf("BeginScan for the abort: %v", err)
	}
	if err := inv.AbortScan(second.TicketID); err != nil {
		t.Fatalf("AbortScan: %v", err)
	}
	if got := inv.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() after the abort = %d, want 0", got)
	}
	if got := inv.ServiceCount(); got != 2 {
		t.Fatalf("ServiceCount() after the abort = %d, want 2", got)
	}
	if got := inv.Revision(); got != 4 {
		t.Fatalf("Revision() after the abort = %d, want 4", got)
	}
	if stats := inv.Stats(); stats.Scans != 1 {
		t.Fatalf("Stats() = %+v, want one committed scan", stats)
	}
}

func TestAddRuleRejectsInvalidRules(t *testing.T) {
	inv := newTestInventory(t, testInventoryConfig())
	cases := []struct {
		name   string
		host   string
		port   int
		action string
	}{
		{"empty host", "", 443, impl.ActionAllow},
		{"zero port", "h-1", 0, impl.ActionAllow},
		{"port above the transport range", "h-1", 65536, impl.ActionAllow},
		{"unknown action", "h-1", 443, "maybe"},
	}
	for _, testCase := range cases {
		if _, err := inv.AddRule(testCase.host, testCase.port, testCase.action); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("AddRule(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	addTestRule(t, inv, "h-1", 443, impl.ActionAllow)
	if _, err := inv.AddRule("h-1", 443, impl.ActionDeny); !errors.Is(err, impl.ErrRuleExists) {
		t.Fatalf("AddRule on an existing host and port = %v, want ErrRuleExists", err)
	}
	if got := inv.HostCount(); got != 1 {
		t.Fatalf("HostCount() after rejected rules = %d, want 1", got)
	}
	if got := inv.Rules("h-1"); len(got) != 1 || got[0].Action != impl.ActionAllow {
		t.Fatalf("Rules(h-1) after rejected rules = %+v, want the original allow rule", got)
	}
	if got := inv.Generation(); got != 2 {
		t.Fatalf("Generation() after rejected rules = %d, want 2", got)
	}
	if stats := inv.Stats(); stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want five rejections", stats)
	}
}

func TestRemoveRuleAndHost(t *testing.T) {
	inv := newTestInventory(t, testInventoryConfig())
	addTestRule(t, inv, "h-1", 443, impl.ActionAllow)
	addTestRule(t, inv, "h-1", 80, impl.ActionAllow)
	removed, err := inv.RemoveRule("h-1", 80)
	if err != nil {
		t.Fatalf("RemoveRule: %v", err)
	}
	if !removed {
		t.Fatal("RemoveRule(h-1, 80) reported no stored rule")
	}
	if _, ok := inv.Rule("h-1", 80); ok {
		t.Fatal("Rule(h-1, 80) survived RemoveRule")
	}
	if got := inv.Rules("h-1"); len(got) != 1 || got[0].Port != 443 {
		t.Fatalf("Rules(h-1) = %+v, want only port 443", got)
	}
	again, err := inv.RemoveRule("h-1", 80)
	if err != nil {
		t.Fatalf("repeated RemoveRule: %v", err)
	}
	if again {
		t.Fatal("repeated RemoveRule(h-1, 80) reported a stored rule")
	}
	if _, err := inv.RemoveRule("", 80); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RemoveRule with an empty host = %v, want ErrInvalidArgument", err)
	}
	if _, err := inv.RemoveRule("h-9", 80); !errors.Is(err, impl.ErrHostUnknown) {
		t.Fatalf("RemoveRule on an unknown host = %v, want ErrHostUnknown", err)
	}
	removedRules, err := inv.RemoveHost("h-1")
	if err != nil {
		t.Fatalf("RemoveHost: %v", err)
	}
	if removedRules != 1 {
		t.Fatalf("RemoveHost removed %d rules, want 1", removedRules)
	}
	if got := inv.HostCount(); got != 0 {
		t.Fatalf("HostCount() after RemoveHost = %d, want 0", got)
	}
	if stats := inv.Stats(); stats.Rejected != 2 || stats.Rules != 0 {
		t.Fatalf("Stats() = %+v, want two rejections and no rules", stats)
	}
}

func TestScanRejectsInvalidRequests(t *testing.T) {
	inv := newTestInventory(t, testInventoryConfig())
	addTestRule(t, inv, "h-1", 443, impl.ActionAllow)
	if _, err := inv.Scan("", 4); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Scan with an empty host = %v, want ErrInvalidArgument", err)
	}
	if _, err := inv.Scan("h-2", 4); !errors.Is(err, impl.ErrHostUnknown) {
		t.Fatalf("Scan on an unknown host = %v, want ErrHostUnknown", err)
	}
	if _, err := inv.Scan("h-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Scan with revision 0 = %v, want ErrInvalidArgument", err)
	}
	if _, err := inv.Scan("h-1", 5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Scan above the configured revision = %v, want ErrInvalidArgument", err)
	}
	if got := inv.ServiceCount(); got != 0 {
		t.Fatalf("ServiceCount() after rejected scans = %d, want 0", got)
	}
	if got := inv.Revision(); got != 0 {
		t.Fatalf("Revision() after rejected scans = %d, want 0", got)
	}
	if got := inv.Generation(); got != 2 {
		t.Fatalf("Generation() after rejected scans = %d, want 2", got)
	}
	if stats := inv.Stats(); stats.Scans != 0 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want four rejections and no scans", stats)
	}
}

func TestHostAndServiceCapacity(t *testing.T) {
	cfg := impl.Config{MaxHosts: 2, MaxServices: 3, ScanRevision: 4, SealBudget: 2}
	inv := newTestInventory(t, cfg)
	for port := 1; port <= 4; port++ {
		addTestRule(t, inv, "h-1", port, impl.ActionAllow)
	}
	addTestRule(t, inv, "h-2", 443, impl.ActionAllow)
	if _, err := inv.AddRule("h-3", 443, impl.ActionAllow); !errors.Is(err, impl.ErrHostLimit) {
		t.Fatalf("AddRule for a third host = %v, want ErrHostLimit", err)
	}
	if _, err := inv.Scan("h-1", 4); !errors.Is(err, impl.ErrServiceLimit) {
		t.Fatalf("Scan above the service capacity = %v, want ErrServiceLimit", err)
	}
	if got := inv.ServiceCount(); got != 0 {
		t.Fatalf("ServiceCount() after the rejected scan = %d, want 0", got)
	}
	wider := cfg
	wider.MaxServices = 4
	if err := inv.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	report := scanTestHost(t, inv, "h-1", 4)
	if report.Opened != 4 || report.Services != 4 {
		t.Fatalf("Scan after widening = %+v, want four open services", report)
	}
	if got := inv.ServiceCount(); got != 4 {
		t.Fatalf("ServiceCount() = %d, want 4", got)
	}
	if stats := inv.Stats(); stats.Rejected != 2 || stats.Hosts != 2 {
		t.Fatalf("Stats() = %+v, want two rejections and two hosts", stats)
	}
}

func TestSealStaysWithinBudget(t *testing.T) {
	cfg := testInventoryConfig()
	cfg.SealBudget = 2
	inv := newTestInventory(t, cfg)
	addTestRule(t, inv, "h-1", 443, impl.ActionAllow)
	addTestRule(t, inv, "h-1", 22, impl.ActionDeny)
	addTestRule(t, inv, "h-1", 80, impl.ActionAllow)
	scanTestHost(t, inv, "h-1", 4)
	first, err := inv.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if first.Examined != 2 || first.Sealed != 1 || first.Open != 2 || first.BudgetLeft != 0 {
		t.Fatalf("first Seal = %+v, want two examined, one sealed and no budget left", first)
	}
	if first.Generation != 6 {
		t.Fatalf("first Seal generation = %d, want 6", first.Generation)
	}
	second, err := inv.Seal()
	if err != nil {
		t.Fatalf("second Seal: %v", err)
	}
	if second.Examined != 1 || second.Sealed != 0 || second.Open != 2 || second.BudgetLeft != 1 || second.Generation != 6 {
		t.Fatalf("second Seal = %+v, want one examined and no change", second)
	}
	if got := inv.ServiceCount(); got != 2 {
		t.Fatalf("ServiceCount() after the passes = %d, want 2", got)
	}
	if got := inv.Exposed("h-1"); len(got) != 2 || got[0].Port != 80 || got[1].Port != 443 {
		t.Fatalf("Exposed(h-1) = %+v, want the two open services", got)
	}
}

func TestSnapshotRoundTripKeepsExposure(t *testing.T) {
	cfg := testInventoryConfig()
	inv := newTestInventory(t, cfg)
	addTestRule(t, inv, "h-1", 443, impl.ActionAllow)
	addTestRule(t, inv, "h-1", 22, impl.ActionDeny)
	scanTestHost(t, inv, "h-1", 4)
	data, err := inv.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewInventory(impl.Config{MaxHosts: 2, MaxServices: 2, ScanRevision: 2, SealBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.HostCount(); got != 1 {
		t.Fatalf("HostCount() after restore = %d, want 1", got)
	}
	if got := fresh.ServiceCount(); got != 2 {
		t.Fatalf("ServiceCount() after restore = %d, want 2", got)
	}
	if got := fresh.Revision(); got != 4 {
		t.Fatalf("Revision() after restore = %d, want 4", got)
	}
	if got := fresh.Generation(); got != inv.Generation() {
		t.Fatalf("Generation() after restore = %d, want %d", got, inv.Generation())
	}
	exposed := fresh.Exposed("h-1")
	if len(exposed) != 1 || exposed[0].Port != 443 || exposed[0].State != impl.SurfaceOpen {
		t.Fatalf("Exposed(h-1) after restore = %+v, want the open 443 service", exposed)
	}
	addTestRule(t, fresh, "h-1", 8080, impl.ActionAllow)
	report := scanTestHost(t, fresh, "h-1", 4)
	if report.Opened != 2 || report.Closed != 1 || report.Services != 3 {
		t.Fatalf("Scan after restore = %+v, want two open and one closed service", report)
	}
	if got := fresh.Exposed("h-1"); len(got) != 2 || got[0].Port != 443 || got[1].Port != 8080 {
		t.Fatalf("Exposed(h-1) after the scan = %+v, want ports 443 and 8080", got)
	}
	if stats := fresh.Stats(); stats.Scans != 2 {
		t.Fatalf("Stats() after restore = %+v, want two scans", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	inv := newTestInventory(t, testInventoryConfig())
	addTestRule(t, inv, "h-1", 443, impl.ActionAllow)
	addTestRule(t, inv, "h-1", 22, impl.ActionDeny)
	scanTestHost(t, inv, "h-1", 4)
	good, err := inv.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-an-exposure-list"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	generation := inv.Generation()
	for i, payload := range payloads {
		if err := inv.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := inv.HostCount(); got != 1 {
			t.Fatalf("HostCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := inv.ServiceCount(); got != 2 {
			t.Fatalf("ServiceCount() after rejected payload %d = %d, want 2", i, got)
		}
		if got := inv.Exposed("h-1"); len(got) != 1 || got[0].Port != 443 {
			t.Fatalf("Exposed(h-1) after rejected payload %d = %+v, want port 443", i, got)
		}
		if got := inv.Revision(); got != 4 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 4", i, got)
		}
		if got := inv.Generation(); got != generation {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, generation)
		}
	}
	addTestRule(t, inv, "h-1", 8080, impl.ActionAllow)
	report := scanTestHost(t, inv, "h-1", 4)
	if report.Services != 3 {
		t.Fatalf("Scan after the rejected payloads = %+v, want three services", report)
	}
	if stats := inv.Stats(); stats.Rejected != 0 || stats.Scans != 2 {
		t.Fatalf("Stats() after the rejected payloads = %+v, want the live inventory untouched", stats)
	}
}

func TestParallelRuleAddsDistinctHosts(t *testing.T) {
	cfg := testInventoryConfig()
	cfg.MaxHosts = 16
	inv := newTestInventory(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			host := fmt.Sprintf("h-%d", index)
			if _, err := inv.AddRule(host, 443, impl.ActionAllow); err != nil {
				failures <- fmt.Errorf("AddRule(%s): %w", host, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel add: %v", err)
	}
	if got := inv.HostCount(); got != 6 {
		t.Fatalf("HostCount() = %d, want 6", got)
	}
	for i := 0; i < 6; i++ {
		host := fmt.Sprintf("h-%d", i)
		if got := inv.Rules(host); len(got) != 1 || got[0].Port != 443 {
			t.Fatalf("Rules(%s) = %+v, want the single 443 rule", host, got)
		}
	}
	if got := inv.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7", got)
	}
	if stats := inv.Stats(); stats.Hosts != 6 || stats.Rules != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent hosts", stats)
	}
}
