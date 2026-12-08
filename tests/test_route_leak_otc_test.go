package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-net-06"
)

func newLeakRouter(t *testing.T, maxNeighbors, maxRoutes, maxMarkings, maxEvaluations, maxGenerations int) *impl.RouteLeakOtc {
	t.Helper()
	return impl.NewRouteLeakOtc(impl.RouteLeakConfig{
		LocalAS:        65000,
		MaxNeighbors:   maxNeighbors,
		MaxRoutes:      maxRoutes,
		MaxMarkings:    maxMarkings,
		MaxEvaluations: maxEvaluations,
		MaxGenerations: maxGenerations,
	})
}

func registerLeakBase(t *testing.T, r *impl.RouteLeakOtc) {
	t.Helper()
	base := []impl.Neighbor{
		{Addr: "192.0.2.1", ASN: 65010, Role: impl.RoleUpstream, PolicyVersion: 1},
		{Addr: "192.0.2.2", ASN: 65020, Role: impl.RolePeer, PolicyVersion: 1},
		{Addr: "192.0.2.3", ASN: 65030, Role: impl.RoleDownstream, PolicyVersion: 1},
		{Addr: "192.0.2.4", ASN: 65040, Role: impl.RolePeer, PolicyVersion: 1},
	}
	for _, n := range base {
		if err := r.RegisterNeighbor(n); err != nil {
			t.Fatalf("RegisterNeighbor(%s) failed: %v", n.Addr, err)
		}
	}
}

func leakRoute(generation int) impl.Route {
	return impl.Route{
		Prefix:     "203.0.113.0/24",
		ASPath:     []uint32{65020, 65040},
		Generation: generation,
	}
}

func TestRegisterNeighborValidates(t *testing.T) {
	r := newLeakRouter(t, 8, 8, 4, 64, 16)
	cfg := r.Config()
	if cfg.LocalAS != 65000 || cfg.MaxNeighbors != 8 || cfg.MaxRoutes != 8 || cfg.MaxMarkings != 4 || cfg.MaxEvaluations != 64 || cfg.MaxGenerations != 16 {
		t.Fatalf("Config = %+v, want the configured limits", cfg)
	}
	bad := []impl.Neighbor{
		{Addr: "", ASN: 65010, Role: impl.RolePeer, PolicyVersion: 1},
		{Addr: "192.0.2.9", ASN: 0, Role: impl.RolePeer, PolicyVersion: 1},
		{Addr: "192.0.2.9", ASN: 65010, Role: impl.RoleUnknown, PolicyVersion: 1},
		{Addr: "192.0.2.9", ASN: 65010, Role: impl.RolePeer, PolicyVersion: 0},
	}
	for _, n := range bad {
		if err := r.RegisterNeighbor(n); !errors.Is(err, impl.ErrInvalidNeighbor) {
			t.Fatalf("RegisterNeighbor(%+v) error = %v, want ErrInvalidNeighbor", n, err)
		}
	}
	good := impl.Neighbor{Addr: "192.0.2.2", ASN: 65020, Role: impl.RolePeer, PolicyVersion: 3}
	if err := r.RegisterNeighbor(good); err != nil {
		t.Fatalf("RegisterNeighbor failed: %v", err)
	}
	if err := r.RegisterNeighbor(good); !errors.Is(err, impl.ErrNeighborExists) {
		t.Fatalf("duplicate error = %v, want ErrNeighborExists", err)
	}
	got, err := r.Neighbor(good.Addr)
	if err != nil {
		t.Fatalf("Neighbor failed: %v", err)
	}
	if got != good {
		t.Fatalf("Neighbor = %+v, want %+v", got, good)
	}
	if _, err := r.Neighbor("198.51.100.1"); !errors.Is(err, impl.ErrNeighborNotFound) {
		t.Fatalf("missing neighbor error = %v, want ErrNeighborNotFound", err)
	}
}

