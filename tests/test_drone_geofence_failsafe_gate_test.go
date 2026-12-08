package task

import (
	"errors"
	"reflect"
	"testing"

	impl "gsb/batch67-go-safety-other-03"
)

func baseFenceConfig() impl.FenceConfig {
	return impl.FenceConfig{
		FenceSignature:    "fence-sig-1",
		LookaheadSeconds:  3,
		HomeX:             0,
		HomeY:             0,
		MaxAltitudeM:      120,
		MinAltitudeM:      5,
		DescendRateMps:    5,
		MaxBorderAttempts: 3,
		MaxLinkLosses:     3,
		MaxReturns:        3,
	}
}

func baseZones() []impl.Zone {
	return []impl.Zone{
		{ID: "zone-allow", Kind: "allow", CenterX: 0, CenterY: 0, RadiusM: 500, MaxAltitudeM: 120, FromSec: 0, ToSec: 10000},
		{ID: "zone-limit", Kind: "limit", CenterX: 300, CenterY: 0, RadiusM: 100, MaxAltitudeM: 60, FromSec: 0, ToSec: 10000},
		{ID: "zone-nofly", Kind: "no-fly", CenterX: 450, CenterY: 0, RadiusM: 50, MaxAltitudeM: 0, FromSec: 0, ToSec: 10000},
	}
}

func fenceSnapshot(generation, validTo int64) impl.FenceSnapshot {
	return impl.FenceSnapshot{
		Generation: generation,
		Zones:      baseZones(),
		Signature:  "fence-sig-1",
		ValidFrom:  0,
		ValidTo:    validTo,
	}
}

func newDroneGate(cfg impl.FenceConfig) *impl.DroneGeofenceFailsafeGate {
	return impl.NewDroneGeofenceFailsafeGate(cfg)
}

func mustLoadFence(t *testing.T, g *impl.DroneGeofenceFailsafeGate, snap impl.FenceSnapshot) {
	t.Helper()
	if err := g.LoadFence(snap); err != nil {
		t.Fatalf("LoadFence(gen %d) failed: %v", snap.Generation, err)
	}
}

func mustSetPose(t *testing.T, g *impl.DroneGeofenceFailsafeGate, pose impl.FlightPose) {
	t.Helper()
	if err := g.SetPose(pose); err != nil {
		t.Fatalf("SetPose(%+v) failed: %v", pose, err)
	}
}

func mustEvaluate(t *testing.T, g *impl.DroneGeofenceFailsafeGate) impl.FenceDecision {
	t.Helper()
	decision, err := g.Evaluate()
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	return decision
}

func TestLoadFenceValidation(t *testing.T) {
	g := newDroneGate(baseFenceConfig())
	g.SetNow(1000)
	mustLoadFence(t, g, fenceSnapshot(1, 10000))
	if g.Generation() != 1 {
		t.Fatalf("generation = %d, want 1", g.Generation())
	}
	if err := g.LoadFence(fenceSnapshot(1, 10000)); !errors.Is(err, impl.ErrStaleFence) {
		t.Fatalf("same generation error = %v, want ErrStaleFence", err)
	}
	badSig := fenceSnapshot(2, 10000)
	badSig.Signature = "forged"
	if err := g.LoadFence(badSig); !errors.Is(err, impl.ErrBadFenceSignature) {
		t.Fatalf("bad signature error = %v, want ErrBadFenceSignature", err)
	}
	badZone := fenceSnapshot(2, 10000)
	badZone.Zones[0].Kind = "watch"
	if err := g.LoadFence(badZone); !errors.Is(err, impl.ErrInvalidFence) {
		t.Fatalf("bad zone error = %v, want ErrInvalidFence", err)
	}
	if g.Generation() != 1 {
		t.Fatalf("generation after rejected loads = %d, want 1", g.Generation())
	}
}

