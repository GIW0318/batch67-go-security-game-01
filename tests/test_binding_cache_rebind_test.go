package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-binding-cache-rebind"
)

func testRouterConfig() impl.RouterConfig {
	return impl.RouterConfig{
		MaxBindings:  128,
		MaxPending:   4,
		ExpireBudget: 4,
	}
}

func newRouter(t *testing.T, cfg impl.RouterConfig) *impl.TopicBindingRouter {
	t.Helper()
	router := impl.NewTopicBindingRouter(cfg)
	if router == nil {
		t.Fatal("NewTopicBindingRouter returned nil")
	}
	return router
}

func mustBind(t *testing.T, router *impl.TopicBindingRouter, queue, pattern string) impl.BindReceipt {
	t.Helper()
	receipt, err := router.Bind(queue, pattern)
	if err != nil {
		t.Fatalf("Bind(%s, %s): %v", queue, pattern, err)
	}
	return receipt
}

func mustRoute(t *testing.T, router *impl.TopicBindingRouter, key string) impl.RouteReport {
	t.Helper()
	report, err := router.Route(key)
	if err != nil {
		t.Fatalf("Route(%s): %v", key, err)
	}
	return report
}

func mustBeginRebind(t *testing.T, router *impl.TopicBindingRouter, queue, pattern string) impl.RebindToken {
	t.Helper()
	token, err := router.BeginRebind(queue, pattern)
	if err != nil {
		t.Fatalf("BeginRebind(%s, %s): %v", queue, pattern, err)
	}
	return token
}

func TestNewRouterStartsEmpty(t *testing.T) {
	cfg := testRouterConfig()
	router := newRouter(t, cfg)
	if got := router.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := router.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh router", got)
	}
	if got := router.TableVersion(); got != 0 {
		t.Fatalf("TableVersion() = %d, want 0", got)
	}
	if got := router.BindingCount(); got != 0 {
		t.Fatalf("BindingCount() = %d, want 0", got)
	}
	if got := router.QueueCount(); got != 0 {
		t.Fatalf("QueueCount() = %d, want 0", got)
	}
	if got := router.PatternCount(); got != 0 {
		t.Fatalf("PatternCount() = %d, want 0", got)
	}
	if got := router.CacheSize(); got != 0 {
		t.Fatalf("CacheSize() = %d, want 0", got)
	}
	if got := router.PendingRebinds(); got != 0 {
		t.Fatalf("PendingRebinds() = %d, want 0", got)
	}
	if got := router.CachedKeys(); len(got) != 0 {
		t.Fatalf("CachedKeys() = %+v, want none", got)
	}
	if _, ok := router.Binding("q1"); ok {
		t.Fatal("Binding reported a queue that was never bound")
	}
	if got := router.Bindings(); len(got) != 0 {
		t.Fatalf("Bindings() = %+v, want none", got)
	}
	if got := router.BindingVersion("q1"); got != 0 {
		t.Fatalf("BindingVersion(q1) = %d, want 0", got)
	}
	if got := router.QueuesFor("order.*"); len(got) != 0 {
		t.Fatalf("QueuesFor(order.*) = %+v, want none", got)
	}
	stats := router.Stats()
	if stats.Bindings != 0 || stats.Routes != 0 || stats.Matches != 0 || stats.Cached != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty router at generation 1", stats)
	}
	audit := router.Audit()
	if !audit.Consistent || audit.Bindings != 0 || audit.Queues != 0 || audit.Cached != 0 || audit.Generation != 1 {
		t.Fatalf("Audit() = %+v, want a consistent empty router", audit)
	}
	receipt := mustBind(t, router, "q1", "order.*")
	if receipt.Queue != "q1" || receipt.Pattern != "order.*" || receipt.Version != 1 || receipt.Bindings != 1 {
		t.Fatalf("Bind(q1, order.*) = %+v, want version 1", receipt)
	}
	if got := router.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after the first binding", got)
	}
	if got := router.TableVersion(); got != 1 {
		t.Fatalf("TableVersion() = %d, want 1 after the first binding", got)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testRouterConfig()
	router := newRouter(t, cfg)
	mustBind(t, router, "q1", "order.*")
	mustBind(t, router, "q2", "refund.*")
	mustRoute(t, router, "order.new")
	wider := cfg
	wider.MaxBindings = 256
	wider.ExpireBudget = 8
	if err := router.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := router.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := router.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after two bindings and one configuration", got)
	}
	if got := router.BindingCount(); got != 2 {
		t.Fatalf("BindingCount() = %d, want the two existing bindings", got)
	}
	if got := router.TableVersion(); got != 2 {
		t.Fatalf("TableVersion() = %d, want 2; configuration must not rewrite the table", got)
	}
	stored, ok := router.Binding("q1")
	if !ok || stored.Pattern != "order.*" || stored.Version != 1 {
		t.Fatalf("Binding(q1) = %+v/%v, want the original binding", stored, ok)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testRouterConfig()
	router := newRouter(t, cfg)
	cases := []struct {
		name string
		cfg  impl.RouterConfig
	}{
		{"zero bindings", impl.RouterConfig{MaxBindings: 0, MaxPending: 2, ExpireBudget: 2}},
		{"negative pending", impl.RouterConfig{MaxBindings: 2, MaxPending: -1, ExpireBudget: 2}},
		{"zero expiry budget", impl.RouterConfig{MaxBindings: 2, MaxPending: 2, ExpireBudget: 0}},
	}
	for _, testCase := range cases {
		if err := router.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := router.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := router.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	mustBind(t, router, "q1", "order.*")
	mustBind(t, router, "q2", "refund.*")
	below := cfg
	below.MaxBindings = 1
	if err := router.Configure(below); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the binding population = %v, want ErrInvalidArgument", err)
	}
	if got := router.Generation(); got != 3 {
		t.Fatalf("Generation() after the rejected shrink = %d, want 3", got)
	}
	tight := cfg
	tight.MaxPending = 2
	tight.ExpireBudget = 1
	if err := router.Configure(tight); err != nil {
		t.Fatalf("Configure with smaller budgets: %v", err)
	}
	if got := router.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := router.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after one accepted configuration", got)
	}
}

