package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-ec-shard-repair"
)

func testPoolConfig() impl.PoolConfig {
	return impl.PoolConfig{
		DataShards:     6,
		ParityShards:   3,
		MaxObjects:     8,
		MaxObjectBytes: 4096,
		RepairBudget:   2,
		SweepBudget:    8,
	}
}

func newShardPool(t *testing.T, cfg impl.PoolConfig) *impl.ErasureShardPool {
	t.Helper()
	pool := impl.NewErasureShardPool(cfg)
	if pool == nil {
		t.Fatal("NewErasureShardPool returned nil")
	}
	return pool
}

func mustPut(t *testing.T, pool *impl.ErasureShardPool, objectID, body string) impl.PutReport {
	t.Helper()
	report, err := pool.Put(objectID, []byte(body))
	if err != nil {
		t.Fatalf("Put(%s, %d bytes): %v", objectID, len(body), err)
	}
	return report
}

func mustRead(t *testing.T, pool *impl.ErasureShardPool, objectID string) ([]byte, impl.ReadReport) {
	t.Helper()
	body, report, err := pool.Read(objectID)
	if err != nil {
		t.Fatalf("Read(%s): %v", objectID, err)
	}
	return body, report
}

func mustStage(t *testing.T, pool *impl.ErasureShardPool, objectID string, shardIndex int, generation uint64) impl.RepairTicket {
	t.Helper()
	ticket, err := pool.StageRepair(objectID, shardIndex, generation)
	if err != nil {
		t.Fatalf("StageRepair(%s, %d, %d): %v", objectID, shardIndex, generation, err)
	}
	return ticket
}

func TestNewPoolStartsEmpty(t *testing.T) {
	cfg := testPoolConfig()
	pool := newShardPool(t, cfg)
	if got := pool.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := pool.State(); got != "open" {
		t.Fatalf("State() = %q, want open", got)
	}
	if got := pool.DataShards(); got != 6 {
		t.Fatalf("DataShards() = %d, want 6", got)
	}
	if got := pool.ParityShards(); got != 3 {
		t.Fatalf("ParityShards() = %d, want 3", got)
	}
	if got := pool.ShardSlots(); got != 9 {
		t.Fatalf("ShardSlots() = %d, want 9", got)
	}
	if got := pool.ObjectCount(); got != 0 {
		t.Fatalf("ObjectCount() = %d, want 0", got)
	}
	if got := pool.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := pool.MissingShards("o1"); len(got) != 0 {
		t.Fatalf("MissingShards(o1) = %+v, want none", got)
	}
	if got := pool.PendingRepairs(); got != 0 {
		t.Fatalf("PendingRepairs() = %d, want 0", got)
	}
	if got := pool.HealthyShards("o1"); got != 0 {
		t.Fatalf("HealthyShards(o1) = %d, want 0", got)
	}
	if got := pool.Objects(); len(got) != 0 {
		t.Fatalf("Objects() = %+v, want none", got)
	}
	stats := pool.Stats()
	if stats.Objects != 0 || stats.Missing != 0 || stats.PendingRepairs != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty pool at generation 1", stats)
	}
	report, err := pool.Integrity()
	if err != nil {
		t.Fatalf("Integrity: %v", err)
	}
	if !report.Consistent || report.Objects != 0 || report.Gaps != 0 {
		t.Fatalf("Integrity() = %+v, want a consistent empty pool", report)
	}
}

func TestConfigureShardLayout(t *testing.T) {
	cfg := testPoolConfig()
	pool := newShardPool(t, cfg)
	wider := cfg
	wider.MaxObjects = 16
	wider.RepairBudget = 4
	wider.SweepBudget = 16
	if err := pool.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := pool.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := pool.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	report := mustPut(t, pool, "o1", "payload")
	if report.Generation != 1 || report.Bytes != 7 || report.ShardsWritten != 9 {
		t.Fatalf("Put = %+v, want one object written to nine shards", report)
	}
}