func TestNeighborBudgetAndGenerationCap(t *testing.T) {
	r := newLeakRouter(t, 2, 8, 4, 64, 4)
	if got := r.Generation(); got != 1 {
		t.Fatalf("initial generation = %d, want 1", got)
	}
	first := impl.Neighbor{Addr: "192.0.2.1", ASN: 65010, Role: impl.RoleUpstream, PolicyVersion: 1}
	second := impl.Neighbor{Addr: "192.0.2.2", ASN: 65020, Role: impl.RolePeer, PolicyVersion: 1}
	third := impl.Neighbor{Addr: "192.0.2.3", ASN: 65030, Role: impl.RoleDownstream, PolicyVersion: 1}
	if err := r.RegisterNeighbor(first); err != nil {
		t.Fatalf("RegisterNeighbor(first) failed: %v", err)
	}
	if err := r.RegisterNeighbor(second); err != nil {
		t.Fatalf("RegisterNeighbor(second) failed: %v", err)
	}
	if got := r.Generation(); got != 3 {
		t.Fatalf("generation after two registrations = %d, want 3", got)
	}
	if err := r.RegisterNeighbor(third); !errors.Is(err, impl.ErrOverBudget) {
		t.Fatalf("neighbor budget error = %v, want ErrOverBudget", err)
	}
	if err := r.RemoveNeighbor("198.51.100.9"); !errors.Is(err, impl.ErrNeighborNotFound) {
		t.Fatalf("missing removal error = %v, want ErrNeighborNotFound", err)
	}
	if err := r.RemoveNeighbor(first.Addr); err != nil {
		t.Fatalf("RemoveNeighbor failed: %v", err)
	}
	if got := r.Generation(); got != 4 {
		t.Fatalf("generation after removal = %d, want 4", got)
	}
	if err := r.RegisterNeighbor(third); !errors.Is(err, impl.ErrOverBudget) {
		t.Fatalf("generation cap error = %v, want ErrOverBudget", err)
	}
	if got := r.Stats().Neighbors; got != 1 {
		t.Fatalf("neighbor count = %d, want 1", got)
	}
}

func TestReloadAdvancesGeneration(t *testing.T) {
	r := newLeakRouter(t, 8, 8, 4, 64, 2)
	if got := r.Generation(); got != 1 {
		t.Fatalf("initial generation = %d, want 1", got)
	}
	withdrawn, err := r.Reload()
	if err != nil {
		t.Fatalf("Reload failed: %v", err)
	}
	if withdrawn != 0 {
		t.Fatalf("withdrawn = %d, want 0 on an empty registry", withdrawn)
	}
	if got := r.Generation(); got != 2 {
		t.Fatalf("generation after reload = %d, want 2", got)
	}
	if got := r.Stats().Generation; got != 2 {
		t.Fatalf("stats generation = %d, want 2", got)
	}
	if _, err := r.Reload(); !errors.Is(err, impl.ErrOverBudget) {
		t.Fatalf("generation budget error = %v, want ErrOverBudget", err)
	}
}

func TestReceiveRejectsUnknownNeighborAndBadRoute(t *testing.T) {
	r := newLeakRouter(t, 8, 8, 4, 64, 16)
	registerLeakBase(t, r)
	generation := r.Generation()
	if _, err := r.Receive("198.51.100.1", leakRoute(generation)); !errors.Is(err, impl.ErrNeighborNotFound) {
		t.Fatalf("unknown neighbor error = %v, want ErrNeighborNotFound", err)
	}
	if _, err := r.Receive("192.0.2.2", impl.Route{ASPath: []uint32{65020}, Generation: generation}); !errors.Is(err, impl.ErrInvalidRoute) {
		t.Fatalf("blank prefix error = %v, want ErrInvalidRoute", err)
	}
	if _, err := r.Receive("192.0.2.2", impl.Route{Prefix: "203.0.113.0/24", Generation: generation}); !errors.Is(err, impl.ErrInvalidRoute) {
		t.Fatalf("empty path error = %v, want ErrInvalidRoute", err)
	}
	if _, err := r.Receive("192.0.2.2", leakRoute(generation-1)); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("stale generation error = %v, want ErrStaleGeneration", err)
	}
	marked := leakRoute(generation)
	marked.LeakMarked = true
	if _, err := r.Receive("192.0.2.2", marked); !errors.Is(err, impl.ErrInvalidRoute) {
		t.Fatalf("marked route without source error = %v, want ErrInvalidRoute", err)
	}
}

func TestReceiveAcceptsUnmarkedRoute(t *testing.T) {
	r := newLeakRouter(t, 8, 8, 4, 64, 16)
	registerLeakBase(t, r)
	generation := r.Generation()
	verdict, err := r.Receive("192.0.2.2", leakRoute(generation))
	if err != nil {
		t.Fatalf("Receive failed: %v", err)
	}
	if !verdict.Accept || verdict.MarkLeak || verdict.Downgrade {
		t.Fatalf("verdict = %+v, want a plain acceptance", verdict)
	}
	if verdict.Generation != generation {
		t.Fatalf("verdict generation = %d, want %d", verdict.Generation, generation)
	}
	stats := r.Stats()
	if stats.Evaluations != 1 || stats.Accepted != 1 || stats.Rejected != 0 || stats.Markings != 0 {
		t.Fatalf("stats = %+v, want one acceptance without marking", stats)
	}
}

