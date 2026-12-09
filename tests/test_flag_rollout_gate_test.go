package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-flag-rollout-gate-01"
)

func testGateConfig() impl.Config {
	return impl.Config{
		MaxFlags:            16,
		BucketCount:         10000,
		MaxTrackedUsers:     4096,
		MaxOverridesPerFlag: 32,
	}
}

func mustDefineFlag(t *testing.T, g *impl.FlagRolloutGate, key string, rollout int) impl.FlagHandle {
	t.Helper()
	handle, err := g.Define(impl.FlagSpec{Key: key, Rollout: rollout})
	if err != nil {
		t.Fatalf("Define(%q, %d) failed: %v", key, rollout, err)
	}
	return handle
}

func readGateSnapshot(t *testing.T, g *impl.FlagRolloutGate) impl.GateSnapshot {
	t.Helper()
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	var snap impl.GateSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		t.Fatalf("snapshot is not a snapshot object: %v", err)
	}
	return snap
}

func TestDefineCreatesFlagAtFirstGeneration(t *testing.T) {
	g := impl.NewFlagRolloutGate(testGateConfig())
	handle := mustDefineFlag(t, g, "checkout.redesign", 2500)
	if handle.Key != "checkout.redesign" || handle.FlagGeneration != 1 || handle.GateGeneration != 1 {
		t.Fatalf("handle = %+v, want the first generation of the new flag", handle)
	}
	state, ok := g.Lookup("checkout.redesign")
	if !ok {
		t.Fatal("Lookup lost a flag that was just defined")
	}
	if state.Rollout != 2500 || state.FlagGeneration != 1 || state.Overrides != 0 || state.Evaluations != 0 {
		t.Fatalf("state = %+v, want rollout 2500 with empty counters", state)
	}
	if _, err := g.Define(impl.FlagSpec{Key: "checkout.redesign", Rollout: 100}); !errors.Is(err, impl.ErrFlagExists) {
		t.Fatalf("duplicate define error = %v, want ErrFlagExists", err)
	}
	second := mustDefineFlag(t, g, "search.ranking", impl.FullRollout)
	if second.FlagGeneration != 1 || second.GateGeneration != 1 {
		t.Fatalf("second handle = %+v, want generation 1/1", second)
	}
	if stats := g.Stats(); stats.Flags != 2 || stats.GateGeneration != 1 || stats.Overrides != 0 {
		t.Fatalf("stats = %+v, want two flags at gate generation 1", stats)
	}
}

func TestDefineRejectsInvalidSpec(t *testing.T) {
	g := impl.NewFlagRolloutGate(testGateConfig())
	if _, err := g.Define(impl.FlagSpec{Key: "", Rollout: 500}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty key error = %v, want ErrInvalidArgument", err)
	}
	longKey := strings.Repeat("k", impl.MaxFlagKeyLength+1)
	if _, err := g.Define(impl.FlagSpec{Key: longKey, Rollout: 500}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("overlong key error = %v, want ErrInvalidArgument", err)
	}
	if _, err := g.Define(impl.FlagSpec{Key: "ratio.negative", Rollout: -1}); !errors.Is(err, impl.ErrInvalidRollout) {
		t.Fatalf("negative rollout error = %v, want ErrInvalidRollout", err)
	}
	if _, err := g.Define(impl.FlagSpec{Key: "ratio.overflow", Rollout: impl.FullRollout + 1}); !errors.Is(err, impl.ErrInvalidRollout) {
		t.Fatalf("overflow rollout error = %v, want ErrInvalidRollout", err)
	}
	if stats := g.Stats(); stats.Flags != 0 || stats.Evaluations != 0 || stats.Overrides != 0 {
		t.Fatalf("stats = %+v, want nothing published by rejected definitions", stats)
	}
	if _, ok := g.Lookup("ratio.negative"); ok {
		t.Fatal("a rejected definition left a flag behind")
	}
}

