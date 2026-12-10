package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-consumer-group-rebalance"
)

func testGroupConfig() impl.GroupConfig {
	return impl.GroupConfig{
		MaxMembers:        8,
		PartitionCount:    4,
		InitialGeneration: 3,
		SweepBudget:       4,
	}
}

func newGroup(t *testing.T, cfg impl.GroupConfig) *impl.ConsumerGroup {
	t.Helper()
	group := impl.NewConsumerGroup(cfg)
	if group == nil {
		t.Fatal("NewConsumerGroup returned nil")
	}
	return group
}

func mustJoinMember(t *testing.T, group *impl.ConsumerGroup, memberID string) impl.MemberInfo {
	t.Helper()
	info, err := group.Join(memberID, group.Generation())
	if err != nil {
		t.Fatalf("Join(%s): %v", memberID, err)
	}
	return info
}

func mustRebalance(t *testing.T, group *impl.ConsumerGroup) impl.RebalanceReport {
	t.Helper()
	report, err := group.Rebalance()
	if err != nil {
		t.Fatalf("Rebalance: %v", err)
	}
	return report
}

func TestNewGroupStartsEmpty(t *testing.T) {
	cfg := testGroupConfig()
	group := newGroup(t, cfg)
	if got := group.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := group.Generation(); got != cfg.InitialGeneration {
		t.Fatalf("Generation() = %d, want %d", got, cfg.InitialGeneration)
	}
	if got := group.MemberCount(); got != 0 {
		t.Fatalf("MemberCount() = %d, want 0", got)
	}
	if got := group.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount() = %d, want 0", got)
	}
	if got := group.DepartedCount(); got != 0 {
		t.Fatalf("DepartedCount() = %d, want 0", got)
	}
	if got := group.PartitionCount(); got != cfg.PartitionCount {
		t.Fatalf("PartitionCount() = %d, want %d", got, cfg.PartitionCount)
	}
	if got := group.Members(); len(got) != 0 {
		t.Fatalf("Members() = %+v, want no members", got)
	}
	if got := group.Assignments(); len(got) != 0 {
		t.Fatalf("Assignments() = %+v, want no assignments", got)
	}
	if got := group.Offsets(); len(got) != 0 {
		t.Fatalf("Offsets() = %+v, want no offsets", got)
	}
	if _, ok := group.Member("m1"); ok {
		t.Fatal("Member reported a member that never joined")
	}
	if got := group.Assignment("m1"); len(got) != 0 {
		t.Fatalf("Assignment(m1) = %+v, want none", got)
	}
	if _, ok := group.Committed(0); ok {
		t.Fatal("Committed reported an offset that was never committed")
	}
	stats := group.Stats()
	if stats.Members != 0 || stats.Active != 0 || stats.Departed != 0 || stats.Commits != 0 || stats.Generation != cfg.InitialGeneration {
		t.Fatalf("Stats() = %+v, want an empty group at generation %d", stats, cfg.InitialGeneration)
	}
	audit, err := group.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Members != 0 || audit.Partitions != cfg.PartitionCount || audit.Offsets != 0 {
		t.Fatalf("Audit() = %+v, want a consistent empty group", audit)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testGroupConfig()
	group := newGroup(t, cfg)
	wider := cfg
	wider.MaxMembers = 16
	wider.PartitionCount = 6
	wider.SweepBudget = 8
	if err := group.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := group.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := group.Generation(); got != cfg.InitialGeneration+1 {
		t.Fatalf("Generation() = %d, want %d", got, cfg.InitialGeneration+1)
	}
	if got := group.PartitionCount(); got != 6 {
		t.Fatalf("PartitionCount() = %d, want 6", got)
	}
	info := mustJoinMember(t, group, "m1")
	if info.ID != "m1" || !info.Active || info.Generation != group.Generation() {
		t.Fatalf("Join = %+v, want an active member at the current generation", info)
	}
	if got := group.MemberCount(); got != 1 {
		t.Fatalf("MemberCount() = %d, want 1", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testGroupConfig()
	group := newGroup(t, cfg)
	cases := []struct {
		name string
		cfg  impl.GroupConfig
	}{
		{"zero members", impl.GroupConfig{MaxMembers: 0, PartitionCount: 4, InitialGeneration: 1, SweepBudget: 2}},
		{"zero partitions", impl.GroupConfig{MaxMembers: 4, PartitionCount: 0, InitialGeneration: 1, SweepBudget: 2}},
		{"zero generation", impl.GroupConfig{MaxMembers: 4, PartitionCount: 4, InitialGeneration: 0, SweepBudget: 2}},
		{"zero sweep budget", impl.GroupConfig{MaxMembers: 4, PartitionCount: 4, InitialGeneration: 1, SweepBudget: 0}},
	}
	for _, testCase := range cases {
		if err := group.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	mustJoinMember(t, group, "m1")
	mustJoinMember(t, group, "m2")
	tooSmall := cfg
	tooSmall.MaxMembers = 1
	if err := group.Configure(tooSmall); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the retained member count = %v, want ErrInvalidArgument", err)
	}
	mustRebalance(t, group)
	if _, err := group.Commit("m2", 3, 10, group.Generation()); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	tooFewPartitions := cfg
	tooFewPartitions.PartitionCount = 3
	if err := group.Configure(tooFewPartitions); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below a committed partition = %v, want ErrInvalidArgument", err)
	}
	if got := group.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := group.Generation(); got != cfg.InitialGeneration+1 {
		t.Fatalf("Generation() after rejected configurations = %d, want %d", got, cfg.InitialGeneration+1)
	}
	if err := group.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := group.Generation(); got != cfg.InitialGeneration+2 {
		t.Fatalf("Generation() = %d, want %d after one accepted configuration", got, cfg.InitialGeneration+2)
	}
}

func TestJoinAndAssignPartitions(t *testing.T) {
	group := newGroup(t, testGroupConfig())
	first := mustJoinMember(t, group, "m1")
	second := mustJoinMember(t, group, "m2")
	if first.Sequence != 1 || second.Sequence != 2 {
		t.Fatalf("join sequences = %d and %d, want 1 and 2", first.Sequence, second.Sequence)
	}
	if got := group.MemberCount(); got != 2 {
		t.Fatalf("MemberCount() = %d, want 2", got)
	}
	if got := group.ActiveCount(); got != 2 {
		t.Fatalf("ActiveCount() = %d, want 2", got)
	}
	report := mustRebalance(t, group)
	if report.From != 3 || report.To != 4 || report.Members != 2 || report.Partitions != 4 || report.Assigned != 4 || report.Unassigned != 0 {
		t.Fatalf("Rebalance = %+v, want two members holding four partitions at generation 4", report)
	}
	if got := group.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4", got)
	}
	if got := group.Assignment("m1"); len(got) != 2 || got[0] != 0 || got[1] != 2 {
		t.Fatalf("Assignment(m1) = %+v, want partitions 0 and 2", got)
	}
	if got := group.Assignment("m2"); len(got) != 2 || got[0] != 1 || got[1] != 3 {
		t.Fatalf("Assignment(m2) = %+v, want partitions 1 and 3", got)
	}
	assignments := group.Assignments()
	if len(assignments) != 2 || assignments[0].MemberID != "m1" || assignments[1].MemberID != "m2" {
		t.Fatalf("Assignments() = %+v, want m1 then m2", assignments)
	}
	state, ok := group.PartitionState(0)
	if !ok || state.Owner != "m1" || state.Offset != 0 {
		t.Fatalf("PartitionState(0) = %+v/%v, want owner m1", state, ok)
	}
	audit, err := group.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Members != 2 || audit.Active != 2 || audit.Assigned != 4 {
		t.Fatalf("Audit() = %+v, want every partition assigned", audit)
	}
}

