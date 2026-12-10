package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-ip-allowlist-quota"
)

func testAllowlistConfig() impl.AllowlistConfig {
	return impl.AllowlistConfig{
		MaxCIDRs:      32,
		GroupCap:      8,
		MergeRounds:   2,
		CompactBudget: 4,
	}
}

func newAllowlist(t *testing.T, cfg impl.AllowlistConfig) *impl.CIDRAllowlist {
	t.Helper()
	return impl.NewCIDRAllowlist(cfg)
}

func addCIDR(t *testing.T, list *impl.CIDRAllowlist, cidr string) impl.CIDREntry {
	t.Helper()
	entry, err := list.Add(cidr)
	if err != nil {
		t.Fatalf("Add(%s): %v", cidr, err)
	}
	return entry
}

func groupReference(t *testing.T, list *impl.CIDRAllowlist, groupID, cidr string) impl.GroupReference {
	t.Helper()
	ref, err := list.GroupRef(groupID, cidr)
	if err != nil {
		t.Fatalf("GroupRef(%s, %s): %v", groupID, cidr, err)
	}
	return ref
}

func TestNewAllowlistStartsEmpty(t *testing.T) {
	cfg := testAllowlistConfig()
	list := newAllowlist(t, cfg)
	if got := list.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := list.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := list.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0", got)
	}
	if got := list.EntryCount(); got != 0 {
		t.Fatalf("EntryCount() = %d, want 0", got)
	}
	if got := list.RangeCount(); got != 0 {
		t.Fatalf("RangeCount() = %d, want 0", got)
	}
	if got := list.GroupCount(); got != 0 {
		t.Fatalf("GroupCount() = %d, want 0", got)
	}
	if got := list.TombstoneCount(); got != 0 {
		t.Fatalf("TombstoneCount() = %d, want 0", got)
	}
	if got := list.PendingPlans(); got != 0 {
		t.Fatalf("PendingPlans() = %d, want 0", got)
	}
	if _, ok := list.Entry("10.0.1.0/24"); ok {
		t.Fatal("Entry reported a CIDR that was never added")
	}
	if got := list.Entries(); len(got) != 0 {
		t.Fatalf("Entries() = %+v, want none", got)
	}
	if _, ok := list.Range("10.0.1.0/24"); ok {
		t.Fatal("Range reported a range that was never added")
	}
	if got := list.Ranges(); len(got) != 0 {
		t.Fatalf("Ranges() = %+v, want none", got)
	}
	if got := list.GroupsOf("10.0.1.0/24"); len(got) != 0 {
		t.Fatalf("GroupsOf(10.0.1.0/24) = %+v, want none", got)
	}
	if got := list.RangesOfGroup("grp-1"); len(got) != 0 {
		t.Fatalf("RangesOfGroup(grp-1) = %+v, want none", got)
	}
	if got := list.GroupRefs("grp-1"); len(got) != 0 {
		t.Fatalf("GroupRefs(grp-1) = %+v, want none", got)
	}
	if _, ok := list.Plan("plan-1"); ok {
		t.Fatal("Plan reported a plan that was never opened")
	}
	stats := list.Stats()
	if stats.Entries != 0 || stats.Ranges != 0 || stats.Adds != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty allowlist at generation 1", stats)
	}
	addCIDR(t, list, "10.0.1.0/24")
}

func TestConfigureAllowlistBoundsAdvancesGeneration(t *testing.T) {
	cfg := testAllowlistConfig()
	list := newAllowlist(t, cfg)
	wider := cfg
	wider.MaxCIDRs = 48
	wider.GroupCap = 12
	wider.MergeRounds = 4
	wider.CompactBudget = 8
	if err := list.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := list.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := list.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := list.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want the unchanged 0", got)
	}
	stats := list.Stats()
	if stats.Generation != 2 || stats.Entries != 0 {
		t.Fatalf("Stats() = %+v, want generation 2 without entries", stats)
	}
	addCIDR(t, list, "10.0.1.0/24")
}

