package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-partition-assignment"
)

func testAssignerConfig() impl.AssignerConfig {
	return impl.AssignerConfig{
		Partitions:    12,
		MaxConsumers:  8,
		CompactBudget: 8,
	}
}

func newAssigner(t *testing.T, cfg impl.AssignerConfig) *impl.PartitionAssigner {
	t.Helper()
	assigner := impl.NewPartitionAssigner(cfg)
	if assigner == nil {
		t.Fatal("NewPartitionAssigner returned nil")
	}
	return assigner
}

func mustAssign(t *testing.T, assigner *impl.PartitionAssigner, consumerID string) impl.AssignmentSheet {
	t.Helper()
	sheet, err := assigner.Assign(consumerID)
	if err != nil {
		t.Fatalf("Assign(%s): %v", consumerID, err)
	}
	return sheet
}

func mustRelease(t *testing.T, assigner *impl.PartitionAssigner, consumerID string) {
	t.Helper()
	if err := assigner.Release(consumerID); err != nil {
		t.Fatalf("Release(%s): %v", consumerID, err)
	}
}

func mustCommitOffset(t *testing.T, assigner *impl.PartitionAssigner, consumerID string, partition int, offset uint64) {
	t.Helper()
	if err := assigner.Commit(consumerID, partition, offset); err != nil {
		t.Fatalf("Commit(%s, %d, %d): %v", consumerID, partition, offset, err)
	}
}

func mustRebalance(t *testing.T, assigner *impl.PartitionAssigner) impl.RebalanceReport {
	t.Helper()
	report, err := assigner.Rebalance()
	if err != nil {
		t.Fatalf("Rebalance: %v", err)
	}
	return report
}

func mustCompact(t *testing.T, assigner *impl.PartitionAssigner) impl.CompactionReport {
	t.Helper()
	report, err := assigner.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	return report
}

func partitionsOf(sheet impl.AssignmentSheet) []int {
	out := make([]int, len(sheet.Partitions))
	copy(out, sheet.Partitions)
	return out
}

