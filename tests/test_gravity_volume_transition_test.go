package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-gravity-volume-transition"
)

func testGravityConfig() impl.GravityConfig {
	return impl.GravityConfig{MaxZones: 8, MaxEntities: 8, RebalanceBudget: 4}
}

func newGravityLedger(t *testing.T, cfg impl.GravityConfig) *impl.GravityVolumeLedger {
	t.Helper()
	return impl.NewGravityVolumeLedger(cfg)
}

func addGravityZone(t *testing.T, ledger *impl.GravityVolumeLedger, id string, low, high int, dir string, strength int) impl.GravityZone {
	t.Helper()
	zone, err := ledger.AddZone(impl.GravityZone{ID: id, Low: low, High: high, Dir: dir, Strength: strength})
	if err != nil {
		t.Fatalf("AddZone(%s, %d, %d, %s, %d): %v", id, low, high, dir, strength, err)
	}
	return zone
}

func enterGravityEntity(t *testing.T, ledger *impl.GravityVolumeLedger, entityID, zoneID string) impl.GravityEntity {
	t.Helper()
	entity, err := ledger.Enter(entityID, zoneID)
	if err != nil {
		t.Fatalf("Enter(%s, %s): %v", entityID, zoneID, err)
	}
	return entity
}

func launchGravityEntity(t *testing.T, ledger *impl.GravityVolumeLedger, entityID string, vx, vy int) impl.GravityEntity {
	t.Helper()
	entity, err := ledger.Launch(entityID, vx, vy)
	if err != nil {
		t.Fatalf("Launch(%s, %d, %d): %v", entityID, vx, vy, err)
	}
	return entity
}

func moveGravityEntity(t *testing.T, ledger *impl.GravityVolumeLedger, entityID string, y int) impl.GravityEntity {
	t.Helper()
	entity, err := ledger.Move(entityID, y)
	if err != nil {
		t.Fatalf("Move(%s, %d): %v", entityID, y, err)
	}
	return entity
}

func lookupGravityEntity(t *testing.T, ledger *impl.GravityVolumeLedger, entityID string) impl.GravityEntity {
	t.Helper()
	entity, ok, err := ledger.Entity(entityID)
	if err != nil {
		t.Fatalf("Entity(%s): %v", entityID, err)
	}
	if !ok {
		t.Fatalf("Entity(%s) is not tracked", entityID)
	}
	return entity
}

func TestNewGravityLedgerStartsEmpty(t *testing.T) {
	cfg := testGravityConfig()
	ledger := newGravityLedger(t, cfg)
	got, err := ledger.Config()
	if err != nil {
		t.Fatalf("Config(): %v", err)
	}
	if got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	generation, err := ledger.Generation()
	if err != nil {
		t.Fatalf("Generation(): %v", err)
	}
	if generation != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", generation)
	}
	revision, err := ledger.Revision()
	if err != nil {
		t.Fatalf("Revision(): %v", err)
	}
	if revision != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh ledger", revision)
	}
	stats, err := ledger.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Zones != 0 || stats.ActiveZones != 0 || stats.Entities != 0 || stats.Assigned != 0 || stats.Orphans != 0 || stats.Transitions != 0 || stats.Rejected != 0 || stats.Revision != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty ledger at generation 1", stats)
	}
	zones, err := ledger.Zones()
	if err != nil {
		t.Fatalf("Zones(): %v", err)
	}
	if len(zones) != 0 {
		t.Fatalf("Zones() = %+v, want none", zones)
	}
	if _, ok, err := ledger.Zone("zone-a"); err != nil || ok {
		t.Fatalf("Zone(zone-a) = %v/%v, want an unregistered zone", ok, err)
	}
	if _, ok, err := ledger.ZoneAt(0); err != nil || ok {
		t.Fatalf("ZoneAt(0) = %v/%v, want no zone", ok, err)
	}
	entities, err := ledger.Entities()
	if err != nil {
		t.Fatalf("Entities(): %v", err)
	}
	if len(entities) != 0 {
		t.Fatalf("Entities() = %+v, want none", entities)
	}
	orphans, err := ledger.Orphans()
	if err != nil {
		t.Fatalf("Orphans(): %v", err)
	}
	if len(orphans) != 0 {
		t.Fatalf("Orphans() = %+v, want none", orphans)
	}
	zone := addGravityZone(t, ledger, "zone-a", -100, 0, impl.GravityDown, 10)
	if !zone.Active || zone.Generation != 1 || zone.Members != 0 {
		t.Fatalf("AddZone = %+v, want an active first generation zone", zone)
	}
	if generation, err = ledger.Generation(); err != nil || generation != 2 {
		t.Fatalf("Generation() after one zone = %d/%v, want 2", generation, err)
	}
	entity := enterGravityEntity(t, ledger, "entity-a", "zone-a")
	if entity.Y != -100 || entity.VX != 0 || entity.VY != 0 || entity.ZoneID != "zone-a" || entity.ZoneGeneration != 1 || !entity.Assigned || entity.Revision != 2 {
		t.Fatalf("Enter = %+v, want a body at the lower edge of the first zone at revision 2", entity)
	}
	stats, err = ledger.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Zones != 1 || stats.ActiveZones != 1 || stats.Entities != 1 || stats.Assigned != 1 || stats.Revision != 2 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one zone and one assigned body", stats)
	}
}

