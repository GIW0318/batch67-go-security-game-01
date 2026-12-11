package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-hot-key-replica-read"
)

func testReplicaConfig() impl.ReplicaConfig {
	return impl.ReplicaConfig{
		MaxKeys:      4,
		MaxReplicas:  4,
		HotThreshold: 2,
		MaxLag:       2,
	}
}

func mustRegisterReplica(t *testing.T, r *impl.ReplicaRouter, id string) impl.Replica {
	t.Helper()
	replica, err := r.RegisterReplica(id)
	if err != nil {
		t.Fatalf("RegisterReplica(%q) failed: %v", id, err)
	}
	return replica
}

func mustRouteKey(t *testing.T, r *impl.ReplicaRouter, key string) impl.Route {
	t.Helper()
	route, err := r.Route(key)
	if err != nil {
		t.Fatalf("Route(%q) failed: %v", key, err)
	}
	return route
}

func TestNewRouterStartsEmpty(t *testing.T) {
	r := impl.NewReplicaRouter(testReplicaConfig())
	replica := mustRegisterReplica(t, r, "replica-1")
	if replica.ID != "replica-1" || replica.State != impl.ReplicaActive || replica.Lag != 0 || replica.Reads != 0 {
		t.Fatalf("replica = %+v, want a fresh active replica", replica)
	}
	if stats := r.Stats(); stats.Replicas != 1 || stats.Active != 1 || stats.Keys != 0 {
		t.Fatalf("stats = %+v, want one active replica", stats)
	}
}

func TestConfigureReplacesReplicaLimits(t *testing.T) {
	r := impl.NewReplicaRouter(testReplicaConfig())
	cfg := impl.ReplicaConfig{MaxKeys: 8, MaxReplicas: 6, HotThreshold: 3, MaxLag: 5}
	if err := r.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := r.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	mustRegisterReplica(t, r, "replica-a")
	route := mustRouteKey(t, r, "key-1")
	if route.Replica != "replica-a" {
		t.Fatalf("route = %+v, want replica-a", route)
	}
}

func TestConfigureRejectsInvalidLimits(t *testing.T) {
	r := impl.NewReplicaRouter(testReplicaConfig())
	cases := []impl.ReplicaConfig{
		{MaxKeys: 0, MaxReplicas: 2, HotThreshold: 1, MaxLag: 1},
		{MaxKeys: 2, MaxReplicas: 0, HotThreshold: 1, MaxLag: 1},
		{MaxKeys: 2, MaxReplicas: 2, HotThreshold: 0, MaxLag: 1},
		{MaxKeys: 2, MaxReplicas: 2, HotThreshold: 1, MaxLag: -1},
	}
	for i, cfg := range cases {
		if err := r.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d error = %v, want ErrInvalidArgument", i, err)
		}
	}
}

func TestRegisterReplicaAddsActiveReplica(t *testing.T) {
	r := impl.NewReplicaRouter(testReplicaConfig())
	mustRegisterReplica(t, r, "replica-2")
	stored, ok := r.Replica("replica-2")
	if !ok || stored.State != impl.ReplicaActive || stored.Reads != 0 {
		t.Fatalf("replica = %+v/%v, want the active replica", stored, ok)
	}
	if replicas := r.Replicas(); len(replicas) != 1 || replicas[0].ID != "replica-2" {
		t.Fatalf("Replicas = %+v, want the single replica", replicas)
	}
}

func TestRouteBalancesReadsAcrossReplicas(t *testing.T) {
	r := impl.NewReplicaRouter(testReplicaConfig())
	mustRegisterReplica(t, r, "replica-1")
	mustRegisterReplica(t, r, "replica-2")
	first := mustRouteKey(t, r, "key-a")
	if first.Replica == "" || first.Version != 0 {
		t.Fatalf("route = %+v, want an assigned first version", first)
	}
	if _, err := r.CompleteRead("key-a"); err != nil {
		t.Fatalf("CompleteRead failed: %v", err)
	}
	second := mustRouteKey(t, r, "key-b")
	if second.Replica == first.Replica {
		t.Fatalf("routes = %+v/%+v, want the read moved to the other replica", first, second)
	}
	if stats := r.Stats(); stats.Keys != 2 || stats.RoutesServed != 2 {
		t.Fatalf("stats = %+v, want two served routes", stats)
	}
}

