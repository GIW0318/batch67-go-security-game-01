package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-wal-group-commit"
)

func testCommitConfig() impl.CommitConfig {
	return impl.CommitConfig{
		MaxBatch:       8,
		MaxPending:     16,
		SegmentRecords: 8,
		MaxSyncDelay:   4,
	}
}

func mustAppend(t *testing.T, c *impl.GroupCommitter, payload string) impl.Record {
	t.Helper()
	rec, err := c.Append(payload)
	if err != nil {
		t.Fatalf("Append(%q) failed: %v", payload, err)
	}
	return rec
}

func mustBeginGroup(t *testing.T, c *impl.GroupCommitter) impl.Group {
	t.Helper()
	group, err := c.BeginGroup()
	if err != nil {
		t.Fatalf("BeginGroup failed: %v", err)
	}
	return group
}

func TestAppendAssignsSequence(t *testing.T) {
	c := impl.NewGroupCommitter(testCommitConfig())
	first := mustAppend(t, c, "alpha")
	if first.Seq != 1 || first.Payload != "alpha" || first.State != impl.RecordPending || first.GroupID != 0 {
		t.Fatalf("record = %+v, want pending sequence 1 with payload alpha", first)
	}
	second := mustAppend(t, c, "beta")
	if second.Seq != 2 {
		t.Fatalf("second record = %+v, want sequence 2", second)
	}
	stored, ok := c.RecordAt(1)
	if !ok || stored.Payload != "alpha" || stored.Seq != 1 {
		t.Fatalf("record at 1 = %+v/%v, want alpha at sequence 1", stored, ok)
	}
	if got := c.AppendSeq(); got != 2 {
		t.Fatalf("AppendSeq = %d, want 2", got)
	}
	if got := c.PendingRecords(); got != 2 {
		t.Fatalf("PendingRecords = %d, want 2", got)
	}
	if stats := c.Stats(); stats.Records != 2 || stats.Pending != 2 {
		t.Fatalf("stats = %+v, want two pending records", stats)
	}
}

func TestConfigureReplacesCommitLimits(t *testing.T) {
	c := impl.NewGroupCommitter(testCommitConfig())
	cfg := impl.CommitConfig{
		MaxBatch:       4,
		MaxPending:     32,
		SegmentRecords: 16,
		MaxSyncDelay:   2,
	}
	if err := c.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := c.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	group := mustBeginGroup(t, c)
	for i := 0; i < 4; i++ {
		if _, err := c.AddToGroup(group.ID, fmt.Sprintf("rec-%d", i)); err != nil {
			t.Fatalf("AddToGroup %d failed: %v", i, err)
		}
	}
	committed, err := c.CommitGroup(group.ID)
	if err != nil {
		t.Fatalf("CommitGroup failed: %v", err)
	}
	if committed.Records != 4 || committed.State != impl.GroupDurable {
		t.Fatalf("group = %+v, want four durable records", committed)
	}
}

func TestBeginGroupOpensBatch(t *testing.T) {
	c := impl.NewGroupCommitter(testCommitConfig())
	group := mustBeginGroup(t, c)
	if group.ID == 0 || group.Records != 0 || group.State != impl.GroupOpen || group.DurableSeq != 0 {
		t.Fatalf("group = %+v, want a fresh open group", group)
	}
	stored, ok := c.Group(group.ID)
	if !ok || stored.State != impl.GroupOpen {
		t.Fatalf("stored group = %+v/%v, want the open group", stored, ok)
	}
	if stats := c.Stats(); stats.Groups != 1 || stats.Pending != 0 {
		t.Fatalf("stats = %+v, want one empty group", stats)
	}
}

func TestAddToGroupCollectsRecords(t *testing.T) {
	c := impl.NewGroupCommitter(testCommitConfig())
	group := mustBeginGroup(t, c)
	for i := 0; i < 3; i++ {
		updated, err := c.AddToGroup(group.ID, fmt.Sprintf("payload-%d", i))
		if err != nil {
			t.Fatalf("AddToGroup %d failed: %v", i, err)
		}
		if updated.Records != i+1 {
			t.Fatalf("group after add %d = %+v, want %d records", i, updated, i+1)
		}
	}
	if stats := c.Stats(); stats.Pending != 3 || stats.Records != 3 {
		t.Fatalf("stats = %+v, want three pending records", stats)
	}
	stored, ok := c.Group(group.ID)
	if !ok || stored.Records != 3 {
		t.Fatalf("stored group = %+v/%v, want three records", stored, ok)
	}
}

func TestCommitGroupAdvancesDurableSeq(t *testing.T) {
	c := impl.NewGroupCommitter(testCommitConfig())
	group := mustBeginGroup(t, c)
	for i := 0; i < 3; i++ {
		if _, err := c.AddToGroup(group.ID, fmt.Sprintf("payload-%d", i)); err != nil {
			t.Fatalf("AddToGroup %d failed: %v", i, err)
		}
	}
	committed, err := c.CommitGroup(group.ID)
	if err != nil {
		t.Fatalf("CommitGroup failed: %v", err)
	}
	if committed.State != impl.GroupDurable || committed.Records != 3 || committed.DurableSeq != 3 {
		t.Fatalf("group = %+v, want three durable records through sequence 3", committed)
	}
	if got := c.DurableSeq(); got != 3 {
		t.Fatalf("DurableSeq = %d, want 3", got)
	}
	if got := c.PendingRecords(); got != 0 {
		t.Fatalf("PendingRecords = %d, want 0", got)
	}
	if stats := c.Stats(); stats.Durable != 3 || stats.Commits != 1 {
		t.Fatalf("stats = %+v, want three durable records and one commit", stats)
	}
}

