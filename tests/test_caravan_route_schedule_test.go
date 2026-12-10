package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-caravan-route-schedule"
)

func testCaravanConfig() impl.CaravanConfig {
	return impl.CaravanConfig{
		MaxRoutes:     8,
		MaxCaravans:   8,
		MaxCargo:      8,
		RebuildBudget: 4,
	}
}

func newDispatch(t *testing.T, cfg impl.CaravanConfig) *impl.CaravanDispatch {
	t.Helper()
	return impl.NewCaravanDispatch(cfg)
}

func addRoute(t *testing.T, dispatch *impl.CaravanDispatch, routeID, from, to string) impl.Route {
	t.Helper()
	route, err := dispatch.AddRoute(routeID, from, to)
	if err != nil {
		t.Fatalf("AddRoute(%s, %s, %s): %v", routeID, from, to, err)
	}
	return route
}

func scheduleCaravan(t *testing.T, dispatch *impl.CaravanDispatch, caravanID, routeID string, departAt int) impl.ScheduleTicket {
	t.Helper()
	ticket, err := dispatch.Schedule(caravanID, routeID, departAt)
	if err != nil {
		t.Fatalf("Schedule(%s, %s, %d): %v", caravanID, routeID, departAt, err)
	}
	return ticket
}

func loadCargo(t *testing.T, dispatch *impl.CaravanDispatch, caravanID, cargoID string, weight int) impl.CargoEntry {
	t.Helper()
	entry, err := dispatch.Load(caravanID, cargoID, weight)
	if err != nil {
		t.Fatalf("Load(%s, %s, %d): %v", caravanID, cargoID, weight, err)
	}
	return entry
}

func TestNewDispatchStartsEmpty(t *testing.T) {
	cfg := testCaravanConfig()
	dispatch := newDispatch(t, cfg)
	if got := dispatch.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := dispatch.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh dispatch", got)
	}
	if got := dispatch.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh dispatch", got)
	}
	if got := dispatch.PendingRebuild(); got != 0 {
		t.Fatalf("PendingRebuild() = %d, want 0", got)
	}
	if got := dispatch.PendingDepartures(); got != 0 {
		t.Fatalf("PendingDepartures() = %d, want 0", got)
	}
	if got := dispatch.Routes(); len(got) != 0 {
		t.Fatalf("Routes() = %+v, want no routes", got)
	}
	if got := dispatch.DepartureOrder(); len(got) != 0 {
		t.Fatalf("DepartureOrder() = %+v, want no departures", got)
	}
	if got := dispatch.Departures(); len(got) != 0 {
		t.Fatalf("Departures() = %+v, want no departure records", got)
	}
	if _, ok := dispatch.Route("route-a"); ok {
		t.Fatal("Route reported a route that was never registered")
	}
	if _, ok := dispatch.RouteFor("A", "B"); ok {
		t.Fatal("RouteFor reported a pair that was never registered")
	}
	if _, ok := dispatch.ScheduleOf("caravan-a"); ok {
		t.Fatal("ScheduleOf reported a caravan that was never scheduled")
	}
	if _, ok := dispatch.Cargo("caravan-a"); ok {
		t.Fatal("Cargo reported a caravan that was never scheduled")
	}
	stats := dispatch.Stats()
	if stats.Routes != 0 || stats.Caravans != 0 || stats.ScheduledTotal != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty dispatch at generation 1", stats)
	}
	route := addRoute(t, dispatch, "route-a", "A", "B")
	if route.RouteID != "route-a" || route.From != "A" || route.To != "B" || route.Generation != 1 || route.Revision != 1 {
		t.Fatalf("AddRoute = %+v, want the registered route at generation 1", route)
	}
	if got := dispatch.Revision(); got != 1 {
		t.Fatalf("Revision() after AddRoute = %d, want 1", got)
	}
	stored, ok := dispatch.Route("route-a")
	if !ok || stored.From != "A" || stored.To != "B" {
		t.Fatalf("Route(route-a) = %+v/%v, want the registered route", stored, ok)
	}
	cached, ok := dispatch.RouteFor("A", "B")
	if !ok || cached.RouteID != "route-a" {
		t.Fatalf("RouteFor(A, B) = %+v/%v, want route-a", cached, ok)
	}
	stats = dispatch.Stats()
	if stats.Routes != 1 || stats.RoutesAdded != 1 || stats.Generation != 1 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want one route at revision 1", stats)
	}
}