func TestConfigureRejectsInvalidLayout(t *testing.T) {
	cfg := testPoolConfig()
	pool := newShardPool(t, cfg)
	cases := []struct {
		name string
		cfg  impl.PoolConfig
	}{
		{"zero data shards", impl.PoolConfig{DataShards: 0, ParityShards: 3, MaxObjects: 4, MaxObjectBytes: 1024, RepairBudget: 1, SweepBudget: 2}},
		{"zero parity shards", impl.PoolConfig{DataShards: 6, ParityShards: 0, MaxObjects: 4, MaxObjectBytes: 1024, RepairBudget: 1, SweepBudget: 2}},
		{"zero objects", impl.PoolConfig{DataShards: 6, ParityShards: 3, MaxObjects: 0, MaxObjectBytes: 1024, RepairBudget: 1, SweepBudget: 2}},
		{"zero payload limit", impl.PoolConfig{DataShards: 6, ParityShards: 3, MaxObjects: 4, MaxObjectBytes: 0, RepairBudget: 1, SweepBudget: 2}},
		{"zero repair budget", impl.PoolConfig{DataShards: 6, ParityShards: 3, MaxObjects: 4, MaxObjectBytes: 1024, RepairBudget: 0, SweepBudget: 2}},
		{"negative sweep budget", impl.PoolConfig{DataShards: 6, ParityShards: 3, MaxObjects: 4, MaxObjectBytes: 1024, RepairBudget: 1, SweepBudget: -2}},
	}
	for _, testCase := range cases {
		if err := pool.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := pool.Config(); got != cfg {
		t.Fatalf("Config() after rejected layouts = %+v, want %+v", got, cfg)
	}
	if got := pool.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected layouts = %d, want 1", got)
	}
	if err := pool.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := pool.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestPutReadAndVersionedOverwrite(t *testing.T) {
	pool := newShardPool(t, testPoolConfig())
	first := mustPut(t, pool, "o1", "payload")
	if first.ObjectID != "o1" || first.Generation != 1 || first.Bytes != 7 || first.ShardsWritten != 9 {
		t.Fatalf("Put = %+v, want generation 1 across nine shards", first)
	}
	record, ok := pool.Get("o1")
	if !ok || record.Generation != 1 || record.Bytes != 7 || record.Healthy != 9 || record.Missing != 0 {
		t.Fatalf("Get(o1) = %+v/%v, want a healthy seven byte object", record, ok)
	}
	body, report := mustRead(t, pool, "o1")
	if string(body) != "payload" {
		t.Fatalf("Read(o1) = %q, want payload", body)
	}
	if report.Degraded || report.Recovered != 0 || report.Bytes != 7 || report.Generation != 1 {
		t.Fatalf("Read(o1) = %+v, want a direct read of the first generation", report)
	}
	second, err := pool.PutVersioned("o1", []byte("second"), 1)
	if err != nil {
		t.Fatalf("PutVersioned: %v", err)
	}
	if second.Generation != 2 || second.Bytes != 6 || second.ShardsWritten != 9 {
		t.Fatalf("PutVersioned = %+v, want generation 2", second)
	}
	body, report = mustRead(t, pool, "o1")
	if string(body) != "second" || report.Generation != 2 || report.Degraded {
		t.Fatalf("Read after overwrite = %q/%+v, want the second generation", body, report)
	}
	if got := pool.ObjectCount(); got != 1 {
		t.Fatalf("ObjectCount() = %d, want 1", got)
	}
	if got := pool.Objects(); len(got) != 1 || got[0] != "o1" {
		t.Fatalf("Objects() = %+v, want o1", got)
	}
	if got := pool.Stats().Puts; got != 2 {
		t.Fatalf("Stats().Puts = %d, want 2", got)
	}
}

func TestReadAfterShardFailureIsDegraded(t *testing.T) {
	pool := newShardPool(t, testPoolConfig())
	mustPut(t, pool, "o1", "payload")
	info, err := pool.Fail(2)
	if err != nil {
		t.Fatalf("Fail: %v", err)
	}
	if info.ShardIndex != 2 || info.State != impl.ShardMissing || info.Generation != 1 {
		t.Fatalf("Fail = %+v, want the second chunk missing for generation 1", info)
	}
	if got := pool.MissingShards("o1"); len(got) != 1 || got[0] != 2 {
		t.Fatalf("MissingShards(o1) = %+v, want [2]", got)
	}
	if got := pool.HealthyShards("o1"); got != 8 {
		t.Fatalf("HealthyShards(o1) = %d, want 8", got)
	}
	if got := pool.PendingRepairs(); got != 1 {
		t.Fatalf("PendingRepairs() = %d, want 1", got)
	}
	body, report := mustRead(t, pool, "o1")
	if string(body) != "payload" {
		t.Fatalf("Read(o1) = %q, want the reconstructed payload", body)
	}
	if !report.Degraded || report.Recovered != 1 || report.Bytes != 7 {
		t.Fatalf("Read(o1) = %+v, want one reconstructed chunk", report)
	}
	if got := pool.Stats().DegradedReads; got != 1 {
		t.Fatalf("Stats().DegradedReads = %d, want 1", got)
	}
}

func TestStageAndCompleteRepairReports(t *testing.T) {
	pool := newShardPool(t, testPoolConfig())
	mustPut(t, pool, "o1", "payload")
	if _, err := pool.Fail(2); err != nil {
		t.Fatalf("Fail: %v", err)
	}
	ticket := mustStage(t, pool, "o1", 2, 1)
	if ticket.ID == "" || ticket.ObjectID != "o1" || ticket.ShardIndex != 2 || ticket.Generation != 1 {
		t.Fatalf("StageRepair = %+v, want a ticket for o1 chunk 2 at generation 1", ticket)
	}
	info, ok := pool.Shard("o1", 2)
	if !ok || info.State != impl.ShardRebuilding || info.Generation != 1 {
		t.Fatalf("Shard(o1, 2) = %+v/%v, want a rebuilding chunk", info, ok)
	}
	report, err := pool.CompleteRepair(ticket)
	if err != nil {
		t.Fatalf("CompleteRepair: %v", err)
	}
	if report.TicketID != ticket.ID || report.ShardIndex != 2 || report.Generation != 1 || report.Rebuilt != 1 || report.Bytes != 7 {
		t.Fatalf("CompleteRepair = %+v, want one rebuilt chunk of seven bytes", report)
	}
	installed, ok := pool.Shard("o1", 2)
	if !ok || installed.State != impl.ShardHealthy {
		t.Fatalf("Shard(o1, 2) after the rebuild = %+v/%v, want a healthy chunk", installed, ok)
	}
	body, _ := mustRead(t, pool, "o1")
	if string(body) != "payload" {
		t.Fatalf("Read(o1) = %q, want payload", body)
	}
	if got := pool.Stats().Repairs; got != 1 {
		t.Fatalf("Stats().Repairs = %d, want 1", got)
	}
}

func TestSweepOnEmptyPoolLeavesNoGaps(t *testing.T) {
	pool := newShardPool(t, testPoolConfig())
	report, err := pool.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if report.Examined != 0 || report.Cleared != 0 || report.Pending != 0 || report.BudgetLeft != 8 {
		t.Fatalf("Sweep = %+v, want an empty pass with the whole budget left", report)
	}
	if report.Generation != 1 {
		t.Fatalf("Sweep generation = %d, want 1", report.Generation)
	}
	if got := pool.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 after an empty sweep", got)
	}
}