func TestRebalanceAdvancesGeneration(t *testing.T) {
	group := newGroup(t, testGroupConfig())
	mustJoinMember(t, group, "m1")
	mustJoinMember(t, group, "m2")
	mustJoinMember(t, group, "m3")
	first := mustRebalance(t, group)
	if first.From != 3 || first.To != 4 || first.Members != 3 || first.Assigned != 4 {
		t.Fatalf("first Rebalance = %+v, want generation 3 to 4", first)
	}
	second := mustRebalance(t, group)
	if second.From != 4 || second.To != 5 || second.Members != 3 || second.Assigned != 4 {
		t.Fatalf("second Rebalance = %+v, want generation 4 to 5", second)
	}
	if got := group.Generation(); got != 5 {
		t.Fatalf("Generation() = %d, want 5", got)
	}
	if got := group.Assignment("m1"); len(got) != 2 || got[0] != 0 || got[1] != 3 {
		t.Fatalf("Assignment(m1) = %+v, want partitions 0 and 3", got)
	}
	if got := group.Assignment("m2"); len(got) != 1 || got[0] != 1 {
		t.Fatalf("Assignment(m2) = %+v, want partition 1", got)
	}
	if got := group.Assignment("m3"); len(got) != 1 || got[0] != 2 {
		t.Fatalf("Assignment(m3) = %+v, want partition 2", got)
	}
	stats := group.Stats()
	if stats.Rebalances != 2 || stats.Assigned != 4 || stats.Unassigned != 0 {
		t.Fatalf("Stats() = %+v, want two rebalances over four partitions", stats)
	}
}