func TestConfigureAppliesBoundsAndAdvancesGeneration(t *testing.T) {
	cfg := testGravityConfig()
	ledger := newGravityLedger(t, cfg)
	tight := impl.GravityConfig{MaxZones: 4, MaxEntities: 4, RebalanceBudget: 2}
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	got, err := ledger.Config()
	if err != nil {
		t.Fatalf("Config(): %v", err)
	}
	if got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	generation, err := ledger.Generation()
	if err != nil {
		t.Fatalf("Generation(): %v", err)
	}
	if generation != 2 {
		t.Fatalf("Generation() = %d, want 2 after one configuration", generation)
	}
	revision, err := ledger.Revision()
	if err != nil {
		t.Fatalf("Revision(): %v", err)
	}
	if revision != 1 {
		t.Fatalf("Revision() = %d, want 1 after one configuration", revision)
	}
	invalid := []impl.GravityConfig{
		{MaxZones: 0, MaxEntities: 4, RebalanceBudget: 2},
		{MaxZones: 4, MaxEntities: -1, RebalanceBudget: 2},
		{MaxZones: 4, MaxEntities: 4, RebalanceBudget: 0},
	}
	for index, bad := range invalid {
		if err := ledger.Configure(bad); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", index, err)
		}
	}
	if got, err = ledger.Config(); err != nil || got != tight {
		t.Fatalf("Config() after rejected bounds = %+v/%v, want %+v", got, err, tight)
	}
	if generation, err = ledger.Generation(); err != nil || generation != 2 {
		t.Fatalf("Generation() after rejected bounds = %d/%v, want 2", generation, err)
	}
	if revision, err = ledger.Revision(); err != nil || revision != 1 {
		t.Fatalf("Revision() after rejected bounds = %d/%v, want 1", revision, err)
	}
	wider := impl.GravityConfig{MaxZones: 6, MaxEntities: 6, RebalanceBudget: 3}
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure(wider): %v", err)
	}
	if generation, err = ledger.Generation(); err != nil || generation != 3 {
		t.Fatalf("Generation() = %d/%v, want 3", generation, err)
	}
	if revision, err = ledger.Revision(); err != nil || revision != 2 {
		t.Fatalf("Revision() = %d/%v, want 2", revision, err)
	}
}

func TestAddZoneRejectsInvalidShapeAndOverlap(t *testing.T) {
	ledger := newGravityLedger(t, testGravityConfig())
	bad := []impl.GravityZone{
		{ID: "", Low: -10, High: 0, Dir: impl.GravityDown, Strength: 10},
		{ID: "zone-x", Low: 5, High: 5, Dir: impl.GravityDown, Strength: 10},
		{ID: "zone-x", Low: -10, High: 0, Dir: "sideways", Strength: 10},
		{ID: "zone-x", Low: -10, High: 0, Dir: impl.GravityUp, Strength: 0},
	}
	for index, zone := range bad {
		if _, err := ledger.AddZone(zone); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("AddZone(invalid %d) = %v, want ErrInvalidArgument", index, err)
		}
	}
	first := addGravityZone(t, ledger, "zone-a", -100, 0, impl.GravityDown, 10)
	if first.Low != -100 || first.High != 0 || first.Dir != impl.GravityDown || first.Strength != 10 {
		t.Fatalf("AddZone = %+v, want the requested band, direction and strength", first)
	}
	if _, err := ledger.AddZone(impl.GravityZone{ID: "zone-a", Low: 0, High: 50, Dir: impl.GravityUp, Strength: 4}); !errors.Is(err, impl.ErrZoneExists) {
		t.Fatalf("duplicate AddZone = %v, want ErrZoneExists", err)
	}
	if _, err := ledger.AddZone(impl.GravityZone{ID: "zone-b", Low: -50, High: 50, Dir: impl.GravityUp, Strength: 4}); !errors.Is(err, impl.ErrZoneOverlap) {
		t.Fatalf("overlapping AddZone = %v, want ErrZoneOverlap", err)
	}
	second := addGravityZone(t, ledger, "zone-b", 0, 100, impl.GravityUp, 4)
	if second.Generation != 1 {
		t.Fatalf("AddZone(zone-b).Generation = %d, want 1", second.Generation)
	}
	stats, err := ledger.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Zones != 2 || stats.ActiveZones != 2 || stats.Rejected != 6 || stats.Revision != 2 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want two zones, six rejections and generation 3", stats)
	}
}