func TestReadRejectsUnknownObject(t *testing.T) {
	pool := newShardPool(t, testPoolConfig())
	if _, _, err := pool.Read("ghost"); !errors.Is(err, impl.ErrObjectMissing) {
		t.Fatalf("Read(ghost) = %v, want ErrObjectMissing", err)
	}
	if _, ok := pool.Get("ghost"); ok {
		t.Fatal("Get(ghost) reported an object that was never stored")
	}
	if _, ok := pool.Shard("ghost", 0); ok {
		t.Fatal("Shard(ghost, 0) reported a chunk that was never stored")
	}
	if got := pool.MissingShards("ghost"); len(got) != 0 {
		t.Fatalf("MissingShards(ghost) = %+v, want none", got)
	}
	if err := pool.Remove("ghost"); !errors.Is(err, impl.ErrObjectMissing) {
		t.Fatalf("Remove(ghost) = %v, want ErrObjectMissing", err)
	}
}

func TestPutRejectsInvalidInput(t *testing.T) {
	pool := newShardPool(t, testPoolConfig())
	if _, err := pool.Put("", []byte("payload")); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Put with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := pool.Put("o1", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Put with empty payload = %v, want ErrInvalidArgument", err)
	}
	if _, err := pool.Put("o1", make([]byte, 4097)); !errors.Is(err, impl.ErrObjectBytes) {
		t.Fatalf("Put above the payload limit = %v, want ErrObjectBytes", err)
	}
	if _, err := pool.PutVersioned("o1", []byte("payload"), 1); !errors.Is(err, impl.ErrGeneration) {
		t.Fatalf("PutVersioned for a new object with generation 1 = %v, want ErrGeneration", err)
	}
	if _, err := pool.Fail(-1); !errors.Is(err, impl.ErrShardRange) {
		t.Fatalf("Fail(-1) = %v, want ErrShardRange", err)
	}
	if _, err := pool.Fail(9); !errors.Is(err, impl.ErrShardRange) {
		t.Fatalf("Fail(9) = %v, want ErrShardRange", err)
	}
	if _, err := pool.PutVersioned("o1", []byte("payload"), 0); err != nil {
		t.Fatalf("PutVersioned(gen 0): %v", err)
	}
	if _, err := pool.PutVersioned("o1", []byte("next"), 0); !errors.Is(err, impl.ErrGeneration) {
		t.Fatalf("PutVersioned with a stale expectation = %v, want ErrGeneration", err)
	}
	if got := pool.Stats().Puts; got != 1 {
		t.Fatalf("Stats().Puts = %d, want 1", got)
	}
}

