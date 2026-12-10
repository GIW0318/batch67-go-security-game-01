package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-replica-count-shrink"
)

func testReplicaConfig() impl.ReplicaSetConfig {
	return impl.ReplicaSetConfig{
		Replicas:   3,
		MaxKeys:    8,
		SealBudget: 4,
	}
}

func newReplicaSet(t *testing.T, cfg impl.ReplicaSetConfig) *impl.ReplicaSetLedger {
	t.Helper()
	ledger := impl.NewReplicaSetLedger(cfg)
	if ledger == nil {
		t.Fatal("NewReplicaSetLedger returned nil")
	}
	return ledger
}

func mustWrite(t *testing.T, ledger *impl.ReplicaSetLedger, key, value string) impl.WriteReceipt {
	t.Helper()
	receipt, err := ledger.Write(key, value)
	if err != nil {
		t.Fatalf("Write(%s, %s): %v", key, value, err)
	}
	return receipt
}

func mustWriteThrough(t *testing.T, ledger *impl.ReplicaSetLedger, replica int, key, value string) impl.WriteReceipt {
	t.Helper()
	receipt, err := ledger.WriteThrough(replica, key, value, ledger.Generation())
	if err != nil {
		t.Fatalf("WriteThrough(%d, %s, %s): %v", replica, key, value, err)
	}
	return receipt
}

func mustBeginWrite(t *testing.T, ledger *impl.ReplicaSetLedger, key, value string) impl.WriteTicket {
	t.Helper()
	ticket, err := ledger.BeginWrite(key, value)
	if err != nil {
		t.Fatalf("BeginWrite(%s, %s): %v", key, value, err)
	}
	return ticket
}

func mustCommitWrite(t *testing.T, ledger *impl.ReplicaSetLedger, ticket impl.WriteTicket) impl.WriteReceipt {
	t.Helper()
	receipt, err := ledger.CommitWrite(ticket)
	if err != nil {
		t.Fatalf("CommitWrite(%s): %v", ticket.Key, err)
	}
	return receipt
}

func TestNewReplicaSetStartsEmpty(t *testing.T) {
	cfg := testReplicaConfig()
	ledger := newReplicaSet(t, cfg)
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh set", got)
	}
	if got := ledger.Replicas(); got != 3 {
		t.Fatalf("Replicas() = %d, want 3", got)
	}
	states := ledger.ReplicaStates()
	if len(states) != 3 {
		t.Fatalf("ReplicaStates() = %+v, want three replicas", states)
	}
	for _, state := range states {
		if state.State != impl.ReplicaActive || state.Entries != 0 || state.Watermark != 0 || state.Generation != 1 {
			t.Fatalf("replica %d = %+v, want an empty active replica at generation 1", state.Replica, state)
		}
	}
	if _, ok := ledger.ReplicaState(9); ok {
		t.Fatal("ReplicaState reported a replica that was never created")
	}
	if got, ok := ledger.ReplicaWatermark(1); !ok || got != 0 {
		t.Fatalf("ReplicaWatermark(1) = %d/%v, want 0", got, ok)
	}
	if got := ledger.Watermark(); got != 0 {
		t.Fatalf("Watermark() = %d, want 0", got)
	}
	if _, ok := ledger.Entry("key-a"); ok {
		t.Fatal("Entry reported a key that was never written")
	}
	if got := ledger.Keys(); len(got) != 0 {
		t.Fatalf("Keys() = %+v, want none", got)
	}
	if got := ledger.Pending(); got != 0 {
		t.Fatalf("Pending() = %d, want 0", got)
	}
	if ledger.Sealed() {
		t.Fatal("Sealed() reported a fresh set as sealed")
	}
	stats := ledger.Stats()
	if stats.Keys != 0 || stats.Replicas != 3 || stats.Active != 3 || stats.Writes != 0 || stats.Watermark != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty set at generation 1", stats)
	}
	audit, err := ledger.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Replicas != 3 || audit.Active != 3 || audit.Keys != 0 || audit.Indexed != 0 || audit.Generation != 1 {
		t.Fatalf("Audit() = %+v, want a consistent empty set", audit)
	}
}