func TestEnterAssignsEntityToCoveringZone(t *testing.T) {
	ledger := newGravityLedger(t, testGravityConfig())
	addGravityZone(t, ledger, "zone-a", -100, 0, impl.GravityDown, 10)
	addGravityZone(t, ledger, "zone-b", 0, 100, impl.GravityUp, 4)
	first := enterGravityEntity(t, ledger, "entity-a", "zone-a")
	if first.Y != -100 || first.ZoneID != "zone-a" || first.ZoneGeneration != 1 || !first.Assigned || first.Revision != 3 {
		t.Fatalf("Enter(entity-a) = %+v, want the lower edge of zone-a at revision 3", first)
	}
	second := enterGravityEntity(t, ledger, "entity-b", "zone-b")
	if second.Y != 0 || second.ZoneID != "zone-b" || second.Revision != 4 {
		t.Fatalf("Enter(entity-b) = %+v, want the lower edge of zone-b at revision 4", second)
	}
	zone, ok, err := ledger.ZoneOf("entity-a")
	if err != nil || !ok || zone.ID != "zone-a" || zone.Members != 1 {
		t.Fatalf("ZoneOf(entity-a) = %+v/%v/%v, want zone-a with one member", zone, ok, err)
	}
	if zone, ok, err = ledger.ZoneAt(-50); err != nil || !ok || zone.ID != "zone-a" {
		t.Fatalf("ZoneAt(-50) = %+v/%v/%v, want zone-a", zone, ok, err)
	}
	if zone, ok, err = ledger.ZoneAt(-100); err != nil || !ok || zone.ID != "zone-a" {
		t.Fatalf("ZoneAt(-100) = %+v/%v/%v, want zone-a at its lower edge", zone, ok, err)
	}
	if zone, ok, err = ledger.ZoneAt(0); err != nil || !ok || zone.ID != "zone-b" {
		t.Fatalf("ZoneAt(0) = %+v/%v/%v, want zone-b at its lower edge", zone, ok, err)
	}
	if _, ok, err = ledger.ZoneAt(100); err != nil || ok {
		t.Fatalf("ZoneAt(100) = %v/%v, want no zone on the upper edge", ok, err)
	}
	if _, ok, err = ledger.ZoneOf("entity-z"); err != nil || ok {
		t.Fatalf("ZoneOf(entity-z) = %v/%v, want no zone for an untracked body", ok, err)
	}
	members, err := ledger.EntitiesInZone("zone-a")
	if err != nil {
		t.Fatalf("EntitiesInZone(zone-a): %v", err)
	}
	if len(members) != 1 || members[0] != "entity-a" {
		t.Fatalf("EntitiesInZone(zone-a) = %+v, want entity-a", members)
	}
	stats, err := ledger.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Entities != 2 || stats.Assigned != 2 || stats.Orphans != 0 || stats.Rejected != 0 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want two assigned bodies", stats)
	}
}

func TestMoveAcrossBoundaryReprojectsVelocity(t *testing.T) {
	ledger := newGravityLedger(t, testGravityConfig())
	addGravityZone(t, ledger, "zone-a", -100, 0, impl.GravityDown, 10)
	addGravityZone(t, ledger, "zone-b", 0, 100, impl.GravityUp, 4)
	enterGravityEntity(t, ledger, "entity-a", "zone-a")
	launched := launchGravityEntity(t, ledger, "entity-a", 3, -30)
	if launched.VX != 3 || launched.VY != -30 || launched.Revision != 4 {
		t.Fatalf("Launch = %+v, want velocity (3, -30) at revision 4", launched)
	}
	inside := moveGravityEntity(t, ledger, "entity-a", -20)
	if inside.Y != -20 || inside.ZoneID != "zone-a" || inside.VY != -30 || inside.Revision != 5 {
		t.Fatalf("Move inside the zone = %+v, want the same zone and velocity", inside)
	}
	crossed := moveGravityEntity(t, ledger, "entity-a", 10)
	if crossed.ZoneID != "zone-b" || crossed.ZoneGeneration != 1 || crossed.Y != 10 {
		t.Fatalf("Move across the boundary = %+v, want zone-b", crossed)
	}
	if crossed.VX != 3 || crossed.VY != 12 {
		t.Fatalf("Move across the boundary velocity = (%d, %d), want (3, 12)", crossed.VX, crossed.VY)
	}
	if crossed.Revision != 6 {
		t.Fatalf("Move across the boundary revision = %d, want 6", crossed.Revision)
	}
	settled := moveGravityEntity(t, ledger, "entity-a", 50)
	if settled.ZoneID != "zone-b" || settled.VY != 12 || settled.Revision != 7 {
		t.Fatalf("Move inside the new zone = %+v, want the same velocity at revision 7", settled)
	}
	stats, err := ledger.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Transitions != 1 || stats.Rejected != 0 || stats.Assigned != 1 {
		t.Fatalf("Stats() = %+v, want one transition and one assigned body", stats)
	}
}