func TestRepairRejectsUnusableRequests(t *testing.T) {
	pool := newShardPool(t, testPoolConfig())
	mustPut(t, pool, "o1", "payload")
	if _, err := pool.StageRepair("o1", 2, 1); !errors.Is(err, impl.ErrShardHealthy) {
		t.Fatalf("StageRepair on a healthy chunk = %v, want ErrShardHealthy", err)
	}
	if _, err := pool.StageRepair("ghost", 2, 1); !errors.Is(err, impl.ErrObjectMissing) {
		t.Fatalf("StageRepair for an unknown object = %v, want ErrObjectMissing", err)
	}
	if _, err := pool.StageRepair("o1", 9, 1); !errors.Is(err, impl.ErrShardRange) {
		t.Fatalf("StageRepair outside the pool = %v, want ErrShardRange", err)
	}
	if _, err := pool.Fail(2); err != nil {
		t.Fatalf("Fail: %v", err)
	}
	if _, err := pool.StageRepair("o1", 2, 2); !errors.Is(err, impl.ErrGeneration) {
		t.Fatalf("StageRepair with a mismatched generation = %v, want ErrGeneration", err)
	}
	ticket := mustStage(t, pool, "o1", 2, 1)
	if _, err := pool.StageRepair("o1", 2, 1); !errors.Is(err, impl.ErrTicketExists) {
		t.Fatalf("repeated StageRepair = %v, want ErrTicketExists", err)
	}
	if _, err := pool.CompleteRepair(impl.RepairTicket{ID: "ghost"}); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("CompleteRepair with an unknown ticket = %v, want ErrTicketMissing", err)
	}
	if err := pool.AbortRepair(impl.RepairTicket{ID: "ghost"}); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("AbortRepair with an unknown ticket = %v, want ErrTicketMissing", err)
	}
	if err := pool.AbortRepair(ticket); err != nil {
		t.Fatalf("AbortRepair: %v", err)
	}
	if info, ok := pool.Shard("o1", 2); !ok || info.State != impl.ShardMissing {
		t.Fatalf("Shard(o1, 2) after AbortRepair = %+v/%v, want the chunk back at missing", info, ok)
	}
}

