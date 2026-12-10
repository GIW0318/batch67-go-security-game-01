package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-trap-arming-network"
)

func testTrapConfig() impl.TrapConfig {
	return impl.TrapConfig{
		MaxTraps:      8,
		MaxLinks:      16,
		TriggerBudget: 16,
		SealBudget:    2,
	}
}

func newTrapNetwork(t *testing.T, cfg impl.TrapConfig) *impl.TrapArmingNetwork {
	t.Helper()
	return impl.NewTrapArmingNetwork(cfg)
}

func addTrap(t *testing.T, network *impl.TrapArmingNetwork, trapID string) impl.TrapView {
	t.Helper()
	view, err := network.AddTrap(trapID)
	if err != nil {
		t.Fatalf("AddTrap(%s): %v", trapID, err)
	}
	return view
}

func armTrap(t *testing.T, network *impl.TrapArmingNetwork, trapID string) impl.TrapView {
	t.Helper()
	view, err := network.Arm(trapID)
	if err != nil {
		t.Fatalf("Arm(%s): %v", trapID, err)
	}
	return view
}

func linkTraps(t *testing.T, network *impl.TrapArmingNetwork, from, to string, delay int) {
	t.Helper()
	if err := network.Link(from, to, delay); err != nil {
		t.Fatalf("Link(%s, %s, %d): %v", from, to, delay, err)
	}
}

func triggerTrap(t *testing.T, network *impl.TrapArmingNetwork, trapID string) impl.TriggerReport {
	t.Helper()
	report, err := network.Trigger(trapID)
	if err != nil {
		t.Fatalf("Trigger(%s): %v", trapID, err)
	}
	return report
}

func trapIndex(traps []impl.TrapView) map[string]impl.TrapView {
	index := make(map[string]impl.TrapView, len(traps))
	for _, trap := range traps {
		index[trap.TrapID] = trap
	}
	return index
}

func TestNewTrapNetworkStartsEmpty(t *testing.T) {
	cfg := testTrapConfig()
	network := newTrapNetwork(t, cfg)
	if got := network.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := network.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh network", got)
	}
	if got := network.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh network", got)
	}
	if _, ok := network.Trap("trap-a"); ok {
		t.Fatal("Trap reported a trap that was never registered")
	}
	if got := network.Traps(); len(got) != 0 {
		t.Fatalf("Traps() = %+v, want none", got)
	}
	if got := network.Links(); len(got) != 0 {
		t.Fatalf("Links() = %+v, want none", got)
	}
	if got := network.Downstream("trap-a"); len(got) != 0 {
		t.Fatalf("Downstream(trap-a) = %+v, want none", got)
	}
	if got := network.Upstream("trap-a"); len(got) != 0 {
		t.Fatalf("Upstream(trap-a) = %+v, want none", got)
	}
	if got := network.Armed(); len(got) != 0 {
		t.Fatalf("Armed() = %+v, want none", got)
	}
	if got := network.ArmedCount(); got != 0 {
		t.Fatalf("ArmedCount() = %d, want 0", got)
	}
	if network.IsArmed("trap-a") {
		t.Fatal("IsArmed reported an armed trap on a fresh network")
	}
	if got := network.ChainArmed("trap-a"); len(got) != 0 {
		t.Fatalf("ChainArmed(trap-a) = %+v, want none", got)
	}
	if got := network.TriggerPending(); got != 0 {
		t.Fatalf("TriggerPending() = %d, want 0", got)
	}
	view := addTrap(t, network, "trap-a")
	if view.TrapID != "trap-a" || view.Armed || view.Generation != 1 || view.Outgoing != 0 || view.Incoming != 0 || view.Revision != 1 {
		t.Fatalf("AddTrap = %+v, want an unarmed first generation trap at revision 1", view)
	}
	stats := network.Stats()
	if stats.Traps != 1 || stats.Links != 0 || stats.Armed != 0 || stats.Arms != 0 || stats.Generation != 1 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want one unarmed trap", stats)
	}
}