func TestExpiredFenceAllowsOnlyAllowedZone(t *testing.T) {
	g := newDroneGate(baseFenceConfig())
	g.SetNow(800)
	mustLoadFence(t, g, fenceSnapshot(1, 500))
	if state := g.State(); state.FenceValid {
		t.Fatalf("state = %+v, want an expired fence", state)
	}
	mustSetPose(t, g, impl.FlightPose{X: 0, Y: 0, AltitudeM: 50})
	hold := mustEvaluate(t, g)
	if hold.Action != "hold" || hold.Reason != "fence-expired" {
		t.Fatalf("allowed zone decision = %+v, want hold under the expired fence", hold)
	}
	mustSetPose(t, g, impl.FlightPose{X: 300, Y: 0, AltitudeM: 50})
	land := mustEvaluate(t, g)
	if land.Action != "land" {
		t.Fatalf("limited zone decision = %+v, want land under the expired fence", land)
	}
	if !g.State().Landed {
		t.Fatal("aircraft not marked landed after the protection action")
	}
}

func TestPoseValidationAndZoneClassification(t *testing.T) {
	g := newDroneGate(baseFenceConfig())
	g.SetNow(1000)
	mustLoadFence(t, g, fenceSnapshot(1, 10000))
	if err := g.SetPose(impl.FlightPose{X: 0, Y: 0, AltitudeM: -1}); !errors.Is(err, impl.ErrInvalidPose) {
		t.Fatalf("negative altitude error = %v, want ErrInvalidPose", err)
	}
	if err := g.SetPose(impl.FlightPose{X: 0, Y: 0, AltitudeM: 130}); !errors.Is(err, impl.ErrInvalidPose) {
		t.Fatalf("altitude above ceiling error = %v, want ErrInvalidPose", err)
	}
	cases := []struct {
		x, y float64
		kind string
	}{
		{x: 100, y: 0, kind: "allow"},
		{x: 300, y: 0, kind: "limit"},
		{x: 450, y: 0, kind: "no-fly"},
	}
	for _, tc := range cases {
		mustSetPose(t, g, impl.FlightPose{X: tc.x, Y: tc.y, AltitudeM: 50})
		if state := g.State(); state.ZoneKind != tc.kind {
			t.Fatalf("pose (%v,%v) zone = %q, want %q", tc.x, tc.y, state.ZoneKind, tc.kind)
		}
	}
}

func TestPredictedNoFlyCrossingDiverts(t *testing.T) {
	g := newDroneGate(baseFenceConfig())
	g.SetNow(1000)
	mustLoadFence(t, g, fenceSnapshot(1, 10000))
	mustSetPose(t, g, impl.FlightPose{X: 380, Y: 0, AltitudeM: 50, VelocityX: 20})
	decision := mustEvaluate(t, g)
	if decision.Action != "divert" {
		t.Fatalf("decision = %+v, want a divert before the no-fly boundary", decision)
	}
	if decision.ZoneID != "zone-nofly" {
		t.Fatalf("decision zone = %q, want the predicted no-fly zone", decision.ZoneID)
	}
	if stats := g.Stats(); stats.BorderAttempts != 1 || stats.Landings != 0 {
		t.Fatalf("stats = %+v, want one border attempt and no landing", stats)
	}
}

func TestPredictedLimitCrossingDescends(t *testing.T) {
	g := newDroneGate(baseFenceConfig())
	g.SetNow(1000)
	mustLoadFence(t, g, fenceSnapshot(1, 10000))
	mustSetPose(t, g, impl.FlightPose{X: 180, Y: 0, AltitudeM: 80, VelocityX: 20})
	decision := mustEvaluate(t, g)
	if decision.Action != "descend" {
		t.Fatalf("decision = %+v, want a descend before entering the limit zone", decision)
	}
	if decision.AltitudeM != 60 {
		t.Fatalf("decision altitude = %v, want the limit zone ceiling 60", decision.AltitudeM)
	}
	if decision.ZoneID != "zone-limit" {
		t.Fatalf("decision zone = %q, want the predicted limit zone", decision.ZoneID)
	}
}

func TestBorderAttemptBudgetLands(t *testing.T) {
	cfg := baseFenceConfig()
	cfg.MaxBorderAttempts = 2
	g := newDroneGate(cfg)
	g.SetNow(1000)
	mustLoadFence(t, g, fenceSnapshot(1, 10000))
	mustSetPose(t, g, impl.FlightPose{X: 380, Y: 0, AltitudeM: 50, VelocityX: 20})
	if decision := mustEvaluate(t, g); decision.Action != "divert" {
		t.Fatalf("first decision = %+v, want divert", decision)
	}
	if decision := mustEvaluate(t, g); decision.Action != "divert" {
		t.Fatalf("second decision = %+v, want divert", decision)
	}
	decision := mustEvaluate(t, g)
	if decision.Action != "land" {
		t.Fatalf("third decision = %+v, want land after the border budget", decision)
	}
	if !g.State().Landed {
		t.Fatal("aircraft not marked landed")
	}
	if stats := g.Stats(); stats.Landings != 1 {
		t.Fatalf("landings = %d, want 1", stats.Landings)
	}
}

