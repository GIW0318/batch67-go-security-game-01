package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-retention-enforcement"
)

func testEnforcerConfig() impl.RetentionConfig {
	return impl.RetentionConfig{
		Retention:     6,
		BatchShards:   4,
		MaxPartitions: 8,
		MaxPending:    2,
	}
}

func newEnforcer(t *testing.T, cfg impl.RetentionConfig) *impl.RetentionEnforcer {
	t.Helper()
	enforcer := impl.NewRetentionEnforcer(cfg)
	if enforcer == nil {
		t.Fatal("NewRetentionEnforcer returned nil")
	}
	return enforcer
}

func mustPut(t *testing.T, enforcer *impl.RetentionEnforcer, partitionID string, shards int) impl.PutReceipt {
	t.Helper()
	receipt, err := enforcer.Put(partitionID, shards)
	if err != nil {
		t.Fatalf("Put(%s, %d): %v", partitionID, shards, err)
	}
	return receipt
}

func mustFreeze(t *testing.T, enforcer *impl.RetentionEnforcer, partitionID string) impl.FreezeReceipt {
	t.Helper()
	receipt, err := enforcer.Freeze(partitionID)
	if err != nil {
		t.Fatalf("Freeze(%s): %v", partitionID, err)
	}
	return receipt
}