func equalPartitions(got []int, want ...int) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestNewAssignerStartsEmpty(t *testing.T) {
	cfg := testAssignerConfig()
	assigner := newAssigner(t, cfg)
	if got := assigner.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := assigner.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := assigner.PartitionCount(); got != 12 {
		t.Fatalf("PartitionCount() = %d, want 12", got)
	}
	if got := assigner.ConsumerCount(); got != 0 {
		t.Fatalf("ConsumerCount() = %d, want 0", got)
	}
	if got := assigner.ReleasedCount(); got != 0 {
		t.Fatalf("ReleasedCount() = %d, want 0", got)
	}
	if got := assigner.AssignmentCount(); got != 0 {
		t.Fatalf("AssignmentCount() = %d, want 0", got)
	}
	if got := assigner.Covered(); got != 0 {
		t.Fatalf("Covered() = %d, want 0", got)
	}
	if got := assigner.Consumers(); len(got) != 0 {
		t.Fatalf("Consumers() = %+v, want no consumer", got)
	}
	if got := assigner.Assignment(); len(got) != 0 {
		t.Fatalf("Assignment() = %+v, want no row", got)
	}
	if got := assigner.ConsumerPartitions("c1"); len(got) != 0 {
		t.Fatalf("ConsumerPartitions(c1) = %+v, want no partition", got)
	}
	if owner, ok := assigner.PartitionOwner(1); ok || owner != "" {
		t.Fatalf("PartitionOwner(1) = %q/%v, want no owner", owner, ok)
	}
	if state, ok := assigner.PartitionState(1); !ok || state != (impl.PartitionState{Partition: 1}) {
		t.Fatalf("PartitionState(1) = %+v/%v, want an unassigned partition", state, ok)
	}
	if _, ok := assigner.PartitionState(0); ok {
		t.Fatal("PartitionState(0) reported an unknown partition")
	}
	if _, ok := assigner.PartitionState(13); ok {
		t.Fatal("PartitionState(13) reported a partition above the configured count")
	}
	if offset, ok := assigner.Offset(1); !ok || offset != 0 {
		t.Fatalf("Offset(1) = %d/%v, want 0", offset, ok)
	}
	if _, ok := assigner.Offset(13); ok {
		t.Fatal("Offset(13) reported a partition above the configured count")
	}
	report := assigner.Reconcile()
	wantReport := impl.AssignmentReconcile{Partitions: 12, Consistent: true, Generation: 1}
	if report != wantReport {
		t.Fatalf("Reconcile() = %+v, want %+v", report, wantReport)
	}
	stats := assigner.Stats()
	wantStats := impl.AssignerStats{Partitions: 12, Generation: 1}
	if stats != wantStats {
		t.Fatalf("Stats() = %+v, want %+v", stats, wantStats)
	}
	sheet := mustAssign(t, assigner, "c1")
	if sheet.ConsumerID != "c1" || sheet.Covered != 12 || sheet.Generation != 2 {
		t.Fatalf("Assign(c1) = %+v, want all twelve partitions at generation 2", sheet)
	}
	if !equalPartitions(partitionsOf(sheet), 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12) {
		t.Fatalf("Assign(c1) partitions = %+v, want 1 through 12", sheet.Partitions)
	}
	if got := assigner.AssignmentCount(); got != 12 {
		t.Fatalf("AssignmentCount() = %d, want 12", got)
	}
	if got := assigner.Covered(); got != 12 {
		t.Fatalf("Covered() = %d, want 12", got)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testAssignerConfig()
	assigner := newAssigner(t, cfg)
	wider := cfg
	wider.Partitions = 16
	wider.MaxConsumers = 12
	wider.CompactBudget = 16
	if err := assigner.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := assigner.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := assigner.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := assigner.PartitionCount(); got != 16 {
		t.Fatalf("PartitionCount() = %d, want 16", got)
	}
	if state, ok := assigner.PartitionState(16); !ok || state != (impl.PartitionState{Partition: 16}) {
		t.Fatalf("PartitionState(16) = %+v/%v, want the new unassigned partition", state, ok)
	}
	if got := assigner.Covered(); got != 0 {
		t.Fatalf("Covered() = %d, want no owner for the new partitions", got)
	}
	broken := wider
	broken.CompactBudget = 0
	if err := assigner.Configure(broken); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure with a zero budget = %v, want ErrInvalidArgument", err)
	}
	if got := assigner.Config(); got != wider {
		t.Fatalf("Config() after the rejected configuration = %+v, want %+v", got, wider)
	}
	if got := assigner.Generation(); got != 2 {
		t.Fatalf("Generation() after the rejected configuration = %d, want 2", got)
	}
	widest := wider
	widest.Partitions = 20
	widest.MaxConsumers = 16
	if err := assigner.Configure(widest); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := assigner.PartitionCount(); got != 20 {
		t.Fatalf("PartitionCount() = %d, want 20", got)
	}
	if got := assigner.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testAssignerConfig()
	assigner := newAssigner(t, cfg)
	cases := []struct {
		name string
		cfg  impl.AssignerConfig
	}{
		{"zero partitions", impl.AssignerConfig{Partitions: 0, MaxConsumers: 8, CompactBudget: 8}},
		{"negative partitions", impl.AssignerConfig{Partitions: -1, MaxConsumers: 8, CompactBudget: 8}},
		{"zero consumers", impl.AssignerConfig{Partitions: 12, MaxConsumers: 0, CompactBudget: 8}},
		{"zero budget", impl.AssignerConfig{Partitions: 12, MaxConsumers: 8, CompactBudget: 0}},
		{"negative budget", impl.AssignerConfig{Partitions: 12, MaxConsumers: 8, CompactBudget: -2}},
	}
	for _, testCase := range cases {
		if err := assigner.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := assigner.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := assigner.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	grown := cfg
	grown.Partitions = 16
	if err := assigner.Configure(grown); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := assigner.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestAssignConsumersDealsPartitions(t *testing.T) {
	cfg := testAssignerConfig()
	assigner := newAssigner(t, cfg)
	first := mustAssign(t, assigner, "c1")
	if !equalPartitions(partitionsOf(first), 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12) || first.Generation != 2 {
		t.Fatalf("Assign(c1) = %+v, want every partition at generation 2", first)
	}
	second := mustAssign(t, assigner, "c2")
	if second.Covered != 12 || second.Generation != 3 {
		t.Fatalf("Assign(c2) = %+v, want full coverage at generation 3", second)
	}
	third := mustAssign(t, assigner, "c3")
	if third.ConsumerID != "c3" || third.Generation != 4 || third.Covered != 12 {
		t.Fatalf("Assign(c3) = %+v, want c3 at generation 4 with full coverage", third)
	}
	if !equalPartitions(partitionsOf(third), 3, 6, 9, 12) {
		t.Fatalf("Assign(c3) partitions = %+v, want 3, 6, 9 and 12", third.Partitions)
	}
	if got := assigner.ConsumerPartitions("c1"); !equalPartitions(got, 1, 4, 7, 10) {
		t.Fatalf("ConsumerPartitions(c1) = %+v, want 1, 4, 7 and 10", got)
	}
	if got := assigner.ConsumerPartitions("c2"); !equalPartitions(got, 2, 5, 8, 11) {
		t.Fatalf("ConsumerPartitions(c2) = %+v, want 2, 5, 8 and 11", got)
	}
	if owner, ok := assigner.PartitionOwner(5); !ok || owner != "c2" {
		t.Fatalf("PartitionOwner(5) = %q/%v, want c2", owner, ok)
	}
	if owner, ok := assigner.PartitionOwner(13); ok || owner != "" {
		t.Fatalf("PartitionOwner(13) = %q/%v, want no owner", owner, ok)
	}
	if got := assigner.ConsumerCount(); got != 3 {
		t.Fatalf("ConsumerCount() = %d, want 3", got)
	}
	if got := assigner.AssignmentCount(); got != 12 {
		t.Fatalf("AssignmentCount() = %d, want 12", got)
	}
	rows := assigner.Assignment()
	wantRows := []impl.PartitionAssignment{
		{ConsumerID: "c1", Partition: 1},
		{ConsumerID: "c1", Partition: 4},
		{ConsumerID: "c1", Partition: 7},
		{ConsumerID: "c1", Partition: 10},
		{ConsumerID: "c2", Partition: 2},
		{ConsumerID: "c2", Partition: 5},
		{ConsumerID: "c2", Partition: 8},
		{ConsumerID: "c2", Partition: 11},
		{ConsumerID: "c3", Partition: 3},
		{ConsumerID: "c3", Partition: 6},
		{ConsumerID: "c3", Partition: 9},
		{ConsumerID: "c3", Partition: 12},
	}
	if len(rows) != len(wantRows) {
		t.Fatalf("Assignment() = %+v, want %d rows", rows, len(wantRows))
	}
	for i := range wantRows {
		if rows[i] != wantRows[i] {
			t.Fatalf("Assignment()[%d] = %+v, want %+v", i, rows[i], wantRows[i])
		}
	}
	report := assigner.Reconcile()
	wantReport := impl.AssignmentReconcile{Partitions: 12, Assigned: 12, Rows: 12, Consumers: 3, Consistent: true, Generation: 4}
	if report != wantReport {
		t.Fatalf("Reconcile() = %+v, want %+v", report, wantReport)
	}
	stats := assigner.Stats()
	wantStats := impl.AssignerStats{Partitions: 12, Consumers: 3, Assigned: 12, Assigns: 3, Rebalances: 3, Generation: 4}
	if stats != wantStats {
		t.Fatalf("Stats() = %+v, want %+v", stats, wantStats)
	}
}

func TestBeginCommitRebalance(t *testing.T) {
	cfg := testAssignerConfig()
	assigner := newAssigner(t, cfg)
	mustAssign(t, assigner, "c1")
	mustAssign(t, assigner, "c2")
	token, err := assigner.BeginRebalance()
	if err != nil {
		t.Fatalf("BeginRebalance: %v", err)
	}
	if token.ID == "" || token.Partitions != 12 || token.Consumers != 2 || token.Rows != 12 || token.Generation != 3 {
		t.Fatalf("BeginRebalance = %+v, want a preparation over twelve rows at generation 3", token)
	}
	if got := assigner.Generation(); got != 3 {
		t.Fatalf("Generation() after the preparation = %d, want 3", got)
	}
	if _, err := assigner.BeginRebalance(); !errors.Is(err, impl.ErrRebalanceOpen) {
		t.Fatalf("second BeginRebalance = %v, want ErrRebalanceOpen", err)
	}
	report, err := assigner.CommitRebalance(token)
	if err != nil {
		t.Fatalf("CommitRebalance: %v", err)
	}
	want := impl.RebalanceReport{Partitions: 12, Assigned: 12, Consumers: 2, Changed: false, Generation: 3}
	if report != want {
		t.Fatalf("CommitRebalance() = %+v, want %+v", report, want)
	}
	if _, err := assigner.CommitRebalance(token); !errors.Is(err, impl.ErrRebalanceMissing) {
		t.Fatalf("second CommitRebalance = %v, want ErrRebalanceMissing", err)
	}
	second, err := assigner.BeginRebalance()
	if err != nil {
		t.Fatalf("BeginRebalance: %v", err)
	}
	if err := assigner.AbortRebalance(second); err != nil {
		t.Fatalf("AbortRebalance: %v", err)
	}
	if _, err := assigner.CommitRebalance(second); !errors.Is(err, impl.ErrRebalanceMissing) {
		t.Fatalf("CommitRebalance after the abort = %v, want ErrRebalanceMissing", err)
	}
	if err := assigner.AbortRebalance(second); !errors.Is(err, impl.ErrRebalanceMissing) {
		t.Fatalf("second AbortRebalance = %v, want ErrRebalanceMissing", err)
	}
	if got := assigner.AssignmentCount(); got != 12 {
		t.Fatalf("AssignmentCount() = %d, want 12", got)
	}
	if got := assigner.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after a pass that changed nothing", got)
	}
	stats := assigner.Stats()
	if stats.Rebalances != 2 || stats.Rejected != 4 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want two rebalances and four rejections", stats)
	}
}

