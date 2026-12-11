package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-bgp-route-flap-damping"
)

func testDampConfig() impl.DampConfig {
	return impl.DampConfig{
		MaxRoutes:         4,
		PenaltyPerFlap:    10,
		SuppressThreshold: 30,
		ReuseThreshold:    10,
		MaxPenalty:        60,
		DecayPerTick:      10,
	}
}

func mustRegisterRoute(t *testing.T, d *impl.FlapDamper, prefix, nextHop string) impl.Route {
	t.Helper()
	route, err := d.RegisterRoute(prefix, nextHop)
	if err != nil {
		t.Fatalf("RegisterRoute(%q) failed: %v", prefix, err)
	}
	return route
}

func mustFlap(t *testing.T, d *impl.FlapDamper, prefix string) impl.Route {
	t.Helper()
	route, err := d.Flap(prefix)
	if err != nil {
		t.Fatalf("Flap(%q) failed: %v", prefix, err)
	}
	return route
}

func TestNewDamperStartsEmpty(t *testing.T) {
	d := impl.NewFlapDamper(testDampConfig())
	route := mustRegisterRoute(t, d, "10.0.0.0/8", "192.0.2.1")
	if route.Prefix != "10.0.0.0/8" || route.NextHop != "192.0.2.1" || route.State != impl.RouteUp || route.Penalty != 0 || route.Flaps != 0 {
		t.Fatalf("route = %+v, want a fresh up route", route)
	}
	if stats := d.Stats(); stats.Routes != 1 || stats.Up != 1 {
		t.Fatalf("stats = %+v, want one up route", stats)
	}
}

func TestConfigureReplacesDampLimits(t *testing.T) {
	d := impl.NewFlapDamper(testDampConfig())
	cfg := impl.DampConfig{
		MaxRoutes:         8,
		PenaltyPerFlap:    5,
		SuppressThreshold: 20,
		ReuseThreshold:    5,
		MaxPenalty:        40,
		DecayPerTick:      5,
	}
	if err := d.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := d.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	mustRegisterRoute(t, d, "172.16.0.0/12", "192.0.2.2")
	if got := d.Penalty("172.16.0.0/12"); got != 0 {
		t.Fatalf("Penalty = %d, want 0", got)
	}
}

func TestConfigureRejectsInvalidLimits(t *testing.T) {
	d := impl.NewFlapDamper(testDampConfig())
	cases := []impl.DampConfig{
		{MaxRoutes: 0, PenaltyPerFlap: 10, SuppressThreshold: 30, ReuseThreshold: 10, MaxPenalty: 60, DecayPerTick: 10},
		{MaxRoutes: 2, PenaltyPerFlap: 0, SuppressThreshold: 30, ReuseThreshold: 10, MaxPenalty: 60, DecayPerTick: 10},
		{MaxRoutes: 2, PenaltyPerFlap: 10, SuppressThreshold: 0, ReuseThreshold: 10, MaxPenalty: 60, DecayPerTick: 10},
		{MaxRoutes: 2, PenaltyPerFlap: 10, SuppressThreshold: 30, ReuseThreshold: -1, MaxPenalty: 60, DecayPerTick: 10},
		{MaxRoutes: 2, PenaltyPerFlap: 10, SuppressThreshold: 30, ReuseThreshold: 10, MaxPenalty: 20, DecayPerTick: 10},
		{MaxRoutes: 2, PenaltyPerFlap: 10, SuppressThreshold: 30, ReuseThreshold: 10, MaxPenalty: 60, DecayPerTick: 0},
	}
	for i, cfg := range cases {
		if err := d.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d error = %v, want ErrInvalidArgument", i, err)
		}
	}
}

func TestRegisterRouteAnnouncesUp(t *testing.T) {
	d := impl.NewFlapDamper(testDampConfig())
	mustRegisterRoute(t, d, "10.10.0.0/16", "192.0.2.10")
	stored, ok := d.Route("10.10.0.0/16")
	if !ok || stored.State != impl.RouteUp || stored.Penalty != 0 {
		t.Fatalf("route = %+v/%v, want the up route", stored, ok)
	}
	if routes := d.Routes(); len(routes) != 1 || routes[0].Prefix != "10.10.0.0/16" {
		t.Fatalf("Routes = %+v, want the single route", routes)
	}
}

func TestFlapBelowThresholdStaysUp(t *testing.T) {
	d := impl.NewFlapDamper(testDampConfig())
	mustRegisterRoute(t, d, "10.20.0.0/16", "192.0.2.20")
	first := mustFlap(t, d, "10.20.0.0/16")
	if first.Penalty != 10 || first.State != impl.RouteUp || first.Flaps != 1 {
		t.Fatalf("route = %+v, want penalty 10 and up", first)
	}
	second := mustFlap(t, d, "10.20.0.0/16")
	if second.Penalty != 20 || second.State != impl.RouteUp || second.Flaps != 2 {
		t.Fatalf("route = %+v, want penalty 20 and up", second)
	}
	if got := len(d.Suppressed()); got != 0 {
		t.Fatalf("Suppressed = %d, want 0", got)
	}
}