func TestConfigureAppliesBounds(t *testing.T) {
	network := newTrapNetwork(t, testTrapConfig())
	wider := impl.TrapConfig{MaxTraps: 16, MaxLinks: 32, TriggerBudget: 32, SealBudget: 4}
	if err := network.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := network.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := network.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one configuration", got)
	}
	if got := network.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 because configuration leaves the arming generation alone", got)
	}
	narrow := wider
	narrow.MaxTraps = 1
	narrow.MaxLinks = 1
	narrow.TriggerBudget = 1
	narrow.SealBudget = 1
	if err := network.Configure(narrow); err != nil {
		t.Fatalf("Configure narrow: %v", err)
	}
	if got := network.Revision(); got != 2 {
		t.Fatalf("Revision() = %d, want 2 after the second configuration", got)
	}
	addTrap(t, network, "trap-a")
	if _, err := network.AddTrap("trap-b"); !errors.Is(err, impl.ErrTrapLimit) {
		t.Fatalf("AddTrap beyond the narrowed bound = %v, want ErrTrapLimit", err)
	}
	if got := network.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testTrapConfig()
	network := newTrapNetwork(t, cfg)
	cases := []struct {
		name string
		cfg  impl.TrapConfig
	}{
		{"zero traps", impl.TrapConfig{MaxTraps: 0, MaxLinks: 4, TriggerBudget: 2, SealBudget: 2}},
		{"negative links", impl.TrapConfig{MaxTraps: 4, MaxLinks: -1, TriggerBudget: 2, SealBudget: 2}},
		{"zero trigger budget", impl.TrapConfig{MaxTraps: 4, MaxLinks: 4, TriggerBudget: 0, SealBudget: 2}},
		{"negative seal budget", impl.TrapConfig{MaxTraps: 4, MaxLinks: 4, TriggerBudget: 2, SealBudget: -3}},
	}
	for _, testCase := range cases {
		if err := network.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := network.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := network.Revision(); got != 0 {
		t.Fatalf("Revision() after rejected configurations = %d, want 0", got)
	}
	if got := network.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxLinks = 24
	if err := network.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := network.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted configuration", got)
	}
}

func TestAddTrapLinkAndUnlink(t *testing.T) {
	network := newTrapNetwork(t, testTrapConfig())
	addTrap(t, network, "trap-a")
	addTrap(t, network, "trap-b")
	addTrap(t, network, "trap-c")
	linkTraps(t, network, "trap-a", "trap-b", 2)
	linkTraps(t, network, "trap-a", "trap-c", 1)
	if got := network.Revision(); got != 5 {
		t.Fatalf("Revision() = %d, want 5 after three traps and two links", got)
	}
	a, ok := network.Trap("trap-a")
	if !ok || a.Outgoing != 2 || a.Incoming != 0 || a.Armed || a.Generation != 1 {
		t.Fatalf("Trap(trap-a) = %+v/%v, want two outgoing links", a, ok)
	}
	b, ok := network.Trap("trap-b")
	if !ok || b.Incoming != 1 || b.Outgoing != 0 {
		t.Fatalf("Trap(trap-b) = %+v/%v, want one incoming link", b, ok)
	}
	links := network.Links()
	if len(links) != 2 || links[0].From != "trap-a" || links[0].To != "trap-c" || links[1].To != "trap-b" {
		t.Fatalf("Links() = %+v, want the two links from trap-a in ascending target order", links)
	}
	if got := network.Downstream("trap-a"); len(got) != 2 || got[0] != "trap-b" || got[1] != "trap-c" {
		t.Fatalf("Downstream(trap-a) = %+v, want trap-b and trap-c", got)
	}
	if got := network.Upstream("trap-c"); len(got) != 1 || got[0] != "trap-a" {
		t.Fatalf("Upstream(trap-c) = %+v, want trap-a", got)
	}
	if err := network.Unlink("trap-a", "trap-b"); err != nil {
		t.Fatalf("Unlink: %v", err)
	}
	if got := network.Revision(); got != 6 {
		t.Fatalf("Revision() after Unlink = %d, want 6", got)
	}
	if got := network.Links(); len(got) != 1 || got[0].To != "trap-c" {
		t.Fatalf("Links() after Unlink = %+v, want trap-a to trap-c only", got)
	}
	if got := network.Downstream("trap-a"); len(got) != 1 || got[0] != "trap-c" {
		t.Fatalf("Downstream(trap-a) after Unlink = %+v, want trap-c only", got)
	}
	if got := network.Upstream("trap-b"); len(got) != 0 {
		t.Fatalf("Upstream(trap-b) after Unlink = %+v, want none", got)
	}
	if err := network.Unlink("trap-a", "trap-b"); !errors.Is(err, impl.ErrLinkUnknown) {
		t.Fatalf("repeated Unlink = %v, want ErrLinkUnknown", err)
	}
	stats := network.Stats()
	if stats.Traps != 3 || stats.Links != 1 || stats.Rejected != 1 || stats.Revision != 6 {
		t.Fatalf("Stats() = %+v, want three traps, one link and one rejection", stats)
	}
}