func TestConfigureGrowsReplicaSet(t *testing.T) {
	cfg := testReplicaConfig()
	ledger := newReplicaSet(t, cfg)
	first := mustWrite(t, ledger, "alpha", "one")
	if first.Sequence != 1 || first.Copies != 3 || first.Watermark != 1 {
		t.Fatalf("Write(alpha) = %+v, want sequence 1 on three replicas", first)
	}
	grown := impl.ReplicaSetConfig{Replicas: 5, MaxKeys: 16, SealBudget: 2}
	if err := ledger.Configure(grown); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != grown {
		t.Fatalf("Config() = %+v, want %+v", got, grown)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := ledger.Replicas(); got != 5 {
		t.Fatalf("Replicas() = %d, want 5", got)
	}
	fourth, ok := ledger.ReplicaState(4)
	if !ok || fourth.State != impl.ReplicaActive || fourth.Entries != 0 {
		t.Fatalf("ReplicaState(4) = %+v/%v, want an empty active replica", fourth, ok)
	}
	if got, ok := ledger.ReplicaWatermark(4); !ok || got != 1 {
		t.Fatalf("ReplicaWatermark(4) = %d/%v, want the commit watermark 1", got, ok)
	}
	second := mustWrite(t, ledger, "beta", "two")
	if second.Sequence != 2 || second.Copies != 5 || second.Watermark != 2 {
		t.Fatalf("Write(beta) = %+v, want sequence 2 on five replicas", second)
	}
	stored, ok := ledger.Entry("alpha")
	if !ok || stored.Value != "one" || stored.Sequence != 1 {
		t.Fatalf("Entry(alpha) after growing = %+v/%v, want the original value", stored, ok)
	}
	stats := ledger.Stats()
	if stats.Keys != 2 || stats.Writes != 2 || stats.Replicas != 5 || stats.Active != 5 || stats.Watermark != 2 || stats.Generation != 2 {
		t.Fatalf("Stats() after growing = %+v", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testReplicaConfig()
	ledger := newReplicaSet(t, cfg)
	cases := []struct {
		name string
		cfg  impl.ReplicaSetConfig
	}{
		{"zero replicas", impl.ReplicaSetConfig{Replicas: 0, MaxKeys: 8, SealBudget: 4}},
		{"zero keys", impl.ReplicaSetConfig{Replicas: 3, MaxKeys: 0, SealBudget: 4}},
		{"zero seal budget", impl.ReplicaSetConfig{Replicas: 3, MaxKeys: 8, SealBudget: 0}},
		{"negative replicas", impl.ReplicaSetConfig{Replicas: -1, MaxKeys: 8, SealBudget: 4}},
	}
	for _, testCase := range cases {
		if err := ledger.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	mustWrite(t, ledger, "key-1", "value-1")
	mustWrite(t, ledger, "key-2", "value-2")
	mustWrite(t, ledger, "key-3", "value-3")
	if err := ledger.Configure(impl.ReplicaSetConfig{Replicas: 3, MaxKeys: 2, SealBudget: 4}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the stored keys = %v, want ErrInvalidArgument", err)
	}
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	valid := impl.ReplicaSetConfig{Replicas: 4, MaxKeys: 9, SealBudget: 5}
	if err := ledger.Configure(valid); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != valid {
		t.Fatalf("Config() = %+v, want %+v", got, valid)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestWriteReplicatesToEveryReplica(t *testing.T) {
	ledger := newReplicaSet(t, testReplicaConfig())
	first := mustWrite(t, ledger, "alpha", "one")
	if first.Key != "alpha" || first.Sequence != 1 || first.Copies != 3 || first.Watermark != 1 || first.Generation != 1 {
		t.Fatalf("Write(alpha) = %+v, want sequence 1 on three replicas at watermark 1", first)
	}
	stored, ok := ledger.Entry("alpha")
	if !ok || stored.Value != "one" || stored.Sequence != 1 || stored.Copies != 3 || stored.Generation != 1 {
		t.Fatalf("Entry(alpha) = %+v/%v, want one copy on each replica", stored, ok)
	}
	for id := 1; id <= 3; id++ {
		state, ok := ledger.ReplicaState(id)
		if !ok || state.Entries != 1 || state.Watermark != 1 || state.State != impl.ReplicaActive {
			t.Fatalf("ReplicaState(%d) = %+v/%v, want one copy at watermark 1", id, state, ok)
		}
	}
	if got := ledger.Watermark(); got != 1 {
		t.Fatalf("Watermark() = %d, want 1", got)
	}
	second := mustWrite(t, ledger, "alpha", "two")
	if second.Sequence != 2 || second.Copies != 3 || second.Watermark != 2 {
		t.Fatalf("overwrite = %+v, want sequence 2 on three replicas", second)
	}
	stored, ok = ledger.Entry("alpha")
	if !ok || stored.Value != "two" || stored.Sequence != 2 {
		t.Fatalf("Entry(alpha) after overwrite = %+v/%v, want sequence 2", stored, ok)
	}
	if got := ledger.Keys(); len(got) != 1 || got[0] != "alpha" {
		t.Fatalf("Keys() = %+v, want alpha only", got)
	}
	stats := ledger.Stats()
	if stats.Keys != 1 || stats.Writes != 2 || stats.Rejected != 0 || stats.Watermark != 2 {
		t.Fatalf("Stats() = %+v, want one key and two writes", stats)
	}
}

func TestWriteThroughTargetsOneReplica(t *testing.T) {
	ledger := newReplicaSet(t, testReplicaConfig())
	receipt := mustWriteThrough(t, ledger, 2, "kx", "vx")
	if receipt.Key != "kx" || receipt.Sequence != 1 || receipt.Copies != 1 || receipt.Watermark != 0 || receipt.Generation != 1 {
		t.Fatalf("WriteThrough(2, kx) = %+v, want one copy at watermark 0", receipt)
	}
	stored, ok := ledger.Entry("kx")
	if !ok || stored.Value != "vx" || stored.Sequence != 1 || stored.Copies != 1 {
		t.Fatalf("Entry(kx) = %+v/%v, want one copy", stored, ok)
	}
	first, ok := ledger.ReplicaState(1)
	if !ok || first.Entries != 0 || first.Watermark != 0 {
		t.Fatalf("ReplicaState(1) = %+v/%v, want an empty replica", first, ok)
	}
	second, ok := ledger.ReplicaState(2)
	if !ok || second.Entries != 1 || second.Watermark != 1 {
		t.Fatalf("ReplicaState(2) = %+v/%v, want the written copy", second, ok)
	}
	if got := ledger.Watermark(); got != 0 {
		t.Fatalf("Watermark() = %d, want 0 while only one replica holds the write", got)
	}
	full := mustWrite(t, ledger, "ky", "vy")
	if full.Sequence != 2 || full.Copies != 3 || full.Watermark != 2 {
		t.Fatalf("Write(ky) = %+v, want sequence 2 on three replicas", full)
	}
	stored, ok = ledger.Entry("kx")
	if !ok || stored.Copies != 1 || stored.Sequence != 1 {
		t.Fatalf("Entry(kx) after a full write = %+v/%v, want the single replica copy", stored, ok)
	}
	if got := ledger.Keys(); len(got) != 2 || got[0] != "kx" || got[1] != "ky" {
		t.Fatalf("Keys() = %+v, want kx and ky", got)
	}
	stats := ledger.Stats()
	if stats.Keys != 2 || stats.Writes != 2 || stats.Watermark != 2 {
		t.Fatalf("Stats() = %+v, want two keys and two accepted writes", stats)
	}
}

func TestBeginAndCommitWrite(t *testing.T) {
	ledger := newReplicaSet(t, testReplicaConfig())
	ticket := mustBeginWrite(t, ledger, "kb", "vb")
	if ticket.Key != "kb" || ticket.Value != "vb" || ticket.Sequence != 1 || ticket.Generation != 1 {
		t.Fatalf("BeginWrite = %+v, want sequence 1 at generation 1", ticket)
	}
	if got := ledger.Pending(); got != 1 {
		t.Fatalf("Pending() after BeginWrite = %d, want 1", got)
	}
	if _, ok := ledger.Entry("kb"); ok {
		t.Fatal("Entry reported a reserved write before it was committed")
	}
	if got := ledger.Watermark(); got != 0 {
		t.Fatalf("Watermark() before the commit = %d, want 0", got)
	}
	receipt := mustCommitWrite(t, ledger, ticket)
	if receipt.Key != "kb" || receipt.Sequence != 1 || receipt.Copies != 3 || receipt.Watermark != 1 || receipt.Generation != 1 {
		t.Fatalf("CommitWrite = %+v, want sequence 1 on three replicas", receipt)
	}
	if got := ledger.Pending(); got != 0 {
		t.Fatalf("Pending() after the commit = %d, want 0", got)
	}
	stored, ok := ledger.Entry("kb")
	if !ok || stored.Value != "vb" || stored.Sequence != 1 || stored.Copies != 3 {
		t.Fatalf("Entry(kb) = %+v/%v, want the committed value", stored, ok)
	}
	stats := ledger.Stats()
	if stats.Keys != 1 || stats.Tickets != 1 || stats.Commits != 1 || stats.Watermark != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one committed reservation", stats)
	}
}

func TestDeleteRemovesKeyEverywhere(t *testing.T) {
	ledger := newReplicaSet(t, testReplicaConfig())
	mustWrite(t, ledger, "key-1", "value-1")
	mustWrite(t, ledger, "key-2", "value-2")
	deleted, err := ledger.Delete("key-1")
	if err != nil {
		t.Fatalf("Delete(key-1): %v", err)
	}
	if !deleted {
		t.Fatal("Delete(key-1) reported the key as absent")
	}
	if _, ok := ledger.Entry("key-1"); ok {
		t.Fatal("Entry reported a deleted key")
	}
	if got := ledger.Keys(); len(got) != 1 || got[0] != "key-2" {
		t.Fatalf("Keys() = %+v, want key-2 only", got)
	}
	for id := 1; id <= 3; id++ {
		state, ok := ledger.ReplicaState(id)
		if !ok || state.Entries != 1 {
			t.Fatalf("ReplicaState(%d) = %+v/%v, want one remaining copy", id, state, ok)
		}
	}
	again, err := ledger.Delete("key-1")
	if err != nil {
		t.Fatalf("repeated Delete(key-1): %v", err)
	}
	if again {
		t.Fatal("repeated Delete(key-1) reported a second delete")
	}
	third := mustWrite(t, ledger, "key-1", "value-3")
	if third.Sequence != 3 || third.Copies != 3 || third.Watermark != 3 {
		t.Fatalf("Write(key-1) after delete = %+v, want sequence 3", third)
	}
	stats := ledger.Stats()
	if stats.Keys != 2 || stats.Writes != 3 || stats.Deletes != 1 || stats.Watermark != 3 {
		t.Fatalf("Stats() = %+v, want two keys, three writes and one delete", stats)
	}
}

func TestWriteRejectsInvalidInput(t *testing.T) {
	ledger := newReplicaSet(t, testReplicaConfig())
	if _, err := ledger.Write("", "value"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Write with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Write("key", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Write with an empty value = %v, want ErrInvalidArgument", err)
	}
	generation := ledger.Generation()
	if _, err := ledger.WriteThrough(9, "key", "value", generation); !errors.Is(err, impl.ErrReplicaMissing) {
		t.Fatalf("WriteThrough on an unknown replica = %v, want ErrReplicaMissing", err)
	}
	if _, err := ledger.WriteThrough(1, "", "value", generation); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("WriteThrough with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Delete(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Delete with an empty key = %v, want ErrInvalidArgument", err)
	}
	if got := ledger.Keys(); len(got) != 0 {
		t.Fatalf("Keys() after rejected writes = %+v, want none", got)
	}
	if got := ledger.Watermark(); got != 0 {
		t.Fatalf("Watermark() after rejected writes = %d, want 0", got)
	}
	stats := ledger.Stats()
	if stats.Rejected != 5 || stats.Writes != 0 || stats.Keys != 0 {
		t.Fatalf("Stats() = %+v, want five rejections and no keys", stats)
	}
	accepted := mustWrite(t, ledger, "key-1", "value-1")
	if accepted.Sequence != 1 || accepted.Copies != 3 {
		t.Fatalf("Write after rejected inputs = %+v, want sequence 1", accepted)
	}
}

func TestCommitWriteRejectsUnknownTicket(t *testing.T) {
	ledger := newReplicaSet(t, testReplicaConfig())
	if _, err := ledger.CommitWrite(impl.WriteTicket{}); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("CommitWrite with an empty ticket = %v, want ErrTicketMissing", err)
	}
	if err := ledger.AbortWrite(impl.WriteTicket{}); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("AbortWrite with an empty ticket = %v, want ErrTicketMissing", err)
	}
	ticket := mustBeginWrite(t, ledger, "key-1", "value-1")
	if err := ledger.AbortWrite(ticket); err != nil {
		t.Fatalf("AbortWrite: %v", err)
	}
	if got := ledger.Pending(); got != 0 {
		t.Fatalf("Pending() after the abort = %d, want 0", got)
	}
	if err := ledger.AbortWrite(ticket); !errors.Is(err, impl.ErrTicketSpent) {
		t.Fatalf("repeated AbortWrite = %v, want ErrTicketSpent", err)
	}
	if _, err := ledger.CommitWrite(ticket); !errors.Is(err, impl.ErrTicketSpent) {
		t.Fatalf("CommitWrite after the abort = %v, want ErrTicketSpent", err)
	}
	if _, ok := ledger.Entry("key-1"); ok {
		t.Fatal("Entry reported an aborted reservation")
	}
	stats := ledger.Stats()
	if stats.Rejected != 4 || stats.Commits != 0 || stats.Keys != 0 {
		t.Fatalf("Stats() = %+v, want four rejections", stats)
	}
}

func TestSealRejectsFurtherWrites(t *testing.T) {
	ledger := newReplicaSet(t, testReplicaConfig())
	mustWrite(t, ledger, "key-1", "value-1")
	report, err := ledger.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if report.Settled != 0 || report.Pending != 0 || !report.Sealed || report.Watermark != 1 || report.Generation != 1 {
		t.Fatalf("Seal() = %+v, want a sealed set at watermark 1", report)
	}
	if !ledger.Sealed() {
		t.Fatal("Sealed() reported false after a successful seal")
	}
	if _, err := ledger.Write("key-2", "value-2"); !errors.Is(err, impl.ErrSealed) {
		t.Fatalf("Write on a sealed set = %v, want ErrSealed", err)
	}
	generation := ledger.Generation()
	if _, err := ledger.WriteThrough(1, "key-2", "value-2", generation); !errors.Is(err, impl.ErrSealed) {
		t.Fatalf("WriteThrough on a sealed set = %v, want ErrSealed", err)
	}
	if _, err := ledger.BeginWrite("key-2", "value-2"); !errors.Is(err, impl.ErrSealed) {
		t.Fatalf("BeginWrite on a sealed set = %v, want ErrSealed", err)
	}
	if stored, ok := ledger.Entry("key-1"); !ok || stored.Value != "value-1" {
		t.Fatalf("Entry(key-1) on a sealed set = %+v/%v, want the stored value", stored, ok)
	}
	reopened := impl.ReplicaSetConfig{Replicas: 4, MaxKeys: 8, SealBudget: 4}
	if err := ledger.Configure(reopened); err != nil {
		t.Fatalf("Configure after sealing: %v", err)
	}
	if ledger.Sealed() {
		t.Fatal("Sealed() reported true after a configuration reopened the set")
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reopening", got)
	}
	second := mustWrite(t, ledger, "key-2", "value-2")
	if second.Sequence != 2 || second.Copies != 4 {
		t.Fatalf("Write after reopening = %+v, want sequence 2 on four replicas", second)
	}
}

func TestKeyCapacityEnforced(t *testing.T) {
	cfg := impl.ReplicaSetConfig{Replicas: 3, MaxKeys: 3, SealBudget: 4}
	ledger := newReplicaSet(t, cfg)
	mustWrite(t, ledger, "key-1", "value-1")
	mustWrite(t, ledger, "key-2", "value-2")
	mustWrite(t, ledger, "key-3", "value-3")
	if _, err := ledger.Write("key-4", "value-4"); !errors.Is(err, impl.ErrCapacity) {
		t.Fatalf("Write beyond the key ceiling = %v, want ErrCapacity", err)
	}
	overwrite := mustWrite(t, ledger, "key-1", "value-1b")
	if overwrite.Sequence != 4 {
		t.Fatalf("overwrite at the ceiling = %+v, want sequence 4", overwrite)
	}
	deleted, err := ledger.Delete("key-2")
	if err != nil || !deleted {
		t.Fatalf("Delete(key-2) = %v/%v, want true", deleted, err)
	}
	fourth := mustWrite(t, ledger, "key-4", "value-4")
	if fourth.Sequence != 5 || fourth.Copies != 3 {
		t.Fatalf("Write after a delete = %+v, want sequence 5", fourth)
	}
	stats := ledger.Stats()
	if stats.Keys != 3 || stats.Writes != 5 || stats.Deletes != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want three keys and one rejection", stats)
	}
}

func TestSealSettlesPendingWithinBudget(t *testing.T) {
	cfg := impl.ReplicaSetConfig{Replicas: 3, MaxKeys: 8, SealBudget: 2}
	ledger := newReplicaSet(t, cfg)
	tickets := make([]impl.WriteTicket, 0, 4)
	for i := 0; i < 4; i++ {
		tickets = append(tickets, mustBeginWrite(t, ledger, fmt.Sprintf("key-%d", i), fmt.Sprintf("value-%d", i)))
	}
	if got := ledger.Pending(); got != 4 {
		t.Fatalf("Pending() = %d, want 4", got)
	}
	first, err := ledger.Seal()
	if err != nil {
		t.Fatalf("first Seal: %v", err)
	}
	if first.Settled != 2 || first.Pending != 2 || first.Sealed || first.Generation != 1 {
		t.Fatalf("first Seal = %+v, want two settled and two pending", first)
	}
	if err := ledger.AbortWrite(tickets[0]); !errors.Is(err, impl.ErrTicketSpent) {
		t.Fatalf("AbortWrite on a settled ticket = %v, want ErrTicketSpent", err)
	}
	second, err := ledger.Seal()
	if err != nil {
		t.Fatalf("second Seal: %v", err)
	}
	if second.Settled != 2 || second.Pending != 0 || !second.Sealed || second.Watermark != 0 {
		t.Fatalf("second Seal = %+v, want the last two settled and the set sealed", second)
	}
	if got := ledger.Pending(); got != 0 {
		t.Fatalf("Pending() after sealing = %d, want 0", got)
	}
	if _, err := ledger.Seal(); !errors.Is(err, impl.ErrSealed) {
		t.Fatalf("Seal on a sealed set = %v, want ErrSealed", err)
	}
	if got := ledger.Keys(); len(got) != 0 {
		t.Fatalf("Keys() after settling every reservation = %+v, want none", got)
	}
	stats := ledger.Stats()
	if stats.Tickets != 4 || stats.Commits != 0 || stats.Keys != 0 {
		t.Fatalf("Stats() = %+v, want four settled reservations and no commits", stats)
	}
}

func TestSnapshotRoundTripKeepsReplicaSet(t *testing.T) {
	cfg := testReplicaConfig()
	ledger := newReplicaSet(t, cfg)
	mustWrite(t, ledger, "key-1", "value-1")
	mustWriteThrough(t, ledger, 2, "key-2", "value-2")
	ticket := mustBeginWrite(t, ledger, "key-3", "value-3")
	mustCommitWrite(t, ledger, ticket)
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewReplicaSetLedger(impl.ReplicaSetConfig{Replicas: 1, MaxKeys: 1, SealBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.Replicas(); got != 3 {
		t.Fatalf("Replicas() after restore = %d, want 3", got)
	}
	if got := fresh.Watermark(); got != 3 {
		t.Fatalf("Watermark() after restore = %d, want 3", got)
	}
	if got := fresh.Keys(); len(got) != 3 || got[0] != "key-1" || got[1] != "key-2" || got[2] != "key-3" {
		t.Fatalf("Keys() after restore = %+v, want three keys", got)
	}
	first, ok := fresh.Entry("key-1")
	if !ok || first.Value != "value-1" || first.Sequence != 1 || first.Copies != 3 {
		t.Fatalf("Entry(key-1) after restore = %+v/%v", first, ok)
	}
	second, ok := fresh.Entry("key-2")
	if !ok || second.Value != "value-2" || second.Sequence != 2 || second.Copies != 1 {
		t.Fatalf("Entry(key-2) after restore = %+v/%v, want the single replica copy", second, ok)
	}
	third, ok := fresh.Entry("key-3")
	if !ok || third.Sequence != 3 || third.Copies != 3 {
		t.Fatalf("Entry(key-3) after restore = %+v/%v", third, ok)
	}
	if got, ok := fresh.ReplicaWatermark(2); !ok || got != 3 {
		t.Fatalf("ReplicaWatermark(2) after restore = %d/%v, want 3", got, ok)
	}
	stats := fresh.Stats()
	if stats.Keys != 3 || stats.Writes != 2 || stats.Tickets != 1 || stats.Commits != 1 || stats.Watermark != 3 {
		t.Fatalf("Stats() after restore = %+v", stats)
	}
	fourth := mustWrite(t, fresh, "key-4", "value-4")
	if fourth.Sequence != 4 || fourth.Copies != 3 {
		t.Fatalf("Write after restore = %+v, want sequence 4", fourth)
	}
	next := mustBeginWrite(t, fresh, "key-5", "value-5")
	if next.Sequence != 5 {
		t.Fatalf("BeginWrite after restore = %+v, want sequence 5", next)
	}
	receipt := mustCommitWrite(t, fresh, next)
	if receipt.Sequence != 5 || receipt.Watermark != 5 {
		t.Fatalf("CommitWrite after restore = %+v, want watermark 5", receipt)
	}
}

func TestRestoreRejectsBadPayload(t *testing.T) {
	ledger := newReplicaSet(t, testReplicaConfig())
	mustWrite(t, ledger, "key-1", "value-1")
	pending := mustBeginWrite(t, ledger, "key-2", "value-2")
	good, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-replica-set-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		stored, ok := ledger.Entry("key-1")
		if !ok || stored.Value != "value-1" || stored.Sequence != 1 {
			t.Fatalf("Entry(key-1) after rejected payload %d = %+v/%v, want the live value", i, stored, ok)
		}
		if got := ledger.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", i, got)
		}
		if got := ledger.Watermark(); got != 1 {
			t.Fatalf("Watermark() after rejected payload %d = %d, want 1", i, got)
		}
		if got := ledger.Pending(); got != 1 {
			t.Fatalf("Pending() after rejected payload %d = %d, want the live reservation", i, got)
		}
	}
	receipt := mustCommitWrite(t, ledger, pending)
	if receipt.Sequence != 2 || receipt.Watermark != 2 {
		t.Fatalf("CommitWrite after rejected payloads = %+v, want watermark 2", receipt)
	}
	stats := ledger.Stats()
	if stats.Keys != 2 || stats.Writes != 1 || stats.Commits != 1 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live state", stats)
	}
}

func TestParallelWritesDistinctKeys(t *testing.T) {
	cfg := impl.ReplicaSetConfig{Replicas: 3, MaxKeys: 16, SealBudget: 4}
	ledger := newReplicaSet(t, cfg)
	const workers = 8
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			key := fmt.Sprintf("key-%d", index)
			if _, err := ledger.Write(key, fmt.Sprintf("value-%d", index)); err != nil {
				failures <- fmt.Errorf("Write(%s): %w", key, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel write: %v", err)
	}
	if got := ledger.Keys(); len(got) != workers {
		t.Fatalf("Keys() = %+v, want %d keys", got, workers)
	}
	for i := 0; i < workers; i++ {
		key := fmt.Sprintf("key-%d", i)
		stored, ok := ledger.Entry(key)
		if !ok || stored.Value != fmt.Sprintf("value-%d", i) || stored.Copies != 3 {
			t.Fatalf("Entry(%s) = %+v/%v, want three copies", key, stored, ok)
		}
	}
	stats := ledger.Stats()
	if stats.Keys != workers || stats.Writes != workers || stats.Rejected != 0 || stats.Watermark != workers {
		t.Fatalf("Stats() = %+v, want %d accepted writes", stats, workers)
	}
	state, ok := ledger.ReplicaState(1)
	if !ok || state.Entries != workers {
		t.Fatalf("ReplicaState(1) = %+v/%v, want %d copies", state, ok, workers)
	}
}