func TestLinkLossInAllowedZoneReturnsHome(t *testing.T) {
	g := newDroneGate(baseFenceConfig())
	g.SetNow(1000)
	mustLoadFence(t, g, fenceSnapshot(1, 10000))
	mustSetPose(t, g, impl.FlightPose{X: 0, Y: 0, AltitudeM: 50})
	if err := g.SetLink(false); err != nil {
		t.Fatalf("SetLink failed: %v", err)
	}
	decision := mustEvaluate(t, g)
	if decision.Action != "return-home" {
		t.Fatalf("decision = %+v, want return home after link loss in the allowed zone", decision)
	}
	if stats := g.Stats(); stats.LinkLosses != 1 || stats.Returns != 1 {
		t.Fatalf("stats = %+v, want one link loss and one return", stats)
	}
}

func TestLinkLossInNoFlyZoneLands(t *testing.T) {
	g := newDroneGate(baseFenceConfig())
	g.SetNow(1000)
	mustLoadFence(t, g, fenceSnapshot(1, 10000))
	mustSetPose(t, g, impl.FlightPose{X: 450, Y: 0, AltitudeM: 50})
	if err := g.SetLink(false); err != nil {
		t.Fatalf("SetLink failed: %v", err)
	}
	decision := mustEvaluate(t, g)
	if decision.Action != "land" {
		t.Fatalf("decision = %+v, want an immediate landing in the no-fly zone", decision)
	}
	if !g.State().Landed {
		t.Fatal("aircraft not marked landed")
	}
}

func TestLinkLossInLimitZoneDescends(t *testing.T) {
	g := newDroneGate(baseFenceConfig())
	g.SetNow(1000)
	mustLoadFence(t, g, fenceSnapshot(1, 10000))
	mustSetPose(t, g, impl.FlightPose{X: 300, Y: 0, AltitudeM: 80})
	if err := g.SetLink(false); err != nil {
		t.Fatalf("SetLink failed: %v", err)
	}
	decision := mustEvaluate(t, g)
	if decision.Action != "descend" || decision.AltitudeM != 60 {
		t.Fatalf("decision = %+v, want a descend to the limit zone ceiling", decision)
	}
	if g.State().Landed {
		t.Fatal("aircraft landed instead of descending first")
	}
}

func TestLinkRestoreRequiresFenceReload(t *testing.T) {
	g := newDroneGate(baseFenceConfig())
	g.SetNow(1000)
	mustLoadFence(t, g, fenceSnapshot(1, 10000))
	mustSetPose(t, g, impl.FlightPose{X: 0, Y: 0, AltitudeM: 50})
	if err := g.SetLink(false); err != nil {
		t.Fatalf("SetLink failed: %v", err)
	}
	mustEvaluate(t, g)
	if err := g.SetLink(true); err != nil {
		t.Fatalf("SetLink failed: %v", err)
	}
	if !g.State().NeedsRecheck {
		t.Fatal("link restore did not require a fence reload")
	}
	if decision := mustEvaluate(t, g); decision.Action != "recheck" {
		t.Fatalf("decision = %+v, want a recheck before resuming", decision)
	}
	mustLoadFence(t, g, fenceSnapshot(2, 10000))
	if g.State().NeedsRecheck {
		t.Fatal("fence reload did not clear the recheck flag")
	}
	decision := mustEvaluate(t, g)
	if decision.Action != "hold" || decision.Generation != 2 {
		t.Fatalf("decision after reload = %+v, want hold under generation 2", decision)
	}
}