func TestConfigureRejectsInvalidAllowlistBounds(t *testing.T) {
	cfg := testAllowlistConfig()
	list := newAllowlist(t, cfg)
	cases := []struct {
		name string
		cfg  impl.AllowlistConfig
	}{
		{"zero cidrs", impl.AllowlistConfig{MaxCIDRs: 0, GroupCap: 2, MergeRounds: 2, CompactBudget: 2}},
		{"negative groups", impl.AllowlistConfig{MaxCIDRs: 2, GroupCap: -1, MergeRounds: 2, CompactBudget: 2}},
		{"zero merge rounds", impl.AllowlistConfig{MaxCIDRs: 2, GroupCap: 2, MergeRounds: 0, CompactBudget: 2}},
		{"negative compact", impl.AllowlistConfig{MaxCIDRs: 2, GroupCap: 2, MergeRounds: 2, CompactBudget: -3}},
	}
	for _, testCase := range cases {
		if err := list.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := list.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := list.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.GroupCap = 16
	if err := list.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := list.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestAddCIDRsMergesRanges(t *testing.T) {
	list := newAllowlist(t, testAllowlistConfig())
	first := addCIDR(t, list, "10.0.1.0/24")
	if first.CIDR != "10.0.1.0/24" || first.Revision != 1 || first.Generation != 2 {
		t.Fatalf("Add(10.0.1.0/24) = %+v, want revision 1 at generation 2", first)
	}
	if got := list.EntryCount(); got != 1 {
		t.Fatalf("EntryCount() = %d, want 1", got)
	}
	if got := list.RangeCount(); got != 1 {
		t.Fatalf("RangeCount() = %d, want 1", got)
	}
	second := addCIDR(t, list, "10.0.2.0/24")
	if second.Revision != 2 || second.Generation != 3 {
		t.Fatalf("Add(10.0.2.0/24) = %+v, want revision 2 at generation 3", second)
	}
	if got := list.EntryCount(); got != 2 {
		t.Fatalf("EntryCount() = %d, want 2", got)
	}
	if got := list.RangeCount(); got != 1 {
		t.Fatalf("RangeCount() = %d, want the adjacent CIDRs merged into one range", got)
	}
	merged := list.Ranges()
	if len(merged) != 1 || merged[0].Network != "10.0.1.0/23" {
		t.Fatalf("Ranges() = %+v, want the merged 10.0.1.0/23", merged)
	}
	addCIDR(t, list, "10.0.9.0/24")
	if got := list.RangeCount(); got != 2 {
		t.Fatalf("RangeCount() = %d, want a separate range", got)
	}
	all := list.Ranges()
	if len(all) != 2 || all[0].Network != "10.0.1.0/23" || all[1].Network != "10.0.9.0/24" {
		t.Fatalf("Ranges() = %+v, want the two ranges in ascending order", all)
	}
	fourth, err := list.AddAt("10.0.20.0/24", list.Generation())
	if err != nil {
		t.Fatalf("AddAt(10.0.20.0/24): %v", err)
	}
	if fourth.Revision != 4 || fourth.Generation != 5 {
		t.Fatalf("AddAt(10.0.20.0/24) = %+v, want revision 4 at generation 5", fourth)
	}
	if got := list.EntryCount(); got != 4 {
		t.Fatalf("EntryCount() = %d, want 4", got)
	}
	if got := list.RangeCount(); got != 3 {
		t.Fatalf("RangeCount() = %d, want 3", got)
	}
	stats := list.Stats()
	if stats.Entries != 4 || stats.Ranges != 3 || stats.Adds != 4 || stats.Generation != 5 {
		t.Fatalf("Stats() = %+v, want four entries in three ranges", stats)
	}
}

func TestGroupRefsAttachToRanges(t *testing.T) {
	list := newAllowlist(t, testAllowlistConfig())
	addCIDR(t, list, "10.0.1.0/24")
	first := groupReference(t, list, "grp-1", "10.0.1.0/24")
	if first.GroupID != "grp-1" || first.CIDR != "10.0.1.0/24" || first.Revision != 2 {
		t.Fatalf("GroupRef(grp-1) = %+v, want the first reference", first)
	}
	if got := list.GroupCount(); got != 1 {
		t.Fatalf("GroupCount() = %d, want 1", got)
	}
	if got := list.GroupsOf("10.0.1.0/24"); len(got) != 1 || got[0] != "grp-1" {
		t.Fatalf("GroupsOf(10.0.1.0/24) = %+v, want grp-1", got)
	}
	if got := list.RangesOfGroup("grp-1"); len(got) != 1 || got[0].Network != "10.0.1.0/24" {
		t.Fatalf("RangesOfGroup(grp-1) = %+v, want the 10.0.1.0/24 range", got)
	}
	if got := list.GroupRefs("grp-1"); len(got) != 1 || got[0].CIDR != "10.0.1.0/24" {
		t.Fatalf("GroupRefs(grp-1) = %+v, want the 10.0.1.0/24 reference", got)
	}
	second := groupReference(t, list, "grp-2", "10.0.1.0/24")
	if second.Revision != 3 {
		t.Fatalf("GroupRef(grp-2) = %+v, want revision 3", second)
	}
	if got := list.GroupCount(); got != 2 {
		t.Fatalf("GroupCount() = %d, want 2", got)
	}
	groups := list.GroupsOf("10.0.1.0/24")
	if len(groups) != 2 || groups[0] != "grp-1" || groups[1] != "grp-2" {
		t.Fatalf("GroupsOf(10.0.1.0/24) = %+v, want grp-1 and grp-2", groups)
	}
	if got := list.RangesOfGroup("grp-2"); len(got) != 1 || got[0].Network != "10.0.1.0/24" {
		t.Fatalf("RangesOfGroup(grp-2) = %+v, want the 10.0.1.0/24 range", got)
	}
	stats := list.Stats()
	if stats.Entries != 1 || stats.Groups != 2 || stats.GroupRefs != 2 {
		t.Fatalf("Stats() = %+v, want one entry referenced by two groups", stats)
	}
}

func TestTwoPhaseMergeCommitAndAbort(t *testing.T) {
	list := newAllowlist(t, testAllowlistConfig())
	plan, err := list.BeginMerge("grp-1", []string{"10.0.5.0/24", "10.0.6.0/24"})
	if err != nil {
		t.Fatalf("BeginMerge: %v", err)
	}
	if plan.GroupID != "grp-1" || len(plan.CIDRs) != 2 || plan.Revision != 0 || plan.Generation != 1 {
		t.Fatalf("BeginMerge = %+v, want two CIDRs at revision 0", plan)
	}
	if got := list.PendingPlans(); got != 1 {
		t.Fatalf("PendingPlans() = %d, want 1", got)
	}
	if got := list.EntryCount(); got != 0 {
		t.Fatalf("EntryCount() after BeginMerge = %d, want 0", got)
	}
	if stored, ok := list.Plan(plan.PlanID); !ok || len(stored.CIDRs) != 2 {
		t.Fatalf("Plan(%s) = %+v/%v, want the open plan", plan.PlanID, stored, ok)
	}
	report, err := list.CommitMerge(plan.PlanID)
	if err != nil {
		t.Fatalf("CommitMerge: %v", err)
	}
	if report.Added != 2 || report.Ranges != 1 || report.Revision != 2 || report.Generation != 2 {
		t.Fatalf("CommitMerge = %+v, want two added into one range", report)
	}
	if got := list.EntryCount(); got != 2 {
		t.Fatalf("EntryCount() after commit = %d, want 2", got)
	}
	if got := list.RangeCount(); got != 1 {
		t.Fatalf("RangeCount() after commit = %d, want 1", got)
	}
	if got := list.GroupsOf("10.0.5.0/24"); len(got) != 1 || got[0] != "grp-1" {
		t.Fatalf("GroupsOf(10.0.5.0/24) = %+v, want grp-1", got)
	}
	if got := list.PendingPlans(); got != 0 {
		t.Fatalf("PendingPlans() after commit = %d, want 0", got)
	}
	second, err := list.BeginMerge("grp-2", []string{"10.0.7.0/24"})
	if err != nil {
		t.Fatalf("BeginMerge(grp-2): %v", err)
	}
	if err := list.AbortMerge(second.PlanID); err != nil {
		t.Fatalf("AbortMerge: %v", err)
	}
	if got := list.EntryCount(); got != 2 {
		t.Fatalf("EntryCount() after abort = %d, want the committed entries", got)
	}
	if _, err := list.CommitMerge("plan-unknown"); !errors.Is(err, impl.ErrPlanUnknown) {
		t.Fatalf("CommitMerge(unknown) = %v, want ErrPlanUnknown", err)
	}
	if err := list.AbortMerge("plan-unknown"); !errors.Is(err, impl.ErrPlanUnknown) {
		t.Fatalf("AbortMerge(unknown) = %v, want ErrPlanUnknown", err)
	}
	stats := list.Stats()
	if stats.Merges != 1 || stats.Adds != 2 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one merge and two rejections", stats)
	}
}

func TestRemoveCIDRUpdatesRanges(t *testing.T) {
	list := newAllowlist(t, testAllowlistConfig())
	addCIDR(t, list, "10.0.1.0/24")
	addCIDR(t, list, "10.0.2.0/24")
	addCIDR(t, list, "10.0.9.0/24")
	groupReference(t, list, "grp-1", "10.0.1.0/24")
	removed, err := list.Remove("10.0.1.0/24")
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if removed.CIDR != "10.0.1.0/24" || removed.Revision != 5 || removed.Generation != 6 {
		t.Fatalf("Remove = %+v, want revision 5 at generation 6", removed)
	}
	if got := list.EntryCount(); got != 2 {
		t.Fatalf("EntryCount() = %d, want 2", got)
	}
	if got := list.RangeCount(); got != 2 {
		t.Fatalf("RangeCount() = %d, want the merged range split apart", got)
	}
	if got := list.GroupCount(); got != 0 {
		t.Fatalf("GroupCount() = %d, want the removed entry's group dropped", got)
	}
	if got := list.GroupsOf("10.0.1.0/24"); len(got) != 0 {
		t.Fatalf("GroupsOf(10.0.1.0/24) = %+v, want none", got)
	}
	if got := list.TombstoneCount(); got != 1 {
		t.Fatalf("TombstoneCount() = %d, want 1", got)
	}
	if _, err := list.Remove("10.0.1.0/24"); !errors.Is(err, impl.ErrCIDRMissing) {
		t.Fatalf("repeated Remove = %v, want ErrCIDRMissing", err)
	}
	if _, err := list.Remove(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Remove with an empty CIDR = %v, want ErrInvalidArgument", err)
	}
	stats := list.Stats()
	if stats.Entries != 2 || stats.Removes != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one removal and two rejections", stats)
	}
}