func TestNewEnforcerStartsEmpty(t *testing.T) {
	cfg := testEnforcerConfig()
	enforcer := newEnforcer(t, cfg)
	if got := enforcer.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := enforcer.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh enforcer", got)
	}
	if got := enforcer.Retention(); got != cfg.Retention {
		t.Fatalf("Retention() = %d, want %d", got, cfg.Retention)
	}
	if got := enforcer.Watermark(); got != 0 {
		t.Fatalf("Watermark() = %d, want 0 without partitions", got)
	}
	if got := enforcer.PartitionCount(); got != 0 {
		t.Fatalf("PartitionCount() = %d, want 0", got)
	}
	if got := enforcer.ShardCount(); got != 0 {
		t.Fatalf("ShardCount() = %d, want 0", got)
	}
	if got := enforcer.FrozenCount(); got != 0 {
		t.Fatalf("FrozenCount() = %d, want 0", got)
	}
	if got := enforcer.Remaining(); got != 0 {
		t.Fatalf("Remaining() = %d, want 0", got)
	}
	if got := enforcer.PendingDeletes(); got != 0 {
		t.Fatalf("PendingDeletes() = %d, want 0", got)
	}
	if _, ok := enforcer.Partition("2026-01"); ok {
		t.Fatal("Partition reported a partition that was never put")
	}
	if got := enforcer.Partitions(); len(got) != 0 {
		t.Fatalf("Partitions() = %+v, want none", got)
	}
	if got := enforcer.PartitionIDs(); len(got) != 0 {
		t.Fatalf("PartitionIDs() = %+v, want none", got)
	}
	if got := enforcer.PartitionView(); len(got) != 0 {
		t.Fatalf("PartitionView() = %+v, want none", got)
	}
	stats := enforcer.Stats()
	if stats.Partitions != 0 || stats.Shards != 0 || stats.Puts != 0 || stats.Watermark != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty enforcer at generation 1", stats)
	}
	audit := enforcer.Audit()
	if !audit.Consistent || audit.Partitions != 0 || audit.Shards != 0 || audit.Generation != 1 {
		t.Fatalf("Audit() = %+v, want a consistent empty enforcer", audit)
	}
	receipt := mustPut(t, enforcer, "2026-01", 2)
	if receipt.PartitionID != "2026-01" || receipt.Generation != 1 || receipt.Shards != 2 || receipt.Partitions != 1 {
		t.Fatalf("Put(2026-01, 2) = %+v, want generation 1 with two shards", receipt)
	}
	if receipt.Watermark != 1 || receipt.EnforcerGeneration != 2 {
		t.Fatalf("Put receipt = %+v, want watermark 1 at enforcer generation 2", receipt)
	}
	if got := enforcer.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after the first partition", got)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testEnforcerConfig()
	enforcer := newEnforcer(t, cfg)
	mustPut(t, enforcer, "2026-01", 2)
	mustPut(t, enforcer, "2026-02", 2)
	mustPut(t, enforcer, "2026-03", 2)
	wider := cfg
	wider.Retention = 8
	wider.BatchShards = 8
	wider.MaxPartitions = 16
	if err := enforcer.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := enforcer.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := enforcer.Generation(); got != 5 {
		t.Fatalf("Generation() = %d, want 5 after three puts and one configuration", got)
	}
	if got := enforcer.PartitionCount(); got != 3 {
		t.Fatalf("PartitionCount() = %d, want the three existing partitions", got)
	}
	if got := enforcer.Watermark(); got != 1 {
		t.Fatalf("Watermark() = %d, want 1 while fewer partitions than the retention exist", got)
	}
	stored, ok := enforcer.Partition("2026-02")
	if !ok || stored.Generation != 2 || stored.Shards != 2 || stored.State != impl.PartitionLive {
		t.Fatalf("Partition(2026-02) = %+v/%v, want the original live partition", stored, ok)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testEnforcerConfig()
	enforcer := newEnforcer(t, cfg)
	cases := []struct {
		name string
		cfg  impl.RetentionConfig
	}{
		{"zero retention", impl.RetentionConfig{Retention: 0, BatchShards: 2, MaxPartitions: 2, MaxPending: 2}},
		{"negative batch", impl.RetentionConfig{Retention: 2, BatchShards: -1, MaxPartitions: 2, MaxPending: 2}},
		{"zero partitions", impl.RetentionConfig{Retention: 2, BatchShards: 2, MaxPartitions: 0, MaxPending: 2}},
		{"zero pending", impl.RetentionConfig{Retention: 2, BatchShards: 2, MaxPartitions: 2, MaxPending: 0}},
	}
	for _, testCase := range cases {
		if err := enforcer.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := enforcer.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := enforcer.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	mustPut(t, enforcer, "2026-01", 2)
	mustPut(t, enforcer, "2026-02", 2)
	mustPut(t, enforcer, "2026-03", 2)
	below := cfg
	below.MaxPartitions = 2
	if err := enforcer.Configure(below); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the partition population = %v, want ErrInvalidArgument", err)
	}
	if got := enforcer.Generation(); got != 4 {
		t.Fatalf("Generation() after the rejected shrink = %d, want 4", got)
	}
	tight := cfg
	tight.BatchShards = 2
	if err := enforcer.Configure(tight); err != nil {
		t.Fatalf("Configure with a smaller batch: %v", err)
	}
	if got := enforcer.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := enforcer.Generation(); got != 5 {
		t.Fatalf("Generation() = %d, want 5 after one accepted configuration", got)
	}
}

func TestPutAssignsGenerations(t *testing.T) {
	cfg := testEnforcerConfig()
	enforcer := newEnforcer(t, cfg)
	ids := []string{"2026-01", "2026-02", "2026-03", "2026-04", "2026-05", "2026-06"}
	for index, partitionID := range ids {
		receipt := mustPut(t, enforcer, partitionID, 2)
		wantGeneration := uint64(index + 1)
		if receipt.Generation != wantGeneration || receipt.Partitions != index+1 {
			t.Fatalf("Put(%s) = %+v, want insertion generation %d", partitionID, receipt, wantGeneration)
		}
	}
	if got := enforcer.Watermark(); got != 1 {
		t.Fatalf("Watermark() = %d, want 1 for six partitions inside a six-generation retention", got)
	}
	if got := enforcer.Remaining(); got != 6 {
		t.Fatalf("Remaining() = %d, want 6", got)
	}
	if got := enforcer.ShardCount(); got != 12 {
		t.Fatalf("ShardCount() = %d, want 12", got)
	}
	if got := enforcer.FrozenCount(); got != 0 {
		t.Fatalf("FrozenCount() = %d, want 0", got)
	}
	if got := enforcer.PartitionIDs(); len(got) != 6 || got[0] != "2026-01" || got[5] != "2026-06" {
		t.Fatalf("PartitionIDs() = %+v, want the six identifiers in insertion order", got)
	}
	infos := enforcer.Partitions()
	if len(infos) != 6 {
		t.Fatalf("Partitions() = %+v, want six records", infos)
	}
	for index, info := range infos {
		if info.Generation != uint64(index+1) || info.Shards != 2 || info.State != impl.PartitionLive || info.Frozen {
			t.Fatalf("Partitions()[%d] = %+v, want a live partition with two shards", index, info)
		}
	}
	audit := enforcer.Audit()
	if !audit.Consistent || audit.Partitions != 6 || audit.Shards != 12 || audit.Watermark != 1 {
		t.Fatalf("Audit() = %+v, want a consistent six-partition table", audit)
	}
	stats := enforcer.Stats()
	if stats.Partitions != 6 || stats.Shards != 12 || stats.Puts != 6 || stats.Watermark != 1 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want six puts at generation 7", stats)
	}
}