func TestFlapReachingThresholdSuppresses(t *testing.T) {
	d := impl.NewFlapDamper(testDampConfig())
	mustRegisterRoute(t, d, "10.30.0.0/16", "192.0.2.30")
	mustFlap(t, d, "10.30.0.0/16")
	mustFlap(t, d, "10.30.0.0/16")
	suppressed := mustFlap(t, d, "10.30.0.0/16")
	if suppressed.State != impl.RouteSuppressed || suppressed.Penalty != 30 {
		t.Fatalf("route = %+v, want the suppressed state at penalty 30", suppressed)
	}
	if got := len(d.Suppressed()); got != 1 {
		t.Fatalf("Suppressed = %d, want 1", got)
	}
	if stats := d.Stats(); stats.Suppressed != 1 || stats.SuppressedTotal != 1 {
		t.Fatalf("stats = %+v, want one suppressed route", stats)
	}
}

func TestAnnounceRejectsSuppressedRoute(t *testing.T) {
	d := impl.NewFlapDamper(testDampConfig())
	mustRegisterRoute(t, d, "10.40.0.0/16", "192.0.2.40")
	for i := 0; i < 3; i++ {
		mustFlap(t, d, "10.40.0.0/16")
	}
	if _, err := d.Announce("10.40.0.0/16", "192.0.2.41"); !errors.Is(err, impl.ErrRouteSuppressed) {
		t.Fatalf("announce suppressed error = %v, want ErrRouteSuppressed", err)
	}
	stored, ok := d.Route("10.40.0.0/16")
	if !ok || stored.NextHop != "192.0.2.40" || stored.State != impl.RouteSuppressed {
		t.Fatalf("route = %+v/%v, want the original suppressed route", stored, ok)
	}
}

func TestDecayReusesSuppressedRoute(t *testing.T) {
	d := impl.NewFlapDamper(testDampConfig())
	mustRegisterRoute(t, d, "10.50.0.0/16", "192.0.2.50")
	for i := 0; i < 3; i++ {
		mustFlap(t, d, "10.50.0.0/16")
	}
	reused, err := d.Decay(1)
	if err != nil {
		t.Fatalf("Decay failed: %v", err)
	}
	if len(reused) != 0 {
		t.Fatalf("reused = %+v, want nothing yet", reused)
	}
	if got := d.Penalty("10.50.0.0/16"); got != 20 {
		t.Fatalf("Penalty = %d, want 20", got)
	}
	reused, err = d.Decay(1)
	if err != nil {
		t.Fatalf("Decay failed: %v", err)
	}
	if len(reused) != 1 || reused[0].State != impl.RouteUp || reused[0].Penalty != 10 {
		t.Fatalf("reused = %+v, want the route at the reuse threshold", reused)
	}
	if stats := d.Stats(); stats.Reused != 1 || stats.Up != 1 {
		t.Fatalf("stats = %+v, want one reused route", stats)
	}
	if _, err := d.Announce("10.50.0.0/16", "192.0.2.51"); err != nil {
		t.Fatalf("Announce after reuse failed: %v", err)
	}
}

func TestWithdrawAndReannounce(t *testing.T) {
	d := impl.NewFlapDamper(testDampConfig())
	mustRegisterRoute(t, d, "10.60.0.0/16", "192.0.2.60")
	withdrawn, err := d.Withdraw("10.60.0.0/16")
	if err != nil {
		t.Fatalf("Withdraw failed: %v", err)
	}
	if withdrawn.State != impl.RouteWithdrawn {
		t.Fatalf("route = %+v, want the withdrawn state", withdrawn)
	}
	if _, err := d.Flap("10.60.0.0/16"); !errors.Is(err, impl.ErrRouteWithdrawn) {
		t.Fatalf("flap withdrawn error = %v, want ErrRouteWithdrawn", err)
	}
	announced, err := d.Announce("10.60.0.0/16", "192.0.2.61")
	if err != nil {
		t.Fatalf("Announce failed: %v", err)
	}
	if announced.State != impl.RouteUp || announced.NextHop != "192.0.2.61" {
		t.Fatalf("route = %+v, want the re-announced route", announced)
	}
}

func TestRegisterRouteRejectsDuplicatePrefix(t *testing.T) {
	d := impl.NewFlapDamper(testDampConfig())
	mustRegisterRoute(t, d, "10.70.0.0/16", "192.0.2.70")
	if _, err := d.RegisterRoute("10.70.0.0/16", "192.0.2.71"); !errors.Is(err, impl.ErrRouteExists) {
		t.Fatalf("duplicate route error = %v, want ErrRouteExists", err)
	}
	if got := d.Stats().Routes; got != 1 {
		t.Fatalf("Routes = %d, want 1", got)
	}
}