func TestRouteReusesHealthyAssignment(t *testing.T) {
	r := impl.NewReplicaRouter(testReplicaConfig())
	mustRegisterReplica(t, r, "replica-1")
	first := mustRouteKey(t, r, "key-c")
	second := mustRouteKey(t, r, "key-c")
	if second.Replica != first.Replica || second.Key != "key-c" {
		t.Fatalf("routes = %+v/%+v, want the same assignment", first, second)
	}
	stored, ok := r.RouteInfo("key-c")
	if !ok || stored.Replica != first.Replica {
		t.Fatalf("route = %+v/%v, want the stored route", stored, ok)
	}
	if got := r.Stats().RoutesServed; got != 1 {
		t.Fatalf("RoutesServed = %d, want the single routing decision", got)
	}
}

func TestCompleteReadCountsOnReplica(t *testing.T) {
	r := impl.NewReplicaRouter(testReplicaConfig())
	mustRegisterReplica(t, r, "replica-1")
	route := mustRouteKey(t, r, "key-d")
	for i := 0; i < 3; i++ {
		updated, err := r.CompleteRead("key-d")
		if err != nil {
			t.Fatalf("CompleteRead %d failed: %v", i, err)
		}
		if updated.Reads != i+1 {
			t.Fatalf("route = %+v, want %d reads", updated, i+1)
		}
	}
	replica, ok := r.Replica(route.Replica)
	if !ok || replica.Reads != 3 {
		t.Fatalf("replica = %+v/%v, want three reads", replica, ok)
	}
	hot := r.HotKeys(10)
	if len(hot) != 1 || hot[0].Key != "key-d" || hot[0].Reads != 3 {
		t.Fatalf("HotKeys = %+v, want key-d with three reads", hot)
	}
	if got := r.Stats().HotKeys; got != 1 {
		t.Fatalf("HotKeys = %d, want 1", got)
	}
}

func TestRouteMovesOffLaggingReplica(t *testing.T) {
	r := impl.NewReplicaRouter(testReplicaConfig())
	mustRegisterReplica(t, r, "replica-1")
	mustRegisterReplica(t, r, "replica-2")
	first := mustRouteKey(t, r, "key-e")
	if _, err := r.UpdateLag(first.Replica, 9); err != nil {
		t.Fatalf("UpdateLag failed: %v", err)
	}
	second := mustRouteKey(t, r, "key-e")
	if second.Replica == first.Replica {
		t.Fatalf("route = %+v, want the lagging replica replaced", second)
	}
	if stats := r.Stats(); stats.StaleRoutes != 1 {
		t.Fatalf("stats = %+v, want one stale route", stats)
	}
}

func TestRegisterReplicaRejectsDuplicateID(t *testing.T) {
	r := impl.NewReplicaRouter(testReplicaConfig())
	mustRegisterReplica(t, r, "replica-1")
	if _, err := r.RegisterReplica("replica-1"); !errors.Is(err, impl.ErrReplicaExists) {
		t.Fatalf("duplicate replica error = %v, want ErrReplicaExists", err)
	}
	if got := r.Stats().Replicas; got != 1 {
		t.Fatalf("Replicas = %d, want 1", got)
	}
}

func TestRetiredReplicaRejectsWritesAndRoutes(t *testing.T) {
	r := impl.NewReplicaRouter(testReplicaConfig())
	mustRegisterReplica(t, r, "replica-1")
	mustRegisterReplica(t, r, "replica-2")
	first := mustRouteKey(t, r, "key-f")
	if _, err := r.RetireReplica(first.Replica); err != nil {
		t.Fatalf("RetireReplica failed: %v", err)
	}
	if _, err := r.UpdateLag(first.Replica, 0); !errors.Is(err, impl.ErrReplicaRetired) {
		t.Fatalf("retired lag error = %v, want ErrReplicaRetired", err)
	}
	second := mustRouteKey(t, r, "key-f")
	if second.Replica == first.Replica {
		t.Fatalf("route = %+v, want the retired replica replaced", second)
	}
	if _, err := r.RetireReplica(second.Replica); err != nil {
		t.Fatalf("second RetireReplica failed: %v", err)
	}
	if _, err := r.Route("key-f"); !errors.Is(err, impl.ErrNoReplica) {
		t.Fatalf("no replica error = %v, want ErrNoReplica", err)
	}
}

