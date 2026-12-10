package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-multipath-failover"
)

func testIoConfig() impl.IoConfig {
	return impl.IoConfig{
		MaxIo:        8,
		ReplayBudget: 4,
		EvictBudget:  2,
	}
}

func newVolume(t *testing.T, paths int, cfg impl.IoConfig) *impl.MultipathIo {
	t.Helper()
	volume := impl.NewMultipathIo(paths, cfg)
	if volume == nil {
		t.Fatal("NewMultipathIo returned nil")
	}
	return volume
}

func mustSubmit(t *testing.T, volume *impl.MultipathIo, io string, path int) impl.IoReceipt {
	t.Helper()
	receipt, err := volume.Submit(io, path)
	if err != nil {
		t.Fatalf("Submit(%s, %d): %v", io, path, err)
	}
	return receipt
}

func mustComplete(t *testing.T, volume *impl.MultipathIo, io string, path int) impl.IoReceipt {
	t.Helper()
	receipt, err := volume.Complete(io, path)
	if err != nil {
		t.Fatalf("Complete(%s, %d): %v", io, path, err)
	}
	return receipt
}

func mustBeginReplay(t *testing.T, volume *impl.MultipathIo, io string, path int) impl.ReplayTicket {
	t.Helper()
	ticket, err := volume.BeginReplay(io, path)
	if err != nil {
		t.Fatalf("BeginReplay(%s, %d): %v", io, path, err)
	}
	return ticket
}

func mustCommitReplay(t *testing.T, volume *impl.MultipathIo, ticket impl.ReplayTicket) impl.IoReceipt {
	t.Helper()
	receipt, err := volume.CommitReplay(ticket)
	if err != nil {
		t.Fatalf("CommitReplay(%s): %v", ticket.Io, err)
	}
	return receipt
}