func TestTransitionRecordsTargetGeneration(t *testing.T) {
	ledger := newGravityLedger(t, testGravityConfig())
	addGravityZone(t, ledger, "zone-a", -100, 0, impl.GravityDown, 10)
	addGravityZone(t, ledger, "zone-b", 0, 100, impl.GravityUp, 4)
	enterGravityEntity(t, ledger, "entity-a", "zone-a")
	launchGravityEntity(t, ledger, "entity-a", 2, -30)
	report, err := ledger.Transition("entity-a", "zone-b", 10)
	if err != nil {
		t.Fatalf("Transition: %v", err)
	}
	if report.EntityID != "entity-a" || report.FromZone != "zone-a" || report.ToZone != "zone-b" {
		t.Fatalf("Transition = %+v, want zone-a to zone-b for entity-a", report)
	}
	if report.FromGen != 1 || report.ToGen != 1 || report.VX != 2 || report.VY != 12 || report.Revision != 5 {
		t.Fatalf("Transition = %+v, want generations 1/1, velocity (2, 12) and revision 5", report)
	}
	stored := lookupGravityEntity(t, ledger, "entity-a")
	if stored.ZoneID != "zone-b" || stored.ZoneGeneration != 1 || stored.Y != 10 || stored.VY != 12 {
		t.Fatalf("Entity after Transition = %+v, want the migrated body", stored)
	}
	disabled, err := ledger.DisableZone("zone-b")
	if err != nil {
		t.Fatalf("DisableZone: %v", err)
	}
	if disabled.Orphaned != 1 || disabled.Generation != 4 || disabled.Revision != 6 {
		t.Fatalf("DisableZone = %+v, want one orphan at generation 4 and revision 6", disabled)
	}
	reborn := addGravityZone(t, ledger, "zone-b", 100, 200, impl.GravityDown, 2)
	if !reborn.Active || reborn.Generation != 2 || reborn.Low != 100 || reborn.High != 200 {
		t.Fatalf("re-registered zone = %+v, want an active second generation band", reborn)
	}
	second := enterGravityEntity(t, ledger, "entity-b", "zone-b")
	if second.Y != 100 || second.ZoneGeneration != 2 || second.Revision != 8 {
		t.Fatalf("Enter after re-registration = %+v, want generation 2 at revision 8", second)
	}
	stats, err := ledger.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Zones != 2 || stats.ActiveZones != 2 || stats.Entities != 2 || stats.Transitions != 1 || stats.Generation != 5 {
		t.Fatalf("Stats() = %+v, want two zones and one transition", stats)
	}
}

