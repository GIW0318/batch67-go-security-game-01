package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-cluster-rate-budget-01"
)

func testBudgetConfig() impl.Config {
	return impl.Config{
		ClusterLimit: 1000,
		KeyLimit:     100,
		Window:       time.Second,
		MaxKeys:      16,
	}
}

func mustAllowN(t *testing.T, b *impl.ClusterRateBudget, key string, n int64) impl.Grant {
	t.Helper()
	grant, err := b.AllowN(key, n)
	if err != nil {
		t.Fatalf("AllowN(%q, %d) failed: %v", key, n, err)
	}
	return grant
}

func readClusterSnapshot(t *testing.T, b *impl.ClusterRateBudget) impl.ClusterSnapshot {
	t.Helper()
	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	var snap impl.ClusterSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		t.Fatalf("snapshot is not a snapshot object: %v", err)
	}
	return snap
}

func TestAllowChargesKeyAndCluster(t *testing.T) {
	cfg := testBudgetConfig()
	cfg.ClusterLimit = 10
	cfg.KeyLimit = 10
	b := impl.NewClusterRateBudget(cfg)
	grant, err := b.Allow("tenant-a")
	if err != nil {
		t.Fatalf("Allow failed: %v", err)
	}
	window := b.ClusterState().Window
	if grant.Key != "tenant-a" || grant.Amount != 1 || grant.Seq == 0 || grant.Window != window {
		t.Fatalf("grant = %+v, want one unit booked in window %d", grant, window)
	}
	if grant.KeyUsed != 1 || grant.ClusterUsed != 1 || grant.ClusterLimit != 10 || grant.ClusterRemaining != 9 {
		t.Fatalf("grant = %+v, want one unit used and nine left", grant)
	}
	state, ok := b.Lookup("tenant-a")
	if !ok || state.Used != 1 || state.Limit != 10 || state.Allowed != 1 || state.Window != window {
		t.Fatalf("key state = %+v/%v, want one unit booked in window %d", state, ok, window)
	}
	cluster := b.ClusterState()
	if cluster.ClusterUsed != 1 || cluster.ClusterRemaining != 9 || cluster.Keys != 1 || cluster.Saturated {
		t.Fatalf("cluster state = %+v, want one unit used and one key", cluster)
	}
	second := mustAllowN(t, b, "tenant-a", 1)
	if second.KeyUsed != 2 || second.ClusterUsed != 2 || second.Window != window {
		t.Fatalf("second grant = %+v, want two units used in the same window", second)
	}
	if stats := b.Stats(); stats.Decisions != 2 || stats.Allowed != 2 || stats.Denied != 0 || stats.Outstanding != 2 {
		t.Fatalf("stats = %+v, want two admissions still outstanding", stats)
	}
}

func TestAllowNRejectsNonPositiveAmounts(t *testing.T) {
	b := impl.NewClusterRateBudget(testBudgetConfig())
	if _, err := b.AllowN("tenant-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero amount error = %v, want ErrInvalidArgument", err)
	}
	if _, err := b.AllowN("tenant-a", -5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("negative amount error = %v, want ErrInvalidArgument", err)
	}
	if _, err := b.AllowN("", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty key error = %v, want ErrInvalidArgument", err)
	}
	cluster := b.ClusterState()
	if cluster.ClusterUsed != 0 || cluster.Keys != 0 {
		t.Fatalf("cluster state = %+v, want nothing booked by rejected calls", cluster)
	}
	if stats := b.Stats(); stats.Decisions != 0 || stats.Outstanding != 0 {
		t.Fatalf("stats = %+v, want no decision recorded", stats)
	}
}

func TestAllowNRejectsOverLimit(t *testing.T) {
	cfg := testBudgetConfig()
	cfg.ClusterLimit = 20
	cfg.KeyLimit = 5
	b := impl.NewClusterRateBudget(cfg)
	mustAllowN(t, b, "tenant-a", 4)
	if _, err := b.AllowN("tenant-a", 3); !errors.Is(err, impl.ErrKeyBudget) {
		t.Fatalf("over-key error = %v, want ErrKeyBudget", err)
	}
	if _, err := b.AllowN("tenant-a", 2); !errors.Is(err, impl.ErrKeyBudget) {
		t.Fatalf("saturated key error = %v, want ErrKeyBudget", err)
	}
	if stats := b.Stats(); stats.DeniedKeyBudget != 2 || stats.DeniedCluster != 0 {
		t.Fatalf("stats = %+v, want two key denials", stats)
	}
}