func TestRouteRejectsWhenAllReplicasLag(t *testing.T) {
	r := impl.NewReplicaRouter(testReplicaConfig())
	mustRegisterReplica(t, r, "replica-1")
	if _, err := r.UpdateLag("replica-1", 9); err != nil {
		t.Fatalf("UpdateLag failed: %v", err)
	}
	if _, err := r.Route("key-g"); !errors.Is(err, impl.ErrNoReplica) {
		t.Fatalf("lagging route error = %v, want ErrNoReplica", err)
	}
	if _, err := r.UpdateLag("replica-1", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("negative lag error = %v, want ErrInvalidArgument", err)
	}
}

func TestKeyCapEnforced(t *testing.T) {
	cfg := testReplicaConfig()
	cfg.MaxKeys = 2
	r := impl.NewReplicaRouter(cfg)
	mustRegisterReplica(t, r, "replica-1")
	mustRouteKey(t, r, "key-1")
	mustRouteKey(t, r, "key-2")
	if _, err := r.Route("key-3"); !errors.Is(err, impl.ErrKeyCap) {
		t.Fatalf("key cap error = %v, want ErrKeyCap", err)
	}
	if got := r.Stats().Keys; got != 2 {
		t.Fatalf("Keys = %d, want 2", got)
	}
}

func TestReplicaCapEnforced(t *testing.T) {
	cfg := testReplicaConfig()
	cfg.MaxReplicas = 2
	r := impl.NewReplicaRouter(cfg)
	mustRegisterReplica(t, r, "replica-1")
	mustRegisterReplica(t, r, "replica-2")
	if _, err := r.RegisterReplica("replica-3"); !errors.Is(err, impl.ErrReplicaCap) {
		t.Fatalf("replica cap error = %v, want ErrReplicaCap", err)
	}
	if got := r.Stats().Replicas; got != 2 {
		t.Fatalf("Replicas = %d, want 2", got)
	}
}

func TestSnapshotRestoresRoutesAndLag(t *testing.T) {
	r := impl.NewReplicaRouter(testReplicaConfig())
	mustRegisterReplica(t, r, "replica-1")
	mustRegisterReplica(t, r, "replica-2")
	first := mustRouteKey(t, r, "key-snap")
	if _, err := r.CompleteRead("key-snap"); err != nil {
		t.Fatalf("CompleteRead failed: %v", err)
	}
	if _, err := r.UpdateLag(first.Replica, 1); err != nil {
		t.Fatalf("UpdateLag failed: %v", err)
	}
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewReplicaRouter(testReplicaConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	route, ok := restored.RouteInfo("key-snap")
	if !ok || route.Replica != first.Replica || route.Reads != 1 {
		t.Fatalf("restored route = %+v/%v, want the original assignment with one read", route, ok)
	}
	replica, ok := restored.Replica(first.Replica)
	if !ok || replica.Lag != 1 {
		t.Fatalf("restored replica = %+v/%v, want lag 1", replica, ok)
	}
	again := mustRouteKey(t, restored, "key-snap")
	if again.Replica != first.Replica {
		t.Fatalf("route after restore = %+v, want the original replica", again)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := restored.RouteInfo("key-snap"); !ok {
		t.Fatalf("RouteInfo after rejected restore = false, want the untouched route")
	}
}

func TestConcurrentRoutesOnDifferentKeys(t *testing.T) {
	cfg := testReplicaConfig()
	cfg.MaxKeys = 16
	r := impl.NewReplicaRouter(cfg)
	mustRegisterReplica(t, r, "replica-1")
	mustRegisterReplica(t, r, "replica-2")
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = r.Route(fmt.Sprintf("key-%02d", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("route %d failed: %v", i, err)
		}
	}
	if got := r.Stats().Keys; got != workers {
		t.Fatalf("Keys = %d, want %d", got, workers)
	}
}