func TestDisableZoneDetachesMembersAndRebalance(t *testing.T) {
	ledger := newGravityLedger(t, testGravityConfig())
	addGravityZone(t, ledger, "zone-a", -100, 0, impl.GravityDown, 10)
	enterGravityEntity(t, ledger, "entity-a", "zone-a")
	enterGravityEntity(t, ledger, "entity-b", "zone-a")
	enterGravityEntity(t, ledger, "entity-c", "zone-a")
	report, err := ledger.DisableZone("zone-a")
	if err != nil {
		t.Fatalf("DisableZone: %v", err)
	}
	if report.ZoneID != "zone-a" || report.Orphaned != 3 || report.Generation != 3 || report.Revision != 5 {
		t.Fatalf("DisableZone = %+v, want three orphans at generation 3 and revision 5", report)
	}
	stats, err := ledger.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.ActiveZones != 0 || stats.Entities != 3 || stats.Assigned != 0 || stats.Orphans != 3 {
		t.Fatalf("Stats() = %+v, want three unassigned bodies and no active zone", stats)
	}
	orphans, err := ledger.Orphans()
	if err != nil {
		t.Fatalf("Orphans(): %v", err)
	}
	if len(orphans) != 3 || orphans[0] != "entity-a" || orphans[1] != "entity-b" || orphans[2] != "entity-c" {
		t.Fatalf("Orphans() = %+v, want the three detached bodies in order", orphans)
	}
	addGravityZone(t, ledger, "zone-c", -100, 0, impl.GravityUp, 5)
	rebalanced, err := ledger.Rebalance()
	if err != nil {
		t.Fatalf("Rebalance: %v", err)
	}
	if rebalanced.Examined != 3 || rebalanced.Rehomed != 3 || rebalanced.Remaining != 0 || rebalanced.BudgetLeft != 1 || rebalanced.Generation != 5 {
		t.Fatalf("Rebalance = %+v, want three rehomed bodies at generation 5", rebalanced)
	}
	stored := lookupGravityEntity(t, ledger, "entity-a")
	if stored.ZoneID != "zone-c" || stored.ZoneGeneration != 1 || !stored.Assigned || stored.Y != -100 {
		t.Fatalf("Entity after Rebalance = %+v, want zone-c at the original position", stored)
	}
	stats, err = ledger.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Orphans != 0 || stats.Assigned != 3 || stats.Rejected != 0 || stats.Revision != 9 {
		t.Fatalf("Stats() after Rebalance = %+v, want three assigned bodies at revision 9", stats)
	}
}