func TestFreezeAndLookup(t *testing.T) {
	enforcer := newEnforcer(t, testEnforcerConfig())
	mustPut(t, enforcer, "2026-01", 2)
	mustPut(t, enforcer, "2026-02", 2)
	mustPut(t, enforcer, "2026-03", 2)
	receipt := mustFreeze(t, enforcer, "2026-02")
	if receipt.PartitionID != "2026-02" || !receipt.Frozen || receipt.Generation != 5 {
		t.Fatalf("Freeze(2026-02) = %+v, want a frozen partition at generation 5", receipt)
	}
	stored, ok := enforcer.Partition("2026-02")
	if !ok || !stored.Frozen || stored.State != impl.PartitionFrozen || stored.Shards != 2 {
		t.Fatalf("Partition(2026-02) = %+v/%v, want a frozen partition", stored, ok)
	}
	if got := enforcer.FrozenCount(); got != 1 {
		t.Fatalf("FrozenCount() = %d, want 1", got)
	}
	infos := enforcer.Partitions()
	if len(infos) != 3 || infos[1].State != impl.PartitionFrozen {
		t.Fatalf("Partitions() = %+v, want the second record frozen", infos)
	}
	if got := enforcer.Watermark(); got != 1 {
		t.Fatalf("Watermark() = %d, want 1; freezing must not move it", got)
	}
	if got := enforcer.Remaining(); got != 3 {
		t.Fatalf("Remaining() = %d, want 3", got)
	}
	if _, err := enforcer.Freeze("2026-09"); !errors.Is(err, impl.ErrPartitionMissing) {
		t.Fatalf("Freeze of an unknown partition = %v, want ErrPartitionMissing", err)
	}
	if _, err := enforcer.Freeze("2026-02"); !errors.Is(err, impl.ErrAlreadyFrozen) {
		t.Fatalf("repeated Freeze = %v, want ErrAlreadyFrozen", err)
	}
}

func TestExpireDeletesOldest(t *testing.T) {
	cfg := testEnforcerConfig()
	cfg.Retention = 2
	cfg.BatchShards = 8
	enforcer := newEnforcer(t, cfg)
	for _, partitionID := range []string{"2026-01", "2026-02", "2026-03", "2026-04"} {
		mustPut(t, enforcer, partitionID, 2)
	}
	if got := enforcer.Watermark(); got != 3 {
		t.Fatalf("Watermark() = %d, want 3 with two retained generations", got)
	}
	report, err := enforcer.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if report.Examined != 4 || report.Deleted != 2 || report.Retained != 2 || report.ShardsDeleted != 4 || report.BudgetLeft != 4 {
		t.Fatalf("Expire = %+v, want the two oldest partitions deleted", report)
	}
	if report.Watermark != 3 || report.Generation != 6 {
		t.Fatalf("Expire report = %+v, want watermark 3 at generation 6", report)
	}
	if got := enforcer.Remaining(); got != 2 {
		t.Fatalf("Remaining() = %d, want 2", got)
	}
	if got := enforcer.ShardCount(); got != 4 {
		t.Fatalf("ShardCount() = %d, want 4", got)
	}
	if got := enforcer.PartitionIDs(); len(got) != 2 || got[0] != "2026-03" || got[1] != "2026-04" {
		t.Fatalf("PartitionIDs() = %+v, want 2026-03 and 2026-04", got)
	}
	if _, ok := enforcer.Partition("2026-01"); ok {
		t.Fatal("Partition(2026-01) still exists after expiry")
	}
	stats := enforcer.Stats()
	if stats.Expirations != 2 || stats.Partitions != 2 || stats.Shards != 4 || stats.Generation != 6 {
		t.Fatalf("Stats() = %+v, want two expirations", stats)
	}
}