func TestReleaseAndRebalanceKeepOffsets(t *testing.T) {
	cfg := testAssignerConfig()
	assigner := newAssigner(t, cfg)
	mustAssign(t, assigner, "c1")
	mustAssign(t, assigner, "c2")
	mustCommitOffset(t, assigner, "c1", 1, 7)
	if got := assigner.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4", got)
	}
	mustRelease(t, assigner, "c1")
	if got := assigner.ConsumerCount(); got != 1 {
		t.Fatalf("ConsumerCount() after the release = %d, want 1", got)
	}
	if got := assigner.ReleasedCount(); got != 1 {
		t.Fatalf("ReleasedCount() = %d, want 1", got)
	}
	if got := assigner.Covered(); got != 6 {
		t.Fatalf("Covered() after the release = %d, want the six partitions of c2", got)
	}
	if got := assigner.AssignmentCount(); got != 6 {
		t.Fatalf("AssignmentCount() after the release = %d, want 6", got)
	}
	if offset, ok := assigner.Offset(1); !ok || offset != 7 {
		t.Fatalf("Offset(1) after the release = %d/%v, want 7", offset, ok)
	}
	if state, ok := assigner.PartitionState(1); !ok || state != (impl.PartitionState{Partition: 1, Offset: 7}) {
		t.Fatalf("PartitionState(1) after the release = %+v/%v, want an unowned partition at offset 7", state, ok)
	}
	report := mustRebalance(t, assigner)
	want := impl.RebalanceReport{Partitions: 12, Assigned: 12, Consumers: 1, Changed: true, Generation: 6}
	if report != want {
		t.Fatalf("Rebalance() = %+v, want %+v", report, want)
	}
	if got := assigner.ConsumerPartitions("c2"); !equalPartitions(got, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12) {
		t.Fatalf("ConsumerPartitions(c2) = %+v, want every partition", got)
	}
	if got := assigner.Covered(); got != 12 {
		t.Fatalf("Covered() = %d, want 12", got)
	}
	if offset, ok := assigner.Offset(1); !ok || offset != 7 {
		t.Fatalf("Offset(1) after the rebalance = %d/%v, want the offset kept", offset, ok)
	}
	if state, ok := assigner.PartitionState(1); !ok || state != (impl.PartitionState{Partition: 1, Owner: "c2", Offset: 7}) {
		t.Fatalf("PartitionState(1) = %+v/%v, want c2 at offset 7", state, ok)
	}
	mustCommitOffset(t, assigner, "c2", 1, 11)
	if offset, ok := assigner.Offset(1); !ok || offset != 11 {
		t.Fatalf("Offset(1) = %d/%v, want 11", offset, ok)
	}
	stats := assigner.Stats()
	if stats.Assigns != 2 || stats.Releases != 1 || stats.Rebalances != 3 || stats.Commits != 2 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want two assigns, one release, three rebalances and two commits", stats)
	}
}