func TestBindAndRoute(t *testing.T) {
	router := newRouter(t, testRouterConfig())
	mustBind(t, router, "q1", "order.*")
	mustBind(t, router, "q2", "refund.*")
	first := mustRoute(t, router, "order.new")
	if len(first.Queues) != 1 || first.Queues[0] != "q1" || first.Matches != 1 || first.Bindings != 2 || first.CacheHit {
		t.Fatalf("Route(order.new) = %+v, want q1 after examining two bindings", first)
	}
	second := mustRoute(t, router, "refund.1")
	if len(second.Queues) != 1 || second.Queues[0] != "q2" || second.Matches != 1 {
		t.Fatalf("Route(refund.1) = %+v, want q2", second)
	}
	empty := mustRoute(t, router, "other.key")
	if len(empty.Queues) != 0 || empty.Matches != 0 || empty.Bindings != 2 {
		t.Fatalf("Route(other.key) = %+v, want no matches after examining two bindings", empty)
	}
	cached := mustRoute(t, router, "order.new")
	if !cached.CacheHit || cached.Bindings != 0 || len(cached.Queues) != 1 || cached.Queues[0] != "q1" {
		t.Fatalf("second Route(order.new) = %+v, want the cached q1 decision", cached)
	}
	if got := router.CacheSize(); got != 3 {
		t.Fatalf("CacheSize() = %d, want three cached decisions", got)
	}
	if got := router.CachedKeys(); len(got) != 3 || got[0] != "order.new" || got[1] != "other.key" || got[2] != "refund.1" {
		t.Fatalf("CachedKeys() = %+v, want the three keys in ascending order", got)
	}
	stats := router.Stats()
	if stats.Routes != 4 || stats.Matches != 3 || stats.Misses != 1 || stats.CacheHits != 1 {
		t.Fatalf("Stats() = %+v, want four routes, three matches and one cache hit", stats)
	}
}