func TestAddRejectsInvalidAndDuplicate(t *testing.T) {
	list := newAllowlist(t, testAllowlistConfig())
	if _, err := list.Add(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Add with an empty CIDR = %v, want ErrInvalidArgument", err)
	}
	if _, err := list.Add("not-a-cidr"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Add with an unparseable CIDR = %v, want ErrInvalidArgument", err)
	}
	if _, err := list.Add("10.0.1.0/33"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Add with an invalid prefix = %v, want ErrInvalidArgument", err)
	}
	addCIDR(t, list, "10.0.1.0/24")
	if _, err := list.Add("10.0.1.7/24"); !errors.Is(err, impl.ErrCIDRExists) {
		t.Fatalf("Add of the same normalized network = %v, want ErrCIDRExists", err)
	}
	if _, err := list.Add("10.0.1.0/24"); !errors.Is(err, impl.ErrCIDRExists) {
		t.Fatalf("duplicate Add = %v, want ErrCIDRExists", err)
	}
	if got := list.EntryCount(); got != 1 {
		t.Fatalf("EntryCount() = %d, want 1", got)
	}
	stats := list.Stats()
	if stats.Rejected != 5 || stats.Adds != 1 || stats.Entries != 1 {
		t.Fatalf("Stats() = %+v, want five rejections and one entry", stats)
	}
}