func TestCommitOffsetsPerPartition(t *testing.T) {
	cfg := testAssignerConfig()
	assigner := newAssigner(t, cfg)
	mustAssign(t, assigner, "c1")
	mustCommitOffset(t, assigner, "c1", 1, 5)
	mustCommitOffset(t, assigner, "c1", 1, 9)
	if err := assigner.Commit("c1", 1, 9); !errors.Is(err, impl.ErrOffsetOrder) {
		t.Fatalf("Commit at the current offset = %v, want ErrOffsetOrder", err)
	}
	if err := assigner.Commit("c1", 1, 4); !errors.Is(err, impl.ErrOffsetOrder) {
		t.Fatalf("Commit below the current offset = %v, want ErrOffsetOrder", err)
	}
	if offset, ok := assigner.Offset(1); !ok || offset != 9 {
		t.Fatalf("Offset(1) = %d/%v, want 9", offset, ok)
	}
	if offset, ok := assigner.Offset(2); !ok || offset != 0 {
		t.Fatalf("Offset(2) = %d/%v, want 0", offset, ok)
	}
	if state, ok := assigner.PartitionState(2); !ok || state != (impl.PartitionState{Partition: 2, Owner: "c1"}) {
		t.Fatalf("PartitionState(2) = %+v/%v, want c1 at offset 0", state, ok)
	}
	if got := assigner.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after two accepted commits", got)
	}
	stats := assigner.Stats()
	if stats.Commits != 2 || stats.Rejected != 2 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want two commits and two rejections", stats)
	}
}