func TestArmAndDisarm(t *testing.T) {
	network := newTrapNetwork(t, testTrapConfig())
	addTrap(t, network, "trap-a")
	armed := armTrap(t, network, "trap-a")
	if !armed.Armed || armed.Generation != 2 || armed.Revision != 2 {
		t.Fatalf("Arm = %+v, want an armed trap at generation 2 and revision 2", armed)
	}
	if got := network.Generation(); got != 2 {
		t.Fatalf("Generation() after Arm = %d, want 2", got)
	}
	if !network.IsArmed("trap-a") {
		t.Fatal("IsArmed reported the armed trap as unarmed")
	}
	if got := network.Armed(); len(got) != 1 || got[0] != "trap-a" {
		t.Fatalf("Armed() = %+v, want trap-a", got)
	}
	if got := network.ArmedCount(); got != 1 {
		t.Fatalf("ArmedCount() = %d, want 1", got)
	}
	if got := network.ChainArmed("trap-a"); len(got) != 1 || got[0] != "trap-a" {
		t.Fatalf("ChainArmed(trap-a) = %+v, want trap-a", got)
	}
	if _, err := network.Arm("trap-a"); !errors.Is(err, impl.ErrAlreadyArmed) {
		t.Fatalf("repeated Arm = %v, want ErrAlreadyArmed", err)
	}
	disarmed, err := network.Disarm("trap-a")
	if err != nil {
		t.Fatalf("Disarm: %v", err)
	}
	if disarmed.Armed || disarmed.Generation != 3 || disarmed.Revision != 3 {
		t.Fatalf("Disarm = %+v, want an unarmed trap at generation 3 and revision 3", disarmed)
	}
	if got := network.Generation(); got != 3 {
		t.Fatalf("Generation() after Disarm = %d, want 3", got)
	}
	if got := network.ArmedCount(); got != 0 {
		t.Fatalf("ArmedCount() after Disarm = %d, want 0", got)
	}
	if _, err := network.Disarm("trap-a"); !errors.Is(err, impl.ErrUnarmed) {
		t.Fatalf("repeated Disarm = %v, want ErrUnarmed", err)
	}
	stats := network.Stats()
	if stats.Arms != 1 || stats.Disarms != 1 || stats.Armed != 0 || stats.Rejected != 2 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want one arm, one disarm and two rejections", stats)
	}
}