func TestGroupRefRejectsUnknownAndDuplicate(t *testing.T) {
	list := newAllowlist(t, testAllowlistConfig())
	addCIDR(t, list, "10.0.1.0/24")
	if _, err := list.GroupRef("", "10.0.1.0/24"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("GroupRef with an empty group = %v, want ErrInvalidArgument", err)
	}
	if _, err := list.GroupRef("grp-1", "not-a-cidr"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("GroupRef with an unparseable CIDR = %v, want ErrInvalidArgument", err)
	}
	if _, err := list.GroupRef("grp-1", "10.0.9.0/24"); !errors.Is(err, impl.ErrCIDRMissing) {
		t.Fatalf("GroupRef on an absent CIDR = %v, want ErrCIDRMissing", err)
	}
	groupReference(t, list, "grp-1", "10.0.1.0/24")
	if _, err := list.GroupRef("grp-1", "10.0.1.0/24"); !errors.Is(err, impl.ErrGroupRefExists) {
		t.Fatalf("duplicate GroupRef = %v, want ErrGroupRefExists", err)
	}
	if err := list.UngroupRef("grp-2", "10.0.1.0/24"); !errors.Is(err, impl.ErrGroupRefMissing) {
		t.Fatalf("UngroupRef on an absent pair = %v, want ErrGroupRefMissing", err)
	}
	if err := list.UngroupRef("", "10.0.1.0/24"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("UngroupRef with an empty group = %v, want ErrInvalidArgument", err)
	}
	stats := list.Stats()
	if stats.Rejected != 6 || stats.GroupRefs != 1 || stats.Groups != 1 {
		t.Fatalf("Stats() = %+v, want six rejections and one reference", stats)
	}
}