func TestCommitMovesWatermarks(t *testing.T) {
	group := newGroup(t, testGroupConfig())
	mustJoinMember(t, group, "m1")
	mustRebalance(t, group)
	first, err := group.Commit("m1", 0, 100, group.Generation())
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if first.MemberID != "m1" || first.Partition != 0 || first.Offset != 100 || first.Previous != 0 || first.Generation != 4 {
		t.Fatalf("first Commit = %+v, want offset 100 at generation 4", first)
	}
	second, err := group.Commit("m1", 0, 120, group.Generation())
	if err != nil {
		t.Fatalf("second Commit: %v", err)
	}
	if second.Offset != 120 || second.Previous != 100 {
		t.Fatalf("second Commit = %+v, want 100 to 120", second)
	}
	if _, err := group.Commit("m1", 1, 50, group.Generation()); err != nil {
		t.Fatalf("Commit on partition 1: %v", err)
	}
	if got, ok := group.Committed(0); !ok || got != 120 {
		t.Fatalf("Committed(0) = %d/%v, want 120", got, ok)
	}
	if _, ok := group.Committed(3); ok {
		t.Fatal("Committed(3) reported an offset for an untouched partition")
	}
	offsets := group.Offsets()
	if len(offsets) != 2 || offsets[0].Partition != 0 || offsets[0].Offset != 120 || offsets[1].Partition != 1 || offsets[1].Offset != 50 {
		t.Fatalf("Offsets() = %+v, want partitions 0 and 1", offsets)
	}
	if got := group.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want commits to leave the generation at 4", got)
	}
	state, ok := group.PartitionState(0)
	if !ok || state.Owner != "m1" || state.Offset != 120 {
		t.Fatalf("PartitionState(0) = %+v/%v, want owner m1 at offset 120", state, ok)
	}
	stats := group.Stats()
	if stats.Commits != 3 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want three accepted commits", stats)
	}
}