func TestConfigureAppliesBoundsWithoutChangingRouteGeneration(t *testing.T) {
	dispatch := newDispatch(t, testCaravanConfig())
	addRoute(t, dispatch, "route-a", "A", "B")
	addRoute(t, dispatch, "route-b", "B", "C")
	wider := impl.CaravanConfig{MaxRoutes: 16, MaxCaravans: 12, MaxCargo: 10, RebuildBudget: 8}
	if err := dispatch.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := dispatch.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := dispatch.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want the route generation kept at 1", got)
	}
	if got := dispatch.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
	if got := dispatch.Routes(); len(got) != 2 {
		t.Fatalf("Routes() = %+v, want the two routes preserved", got)
	}
	narrower := impl.CaravanConfig{MaxRoutes: 1, MaxCaravans: 1, MaxCargo: 1, RebuildBudget: 2}
	if err := dispatch.Configure(narrower); err != nil {
		t.Fatalf("Configure narrower: %v", err)
	}
	if got := dispatch.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 after a narrowed configuration", got)
	}
	if _, err := dispatch.AddRoute("route-c", "C", "D"); !errors.Is(err, impl.ErrRouteLimit) {
		t.Fatalf("AddRoute beyond the narrowed route bound = %v, want ErrRouteLimit", err)
	}
	if got := dispatch.Routes(); len(got) != 2 {
		t.Fatalf("Routes() = %+v, want the two routes kept after the narrowed bound", got)
	}
	stats := dispatch.Stats()
	if stats.Routes != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two routes and one rejection", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testCaravanConfig()
	dispatch := newDispatch(t, cfg)
	cases := []struct {
		name string
		cfg  impl.CaravanConfig
	}{
		{"zero routes", impl.CaravanConfig{MaxRoutes: 0, MaxCaravans: 4, MaxCargo: 4, RebuildBudget: 2}},
		{"negative caravans", impl.CaravanConfig{MaxRoutes: 4, MaxCaravans: -1, MaxCargo: 4, RebuildBudget: 2}},
		{"zero cargo", impl.CaravanConfig{MaxRoutes: 4, MaxCaravans: 4, MaxCargo: 0, RebuildBudget: 2}},
		{"zero rebuild budget", impl.CaravanConfig{MaxRoutes: 4, MaxCaravans: 4, MaxCargo: 4, RebuildBudget: 0}},
	}
	for _, testCase := range cases {
		if err := dispatch.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := dispatch.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := dispatch.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if got := dispatch.Revision(); got != 0 {
		t.Fatalf("Revision() after rejected configurations = %d, want 0", got)
	}
	wider := cfg
	wider.RebuildBudget = 8
	if err := dispatch.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := dispatch.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := dispatch.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted configuration", got)
	}
	stats := dispatch.Stats()
	if stats.Rejected != 4 {
		t.Fatalf("Stats().Rejected = %d, want four rejected configurations", stats.Rejected)
	}
}

func TestAddRoutesAndLookup(t *testing.T) {
	dispatch := newDispatch(t, testCaravanConfig())
	first := addRoute(t, dispatch, "route-1", "A", "B")
	second := addRoute(t, dispatch, "route-2", "B", "C")
	if first.Generation != 1 || second.Generation != 1 {
		t.Fatalf("route generations = %d/%d, want both at generation 1", first.Generation, second.Generation)
	}
	routes := dispatch.Routes()
	if len(routes) != 2 || routes[0].RouteID != "route-1" || routes[1].RouteID != "route-2" {
		t.Fatalf("Routes() = %+v, want ascending identifiers", routes)
	}
	if got, ok := dispatch.RouteFor("A", "B"); !ok || got.RouteID != "route-1" {
		t.Fatalf("RouteFor(A, B) = %+v/%v, want route-1", got, ok)
	}
	if got, ok := dispatch.RouteFor("B", "C"); !ok || got.RouteID != "route-2" {
		t.Fatalf("RouteFor(B, C) = %+v/%v, want route-2", got, ok)
	}
	if _, ok := dispatch.RouteFor("A", "C"); ok {
		t.Fatal("RouteFor(A, C) reported a pair that was never registered")
	}
	if _, err := dispatch.AddRoute("route-3", "A", "B"); !errors.Is(err, impl.ErrRoutePair) {
		t.Fatalf("AddRoute on an existing pair = %v, want ErrRoutePair", err)
	}
	stats := dispatch.Stats()
	if stats.Routes != 2 || stats.RoutesAdded != 2 || stats.Rejected != 1 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want two routes and one rejection", stats)
	}
}