func TestRouteCacheHits(t *testing.T) {
	router := newRouter(t, testRouterConfig())
	mustBind(t, router, "q1", "order.*")
	mustBind(t, router, "q2", "order.*")
	first := mustRoute(t, router, "order.new")
	if len(first.Queues) != 2 || first.Queues[0] != "q1" || first.Queues[1] != "q2" || first.Bindings != 2 || first.Matches != 2 {
		t.Fatalf("Route = %+v, want both queues in ascending order", first)
	}
	second := mustRoute(t, router, "order.new")
	if !second.CacheHit || second.Bindings != 0 || second.Matches != 2 {
		t.Fatalf("cached Route = %+v, want two matches without examining bindings", second)
	}
	mustBind(t, router, "q3", "order.*")
	third := mustRoute(t, router, "order.new")
	if third.CacheHit || third.Bindings != 3 || len(third.Queues) != 3 || third.Queues[2] != "q3" {
		t.Fatalf("Route after a new binding = %+v, want the fresh three-queue decision", third)
	}
	stats := router.Stats()
	if stats.Routes != 3 || stats.Matches != 7 || stats.CacheHits != 1 || stats.Misses != 0 {
		t.Fatalf("Stats() = %+v, want seven matches and one cache hit", stats)
	}
}

func TestTwoPhaseRebindCommitsOnce(t *testing.T) {
	router := newRouter(t, testRouterConfig())
	mustBind(t, router, "q1", "order.*")
	token := mustBeginRebind(t, router, "q1", "order.v2.*")
	if token.Queue != "q1" || token.Pattern != "order.v2.*" || token.Version != 1 || token.Generation != 2 {
		t.Fatalf("BeginRebind = %+v, want the version 1 binding at generation 2", token)
	}
	if got := router.PendingRebinds(); got != 1 {
		t.Fatalf("PendingRebinds() = %d, want 1", got)
	}
	if got := router.TableVersion(); got != 1 {
		t.Fatalf("TableVersion() = %d, want 1 while the rebind is only prepared", got)
	}
	stored, ok := router.Binding("q1")
	if !ok || stored.Pattern != "order.*" || stored.Version != 1 {
		t.Fatalf("Binding(q1) while prepared = %+v/%v, want the old binding", stored, ok)
	}
	if _, err := router.BeginRebind("q1", "order.v3.*"); !errors.Is(err, impl.ErrRebindOpen) {
		t.Fatalf("duplicate BeginRebind = %v, want ErrRebindOpen", err)
	}
	receipt, err := router.CommitRebind(token)
	if err != nil {
		t.Fatalf("CommitRebind: %v", err)
	}
	if receipt.Queue != "q1" || receipt.Pattern != "order.v2.*" || receipt.Version != 2 || receipt.Bindings != 1 {
		t.Fatalf("CommitRebind = %+v, want version 2 of the q1 binding", receipt)
	}
	if got := router.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after the accepted rebind", got)
	}
	if got := router.TableVersion(); got != 2 {
		t.Fatalf("TableVersion() = %d, want 2 after the accepted rebind", got)
	}
	matched := mustRoute(t, router, "order.v2.a")
	if len(matched.Queues) != 1 || matched.Queues[0] != "q1" {
		t.Fatalf("Route(order.v2.a) = %+v, want q1", matched)
	}
	stale := mustRoute(t, router, "order.new")
	if len(stale.Queues) != 0 || stale.Matches != 0 {
		t.Fatalf("Route(order.new) = %+v, want the old pattern to stop matching", stale)
	}
	if _, err := router.CommitRebind(token); !errors.Is(err, impl.ErrRebindMissing) {
		t.Fatalf("repeated CommitRebind = %v, want ErrRebindMissing", err)
	}
	if _, err := router.BeginRebind("q9", "order.*"); !errors.Is(err, impl.ErrBindingMissing) {
		t.Fatalf("BeginRebind for an unbound queue = %v, want ErrBindingMissing", err)
	}
	if _, err := router.BeginRebind("q1", "order.v4.*x"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginRebind with an invalid pattern = %v, want ErrInvalidArgument", err)
	}
	aborted := mustBeginRebind(t, router, "q1", "order.v3.*")
	if err := router.AbortRebind(aborted); err != nil {
		t.Fatalf("AbortRebind: %v", err)
	}
	if _, err := router.CommitRebind(aborted); !errors.Is(err, impl.ErrRebindMissing) {
		t.Fatalf("CommitRebind after the abort = %v, want ErrRebindMissing", err)
	}
	stats := router.Stats()
	if stats.Prepared != 2 || stats.Rejected != 5 || stats.Bindings != 1 {
		t.Fatalf("Stats() = %+v, want two preparations and five rejections", stats)
	}
}