func TestDefineEnforcesFlagCapacity(t *testing.T) {
	cfg := testGateConfig()
	cfg.MaxFlags = 2
	g := impl.NewFlagRolloutGate(cfg)
	mustDefineFlag(t, g, "first.flag", 0)
	mustDefineFlag(t, g, "second.flag", impl.FullRollout)
	if _, err := g.Define(impl.FlagSpec{Key: "third.flag", Rollout: 10}); !errors.Is(err, impl.ErrFlagLimit) {
		t.Fatalf("over-capacity define error = %v, want ErrFlagLimit", err)
	}
	if _, ok := g.Lookup("third.flag"); ok {
		t.Fatal("the over-capacity flag was published anyway")
	}
	if stats := g.Stats(); stats.Flags != 2 {
		t.Fatalf("flags = %d, want exactly 2", stats.Flags)
	}
}

func TestEvaluateIsDeterministicWithinGeneration(t *testing.T) {
	g := impl.NewFlagRolloutGate(testGateConfig())
	handle := mustDefineFlag(t, g, "payments.retry", 5000)
	first, err := g.Evaluate(handle, "user-42")
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if first.Bucket < 0 || first.Bucket >= impl.DefaultBucketCount {
		t.Fatalf("bucket = %d, want a value below %d", first.Bucket, impl.DefaultBucketCount)
	}
	if first.GateGeneration != 1 || first.FlagGeneration != 1 || first.Rollout != 5000 || first.Source != impl.SourceRollout {
		t.Fatalf("decision = %+v, want a rollout decision at generation 1/1", first)
	}
	for round := 0; round < 32; round++ {
		again, err := g.EvaluateKey("payments.retry", "user-42")
		if err != nil {
			t.Fatalf("EvaluateKey round %d failed: %v", round, err)
		}
		if again.Bucket != first.Bucket || again.Enabled != first.Enabled {
			t.Fatalf("round %d = %+v, want bucket %d and enabled %v", round, again, first.Bucket, first.Enabled)
		}
	}
	if err := g.Override(handle, "user-42", !first.Enabled); err != nil {
		t.Fatalf("Override failed: %v", err)
	}
	overridden, err := g.EvaluateKey("payments.retry", "user-42")
	if err != nil {
		t.Fatalf("EvaluateKey after override failed: %v", err)
	}
	if overridden.Bucket != first.Bucket {
		t.Fatalf("bucket after override = %d, want the unchanged %d", overridden.Bucket, first.Bucket)
	}
	if err := g.Revoke(handle, "user-42"); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	settled, err := g.EvaluateKey("payments.retry", "user-42")
	if err != nil {
		t.Fatalf("EvaluateKey after revoke failed: %v", err)
	}
	if settled.Bucket != first.Bucket || settled.Enabled != first.Enabled || settled.Source != impl.SourceRollout {
		t.Fatalf("decision after revoke = %+v, want bucket %d and enabled %v", settled, first.Bucket, first.Enabled)
	}
}

func TestEvaluateMeetsRolloutRatioAndThroughputBudget(t *testing.T) {
	cfg := testGateConfig()
	cfg.MaxTrackedUsers = 65536
	g := impl.NewFlagRolloutGate(cfg)
	mustDefineFlag(t, g, "delivery.experiment", 5000)
	const users = 20000
	seen := make(map[int]struct{}, users)
	enabled := 0
	started := time.Now()
	for i := 0; i < users; i++ {
		decision, err := g.EvaluateKey("delivery.experiment", fmt.Sprintf("user-%06d", i))
		if err != nil {
			t.Fatalf("evaluation %d failed: %v", i, err)
		}
		if decision.Bucket < 0 || decision.Bucket >= impl.DefaultBucketCount {
			t.Fatalf("bucket = %d, want a value below %d", decision.Bucket, impl.DefaultBucketCount)
		}
		seen[decision.Bucket] = struct{}{}
		if decision.Enabled {
			enabled++
		}
	}
	elapsed := time.Since(started)
	if enabled < users*42/100 || enabled > users*58/100 {
		t.Fatalf("enabled %d of %d, want a fifty percent split inside eight points", enabled, users)
	}
	if len(seen) < 1000 {
		t.Fatalf("distinct buckets = %d, want at least 1000", len(seen))
	}
	if elapsed > 2*time.Second {
		t.Fatalf("twenty thousand evaluations took %s, want the decision path well inside the throughput budget", elapsed)
	}
}