func TestScheduleLoadAndDepart(t *testing.T) {
	dispatch := newDispatch(t, testCaravanConfig())
	addRoute(t, dispatch, "route-1", "A", "B")
	ticket := scheduleCaravan(t, dispatch, "caravan-1", "route-1", 100)
	if ticket.TicketID != "ticket-1" || ticket.CaravanID != "caravan-1" || ticket.RouteID != "route-1" || ticket.RouteGeneration != 1 || ticket.DepartAt != 100 || ticket.Status != impl.SchedulePlanned || ticket.Revision != 2 {
		t.Fatalf("Schedule = %+v, want a planned ticket at generation 1 and revision 2", ticket)
	}
	loadCargo(t, dispatch, "caravan-1", "cargo-1", 3)
	loadCargo(t, dispatch, "caravan-1", "cargo-2", 4)
	manifest, ok := dispatch.Cargo("caravan-1")
	if !ok || manifest.Total != 7 || len(manifest.Entries) != 2 || manifest.Entries[0].CargoID != "cargo-1" || manifest.Entries[1].Weight != 4 || manifest.Status != impl.SchedulePlanned {
		t.Fatalf("Cargo(caravan-1) = %+v/%v, want the two loads", manifest, ok)
	}
	if got := dispatch.PendingDepartures(); got != 1 {
		t.Fatalf("PendingDepartures() = %d, want 1", got)
	}
	if got := dispatch.DepartureOrder(); len(got) != 1 || got[0] != "caravan-1" {
		t.Fatalf("DepartureOrder() = %+v, want caravan-1", got)
	}
	report, err := dispatch.Depart(ticket)
	if err != nil {
		t.Fatalf("Depart: %v", err)
	}
	if report.CaravanID != "caravan-1" || report.From != "A" || report.To != "B" || report.DepartAt != 100 || report.Cargo != 7 || report.Generation != 1 || report.Revision != 5 {
		t.Fatalf("Depart = %+v, want seven units settled at revision 5", report)
	}
	if _, err := dispatch.Depart(ticket); !errors.Is(err, impl.ErrTicketClosed) {
		t.Fatalf("repeated Depart = %v, want ErrTicketClosed", err)
	}
	settled, ok := dispatch.Cargo("caravan-1")
	if !ok || settled.Total != 0 || len(settled.Entries) != 0 || settled.Status != impl.ScheduleDeparted {
		t.Fatalf("Cargo after departure = %+v/%v, want the settled caravan", settled, ok)
	}
	if got := dispatch.Departures(); len(got) != 1 || got[0].Cargo != 7 || got[0].From != "A" || got[0].To != "B" {
		t.Fatalf("Departures() = %+v, want the settled record", got)
	}
	if got := dispatch.PendingDepartures(); got != 0 {
		t.Fatalf("PendingDepartures() = %d, want 0", got)
	}
	stats := dispatch.Stats()
	if stats.Departs != 1 || stats.Scheduled != 0 || stats.Departed != 1 || stats.CargoEntries != 0 || stats.CargoWeight != 0 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one departure and no remaining cargo", stats)
	}
}

func TestRescheduleAndCancel(t *testing.T) {
	dispatch := newDispatch(t, testCaravanConfig())
	addRoute(t, dispatch, "route-1", "A", "B")
	addRoute(t, dispatch, "route-2", "C", "D")
	first := scheduleCaravan(t, dispatch, "caravan-1", "route-1", 100)
	second, err := dispatch.Reschedule(first, 300)
	if err != nil {
		t.Fatalf("Reschedule: %v", err)
	}
	if second.TicketID == first.TicketID || second.DepartAt != 300 || second.Status != impl.SchedulePlanned || second.Revision != 4 {
		t.Fatalf("Reschedule = %+v, want a fresh ticket at revision 4", second)
	}
	old, ok := dispatch.ScheduleOf("caravan-1")
	if !ok || old.TicketID != second.TicketID {
		t.Fatalf("ScheduleOf(caravan-1) = %+v/%v, want the fresh ticket", old, ok)
	}
	if _, err := dispatch.Depart(first); !errors.Is(err, impl.ErrTicketClosed) {
		t.Fatalf("Depart on a superseded ticket = %v, want ErrTicketClosed", err)
	}
	loadCargo(t, dispatch, "caravan-1", "cargo-1", 5)
	third := scheduleCaravan(t, dispatch, "caravan-2", "route-2", 200)
	if err := dispatch.CancelSchedule(third); err != nil {
		t.Fatalf("CancelSchedule: %v", err)
	}
	cancelled, ok := dispatch.ScheduleOf("caravan-2")
	if !ok || cancelled.Status != impl.ScheduleCancelled || cancelled.Revision != 7 {
		t.Fatalf("ScheduleOf(caravan-2) = %+v/%v, want the cancelled ticket", cancelled, ok)
	}
	manifest, ok := dispatch.Cargo("caravan-2")
	if !ok || manifest.Total != 0 || manifest.Status != impl.ScheduleCancelled {
		t.Fatalf("Cargo(caravan-2) = %+v/%v, want an empty cancelled caravan", manifest, ok)
	}
	if got := dispatch.PendingDepartures(); got != 1 {
		t.Fatalf("PendingDepartures() = %d, want caravan-1 only", got)
	}
	if got := dispatch.DepartureOrder(); len(got) != 1 || got[0] != "caravan-1" {
		t.Fatalf("DepartureOrder() = %+v, want caravan-1", got)
	}
	report, err := dispatch.Depart(second)
	if err != nil {
		t.Fatalf("Depart: %v", err)
	}
	if report.DepartAt != 300 || report.Cargo != 5 {
		t.Fatalf("Depart = %+v, want the rescheduled departure with five units", report)
	}
	stats := dispatch.Stats()
	if stats.Departs != 1 || stats.Cancelled != 1 || stats.ScheduledTotal != 2 || stats.Rejected != 1 || stats.Revision != 8 {
		t.Fatalf("Stats() = %+v, want one departure, one cancellation and one rejection", stats)
	}
}