func TestUnbindRemovesBinding(t *testing.T) {
	router := newRouter(t, testRouterConfig())
	mustBind(t, router, "q1", "order.*")
	mustBind(t, router, "q2", "refund.*")
	receipt, err := router.Unbind("q1")
	if err != nil {
		t.Fatalf("Unbind: %v", err)
	}
	if receipt.Queue != "q1" || receipt.Pattern != "order.*" || receipt.Bindings != 1 {
		t.Fatalf("Unbind(q1) = %+v, want the removed order binding", receipt)
	}
	if _, ok := router.Binding("q1"); ok {
		t.Fatal("Binding(q1) still reports the unbound queue")
	}
	if got := router.BindingCount(); got != 1 {
		t.Fatalf("BindingCount() = %d, want 1", got)
	}
	if got := router.QueuesFor("order.*"); len(got) != 0 {
		t.Fatalf("QueuesFor(order.*) = %+v, want none", got)
	}
	if _, err := router.Unbind("q1"); !errors.Is(err, impl.ErrBindingMissing) {
		t.Fatalf("repeated Unbind = %v, want ErrBindingMissing", err)
	}
	rebound := mustBind(t, router, "q3", "order.*")
	if rebound.Version != 3 {
		t.Fatalf("Bind(q3) = %+v, want the next binding version", rebound)
	}
	fresh := mustRoute(t, router, "order.fresh")
	if len(fresh.Queues) != 1 || fresh.Queues[0] != "q3" {
		t.Fatalf("Route(order.fresh) = %+v, want only q3", fresh)
	}
	if got := router.Generation(); got != 5 {
		t.Fatalf("Generation() = %d, want 5 after bind, bind, unbind and bind", got)
	}
	stats := router.Stats()
	if stats.Rejected != 1 || stats.Bindings != 2 {
		t.Fatalf("Stats() = %+v, want one rejection and two bindings", stats)
	}
}

func TestBindRejectsInvalidInput(t *testing.T) {
	router := newRouter(t, testRouterConfig())
	if _, err := router.Bind("", "order.*"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Bind with an empty queue = %v, want ErrInvalidArgument", err)
	}
	if _, err := router.Bind("q1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Bind with an empty pattern = %v, want ErrInvalidArgument", err)
	}
	if _, err := router.Bind("q1", "order.*.x"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Bind with a star in the middle = %v, want ErrInvalidArgument", err)
	}
	if _, err := router.Bind("q1", "ord*er"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Bind with an inner star = %v, want ErrInvalidArgument", err)
	}
	mustBind(t, router, "q1", "order.*")
	if _, err := router.Bind("q1", "refund.*"); !errors.Is(err, impl.ErrBindingExists) {
		t.Fatalf("Bind for a bound queue = %v, want ErrBindingExists", err)
	}
	if _, err := router.Route(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Route with an empty key = %v, want ErrInvalidArgument", err)
	}
	if got := router.BindingCount(); got != 1 {
		t.Fatalf("BindingCount() = %d, want 1", got)
	}
	if got := router.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want only the accepted bind to advance it", got)
	}
	stats := router.Stats()
	if stats.Rejected != 6 || stats.Bindings != 1 {
		t.Fatalf("Stats() = %+v, want six rejections", stats)
	}
}