func TestClusterBudgetRejectsAcrossKeys(t *testing.T) {
	cfg := testBudgetConfig()
	cfg.ClusterLimit = 5
	cfg.KeyLimit = 4
	b := impl.NewClusterRateBudget(cfg)
	mustAllowN(t, b, "tenant-a", 4)
	if _, err := b.AllowN("tenant-b", 2); !errors.Is(err, impl.ErrClusterBudget) {
		t.Fatalf("over-cluster error = %v, want ErrClusterBudget", err)
	}
	state, ok := b.Lookup("tenant-b")
	if !ok || state.Used != 0 || state.Denied != 1 {
		t.Fatalf("key state = %+v/%v, want the denied key booked at zero usage", state, ok)
	}
	cluster := b.ClusterState()
	if cluster.ClusterUsed != 4 || cluster.ClusterRemaining != 1 || cluster.Keys != 2 {
		t.Fatalf("cluster state = %+v, want four of five used across two keys", cluster)
	}
	if _, err := b.AllowN("tenant-b", 1); err != nil {
		t.Fatalf("AllowN with the last unit failed: %v", err)
	}
	if cluster := b.ClusterState(); cluster.ClusterUsed != 5 || cluster.ClusterRemaining != 0 || !cluster.Saturated {
		t.Fatalf("cluster state = %+v, want a saturated cluster", cluster)
	}
	if _, err := b.Allow("tenant-a"); !errors.Is(err, impl.ErrClusterBudget) && !errors.Is(err, impl.ErrKeyBudget) {
		t.Fatalf("allow on a saturated cluster error = %v, want a budget error", err)
	}
}

func TestClusterStateReportsTotals(t *testing.T) {
	cfg := testBudgetConfig()
	cfg.ClusterLimit = 10
	cfg.KeyLimit = 10
	b := impl.NewClusterRateBudget(cfg)
	mustAllowN(t, b, "tenant-a", 3)
	mustAllowN(t, b, "tenant-b", 3)
	cluster := b.ClusterState()
	if cluster.ClusterUsed != 6 || cluster.ClusterLimit != 10 {
		t.Fatalf("cluster state = %+v, want six used against a ceiling of ten", cluster)
	}
	if cluster.Keys != 2 {
		t.Fatalf("cluster state = %+v, want two keys", cluster)
	}
	first, ok := b.Lookup("tenant-a")
	if !ok || first.Used != 3 {
		t.Fatalf("key state = %+v/%v, want three units", first, ok)
	}
	second, ok := b.Lookup("tenant-b")
	if !ok || second.Used != 3 {
		t.Fatalf("key state = %+v/%v, want three units", second, ok)
	}
}

func TestKeyLimitIsEnforcedPerKey(t *testing.T) {
	cfg := testBudgetConfig()
	cfg.ClusterLimit = 100
	cfg.KeyLimit = 3
	b := impl.NewClusterRateBudget(cfg)
	mustAllowN(t, b, "tenant-a", 3)
	if _, err := b.AllowN("tenant-a", 1); !errors.Is(err, impl.ErrKeyBudget) {
		t.Fatalf("over-key error = %v, want ErrKeyBudget", err)
	}
	mustAllowN(t, b, "tenant-b", 3)
	cluster := b.ClusterState()
	if cluster.ClusterUsed != 6 || cluster.ClusterRemaining != 94 || cluster.Keys != 2 {
		t.Fatalf("cluster state = %+v, want six used across two keys", cluster)
	}
	if _, err := b.AllowN("tenant-c", 4); !errors.Is(err, impl.ErrKeyBudget) {
		t.Fatalf("first call above the key limit error = %v, want ErrKeyBudget", err)
	}
	if state, ok := b.Lookup("tenant-c"); !ok || state.Used != 0 {
		t.Fatalf("key state = %+v/%v, want the rejected key to stay at zero", state, ok)
	}
}

func TestRefundReducesKeyUsage(t *testing.T) {
	cfg := testBudgetConfig()
	cfg.ClusterLimit = 10
	cfg.KeyLimit = 10
	b := impl.NewClusterRateBudget(cfg)
	grant := mustAllowN(t, b, "tenant-a", 3)
	if err := b.Refund(grant); err != nil {
		t.Fatalf("Refund failed: %v", err)
	}
	state, ok := b.Lookup("tenant-a")
	if !ok || state.Used != 0 || state.Refunded != 3 || state.Allowed != 1 {
		t.Fatalf("key state = %+v/%v, want the three units refunded", state, ok)
	}
	if stats := b.Stats(); stats.Refunds != 1 || stats.RefundedAmount != 3 {
		t.Fatalf("stats = %+v, want one refund of three units", stats)
	}
}

func TestAdvanceMovesWindow(t *testing.T) {
	cfg := testBudgetConfig()
	cfg.ClusterLimit = 10
	cfg.KeyLimit = 20
	b := impl.NewClusterRateBudget(cfg)
	mustAllowN(t, b, "tenant-a", 3)
	before := b.ClusterState()
	next, err := b.Advance()
	if err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if next <= before.Window {
		t.Fatalf("window after advance = %d, want it beyond %d", next, before.Window)
	}
	if cluster := b.ClusterState(); cluster.Window != next {
		t.Fatalf("cluster state = %+v, want window %d", cluster, next)
	}
	if b.Window() != next {
		t.Fatalf("Window() = %d, want %d", b.Window(), next)
	}
}