func TestTwoPhaseDeleteCommitsOnce(t *testing.T) {
	cfg := testEnforcerConfig()
	cfg.Retention = 2
	cfg.BatchShards = 8
	enforcer := newEnforcer(t, cfg)
	for _, partitionID := range []string{"2026-01", "2026-02", "2026-03", "2026-04"} {
		mustPut(t, enforcer, partitionID, 2)
	}
	token, err := enforcer.BeginDelete("2026-01")
	if err != nil {
		t.Fatalf("BeginDelete: %v", err)
	}
	if token.PartitionID != "2026-01" || token.Generation != 1 || token.EnforcerGeneration != 5 || token.Frozen {
		t.Fatalf("BeginDelete(2026-01) = %+v, want the first insert generation at generation 5", token)
	}
	if got := enforcer.PendingDeletes(); got != 1 {
		t.Fatalf("PendingDeletes() = %d, want 1", got)
	}
	if _, err := enforcer.BeginDelete("2026-01"); !errors.Is(err, impl.ErrDeleteOpen) {
		t.Fatalf("duplicate BeginDelete = %v, want ErrDeleteOpen", err)
	}
	if stored, ok := enforcer.Partition("2026-01"); !ok || stored.Generation != 1 {
		t.Fatalf("Partition(2026-01) while prepared = %+v/%v, want the live partition", stored, ok)
	}
	receipt, err := enforcer.CommitDelete(token)
	if err != nil {
		t.Fatalf("CommitDelete: %v", err)
	}
	if receipt.PartitionID != "2026-01" || receipt.Shards != 2 || receipt.Remaining != 3 || receipt.Watermark != 3 || receipt.Generation != 6 {
		t.Fatalf("CommitDelete = %+v, want one partition deleted at generation 6", receipt)
	}
	if got := enforcer.PendingDeletes(); got != 0 {
		t.Fatalf("PendingDeletes() = %d, want 0", got)
	}
	if _, err := enforcer.CommitDelete(token); !errors.Is(err, impl.ErrDeleteMissing) {
		t.Fatalf("repeated CommitDelete = %v, want ErrDeleteMissing", err)
	}
	second, err := enforcer.BeginDelete("2026-02")
	if err != nil {
		t.Fatalf("BeginDelete(2026-02): %v", err)
	}
	if err := enforcer.AbortDelete(second); err != nil {
		t.Fatalf("AbortDelete: %v", err)
	}
	if _, err := enforcer.CommitDelete(second); !errors.Is(err, impl.ErrDeleteMissing) {
		t.Fatalf("CommitDelete after the abort = %v, want ErrDeleteMissing", err)
	}
	if _, err := enforcer.BeginDelete("2026-04"); !errors.Is(err, impl.ErrNotExpired) {
		t.Fatalf("BeginDelete within retention = %v, want ErrNotExpired", err)
	}
	stats := enforcer.Stats()
	if stats.Deletes != 1 || stats.Rejected != 4 || stats.Partitions != 3 {
		t.Fatalf("Stats() = %+v, want one delete and four rejections", stats)
	}
}