func TestRemoveRejectsUnknownAndEmpty(t *testing.T) {
	list := newAllowlist(t, testAllowlistConfig())
	if _, err := list.Remove(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Remove with an empty CIDR = %v, want ErrInvalidArgument", err)
	}
	if _, err := list.Remove("10.0.9.0/24"); !errors.Is(err, impl.ErrCIDRMissing) {
		t.Fatalf("Remove of an absent CIDR = %v, want ErrCIDRMissing", err)
	}
	if err := list.UngroupRef("grp-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("UngroupRef with an empty CIDR = %v, want ErrInvalidArgument", err)
	}
	if got := list.GroupRefs("grp-1"); len(got) != 0 {
		t.Fatalf("GroupRefs(grp-1) = %+v, want none", got)
	}
	if got := list.RangesOfGroup("grp-1"); len(got) != 0 {
		t.Fatalf("RangesOfGroup(grp-1) = %+v, want none", got)
	}
	stats := list.Stats()
	if stats.Rejected != 3 || stats.Entries != 0 || stats.Removes != 0 {
		t.Fatalf("Stats() = %+v, want three rejections without writes", stats)
	}
}

func TestCIDRCapRejectsExtraWrites(t *testing.T) {
	cfg := testAllowlistConfig()
	cfg.MaxCIDRs = 8
	list := newAllowlist(t, cfg)
	for i := 1; i <= 8; i++ {
		addCIDR(t, list, fmt.Sprintf("10.0.%d.0/24", i))
	}
	if _, err := list.Add("10.0.21.0/24"); !errors.Is(err, impl.ErrCIDRLimit) {
		t.Fatalf("Add beyond the CIDR cap = %v, want ErrCIDRLimit", err)
	}
	if got := list.EntryCount(); got != 8 {
		t.Fatalf("EntryCount() = %d, want 8", got)
	}
	if _, err := list.Remove("10.0.3.0/24"); err != nil {
		t.Fatalf("Remove(10.0.3.0/24): %v", err)
	}
	addCIDR(t, list, "10.0.21.0/24")
	if got := list.EntryCount(); got != 8 {
		t.Fatalf("EntryCount() after freeing a slot = %d, want 8", got)
	}
	if _, ok := list.Entry("10.0.21.0/24"); !ok {
		t.Fatal("Entry(10.0.21.0/24) missing after the replacement write")
	}
	stats := list.Stats()
	if stats.Adds != 9 || stats.Removes != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want nine adds and one removal", stats)
	}
}