func TestUnknownRouteRejected(t *testing.T) {
	d := impl.NewFlapDamper(testDampConfig())
	if _, err := d.Flap("missing"); !errors.Is(err, impl.ErrRouteNotFound) {
		t.Fatalf("unknown flap error = %v, want ErrRouteNotFound", err)
	}
	if _, err := d.Announce("missing", "192.0.2.99"); !errors.Is(err, impl.ErrRouteNotFound) {
		t.Fatalf("unknown announce error = %v, want ErrRouteNotFound", err)
	}
	if _, err := d.Withdraw("missing"); !errors.Is(err, impl.ErrRouteNotFound) {
		t.Fatalf("unknown withdraw error = %v, want ErrRouteNotFound", err)
	}
	if _, err := d.Decay(-1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("negative decay error = %v, want ErrInvalidArgument", err)
	}
}

func TestRouteCapEnforced(t *testing.T) {
	cfg := testDampConfig()
	cfg.MaxRoutes = 2
	d := impl.NewFlapDamper(cfg)
	mustRegisterRoute(t, d, "10.80.0.0/16", "192.0.2.80")
	mustRegisterRoute(t, d, "10.81.0.0/16", "192.0.2.81")
	if _, err := d.RegisterRoute("10.82.0.0/16", "192.0.2.82"); !errors.Is(err, impl.ErrRouteCap) {
		t.Fatalf("route cap error = %v, want ErrRouteCap", err)
	}
	if got := d.Stats().Routes; got != 2 {
		t.Fatalf("Routes = %d, want 2", got)
	}
}

func TestPenaltyCapEnforced(t *testing.T) {
	cfg := testDampConfig()
	cfg.PenaltyPerFlap = 25
	cfg.SuppressThreshold = 30
	cfg.MaxPenalty = 40
	d := impl.NewFlapDamper(cfg)
	mustRegisterRoute(t, d, "10.90.0.0/16", "192.0.2.90")
	mustFlap(t, d, "10.90.0.0/16")
	suppressed := mustFlap(t, d, "10.90.0.0/16")
	if suppressed.State != impl.RouteSuppressed {
		t.Fatalf("route = %+v, want the suppressed state", suppressed)
	}
	capped := mustFlap(t, d, "10.90.0.0/16")
	if capped.Penalty != 40 {
		t.Fatalf("route = %+v, want the penalty capped at 40", capped)
	}
	if got := d.Penalty("10.90.0.0/16"); got != 40 {
		t.Fatalf("Penalty = %d, want 40", got)
	}
}

func TestSnapshotRestoresPenalties(t *testing.T) {
	d := impl.NewFlapDamper(testDampConfig())
	mustRegisterRoute(t, d, "10.100.0.0/16", "192.0.2.100")
	mustRegisterRoute(t, d, "10.101.0.0/16", "192.0.2.101")
	mustFlap(t, d, "10.100.0.0/16")
	mustFlap(t, d, "10.100.0.0/16")
	for i := 0; i < 3; i++ {
		mustFlap(t, d, "10.101.0.0/16")
	}
	data, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewFlapDamper(testDampConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	first, ok := restored.Route("10.100.0.0/16")
	if !ok || first.Penalty != 20 || first.State != impl.RouteUp {
		t.Fatalf("restored route = %+v/%v, want penalty 20 and up", first, ok)
	}
	second, ok := restored.Route("10.101.0.0/16")
	if !ok || second.Penalty != 30 || second.State != impl.RouteSuppressed {
		t.Fatalf("restored route = %+v/%v, want the suppressed route", second, ok)
	}
	if _, err := restored.Announce("10.101.0.0/16", "192.0.2.102"); !errors.Is(err, impl.ErrRouteSuppressed) {
		t.Fatalf("restored suppress error = %v, want ErrRouteSuppressed", err)
	}
	reused, err := restored.Decay(2)
	if err != nil {
		t.Fatalf("Decay after restore failed: %v", err)
	}
	if len(reused) != 1 || reused[0].Prefix != "10.101.0.0/16" {
		t.Fatalf("reused = %+v, want the decayed route", reused)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentFlapsOnDifferentPrefixes(t *testing.T) {
	cfg := testDampConfig()
	cfg.MaxRoutes = 16
	d := impl.NewFlapDamper(cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		mustRegisterRoute(t, d, fmt.Sprintf("10.200.%d.0/24", i), fmt.Sprintf("192.0.2.%d", i))
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = d.Flap(fmt.Sprintf("10.200.%d.0/24", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("flap %d failed: %v", i, err)
		}
	}
	if stats := d.Stats(); stats.Flaps != workers || stats.Up != workers {
		t.Fatalf("stats = %+v, want %d up routes with one flap each", stats, workers)
	}
}