func TestTriggerPropagatesDepthFirst(t *testing.T) {
	cfg := testTrapConfig()
	network := newTrapNetwork(t, cfg)
	for _, trapID := range []string{"trap-a", "trap-b", "trap-c", "trap-d"} {
		addTrap(t, network, trapID)
	}
	linkTraps(t, network, "trap-a", "trap-b", 1)
	linkTraps(t, network, "trap-a", "trap-c", 3)
	linkTraps(t, network, "trap-b", "trap-d", 1)
	for _, trapID := range []string{"trap-a", "trap-b", "trap-c", "trap-d"} {
		armTrap(t, network, trapID)
	}
	if got := network.Revision(); got != 11 {
		t.Fatalf("Revision() = %d, want 11", got)
	}
	report := triggerTrap(t, network, "trap-a")
	if len(report.Triggered) != 4 || report.Triggered[0] != "trap-a" || report.Triggered[1] != "trap-b" || report.Triggered[2] != "trap-d" || report.Triggered[3] != "trap-c" {
		t.Fatalf("Trigger = %+v, want depth first trap-a, trap-b, trap-d, trap-c", report)
	}
	if report.Visited != 4 || report.Remaining != 0 || report.BudgetLeft != cfg.TriggerBudget-4 || report.Generation != 5 || report.Revision != 11 {
		t.Fatalf("Trigger report = %+v, want four visited traps at arming generation 5", report)
	}
	if got := network.Revision(); got != 11 {
		t.Fatalf("Revision() after Trigger = %d, want 11 because triggering changes no state", got)
	}
	if got := network.ChainArmed("trap-a"); len(got) != 4 || got[0] != "trap-a" || got[1] != "trap-b" || got[2] != "trap-c" || got[3] != "trap-d" {
		t.Fatalf("ChainArmed(trap-a) = %+v, want all four armed traps in ascending order", got)
	}
	stats := network.Stats()
	if stats.Triggers != 1 || stats.Triggered != 4 || stats.Armed != 4 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one wave over four armed traps", stats)
	}
}

func TestSealRespectsBudget(t *testing.T) {
	cfg := testTrapConfig()
	cfg.MaxTraps = 8
	cfg.SealBudget = 2
	network := newTrapNetwork(t, cfg)
	for index := 0; index < 5; index++ {
		addTrap(t, network, fmt.Sprintf("trap-%d", index))
	}
	for index := 0; index < 5; index++ {
		armTrap(t, network, fmt.Sprintf("trap-%d", index))
	}
	if got := network.Revision(); got != 10 {
		t.Fatalf("Revision() = %d, want 10", got)
	}
	first, err := network.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if first.Examined != 2 || first.Sealed != 0 || first.Stale != 0 || first.Remaining != 3 || first.BudgetLeft != 0 || first.Generation != 6 {
		t.Fatalf("first Seal = %+v, want two of five traps at arming generation 6", first)
	}
	second, err := network.Seal()
	if err != nil {
		t.Fatalf("second Seal: %v", err)
	}
	if second.Examined != 2 || second.Remaining != 1 || second.BudgetLeft != 0 {
		t.Fatalf("second Seal = %+v, want the next two traps", second)
	}
	third, err := network.Seal()
	if err != nil {
		t.Fatalf("third Seal: %v", err)
	}
	if third.Examined != 1 || third.Remaining != 0 || third.BudgetLeft != 1 {
		t.Fatalf("third Seal = %+v, want the last trap and one unused inspection", third)
	}
	fourth, err := network.Seal()
	if err != nil {
		t.Fatalf("fourth Seal: %v", err)
	}
	if fourth.Examined != 2 || fourth.Remaining != 3 || fourth.BudgetLeft != 0 {
		t.Fatalf("fourth Seal = %+v, want the cycle to wrap", fourth)
	}
	if got := network.Revision(); got != 10 {
		t.Fatalf("Revision() after the seals = %d, want 10", got)
	}
	stats := network.Stats()
	if stats.Seals != 4 || stats.Traps != 5 || stats.Armed != 5 {
		t.Fatalf("Stats() = %+v, want four seals over five armed traps", stats)
	}
}