func TestRerouteBindsNewRoute(t *testing.T) {
	dispatch := newDispatch(t, testCaravanConfig())
	addRoute(t, dispatch, "route-1", "A", "B")
	old := scheduleCaravan(t, dispatch, "caravan-1", "route-1", 100)
	loadCargo(t, dispatch, "caravan-1", "cargo-1", 3)
	rerouted, err := dispatch.Reroute("route-1", "A", "C", dispatch.Generation())
	if err != nil {
		t.Fatalf("Reroute: %v", err)
	}
	if rerouted.From != "A" || rerouted.To != "C" || rerouted.Generation != 2 {
		t.Fatalf("Reroute = %+v, want A to C at generation 2", rerouted)
	}
	if got := dispatch.Generation(); got != 2 {
		t.Fatalf("Generation() after reroute = %d, want 2", got)
	}
	stored, ok := dispatch.Route("route-1")
	if !ok || stored.From != "A" || stored.To != "C" || stored.Generation != 2 {
		t.Fatalf("Route(route-1) = %+v/%v, want the rerouted route", stored, ok)
	}
	routes := dispatch.Routes()
	if len(routes) != 1 || routes[0].To != "C" {
		t.Fatalf("Routes() = %+v, want the rerouted route only", routes)
	}
	fresh := scheduleCaravan(t, dispatch, "caravan-2", "route-1", 200)
	if fresh.RouteGeneration != 2 || fresh.TicketID != "ticket-2" {
		t.Fatalf("Schedule after reroute = %+v, want a ticket on generation 2", fresh)
	}
	if _, err := dispatch.Depart(fresh); !errors.Is(err, impl.ErrNoCargo) {
		t.Fatalf("Depart without cargo = %v, want ErrNoCargo", err)
	}
	loadCargo(t, dispatch, "caravan-2", "cargo-2", 4)
	report, err := dispatch.Depart(fresh)
	if err != nil {
		t.Fatalf("Depart: %v", err)
	}
	if report.From != "A" || report.To != "C" || report.Cargo != 4 || report.Generation != 2 {
		t.Fatalf("Depart after reroute = %+v, want A to C with four units", report)
	}
	if got := dispatch.PendingDepartures(); got != 1 {
		t.Fatalf("PendingDepartures() = %d, want the older ticket still planned", got)
	}
	if old.RouteGeneration != 1 {
		t.Fatalf("older ticket route generation = %d, want the generation it was planned on", old.RouteGeneration)
	}
	stats := dispatch.Stats()
	if stats.Reroutes != 1 || stats.Departs != 1 || stats.Rejected != 1 || stats.Revision != 7 {
		t.Fatalf("Stats() = %+v, want one reroute, one departure and one rejection", stats)
	}
}