func TestReceiveMarkedRouteNeedsUpstreamTrust(t *testing.T) {
	r := newLeakRouter(t, 8, 8, 4, 64, 16)
	registerLeakBase(t, r)
	generation := r.Generation()
	trusted := leakRoute(generation)
	trusted.LeakMarked = true
	trusted.LeakSource = 65010
	verdict, err := r.Receive("192.0.2.2", trusted)
	if err != nil {
		t.Fatalf("Receive(trusted) failed: %v", err)
	}
	if !verdict.Accept || verdict.Downgrade {
		t.Fatalf("trusted verdict = %+v, want acceptance", verdict)
	}
	untrusted := leakRoute(generation)
	untrusted.LeakMarked = true
	untrusted.LeakSource = 65099
	verdict, err = r.Receive("192.0.2.2", untrusted)
	if !errors.Is(err, impl.ErrLeakDowngrade) {
		t.Fatalf("untrusted error = %v, want ErrLeakDowngrade", err)
	}
	if verdict.Accept || !verdict.Downgrade {
		t.Fatalf("untrusted verdict = %+v, want a downgrade", verdict)
	}
	if got := r.Stats().Rejected; got != 1 {
		t.Fatalf("rejected = %d, want 1", got)
	}
}

func TestPropagateDownstreamUnmarked(t *testing.T) {
	r := newLeakRouter(t, 8, 8, 4, 64, 16)
	registerLeakBase(t, r)
	generation := r.Generation()
	verdict, err := r.Propagate("192.0.2.3", "192.0.2.1", leakRoute(generation))
	if err != nil {
		t.Fatalf("Propagate failed: %v", err)
	}
	if !verdict.Accept || verdict.MarkLeak {
		t.Fatalf("verdict = %+v, want acceptance without a marker", verdict)
	}
	if got := r.Stats().Markings; got != 0 {
		t.Fatalf("markings = %d, want 0 for a downstream route", got)
	}
}

func TestPropagatePeerToPeerAddsMark(t *testing.T) {
	r := newLeakRouter(t, 8, 8, 4, 64, 16)
	registerLeakBase(t, r)
	generation := r.Generation()
	verdict, err := r.Propagate("192.0.2.2", "192.0.2.4", leakRoute(generation))
	if err != nil {
		t.Fatalf("Propagate failed: %v", err)
	}
	if !verdict.Accept || !verdict.MarkLeak {
		t.Fatalf("verdict = %+v, want acceptance with a marker", verdict)
	}
	if verdict.Generation != generation {
		t.Fatalf("verdict generation = %d, want %d", verdict.Generation, generation)
	}
	stats := r.Stats()
	if stats.Markings != 1 || stats.Evaluations != 1 {
		t.Fatalf("stats = %+v, want one marking from one evaluation", stats)
	}
}

func TestPropagateUpstreamToPeerAddsMark(t *testing.T) {
	r := newLeakRouter(t, 8, 8, 4, 64, 16)
	registerLeakBase(t, r)
	generation := r.Generation()
	verdict, err := r.Propagate("192.0.2.1", "192.0.2.2", leakRoute(generation))
	if err != nil {
		t.Fatalf("Propagate failed: %v", err)
	}
	if !verdict.Accept || !verdict.MarkLeak {
		t.Fatalf("verdict = %+v, want acceptance with a marker", verdict)
	}
	second, err := r.Propagate("192.0.2.3", "192.0.2.2", leakRoute(generation))
	if err != nil {
		t.Fatalf("Propagate(downstream) failed: %v", err)
	}
	if !second.Accept || second.MarkLeak {
		t.Fatalf("downstream verdict = %+v, want acceptance without a marker", second)
	}
	if got := r.Stats().Markings; got != 1 {
		t.Fatalf("markings = %d, want 1", got)
	}
}