func TestEvaluateRejectsUnknownGate(t *testing.T) {
	g := impl.NewFlagRolloutGate(testGateConfig())
	mustDefineFlag(t, g, "billing.invoice", 4000)
	ghost := impl.FlagHandle{Key: "ghost.flag", FlagGeneration: 1, GateGeneration: g.Generation()}
	if _, err := g.Evaluate(ghost, "user-7"); !errors.Is(err, impl.ErrFlagNotFound) {
		t.Fatalf("unknown flag handle error = %v, want ErrFlagNotFound", err)
	}
	if _, ok := g.Handle("ghost.flag"); ok {
		t.Fatal("Handle returned a handle for a flag that was never defined")
	}
	if _, ok := g.Lookup("ghost.flag"); ok {
		t.Fatal("Lookup returned a state for a flag that was never defined")
	}
	if stats := g.Stats(); stats.Evaluations != 0 || stats.StaleRejections != 0 {
		t.Fatalf("stats = %+v, want no evaluation and no stale rejection", stats)
	}
}

func TestRotateAdvancesGeneration(t *testing.T) {
	g := impl.NewFlagRolloutGate(testGateConfig())
	mustDefineFlag(t, g, "nav.layout", 5000)
	generation, err := g.Rotate()
	if err != nil {
		t.Fatalf("Rotate failed: %v", err)
	}
	if generation != 2 {
		t.Fatalf("generation after rotate = %d, want 2", generation)
	}
	if g.Generation() != generation {
		t.Fatalf("Generation() = %d, want the returned %d", g.Generation(), generation)
	}
	state, ok := g.Lookup("nav.layout")
	if !ok {
		t.Fatal("Lookup lost the flag across a rotation")
	}
	if state.GateGeneration != 2 || state.FlagGeneration != 1 || state.Rollout != 5000 {
		t.Fatalf("state after rotate = %+v, want gate generation 2 and the flag unchanged", state)
	}
	if stats := g.Stats(); stats.GateGeneration != 2 || stats.Rotations != 1 {
		t.Fatalf("stats = %+v, want one rotation at gate generation 2", stats)
	}
}

func TestOverrideWinsOverRollout(t *testing.T) {
	g := impl.NewFlagRolloutGate(testGateConfig())
	handle := mustDefineFlag(t, g, "mailer.batch", 0)
	base, err := g.EvaluateKey("mailer.batch", "alice")
	if err != nil {
		t.Fatalf("EvaluateKey failed: %v", err)
	}
	if base.Enabled || base.Source != impl.SourceRollout {
		t.Fatalf("decision = %+v, want the rollout to keep alice off", base)
	}
	if err := g.Override(handle, "alice", true); err != nil {
		t.Fatalf("Override failed: %v", err)
	}
	pinned, err := g.Evaluate(handle, "alice")
	if err != nil {
		t.Fatalf("Evaluate after override failed: %v", err)
	}
	if !pinned.Enabled || pinned.Source != impl.SourceOverride {
		t.Fatalf("decision = %+v, want the override to switch alice on", pinned)
	}
	if pinned.Bucket != base.Bucket || pinned.FlagGeneration != 1 {
		t.Fatalf("decision = %+v, want bucket %d and flag generation 1", pinned, base.Bucket)
	}
	if stats := g.Stats(); stats.OverrideHits != 1 || stats.Overrides != 1 || stats.EnabledCount != 1 {
		t.Fatalf("stats = %+v, want one override hit and one enabled decision", stats)
	}
	state, ok := g.Lookup("mailer.batch")
	if !ok || state.Overrides != 1 {
		t.Fatalf("state = %+v/%v, want the single override recorded", state, ok)
	}
	if err := g.Override(handle, "", true); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty user override error = %v, want ErrInvalidArgument", err)
	}
}

