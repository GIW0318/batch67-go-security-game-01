package task

import (
	"errors"
	"reflect"
	"testing"

	impl "gsb/batch67-go-game-dev-10"
)

var spreadCfg = impl.SpreadConfig{
	MaxPellets:  8,
	MaxRange:    500,
	ConeDegrees: 15,
	NearRange:   100,
	MidRange:    250,
	NearDamage:  10,
	MidDamage:   6,
	FarDamage:   1,
	PelletFloor: 2,
	TargetCap:   25,
}

func newResolver() *impl.PelletSpreadResolver {
	return impl.NewPelletSpreadResolver(spreadCfg)
}

func registerTarget(t *testing.T, r *impl.PelletSpreadResolver, id string, angle, halfAngle, distance int) {
	t.Helper()
	spec := impl.PelletTarget{ID: id, AngleDeg: angle, HalfAngleDeg: halfAngle, Distance: distance}
	if err := r.RegisterTarget(spec); err != nil {
		t.Fatalf("RegisterTarget(%q) failed: %v", id, err)
	}
}

func mustFire(t *testing.T, r *impl.PelletSpreadResolver, frame int, weaponID string, shotSeq, pelletCount int) impl.FireResult {
	t.Helper()
	result, err := r.Fire(impl.FireRequest{Frame: frame, WeaponID: weaponID, ShotSeq: shotSeq, PelletCount: pelletCount})
	if err != nil {
		t.Fatalf("Fire(%d, %q, %d, %d) failed: %v", frame, weaponID, shotSeq, pelletCount, err)
	}
	return result
}

func TestResolverConfigAndInitialState(t *testing.T) {
	r := newResolver()
	cfg := r.Config()
	if cfg.MaxPellets != 8 || cfg.TargetCap != 25 || cfg.ConeDegrees != 15 {
		t.Fatalf("Config() = %+v, want the configured spread bounds", cfg)
	}
	if r.Frame() != 0 || r.SettledShots() != 0 {
		t.Fatalf("initial frame/settled = %d/%d, want 0/0", r.Frame(), r.SettledShots())
	}
	if targets := r.Targets(); len(targets) != 0 {
		t.Fatalf("initial targets = %+v, want none", targets)
	}
	if _, ok := r.LastShot(); ok {
		t.Fatal("fresh resolver reports a last shot")
	}
	registerTarget(t, r, "W", 0, 30, 50)
}

func TestRegisterTargetValidatesSpecs(t *testing.T) {
	r := newResolver()
	registerTarget(t, r, "W", 0, 30, 50)
	if err := r.RegisterTarget(impl.PelletTarget{ID: "W", AngleDeg: 0, HalfAngleDeg: 30, Distance: 60}); !errors.Is(err, impl.ErrDuplicateTarget) {
		t.Fatalf("duplicate target error = %v, want ErrDuplicateTarget", err)
	}
	if err := r.RegisterTarget(impl.PelletTarget{ID: "", AngleDeg: 0, HalfAngleDeg: 30, Distance: 60}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank target error = %v, want ErrInvalidRequest", err)
	}
	if err := r.RegisterTarget(impl.PelletTarget{ID: "X", AngleDeg: 0, HalfAngleDeg: 30, Distance: -1}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative distance error = %v, want ErrInvalidRequest", err)
	}
	if err := r.RegisterTarget(impl.PelletTarget{ID: "Y", AngleDeg: 0, HalfAngleDeg: -1, Distance: 60}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative half angle error = %v, want ErrInvalidRequest", err)
	}
	if err := r.RemoveTarget("Z"); !errors.Is(err, impl.ErrUnknownTarget) {
		t.Fatalf("unknown target error = %v, want ErrUnknownTarget", err)
	}
	if targets := r.Targets(); len(targets) != 1 || targets[0].ID != "W" {
		t.Fatalf("targets = %+v, want only W", targets)
	}
}