func TestUnknownQueueOperationsRejected(t *testing.T) {
	router := newRouter(t, testRouterConfig())
	if _, err := router.Unbind("q9"); !errors.Is(err, impl.ErrBindingMissing) {
		t.Fatalf("Unbind of an unknown queue = %v, want ErrBindingMissing", err)
	}
	if _, err := router.BeginRebind("q9", "order.*"); !errors.Is(err, impl.ErrBindingMissing) {
		t.Fatalf("BeginRebind for an unknown queue = %v, want ErrBindingMissing", err)
	}
	if _, err := router.CommitRebind(impl.RebindToken{}); !errors.Is(err, impl.ErrRebindMissing) {
		t.Fatalf("CommitRebind of an unknown token = %v, want ErrRebindMissing", err)
	}
	if err := router.AbortRebind(impl.RebindToken{}); !errors.Is(err, impl.ErrRebindMissing) {
		t.Fatalf("AbortRebind of an unknown token = %v, want ErrRebindMissing", err)
	}
	mustBind(t, router, "q1", "order.*")
	token := mustBeginRebind(t, router, "q1", "order.v2.*")
	unknown := token
	unknown.ID = "nope"
	if _, err := router.CommitRebind(unknown); !errors.Is(err, impl.ErrRebindMissing) {
		t.Fatalf("CommitRebind with an unknown token identifier = %v, want ErrRebindMissing", err)
	}
	if err := router.AbortRebind(unknown); !errors.Is(err, impl.ErrRebindMissing) {
		t.Fatalf("AbortRebind with an unknown token identifier = %v, want ErrRebindMissing", err)
	}
	if got := router.PendingRebinds(); got != 1 {
		t.Fatalf("PendingRebinds() = %d, want the real preparation untouched", got)
	}
	stats := router.Stats()
	if stats.Rejected != 6 || stats.Prepared != 1 {
		t.Fatalf("Stats() = %+v, want six rejections and one preparation", stats)
	}
}

func TestPendingRebindBudget(t *testing.T) {
	cfg := testRouterConfig()
	cfg.MaxPending = 2
	router := newRouter(t, cfg)
	mustBind(t, router, "q1", "order.*")
	mustBind(t, router, "q2", "refund.*")
	mustBind(t, router, "q3", "billing.*")
	first := mustBeginRebind(t, router, "q1", "order.v2.*")
	second := mustBeginRebind(t, router, "q2", "refund.v2.*")
	if got := router.PendingRebinds(); got != 2 {
		t.Fatalf("PendingRebinds() = %d, want 2", got)
	}
	if _, err := router.BeginRebind("q3", "billing.v2.*"); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("BeginRebind beyond the ceiling = %v, want ErrPendingLimit", err)
	}
	if err := router.AbortRebind(first); err != nil {
		t.Fatalf("AbortRebind: %v", err)
	}
	third := mustBeginRebind(t, router, "q3", "billing.v2.*")
	if _, err := router.CommitRebind(second); err != nil {
		t.Fatalf("CommitRebind(q2): %v", err)
	}
	if _, err := router.CommitRebind(third); err != nil {
		t.Fatalf("CommitRebind(q3): %v", err)
	}
	first = mustBeginRebind(t, router, "q1", "order.v2.*")
	if _, err := router.CommitRebind(first); err != nil {
		t.Fatalf("CommitRebind(q1): %v", err)
	}
	if got := router.PendingRebinds(); got != 0 {
		t.Fatalf("PendingRebinds() = %d, want 0", got)
	}
	if stored, ok := router.Binding("q1"); !ok || stored.Pattern != "order.v2.*" || stored.Version != 6 {
		t.Fatalf("Binding(q1) = %+v/%v, want version 6", stored, ok)
	}
	if stored, ok := router.Binding("q2"); !ok || stored.Version != 4 {
		t.Fatalf("Binding(q2) = %+v/%v, want version 4", stored, ok)
	}
	stats := router.Stats()
	if stats.Prepared != 4 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want four preparations and one rejection", stats)
	}
}