func TestAddTrapRejectsInvalid(t *testing.T) {
	cfg := testTrapConfig()
	cfg.MaxTraps = 2
	network := newTrapNetwork(t, cfg)
	addTrap(t, network, "trap-a")
	addTrap(t, network, "trap-b")
	if _, err := network.AddTrap("trap-a"); !errors.Is(err, impl.ErrTrapExists) {
		t.Fatalf("duplicate AddTrap = %v, want ErrTrapExists", err)
	}
	if _, err := network.AddTrap(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddTrap with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := network.AddTrap("trap-c"); !errors.Is(err, impl.ErrTrapLimit) {
		t.Fatalf("AddTrap beyond the bound = %v, want ErrTrapLimit", err)
	}
	stats := network.Stats()
	if stats.Traps != 2 || stats.Rejected != 3 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want two traps and three rejections", stats)
	}
}

func TestLinkRejectsInvalidChains(t *testing.T) {
	cfg := testTrapConfig()
	cfg.MaxTraps = 5
	cfg.MaxLinks = 3
	network := newTrapNetwork(t, cfg)
	for _, trapID := range []string{"trap-a", "trap-b", "trap-c", "trap-d"} {
		addTrap(t, network, trapID)
	}
	linkTraps(t, network, "trap-a", "trap-b", 1)
	linkTraps(t, network, "trap-b", "trap-c", 1)
	if err := network.Link("trap-a", "trap-b", 2); !errors.Is(err, impl.ErrLinkExists) {
		t.Fatalf("duplicate Link = %v, want ErrLinkExists", err)
	}
	if err := network.Link("trap-b", "trap-b", 1); !errors.Is(err, impl.ErrLinkSelf) {
		t.Fatalf("self Link = %v, want ErrLinkSelf", err)
	}
	if err := network.Link("trap-a", "trap-x", 1); !errors.Is(err, impl.ErrTrapUnknown) {
		t.Fatalf("Link to an unknown trap = %v, want ErrTrapUnknown", err)
	}
	if err := network.Link("trap-x", "trap-b", 1); !errors.Is(err, impl.ErrTrapUnknown) {
		t.Fatalf("Link from an unknown trap = %v, want ErrTrapUnknown", err)
	}
	if err := network.Link("trap-a", "trap-c", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Link with a negative delay = %v, want ErrInvalidArgument", err)
	}
	if err := network.Link("trap-c", "trap-a", 1); !errors.Is(err, impl.ErrChainCycle) {
		t.Fatalf("Link that closes a cycle = %v, want ErrChainCycle", err)
	}
	linkTraps(t, network, "trap-c", "trap-d", 1)
	if err := network.Link("trap-a", "trap-d", 1); !errors.Is(err, impl.ErrLinkLimit) {
		t.Fatalf("Link beyond the bound = %v, want ErrLinkLimit", err)
	}
	stats := network.Stats()
	if stats.Traps != 4 || stats.Links != 3 || stats.Rejected != 7 || stats.Revision != 7 {
		t.Fatalf("Stats() = %+v, want three links and seven rejections", stats)
	}
}

func TestArmAndTriggerRejectWrongState(t *testing.T) {
	network := newTrapNetwork(t, testTrapConfig())
	addTrap(t, network, "trap-a")
	addTrap(t, network, "trap-b")
	linkTraps(t, network, "trap-a", "trap-b", 1)
	if _, err := network.Trigger("trap-a"); !errors.Is(err, impl.ErrUnarmed) {
		t.Fatalf("Trigger on an unarmed trap = %v, want ErrUnarmed", err)
	}
	armTrap(t, network, "trap-a")
	if _, err := network.Trigger("trap-x"); !errors.Is(err, impl.ErrTrapUnknown) {
		t.Fatalf("Trigger on an unknown trap = %v, want ErrTrapUnknown", err)
	}
	if _, err := network.Arm("trap-a"); !errors.Is(err, impl.ErrAlreadyArmed) {
		t.Fatalf("Arm on an armed trap = %v, want ErrAlreadyArmed", err)
	}
	if _, err := network.Disarm("trap-b"); !errors.Is(err, impl.ErrUnarmed) {
		t.Fatalf("Disarm on an unarmed trap = %v, want ErrUnarmed", err)
	}
	if err := network.RemoveTrap("trap-a"); err != nil {
		t.Fatalf("RemoveTrap: %v", err)
	}
	if _, ok := network.Trap("trap-a"); ok {
		t.Fatal("Trap(trap-a) survived its removal")
	}
	if got := network.Links(); len(got) != 0 {
		t.Fatalf("Links() after the removal = %+v, want none", got)
	}
	if _, err := network.Trigger("trap-b"); !errors.Is(err, impl.ErrUnarmed) {
		t.Fatalf("Trigger after the removal = %v, want ErrUnarmed", err)
	}
	stats := network.Stats()
	if stats.Traps != 1 || stats.Links != 0 || stats.Rejected != 5 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want one trap and five rejections", stats)
	}
}