func TestAdvanceResetsKeyUsage(t *testing.T) {
	cfg := testBudgetConfig()
	cfg.ClusterLimit = 10
	cfg.KeyLimit = 20
	b := impl.NewClusterRateBudget(cfg)
	mustAllowN(t, b, "tenant-a", 3)
	mustAllowN(t, b, "tenant-b", 2)
	before := b.ClusterState()
	next, err := b.Advance()
	if err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if next <= before.Window {
		t.Fatalf("window after advance = %d, want it beyond %d", next, before.Window)
	}
	first, ok := b.Lookup("tenant-a")
	if !ok || first.Used != 0 || first.Window != next {
		t.Fatalf("key state = %+v/%v, want the key reset in window %d", first, ok, next)
	}
	second, ok := b.Lookup("tenant-b")
	if !ok || second.Used != 0 || second.Window != next {
		t.Fatalf("key state = %+v/%v, want the key reset in window %d", second, ok, next)
	}
}

func TestResetKeyReturnsUsageToCluster(t *testing.T) {
	cfg := testBudgetConfig()
	cfg.ClusterLimit = 10
	cfg.KeyLimit = 10
	b := impl.NewClusterRateBudget(cfg)
	grantA := mustAllowN(t, b, "tenant-a", 3)
	mustAllowN(t, b, "tenant-b", 2)
	if err := b.ResetKey("tenant-a"); err != nil {
		t.Fatalf("ResetKey failed: %v", err)
	}
	cluster := b.ClusterState()
	if cluster.ClusterUsed != 2 || cluster.ClusterRemaining != 8 {
		t.Fatalf("cluster state = %+v, want the reset key returned to the cluster", cluster)
	}
	state, ok := b.Lookup("tenant-a")
	if !ok || state.Used != 0 || state.Window != cluster.Window {
		t.Fatalf("key state = %+v/%v, want the key kept with zero usage", state, ok)
	}
	if err := b.ResetKey("tenant-missing"); !errors.Is(err, impl.ErrKeyMissing) {
		t.Fatalf("unknown key reset error = %v, want ErrKeyMissing", err)
	}
	if err := b.Refund(grantA); !errors.Is(err, impl.ErrUnknownGrant) {
		t.Fatalf("refund of a reset grant error = %v, want ErrUnknownGrant", err)
	}
	if cluster := b.ClusterState(); cluster.ClusterUsed != 2 {
		t.Fatalf("cluster state = %+v, want the reset not to be credited twice", cluster)
	}
}

func TestConcurrentAllowDoesNotPanic(t *testing.T) {
	cfg := testBudgetConfig()
	cfg.ClusterLimit = 500
	cfg.KeyLimit = 100
	cfg.MaxKeys = 32
	b := impl.NewClusterRateBudget(cfg)
	const workers = 20
	const perWorker = 50
	const keys = 10
	var wg sync.WaitGroup
	failures := make(chan error, workers*perWorker)
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				key := fmt.Sprintf("tenant-%02d", (worker*perWorker+i)%keys)
				if _, err := b.Allow(key); err != nil {
					if errors.Is(err, impl.ErrClusterBudget) || errors.Is(err, impl.ErrKeyBudget) {
						continue
					}
					failures <- err
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("unexpected admission error: %v", err)
	}
	if b.Window() == 0 {
		t.Fatal("window moved to the zero epoch")
	}
}