func TestBindingCapacity(t *testing.T) {
	cfg := testRouterConfig()
	cfg.MaxBindings = 2
	router := newRouter(t, cfg)
	mustBind(t, router, "q1", "order.*")
	mustBind(t, router, "q2", "refund.*")
	if _, err := router.Bind("q3", "billing.*"); !errors.Is(err, impl.ErrBindingLimit) {
		t.Fatalf("Bind beyond the binding ceiling = %v, want ErrBindingLimit", err)
	}
	if got := router.BindingCount(); got != 2 {
		t.Fatalf("BindingCount() = %d, want 2", got)
	}
	if _, err := router.Unbind("q1"); err != nil {
		t.Fatalf("Unbind: %v", err)
	}
	third := mustBind(t, router, "q3", "billing.*")
	if third.Version != 3 || third.Bindings != 2 {
		t.Fatalf("Bind after freeing a slot = %+v, want version 3 over two bindings", third)
	}
	if got := router.BindingCount(); got != 2 {
		t.Fatalf("BindingCount() = %d, want 2", got)
	}
	stats := router.Stats()
	if stats.Rejected != 1 || stats.Bindings != 2 {
		t.Fatalf("Stats() = %+v, want one rejection and two bindings", stats)
	}
}

func TestExpireStaysWithinBudget(t *testing.T) {
	cfg := testRouterConfig()
	cfg.MaxBindings = 8
	cfg.ExpireBudget = 2
	router := newRouter(t, cfg)
	mustBind(t, router, "q1", "order.*")
	mustBind(t, router, "q2", "refund.*")
	mustBind(t, router, "q3", "billing.*")
	for i := 0; i < 4; i++ {
		mustRoute(t, router, fmt.Sprintf("key-%d", i))
	}
	if got := router.CacheSize(); got != 4 {
		t.Fatalf("CacheSize() = %d, want four decisions", got)
	}
	mustBind(t, router, "q4", "audit.*")
	first, err := router.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if first.Examined != 2 || first.Expired != 2 || first.Remaining != 2 || first.BudgetLeft != 0 {
		t.Fatalf("first Expire = %+v, want two of four stale decisions removed", first)
	}
	if first.Generation != 6 {
		t.Fatalf("first Expire generation = %d, want 6", first.Generation)
	}
	second, err := router.Expire()
	if err != nil {
		t.Fatalf("second Expire: %v", err)
	}
	if second.Examined != 2 || second.Expired != 2 || second.Remaining != 0 || second.BudgetLeft != 0 {
		t.Fatalf("second Expire = %+v, want the last two decisions removed", second)
	}
	third, err := router.Expire()
	if err != nil {
		t.Fatalf("third Expire: %v", err)
	}
	if third.Examined != 0 || third.Expired != 0 || third.Remaining != 0 || third.BudgetLeft != 2 || third.Generation != 7 {
		t.Fatalf("third Expire = %+v, want an empty pass at generation 7", third)
	}
	stats := router.Stats()
	if stats.Cached != 0 || stats.Expired != 4 || stats.Bindings != 4 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want four expired decisions", stats)
	}
}