func TestRevokeRemovesOverride(t *testing.T) {
	g := impl.NewFlagRolloutGate(testGateConfig())
	handle := mustDefineFlag(t, g, "search.suggest", impl.FullRollout)
	if err := g.Override(handle, "bob", false); err != nil {
		t.Fatalf("Override failed: %v", err)
	}
	if state, ok := g.Lookup("search.suggest"); !ok || state.Overrides != 1 {
		t.Fatalf("state = %+v/%v, want the single override recorded", state, ok)
	}
	if err := g.Revoke(handle, "bob"); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	state, ok := g.Lookup("search.suggest")
	if !ok || state.Overrides != 0 {
		t.Fatalf("state = %+v/%v, want no override left", state, ok)
	}
	if err := g.Revoke(handle, "bob"); !errors.Is(err, impl.ErrOverrideMissing) {
		t.Fatalf("second revoke error = %v, want ErrOverrideMissing", err)
	}
	if stats := g.Stats(); stats.Overrides != 0 {
		t.Fatalf("stats = %+v, want no live override", stats)
	}
}

func TestSetRolloutStoresPercentage(t *testing.T) {
	g := impl.NewFlagRolloutGate(testGateConfig())
	handle := mustDefineFlag(t, g, "images.cdn", 0)
	updated, err := g.SetRollout(handle, impl.FullRollout)
	if err != nil {
		t.Fatalf("SetRollout failed: %v", err)
	}
	if updated.Key != "images.cdn" {
		t.Fatalf("handle after rollout change = %+v, want the same flag", updated)
	}
	state, ok := g.Lookup("images.cdn")
	if !ok || state.Rollout != impl.FullRollout {
		t.Fatalf("state = %+v/%v, want rollout 10000", state, ok)
	}
}

func TestEvaluateRejectsUnknownFlagAndEmptyUser(t *testing.T) {
	g := impl.NewFlagRolloutGate(testGateConfig())
	mustDefineFlag(t, g, "known.flag", 100)
	if _, err := g.EvaluateKey("missing.flag", "user-1"); !errors.Is(err, impl.ErrFlagNotFound) {
		t.Fatalf("unknown flag error = %v, want ErrFlagNotFound", err)
	}
	if _, err := g.EvaluateKey("known.flag", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty user error = %v, want ErrInvalidArgument", err)
	}
	if _, ok := g.Handle("missing.flag"); ok {
		t.Fatal("Handle returned a handle for a flag that was never defined")
	}
	if _, err := g.Evaluate(impl.FlagHandle{Key: "known.flag"}, "user-1"); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("zero generation error = %v, want ErrStaleGeneration", err)
	}
	if stats := g.Stats(); stats.Evaluations != 0 || stats.StaleRejections != 1 {
		t.Fatalf("stats = %+v, want no evaluation and one stale rejection", stats)
	}
}

func TestStatsCountsEvaluations(t *testing.T) {
	g := impl.NewFlagRolloutGate(testGateConfig())
	mustDefineFlag(t, g, "counter.flag", 5000)
	for i := 0; i < 10; i++ {
		if _, err := g.EvaluateKey("counter.flag", fmt.Sprintf("user-%d", i)); err != nil {
			t.Fatalf("evaluation %d failed: %v", i, err)
		}
	}
	if stats := g.Stats(); stats.Evaluations != 10 {
		t.Fatalf("evaluations = %d, want 10", stats.Evaluations)
	}
}