func TestFlushMakesPendingRecordsDurable(t *testing.T) {
	c := impl.NewGroupCommitter(testCommitConfig())
	mustAppend(t, c, "one")
	mustAppend(t, c, "two")
	mustAppend(t, c, "three")
	if err := c.Flush(); err != nil {
		t.Fatalf("Flush failed: %v", err)
	}
	if got := c.DurableSeq(); got != 3 {
		t.Fatalf("DurableSeq = %d, want 3 after flush", got)
	}
	if got := c.PendingRecords(); got != 0 {
		t.Fatalf("PendingRecords = %d, want 0 after flush", got)
	}
	stored, ok := c.RecordAt(3)
	if !ok || stored.State != impl.RecordDurable || stored.Payload != "three" {
		t.Fatalf("record at 3 = %+v/%v, want the durable third record", stored, ok)
	}
	if stats := c.Stats(); stats.Durable != 3 || stats.Pending != 0 {
		t.Fatalf("stats = %+v, want three durable and no pending records", stats)
	}
}

func TestRotateSealsSegment(t *testing.T) {
	cfg := testCommitConfig()
	cfg.SegmentRecords = 4
	c := impl.NewGroupCommitter(cfg)
	for i := 0; i < 4; i++ {
		mustAppend(t, c, fmt.Sprintf("rec-%d", i))
	}
	if err := c.Rotate(); err != nil {
		t.Fatalf("Rotate failed: %v", err)
	}
	if got := c.Generation(); got != 1 {
		t.Fatalf("Generation = %d, want 1 after rotation", got)
	}
	if got := c.Watermark(); got != 4 {
		t.Fatalf("Watermark = %d, want the sealed sequence 4", got)
	}
	next := mustAppend(t, c, "after-rotate")
	if next.Seq != 5 {
		t.Fatalf("record after rotate = %+v, want sequence 5", next)
	}
	if got := c.Watermark(); got != 4 {
		t.Fatalf("Watermark after new append = %d, want 4", got)
	}
	if stored, ok := c.RecordAt(4); !ok || stored.Payload != "rec-3" {
		t.Fatalf("sealed record at 4 = %+v/%v, want rec-3", stored, ok)
	}
}

func TestCommitGroupRejectsClosedGroup(t *testing.T) {
	c := impl.NewGroupCommitter(testCommitConfig())
	group := mustBeginGroup(t, c)
	if _, err := c.AddToGroup(group.ID, "first"); err != nil {
		t.Fatalf("AddToGroup failed: %v", err)
	}
	if _, err := c.CommitGroup(group.ID); err != nil {
		t.Fatalf("CommitGroup failed: %v", err)
	}
	if _, err := c.CommitGroup(group.ID); !errors.Is(err, impl.ErrGroupClosed) {
		t.Fatalf("second commit error = %v, want ErrGroupClosed", err)
	}
	if stats := c.Stats(); stats.Commits != 1 || stats.Durable != 1 {
		t.Fatalf("stats = %+v, want the original commit only", stats)
	}
}

func TestCommitGroupRejectsUnknownGroup(t *testing.T) {
	c := impl.NewGroupCommitter(testCommitConfig())
	if _, err := c.CommitGroup(99); !errors.Is(err, impl.ErrGroupNotFound) {
		t.Fatalf("unknown commit error = %v, want ErrGroupNotFound", err)
	}
	if _, err := c.AbortGroup(99); !errors.Is(err, impl.ErrGroupNotFound) {
		t.Fatalf("unknown abort error = %v, want ErrGroupNotFound", err)
	}
	if stats := c.Stats(); stats.Commits != 0 || stats.Durable != 0 {
		t.Fatalf("stats = %+v, want no commits", stats)
	}
}

func TestAddToGroupRejectsCommittedGroup(t *testing.T) {
	c := impl.NewGroupCommitter(testCommitConfig())
	group := mustBeginGroup(t, c)
	if _, err := c.AddToGroup(group.ID, "first"); err != nil {
		t.Fatalf("AddToGroup failed: %v", err)
	}
	if _, err := c.CommitGroup(group.ID); err != nil {
		t.Fatalf("CommitGroup failed: %v", err)
	}
	if _, err := c.AddToGroup(group.ID, "late"); !errors.Is(err, impl.ErrGroupClosed) {
		t.Fatalf("late add error = %v, want ErrGroupClosed", err)
	}
	stored, ok := c.Group(group.ID)
	if !ok || stored.Records != 1 || stored.State != impl.GroupDurable {
		t.Fatalf("group = %+v/%v, want the original durable group", stored, ok)
	}
}