func TestScheduleRejectsInvalidAndConflicts(t *testing.T) {
	dispatch := newDispatch(t, testCaravanConfig())
	addRoute(t, dispatch, "route-1", "A", "B")
	addRoute(t, dispatch, "route-2", "C", "D")
	if _, err := dispatch.Schedule("", "route-1", 100); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Schedule with an empty caravan = %v, want ErrInvalidArgument", err)
	}
	if _, err := dispatch.Schedule("caravan-1", "", 100); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Schedule with an empty route = %v, want ErrInvalidArgument", err)
	}
	if _, err := dispatch.Schedule("caravan-1", "route-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Schedule with a zero departure time = %v, want ErrInvalidArgument", err)
	}
	if _, err := dispatch.Schedule("caravan-1", "route-x", 100); !errors.Is(err, impl.ErrRouteUnknown) {
		t.Fatalf("Schedule on an unknown route = %v, want ErrRouteUnknown", err)
	}
	scheduleCaravan(t, dispatch, "caravan-1", "route-1", 100)
	if _, err := dispatch.Schedule("caravan-1", "route-2", 200); !errors.Is(err, impl.ErrCaravanScheduled) {
		t.Fatalf("Schedule for an already scheduled caravan = %v, want ErrCaravanScheduled", err)
	}
	if _, err := dispatch.Schedule("caravan-2", "route-1", 100); !errors.Is(err, impl.ErrDepartConflict) {
		t.Fatalf("Schedule on a taken departure slot = %v, want ErrDepartConflict", err)
	}
	scheduleCaravan(t, dispatch, "caravan-2", "route-1", 200)
	if got := dispatch.PendingDepartures(); got != 2 {
		t.Fatalf("PendingDepartures() = %d, want 2", got)
	}
	if got := dispatch.DepartureOrder(); len(got) != 2 || got[0] != "caravan-1" || got[1] != "caravan-2" {
		t.Fatalf("DepartureOrder() = %+v, want caravan-1 then caravan-2", got)
	}
	stats := dispatch.Stats()
	if stats.Caravans != 2 || stats.ScheduledTotal != 2 || stats.Rejected != 6 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want two caravans and six rejections", stats)
	}
}

func TestLoadRejectsOverCapacityAndUnknown(t *testing.T) {
	dispatch := newDispatch(t, testCaravanConfig())
	addRoute(t, dispatch, "route-1", "A", "B")
	scheduleCaravan(t, dispatch, "caravan-1", "route-1", 100)
	if _, err := dispatch.Load("", "cargo-1", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Load with an empty caravan = %v, want ErrInvalidArgument", err)
	}
	if _, err := dispatch.Load("caravan-1", "", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Load with an empty cargo = %v, want ErrInvalidArgument", err)
	}
	if _, err := dispatch.Load("caravan-1", "cargo-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Load with zero weight = %v, want ErrInvalidArgument", err)
	}
	if _, err := dispatch.Load("caravan-x", "cargo-1", 1); !errors.Is(err, impl.ErrCaravanUnknown) {
		t.Fatalf("Load on an unknown caravan = %v, want ErrCaravanUnknown", err)
	}
	if _, err := dispatch.Load("caravan-1", "cargo-1", 6); !errors.Is(err, impl.ErrCargoLimit) {
		t.Fatalf("Load beyond the cargo bound = %v, want ErrCargoLimit", err)
	}
	loadCargo(t, dispatch, "caravan-1", "cargo-1", 3)
	if _, err := dispatch.Load("caravan-1", "cargo-1", 1); !errors.Is(err, impl.ErrCargoExists) {
		t.Fatalf("duplicate Load = %v, want ErrCargoExists", err)
	}
	if _, err := dispatch.Load("caravan-1", "cargo-2", 3); !errors.Is(err, impl.ErrCargoLimit) {
		t.Fatalf("Load beyond the remaining cargo room = %v, want ErrCargoLimit", err)
	}
	if err := dispatch.Unload("caravan-1", "cargo-x"); !errors.Is(err, impl.ErrCargoUnknown) {
		t.Fatalf("Unload of unknown cargo = %v, want ErrCargoUnknown", err)
	}
	if err := dispatch.Unload("caravan-1", "cargo-1"); err != nil {
		t.Fatalf("Unload: %v", err)
	}
	manifest, ok := dispatch.Cargo("caravan-1")
	if !ok || manifest.Total != 0 || len(manifest.Entries) != 0 {
		t.Fatalf("Cargo(caravan-1) = %+v/%v, want the emptied manifest", manifest, ok)
	}
	stats := dispatch.Stats()
	if stats.Rejected != 8 || stats.CargoEntries != 0 || stats.CargoWeight != 0 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want eight rejections and no cargo", stats)
	}
}