func TestPutAndFreezeRejectInvalidInput(t *testing.T) {
	enforcer := newEnforcer(t, testEnforcerConfig())
	if _, err := enforcer.Put("", 2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Put with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := enforcer.Put("2026-01", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Put with zero shards = %v, want ErrInvalidArgument", err)
	}
	if _, err := enforcer.Put("2026-01", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Put with negative shards = %v, want ErrInvalidArgument", err)
	}
	if _, err := enforcer.Put("2026-01", 5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Put with more shards than one batch = %v, want ErrInvalidArgument", err)
	}
	mustPut(t, enforcer, "2026-01", 2)
	if _, err := enforcer.Put("2026-01", 2); !errors.Is(err, impl.ErrPartitionExists) {
		t.Fatalf("duplicate Put = %v, want ErrPartitionExists", err)
	}
	if _, err := enforcer.Freeze("2026-09"); !errors.Is(err, impl.ErrPartitionMissing) {
		t.Fatalf("Freeze of an unknown partition = %v, want ErrPartitionMissing", err)
	}
	if got := enforcer.PartitionCount(); got != 1 {
		t.Fatalf("PartitionCount() = %d, want 1", got)
	}
	if got := enforcer.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want only the accepted put to advance it", got)
	}
	stats := enforcer.Stats()
	if stats.Rejected != 6 || stats.Puts != 1 {
		t.Fatalf("Stats() = %+v, want six rejections and one put", stats)
	}
}