func TestPropagateMarkedRouteOnlyDownstream(t *testing.T) {
	r := newLeakRouter(t, 8, 8, 4, 64, 16)
	registerLeakBase(t, r)
	generation := r.Generation()
	marked := leakRoute(generation)
	marked.LeakMarked = true
	marked.LeakSource = 65030
	verdict, err := r.Propagate("192.0.2.2", "192.0.2.3", marked)
	if err != nil {
		t.Fatalf("Propagate(downstream) failed: %v", err)
	}
	if !verdict.Accept || verdict.MarkLeak {
		t.Fatalf("downstream verdict = %+v, want plain acceptance", verdict)
	}
	if _, err := r.Propagate("192.0.2.1", "192.0.2.4", marked); !errors.Is(err, impl.ErrLeakBlocked) {
		t.Fatalf("peer propagation error = %v, want ErrLeakBlocked", err)
	}
	if _, err := r.Propagate("192.0.2.3", "192.0.2.1", marked); !errors.Is(err, impl.ErrLeakBlocked) {
		t.Fatalf("upstream propagation error = %v, want ErrLeakBlocked", err)
	}
	if got := r.Stats().Rejected; got != 2 {
		t.Fatalf("rejected = %d, want 2", got)
	}
}

func TestMarkingAndEvaluationBudgets(t *testing.T) {
	r := newLeakRouter(t, 8, 8, 2, 3, 16)
	registerLeakBase(t, r)
	generation := r.Generation()
	for i := 0; i < 2; i++ {
		verdict, err := r.Propagate("192.0.2.2", "192.0.2.4", leakRoute(generation))
		if err != nil {
			t.Fatalf("marking %d failed: %v", i, err)
		}
		if !verdict.MarkLeak {
			t.Fatalf("marking %d verdict = %+v, want a marker", i, verdict)
		}
	}
	verdict, err := r.Propagate("192.0.2.2", "192.0.2.4", leakRoute(generation))
	if !errors.Is(err, impl.ErrOverBudget) {
		t.Fatalf("marking budget error = %v, want ErrOverBudget", err)
	}
	if verdict.Accept || verdict.MarkLeak {
		t.Fatalf("over-budget verdict = %+v, want a rejection", verdict)
	}
	if got := r.Stats().Markings; got != 2 {
		t.Fatalf("markings = %d, want 2 at the limit", got)
	}
	r2 := newLeakRouter(t, 8, 8, 8, 2, 16)
	registerLeakBase(t, r2)
	generation2 := r2.Generation()
	for i := 0; i < 2; i++ {
		if _, err := r2.Propagate("192.0.2.3", "192.0.2.1", leakRoute(generation2)); err != nil {
			t.Fatalf("evaluation %d failed: %v", i, err)
		}
	}
	if _, err := r2.Propagate("192.0.2.3", "192.0.2.1", leakRoute(generation2)); !errors.Is(err, impl.ErrOverBudget) {
		t.Fatalf("evaluation budget error = %v, want ErrOverBudget", err)
	}
	if got := r2.Stats().Evaluations; got != 2 {
		t.Fatalf("evaluations = %d, want 2 at the limit", got)
	}
}

func TestCommitSingleWinnerConcurrently(t *testing.T) {
	r := newLeakRouter(t, 8, 8, 4, 64, 16)
	registerLeakBase(t, r)
	generation := r.Generation()
	route := leakRoute(generation)
	const workers = 16
	var wg sync.WaitGroup
	results := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := r.Commit("192.0.2.2", route)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	accepted, conflicts := 0, 0
	for err := range results {
		switch {
		case err == nil:
			accepted++
		case errors.Is(err, impl.ErrGenerationConflict):
			conflicts++
		default:
			t.Fatalf("unexpected commit error: %v", err)
		}
	}
	if accepted != 1 || conflicts != workers-1 {
		t.Fatalf("accepted = %d conflicts = %d, want one winner", accepted, conflicts)
	}
	published, ok := r.Lookup(route.Prefix)
	if !ok {
		t.Fatalf("Lookup(%s) missed the published route", route.Prefix)
	}
	if published.Generation != generation {
		t.Fatalf("published generation = %d, want %d", published.Generation, generation)
	}
	if n := len(r.Routes()); n != 1 {
		t.Fatalf("published routes = %d, want 1", n)
	}
	stats := r.Stats()
	if stats.Routes != 1 || stats.Accepted != 1 || stats.Rejected != workers-1 {
		t.Fatalf("stats = %+v, want one acceptance and %d rejections", stats, workers-1)
	}
}