func TestAssignRejectsInvalidConsumers(t *testing.T) {
	cfg := testAssignerConfig()
	cfg.MaxConsumers = 2
	assigner := newAssigner(t, cfg)
	if _, err := assigner.Assign(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Assign with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	mustAssign(t, assigner, "c1")
	if _, err := assigner.Assign("c1"); !errors.Is(err, impl.ErrConsumerExists) {
		t.Fatalf("duplicate Assign = %v, want ErrConsumerExists", err)
	}
	mustAssign(t, assigner, "c2")
	if _, err := assigner.Assign("c3"); !errors.Is(err, impl.ErrConsumerLimit) {
		t.Fatalf("Assign beyond the consumer ceiling = %v, want ErrConsumerLimit", err)
	}
	if err := assigner.Release("c9"); !errors.Is(err, impl.ErrConsumerMissing) {
		t.Fatalf("Release of an unknown consumer = %v, want ErrConsumerMissing", err)
	}
	if got := assigner.ConsumerCount(); got != 2 {
		t.Fatalf("ConsumerCount() = %d, want 2", got)
	}
	if got := assigner.AssignmentCount(); got != 12 {
		t.Fatalf("AssignmentCount() = %d, want 12", got)
	}
	if got := assigner.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3", got)
	}
	stats := assigner.Stats()
	if stats.Assigns != 2 || stats.Rejected != 4 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want two assigns and four rejections", stats)
	}
}

func TestPartitionLookupsAndRoundRobin(t *testing.T) {
	cfg := testAssignerConfig()
	assigner := newAssigner(t, cfg)
	if state, ok := assigner.PartitionState(12); !ok || state != (impl.PartitionState{Partition: 12}) {
		t.Fatalf("PartitionState(12) = %+v/%v, want an unassigned partition", state, ok)
	}
	if _, ok := assigner.PartitionState(0); ok {
		t.Fatal("PartitionState(0) reported an unknown partition")
	}
	if _, ok := assigner.PartitionState(13); ok {
		t.Fatal("PartitionState(13) reported an unknown partition")
	}
	if owner, ok := assigner.PartitionOwner(12); ok || owner != "" {
		t.Fatalf("PartitionOwner(12) = %q/%v, want no owner", owner, ok)
	}
	if got := assigner.ConsumerPartitions("c1"); len(got) != 0 {
		t.Fatalf("ConsumerPartitions(c1) = %+v, want no partition", got)
	}
	if _, ok := assigner.Offset(0); ok {
		t.Fatal("Offset(0) reported an unknown partition")
	}
	if _, ok := assigner.Offset(13); ok {
		t.Fatal("Offset(13) reported an unknown partition")
	}
	report := assigner.Reconcile()
	if !report.Consistent || report.Partitions != 12 || report.Rows != 0 || report.Generation != 1 {
		t.Fatalf("Reconcile() = %+v, want a consistent empty assigner", report)
	}
	mustAssign(t, assigner, "c1")
	if got := assigner.Consumers(); len(got) != 1 || got[0] != "c1" {
		t.Fatalf("Consumers() = %+v, want c1", got)
	}
	rows := assigner.Assignment()
	if len(rows) != 12 || rows[0] != (impl.PartitionAssignment{ConsumerID: "c1", Partition: 1}) || rows[11] != (impl.PartitionAssignment{ConsumerID: "c1", Partition: 12}) {
		t.Fatalf("Assignment() = %+v, want twelve rows from partition 1 to 12", rows)
	}
	if owner, ok := assigner.PartitionOwner(3); !ok || owner != "c1" {
		t.Fatalf("PartitionOwner(3) = %q/%v, want c1", owner, ok)
	}
	if state, ok := assigner.PartitionState(3); !ok || state != (impl.PartitionState{Partition: 3, Owner: "c1"}) {
		t.Fatalf("PartitionState(3) = %+v/%v, want c1", state, ok)
	}
	if got := assigner.ConsumerPartitions("c1"); !equalPartitions(got, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12) {
		t.Fatalf("ConsumerPartitions(c1) = %+v, want every partition", got)
	}
}