func TestDeleteRejectsLiveFrozenMissing(t *testing.T) {
	cfg := testEnforcerConfig()
	cfg.Retention = 2
	enforcer := newEnforcer(t, cfg)
	mustPut(t, enforcer, "2026-01", 2)
	mustPut(t, enforcer, "2026-02", 2)
	mustPut(t, enforcer, "2026-03", 2)
	if _, err := enforcer.Delete("2026-02"); !errors.Is(err, impl.ErrNotExpired) {
		t.Fatalf("Delete within retention = %v, want ErrNotExpired", err)
	}
	mustFreeze(t, enforcer, "2026-03")
	if _, err := enforcer.Delete("2026-03"); !errors.Is(err, impl.ErrPartitionFrozen) {
		t.Fatalf("Delete of a frozen partition = %v, want ErrPartitionFrozen", err)
	}
	if _, err := enforcer.Delete("2026-09"); !errors.Is(err, impl.ErrPartitionMissing) {
		t.Fatalf("Delete of an unknown partition = %v, want ErrPartitionMissing", err)
	}
	if _, err := enforcer.Delete(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Delete with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if got := enforcer.Remaining(); got != 3 {
		t.Fatalf("Remaining() = %d, want 3", got)
	}
	stats := enforcer.Stats()
	if stats.Rejected != 4 || stats.Deletes != 0 {
		t.Fatalf("Stats() = %+v, want four rejections and no deletes", stats)
	}
}

func TestDeleteExpiredPartition(t *testing.T) {
	cfg := testEnforcerConfig()
	cfg.Retention = 2
	enforcer := newEnforcer(t, cfg)
	mustPut(t, enforcer, "2026-01", 2)
	mustPut(t, enforcer, "2026-02", 2)
	mustPut(t, enforcer, "2026-03", 2)
	receipt, err := enforcer.Delete("2026-01")
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if receipt.PartitionID != "2026-01" || receipt.Shards != 2 || receipt.Remaining != 2 || receipt.Watermark != 2 || receipt.Generation != 5 {
		t.Fatalf("Delete(2026-01) = %+v, want the oldest partition removed at generation 5", receipt)
	}
	if _, ok := enforcer.Partition("2026-01"); ok {
		t.Fatal("Partition(2026-01) still exists after the delete")
	}
	if _, err := enforcer.Delete("2026-01"); !errors.Is(err, impl.ErrPartitionMissing) {
		t.Fatalf("repeated Delete = %v, want ErrPartitionMissing", err)
	}
	if got := enforcer.Remaining(); got != 2 {
		t.Fatalf("Remaining() = %d, want 2", got)
	}
	if got := enforcer.ShardCount(); got != 4 {
		t.Fatalf("ShardCount() = %d, want 4", got)
	}
}

func TestPartitionCapacity(t *testing.T) {
	cfg := testEnforcerConfig()
	cfg.Retention = 1
	cfg.MaxPartitions = 2
	enforcer := newEnforcer(t, cfg)
	mustPut(t, enforcer, "2026-01", 2)
	mustPut(t, enforcer, "2026-02", 2)
	if _, err := enforcer.Put("2026-03", 2); !errors.Is(err, impl.ErrPartitionLimit) {
		t.Fatalf("Put beyond the partition ceiling = %v, want ErrPartitionLimit", err)
	}
	if got := enforcer.PartitionCount(); got != 2 {
		t.Fatalf("PartitionCount() = %d, want 2", got)
	}
	report, err := enforcer.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if report.Deleted != 1 || report.Retained != 1 || report.ShardsDeleted != 2 {
		t.Fatalf("Expire = %+v, want the oldest partition removed", report)
	}
	third := mustPut(t, enforcer, "2026-03", 2)
	if third.Generation != 3 || third.Partitions != 2 {
		t.Fatalf("Put after freeing a slot = %+v, want insertion generation 3", third)
	}
	stats := enforcer.Stats()
	if stats.Rejected != 1 || stats.Puts != 3 || stats.Partitions != 2 {
		t.Fatalf("Stats() = %+v, want one rejection and three puts", stats)
	}
}

func TestExpireStaysWithinShardBudget(t *testing.T) {
	cfg := testEnforcerConfig()
	cfg.Retention = 2
	cfg.BatchShards = 3
	enforcer := newEnforcer(t, cfg)
	for _, partitionID := range []string{"2026-01", "2026-02", "2026-03", "2026-04", "2026-05", "2026-06"} {
		mustPut(t, enforcer, partitionID, 2)
	}
	for round := 0; round < 4; round++ {
		report, err := enforcer.Expire()
		if err != nil {
			t.Fatalf("Expire round %d: %v", round, err)
		}
		if report.Examined != 1 || report.Deleted != 1 || report.Retained != 0 || report.ShardsDeleted != 2 || report.BudgetLeft != 1 {
			t.Fatalf("Expire round %d = %+v, want exactly one two-shard partition removed", round, report)
		}
		if report.Generation != uint64(8+round) {
			t.Fatalf("Expire round %d generation = %d, want %d", round, report.Generation, 8+round)
		}
	}
	last, err := enforcer.Expire()
	if err != nil {
		t.Fatalf("final Expire: %v", err)
	}
	if last.Examined != 2 || last.Deleted != 0 || last.Retained != 2 || last.ShardsDeleted != 0 || last.BudgetLeft != 3 || last.Generation != 11 {
		t.Fatalf("final Expire = %+v, want the two retained generations examined without deletion", last)
	}
	if got := enforcer.Remaining(); got != 2 {
		t.Fatalf("Remaining() = %d, want 2", got)
	}
	if got := enforcer.ShardCount(); got != 4 {
		t.Fatalf("ShardCount() = %d, want 4", got)
	}
	stats := enforcer.Stats()
	if stats.Expirations != 4 || stats.Partitions != 2 {
		t.Fatalf("Stats() = %+v, want four expired partitions", stats)
	}
}

func TestSnapshotRoundTripKeepsPartitions(t *testing.T) {
	cfg := testEnforcerConfig()
	enforcer := newEnforcer(t, cfg)
	mustPut(t, enforcer, "2026-01", 2)
	mustPut(t, enforcer, "2026-02", 2)
	mustPut(t, enforcer, "2026-03", 2)
	mustFreeze(t, enforcer, "2026-02")
	data, err := enforcer.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewRetentionEnforcer(impl.RetentionConfig{
		Retention:     1,
		BatchShards:   1,
		MaxPartitions: 2,
		MaxPending:    1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 5 {
		t.Fatalf("Generation() after restore = %d, want 5", got)
	}
	if got := fresh.Retention(); got != cfg.Retention {
		t.Fatalf("Retention() after restore = %d, want %d", got, cfg.Retention)
	}
	if got := fresh.Watermark(); got != 1 {
		t.Fatalf("Watermark() after restore = %d, want 1", got)
	}
	if got := fresh.PartitionCount(); got != 3 {
		t.Fatalf("PartitionCount() after restore = %d, want 3", got)
	}
	if got := fresh.FrozenCount(); got != 1 {
		t.Fatalf("FrozenCount() after restore = %d, want 1", got)
	}
	if got := fresh.PartitionIDs(); len(got) != 3 || got[0] != "2026-01" || got[2] != "2026-03" {
		t.Fatalf("PartitionIDs() after restore = %+v, want three partitions in order", got)
	}
	stored, ok := fresh.Partition("2026-02")
	if !ok || !stored.Frozen || stored.State != impl.PartitionFrozen || stored.Shards != 2 {
		t.Fatalf("Partition(2026-02) after restore = %+v/%v, want a frozen partition", stored, ok)
	}
	fourth := mustPut(t, fresh, "2026-04", 2)
	if fourth.Generation != 4 || fourth.EnforcerGeneration != 6 {
		t.Fatalf("Put after restore = %+v, want insertion generation 4 at enforcer generation 6", fourth)
	}
	mustFreeze(t, fresh, "2026-03")
	report, err := fresh.Expire()
	if err != nil {
		t.Fatalf("Expire after restore: %v", err)
	}
	if report.Deleted != 0 || report.Retained != 4 || report.Watermark != 1 {
		t.Fatalf("Expire after restore = %+v, want all four partitions inside retention", report)
	}
}

func TestRestoreRejectsBadPayload(t *testing.T) {
	cfg := testEnforcerConfig()
	enforcer := newEnforcer(t, cfg)
	mustPut(t, enforcer, "2026-01", 2)
	mustPut(t, enforcer, "2026-02", 2)
	good, err := enforcer.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-retention-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := enforcer.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if _, ok := enforcer.Partition("2026-01"); !ok {
			t.Fatalf("Partition(2026-01) after rejected payload %d is missing", i)
		}
		if got := enforcer.Remaining(); got != 2 {
			t.Fatalf("Remaining() after rejected payload %d = %d, want 2", i, got)
		}
		if got := enforcer.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", i, got)
		}
	}
	mustPut(t, enforcer, "2026-03", 2)
	if got := enforcer.Remaining(); got != 3 {
		t.Fatalf("Remaining() = %d, want the live partitions plus 2026-03", got)
	}
}

func TestParallelPutsDistinctPartitions(t *testing.T) {
	cfg := testEnforcerConfig()
	cfg.MaxPartitions = 16
	enforcer := newEnforcer(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			partitionID := fmt.Sprintf("2026-%02d", index+1)
			if _, err := enforcer.Put(partitionID, 2); err != nil {
				failures <- fmt.Errorf("Put(%s): %w", partitionID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel put: %v", err)
	}
	if got := enforcer.Remaining(); got != workers {
		t.Fatalf("Remaining() = %d, want %d", got, workers)
	}
	if got := enforcer.ShardCount(); got != workers*2 {
		t.Fatalf("ShardCount() = %d, want %d", got, workers*2)
	}
	generations := make(map[uint64]struct{}, workers)
	for i := 0; i < workers; i++ {
		stored, ok := enforcer.Partition(fmt.Sprintf("2026-%02d", i+1))
		if !ok {
			t.Fatalf("partition 2026-%02d is missing", i+1)
		}
		generations[stored.Generation] = struct{}{}
	}
	if len(generations) != workers {
		t.Fatalf("insertion generations %v, want %d distinct values", generations, workers)
	}
	stats := enforcer.Stats()
	if stats.Puts != workers || stats.Partitions != workers || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want %d accepted puts", stats, workers)
	}
}