func TestSpreadIsDeterministicAndOrdered(t *testing.T) {
	r := newResolver()
	registerTarget(t, r, "W", 0, 30, 50)
	result := mustFire(t, r, 0, "rifle", 1, 5)
	if len(result.Pellets) != 5 {
		t.Fatalf("pellet count = %d, want 5", len(result.Pellets))
	}
	for i, pellet := range result.Pellets {
		if pellet.PelletIndex != i {
			t.Fatalf("pellet index at position %d = %d, want %d", i, pellet.PelletIndex, i)
		}
		if pellet.AngleDeg < -15 || pellet.AngleDeg > 15 {
			t.Fatalf("pellet %d angle = %d, want it inside the 15 degree cone", i, pellet.AngleDeg)
		}
		if pellet.TargetID != "W" || pellet.Damage != 10 || pellet.Discarded {
			t.Fatalf("pellet %d = %+v, want a near hit on W for 10", i, pellet)
		}
	}
}

func TestTotalsAggregatePelletsForTarget(t *testing.T) {
	r := newResolver()
	registerTarget(t, r, "W", 0, 30, 50)
	result := mustFire(t, r, 0, "shotgun", 1, 2)
	if len(result.Totals) != 1 {
		t.Fatalf("totals = %+v, want one target total", result.Totals)
	}
	total := result.Totals[0]
	if total.TargetID != "W" || total.Damage != 20 || total.Capped {
		t.Fatalf("total = %+v, want W aggregated to 20 without a cap", total)
	}
	if result.Capped {
		t.Fatal("two-pellet shot reports a cap")
	}
}

func TestDuplicateSequenceIsIdempotent(t *testing.T) {
	r := newResolver()
	registerTarget(t, r, "W", 0, 30, 50)
	original := mustFire(t, r, 0, "rifle", 2, 5)
	duplicate := mustFire(t, r, 0, "rifle", 2, 5)
	if !reflect.DeepEqual(duplicate, original) {
		t.Fatalf("duplicate shot = %+v, want the first distribution %+v", duplicate, original)
	}
	if r.SettledShots() != 1 {
		t.Fatalf("settled shots = %d, want 1", r.SettledShots())
	}
	if len(duplicate.Pellets) != 5 {
		t.Fatalf("duplicate pellet count = %d, want 5", len(duplicate.Pellets))
	}
	last, ok := r.LastShot()
	if !ok || !reflect.DeepEqual(last, original) {
		t.Fatalf("last shot = %+v/%v, want the original result", last, ok)
	}
}

func TestPelletDamageDecaysByDistance(t *testing.T) {
	near := newResolver()
	registerTarget(t, near, "N", 0, 30, 100)
	nearResult := mustFire(t, near, 0, "gun", 1, 2)
	if nearResult.Pellets[0].Damage != 10 || nearResult.Totals[0].Damage != 20 {
		t.Fatalf("near hit = %+v total %+v, want 10 per pellet and 20 total", nearResult.Pellets[0], nearResult.Totals[0])
	}

	mid := newResolver()
	registerTarget(t, mid, "M", 0, 30, 200)
	midResult := mustFire(t, mid, 0, "gun", 1, 2)
	if midResult.Pellets[0].Damage != 6 || midResult.Totals[0].Damage != 12 {
		t.Fatalf("mid hit = %+v total %+v, want 6 per pellet and 12 total", midResult.Pellets[0], midResult.Totals[0])
	}
}

func TestPelletsSweepNearestTargetOnly(t *testing.T) {
	r := newResolver()
	registerTarget(t, r, "N", 0, 30, 100)
	registerTarget(t, r, "FAR", 0, 30, 300)
	result := mustFire(t, r, 0, "gun", 1, 2)
	if len(result.Totals) != 1 || result.Totals[0].TargetID != "N" || result.Totals[0].Damage != 20 {
		t.Fatalf("totals = %+v, want only the nearest target at 20", result.Totals)
	}
	for i, pellet := range result.Pellets {
		if pellet.TargetID != "N" || pellet.Distance != 100 {
			t.Fatalf("pellet %d = %+v, want the nearest target N at 100", i, pellet)
		}
	}
}