func TestCommitRejectsInvalidOwners(t *testing.T) {
	cfg := testAssignerConfig()
	assigner := newAssigner(t, cfg)
	mustAssign(t, assigner, "c1")
	mustAssign(t, assigner, "c2")
	if err := assigner.Commit("c9", 1, 1); !errors.Is(err, impl.ErrConsumerMissing) {
		t.Fatalf("Commit for an unknown consumer = %v, want ErrConsumerMissing", err)
	}
	if err := assigner.Commit("c1", 13, 1); !errors.Is(err, impl.ErrPartitionMissing) {
		t.Fatalf("Commit for a partition above the count = %v, want ErrPartitionMissing", err)
	}
	if err := assigner.Commit("c1", 0, 1); !errors.Is(err, impl.ErrPartitionMissing) {
		t.Fatalf("Commit for partition zero = %v, want ErrPartitionMissing", err)
	}
	if err := assigner.Commit("c1", 2, 1); !errors.Is(err, impl.ErrNotOwner) {
		t.Fatalf("Commit for a partition owned by another consumer = %v, want ErrNotOwner", err)
	}
	mustCommitOffset(t, assigner, "c1", 1, 1)
	if err := assigner.Commit("c1", 1, 1); !errors.Is(err, impl.ErrOffsetOrder) {
		t.Fatalf("Commit at the current offset = %v, want ErrOffsetOrder", err)
	}
	if got := assigner.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4", got)
	}
	stats := assigner.Stats()
	if stats.Commits != 1 || stats.Rejected != 5 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want one commit and five rejections", stats)
	}
}

func TestCompactDropsReleasedConsumers(t *testing.T) {
	cfg := testAssignerConfig()
	cfg.MaxConsumers = 2
	assigner := newAssigner(t, cfg)
	mustAssign(t, assigner, "c1")
	mustAssign(t, assigner, "c2")
	mustRelease(t, assigner, "c1")
	if got := assigner.ConsumerCount(); got != 1 {
		t.Fatalf("ConsumerCount() = %d, want 1", got)
	}
	if got := assigner.ReleasedCount(); got != 1 {
		t.Fatalf("ReleasedCount() = %d, want 1", got)
	}
	if got := assigner.Covered(); got != 6 {
		t.Fatalf("Covered() = %d, want the six partitions of c2", got)
	}
	if _, err := assigner.Assign("c3"); !errors.Is(err, impl.ErrConsumerLimit) {
		t.Fatalf("Assign while a released record is held = %v, want ErrConsumerLimit", err)
	}
	report := mustCompact(t, assigner)
	want := impl.CompactionReport{ReleasedBefore: 1, ReleasedAfter: 0, Dropped: 1, Consumers: 1, Covered: 6, Generation: 5}
	if report != want {
		t.Fatalf("Compact() = %+v, want %+v", report, want)
	}
	if got := assigner.ReleasedCount(); got != 0 {
		t.Fatalf("ReleasedCount() after the pass = %d, want 0", got)
	}
	sheet := mustAssign(t, assigner, "c3")
	if sheet.Generation != 6 || sheet.Covered != 12 {
		t.Fatalf("Assign(c3) after the pass = %+v, want full coverage at generation 6", sheet)
	}
	if got := assigner.ConsumerCount(); got != 2 {
		t.Fatalf("ConsumerCount() = %d, want 2", got)
	}
	if got := assigner.Consumers(); len(got) != 2 || got[0] != "c2" || got[1] != "c3" {
		t.Fatalf("Consumers() = %+v, want c2 and c3", got)
	}
	stats := assigner.Stats()
	if stats.Assigns != 3 || stats.Releases != 1 || stats.Compactions != 1 || stats.Dropped != 1 || stats.Rejected != 1 || stats.Generation != 6 {
		t.Fatalf("Stats() = %+v, want three assigns and one compaction", stats)
	}
}