func TestRouteAndCaravanCapacity(t *testing.T) {
	cfg := impl.CaravanConfig{MaxRoutes: 3, MaxCaravans: 2, MaxCargo: 5, RebuildBudget: 4}
	dispatch := newDispatch(t, cfg)
	addRoute(t, dispatch, "route-1", "A", "B")
	addRoute(t, dispatch, "route-2", "C", "D")
	addRoute(t, dispatch, "route-3", "E", "F")
	if _, err := dispatch.AddRoute("route-4", "G", "H"); !errors.Is(err, impl.ErrRouteLimit) {
		t.Fatalf("AddRoute beyond the route bound = %v, want ErrRouteLimit", err)
	}
	first := scheduleCaravan(t, dispatch, "caravan-1", "route-1", 100)
	scheduleCaravan(t, dispatch, "caravan-2", "route-2", 200)
	if _, err := dispatch.Schedule("caravan-3", "route-3", 300); !errors.Is(err, impl.ErrCaravanLimit) {
		t.Fatalf("Schedule beyond the caravan bound = %v, want ErrCaravanLimit", err)
	}
	if err := dispatch.CancelSchedule(first); err != nil {
		t.Fatalf("CancelSchedule: %v", err)
	}
	report, err := dispatch.Rebuild()
	if err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if report.Examined != 1 || report.Removed != 1 || report.Remaining != 0 || report.BudgetLeft != 3 {
		t.Fatalf("Rebuild = %+v, want the cancelled schedule dropped", report)
	}
	if got := dispatch.Routes(); len(got) != 3 {
		t.Fatalf("Routes() = %+v, want the three routes kept", got)
	}
	scheduleCaravan(t, dispatch, "caravan-3", "route-3", 300)
	if got := dispatch.DepartureOrder(); len(got) != 2 || got[0] != "caravan-2" || got[1] != "caravan-3" {
		t.Fatalf("DepartureOrder() = %+v, want caravan-2 and caravan-3", got)
	}
	stats := dispatch.Stats()
	if stats.Routes != 3 || stats.Caravans != 2 || stats.ScheduledTotal != 3 || stats.Cancelled != 0 || stats.Rejected != 2 || stats.Rebuilds != 1 {
		t.Fatalf("Stats() = %+v, want three routes and two live caravans", stats)
	}
}

func TestRebuildRespectsBudget(t *testing.T) {
	cfg := impl.CaravanConfig{MaxRoutes: 1, MaxCaravans: 24, MaxCargo: 5, RebuildBudget: 4}
	dispatch := newDispatch(t, cfg)
	addRoute(t, dispatch, "route-1", "A", "B")
	for i := 0; i < 24; i++ {
		scheduleCaravan(t, dispatch, fmt.Sprintf("caravan-%02d", i), "route-1", 100+i)
	}
	for i := 0; i < 12; i++ {
		ticket, ok := dispatch.ScheduleOf(fmt.Sprintf("caravan-%02d", i))
		if !ok {
			t.Fatalf("ScheduleOf(caravan-%02d) missing", i)
		}
		if err := dispatch.CancelSchedule(ticket); err != nil {
			t.Fatalf("CancelSchedule(caravan-%02d): %v", i, err)
		}
	}
	if got := dispatch.PendingRebuild(); got != 12 {
		t.Fatalf("PendingRebuild() = %d, want 12", got)
	}
	removed := 0
	passes := 0
	for dispatch.PendingRebuild() > 0 && passes < 10 {
		report, err := dispatch.Rebuild()
		if err != nil {
			t.Fatalf("Rebuild pass %d: %v", passes, err)
		}
		if report.Examined < 1 || report.Examined > cfg.RebuildBudget {
			t.Fatalf("Rebuild pass %d examined %d schedules, want between 1 and %d", passes, report.Examined, cfg.RebuildBudget)
		}
		if report.Removed != report.Examined {
			t.Fatalf("Rebuild pass %d removed %d of %d examined", passes, report.Removed, report.Examined)
		}
		if report.BudgetLeft != cfg.RebuildBudget-report.Examined {
			t.Fatalf("Rebuild pass %d budget left = %d, want %d", passes, report.BudgetLeft, cfg.RebuildBudget-report.Examined)
		}
		if report.Remaining != dispatch.PendingRebuild() {
			t.Fatalf("Rebuild pass %d remaining = %d, want %d", passes, report.Remaining, dispatch.PendingRebuild())
		}
		removed += report.Removed
		passes++
	}
	if removed != 12 || passes != 3 || dispatch.PendingRebuild() != 0 {
		t.Fatalf("rebuilt %d schedules over %d passes with %d pending, want 12 over 3 with none pending", removed, passes, dispatch.PendingRebuild())
	}
	if got := dispatch.PendingDepartures(); got != 12 {
		t.Fatalf("PendingDepartures() = %d, want 12", got)
	}
	if got := dispatch.DepartureOrder(); len(got) != 12 {
		t.Fatalf("DepartureOrder() = %+v, want twelve planned caravans", got)
	}
	if got := dispatch.Revision(); got != 37 {
		t.Fatalf("Revision() after rebuilding = %d, want 37", got)
	}
	empty, err := dispatch.Rebuild()
	if err != nil {
		t.Fatalf("empty Rebuild: %v", err)
	}
	if empty.Examined != 0 || empty.Removed != 0 || empty.Remaining != 0 || empty.BudgetLeft != cfg.RebuildBudget {
		t.Fatalf("empty Rebuild = %+v, want no work", empty)
	}
	stats := dispatch.Stats()
	if stats.Rebuilds != 3 || stats.ScheduledTotal != 24 || stats.Caravans != 12 || stats.Scheduled != 12 {
		t.Fatalf("Stats() = %+v, want three rebuild passes over 24 schedules", stats)
	}
}