func TestHeartbeatAndLeave(t *testing.T) {
	group := newGroup(t, testGroupConfig())
	mustJoinMember(t, group, "m1")
	mustJoinMember(t, group, "m2")
	mustRebalance(t, group)
	first, err := group.Heartbeat("m1", group.Generation())
	if err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	if first.MemberID != "m1" || first.Generation != 4 || first.Sequence != 1 {
		t.Fatalf("first Heartbeat = %+v, want sequence 1 at generation 4", first)
	}
	second, err := group.Heartbeat("m1", group.Generation())
	if err != nil {
		t.Fatalf("second Heartbeat: %v", err)
	}
	if second.Sequence != 2 {
		t.Fatalf("second Heartbeat = %+v, want sequence 2", second)
	}
	if err := group.Leave("m2", group.Generation()); err != nil {
		t.Fatalf("Leave: %v", err)
	}
	info, ok := group.Member("m2")
	if !ok || info.Active {
		t.Fatalf("Member(m2) = %+v/%v, want an inactive record", info, ok)
	}
	if got := group.DepartedCount(); got != 1 {
		t.Fatalf("DepartedCount() = %d, want 1", got)
	}
	if got := group.ActiveCount(); got != 1 {
		t.Fatalf("ActiveCount() = %d, want 1", got)
	}
	if got := group.Assignment("m2"); len(got) != 0 {
		t.Fatalf("Assignment(m2) = %+v, want the partitions released", got)
	}
	if state, ok := group.PartitionState(1); !ok || state.Owner != "" {
		t.Fatalf("PartitionState(1) = %+v/%v, want an unowned partition", state, ok)
	}
	report := mustRebalance(t, group)
	if report.Members != 1 || report.Assigned != 4 || report.Unassigned != 0 {
		t.Fatalf("Rebalance after the leave = %+v, want m1 to hold all partitions", report)
	}
	stats := group.Stats()
	if stats.Heartbeats != 2 || stats.Members != 2 || stats.Active != 1 || stats.Departed != 1 {
		t.Fatalf("Stats() = %+v, want two heartbeats and one departed member", stats)
	}
}

func TestJoinRejectsInvalidMembers(t *testing.T) {
	cfg := testGroupConfig()
	cfg.MaxMembers = 2
	group := newGroup(t, cfg)
	if _, err := group.Join("", group.Generation()); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Join with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	mustJoinMember(t, group, "m1")
	if _, err := group.Join("m1", group.Generation()); !errors.Is(err, impl.ErrMemberExists) {
		t.Fatalf("duplicate Join = %v, want ErrMemberExists", err)
	}
	mustJoinMember(t, group, "m2")
	if _, err := group.Join("m3", group.Generation()); !errors.Is(err, impl.ErrMemberLimit) {
		t.Fatalf("Join beyond the member ceiling = %v, want ErrMemberLimit", err)
	}
	if got := group.MemberCount(); got != 2 {
		t.Fatalf("MemberCount() = %d, want 2", got)
	}
	stats := group.Stats()
	if stats.Rejected != 3 || stats.Active != 2 {
		t.Fatalf("Stats() = %+v, want three rejections", stats)
	}
}

func TestCommitRejectsInvalidTargets(t *testing.T) {
	group := newGroup(t, testGroupConfig())
	if _, err := group.Commit("ghost", 0, 10, group.Generation()); !errors.Is(err, impl.ErrMemberMissing) {
		t.Fatalf("Commit for an unknown member = %v, want ErrMemberMissing", err)
	}
	mustJoinMember(t, group, "m1")
	mustJoinMember(t, group, "m2")
	mustRebalance(t, group)
	if _, err := group.Commit("m1", 9, 10, group.Generation()); !errors.Is(err, impl.ErrPartitionMissing) {
		t.Fatalf("Commit for an unknown partition = %v, want ErrPartitionMissing", err)
	}
	if _, err := group.Commit("m1", 1, 10, group.Generation()); !errors.Is(err, impl.ErrPartitionNotOwned) {
		t.Fatalf("Commit for a partition owned by another member = %v, want ErrPartitionNotOwned", err)
	}
	if _, err := group.Commit("m1", 0, -1, group.Generation()); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Commit with a negative offset = %v, want ErrInvalidArgument", err)
	}
	if got := group.Offsets(); len(got) != 0 {
		t.Fatalf("Offsets() after rejected commits = %+v, want none", got)
	}
	if got := group.Generation(); got != 4 {
		t.Fatalf("Generation() after rejected commits = %d, want 4", got)
	}
	stats := group.Stats()
	if stats.Rejected != 4 || stats.Commits != 0 {
		t.Fatalf("Stats() = %+v, want four rejections and no commits", stats)
	}
}