func TestCompactBudgetIsEnforced(t *testing.T) {
	cfg := testAssignerConfig()
	cfg.CompactBudget = 2
	assigner := newAssigner(t, cfg)
	for i := 1; i <= 5; i++ {
		mustAssign(t, assigner, fmt.Sprintf("c%d", i))
	}
	if got := assigner.ConsumerCount(); got != 5 {
		t.Fatalf("ConsumerCount() = %d, want 5", got)
	}
	for i := 1; i <= 5; i++ {
		mustRelease(t, assigner, fmt.Sprintf("c%d", i))
	}
	if got := assigner.ConsumerCount(); got != 0 {
		t.Fatalf("ConsumerCount() after the releases = %d, want 0", got)
	}
	if got := assigner.ReleasedCount(); got != 5 {
		t.Fatalf("ReleasedCount() = %d, want 5", got)
	}
	if got := assigner.Covered(); got != 0 {
		t.Fatalf("Covered() after the releases = %d, want 0", got)
	}
	if got := assigner.AssignmentCount(); got != 0 {
		t.Fatalf("AssignmentCount() = %d, want 0", got)
	}
	first := mustCompact(t, assigner)
	if first != (impl.CompactionReport{ReleasedBefore: 5, ReleasedAfter: 3, Dropped: 2, Generation: 12}) {
		t.Fatalf("first Compact() = %+v, want two released records dropped", first)
	}
	second := mustCompact(t, assigner)
	if second != (impl.CompactionReport{ReleasedBefore: 3, ReleasedAfter: 1, Dropped: 2, Generation: 13}) {
		t.Fatalf("second Compact() = %+v, want two released records dropped", second)
	}
	third := mustCompact(t, assigner)
	if third != (impl.CompactionReport{ReleasedBefore: 1, ReleasedAfter: 0, Dropped: 1, Generation: 14}) {
		t.Fatalf("third Compact() = %+v, want the last released record dropped", third)
	}
	fourth := mustCompact(t, assigner)
	if fourth != (impl.CompactionReport{Generation: 14}) {
		t.Fatalf("fourth Compact() = %+v, want no change", fourth)
	}
	if got := assigner.ReleasedCount(); got != 0 {
		t.Fatalf("ReleasedCount() = %d, want 0", got)
	}
	stats := assigner.Stats()
	if stats.Assigns != 5 || stats.Releases != 5 || stats.Compactions != 4 || stats.Dropped != 5 || stats.Generation != 14 {
		t.Fatalf("Stats() = %+v, want five released records over four passes", stats)
	}
}