func TestTrapAndLinkCapacity(t *testing.T) {
	cfg := testTrapConfig()
	cfg.MaxTraps = 3
	cfg.MaxLinks = 1
	network := newTrapNetwork(t, cfg)
	addTrap(t, network, "trap-a")
	addTrap(t, network, "trap-b")
	addTrap(t, network, "trap-c")
	if _, err := network.AddTrap("trap-d"); !errors.Is(err, impl.ErrTrapLimit) {
		t.Fatalf("AddTrap beyond the bound = %v, want ErrTrapLimit", err)
	}
	linkTraps(t, network, "trap-a", "trap-b", 1)
	if err := network.Link("trap-a", "trap-c", 1); !errors.Is(err, impl.ErrLinkLimit) {
		t.Fatalf("Link beyond the bound = %v, want ErrLinkLimit", err)
	}
	stats := network.Stats()
	if stats.Traps != 3 || stats.Links != 1 || stats.Rejected != 2 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want three traps, one link and two rejections", stats)
	}
}

func TestTriggerRespectsBudget(t *testing.T) {
	cfg := testTrapConfig()
	cfg.MaxTraps = 8
	cfg.TriggerBudget = 3
	network := newTrapNetwork(t, cfg)
	ids := []string{"trap-a", "trap-b", "trap-c", "trap-d", "trap-e"}
	for _, trapID := range ids {
		addTrap(t, network, trapID)
	}
	for index := 0; index < len(ids)-1; index++ {
		linkTraps(t, network, ids[index], ids[index+1], 1)
	}
	for _, trapID := range ids {
		armTrap(t, network, trapID)
	}
	if got := network.Revision(); got != 14 {
		t.Fatalf("Revision() = %d, want 14", got)
	}
	report := triggerTrap(t, network, "trap-a")
	if len(report.Triggered) != 3 || report.Triggered[0] != "trap-a" || report.Triggered[1] != "trap-b" || report.Triggered[2] != "trap-c" {
		t.Fatalf("Trigger = %+v, want the first three traps of the chain", report)
	}
	if report.Visited != 3 || report.Remaining != 1 || report.BudgetLeft != 0 || report.Generation != 6 || report.Revision != 14 {
		t.Fatalf("Trigger report = %+v, want the budget exhausted at trap-c", report)
	}
	again := triggerTrap(t, network, "trap-a")
	if len(again.Triggered) != 3 || again.Visited != 3 || again.Remaining != 1 {
		t.Fatalf("repeated Trigger = %+v, want the same bounded wave", again)
	}
	stats := network.Stats()
	if stats.Triggers != 2 || stats.Triggered != 6 || stats.Armed != 5 || stats.Revision != 14 {
		t.Fatalf("Stats() = %+v, want two waves of three traps", stats)
	}
}

