package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-pmtu-cache-probe"
)

func testProberConfig() impl.ProberConfig {
	return impl.ProberConfig{
		MaxPaths:     8,
		ProbeBudget:  4,
		ExpireBudget: 2,
	}
}

func newMtuCache(t *testing.T, paths, baseline int, cfg impl.ProberConfig) *impl.PathMtuCache {
	t.Helper()
	cache := impl.NewPathMtuCache(paths, baseline, cfg)
	if cache == nil {
		t.Fatal("NewPathMtuCache returned nil")
	}
	return cache
}

func mustBeginProbe(t *testing.T, cache *impl.PathMtuCache, path int) impl.ProbeTicket {
	t.Helper()
	ticket, err := cache.BeginProbe(path)
	if err != nil {
		t.Fatalf("BeginProbe(%d): %v", path, err)
	}
	return ticket
}

func mustFinishProbe(t *testing.T, cache *impl.PathMtuCache, ticket impl.ProbeTicket, mtu int) {
	t.Helper()
	if err := cache.FinishProbe(ticket, mtu); err != nil {
		t.Fatalf("FinishProbe(%d, %d): %v", ticket.Path, mtu, err)
	}
}

func TestNewCacheStartsEmpty(t *testing.T) {
	cfg := testProberConfig()
	cache := newMtuCache(t, 3, 1500, cfg)
	if got := cache.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := cache.Baseline(); got != 1500 {
		t.Fatalf("Baseline() = %d, want 1500", got)
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh cache", got)
	}
	if got := cache.PathCount(); got != 3 {
		t.Fatalf("PathCount() = %d, want 3", got)
	}
	states := cache.PathStates()
	if len(states) != 3 {
		t.Fatalf("PathStates() = %+v, want three paths", states)
	}
	for _, state := range states {
		if state.State != impl.MtuStateUnknown || state.MTU != 1500 || state.RouteGeneration != 1 || state.ConfirmedAt != 0 {
			t.Fatalf("path %d = %+v, want an unknown path at the baseline", state.Path, state)
		}
	}
	if _, ok := cache.PathState(9); ok {
		t.Fatal("PathState reported a path that was never registered")
	}
	if got, ok := cache.RouteGeneration(1); !ok || got != 1 {
		t.Fatalf("RouteGeneration(1) = %d/%v, want 1", got, ok)
	}
	if got, ok := cache.MTUOf(1); !ok || got != 1500 {
		t.Fatalf("MTUOf(1) = %d/%v, want the baseline", got, ok)
	}
	if got := cache.PendingProbes(); got != 0 {
		t.Fatalf("PendingProbes() = %d, want 0", got)
	}
	if got := cache.Blackholes(); got != 0 {
		t.Fatalf("Blackholes() = %d, want 0", got)
	}
	stats := cache.Stats()
	if stats.Paths != 3 || stats.Ready != 0 || stats.Probing != 0 || stats.Probes != 0 || stats.Confirmed != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty cache at generation 1", stats)
	}
	audit, err := cache.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Paths != 3 || audit.Ready != 0 || audit.Probing != 0 || audit.Pending != 0 {
		t.Fatalf("Audit() = %+v, want a consistent empty cache", audit)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testProberConfig()
	cache := newMtuCache(t, 3, 1500, cfg)
	wider := impl.ProberConfig{MaxPaths: 12, ProbeBudget: 6, ExpireBudget: 4}
	if err := cache.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := cache.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := cache.PathCount(); got != 3 {
		t.Fatalf("PathCount() = %d, want the three existing paths", got)
	}
	for _, state := range cache.PathStates() {
		if state.State != impl.MtuStateUnknown || state.MTU != 1500 {
			t.Fatalf("path %d after configuration = %+v, want an unknown path at the baseline", state.Path, state)
		}
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testProberConfig()
	cache := newMtuCache(t, 3, 1500, cfg)
	cases := []struct {
		name string
		cfg  impl.ProberConfig
	}{
		{"zero paths", impl.ProberConfig{MaxPaths: 0, ProbeBudget: 4, ExpireBudget: 2}},
		{"zero probes", impl.ProberConfig{MaxPaths: 8, ProbeBudget: 0, ExpireBudget: 2}},
		{"zero expire", impl.ProberConfig{MaxPaths: 8, ProbeBudget: 4, ExpireBudget: 0}},
		{"negative probes", impl.ProberConfig{MaxPaths: 8, ProbeBudget: -1, ExpireBudget: 2}},
	}
	for _, testCase := range cases {
		if err := cache.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	mustBeginProbe(t, cache, 1)
	mustBeginProbe(t, cache, 2)
	if err := cache.Configure(impl.ProberConfig{MaxPaths: 8, ProbeBudget: 1, ExpireBudget: 2}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the pending probes = %v, want ErrInvalidArgument", err)
	}
	if err := cache.Configure(impl.ProberConfig{MaxPaths: 2, ProbeBudget: 4, ExpireBudget: 2}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the registered paths = %v, want ErrInvalidArgument", err)
	}
	if got := cache.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	valid := impl.ProberConfig{MaxPaths: 10, ProbeBudget: 5, ExpireBudget: 3}
	if err := cache.Configure(valid); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := cache.Config(); got != valid {
		t.Fatalf("Config() = %+v, want %+v", got, valid)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestProbePathUpdatesMtu(t *testing.T) {
	cache := newMtuCache(t, 3, 1500, testProberConfig())
	ticket := mustBeginProbe(t, cache, 1)
	if ticket.Path != 1 || ticket.Sequence != 1 || ticket.RouteGeneration != 1 || ticket.Generation != 1 {
		t.Fatalf("BeginProbe = %+v, want sequence 1 on route generation 1", ticket)
	}
	if got := cache.PendingProbes(); got != 1 {
		t.Fatalf("PendingProbes() = %d, want 1", got)
	}
	probing, ok := cache.PathState(1)
	if !ok || probing.State != impl.MtuStateProbing || probing.MTU != 1500 {
		t.Fatalf("PathState(1) = %+v/%v, want a probing path at the baseline", probing, ok)
	}
	mustFinishProbe(t, cache, ticket, 1400)
	if got, ok := cache.MTUOf(1); !ok || got != 1400 {
		t.Fatalf("MTUOf(1) = %d/%v, want 1400", got, ok)
	}
	ready, ok := cache.PathState(1)
	if !ok || ready.State != impl.MtuStateReady || ready.MTU != 1400 || ready.ConfirmedAt != 1 {
		t.Fatalf("PathState(1) = %+v/%v, want a ready path at 1400", ready, ok)
	}
	if got := cache.PendingProbes(); got != 0 {
		t.Fatalf("PendingProbes() after the result = %d, want 0", got)
	}
	stats := cache.Stats()
	if stats.Confirmed != 1 || stats.Stale != 0 || stats.Rejected != 0 || stats.Ready != 1 || stats.Probing != 0 {
		t.Fatalf("Stats() = %+v, want one confirmed path", stats)
	}
}

func TestProbeFallsBackToBaseline(t *testing.T) {
	cache := newMtuCache(t, 3, 1500, testProberConfig())
	result, err := cache.Probe(2)
	if err != nil {
		t.Fatalf("Probe(2): %v", err)
	}
	if result.MTU != 1500 || result.Source != impl.MtuSourceBaseline || result.Confirmed {
		t.Fatalf("Probe(2) = %+v, want a baseline read", result)
	}
	if got, ok := cache.MTUOf(2); !ok || got != 1500 {
		t.Fatalf("MTUOf(2) = %d/%v, want the baseline", got, ok)
	}
	if got := cache.Blackholes(); got != 1 {
		t.Fatalf("Blackholes() = %d, want 1 after a baseline read", got)
	}
	ticket := mustBeginProbe(t, cache, 2)
	mustFinishProbe(t, cache, ticket, 1400)
	confirmed, err := cache.Probe(2)
	if err != nil {
		t.Fatalf("Probe(2) after the result: %v", err)
	}
	if confirmed.MTU != 1400 || confirmed.Source != impl.MtuSourceConfirmed || !confirmed.Confirmed {
		t.Fatalf("Probe(2) = %+v, want the confirmed value", confirmed)
	}
	if got := cache.Blackholes(); got != 1 {
		t.Fatalf("Blackholes() = %d, want only the first read counted", got)
	}
	stats := cache.Stats()
	if stats.Probes != 2 || stats.Confirmed != 1 || stats.Blackholes != 1 {
		t.Fatalf("Stats() = %+v, want two reads and one confirmation", stats)
	}
}

func TestRouteChangeInvalidatesCache(t *testing.T) {
	cache := newMtuCache(t, 3, 1500, testProberConfig())
	ticket := mustBeginProbe(t, cache, 1)
	mustFinishProbe(t, cache, ticket, 1400)
	if err := cache.RouteChange(1); err != nil {
		t.Fatalf("RouteChange(1): %v", err)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after the route change", got)
	}
	if got, ok := cache.RouteGeneration(1); !ok || got != 2 {
		t.Fatalf("RouteGeneration(1) = %d/%v, want 2", got, ok)
	}
	if got, ok := cache.MTUOf(1); !ok || got != 1500 {
		t.Fatalf("MTUOf(1) = %d/%v, want the baseline after the route change", got, ok)
	}
	state, ok := cache.PathState(1)
	if !ok || state.State != impl.MtuStateUnknown || state.MTU != 1500 || state.ConfirmedAt != 0 {
		t.Fatalf("PathState(1) = %+v/%v, want an unknown path after the route change", state, ok)
	}
	if got, ok := cache.MTUOf(2); !ok || got != 1500 {
		t.Fatalf("MTUOf(2) = %d/%v, want the untouched path baseline", got, ok)
	}
}

func TestExpireDropsStaleProbe(t *testing.T) {
	cache := newMtuCache(t, 3, 1500, testProberConfig())
	mustBeginProbe(t, cache, 1)
	if err := cache.RouteChange(1); err != nil {
		t.Fatalf("RouteChange(1): %v", err)
	}
	if got := cache.PendingProbes(); got != 1 {
		t.Fatalf("PendingProbes() after the route change = %d, want the stale ticket", got)
	}
	report, err := cache.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if report.Expired != 1 || report.Remaining != 0 || report.Generation != 2 {
		t.Fatalf("Expire() = %+v, want the stale ticket expired", report)
	}
	if got := cache.PendingProbes(); got != 0 {
		t.Fatalf("PendingProbes() after the expiry = %d, want 0", got)
	}
	state, ok := cache.PathState(1)
	if !ok || state.State != impl.MtuStateUnknown {
		t.Fatalf("PathState(1) = %+v/%v, want unknown after the expiry", state, ok)
	}
	next := mustBeginProbe(t, cache, 1)
	if next.Sequence != 2 || next.RouteGeneration != 2 || next.Generation != 2 {
		t.Fatalf("BeginProbe after the expiry = %+v, want sequence 2 on route generation 2", next)
	}
}

func TestBeginProbeRejectsInvalidInput(t *testing.T) {
	cfg := impl.ProberConfig{MaxPaths: 8, ProbeBudget: 2, ExpireBudget: 2}
	cache := newMtuCache(t, 3, 1500, cfg)
	if _, err := cache.BeginProbe(9); !errors.Is(err, impl.ErrPathMissing) {
		t.Fatalf("BeginProbe on an unknown path = %v, want ErrPathMissing", err)
	}
	mustBeginProbe(t, cache, 1)
	if _, err := cache.BeginProbe(1); !errors.Is(err, impl.ErrProbeActive) {
		t.Fatalf("duplicate BeginProbe = %v, want ErrProbeActive", err)
	}
	mustBeginProbe(t, cache, 2)
	if _, err := cache.BeginProbe(3); !errors.Is(err, impl.ErrProbeLimit) {
		t.Fatalf("BeginProbe beyond the budget = %v, want ErrProbeLimit", err)
	}
	stats := cache.Stats()
	if stats.Rejected != 3 || stats.Probing != 2 || stats.Ready != 0 {
		t.Fatalf("Stats() = %+v, want three rejections and two probing paths", stats)
	}
}

func TestFinishProbeRejectsUnknownTicket(t *testing.T) {
	cache := newMtuCache(t, 3, 1500, testProberConfig())
	ticket := mustBeginProbe(t, cache, 1)
	if err := cache.FinishProbe(impl.ProbeTicket{}, 1400); !errors.Is(err, impl.ErrProbeMissing) {
		t.Fatalf("FinishProbe with an empty ticket = %v, want ErrProbeMissing", err)
	}
	if err := cache.FinishProbe(ticket, -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("FinishProbe with a negative measurement = %v, want ErrInvalidArgument", err)
	}
	mustFinishProbe(t, cache, ticket, 1400)
	if err := cache.FinishProbe(ticket, 1400); !errors.Is(err, impl.ErrProbeMissing) {
		t.Fatalf("repeated FinishProbe = %v, want ErrProbeMissing", err)
	}
	if got, ok := cache.MTUOf(1); !ok || got != 1400 {
		t.Fatalf("MTUOf(1) = %d/%v, want the accepted value", got, ok)
	}
	stats := cache.Stats()
	if stats.Confirmed != 1 || stats.Stale != 0 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want one confirmation and three rejections", stats)
	}
}

func TestProbeRejectsUnknownPath(t *testing.T) {
	cache := newMtuCache(t, 3, 1500, testProberConfig())
	if _, err := cache.Probe(9); !errors.Is(err, impl.ErrPathMissing) {
		t.Fatalf("Probe on an unknown path = %v, want ErrPathMissing", err)
	}
	if err := cache.RouteChange(9); !errors.Is(err, impl.ErrPathMissing) {
		t.Fatalf("RouteChange on an unknown path = %v, want ErrPathMissing", err)
	}
	if err := cache.Forget(9); !errors.Is(err, impl.ErrPathMissing) {
		t.Fatalf("Forget on an unknown path = %v, want ErrPathMissing", err)
	}
	if _, ok := cache.MTUOf(9); ok {
		t.Fatal("MTUOf reported an unregistered path")
	}
	if _, ok := cache.PathState(9); ok {
		t.Fatal("PathState reported an unregistered path")
	}
	stats := cache.Stats()
	if stats.Rejected != 3 || stats.Paths != 3 {
		t.Fatalf("Stats() = %+v, want three rejections", stats)
	}
}

func TestProbeBudgetEnforced(t *testing.T) {
	cfg := impl.ProberConfig{MaxPaths: 8, ProbeBudget: 2, ExpireBudget: 2}
	cache := newMtuCache(t, 3, 1500, cfg)
	first := mustBeginProbe(t, cache, 1)
	second := mustBeginProbe(t, cache, 2)
	if _, err := cache.BeginProbe(3); !errors.Is(err, impl.ErrProbeLimit) {
		t.Fatalf("BeginProbe beyond the budget = %v, want ErrProbeLimit", err)
	}
	mustFinishProbe(t, cache, first, 1400)
	third := mustBeginProbe(t, cache, 3)
	if got := cache.PendingProbes(); got != 2 {
		t.Fatalf("PendingProbes() = %d, want 2", got)
	}
	mustFinishProbe(t, cache, second, 1300)
	mustFinishProbe(t, cache, third, 1200)
	if got, ok := cache.MTUOf(3); !ok || got != 1200 {
		t.Fatalf("MTUOf(3) = %d/%v, want 1200", got, ok)
	}
	stats := cache.Stats()
	if stats.Confirmed != 3 || stats.Rejected != 1 || stats.Ready != 3 {
		t.Fatalf("Stats() = %+v, want three confirmed paths", stats)
	}
}

func TestAddPathStaysWithinMaxPaths(t *testing.T) {
	cfg := impl.ProberConfig{MaxPaths: 5, ProbeBudget: 4, ExpireBudget: 2}
	cache := newMtuCache(t, 3, 1500, cfg)
	if err := cache.AddPath(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddPath(0) = %v, want ErrInvalidArgument", err)
	}
	if err := cache.AddPath(4); err != nil {
		t.Fatalf("AddPath(4): %v", err)
	}
	if err := cache.AddPath(4); !errors.Is(err, impl.ErrPathExists) {
		t.Fatalf("duplicate AddPath = %v, want ErrPathExists", err)
	}
	if err := cache.AddPath(5); err != nil {
		t.Fatalf("AddPath(5): %v", err)
	}
	if err := cache.AddPath(6); !errors.Is(err, impl.ErrPathLimit) {
		t.Fatalf("AddPath beyond the path ceiling = %v, want ErrPathLimit", err)
	}
	if got := cache.PathCount(); got != 5 {
		t.Fatalf("PathCount() = %d, want 5", got)
	}
	state, ok := cache.PathState(4)
	if !ok || state.State != impl.MtuStateUnknown || state.MTU != 1500 {
		t.Fatalf("PathState(4) = %+v/%v, want an unknown path", state, ok)
	}
	ticket := mustBeginProbe(t, cache, 4)
	mustFinishProbe(t, cache, ticket, 1400)
	if got, ok := cache.MTUOf(4); !ok || got != 1400 {
		t.Fatalf("MTUOf(4) = %d/%v, want 1400", got, ok)
	}
	stats := cache.Stats()
	if stats.Rejected != 3 || stats.Confirmed != 1 || stats.Paths != 5 {
		t.Fatalf("Stats() = %+v, want three rejections", stats)
	}
}

func TestSnapshotRoundTripKeepsMtu(t *testing.T) {
	cfg := testProberConfig()
	cache := newMtuCache(t, 3, 1500, cfg)
	first := mustBeginProbe(t, cache, 1)
	mustFinishProbe(t, cache, first, 1400)
	pending := mustBeginProbe(t, cache, 2)
	data, err := cache.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewPathMtuCache(1, 9000, impl.ProberConfig{MaxPaths: 1, ProbeBudget: 1, ExpireBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Baseline(); got != 1500 {
		t.Fatalf("Baseline() after restore = %d, want 1500", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.PathCount(); got != 3 {
		t.Fatalf("PathCount() after restore = %d, want 3", got)
	}
	ready, ok := fresh.PathState(1)
	if !ok || ready.State != impl.MtuStateReady || ready.MTU != 1400 || ready.ConfirmedAt != 1 {
		t.Fatalf("PathState(1) after restore = %+v/%v, want the confirmed value", ready, ok)
	}
	probing, ok := fresh.PathState(2)
	if !ok || probing.State != impl.MtuStateProbing || probing.MTU != 1500 {
		t.Fatalf("PathState(2) after restore = %+v/%v, want a probing path", probing, ok)
	}
	unknown, ok := fresh.PathState(3)
	if !ok || unknown.State != impl.MtuStateUnknown || unknown.MTU != 1500 {
		t.Fatalf("PathState(3) after restore = %+v/%v, want an unknown path", unknown, ok)
	}
	if got := fresh.PendingProbes(); got != 1 {
		t.Fatalf("PendingProbes() after restore = %d, want 1", got)
	}
	mustFinishProbe(t, fresh, pending, 1300)
	if got, ok := fresh.MTUOf(2); !ok || got != 1300 {
		t.Fatalf("MTUOf(2) after the restored probe = %d/%v, want 1300", got, ok)
	}
	stats := fresh.Stats()
	if stats.Confirmed != 2 || stats.Paths != 3 || stats.Ready != 2 || stats.Probing != 0 {
		t.Fatalf("Stats() after restore = %+v, want two confirmed paths", stats)
	}
}

func TestRestoreRejectsBadPayload(t *testing.T) {
	cache := newMtuCache(t, 3, 1500, testProberConfig())
	ticket := mustBeginProbe(t, cache, 1)
	mustFinishProbe(t, cache, ticket, 1400)
	if err := cache.RouteChange(2); err != nil {
		t.Fatalf("RouteChange(2): %v", err)
	}
	good, err := cache.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-pmtu-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := cache.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got, ok := cache.MTUOf(1); !ok || got != 1400 {
			t.Fatalf("MTUOf(1) after rejected payload %d = %d/%v, want 1400", i, got, ok)
		}
		if got, ok := cache.RouteGeneration(2); !ok || got != 2 {
			t.Fatalf("RouteGeneration(2) after rejected payload %d = %d/%v, want 2", i, got, ok)
		}
		if got := cache.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
		if got := cache.PendingProbes(); got != 0 {
			t.Fatalf("PendingProbes() after rejected payload %d = %d, want 0", i, got)
		}
	}
	result, err := cache.Probe(2)
	if err != nil {
		t.Fatalf("Probe(2) after rejected payloads: %v", err)
	}
	if result.MTU != 1500 || result.Source != impl.MtuSourceBaseline {
		t.Fatalf("Probe(2) = %+v, want the baseline after the route change", result)
	}
	stats := cache.Stats()
	if stats.Blackholes != 1 || stats.Confirmed != 1 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live state", stats)
	}
}

func TestParallelProbesDistinctPaths(t *testing.T) {
	cfg := impl.ProberConfig{MaxPaths: 16, ProbeBudget: 16, ExpireBudget: 8}
	cache := newMtuCache(t, 8, 1500, cfg)
	const workers = 8
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			path := index + 1
			ticket, err := cache.BeginProbe(path)
			if err != nil {
				failures <- fmt.Errorf("BeginProbe(%d): %w", path, err)
				return
			}
			if err := cache.FinishProbe(ticket, 1400+index); err != nil {
				failures <- fmt.Errorf("FinishProbe(%d): %w", path, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel probe: %v", err)
	}
	if got := cache.PendingProbes(); got != 0 {
		t.Fatalf("PendingProbes() = %d, want 0", got)
	}
	for i := 0; i < workers; i++ {
		path := i + 1
		want := 1400 + i
		if got, ok := cache.MTUOf(path); !ok || got != want {
			t.Fatalf("MTUOf(%d) = %d/%v, want %d", path, got, ok, want)
		}
		state, ok := cache.PathState(path)
		if !ok || state.State != impl.MtuStateReady || state.MTU != want {
			t.Fatalf("PathState(%d) = %+v/%v, want a ready path", path, state, ok)
		}
	}
	stats := cache.Stats()
	if stats.Confirmed != workers || stats.Rejected != 0 || stats.Ready != workers || stats.Probing != 0 {
		t.Fatalf("Stats() = %+v, want %d confirmed paths", stats, workers)
	}
}