func TestCompactStaysWithinBudget(t *testing.T) {
	cfg := testAllowlistConfig()
	cfg.MaxCIDRs = 16
	cfg.CompactBudget = 2
	list := newAllowlist(t, cfg)
	for i := 1; i <= 5; i++ {
		addCIDR(t, list, fmt.Sprintf("10.0.%d.0/24", i))
	}
	for i := 1; i <= 3; i++ {
		if _, err := list.Remove(fmt.Sprintf("10.0.%d.0/24", i)); err != nil {
			t.Fatalf("Remove(10.0.%d.0/24): %v", i, err)
		}
	}
	if got := list.TombstoneCount(); got != 3 {
		t.Fatalf("TombstoneCount() = %d, want 3", got)
	}
	first, err := list.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if first.Examined != 2 || first.Removed != 2 || first.BudgetLeft != 0 {
		t.Fatalf("Compact = %+v, want two tombstones removed", first)
	}
	second, err := list.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if second.Examined != 1 || second.Removed != 1 || second.BudgetLeft != 1 {
		t.Fatalf("second Compact = %+v, want the last tombstone removed", second)
	}
	third, err := list.Compact()
	if err != nil {
		t.Fatalf("third Compact: %v", err)
	}
	if third.Examined != 0 || third.Removed != 0 || third.BudgetLeft != cfg.CompactBudget {
		t.Fatalf("third Compact = %+v, want no work left", third)
	}
	if got := list.TombstoneCount(); got != 0 {
		t.Fatalf("TombstoneCount() = %d, want 0", got)
	}
	stats := list.Stats()
	if stats.Compacts != 3 || stats.Entries != 2 {
		t.Fatalf("Stats() = %+v, want three compaction passes over two entries", stats)
	}
}