func TestNewVolumeStartsEmpty(t *testing.T) {
	cfg := testIoConfig()
	volume := newVolume(t, 3, cfg)
	if got := volume.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := volume.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh volume", got)
	}
	if got := volume.PathCount(); got != 3 {
		t.Fatalf("PathCount() = %d, want 3", got)
	}
	states := volume.PathStates()
	if len(states) != 3 {
		t.Fatalf("PathStates() = %+v, want three paths", states)
	}
	for _, state := range states {
		if state.State != impl.PathActive || state.Epoch != 1 || state.InFlight != 0 || state.Completed != 0 || state.Generation != 1 {
			t.Fatalf("path %d = %+v, want an empty active path", state.Path, state)
		}
	}
	if _, ok := volume.PathState(9); ok {
		t.Fatal("PathState reported a path that was never created")
	}
	if got := volume.PathView(); len(got) != 3 {
		t.Fatalf("PathView() = %+v, want three paths", got)
	}
	if _, ok := volume.IoState("io-1"); ok {
		t.Fatal("IoState reported an io that was never submitted")
	}
	if _, ok := volume.CompleteCount("io-1"); ok {
		t.Fatal("CompleteCount reported an io that was never submitted")
	}
	if got := volume.Outstanding(); got != 0 {
		t.Fatalf("Outstanding() = %d, want 0", got)
	}
	if got := volume.ReplayPending(); got != 0 {
		t.Fatalf("ReplayPending() = %d, want 0", got)
	}
	if got := volume.FailedPaths(); len(got) != 0 {
		t.Fatalf("FailedPaths() = %+v, want none", got)
	}
	stats := volume.Stats()
	if stats.Outstanding != 0 || stats.Paths != 3 || stats.Failed != 0 || stats.Records != 0 || stats.Submits != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty volume at generation 1", stats)
	}
	audit, err := volume.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Outstanding != 0 || audit.Completed != 0 || audit.Paths != 3 || audit.Failed != 0 || audit.Replays != 0 {
		t.Fatalf("Audit() = %+v, want a consistent empty volume", audit)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testIoConfig()
	volume := newVolume(t, 3, cfg)
	wider := impl.IoConfig{MaxIo: 16, ReplayBudget: 6, EvictBudget: 4}
	if err := volume.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := volume.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := volume.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := volume.PathCount(); got != 3 {
		t.Fatalf("PathCount() = %d, want the three existing paths", got)
	}
	for _, state := range volume.PathStates() {
		if state.State != impl.PathActive || state.Epoch != 1 {
			t.Fatalf("path %d after configuration = %+v, want an active path at epoch 1", state.Path, state)
		}
	}
	mustSubmit(t, volume, "io-1", 1)
	if got := volume.Outstanding(); got != 1 {
		t.Fatalf("Outstanding() = %d, want 1", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testIoConfig()
	volume := newVolume(t, 3, cfg)
	cases := []struct {
		name string
		cfg  impl.IoConfig
	}{
		{"zero io", impl.IoConfig{MaxIo: 0, ReplayBudget: 4, EvictBudget: 2}},
		{"zero replay", impl.IoConfig{MaxIo: 8, ReplayBudget: 0, EvictBudget: 2}},
		{"zero evict", impl.IoConfig{MaxIo: 8, ReplayBudget: 4, EvictBudget: 0}},
		{"negative evict", impl.IoConfig{MaxIo: 8, ReplayBudget: 4, EvictBudget: -2}},
	}
	for _, testCase := range cases {
		if err := volume.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	mustSubmit(t, volume, "io-1", 1)
	mustSubmit(t, volume, "io-2", 2)
	if err := volume.Configure(impl.IoConfig{MaxIo: 1, ReplayBudget: 4, EvictBudget: 2}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the outstanding io records = %v, want ErrInvalidArgument", err)
	}
	mustBeginReplay(t, volume, "io-1", 3)
	mustBeginReplay(t, volume, "io-2", 3)
	if err := volume.Configure(impl.IoConfig{MaxIo: 8, ReplayBudget: 1, EvictBudget: 2}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the pending replay tickets = %v, want ErrInvalidArgument", err)
	}
	if got := volume.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := volume.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	valid := impl.IoConfig{MaxIo: 10, ReplayBudget: 5, EvictBudget: 3}
	if err := volume.Configure(valid); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := volume.Config(); got != valid {
		t.Fatalf("Config() = %+v, want %+v", got, valid)
	}
	if got := volume.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestSubmitAndComplete(t *testing.T) {
	volume := newVolume(t, 3, testIoConfig())
	submitted := mustSubmit(t, volume, "io-1", 1)
	if submitted.Io != "io-1" || submitted.Path != 1 || submitted.State != impl.IoPending || submitted.Completions != 0 || submitted.Generation != 1 {
		t.Fatalf("Submit = %+v, want a pending io on path 1", submitted)
	}
	state, ok := volume.IoState("io-1")
	if !ok || state.State != impl.IoPending || state.Path != 1 || state.Completions != 0 {
		t.Fatalf("IoState(io-1) = %+v/%v, want a pending io", state, ok)
	}
	if got := volume.Outstanding(); got != 1 {
		t.Fatalf("Outstanding() = %d, want 1", got)
	}
	path, ok := volume.PathState(1)
	if !ok || path.InFlight != 1 || path.Completed != 0 {
		t.Fatalf("PathState(1) = %+v/%v, want one io in flight", path, ok)
	}
	completed := mustComplete(t, volume, "io-1", 1)
	if completed.State != impl.IoComplete || completed.Completions != 1 || completed.Path != 1 {
		t.Fatalf("Complete = %+v, want one completion on path 1", completed)
	}
	if got, ok := volume.CompleteCount("io-1"); !ok || got != 1 {
		t.Fatalf("CompleteCount(io-1) = %d/%v, want 1", got, ok)
	}
	if got := volume.Outstanding(); got != 0 {
		t.Fatalf("Outstanding() after the completion = %d, want 0", got)
	}
	path, ok = volume.PathState(1)
	if !ok || path.InFlight != 0 || path.Completed != 1 {
		t.Fatalf("PathState(1) = %+v/%v, want one completion and nothing in flight", path, ok)
	}
	stats := volume.Stats()
	if stats.Outstanding != 0 || stats.Records != 1 || stats.Submits != 1 || stats.Completes != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one submitted and one completed io", stats)
	}
}

func TestReplayMovesPendingIo(t *testing.T) {
	volume := newVolume(t, 3, testIoConfig())
	mustSubmit(t, volume, "io-2", 1)
	if err := volume.Fail(1); err != nil {
		t.Fatalf("Fail(1): %v", err)
	}
	if got := volume.FailedPaths(); len(got) != 1 || got[0] != 1 {
		t.Fatalf("FailedPaths() = %+v, want path 1", got)
	}
	state, ok := volume.PathState(1)
	if !ok || state.State != impl.PathFailed || state.InFlight != 1 {
		t.Fatalf("PathState(1) after the failure = %+v/%v, want a failed path with one io in flight", state, ok)
	}
	receipt, err := volume.Replay("io-2", 2)
	if err != nil {
		t.Fatalf("Replay(io-2, 2): %v", err)
	}
	if receipt.Path != 2 || receipt.State != impl.IoComplete || receipt.Completions != 1 {
		t.Fatalf("Replay = %+v, want one completion on path 2", receipt)
	}
	if got, ok := volume.CompleteCount("io-2"); !ok || got != 1 {
		t.Fatalf("CompleteCount(io-2) = %d/%v, want 1", got, ok)
	}
	path, ok := volume.PathState(2)
	if !ok || path.Completed != 1 || path.InFlight != 0 {
		t.Fatalf("PathState(2) = %+v/%v, want one completion", path, ok)
	}
	stats := volume.Stats()
	if stats.Replays != 1 || stats.Completes != 0 || stats.Outstanding != 0 || stats.Failed != 1 {
		t.Fatalf("Stats() = %+v, want one replayed io and one failed path", stats)
	}
}

func TestBeginAndCommitReplay(t *testing.T) {
	volume := newVolume(t, 3, testIoConfig())
	mustSubmit(t, volume, "io-3", 1)
	if err := volume.Fail(1); err != nil {
		t.Fatalf("Fail(1): %v", err)
	}
	ticket := mustBeginReplay(t, volume, "io-3", 2)
	if ticket.Io != "io-3" || ticket.Path != 2 || ticket.Epoch != 1 || ticket.Generation != 1 {
		t.Fatalf("BeginReplay = %+v, want path 2 at epoch 1", ticket)
	}
	if got := volume.ReplayPending(); got != 1 {
		t.Fatalf("ReplayPending() = %d, want 1", got)
	}
	state, ok := volume.IoState("io-3")
	if !ok || state.State != impl.IoReplaying || state.Path != 2 || state.Completions != 0 {
		t.Fatalf("IoState(io-3) = %+v/%v, want a replaying io", state, ok)
	}
	path, ok := volume.PathState(2)
	if !ok || path.InFlight != 1 {
		t.Fatalf("PathState(2) = %+v/%v, want one io in flight", path, ok)
	}
	receipt := mustCommitReplay(t, volume, ticket)
	if receipt.State != impl.IoComplete || receipt.Path != 2 || receipt.Completions != 1 {
		t.Fatalf("CommitReplay = %+v, want one completion on path 2", receipt)
	}
	if got := volume.ReplayPending(); got != 0 {
		t.Fatalf("ReplayPending() after the commit = %d, want 0", got)
	}
	if got, ok := volume.CompleteCount("io-3"); !ok || got != 1 {
		t.Fatalf("CompleteCount(io-3) = %d/%v, want 1", got, ok)
	}
	stats := volume.Stats()
	if stats.Commits != 1 || stats.Replays != 0 || stats.Outstanding != 0 || stats.Submits != 1 {
		t.Fatalf("Stats() = %+v, want one committed replay", stats)
	}
}

func TestEvictRemovesCompletedRecords(t *testing.T) {
	volume := newVolume(t, 3, impl.IoConfig{MaxIo: 8, ReplayBudget: 4, EvictBudget: 1})
	mustSubmit(t, volume, "io-1", 1)
	mustSubmit(t, volume, "io-2", 2)
	mustSubmit(t, volume, "io-3", 3)
	mustComplete(t, volume, "io-1", 1)
	mustComplete(t, volume, "io-2", 2)
	first, err := volume.Evict()
	if err != nil {
		t.Fatalf("first Evict: %v", err)
	}
	if first.Removed != 1 || first.Remaining != 2 || first.Generation != 2 {
		t.Fatalf("first Evict = %+v, want one record removed at generation 2", first)
	}
	if _, ok := volume.IoState("io-1"); ok {
		t.Fatal("IoState reported an evicted record")
	}
	second, err := volume.Evict()
	if err != nil {
		t.Fatalf("second Evict: %v", err)
	}
	if second.Removed != 1 || second.Remaining != 1 {
		t.Fatalf("second Evict = %+v, want the second record removed", second)
	}
	third, err := volume.Evict()
	if err != nil {
		t.Fatalf("third Evict: %v", err)
	}
	if third.Removed != 0 || third.Remaining != 1 {
		t.Fatalf("third Evict = %+v, want nothing removed", third)
	}
	if state, ok := volume.IoState("io-3"); !ok || state.State != impl.IoPending {
		t.Fatalf("IoState(io-3) = %+v/%v, want the pending record preserved", state, ok)
	}
	fourth := mustSubmit(t, volume, "io-4", 1)
	if fourth.State != impl.IoPending {
		t.Fatalf("Submit after evicting = %+v, want a pending io", fourth)
	}
	if got := volume.Outstanding(); got != 2 {
		t.Fatalf("Outstanding() = %d, want two pending records", got)
	}
	stats := volume.Stats()
	if stats.Evicted != 2 || stats.Records != 2 {
		t.Fatalf("Stats() = %+v, want two evicted records", stats)
	}
}

func TestSubmitRejectsInvalidInput(t *testing.T) {
	volume := newVolume(t, 3, testIoConfig())
	if _, err := volume.Submit("", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Submit with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := volume.Submit("io-1", 9); !errors.Is(err, impl.ErrPathMissing) {
		t.Fatalf("Submit on an unknown path = %v, want ErrPathMissing", err)
	}
	mustSubmit(t, volume, "io-1", 1)
	if _, err := volume.Submit("io-1", 2); !errors.Is(err, impl.ErrIoExists) {
		t.Fatalf("duplicate Submit = %v, want ErrIoExists", err)
	}
	if err := volume.Fail(1); err != nil {
		t.Fatalf("Fail(1): %v", err)
	}
	if _, err := volume.Submit("io-2", 1); !errors.Is(err, impl.ErrPathFailed) {
		t.Fatalf("Submit on a failed path = %v, want ErrPathFailed", err)
	}
	stats := volume.Stats()
	if stats.Submits != 1 || stats.Rejected != 4 || stats.Outstanding != 1 {
		t.Fatalf("Stats() = %+v, want one accepted and four rejected submits", stats)
	}
}

func TestCompleteRejectsUnknownAndDuplicate(t *testing.T) {
	volume := newVolume(t, 3, testIoConfig())
	mustSubmit(t, volume, "io-1", 1)
	if _, err := volume.Complete("", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Complete with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := volume.Complete("missing", 1); !errors.Is(err, impl.ErrIoMissing) {
		t.Fatalf("Complete on an unknown io = %v, want ErrIoMissing", err)
	}
	if _, err := volume.Complete("io-1", 9); !errors.Is(err, impl.ErrPathMissing) {
		t.Fatalf("Complete on an unknown path = %v, want ErrPathMissing", err)
	}
	mustComplete(t, volume, "io-1", 1)
	if _, err := volume.Complete("io-1", 1); !errors.Is(err, impl.ErrIoComplete) {
		t.Fatalf("repeated Complete = %v, want ErrIoComplete", err)
	}
	stats := volume.Stats()
	if stats.Completes != 1 || stats.Rejected != 4 || stats.Outstanding != 0 {
		t.Fatalf("Stats() = %+v, want one completion and four rejections", stats)
	}
}

func TestReplayRejectsInvalidInput(t *testing.T) {
	volume := newVolume(t, 3, testIoConfig())
	mustSubmit(t, volume, "io-1", 1)
	if err := volume.Fail(1); err != nil {
		t.Fatalf("Fail(1): %v", err)
	}
	if _, err := volume.Replay("", 2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Replay with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := volume.Replay("missing", 2); !errors.Is(err, impl.ErrIoMissing) {
		t.Fatalf("Replay on an unknown io = %v, want ErrIoMissing", err)
	}
	if _, err := volume.Replay("io-1", 9); !errors.Is(err, impl.ErrPathMissing) {
		t.Fatalf("Replay on an unknown path = %v, want ErrPathMissing", err)
	}
	if _, err := volume.Replay("io-1", 1); !errors.Is(err, impl.ErrPathFailed) {
		t.Fatalf("Replay on a failed path = %v, want ErrPathFailed", err)
	}
	if _, err := volume.BeginReplay("io-1", 9); !errors.Is(err, impl.ErrPathMissing) {
		t.Fatalf("BeginReplay on an unknown path = %v, want ErrPathMissing", err)
	}
	ticket := mustBeginReplay(t, volume, "io-1", 2)
	if _, err := volume.BeginReplay("io-1", 2); !errors.Is(err, impl.ErrReplayActive) {
		t.Fatalf("duplicate BeginReplay = %v, want ErrReplayActive", err)
	}
	if _, err := volume.CommitReplay(impl.ReplayTicket{}); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("CommitReplay with an empty ticket = %v, want ErrTicketMissing", err)
	}
	if err := volume.AbortReplay(ticket); err != nil {
		t.Fatalf("AbortReplay: %v", err)
	}
	if got := volume.ReplayPending(); got != 0 {
		t.Fatalf("ReplayPending() after the abort = %d, want 0", got)
	}
	if state, ok := volume.IoState("io-1"); !ok || state.State != impl.IoPending {
		t.Fatalf("IoState(io-1) after the abort = %+v/%v, want pending", state, ok)
	}
	stats := volume.Stats()
	if stats.Rejected != 7 || stats.Commits != 0 || stats.Replays != 0 {
		t.Fatalf("Stats() = %+v, want seven rejections", stats)
	}
}

func TestIoCapacityEnforced(t *testing.T) {
	volume := newVolume(t, 3, impl.IoConfig{MaxIo: 3, ReplayBudget: 4, EvictBudget: 2})
	mustSubmit(t, volume, "io-1", 1)
	mustSubmit(t, volume, "io-2", 2)
	mustSubmit(t, volume, "io-3", 3)
	if _, err := volume.Submit("io-4", 1); !errors.Is(err, impl.ErrIoCapacity) {
		t.Fatalf("Submit beyond the io ceiling = %v, want ErrIoCapacity", err)
	}
	if got := volume.Outstanding(); got != 3 {
		t.Fatalf("Outstanding() = %d, want 3", got)
	}
	mustComplete(t, volume, "io-1", 1)
	mustSubmit(t, volume, "io-4", 1)
	if got := volume.Outstanding(); got != 3 {
		t.Fatalf("Outstanding() after reusing the slot = %d, want 3", got)
	}
	stats := volume.Stats()
	if stats.Submits != 4 || stats.Completes != 1 || stats.Rejected != 1 || stats.Records != 4 {
		t.Fatalf("Stats() = %+v, want four records after reusing a slot", stats)
	}
}

func TestReplayBudgetEnforced(t *testing.T) {
	volume := newVolume(t, 3, impl.IoConfig{MaxIo: 8, ReplayBudget: 2, EvictBudget: 2})
	mustSubmit(t, volume, "io-1", 1)
	mustSubmit(t, volume, "io-2", 2)
	mustSubmit(t, volume, "io-3", 3)
	first := mustBeginReplay(t, volume, "io-1", 2)
	second := mustBeginReplay(t, volume, "io-2", 3)
	if _, err := volume.BeginReplay("io-3", 1); !errors.Is(err, impl.ErrReplayLimit) {
		t.Fatalf("BeginReplay beyond the budget = %v, want ErrReplayLimit", err)
	}
	if err := volume.AbortReplay(first); err != nil {
		t.Fatalf("AbortReplay: %v", err)
	}
	third := mustBeginReplay(t, volume, "io-3", 1)
	if got := volume.ReplayPending(); got != 2 {
		t.Fatalf("ReplayPending() = %d, want 2", got)
	}
	if err := volume.AbortReplay(second); err != nil {
		t.Fatalf("AbortReplay: %v", err)
	}
	receipt := mustCommitReplay(t, volume, third)
	if receipt.State != impl.IoComplete || receipt.Completions != 1 {
		t.Fatalf("CommitReplay = %+v, want one completion", receipt)
	}
	if got := volume.ReplayPending(); got != 0 {
		t.Fatalf("ReplayPending() after the commit = %d, want 0", got)
	}
	stats := volume.Stats()
	if stats.Commits != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one commit and one rejection", stats)
	}
}

func TestSnapshotRoundTripKeepsIo(t *testing.T) {
	cfg := testIoConfig()
	volume := newVolume(t, 3, cfg)
	mustSubmit(t, volume, "io-1", 1)
	mustComplete(t, volume, "io-1", 1)
	mustSubmit(t, volume, "io-2", 1)
	if err := volume.Fail(1); err != nil {
		t.Fatalf("Fail(1): %v", err)
	}
	data, err := volume.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewMultipathIo(1, impl.IoConfig{MaxIo: 1, ReplayBudget: 1, EvictBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.PathCount(); got != 3 {
		t.Fatalf("PathCount() after restore = %d, want 3", got)
	}
	failed, ok := fresh.PathState(1)
	if !ok || failed.State != impl.PathFailed || failed.Completed != 1 {
		t.Fatalf("PathState(1) after restore = %+v/%v, want a failed path with one completion", failed, ok)
	}
	active, ok := fresh.PathState(2)
	if !ok || active.State != impl.PathActive || active.Epoch != 1 {
		t.Fatalf("PathState(2) after restore = %+v/%v, want an active path", active, ok)
	}
	first, ok := fresh.IoState("io-1")
	if !ok || first.State != impl.IoComplete || first.Completions != 1 {
		t.Fatalf("IoState(io-1) after restore = %+v/%v", first, ok)
	}
	second, ok := fresh.IoState("io-2")
	if !ok || second.State != impl.IoPending || second.Path != 1 || second.Completions != 0 {
		t.Fatalf("IoState(io-2) after restore = %+v/%v, want a pending io", second, ok)
	}
	if got := fresh.Outstanding(); got != 1 {
		t.Fatalf("Outstanding() after restore = %d, want 1", got)
	}
	if got := fresh.FailedPaths(); len(got) != 1 || got[0] != 1 {
		t.Fatalf("FailedPaths() after restore = %+v, want path 1", got)
	}
	stats := fresh.Stats()
	if stats.Submits != 2 || stats.Completes != 1 || stats.Outstanding != 1 {
		t.Fatalf("Stats() after restore = %+v", stats)
	}
	third := mustSubmit(t, fresh, "io-3", 2)
	if third.State != impl.IoPending {
		t.Fatalf("Submit after restore = %+v, want a pending io", third)
	}
	replayed, err := fresh.Replay("io-2", 2)
	if err != nil {
		t.Fatalf("Replay after restore: %v", err)
	}
	if replayed.State != impl.IoComplete || replayed.Completions != 1 {
		t.Fatalf("Replay after restore = %+v, want one completion", replayed)
	}
	if got, ok := fresh.CompleteCount("io-2"); !ok || got != 1 {
		t.Fatalf("CompleteCount(io-2) = %d/%v, want 1", got, ok)
	}
}

func TestRestoreRejectsBadPayload(t *testing.T) {
	volume := newVolume(t, 3, testIoConfig())
	mustSubmit(t, volume, "io-1", 1)
	mustComplete(t, volume, "io-1", 1)
	mustSubmit(t, volume, "io-2", 2)
	if err := volume.Fail(2); err != nil {
		t.Fatalf("Fail(2): %v", err)
	}
	good, err := volume.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-multipath-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := volume.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		first, ok := volume.IoState("io-1")
		if !ok || first.Completions != 1 || first.State != impl.IoComplete {
			t.Fatalf("IoState(io-1) after rejected payload %d = %+v/%v", i, first, ok)
		}
		second, ok := volume.IoState("io-2")
		if !ok || second.State != impl.IoPending || second.Path != 2 {
			t.Fatalf("IoState(io-2) after rejected payload %d = %+v/%v, want the live record", i, second, ok)
		}
		if got := volume.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", i, got)
		}
		if got := volume.FailedPaths(); len(got) != 1 || got[0] != 2 {
			t.Fatalf("FailedPaths() after rejected payload %d = %+v, want path 2", i, got)
		}
	}
	mustComplete(t, volume, "io-2", 2)
	if got, ok := volume.CompleteCount("io-2"); !ok || got != 1 {
		t.Fatalf("CompleteCount(io-2) = %d/%v, want 1", got, ok)
	}
	stats := volume.Stats()
	if stats.Submits != 2 || stats.Completes != 2 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live ledger", stats)
	}
}

func TestParallelSubmitsDistinctIo(t *testing.T) {
	volume := newVolume(t, 3, impl.IoConfig{MaxIo: 16, ReplayBudget: 4, EvictBudget: 2})
	const workers = 8
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			io := fmt.Sprintf("io-%d", index)
			path := index%3 + 1
			if _, err := volume.Submit(io, path); err != nil {
				failures <- fmt.Errorf("Submit(%s, %d): %w", io, path, err)
				return
			}
			if _, err := volume.Complete(io, path); err != nil {
				failures <- fmt.Errorf("Complete(%s, %d): %w", io, path, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel io: %v", err)
	}
	if got := volume.Outstanding(); got != 0 {
		t.Fatalf("Outstanding() = %d, want 0", got)
	}
	for i := 0; i < workers; i++ {
		io := fmt.Sprintf("io-%d", i)
		count, ok := volume.CompleteCount(io)
		if !ok || count != 1 {
			t.Fatalf("CompleteCount(%s) = %d/%v, want 1", io, count, ok)
		}
	}
	stats := volume.Stats()
	if stats.Submits != workers || stats.Completes != workers || stats.Rejected != 0 || stats.Records != workers {
		t.Fatalf("Stats() = %+v, want %d completed io records", stats, workers)
	}
	total := int64(0)
	for _, state := range volume.PathStates() {
		total += state.Completed
	}
	if total != workers {
		t.Fatalf("path completion total = %d, want %d", total, workers)
	}
}