func TestSnapshotRoundTripKeepsAssignment(t *testing.T) {
	cfg := testAssignerConfig()
	assigner := newAssigner(t, cfg)
	mustAssign(t, assigner, "c1")
	mustAssign(t, assigner, "c2")
	mustCommitOffset(t, assigner, "c1", 1, 7)
	mustCommitOffset(t, assigner, "c2", 2, 9)
	data, err := assigner.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewPartitionAssigner(cfg)
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 5 {
		t.Fatalf("Generation() after restore = %d, want 5", got)
	}
	if got := fresh.ConsumerCount(); got != 2 {
		t.Fatalf("ConsumerCount() after restore = %d, want 2", got)
	}
	if got := fresh.AssignmentCount(); got != 12 {
		t.Fatalf("AssignmentCount() after restore = %d, want 12", got)
	}
	if got := fresh.Covered(); got != 12 {
		t.Fatalf("Covered() after restore = %d, want 12", got)
	}
	if got := fresh.Consumers(); len(got) != 2 || got[0] != "c1" || got[1] != "c2" {
		t.Fatalf("Consumers() after restore = %+v, want c1 and c2", got)
	}
	if got := fresh.ConsumerPartitions("c1"); !equalPartitions(got, 1, 3, 5, 7, 9, 11) {
		t.Fatalf("ConsumerPartitions(c1) after restore = %+v, want odd partitions", got)
	}
	if owner, ok := fresh.PartitionOwner(2); !ok || owner != "c2" {
		t.Fatalf("PartitionOwner(2) after restore = %q/%v, want c2", owner, ok)
	}
	if offset, ok := fresh.Offset(1); !ok || offset != 7 {
		t.Fatalf("Offset(1) after restore = %d/%v, want 7", offset, ok)
	}
	if state, ok := fresh.PartitionState(2); !ok || state != (impl.PartitionState{Partition: 2, Owner: "c2", Offset: 9}) {
		t.Fatalf("PartitionState(2) after restore = %+v/%v, want c2 at offset 9", state, ok)
	}
	report := fresh.Reconcile()
	if !report.Consistent || report.Assigned != 12 || report.Rows != 12 || report.Consumers != 2 {
		t.Fatalf("Reconcile() after restore = %+v, want a consistent assigner", report)
	}
	mustRelease(t, fresh, "c2")
	rebalanced := mustRebalance(t, fresh)
	if rebalanced != (impl.RebalanceReport{Partitions: 12, Assigned: 12, Consumers: 1, Changed: true, Generation: 7}) {
		t.Fatalf("Rebalance() after restore = %+v, want c1 to take every partition", rebalanced)
	}
	mustCommitOffset(t, fresh, "c1", 2, 11)
	if offset, ok := fresh.Offset(2); !ok || offset != 11 {
		t.Fatalf("Offset(2) = %d/%v, want 11", offset, ok)
	}
	stats := fresh.Stats()
	if stats.Commits != 3 || stats.Generation != 8 {
		t.Fatalf("Stats() after restore = %+v, want the restored counters plus one commit", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	cfg := testAssignerConfig()
	assigner := newAssigner(t, cfg)
	mustAssign(t, assigner, "c1")
	mustCommitOffset(t, assigner, "c1", 5, 3)
	good, err := assigner.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-partition-assignment-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := assigner.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := assigner.AssignmentCount(); got != 12 {
			t.Fatalf("AssignmentCount() after rejected payload %d = %d, want 12", i, got)
		}
		if got := assigner.Covered(); got != 12 {
			t.Fatalf("Covered() after rejected payload %d = %d, want 12", i, got)
		}
		if got := assigner.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", i, got)
		}
		if offset, ok := assigner.Offset(5); !ok || offset != 3 {
			t.Fatalf("Offset(5) after rejected payload %d = %d/%v, want 3", i, offset, ok)
		}
	}
	sheet := mustAssign(t, assigner, "c2")
	if sheet.Generation != 4 {
		t.Fatalf("Assign after rejected payloads = %+v, want generation 4", sheet)
	}
	stats := assigner.Stats()
	if stats.Rejected != 4 || stats.Assigns != 2 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want two assigns and four rejections", stats)
	}
}

func TestParallelDistinctCommits(t *testing.T) {
	cfg := testAssignerConfig()
	assigner := newAssigner(t, cfg)
	mustAssign(t, assigner, "c1")
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			partition := worker + 1
			offset := uint64(worker + 1)
			if err := assigner.Commit("c1", partition, offset); err != nil {
				failures <- fmt.Errorf("Commit(%d, %d): %w", partition, offset, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel commit: %v", err)
	}
	if got := assigner.Generation(); got != workers+2 {
		t.Fatalf("Generation() = %d, want %d", got, workers+2)
	}
	for i := 0; i < workers; i++ {
		partition := i + 1
		want := uint64(i + 1)
		if offset, ok := assigner.Offset(partition); !ok || offset != want {
			t.Fatalf("Offset(%d) = %d/%v, want %d", partition, offset, ok, want)
		}
	}
	if offset, ok := assigner.Offset(workers + 1); !ok || offset != 0 {
		t.Fatalf("Offset(%d) = %d/%v, want 0", workers+1, offset, ok)
	}
	if got := assigner.AssignmentCount(); got != 12 {
		t.Fatalf("AssignmentCount() = %d, want 12", got)
	}
	stats := assigner.Stats()
	if stats.Commits != workers || stats.Rejected != 0 || stats.Assigned != 12 {
		t.Fatalf("Stats() = %+v, want %d accepted commits", stats, workers)
	}
}