func TestSnapshotRoundTripKeepsArming(t *testing.T) {
	cfg := testTrapConfig()
	network := newTrapNetwork(t, cfg)
	addTrap(t, network, "trap-a")
	armed := armTrap(t, network, "trap-a")
	if armed.Generation != 2 || armed.Revision != 2 {
		t.Fatalf("Arm = %+v, want arming generation 2 at revision 2", armed)
	}
	payload, err := network.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(payload) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewTrapArmingNetwork(impl.TrapConfig{MaxTraps: 1, MaxLinks: 1, TriggerBudget: 1, SealBudget: 1})
	if err := fresh.Restore(payload); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after Restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 2 {
		t.Fatalf("Generation() after Restore = %d, want 2", got)
	}
	if got := fresh.Revision(); got != 2 {
		t.Fatalf("Revision() after Restore = %d, want 2", got)
	}
	restored, ok := fresh.Trap("trap-a")
	if !ok || !restored.Armed || restored.Generation != 2 || restored.Revision != 2 {
		t.Fatalf("Trap after Restore = %+v/%v, want the saved armed trap", restored, ok)
	}
	if got := fresh.Armed(); len(got) != 1 || got[0] != "trap-a" {
		t.Fatalf("Armed() after Restore = %+v, want trap-a", got)
	}
	report := triggerTrap(t, fresh, "trap-a")
	if len(report.Triggered) != 1 || report.Triggered[0] != "trap-a" || report.Visited != 1 || report.Generation != 2 {
		t.Fatalf("Trigger after Restore = %+v, want the restored trap to fire", report)
	}
	stats := fresh.Stats()
	if stats.Traps != 1 || stats.Armed != 1 || stats.Arms != 1 || stats.Triggers != 1 || stats.Triggered != 1 || stats.Revision != 2 {
		t.Fatalf("Stats() after Restore = %+v, want the saved arm and one new wave", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	network := newTrapNetwork(t, testTrapConfig())
	addTrap(t, network, "trap-a")
	armTrap(t, network, "trap-a")
	payload, err := network.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(payload) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(payload))
	}
	bad := [][]byte{
		nil,
		[]byte("not-a-trap-network-snapshot"),
		payload[:len(payload)/2],
		payload[:len(payload)-1],
	}
	for index, data := range bad {
		if err := network.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(data), err)
		}
		if got := network.Traps(); len(got) != 1 {
			t.Fatalf("Traps() after rejected payload %d = %+v, want the live trap", index, got)
		}
		if got := network.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", index, got)
		}
		if got := network.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", index, got)
		}
		stored, ok := network.Trap("trap-a")
		if !ok || !stored.Armed || stored.Generation != 2 {
			t.Fatalf("Trap after rejected payload %d = %+v/%v, want the live armed trap", index, stored, ok)
		}
	}
	addTrap(t, network, "trap-b")
	if got := network.Revision(); got != 3 {
		t.Fatalf("Revision() after rejected payloads = %d, want 3", got)
	}
}

func TestParallelArmingOnSeparateTraps(t *testing.T) {
	cfg := testTrapConfig()
	cfg.MaxTraps = 8
	network := newTrapNetwork(t, cfg)
	for index := 0; index < 6; index++ {
		addTrap(t, network, fmt.Sprintf("trap-%d", index))
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			trapID := fmt.Sprintf("trap-%d", slot)
			view, err := network.Arm(trapID)
			if err != nil {
				failures <- fmt.Errorf("Arm(%s): %w", trapID, err)
				return
			}
			if !view.Armed || view.Generation != 2 {
				failures <- fmt.Errorf("Arm(%s) = %+v, want an armed trap", trapID, view)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel arming: %v", err)
	}
	if got := network.ArmedCount(); got != 6 {
		t.Fatalf("ArmedCount() = %d, want 6", got)
	}
	if got := network.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7 after six arms", got)
	}
	for index := 0; index < 6; index++ {
		trapID := fmt.Sprintf("trap-%d", index)
		view, ok := network.Trap(trapID)
		if !ok || !view.Armed || view.Generation != 2 {
			t.Fatalf("Trap(%s) = %+v/%v, want the independently armed trap", trapID, view, ok)
		}
	}
	stats := network.Stats()
	if stats.Traps != 6 || stats.Armed != 6 || stats.Arms != 6 || stats.Rejected != 0 || stats.Revision != 12 {
		t.Fatalf("Stats() = %+v, want six independent arms at revision 12", stats)
	}
}
