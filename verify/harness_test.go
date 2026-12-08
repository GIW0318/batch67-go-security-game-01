package main

import (
	"testing"

	impl "gsb/batch67-go-game-render-10"
)

func TestAcceptanceContract(t *testing.T) {
	report, err := RunAcceptance(t.TempDir(), false)
	if err != nil {
		t.Fatalf("RunAcceptance: %v", err)
	}
	for _, c := range report.Checks {
		if !c.Pass {
			t.Errorf("CHECK FAIL %s: %s", c.Name, c.Detail)
		}
	}
	if !report.Passed {
		t.Fatal("acceptance report not passed")
	}
}

func TestStressConcurrentNoPanicNoLeak(t *testing.T) {
	m := RunStress(16, 400, 0)
	if m.Panics != 0 {
		t.Fatalf("panics=%d errors=%v", m.Panics, m.InvariantErrors)
	}
	if m.Errors != 0 || len(m.InvariantErrors) != 0 {
		t.Fatalf("stress errors=%d invariants=%v", m.Errors, m.InvariantErrors)
	}
	if m.GoroutinesAfter > m.GoroutinesBefore+4 {
		t.Fatalf("goroutine leak: before=%d after=%d peak=%d", m.GoroutinesBefore, m.GoroutinesAfter, m.GoroutinesPeak)
	}
	if m.RefractCalls == 0 || m.SnapshotCalls == 0 || m.RestoreCalls == 0 {
		t.Fatalf("stress did not exercise enough calls: %+v", m)
	}
}

func BenchmarkRefractFrame(b *testing.B) {
	const w, h = 64, 64
	cfg := defaultAcceptCfg()
	colors := encodedColors(w * h)
	depths := make([]float64, w*h)
	for i := range depths {
		depths[i] = 20
	}
	points := make([]impl.RefractPoint, 1200)
	rng := newRand(7)
	for i := range points {
		points[i] = impl.RefractPoint{
			X: 2 + rng.Intn(w-4), Y: 2 + rng.Intn(h-4), Depth: 5,
			Normal: impl.Vec3{Z: 1}, Incident: impl.Vec3{X: 0.6, Z: -0.8}, Thickness: 6,
		}
	}
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		g := impl.NewRefractionDepthGuard(cfg)
		_ = g.BeginFrame(1, w, h, impl.Camera{ID: 1}, colors, depths)
		for _, p := range points {
			_, _ = g.Refract(p)
		}
	}
}