func TestSnapshotRoundTripKeepsRangesAndGroups(t *testing.T) {
	cfg := testAllowlistConfig()
	cfg.MaxCIDRs = 32
	cfg.GroupCap = 8
	cfg.MergeRounds = 2
	cfg.CompactBudget = 4
	list := newAllowlist(t, cfg)
	addCIDR(t, list, "10.0.1.0/24")
	addCIDR(t, list, "10.0.2.0/24")
	addCIDR(t, list, "10.0.9.0/24")
	groupReference(t, list, "grp-1", "10.0.1.0/24")
	groupReference(t, list, "grp-2", "10.0.9.0/24")
	data, err := list.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewCIDRAllowlist(impl.AllowlistConfig{
		MaxCIDRs:      4,
		GroupCap:      8,
		MergeRounds:   1,
		CompactBudget: 1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 6 {
		t.Fatalf("Generation() after restore = %d, want 6", got)
	}
	if got := fresh.Revision(); got != 5 {
		t.Fatalf("Revision() after restore = %d, want 5", got)
	}
	if got := fresh.EntryCount(); got != 3 {
		t.Fatalf("EntryCount() after restore = %d, want 3", got)
	}
	if got := fresh.RangeCount(); got != 2 {
		t.Fatalf("RangeCount() after restore = %d, want 2", got)
	}
	if got := fresh.GroupCount(); got != 2 {
		t.Fatalf("GroupCount() after restore = %d, want 2", got)
	}
	if got := fresh.TombstoneCount(); got != 0 {
		t.Fatalf("TombstoneCount() after restore = %d, want 0", got)
	}
	ranges := fresh.Ranges()
	if len(ranges) != 2 || ranges[0].Network != "10.0.1.0/23" || ranges[1].Network != "10.0.9.0/24" {
		t.Fatalf("Ranges() after restore = %+v, want the stored ranges", ranges)
	}
	if got := fresh.GroupsOf("10.0.1.0/24"); len(got) != 1 || got[0] != "grp-1" {
		t.Fatalf("GroupsOf(10.0.1.0/24) after restore = %+v, want grp-1", got)
	}
	if got := fresh.GroupsOf("10.0.9.0/24"); len(got) != 1 || got[0] != "grp-2" {
		t.Fatalf("GroupsOf(10.0.9.0/24) after restore = %+v, want grp-2", got)
	}
	if got := fresh.GroupRefs("grp-1"); len(got) != 1 || got[0].CIDR != "10.0.1.0/24" {
		t.Fatalf("GroupRefs(grp-1) after restore = %+v, want the stored reference", got)
	}
	next := addCIDR(t, fresh, "10.0.20.0/24")
	if next.Revision != 6 || next.Generation != 7 {
		t.Fatalf("Add after restore = %+v, want revision 6 at generation 7", next)
	}
	if got := fresh.EntryCount(); got != 4 {
		t.Fatalf("EntryCount() after the new write = %d, want 4", got)
	}
	stats := fresh.Stats()
	if stats.Entries != 4 || stats.Groups != 2 || stats.Adds != 4 || stats.GroupRefs != 2 {
		t.Fatalf("Stats() after restore = %+v, want four entries under two groups", stats)
	}
}

func TestRestoreRejectsUnreadableAllowlistPayload(t *testing.T) {
	list := newAllowlist(t, testAllowlistConfig())
	addCIDR(t, list, "10.0.1.0/24")
	groupReference(t, list, "grp-1", "10.0.1.0/24")
	good, err := list.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-cidr-allowlist-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := list.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := list.EntryCount(); got != 1 {
			t.Fatalf("EntryCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := list.RangeCount(); got != 1 {
			t.Fatalf("RangeCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := list.GroupCount(); got != 1 {
			t.Fatalf("GroupCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := list.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", i, got)
		}
		if got := list.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", i, got)
		}
	}
	addCIDR(t, list, "10.0.9.0/24")
	if got := list.EntryCount(); got != 2 {
		t.Fatalf("EntryCount() after the rejected payloads = %d, want 2", got)
	}
	stats := list.Stats()
	if stats.Adds != 2 || stats.Rejected != 0 || stats.GroupRefs != 1 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live allowlist untouched", stats)
	}
}

func TestParallelAddsUseDistinctCIDRs(t *testing.T) {
	cfg := testAllowlistConfig()
	cfg.MaxCIDRs = 16
	list := newAllowlist(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			cidr := fmt.Sprintf("10.1.%d.0/24", index)
			if _, err := list.Add(cidr); err != nil {
				failures <- fmt.Errorf("Add(%s): %w", cidr, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel add: %v", err)
	}
	for i := 0; i < 6; i++ {
		cidr := fmt.Sprintf("10.1.%d.0/24", i)
		if _, ok := list.Entry(cidr); !ok {
			t.Fatalf("Entry(%s) missing after the parallel adds", cidr)
		}
	}
	if got := list.EntryCount(); got != 6 {
		t.Fatalf("EntryCount() = %d, want 6", got)
	}
	if got := list.RangeCount(); got != 6 {
		t.Fatalf("RangeCount() = %d, want 6 separate ranges", got)
	}
	if got := list.Revision(); got != 6 {
		t.Fatalf("Revision() = %d, want 6", got)
	}
	stats := list.Stats()
	if stats.Adds != 6 || stats.Rejected != 0 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want six independent adds", stats)
	}
}