func TestCommitRouteBudgetAndReplacement(t *testing.T) {
	r := newLeakRouter(t, 8, 2, 8, 64, 16)
	registerLeakBase(t, r)
	generation := r.Generation()
	first := impl.Route{Prefix: "203.0.113.0/24", ASPath: []uint32{65020}, Generation: generation}
	second := impl.Route{Prefix: "198.51.100.0/24", ASPath: []uint32{65020}, Generation: generation}
	third := impl.Route{Prefix: "192.0.2.128/25", ASPath: []uint32{65020}, Generation: generation}
	if _, err := r.Commit("192.0.2.2", first); err != nil {
		t.Fatalf("Commit(first) failed: %v", err)
	}
	if _, err := r.Commit("192.0.2.2", second); err != nil {
		t.Fatalf("Commit(second) failed: %v", err)
	}
	if _, err := r.Commit("192.0.2.2", third); !errors.Is(err, impl.ErrOverBudget) {
		t.Fatalf("route budget error = %v, want ErrOverBudget", err)
	}
	if _, ok := r.Lookup(third.Prefix); ok {
		t.Fatalf("over-budget prefix %s was published", third.Prefix)
	}
	extra := impl.Neighbor{Addr: "192.0.2.5", ASN: 65050, Role: impl.RolePeer, PolicyVersion: 1}
	if err := r.RegisterNeighbor(extra); err != nil {
		t.Fatalf("RegisterNeighbor failed: %v", err)
	}
	replacement := impl.Route{Prefix: first.Prefix, ASPath: []uint32{65020, 65050}, Generation: r.Generation()}
	if _, err := r.Commit("192.0.2.2", replacement); err != nil {
		t.Fatalf("replacement commit failed: %v", err)
	}
	published, ok := r.Lookup(first.Prefix)
	if !ok {
		t.Fatalf("replacement missing for %s", first.Prefix)
	}
	if len(published.ASPath) != 2 || published.ASPath[1] != 65050 {
		t.Fatalf("published path = %v, want the replacement path", published.ASPath)
	}
	if n := len(r.Routes()); n != 2 {
		t.Fatalf("published routes = %d, want 2", n)
	}
	if got := r.Stats().Routes; got != 2 {
		t.Fatalf("stats routes = %d, want 2", got)
	}
}

func TestReloadWithdrawsStaleTrust(t *testing.T) {
	r := newLeakRouter(t, 8, 8, 4, 64, 16)
	registerLeakBase(t, r)
	generation := r.Generation()
	marked := leakRoute(generation)
	marked.LeakMarked = true
	marked.LeakSource = 65010
	if _, err := r.Commit("192.0.2.2", marked); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	if _, ok := r.Lookup(marked.Prefix); !ok {
		t.Fatalf("route %s was not published", marked.Prefix)
	}
	if err := r.RemoveNeighbor("192.0.2.1"); err != nil {
		t.Fatalf("RemoveNeighbor failed: %v", err)
	}
	withdrawn, err := r.Reload()
	if err != nil {
		t.Fatalf("Reload failed: %v", err)
	}
	if withdrawn != 1 {
		t.Fatalf("withdrawn = %d, want 1", withdrawn)
	}
	if _, ok := r.Lookup(marked.Prefix); ok {
		t.Fatalf("route %s survived a lost leak source", marked.Prefix)
	}
	if n := len(r.Routes()); n != 0 {
		t.Fatalf("published routes = %d, want 0", n)
	}
	if got := r.Stats().Routes; got != 0 {
		t.Fatalf("stats routes = %d, want 0", got)
	}
	if got := r.Stats().Rejected; got < 1 {
		t.Fatalf("rejected = %d, want at least 1", got)
	}
	if n, err := r.Reload(); err != nil || n != 0 {
		t.Fatalf("second Reload = (%d, %v), want (0, nil)", n, err)
	}
}

func TestSnapshotRestorePreservesState(t *testing.T) {
	r := newLeakRouter(t, 8, 8, 4, 64, 16)
	registerLeakBase(t, r)
	generation := r.Generation()
	if _, err := r.Commit("192.0.2.2", leakRoute(generation)); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewRouteLeakOtc(impl.RouteLeakConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Config() != r.Config() {
		t.Fatalf("restored Config = %+v, want %+v", restored.Config(), r.Config())
	}
	if got := restored.Generation(); got != generation {
		t.Fatalf("restored generation = %d, want %d", got, generation)
	}
	if got := restored.Stats().Neighbors; got != 4 {
		t.Fatalf("restored neighbors = %d, want 4", got)
	}
	route, ok := restored.Lookup("203.0.113.0/24")
	if !ok || route.Generation != generation {
		t.Fatalf("restored route = %+v found=%v", route, ok)
	}
	if _, err := restored.Neighbor("192.0.2.1"); err != nil {
		t.Fatalf("restored neighbor lookup failed: %v", err)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := restored.Lookup("203.0.113.0/24"); !ok {
		t.Fatalf("state lost after a rejected restore")
	}
	if got := restored.Stats().Routes; got != 1 {
		t.Fatalf("restored stats routes = %d, want 1", got)
	}
}