func TestLeaveAndHeartbeatRejectInactiveMembers(t *testing.T) {
	group := newGroup(t, testGroupConfig())
	if err := group.Leave("ghost", group.Generation()); !errors.Is(err, impl.ErrMemberMissing) {
		t.Fatalf("Leave of an unknown member = %v, want ErrMemberMissing", err)
	}
	mustJoinMember(t, group, "m1")
	if err := group.Leave("m1", group.Generation()); err != nil {
		t.Fatalf("Leave: %v", err)
	}
	if _, err := group.Heartbeat("m1", group.Generation()); !errors.Is(err, impl.ErrMemberInactive) {
		t.Fatalf("Heartbeat of a departed member = %v, want ErrMemberInactive", err)
	}
	if err := group.Leave("m1", group.Generation()); !errors.Is(err, impl.ErrMemberInactive) {
		t.Fatalf("repeated Leave = %v, want ErrMemberInactive", err)
	}
	report := mustRebalance(t, group)
	if report.Members != 0 || report.Assigned != 0 || report.Unassigned != 4 {
		t.Fatalf("Rebalance without active members = %+v, want every partition unassigned", report)
	}
	audit, err := group.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Active != 0 || audit.Departed != 1 || audit.Assigned != 0 {
		t.Fatalf("Audit() = %+v, want one departed and nothing assigned", audit)
	}
}

func TestMemberCapacityFreedBySweep(t *testing.T) {
	cfg := testGroupConfig()
	cfg.MaxMembers = 2
	group := newGroup(t, cfg)
	mustJoinMember(t, group, "m1")
	mustJoinMember(t, group, "m2")
	if _, err := group.Join("m3", group.Generation()); !errors.Is(err, impl.ErrMemberLimit) {
		t.Fatalf("Join at the member ceiling = %v, want ErrMemberLimit", err)
	}
	if err := group.Leave("m2", group.Generation()); err != nil {
		t.Fatalf("Leave: %v", err)
	}
	if _, err := group.Join("m3", group.Generation()); !errors.Is(err, impl.ErrMemberLimit) {
		t.Fatalf("Join with a departed record still retained = %v, want ErrMemberLimit", err)
	}
	sweep, err := group.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if sweep.Examined != 1 || len(sweep.Removed) != 1 || sweep.Removed[0] != "m2" || sweep.Retained != 0 {
		t.Fatalf("Sweep = %+v, want the departed record removed", sweep)
	}
	if got := group.MemberCount(); got != 1 {
		t.Fatalf("MemberCount() after the sweep = %d, want 1", got)
	}
	mustJoinMember(t, group, "m3")
	if got := group.ActiveCount(); got != 2 {
		t.Fatalf("ActiveCount() = %d, want 2", got)
	}
	stats := group.Stats()
	if stats.Members != 2 || stats.Departed != 0 || stats.Removed != 1 {
		t.Fatalf("Stats() = %+v, want one removed departed record", stats)
	}
}

func TestSweepStaysWithinBudget(t *testing.T) {
	cfg := testGroupConfig()
	cfg.MaxMembers = 8
	cfg.SweepBudget = 2
	group := newGroup(t, cfg)
	for _, memberID := range []string{"m1", "m2", "m3", "m4"} {
		mustJoinMember(t, group, memberID)
	}
	for _, memberID := range []string{"m1", "m2", "m3", "m4"} {
		if err := group.Leave(memberID, group.Generation()); err != nil {
			t.Fatalf("Leave(%s): %v", memberID, err)
		}
	}
	first, err := group.Sweep()
	if err != nil {
		t.Fatalf("first Sweep: %v", err)
	}
	if first.Examined != 2 || len(first.Removed) != 2 || first.Retained != 2 || first.BudgetLeft != 0 {
		t.Fatalf("first Sweep = %+v, want two of four departed records removed", first)
	}
	second, err := group.Sweep()
	if err != nil {
		t.Fatalf("second Sweep: %v", err)
	}
	if second.Examined != 2 || len(second.Removed) != 2 || second.Retained != 0 || second.Generation <= first.Generation {
		t.Fatalf("second Sweep = %+v, want the remaining records removed", second)
	}
	if got := group.DepartedCount(); got != 0 {
		t.Fatalf("DepartedCount() = %d, want 0", got)
	}
	empty, err := group.Sweep()
	if err != nil {
		t.Fatalf("empty Sweep: %v", err)
	}
	if empty.Examined != 0 || len(empty.Removed) != 0 || empty.BudgetLeft != cfg.SweepBudget || empty.Generation != second.Generation {
		t.Fatalf("empty Sweep = %+v, want no change", empty)
	}
	if got := group.MemberCount(); got != 0 {
		t.Fatalf("MemberCount() after the sweeps = %d, want 0", got)
	}
}