func TestObjectCapacityAndPayloadLimit(t *testing.T) {
	cfg := testPoolConfig()
	cfg.MaxObjects = 2
	cfg.MaxObjectBytes = 16
	pool := newShardPool(t, cfg)
	mustPut(t, pool, "o1", "alpha")
	mustPut(t, pool, "o2", "bravo")
	if _, err := pool.Put("o3", []byte("charlie")); !errors.Is(err, impl.ErrObjectLimit) {
		t.Fatalf("Put beyond the object capacity = %v, want ErrObjectLimit", err)
	}
	if _, err := pool.Put("o1", make([]byte, 17)); !errors.Is(err, impl.ErrObjectBytes) {
		t.Fatalf("Put above the payload limit = %v, want ErrObjectBytes", err)
	}
	if err := pool.Remove("o1"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	third := mustPut(t, pool, "o3", "charlie")
	if third.Generation != 1 || third.Bytes != 7 {
		t.Fatalf("Put after freeing a slot = %+v, want a seven byte first generation", third)
	}
	if got := pool.ObjectCount(); got != 2 {
		t.Fatalf("ObjectCount() = %d, want 2", got)
	}
	if got := pool.Stats().Rejected; got != 2 {
		t.Fatalf("Stats().Rejected = %d, want 2", got)
	}
}

func TestRepairBudgetLimitsOpenTickets(t *testing.T) {
	cfg := testPoolConfig()
	cfg.RepairBudget = 2
	pool := newShardPool(t, cfg)
	mustPut(t, pool, "o1", "payload")
	for _, index := range []int{2, 3, 4} {
		if _, err := pool.Fail(index); err != nil {
			t.Fatalf("Fail(%d): %v", index, err)
		}
	}
	first := mustStage(t, pool, "o1", 2, 1)
	mustStage(t, pool, "o1", 3, 1)
	if _, err := pool.StageRepair("o1", 4, 1); !errors.Is(err, impl.ErrRepairBudget) {
		t.Fatalf("third StageRepair = %v, want ErrRepairBudget", err)
	}
	if err := pool.AbortRepair(first); err != nil {
		t.Fatalf("AbortRepair: %v", err)
	}
	fourth := mustStage(t, pool, "o1", 4, 1)
	if fourth.ShardIndex != 4 || fourth.Generation != 1 {
		t.Fatalf("StageRepair after freeing a ticket = %+v, want chunk 4 at generation 1", fourth)
	}
	if got := pool.PendingRepairs(); got != 3 {
		t.Fatalf("PendingRepairs() = %d, want 3", got)
	}
}

func TestSnapshotRoundTripKeepsGaps(t *testing.T) {
	cfg := testPoolConfig()
	pool := newShardPool(t, cfg)
	mustPut(t, pool, "o1", "alpha")
	mustPut(t, pool, "o2", "bravo")
	if _, err := pool.Fail(2); err != nil {
		t.Fatalf("Fail: %v", err)
	}
	if got := pool.PendingRepairs(); got != 2 {
		t.Fatalf("PendingRepairs() = %d, want one gap per object", got)
	}
	data, err := pool.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewErasureShardPool(impl.PoolConfig{
		DataShards:     6,
		ParityShards:   3,
		MaxObjects:     2,
		MaxObjectBytes: 64,
		RepairBudget:   1,
		SweepBudget:    1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.ObjectCount(); got != 2 {
		t.Fatalf("ObjectCount() after restore = %d, want 2", got)
	}
	if got := fresh.Generation(); got != 4 {
		t.Fatalf("Generation() after restore = %d, want 4", got)
	}
	if got := fresh.Stats().Puts; got != 2 {
		t.Fatalf("Stats().Puts after restore = %d, want 2", got)
	}
	if got := fresh.MissingShards("o1"); len(got) != 1 || got[0] != 2 {
		t.Fatalf("MissingShards(o1) after restore = %+v, want [2]", got)
	}
	if got := fresh.PendingRepairs(); got != 2 {
		t.Fatalf("PendingRepairs() after restore = %d, want 2", got)
	}
	first, firstReport := mustRead(t, fresh, "o1")
	if string(first) != "alpha" || !firstReport.Degraded || firstReport.Recovered != 1 {
		t.Fatalf("Read(o1) after restore = %q/%+v, want one reconstructed chunk", first, firstReport)
	}
	second, secondReport := mustRead(t, fresh, "o2")
	if string(second) != "bravo" || !secondReport.Degraded {
		t.Fatalf("Read(o2) after restore = %q/%+v, want the reconstructed payload", second, secondReport)
	}
	overwritten, err := fresh.Put("o2", []byte("bravo2"))
	if err != nil {
		t.Fatalf("Put after restore: %v", err)
	}
	if overwritten.Generation != 2 {
		t.Fatalf("Put after restore = %+v, want generation 2", overwritten)
	}
	body, _ := mustRead(t, fresh, "o2")
	if string(body) != "bravo2" {
		t.Fatalf("Read(o2) after overwrite = %q, want bravo2", body)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	pool := newShardPool(t, testPoolConfig())
	mustPut(t, pool, "o1", "payload")
	if _, err := pool.Fail(2); err != nil {
		t.Fatalf("Fail: %v", err)
	}
	good, err := pool.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-pool-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := pool.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := pool.ObjectCount(); got != 1 {
			t.Fatalf("ObjectCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := pool.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", i, got)
		}
		body, report, err := pool.Read("o1")
		if err != nil || string(body) != "payload" || !report.Degraded {
			t.Fatalf("Read after rejected payload %d = %q/%+v/%v, want the degraded payload", i, body, report, err)
		}
	}
	if _, err := pool.Put("o2", []byte("second")); err != nil {
		t.Fatalf("Put after rejected payloads: %v", err)
	}
}

func TestParallelPutsToSeparateObjects(t *testing.T) {
	cfg := testPoolConfig()
	cfg.MaxObjects = 8
	pool := newShardPool(t, cfg)
	const writers = 6
	var wg sync.WaitGroup
	failures := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			objectID := fmt.Sprintf("object-%d", index)
			body := fmt.Sprintf("payload-%d", index)
			report, err := pool.Put(objectID, []byte(body))
			if err != nil {
				failures <- fmt.Errorf("Put(%s): %w", objectID, err)
				return
			}
			if report.Generation != 1 || report.ShardsWritten != 9 {
				failures <- fmt.Errorf("Put(%s) = %+v, want nine shards at generation 1", objectID, report)
				return
			}
			stored, readReport, err := pool.Read(objectID)
			if err != nil {
				failures <- fmt.Errorf("Read(%s): %w", objectID, err)
				return
			}
			if string(stored) != body || readReport.Degraded {
				failures <- fmt.Errorf("Read(%s) = %q/%+v, want the direct payload", objectID, stored, readReport)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel object: %v", err)
	}
	if got := pool.ObjectCount(); got != writers {
		t.Fatalf("ObjectCount() = %d, want %d", got, writers)
	}
	if got := pool.PendingRepairs(); got != 0 {
		t.Fatalf("PendingRepairs() = %d, want 0", got)
	}
	if got := pool.Generation(); got != 1+writers {
		t.Fatalf("Generation() = %d, want %d", got, 1+writers)
	}
	for i := 0; i < writers; i++ {
		objectID := fmt.Sprintf("object-%d", i)
		body, report, err := pool.Read(objectID)
		if err != nil {
			t.Fatalf("Read(%s): %v", objectID, err)
		}
		if want := fmt.Sprintf("payload-%d", i); string(body) != want || report.Degraded {
			t.Fatalf("Read(%s) = %q/%+v, want %q", objectID, body, report, want)
		}
	}
}