func TestAppendEnforcesPendingCap(t *testing.T) {
	cfg := testCommitConfig()
	cfg.MaxPending = 2
	c := impl.NewGroupCommitter(cfg)
	mustAppend(t, c, "one")
	mustAppend(t, c, "two")
	if _, err := c.Append("three"); !errors.Is(err, impl.ErrPendingCap) {
		t.Fatalf("pending cap error = %v, want ErrPendingCap", err)
	}
	if got := c.AppendSeq(); got != 2 {
		t.Fatalf("AppendSeq = %d, want the two accepted records", got)
	}
	if stats := c.Stats(); stats.Records != 2 || stats.Pending != 2 {
		t.Fatalf("stats = %+v, want two pending records", stats)
	}
	if err := c.Flush(); err != nil {
		t.Fatalf("Flush failed: %v", err)
	}
	mustAppend(t, c, "three")
	if stats := c.Stats(); stats.Records != 3 {
		t.Fatalf("stats after flush and append = %+v, want three records", stats)
	}
}

func TestCommitGroupEnforcesBatchLimit(t *testing.T) {
	cfg := testCommitConfig()
	cfg.MaxBatch = 2
	c := impl.NewGroupCommitter(cfg)
	group := mustBeginGroup(t, c)
	if _, err := c.AddToGroup(group.ID, "one"); err != nil {
		t.Fatalf("AddToGroup failed: %v", err)
	}
	if _, err := c.AddToGroup(group.ID, "two"); err != nil {
		t.Fatalf("AddToGroup failed: %v", err)
	}
	if _, err := c.AddToGroup(group.ID, "three"); !errors.Is(err, impl.ErrBatchTooLarge) {
		t.Fatalf("batch limit error = %v, want ErrBatchTooLarge", err)
	}
	committed, err := c.CommitGroup(group.ID)
	if err != nil {
		t.Fatalf("CommitGroup failed: %v", err)
	}
	if committed.Records != 2 || committed.State != impl.GroupDurable {
		t.Fatalf("group = %+v, want two durable records", committed)
	}
	if stats := c.Stats(); stats.Durable != 2 {
		t.Fatalf("stats = %+v, want two durable records", stats)
	}
}

func TestSnapshotRestoresDurableSeq(t *testing.T) {
	c := impl.NewGroupCommitter(testCommitConfig())
	mustAppend(t, c, "one")
	mustAppend(t, c, "two")
	group := mustBeginGroup(t, c)
	if _, err := c.AddToGroup(group.ID, "three"); err != nil {
		t.Fatalf("AddToGroup failed: %v", err)
	}
	if _, err := c.AddToGroup(group.ID, "four"); err != nil {
		t.Fatalf("AddToGroup failed: %v", err)
	}
	if _, err := c.CommitGroup(group.ID); err != nil {
		t.Fatalf("CommitGroup failed: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewGroupCommitter(testCommitConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.DurableSeq(); got != 4 {
		t.Fatalf("restored DurableSeq = %d, want 4", got)
	}
	if rec, ok := restored.RecordAt(1); !ok || rec.Payload != "one" {
		t.Fatalf("restored record at 1 = %+v/%v, want one", rec, ok)
	}
	stored, ok := restored.Group(group.ID)
	if !ok || stored.Records != 2 || stored.State != impl.GroupDurable {
		t.Fatalf("restored group = %+v/%v, want the durable group", stored, ok)
	}
	if _, err := restored.Append("five"); err != nil {
		t.Fatalf("Append after restore failed: %v", err)
	}
	if got := restored.AppendSeq(); got != 5 {
		t.Fatalf("restored AppendSeq = %d, want 5", got)
	}
	if stats := restored.Stats(); stats.Records != 5 {
		t.Fatalf("stats = %+v, want five records", stats)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	c := impl.NewGroupCommitter(testCommitConfig())
	mustAppend(t, c, "one")
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := c.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := c.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := c.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if got := c.AppendSeq(); got != 1 {
		t.Fatalf("AppendSeq after rejected restore = %d, want the untouched 1", got)
	}
	if stats := c.Stats(); stats.Records != 1 || stats.Pending != 1 {
		t.Fatalf("stats = %+v, want the untouched record", stats)
	}
}

func TestConcurrentGroupsOnDifferentIDsAreRecorded(t *testing.T) {
	cfg := testCommitConfig()
	cfg.MaxPending = 32
	c := impl.NewGroupCommitter(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			group, err := c.BeginGroup()
			if err != nil {
				errs[i] = err
				return
			}
			if _, err := c.AddToGroup(group.ID, fmt.Sprintf("payload-%d", i)); err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = c.CommitGroup(group.ID)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent group %d failed: %v", i, err)
		}
	}
	if stats := c.Stats(); stats.Groups != workers || stats.Durable != workers || stats.Commits != workers {
		t.Fatalf("stats = %+v, want %d durable groups", stats, workers)
	}
	if got := c.DurableSeq(); got != workers {
		t.Fatalf("DurableSeq = %d, want %d", got, workers)
	}
}