func TestConcurrentRotateDoesNotPanic(t *testing.T) {
	g := impl.NewFlagRolloutGate(testGateConfig())
	mustDefineFlag(t, g, "rotation.race", 5000)
	const workers = 8
	const attempts = 50
	var wg sync.WaitGroup
	failures := make(chan error, workers*attempts+20)
	wg.Add(1)
	go func() {
		defer wg.Done()
		last := g.Generation()
		for i := 0; i < 20; i++ {
			next, err := g.Rotate()
			if err != nil {
				failures <- fmt.Errorf("Rotate: %w", err)
				return
			}
			if next < last {
				failures <- fmt.Errorf("generation went backwards: %d after %d", next, last)
				return
			}
			last = next
		}
	}()
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < attempts; i++ {
				handle, ok := g.Handle("rotation.race")
				if !ok {
					failures <- errors.New("Handle lost the flag during rotation")
					return
				}
				if _, err := g.Evaluate(handle, fmt.Sprintf("u-%d-%d", worker, i)); err != nil &&
					!errors.Is(err, impl.ErrStaleGeneration) {
					failures <- err
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent rotation failed: %v", err)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	cfg := testGateConfig()
	source := impl.NewFlagRolloutGate(cfg)
	payment := mustDefineFlag(t, source, "payments.retry", 3000)
	mustDefineFlag(t, source, "search.ranking", impl.FullRollout)
	if err := source.Override(payment, "alice", true); err != nil {
		t.Fatalf("Override failed: %v", err)
	}
	for _, user := range []string{"alice", "bob", "carol"} {
		if _, err := source.EvaluateKey("payments.retry", user); err != nil {
			t.Fatalf("EvaluateKey(%q) failed: %v", user, err)
		}
	}
	if _, err := source.EvaluateKey("search.ranking", "bob"); err != nil {
		t.Fatalf("EvaluateKey on the second flag failed: %v", err)
	}
	before := source.Stats()
	data, err := source.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	clone := impl.NewFlagRolloutGate(cfg)
	if err := clone.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if clone.Generation() != source.Generation() {
		t.Fatalf("restored generation = %d, want the exact %d", clone.Generation(), source.Generation())
	}
	state, ok := clone.Lookup("payments.retry")
	if !ok || state.Rollout != 3000 || state.FlagGeneration != 1 || state.Overrides != 1 || state.Evaluations != 3 {
		t.Fatalf("restored flag = %+v/%v, want rollout 3000 with one override and three evaluations", state, ok)
	}
	restored := clone.Stats()
	if restored.Evaluations != before.Evaluations || restored.EnabledCount != before.EnabledCount || restored.Flags != 2 {
		t.Fatalf("restored stats = %+v, want %+v", restored, before)
	}
	pinned, err := clone.Evaluate(payment, "alice")
	if err != nil {
		t.Fatalf("Evaluate after restore failed: %v", err)
	}
	if !pinned.Enabled || pinned.Source != impl.SourceOverride {
		t.Fatalf("decision after restore = %+v, want the override restored", pinned)
	}
	original, err := source.EvaluateKey("payments.retry", "bob")
	if err != nil {
		t.Fatalf("EvaluateKey on the source after snapshot failed: %v", err)
	}
	replayed, err := clone.EvaluateKey("payments.retry", "bob")
	if err != nil {
		t.Fatalf("EvaluateKey on the clone failed: %v", err)
	}
	if replayed.Bucket != original.Bucket || replayed.Enabled != original.Enabled || replayed.Source != original.Source {
		t.Fatalf("replayed decision = %+v, want bucket %d and enabled %v", replayed, original.Bucket, original.Enabled)
	}
}

func TestRestoreRejectsTruncatedSnapshot(t *testing.T) {
	cfg := testGateConfig()
	target := impl.NewFlagRolloutGate(cfg)
	cases := []struct {
		name string
		raw  []byte
	}{
		{"truncated payload", []byte(`{"Magic":"gsb.flag-rollout"`)},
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