func TestOutOfRangeTargetDiscardsPellets(t *testing.T) {
	r := newResolver()
	registerTarget(t, r, "O", 0, 30, 600)
	result := mustFire(t, r, 0, "gun", 1, 3)
	if len(result.Pellets) != 3 || result.Discarded != 3 {
		t.Fatalf("result = %+v, want three discarded pellets", result)
	}
	for i, pellet := range result.Pellets {
		if !pellet.Discarded || pellet.TargetID != "" || pellet.Damage != 0 {
			t.Fatalf("pellet %d = %+v, want an empty discarded pellet", i, pellet)
		}
	}
	if len(result.Totals) != 0 {
		t.Fatalf("totals = %+v, want none", result.Totals)
	}
	if r.SettledShots() != 1 {
		t.Fatalf("settled shots = %d, want the discarded shot recorded", r.SettledShots())
	}
}

func TestRemoveTargetStopsHits(t *testing.T) {
	r := newResolver()
	registerTarget(t, r, "N", 0, 30, 100)
	if err := r.RemoveTarget("N"); err != nil {
		t.Fatalf("RemoveTarget failed: %v", err)
	}
	if targets := r.Targets(); len(targets) != 0 {
		t.Fatalf("targets after removal = %+v, want none", targets)
	}
	result := mustFire(t, r, 0, "gun", 1, 2)
	if result.Discarded != 2 || len(result.Pellets) != 2 {
		t.Fatalf("result after removal = %+v, want both pellets discarded", result)
	}
	if err := r.RemoveTarget("N"); !errors.Is(err, impl.ErrUnknownTarget) {
		t.Fatalf("second removal error = %v, want ErrUnknownTarget", err)
	}
}

func TestFireRejectsInvalidRequests(t *testing.T) {
	r := newResolver()
	registerTarget(t, r, "W", 0, 30, 50)
	cases := []impl.FireRequest{
		{Frame: 0, WeaponID: "gun", ShotSeq: 1, PelletCount: 0},
		{Frame: 0, WeaponID: "gun", ShotSeq: 1, PelletCount: 9},
		{Frame: 0, WeaponID: "", ShotSeq: 1, PelletCount: 2},
		{Frame: 0, WeaponID: "gun", ShotSeq: -1, PelletCount: 2},
		{Frame: -1, WeaponID: "gun", ShotSeq: 1, PelletCount: 2},
	}
	for _, req := range cases {
		if _, err := r.Fire(req); !errors.Is(err, impl.ErrInvalidRequest) {
			t.Fatalf("Fire(%+v) error = %v, want ErrInvalidRequest", req, err)
		}
	}
	if r.SettledShots() != 0 {
		t.Fatalf("settled shots = %d, want no settlement after invalid requests", r.SettledShots())
	}
}

func TestFrameRegressionRejected(t *testing.T) {
	r := newResolver()
	registerTarget(t, r, "W", 0, 30, 50)
	mustFire(t, r, 5, "gun", 1, 2)
	if _, err := r.Fire(impl.FireRequest{Frame: 4, WeaponID: "gun", ShotSeq: 2, PelletCount: 2}); !errors.Is(err, impl.ErrFrameRegression) {
		t.Fatalf("regressed fire error = %v, want ErrFrameRegression", err)
	}
	if _, err := r.Fire(impl.FireRequest{Frame: 5, WeaponID: "gun", ShotSeq: 2, PelletCount: 0}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("invalid pellet count error = %v, want ErrInvalidRequest", err)
	}
	if r.SettledShots() != 1 || r.Frame() != 5 {
		t.Fatalf("settled/frame = %d/%d, want 1/5", r.SettledShots(), r.Frame())
	}
}