func TestSnapshotRoundTripKeepsSchedule(t *testing.T) {
	cfg := testCaravanConfig()
	dispatch := newDispatch(t, cfg)
	addRoute(t, dispatch, "route-1", "A", "B")
	ticket := scheduleCaravan(t, dispatch, "caravan-1", "route-1", 100)
	loadCargo(t, dispatch, "caravan-1", "cargo-1", 3)
	second := scheduleCaravan(t, dispatch, "caravan-2", "route-1", 200)
	if err := dispatch.CancelSchedule(second); err != nil {
		t.Fatalf("CancelSchedule: %v", err)
	}
	data, err := dispatch.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewCaravanDispatch(impl.CaravanConfig{MaxRoutes: 1, MaxCaravans: 1, MaxCargo: 1, RebuildBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.Revision(); got != 5 {
		t.Fatalf("Revision() after restore = %d, want 5", got)
	}
	if got := fresh.Routes(); len(got) != 1 || got[0].RouteID != "route-1" {
		t.Fatalf("Routes() after restore = %+v, want route-1", got)
	}
	if got := fresh.PendingDepartures(); got != 1 {
		t.Fatalf("PendingDepartures() after restore = %d, want 1", got)
	}
	if got := fresh.PendingRebuild(); got != 1 {
		t.Fatalf("PendingRebuild() after restore = %d, want the cancelled schedule", got)
	}
	restored, ok := fresh.ScheduleOf("caravan-1")
	if !ok || restored.TicketID != ticket.TicketID || restored.Status != impl.SchedulePlanned || restored.RouteGeneration != 1 {
		t.Fatalf("ScheduleOf(caravan-1) after restore = %+v/%v, want the planned ticket", restored, ok)
	}
	manifest, ok := fresh.Cargo("caravan-1")
	if !ok || manifest.Total != 3 || len(manifest.Entries) != 1 || manifest.Entries[0].CargoID != "cargo-1" {
		t.Fatalf("Cargo(caravan-1) after restore = %+v/%v, want the three unit load", manifest, ok)
	}
	if got := fresh.DepartureOrder(); len(got) != 1 || got[0] != "caravan-1" {
		t.Fatalf("DepartureOrder() after restore = %+v, want caravan-1", got)
	}
	report, err := fresh.Depart(restored)
	if err != nil {
		t.Fatalf("Depart after restore: %v", err)
	}
	if report.Cargo != 3 || report.From != "A" || report.To != "B" {
		t.Fatalf("Depart after restore = %+v, want A to B with three units", report)
	}
	stats := fresh.Stats()
	if stats.Departs != 1 || stats.ScheduledTotal != 2 || stats.Cancelled != 1 || stats.Caravans != 2 || stats.Revision != 6 {
		t.Fatalf("Stats() after restore = %+v, want the restored dispatch plus one departure", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	dispatch := newDispatch(t, testCaravanConfig())
	addRoute(t, dispatch, "route-1", "A", "B")
	scheduleCaravan(t, dispatch, "caravan-1", "route-1", 100)
	good, err := dispatch.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-caravan-dispatch-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := dispatch.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := dispatch.Routes(); len(got) != 1 {
			t.Fatalf("Routes() after rejected payload %d = %+v, want the live route", i, got)
		}
		if got := dispatch.PendingDepartures(); got != 1 {
			t.Fatalf("PendingDepartures() after rejected payload %d = %d, want 1", i, got)
		}
		if got := dispatch.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", i, got)
		}
		if got := dispatch.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", i, got)
		}
		if _, ok := dispatch.Cargo("caravan-1"); !ok {
			t.Fatalf("Cargo(caravan-1) after rejected payload %d disappeared", i)
		}
	}
	scheduleCaravan(t, dispatch, "caravan-2", "route-1", 200)
	stats := dispatch.Stats()
	if stats.Rejected != 0 || stats.ScheduledTotal != 2 || stats.Revision != 3 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live dispatch untouched", stats)
	}
}