func TestSnapshotRoundTripKeepsBindings(t *testing.T) {
	cfg := testRouterConfig()
	router := newRouter(t, cfg)
	mustBind(t, router, "q1", "order.*")
	mustBind(t, router, "q2", "refund.*")
	mustRoute(t, router, "order.new")
	data, err := router.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewTopicBindingRouter(impl.RouterConfig{
		MaxBindings:  2,
		MaxPending:   1,
		ExpireBudget: 1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 3 {
		t.Fatalf("Generation() after restore = %d, want 3", got)
	}
	if got := fresh.TableVersion(); got != 2 {
		t.Fatalf("TableVersion() after restore = %d, want 2", got)
	}
	if got := fresh.BindingCount(); got != 2 {
		t.Fatalf("BindingCount() after restore = %d, want 2", got)
	}
	if stored, ok := fresh.Binding("q1"); !ok || stored.Pattern != "order.*" || stored.Version != 1 {
		t.Fatalf("Binding(q1) after restore = %+v/%v, want the original binding", stored, ok)
	}
	if got := fresh.Bindings(); len(got) != 2 || got[0].Queue != "q1" || got[1].Queue != "q2" {
		t.Fatalf("Bindings() after restore = %+v, want q1 and q2", got)
	}
	if got := fresh.QueuesFor("refund.*"); len(got) != 1 || got[0] != "q2" {
		t.Fatalf("QueuesFor(refund.*) after restore = %+v, want q2", got)
	}
	matched := mustRoute(t, fresh, "order.new")
	if len(matched.Queues) != 1 || matched.Queues[0] != "q1" || matched.Matches != 1 {
		t.Fatalf("Route(order.new) after restore = %+v, want q1", matched)
	}
	third := mustBind(t, fresh, "q3", "billing.*")
	if third.Version != 3 || third.Generation != 4 {
		t.Fatalf("Bind after restore = %+v, want version 3 at generation 4", third)
	}
	billed := mustRoute(t, fresh, "billing.1")
	if len(billed.Queues) != 1 || billed.Queues[0] != "q3" {
		t.Fatalf("Route(billing.1) after restore = %+v, want q3", billed)
	}
	token := mustBeginRebind(t, fresh, "q1", "order.v2.*")
	if token.Version != 1 {
		t.Fatalf("BeginRebind(q1) after restore = %+v, want the restored binding version", token)
	}
	rebound, err := fresh.CommitRebind(token)
	if err != nil {
		t.Fatalf("CommitRebind after restore: %v", err)
	}
	if rebound.Version != 4 || rebound.Pattern != "order.v2.*" {
		t.Fatalf("CommitRebind after restore = %+v, want version 4 with the new pattern", rebound)
	}
}

func TestRestoreRejectsBadPayload(t *testing.T) {
	router := newRouter(t, testRouterConfig())
	mustBind(t, router, "q1", "order.*")
	mustRoute(t, router, "order.new")
	good, err := router.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-router-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := router.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		stored, ok := router.Binding("q1")
		if !ok || stored.Pattern != "order.*" {
			t.Fatalf("Binding(q1) after rejected payload %d = %+v/%v, want the live binding", i, stored, ok)
		}
		if got := router.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
		matched := mustRoute(t, router, "order.new")
		if len(matched.Queues) != 1 || matched.Queues[0] != "q1" {
			t.Fatalf("Route after rejected payload %d = %+v, want the live binding", i, matched)
		}
	}
	mustBind(t, router, "q2", "refund.*")
	if got := router.BindingCount(); got != 2 {
		t.Fatalf("BindingCount() = %d, want the live binding plus q2", got)
	}
}

func TestParallelBindAndRoute(t *testing.T) {
	cfg := testRouterConfig()
	cfg.MaxBindings = 16
	router := newRouter(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			queue := fmt.Sprintf("queue-%d", index)
			pattern := fmt.Sprintf("topic-%d.*", index)
			key := fmt.Sprintf("topic-%d.event", index)
			if _, err := router.Bind(queue, pattern); err != nil {
				failures <- fmt.Errorf("Bind(%s): %w", queue, err)
				return
			}
			report, err := router.Route(key)
			if err != nil {
				failures <- fmt.Errorf("Route(%s): %w", key, err)
				return
			}
			if len(report.Queues) != 1 || report.Queues[0] != queue {
				failures <- fmt.Errorf("Route(%s) = %+v, want %s", key, report.Queues, queue)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel binding: %v", err)
	}
	if got := router.BindingCount(); got != workers {
		t.Fatalf("BindingCount() = %d, want %d", got, workers)
	}
	versions := make(map[uint64]struct{}, workers)
	for i := 0; i < workers; i++ {
		queue := fmt.Sprintf("queue-%d", i)
		stored, ok := router.Binding(queue)
		if !ok {
			t.Fatalf("Binding(%s) is missing", queue)
		}
		versions[stored.Version] = struct{}{}
		matched := mustRoute(t, router, fmt.Sprintf("topic-%d.event", i))
		if len(matched.Queues) != 1 || matched.Queues[0] != queue {
			t.Fatalf("Route(topic-%d.event) = %+v, want %s", i, matched, queue)
		}
	}
	if len(versions) != workers {
		t.Fatalf("binding versions %v, want %d distinct versions", versions, workers)
	}
	stats := router.Stats()
	if stats.Bindings != workers || stats.Rejected != 0 || stats.Matches < int64(workers) {
		t.Fatalf("Stats() = %+v, want %d bindings and no rejections", stats, workers)
	}
}