func TestSnapshotRestoreKeepsSettledShots(t *testing.T) {
	r := newResolver()
	registerTarget(t, r, "W", 0, 30, 50)
	original := mustFire(t, r, 0, "rifle", 1, 5)
	data, err := r.Snapshot()
	if err != nil || len(data) == 0 {
		t.Fatalf("Snapshot = %d bytes/%v, want data", len(data), err)
	}
	restored := newResolver()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.SettledShots() != 1 {
		t.Fatalf("restored settled shots = %d, want 1", restored.SettledShots())
	}
	duplicate := mustFire(t, restored, 0, "rifle", 1, 5)
	if !reflect.DeepEqual(duplicate, original) {
		t.Fatalf("restored duplicate = %+v, want the stored result %+v", duplicate, original)
	}
	fresh := mustFire(t, restored, 1, "rifle", 2, 2)
	if fresh.ShotSeq != 2 || fresh.Totals[0].Damage != 20 {
		t.Fatalf("new shot after restore = %+v, want a fresh two-pellet shot on W", fresh)
	}
	if restored.SettledShots() != 2 {
		t.Fatalf("settled after new shot = %d, want 2", restored.SettledShots())
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	r := newResolver()
	registerTarget(t, r, "W", 0, 30, 50)
	original := mustFire(t, r, 0, "rifle", 1, 2)
	if err := r.Restore([]byte("not-a-spread")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := r.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if r.SettledShots() != 1 {
		t.Fatalf("settled after bad restore = %d, want 1", r.SettledShots())
	}
	duplicate := mustFire(t, r, 0, "rifle", 1, 2)
	if !reflect.DeepEqual(duplicate, original) {
		t.Fatalf("duplicate after bad restore = %+v, want the original result", duplicate)
	}
}

func TestStatsReportShotsAndDiscards(t *testing.T) {
	r := newResolver()
	registerTarget(t, r, "W", 0, 30, 50)
	mustFire(t, r, 0, "gun", 1, 2)
	if err := r.RemoveTarget("W"); err != nil {
		t.Fatalf("RemoveTarget failed: %v", err)
	}
	mustFire(t, r, 0, "gun", 2, 2)
	stats := r.Stats()
	if stats.Shots != 2 || stats.Pellets != 4 || stats.Hits != 2 || stats.Discarded != 2 {
		t.Fatalf("stats = %+v, want 2 shots, 4 pellets, 2 hits and 2 discards", stats)
	}
	if stats.Settled != 2 || stats.CappedShots != 0 || stats.Frame != 0 {
		t.Fatalf("stats tail = %+v, want 2 settled, no capped shots and frame 0", stats)
	}
}

func TestShotSequencesAreScopedByWeapon(t *testing.T) {
	r := newResolver()
	registerTarget(t, r, "W", 0, 30, 50)
	alpha := mustFire(t, r, 0, "alpha", 1, 2)
	beta := mustFire(t, r, 0, "beta", 1, 2)
	if r.SettledShots() != 2 {
		t.Fatalf("settled shots = %d, want two independent weapon sequences", r.SettledShots())
	}
	storedAlpha, ok := r.ShotResult("alpha", 1)
	if !ok || !reflect.DeepEqual(storedAlpha, alpha) {
		t.Fatalf("stored alpha = %+v/%v, want its own result", storedAlpha, ok)
	}
	storedBeta, ok := r.ShotResult("beta", 1)
	if !ok || !reflect.DeepEqual(storedBeta, beta) {
		t.Fatalf("stored beta = %+v/%v, want its own result", storedBeta, ok)
	}
	duplicate := mustFire(t, r, 0, "alpha", 1, 2)
	if !reflect.DeepEqual(duplicate, alpha) || r.SettledShots() != 2 {
		t.Fatalf("duplicate alpha = %+v with %d settled, want the first alpha result", duplicate, r.SettledShots())
	}
}