func TestDepartRejectsInvalidTickets(t *testing.T) {
	dispatch := newDispatch(t, testCaravanConfig())
	addRoute(t, dispatch, "route-1", "A", "B")
	if _, err := dispatch.Depart(impl.ScheduleTicket{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Depart with an empty ticket = %v, want ErrInvalidArgument", err)
	}
	if _, err := dispatch.Depart(impl.ScheduleTicket{TicketID: "ticket-x"}); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("Depart with an unknown ticket = %v, want ErrTicketUnknown", err)
	}
	ticket := scheduleCaravan(t, dispatch, "caravan-1", "route-1", 100)
	if _, err := dispatch.Depart(ticket); !errors.Is(err, impl.ErrNoCargo) {
		t.Fatalf("Depart without cargo = %v, want ErrNoCargo", err)
	}
	loadCargo(t, dispatch, "caravan-1", "cargo-1", 3)
	if err := dispatch.CancelSchedule(ticket); err != nil {
		t.Fatalf("CancelSchedule: %v", err)
	}
	if _, err := dispatch.Depart(ticket); !errors.Is(err, impl.ErrTicketClosed) {
		t.Fatalf("Depart on a cancelled ticket = %v, want ErrTicketClosed", err)
	}
	second := scheduleCaravan(t, dispatch, "caravan-2", "route-1", 200)
	if _, err := dispatch.RemoveRoute("route-1", dispatch.Generation()); !errors.Is(err, impl.ErrRouteInUse) {
		t.Fatalf("RemoveRoute with a planned caravan = %v, want ErrRouteInUse", err)
	}
	if err := dispatch.CancelSchedule(second); err != nil {
		t.Fatalf("CancelSchedule second: %v", err)
	}
	if _, err := dispatch.RemoveRoute("route-1", dispatch.Generation()); err != nil {
		t.Fatalf("RemoveRoute: %v", err)
	}
	if got := dispatch.Generation(); got != 2 {
		t.Fatalf("Generation() after RemoveRoute = %d, want 2", got)
	}
	if _, ok := dispatch.Route("route-1"); ok {
		t.Fatal("Route(route-1) reported a removed route")
	}
	if _, ok := dispatch.RouteFor("A", "B"); ok {
		t.Fatal("RouteFor(A, B) reported a removed route")
	}
	stats := dispatch.Stats()
	if stats.Routes != 0 || stats.Rejected != 5 || stats.Departs != 0 || stats.Revision != 7 {
		t.Fatalf("Stats() = %+v, want five rejections and no departure", stats)
	}
}

func TestParallelScheduleSeparateRoutes(t *testing.T) {
	cfg := impl.CaravanConfig{MaxRoutes: 8, MaxCaravans: 8, MaxCargo: 8, RebuildBudget: 4}
	dispatch := newDispatch(t, cfg)
	for i := 0; i < 6; i++ {
		addRoute(t, dispatch, fmt.Sprintf("route-%d", i), "A", fmt.Sprintf("B%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			caravanID := fmt.Sprintf("caravan-%d", index)
			routeID := fmt.Sprintf("route-%d", index)
			ticket, err := dispatch.Schedule(caravanID, routeID, 100+index)
			if err != nil {
				failures <- fmt.Errorf("Schedule(%s): %w", caravanID, err)
				return
			}
			if _, err := dispatch.Load(caravanID, fmt.Sprintf("cargo-%d", index), 1); err != nil {
				failures <- fmt.Errorf("Load(%s): %w", caravanID, err)
				return
			}
			if _, err := dispatch.Depart(ticket); err != nil {
				failures <- fmt.Errorf("Depart(%s): %w", caravanID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel caravan: %v", err)
	}
	if got := dispatch.PendingDepartures(); got != 0 {
		t.Fatalf("PendingDepartures() = %d, want 0", got)
	}
	if got := dispatch.DepartureOrder(); len(got) != 0 {
		t.Fatalf("DepartureOrder() = %+v, want no planned caravans", got)
	}
	if got := dispatch.Departures(); len(got) != 6 {
		t.Fatalf("Departures() = %+v, want six records", got)
	}
	if got := dispatch.Revision(); got != 24 {
		t.Fatalf("Revision() = %d, want 24 after six routes, schedules, loads and departures", got)
	}
	stats := dispatch.Stats()
	if stats.Routes != 6 || stats.Caravans != 6 || stats.ScheduledTotal != 6 || stats.Departs != 6 || stats.CargoEntries != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six settled caravans", stats)
	}
}