func TestEnterRejectsUnknownDisabledAndDuplicate(t *testing.T) {
	ledger := newGravityLedger(t, testGravityConfig())
	if _, err := ledger.Enter("", "zone-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enter with an empty entity = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Enter("entity-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enter with an empty zone = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Enter("entity-a", "zone-x"); !errors.Is(err, impl.ErrZoneUnknown) {
		t.Fatalf("Enter with an unknown zone = %v, want ErrZoneUnknown", err)
	}
	addGravityZone(t, ledger, "zone-a", -100, 0, impl.GravityDown, 10)
	addGravityZone(t, ledger, "zone-b", 0, 100, impl.GravityUp, 4)
	accepted := enterGravityEntity(t, ledger, "entity-a", "zone-a")
	if _, err := ledger.Enter("entity-a", "zone-a"); !errors.Is(err, impl.ErrEntityExists) {
		t.Fatalf("duplicate Enter = %v, want ErrEntityExists", err)
	}
	if _, err := ledger.DisableZone("zone-b"); err != nil {
		t.Fatalf("DisableZone: %v", err)
	}
	if _, err := ledger.Enter("entity-b", "zone-b"); !errors.Is(err, impl.ErrZoneDisabled) {
		t.Fatalf("Enter into a retired zone = %v, want ErrZoneDisabled", err)
	}
	still := lookupGravityEntity(t, ledger, "entity-a")
	if still.Y != accepted.Y || still.ZoneID != accepted.ZoneID || still.Revision != accepted.Revision {
		t.Fatalf("Entity after rejected entries = %+v, want the accepted body untouched", still)
	}
	stats, err := ledger.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rejected != 5 || stats.Entities != 1 || stats.Assigned != 1 {
		t.Fatalf("Stats() = %+v, want five rejections and one body", stats)
	}
}

func TestMoveRejectsUnknownAndUncoveredPosition(t *testing.T) {
	ledger := newGravityLedger(t, testGravityConfig())
	addGravityZone(t, ledger, "zone-a", -100, 0, impl.GravityDown, 10)
	enterGravityEntity(t, ledger, "entity-a", "zone-a")
	if _, err := ledger.Move("entity-x", -10); !errors.Is(err, impl.ErrEntityUnknown) {
		t.Fatalf("Move of an unknown entity = %v, want ErrEntityUnknown", err)
	}
	if _, err := ledger.Launch("entity-x", 1, 1); !errors.Is(err, impl.ErrEntityUnknown) {
		t.Fatalf("Launch of an unknown entity = %v, want ErrEntityUnknown", err)
	}
	if _, err := ledger.Move("entity-a", 500); !errors.Is(err, impl.ErrNoZone) {
		t.Fatalf("Move outside every zone = %v, want ErrNoZone", err)
	}
	stored := lookupGravityEntity(t, ledger, "entity-a")
	if stored.Y != -100 || stored.Revision != 2 {
		t.Fatalf("Entity after a rejected Move = %+v, want the original position and revision", stored)
	}
	moved := moveGravityEntity(t, ledger, "entity-a", -50)
	if moved.Y != -50 || moved.ZoneID != "zone-a" || moved.Revision != 3 {
		t.Fatalf("Move inside the zone = %+v, want position -50 at revision 3", moved)
	}
	if _, err := ledger.Exit("entity-x"); !errors.Is(err, impl.ErrEntityUnknown) {
		t.Fatalf("Exit of an unknown entity = %v, want ErrEntityUnknown", err)
	}
}

func TestTransitionRejectsBadTargets(t *testing.T) {
	ledger := newGravityLedger(t, testGravityConfig())
	addGravityZone(t, ledger, "zone-a", -100, 0, impl.GravityDown, 10)
	addGravityZone(t, ledger, "zone-b", 0, 100, impl.GravityUp, 4)
	addGravityZone(t, ledger, "zone-c", 200, 300, impl.GravityDown, 6)
	if _, err := ledger.DisableZone("zone-c"); err != nil {
		t.Fatalf("DisableZone: %v", err)
	}
	enterGravityEntity(t, ledger, "entity-a", "zone-a")
	if _, err := ledger.Transition("entity-a", "zone-a", -50); !errors.Is(err, impl.ErrAlreadyInZone) {
		t.Fatalf("Transition to the current zone = %v, want ErrAlreadyInZone", err)
	}
	if _, err := ledger.Transition("entity-a", "zone-b", 200); !errors.Is(err, impl.ErrOutsideZone) {
		t.Fatalf("Transition outside the target band = %v, want ErrOutsideZone", err)
	}
	if _, err := ledger.Transition("entity-a", "zone-x", 10); !errors.Is(err, impl.ErrZoneUnknown) {
		t.Fatalf("Transition to an unknown zone = %v, want ErrZoneUnknown", err)
	}
	if _, err := ledger.Transition("entity-a", "zone-c", 250); !errors.Is(err, impl.ErrZoneDisabled) {
		t.Fatalf("Transition to a retired zone = %v, want ErrZoneDisabled", err)
	}
	if _, err := ledger.Transition("entity-x", "zone-b", 10); !errors.Is(err, impl.ErrEntityUnknown) {
		t.Fatalf("Transition of an unknown entity = %v, want ErrEntityUnknown", err)
	}
	stored := lookupGravityEntity(t, ledger, "entity-a")
	if stored.ZoneID != "zone-a" || stored.Revision != 5 {
		t.Fatalf("Entity after rejected transitions = %+v, want zone-a at revision 5", stored)
	}
	stats, err := ledger.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rejected != 5 || stats.Transitions != 0 {
		t.Fatalf("Stats() = %+v, want five rejections and no transition", stats)
	}
}

func TestZoneAndEntityCapacity(t *testing.T) {
	cfg := impl.GravityConfig{MaxZones: 2, MaxEntities: 2, RebalanceBudget: 2}
	ledger := newGravityLedger(t, cfg)
	addGravityZone(t, ledger, "zone-a", -100, 0, impl.GravityDown, 10)
	addGravityZone(t, ledger, "zone-b", 0, 100, impl.GravityUp, 4)
	if _, err := ledger.AddZone(impl.GravityZone{ID: "zone-c", Low: 200, High: 300, Dir: impl.GravityDown, Strength: 2}); !errors.Is(err, impl.ErrZoneLimit) {
		t.Fatalf("AddZone beyond the zone bound = %v, want ErrZoneLimit", err)
	}
	enterGravityEntity(t, ledger, "entity-a", "zone-a")
	enterGravityEntity(t, ledger, "entity-b", "zone-b")
	if _, err := ledger.Enter("entity-c", "zone-a"); !errors.Is(err, impl.ErrEntityLimit) {
		t.Fatalf("Enter beyond the entity bound = %v, want ErrEntityLimit", err)
	}
	exited, err := ledger.Exit("entity-a")
	if err != nil {
		t.Fatalf("Exit: %v", err)
	}
	if exited.ID != "entity-a" || exited.ZoneID != "zone-a" {
		t.Fatalf("Exit = %+v, want the released body", exited)
	}
	third := enterGravityEntity(t, ledger, "entity-c", "zone-a")
	if third.Revision != 6 {
		t.Fatalf("Enter after a release = %+v, want revision 6", third)
	}
	stats, err := ledger.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Zones != 2 || stats.Entities != 2 || stats.Assigned != 2 || stats.Rejected != 2 || stats.Revision != 6 {
		t.Fatalf("Stats() = %+v, want two zones, two bodies and two rejections", stats)
	}
}

func TestRebalanceRespectsBudget(t *testing.T) {
	cfg := impl.GravityConfig{MaxZones: 8, MaxEntities: 16, RebalanceBudget: 5}
	ledger := newGravityLedger(t, cfg)
	addGravityZone(t, ledger, "zone-a", -1000, 0, impl.GravityDown, 10)
	ids := make([]string, 12)
	for index := 0; index < 12; index++ {
		ids[index] = fmt.Sprintf("entity-%02d", index)
		enterGravityEntity(t, ledger, ids[index], "zone-a")
	}
	if _, err := ledger.DisableZone("zone-a"); err != nil {
		t.Fatalf("DisableZone: %v", err)
	}
	addGravityZone(t, ledger, "zone-b", -1000, 0, impl.GravityUp, 3)
	first, err := ledger.Rebalance()
	if err != nil {
		t.Fatalf("Rebalance: %v", err)
	}
	if first.Examined != 5 || first.Rehomed != 5 || first.Remaining != 7 || first.BudgetLeft != 0 || first.Generation != 5 {
		t.Fatalf("first Rebalance = %+v, want five of twelve bodies", first)
	}
	second, err := ledger.Rebalance()
	if err != nil {
		t.Fatalf("second Rebalance: %v", err)
	}
	if second.Examined != 5 || second.Rehomed != 5 || second.Remaining != 2 || second.BudgetLeft != 0 || second.Generation != 6 {
		t.Fatalf("second Rebalance = %+v, want five more bodies", second)
	}
	third, err := ledger.Rebalance()
	if err != nil {
		t.Fatalf("third Rebalance: %v", err)
	}
	if third.Examined != 2 || third.Rehomed != 2 || third.Remaining != 0 || third.BudgetLeft != 3 || third.Generation != 7 {
		t.Fatalf("third Rebalance = %+v, want the last two bodies", third)
	}
	empty, err := ledger.Rebalance()
	if err != nil {
		t.Fatalf("empty Rebalance: %v", err)
	}
	if empty.Examined != 0 || empty.Rehomed != 0 || empty.Remaining != 0 || empty.BudgetLeft != 5 || empty.Generation != 7 {
		t.Fatalf("empty Rebalance = %+v, want no change at generation 7", empty)
	}
	for _, id := range ids {
		stored := lookupGravityEntity(t, ledger, id)
		if !stored.Assigned || stored.ZoneID != "zone-b" || stored.Y != -1000 {
			t.Fatalf("Entity(%s) after the passes = %+v, want zone-b", id, stored)
		}
	}
	stats, err := ledger.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Entities != 12 || stats.Assigned != 12 || stats.Orphans != 0 || stats.Revision != 27 || stats.Transitions != 0 {
		t.Fatalf("Stats() = %+v, want twelve assigned bodies at revision 27", stats)
	}
}

func TestSnapshotRoundTripKeepsAssignments(t *testing.T) {
	cfg := testGravityConfig()
	ledger := newGravityLedger(t, cfg)
	addGravityZone(t, ledger, "zone-a", -100, 0, impl.GravityDown, 10)
	addGravityZone(t, ledger, "zone-b", 0, 100, impl.GravityUp, 4)
	enterGravityEntity(t, ledger, "entity-a", "zone-a")
	launchGravityEntity(t, ledger, "entity-a", 1, -20)
	enterGravityEntity(t, ledger, "entity-b", "zone-b")
	payload, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(payload) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewGravityVolumeLedger(impl.GravityConfig{MaxZones: 1, MaxEntities: 1, RebalanceBudget: 1})
	if err := fresh.Restore(payload); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	got, err := fresh.Config()
	if err != nil {
		t.Fatalf("Config() after Restore: %v", err)
	}
	if got != cfg {
		t.Fatalf("Config() after Restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if generation, err := fresh.Generation(); err != nil || generation != 3 {
		t.Fatalf("Generation() after Restore = %d/%v, want 3", generation, err)
	}
	if revision, err := fresh.Revision(); err != nil || revision != 5 {
		t.Fatalf("Revision() after Restore = %d/%v, want 5", revision, err)
	}
	stored := lookupGravityEntity(t, fresh, "entity-a")
	if stored.VY != -20 || stored.VX != 1 || stored.ZoneID != "zone-a" || stored.ZoneGeneration != 1 {
		t.Fatalf("Entity(entity-a) after Restore = %+v, want the saved velocity and zone", stored)
	}
	if zone, ok, err := fresh.ZoneOf("entity-b"); err != nil || !ok || zone.ID != "zone-b" {
		t.Fatalf("ZoneOf(entity-b) after Restore = %+v/%v/%v, want zone-b", zone, ok, err)
	}
	migrated := moveGravityEntity(t, fresh, "entity-a", 30)
	if migrated.ZoneID != "zone-b" || migrated.VY != 8 || migrated.Revision != 6 {
		t.Fatalf("Move after Restore = %+v, want zone-b at velocity 8 and revision 6", migrated)
	}
	addGravityZone(t, fresh, "zone-c", 200, 300, impl.GravityDown, 2)
	if zone, ok, err := fresh.ZoneAt(250); err != nil || !ok || zone.ID != "zone-c" {
		t.Fatalf("ZoneAt(250) after Restore = %+v/%v/%v, want zone-c", zone, ok, err)
	}
	stats, err := fresh.Stats()
	if err != nil {
		t.Fatalf("Stats() after Restore: %v", err)
	}
	if stats.Zones != 3 || stats.Entities != 2 || stats.Assigned != 2 || stats.Transitions != 1 || stats.Revision != 7 {
		t.Fatalf("Stats() after Restore = %+v, want the saved bodies plus one transition", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	ledger := newGravityLedger(t, testGravityConfig())
	addGravityZone(t, ledger, "zone-a", -100, 0, impl.GravityDown, 10)
	enterGravityEntity(t, ledger, "entity-a", "zone-a")
	launchGravityEntity(t, ledger, "entity-a", 0, -25)
	payload, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(payload) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(payload))
	}
	bad := [][]byte{
		nil,
		[]byte("not-a-gravity-snapshot"),
		payload[:len(payload)/2],
		payload[:len(payload)-1],
	}
	for index, data := range bad {
		if err := ledger.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(data), err)
		}
	}
	stored := lookupGravityEntity(t, ledger, "entity-a")
	if stored.Y != -100 || stored.VY != -25 || stored.ZoneID != "zone-a" || stored.Revision != 3 {
		t.Fatalf("Entity after rejected payloads = %+v, want the live body untouched", stored)
	}
	if revision, err := ledger.Revision(); err != nil || revision != 3 {
		t.Fatalf("Revision() after rejected payloads = %d/%v, want 3", revision, err)
	}
	if generation, err := ledger.Generation(); err != nil || generation != 2 {
		t.Fatalf("Generation() after rejected payloads = %d/%v, want 2", generation, err)
	}
	recovered := moveGravityEntity(t, ledger, "entity-a", -40)
	if recovered.Y != -40 || recovered.Revision != 4 {
		t.Fatalf("Move after rejected payloads = %+v, want the live ledger to continue at revision 4", recovered)
	}
}