func TestSnapshotRoundTripKeepsGroup(t *testing.T) {
	cfg := testGroupConfig()
	cfg.MaxMembers = 8
	group := newGroup(t, cfg)
	mustJoinMember(t, group, "m1")
	mustJoinMember(t, group, "m2")
	mustRebalance(t, group)
	if _, err := group.Commit("m1", 0, 100, group.Generation()); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	generation := group.Generation()
	data, err := group.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewConsumerGroup(impl.GroupConfig{
		MaxMembers:        1,
		PartitionCount:    2,
		InitialGeneration: 1,
		SweepBudget:       1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != generation {
		t.Fatalf("Generation() after restore = %d, want %d", got, generation)
	}
	if got := fresh.MemberCount(); got != 2 {
		t.Fatalf("MemberCount() after restore = %d, want 2", got)
	}
	if got := fresh.Assignment("m1"); len(got) != 2 || got[0] != 0 || got[1] != 2 {
		t.Fatalf("Assignment(m1) after restore = %+v, want partitions 0 and 2", got)
	}
	if got, ok := fresh.Committed(0); !ok || got != 100 {
		t.Fatalf("Committed(0) after restore = %d/%v, want 100", got, ok)
	}
	receipt, err := fresh.Commit("m1", 0, 120, fresh.Generation())
	if err != nil {
		t.Fatalf("Commit after restore: %v", err)
	}
	if receipt.Offset != 120 || receipt.Previous != 100 {
		t.Fatalf("Commit after restore = %+v, want 100 to 120", receipt)
	}
	if _, err := fresh.Heartbeat("m1", fresh.Generation()); err != nil {
		t.Fatalf("Heartbeat after restore: %v", err)
	}
	audit, err := fresh.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Members != 2 || audit.Assigned != 4 {
		t.Fatalf("Audit() after restore = %+v, want a consistent group", audit)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	group := newGroup(t, testGroupConfig())
	mustJoinMember(t, group, "m1")
	mustRebalance(t, group)
	if _, err := group.Commit("m1", 0, 100, group.Generation()); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	good, err := group.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-group-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := group.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := group.MemberCount(); got != 1 {
			t.Fatalf("MemberCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got, ok := group.Committed(0); !ok || got != 100 {
			t.Fatalf("Committed(0) after rejected payload %d = %d/%v, want 100", i, got, ok)
		}
		if got := group.Generation(); got != 4 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 4", i, got)
		}
	}
	if _, err := group.Commit("m1", 0, 120, group.Generation()); err != nil {
		t.Fatalf("Commit after the rejected payloads: %v", err)
	}
}

func TestParallelCommitsToSeparatePartitions(t *testing.T) {
	cfg := testGroupConfig()
	cfg.MaxMembers = 8
	cfg.PartitionCount = 6
	group := newGroup(t, cfg)
	const workers = 6
	for i := 0; i < workers; i++ {
		mustJoinMember(t, group, fmt.Sprintf("m%d", i))
	}
	mustRebalance(t, group)
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			memberID := fmt.Sprintf("m%d", index)
			offset := int64(100 + index)
			if _, err := group.Commit(memberID, index, offset, group.Generation()); err != nil {
				failures <- fmt.Errorf("Commit(%s, %d): %w", memberID, index, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel commit: %v", err)
	}
	for i := 0; i < workers; i++ {
		got, ok := group.Committed(i)
		if !ok || got != int64(100+i) {
			t.Fatalf("Committed(%d) = %d/%v, want %d", i, got, ok, 100+i)
		}
	}
	if got := group.Offsets(); len(got) != workers {
		t.Fatalf("Offsets() = %+v, want %d watermarks", got, workers)
	}
	if got := group.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want the commits to leave it at 4", got)
	}
	stats := group.Stats()
	if stats.Commits != workers || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six accepted commits", stats)
	}
}