func TestConcurrentRefundConservesBudget(t *testing.T) {
	cfg := testBudgetConfig()
	cfg.ClusterLimit = 1000
	cfg.KeyLimit = 1000
	b := impl.NewClusterRateBudget(cfg)
	const workers = 10
	const perWorker = 40
	var wg sync.WaitGroup
	failures := make(chan error, workers*perWorker)
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			key := fmt.Sprintf("tenant-%02d", worker)
			for i := 0; i < perWorker; i++ {
				grant, err := b.Allow(key)
				if err != nil {
					failures <- err
					return
				}
				if err := b.Refund(grant); err != nil {
					failures <- err
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("admit-refund cycle failed: %v", err)
	}
	cluster := b.ClusterState()
	if cluster.ClusterUsed != 0 || cluster.ClusterRemaining != 1000 {
		t.Fatalf("cluster state = %+v, want every unit refunded", cluster)
	}
	for worker := 0; worker < workers; worker++ {
		state, ok := b.Lookup(fmt.Sprintf("tenant-%02d", worker))
		if !ok || state.Used != 0 || state.Refunded != perWorker {
			t.Fatalf("key state = %+v/%v, want %d units refunded and none used", state, ok, perWorker)
		}
	}
	stats := b.Stats()
	if stats.Allowed != workers*perWorker || stats.Refunds != workers*perWorker {
		t.Fatalf("stats = %+v, want %d admissions each refunded once", stats, workers*perWorker)
	}
	if stats.RefundedAmount != workers*perWorker || stats.Outstanding != 0 {
		t.Fatalf("stats = %+v, want %d units refunded with nothing outstanding", stats, workers*perWorker)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	cfg := testBudgetConfig()
	cfg.ClusterLimit = 100
	cfg.KeyLimit = 50
	b := impl.NewClusterRateBudget(cfg)
	base := time.Unix(1700000000, 0)
	if err := b.SetClock(base); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	grantA := mustAllowN(t, b, "tenant-a", 3)
	grantB := mustAllowN(t, b, "tenant-b", 2)
	if err := b.Refund(grantB); err != nil {
		t.Fatalf("Refund failed: %v", err)
	}
	before := b.Stats()
	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	clone := impl.NewClusterRateBudget(cfg)
	if err := clone.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if clone.Window() != before.Window {
		t.Fatalf("restored window = %d, want %d", clone.Window(), before.Window)
	}
	cluster := clone.ClusterState()
	if cluster.ClusterUsed != 3 || cluster.ClusterRemaining != 97 || cluster.Keys != 2 {
		t.Fatalf("cluster state = %+v, want three units used across two keys", cluster)
	}
	first, ok := clone.Lookup("tenant-a")
	if !ok || first.Used != 3 || first.Allowed != 1 || first.Limit != 50 {
		t.Fatalf("key state = %+v/%v, want the three outstanding units of tenant-a", first, ok)
	}
	second, ok := clone.Lookup("tenant-b")
	if !ok || second.Used != 0 || second.Refunded != 2 {
		t.Fatalf("key state = %+v/%v, want tenant-b refunded", second, ok)
	}
	restored := clone.Stats()
	if restored.Allowed != before.Allowed || restored.Refunds != before.Refunds || restored.RefundedAmount != 2 {
		t.Fatalf("restored stats = %+v, want %+v", restored, before)
	}
	if restored.Outstanding != 1 {
		t.Fatalf("restored outstanding = %d, want 1", restored.Outstanding)
	}
	if err := clone.Refund(grantA); err != nil {
		t.Fatalf("refund of the restored outstanding grant failed: %v", err)
	}
	if cluster := clone.ClusterState(); cluster.ClusterUsed != 0 {
		t.Fatalf("cluster state = %+v, want the restored grant to be refundable", cluster)
	}
}

func TestRestoreRejectsTruncatedSnapshot(t *testing.T) {
	cfg := testBudgetConfig()
	target := impl.NewClusterRateBudget(cfg)
	cases := []struct {
		name string
		raw  []byte
	}{
		{"truncated payload", []byte(`{"Magic":"gsb.cluster-rate-budget"`)},
		{"bad json", []byte("not a snapshot")},
		{"empty payload", nil},
	}
	for index, c := range cases {
		if err := target.Restore(c.raw); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("%s: restore error = %v, want ErrBadSnapshot", c.name, err)
		}
		if stats := target.Stats(); stats.SnapshotFailures != uint64(index+1) {
			t.Fatalf("%s: snapshot failures = %d, want %d", c.name, stats.SnapshotFailures, index+1)
		}
	}
	if stats := target.Stats(); stats.SnapshotRestores != 0 {
		t.Fatalf("stats = %+v, want no successful restore", stats)
	}
}

func TestAllowStaysInsideTheLatencyBudget(t *testing.T) {
	cfg := testBudgetConfig()
	cfg.ClusterLimit = 1000000
	cfg.KeyLimit = 1000000
	cfg.MaxKeys = 8
	b := impl.NewClusterRateBudget(cfg)
	for i := 0; i < 1000; i++ {
		if _, err := b.Allow("warmup"); err != nil {
			t.Fatalf("warmup allow failed: %v", err)
		}
	}
	const rounds = 20000
	durations := make([]time.Duration, 0, rounds)
	started := time.Now()
	for i := 0; i < rounds; i++ {
		t0 := time.Now()
		if _, err := b.Allow("hot"); err != nil {
			t.Fatalf("allow %d failed: %v", i, err)
		}
		durations = append(durations, time.Since(t0))
	}
	elapsed := time.Since(started)
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p99 := durations[rounds*99/100]
	if p99 > time.Millisecond {
		t.Fatalf("p99 = %s, want at most one millisecond", p99)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("%d decisions took %s, want them well inside the throughput budget", rounds, elapsed)
	}
	if cluster := b.ClusterState(); cluster.ClusterUsed != 1000+rounds {
		t.Fatalf("cluster state = %+v, want every admitted unit booked", cluster)
	}
}