func TestParallelEntitiesInSeparateZones(t *testing.T) {
	cfg := impl.GravityConfig{MaxZones: 4, MaxEntities: 16, RebalanceBudget: 4}
	ledger := newGravityLedger(t, cfg)
	addGravityZone(t, ledger, "zone-a", -100, 0, impl.GravityDown, 10)
	addGravityZone(t, ledger, "zone-b", 0, 100, impl.GravityUp, 4)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			entityID := fmt.Sprintf("entity-%d", slot)
			zoneID := "zone-a"
			targetY := -10
			if slot%2 == 1 {
				zoneID = "zone-b"
				targetY = 50
			}
			if _, err := ledger.Enter(entityID, zoneID); err != nil {
				failures <- fmt.Errorf("Enter(%s, %s): %w", entityID, zoneID, err)
				return
			}
			if _, err := ledger.Launch(entityID, 0, -10); err != nil {
				failures <- fmt.Errorf("Launch(%s): %w", entityID, err)
				return
			}
			if _, err := ledger.Move(entityID, targetY); err != nil {
				failures <- fmt.Errorf("Move(%s, %d): %w", entityID, targetY, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel body: %v", err)
	}
	for index := 0; index < 6; index++ {
		entityID := fmt.Sprintf("entity-%d", index)
		stored := lookupGravityEntity(t, ledger, entityID)
		expectedZone := "zone-a"
		expectedY := -10
		if index%2 == 1 {
			expectedZone = "zone-b"
			expectedY = 50
		}
		if !stored.Assigned || stored.ZoneID != expectedZone || stored.Y != expectedY || stored.VY != -10 {
			t.Fatalf("Entity(%s) = %+v, want zone %s at position %d", entityID, stored, expectedZone, expectedY)
		}
	}
	stats, err := ledger.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Entities != 6 || stats.Assigned != 6 || stats.Orphans != 0 || stats.Rejected != 0 || stats.Transitions != 0 {
		t.Fatalf("Stats() = %+v, want six independently assigned bodies", stats)
	}
	if stats.Revision != 20 {
		t.Fatalf("Revision() = %d, want 20 after two zones and eighteen body operations", stats.Revision)
	}
	if err := ledger.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}