func TestReturnBudgetLands(t *testing.T) {
	cfg := baseFenceConfig()
	cfg.MaxReturns = 1
	cfg.MaxLinkLosses = 5
	g := newDroneGate(cfg)
	g.SetNow(1000)
	mustLoadFence(t, g, fenceSnapshot(1, 10000))
	mustSetPose(t, g, impl.FlightPose{X: 0, Y: 0, AltitudeM: 50})
	if err := g.SetLink(false); err != nil {
		t.Fatalf("SetLink failed: %v", err)
	}
	if decision := mustEvaluate(t, g); decision.Action != "return-home" {
		t.Fatalf("first decision = %+v, want return home", decision)
	}
	if err := g.SetLink(true); err != nil {
		t.Fatalf("SetLink failed: %v", err)
	}
	mustLoadFence(t, g, fenceSnapshot(2, 10000))
	if err := g.SetLink(false); err != nil {
		t.Fatalf("SetLink failed: %v", err)
	}
	decision := mustEvaluate(t, g)
	if decision.Action != "land" {
		t.Fatalf("second decision = %+v, want land after the return budget", decision)
	}
	if !g.State().Landed {
		t.Fatal("aircraft not marked landed")
	}
}

func TestFenceSwitchUsesSingleGeneration(t *testing.T) {
	g := newDroneGate(baseFenceConfig())
	g.SetNow(1000)
	mustLoadFence(t, g, fenceSnapshot(1, 10000))
	mustLoadFence(t, g, fenceSnapshot(2, 10000))
	if g.Generation() != 2 {
		t.Fatalf("generation = %d, want 2", g.Generation())
	}
	mustSetPose(t, g, impl.FlightPose{X: 0, Y: 0, AltitudeM: 50})
	decision := mustEvaluate(t, g)
	if decision.Generation != 2 {
		t.Fatalf("decision generation = %d, want the loaded generation 2", decision.Generation)
	}
	if err := g.LoadFence(fenceSnapshot(2, 10000)); !errors.Is(err, impl.ErrStaleFence) {
		t.Fatalf("stale fence error = %v, want ErrStaleFence", err)
	}
}

func TestSnapshotRestoreKeepsProtectionCounters(t *testing.T) {
	g := newDroneGate(baseFenceConfig())
	g.SetNow(1000)
	mustLoadFence(t, g, fenceSnapshot(1, 10000))
	mustSetPose(t, g, impl.FlightPose{X: 0, Y: 0, AltitudeM: 50})
	if err := g.SetLink(false); err != nil {
		t.Fatalf("SetLink failed: %v", err)
	}
	mustEvaluate(t, g)
	before := g.State()
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newDroneGate(baseFenceConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if !reflect.DeepEqual(before, restored.State()) {
		t.Fatalf("state after restore = %+v, want %+v", restored.State(), before)
	}
	if restored.Generation() != 1 {
		t.Fatalf("generation after restore = %d, want 1", restored.Generation())
	}
	if err := restored.SetLink(true); err != nil {
		t.Fatalf("SetLink failed: %v", err)
	}
	if decision := mustEvaluate(t, restored); decision.Action != "recheck" {
		t.Fatalf("decision after restore = %+v, want a recheck", decision)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	g := newDroneGate(baseFenceConfig())
	g.SetNow(1000)
	mustLoadFence(t, g, fenceSnapshot(1, 10000))
	mustSetPose(t, g, impl.FlightPose{X: 0, Y: 0, AltitudeM: 50})
	before := g.State()
	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage restore error = %v, want ErrBadSnapshot", err)
	}
	if !reflect.DeepEqual(before, g.State()) {
		t.Fatalf("state after rejected restore = %+v, want %+v", g.State(), before)
	}
	if decision := mustEvaluate(t, g); decision.Action != "hold" {
		t.Fatalf("decision after rejected restore = %+v, want the gate to keep working", decision)
	}
}

func TestStatsAndLandingState(t *testing.T) {
	g := newDroneGate(baseFenceConfig())
	g.SetNow(1000)
	mustLoadFence(t, g, fenceSnapshot(1, 10000))
	mustSetPose(t, g, impl.FlightPose{X: 450, Y: 0, AltitudeM: 50})
	decision := mustEvaluate(t, g)
	if decision.Action != "land" {
		t.Fatalf("decision = %+v, want land inside the no-fly zone", decision)
	}
	stats := g.Stats()
	if stats.Fences != 1 || stats.Decisions != 1 || stats.Landings != 1 || stats.Denied != 1 {
		t.Fatalf("stats = %+v, want one fence, one decision, one landing and one denial", stats)
	}
	state := g.State()
	if !state.Landed || state.ZoneKind != "no-fly" || state.Generation != 1 {
		t.Fatalf("state = %+v, want landed in the no-fly zone of generation 1", state)
	}
}
