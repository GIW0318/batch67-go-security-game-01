package task

import (
	"errors"
	"math"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-game-render-09"
)

const (
	accJumpLimit    = 0.02
	accPhaseLimit   = 0.01
	accFragLimit    = 4
	accRebuildLimit = 3 * time.Millisecond
)

func accConfig() impl.StrandConfig {
	return impl.StrandConfig{
		StrandsPerGuide:      2,
		MaxRebuildPerFrame:   4,
		MaxFragmentsPerPixel: 4,
		MinTransmittance:     0.1,
		PrimaryShift:         0.7,
		SecondaryShift:       0.7,
		PrimaryExponent:      8,
		SecondaryExponent:    8,
		HairColor:            impl.RGB{R: 0.8, G: 0.4, B: 0.2},
	}
}

func accStraight(id, version int) impl.Guide {
	return impl.Guide{
		ID:      id,
		Version: version,
		Points:  []impl.Vec3{{X: 0, Y: 0, Z: 0}, {X: 1, Y: 0, Z: 0}, {X: 2, Y: 0, Z: 0}},
		Width:   0.1,
	}
}

func accArc(id, version, segments int, startBeta, endBeta float64) impl.Guide {
	points := make([]impl.Vec3, segments+1)
	for i := 0; i <= segments; i++ {
		beta := startBeta + (endBeta-startBeta)*float64(i)/float64(segments)
		points[i] = impl.Vec3{X: 4 * math.Cos(beta), Y: 4 * math.Sin(beta), Z: 0}
	}
	return impl.Guide{ID: id, Version: version, Points: points, Width: 0.1}
}

func accWrapPi(angle float64) float64 {
	for angle > math.Pi {
		angle -= 2 * math.Pi
	}
	for angle < -math.Pi {
		angle += 2 * math.Pi
	}
	return angle
}

func accDrainBuilds(t *testing.T, s *impl.StrandLobeBudget) {
	t.Helper()
	for {
		built, err := s.Build()
		if err != nil {
			t.Fatalf("drain Build: %v", err)
		}
		if built == 0 {
			return
		}
	}
}

// TestAcceptanceReverseOffsetOrbit verifies that a full light orbit recovers
// the primary and secondary lobe phases as opposite offsets matching the
// configured shifts within 0.01.
func TestAcceptanceReverseOffsetOrbit(t *testing.T) {
	cfg := accConfig()
	s := impl.NewStrandLobeBudget(cfg)
	if err := s.BeginFrame(1, 16, 16); err != nil {
		t.Fatal(err)
	}
	if err := s.AddGuide(accStraight(1, 1)); err != nil {
		t.Fatal(err)
	}
	if built, err := s.Build(); err != nil || built != 1 {
		t.Fatalf("Build = %d/%v", built, err)
	}

	const steps = 2048
	var reP, imP, reS, imS float64
	for k := 0; k < steps; k++ {
		theta := 2 * math.Pi * float64(k) / float64(steps)
		light := impl.Light{
			Direction: impl.Vec3{X: math.Cos(theta), Y: 0, Z: math.Sin(theta)},
			Color:     impl.RGB{R: 1, G: 1, B: 1},
		}
		samples, err := s.Shade(1, 0, light)
		if err != nil || len(samples) != 2 {
			t.Fatalf("Shade step %d: %+v %v", k, samples, err)
		}
		p := samples[0].Primary.R
		q := samples[0].Secondary.R / cfg.HairColor.R
		reP += p * math.Cos(theta)
		imP += p * math.Sin(theta)
		reS += q * math.Cos(theta)
		imS += q * math.Sin(theta)
	}
	phaseP := math.Atan2(imP, reP)
	phaseS := math.Atan2(imS, reS)
	errP := math.Abs(accWrapPi(phaseP - cfg.PrimaryShift))
	errS := math.Abs(accWrapPi(phaseS - (-cfg.SecondaryShift)))
	t.Logf("phase primary=%.6f err=%.6f; secondary=%.6f err=%.6f", phaseP, errP, phaseS, errS)
	if errP > accPhaseLimit || errS > accPhaseLimit {
		t.Fatalf("reverse offset error p=%.6f s=%.6f exceeds %.2f", errP, errS, accPhaseLimit)
	}
	if phaseP*phaseS >= 0 {
		t.Fatalf("lobes did not slide to opposite sides: phaseP=%.4f phaseS=%.4f", phaseP, phaseS)
	}
}

// TestAcceptanceAdjacentSegmentFrameJump tracks the highlight centroid along a
// smooth arc while the light sweeps and bounds the frame-to-frame jump.
func TestAcceptanceAdjacentSegmentFrameJump(t *testing.T) {
	cfg := accConfig()
	s := impl.NewStrandLobeBudget(cfg)
	if err := s.BeginFrame(1, 64, 64); err != nil {
		t.Fatal(err)
	}
	const segments = 32
	if err := s.AddGuide(accArc(7, 1, segments, -0.9, 0.9)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Build(); err != nil {
		t.Fatal(err)
	}

	// Orientation continuity of every adjacent tangent on the smooth arc.
	for seg := 0; seg < segments-1; seg++ {
		a, ok1 := s.Tangent(7, 0, seg)
		b, ok2 := s.Tangent(7, 0, seg+1)
		if !ok1 || !ok2 {
			t.Fatalf("tangent missing at %d/%d", seg, seg+1)
		}
		dot := a.X*b.X + a.Y*b.Y + a.Z*b.Z
		if dot < 0.99 {
			t.Fatalf("adjacent tangents %d/%d diverge dot=%.6f (orientation flip?)", seg, seg+1, dot)
		}
	}

	first, _ := s.Tangent(7, 0, 0)
	last, _ := s.Tangent(7, 0, segments-1)
	g0 := math.Atan2(first.Y, first.X)
	g1 := math.Atan2(last.Y, last.X)
	if g1 < g0 {
		g1 += 2 * math.Pi
	}

	const frames = 256
	var prevP, prevS float64
	var maxJumpP, maxJumpS float64
	for k := 0; k < frames; k++ {
		theta := g0 + (g1-g0)*float64(k)/float64(frames-1)
		light := impl.Light{Direction: impl.Vec3{X: math.Cos(theta), Y: math.Sin(theta), Z: 0}, Color: impl.RGB{R: 1, G: 1, B: 1}}
		samples, err := s.Shade(7, 0, light)
		if err != nil {
			t.Fatal(err)
		}
		var sumP, wP, sumS, wS float64
		for i, sample := range samples {
			p := sample.Primary.R
			q := sample.Secondary.R / cfg.HairColor.R
			sumP += p
			wP += float64(i) * p
			sumS += q
			wS += float64(i) * q
		}
		uP, uS := 0.0, 0.0
		if sumP > 1e-12 {
			uP = (wP / sumP) / float64(segments)
		}
		if sumS > 1e-12 {
			uS = (wS / sumS) / float64(segments)
		}
		if k > 0 {
			maxJumpP = math.Max(maxJumpP, math.Abs(uP-prevP))
			maxJumpS = math.Max(maxJumpS, math.Abs(uS-prevS))
		}
		prevP, prevS = uP, uS
	}
	t.Logf("max normalized centroid frame jump primary=%.6f secondary=%.6f (limit %.2f)", maxJumpP, maxJumpS, accJumpLimit)
	if maxJumpP > accJumpLimit || maxJumpS > accJumpLimit {
		t.Fatalf("highlight frame jump p=%.6f s=%.6f exceeds %.2f", maxJumpP, maxJumpS, accJumpLimit)
	}
}

// TestAcceptanceFragmentCapKeepsNearestUnderOverload proves the per-pixel cap
// is a hard ceiling and truncation always retains the nearest fragments.
func TestAcceptanceFragmentCapKeepsNearestUnderOverload(t *testing.T) {
	cfg := accConfig()
	s := impl.NewStrandLobeBudget(cfg)
	if err := s.BeginFrame(1, 64, 64); err != nil {
		t.Fatal(err)
	}
	fragments := make([]impl.Fragment, 0, 64)
	for i := 0; i < 63; i++ {
		fragments = append(fragments, impl.Fragment{
			X: 32, Y: 32, Strand: i + 1, Depth: float64(63 - i), Alpha: 0.2,
			Color: impl.RGB{R: 0.4, G: 0.4, B: 0.4},
		})
	}
	// Nearest depth 0 arrives last and must survive the cap.
	fragments = append(fragments, impl.Fragment{X: 32, Y: 32, Strand: 999, Depth: 0, Alpha: 0.2, Color: impl.RGB{R: 1}})
	if err := s.Submit(fragments); err != nil {
		t.Fatal(err)
	}
	kept, ok := s.PixelFragments(32, 32)
	if !ok || len(kept) > accFragLimit {
		t.Fatalf("kept %d ok=%v, want <= %d", len(kept), ok, accFragLimit)
	}
	if len(kept) != accFragLimit {
		t.Fatalf("kept %d, want exactly %d nearest", len(kept), accFragLimit)
	}
	wantDepths := []float64{0, 1, 2, 3}
	for i, want := range wantDepths {
		if kept[i].Depth != want {
			t.Fatalf("kept[%d].Depth=%v want %v; full=%+v", i, kept[i].Depth, want, kept)
		}
	}
	if kept[0].Strand != 999 {
		t.Fatalf("nearest strand %d was evicted first: %+v", kept[0].Strand, kept[0])
	}
	stats := s.Stats()
	if stats.Fragments != 64 || stats.Kept != 4 || stats.Dropped != 60 {
		t.Fatalf("stats=%+v want 64 submitted/4 kept/60 dropped", stats)
	}
}

// TestAcceptanceRebuildWithinThreeFrames verifies the budgeted cursor drains a
// full fan-out refresh inside three frames after a guide version bump.
func TestAcceptanceRebuildWithinThreeFrames(t *testing.T) {
	cfg := accConfig()
	const guideCount = 12 // MaxRebuildPerFrame=4 -> 3 frames
	s := impl.NewStrandLobeBudget(cfg)
	for id := 1; id <= guideCount; id++ {
		if err := s.AddGuide(accStraight(id, 1)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.BeginFrame(1, 32, 32); err != nil {
		t.Fatal(err)
	}
	accDrainBuilds(t, s)

	for id := 1; id <= guideCount; id++ {
		if err := s.AddGuide(accStraight(id, 2)); err != nil {
			t.Fatal(err)
		}
	}
	perFrame := make([]int, 0, 3)
	for frame := 2; frame <= 4; frame++ {
		if err := s.BeginFrame(frame, 32, 32); err != nil {
			t.Fatal(err)
		}
		built, err := s.Build()
		if err != nil {
			t.Fatal(err)
		}
		perFrame = append(perFrame, built)
	}
	if want := []int{4, 4, 4}; len(perFrame) != 3 || perFrame[0] != want[0] || perFrame[1] != want[1] || perFrame[2] != want[2] {
		t.Fatalf("per-frame rebuild = %v, want %v", perFrame, want)
	}
	for id := 1; id <= guideCount; id++ {
		strands, ok := s.Strands(id)
		if !ok || len(strands) != cfg.StrandsPerGuide {
			t.Fatalf("guide %d strands=%d ok=%v", id, len(strands), ok)
		}
		for _, strand := range strands {
			if strand.Version != 2 || strand.Stale {
				t.Fatalf("guide %d strand %d not fresh: %+v", id, strand.Index, strand)
			}
		}
	}
	if stats := s.Stats(); stats.Stale != 0 {
		t.Fatalf("Stale=%d want 0 after three frames", stats.Stale)
	}
}

// TestAcceptanceRebuildLatency budgets a full batch rebuild at 3ms per frame.
func TestAcceptanceRebuildLatency(t *testing.T) {
	cfg := accConfig()
	cfg.MaxRebuildPerFrame = 32
	cfg.StrandsPerGuide = 2
	const guides = 32

	measure := func() time.Duration {
		s := impl.NewStrandLobeBudget(cfg)
		for id := 1; id <= guides; id++ {
			if err := s.AddGuide(accArc(id, 1, 16, -1.2, 1.2)); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.BeginFrame(1, 128, 128); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		built, err := s.Build()
		elapsed := time.Since(start)
		if err != nil || built != guides {
			t.Fatalf("batch Build built=%d err=%v", built, err)
		}
		return elapsed
	}

	const samples = 60
	durations := make([]time.Duration, samples)
	var best time.Duration
	for i := 0; i < samples; i++ {
		durations[i] = measure()
		if i == 0 || durations[i] < best {
			best = durations[i]
		}
	}
	sortDurations(durations)
	median := durations[samples/2]
	worst := durations[samples-1]
	t.Logf("rebuild batch %d guides (%d samples): best=%v median=%v worst=%v (limit %v)", guides, samples, best, median, worst, accRebuildLimit)
	if median > accRebuildLimit || best > accRebuildLimit {
		t.Fatalf("rebuild latency median=%v best=%v exceeds %v", median, best, accRebuildLimit)
	}
}

func sortDurations(values []time.Duration) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

// TestAcceptanceConcurrentOnlineStability hammers every API from many goroutines
// together with snapshot/restore and version churn, with a deadlock watchdog.
func TestAcceptanceConcurrentOnlineStability(t *testing.T) {
	cfg := accConfig()
	s := impl.NewStrandLobeBudget(cfg)
	for id := 1; id <= 8; id++ {
		if err := s.AddGuide(accStraight(id, 1)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.BeginFrame(1, 32, 32); err != nil {
		t.Fatal(err)
	}
	accDrainBuilds(t, s)

	var failures, panics atomic.Int64
	var wg sync.WaitGroup
	guard := func() {
		if rec := recover(); rec != nil {
			panics.Add(1)
			t.Errorf("worker panic: %v", rec)
		}
	}

	for worker := 0; worker < 10; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			defer guard()
			id := 1 + worker%8
			rng := rand.New(rand.NewSource(int64(7435500 + worker)))
			for i := 0; i < 120; i++ {
				light := impl.Light{
					Direction: impl.Vec3{X: rng.Float64()*2 - 1, Y: rng.Float64()*2 - 1, Z: rng.Float64()},
					Color:     impl.RGB{R: 1, G: 1, B: 1},
				}
				if _, err := s.Shade(id, 0, light); err != nil {
					failures.Add(1)
				}
				if _, ok := s.Tangent(id, 0, i%2); !ok {
					failures.Add(1)
				}
				fragment := impl.Fragment{
					X: i % 32, Y: (i*3 + worker) % 32, Strand: worker,
					Depth: rng.Float64() * 10, Alpha: 0.2 + rng.Float64()*0.7,
					Color: impl.RGB{R: rng.Float64(), G: rng.Float64(), B: rng.Float64()},
				}
				if err := s.Submit([]impl.Fragment{fragment}); err != nil {
					failures.Add(1)
				}
				_, _ = s.PixelFragments(fragment.X, fragment.Y)
				_, _ = s.PixelColor(fragment.X, fragment.Y)
				_ = s.Stats()
				_ = s.Config()
				_, _ = s.Strands(id)
			}
		}(worker)
	}

	for snapshotter := 0; snapshotter < 2; snapshotter++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer guard()
			for i := 0; i < 60; i++ {
				data, err := s.Snapshot()
				if err != nil || len(data) == 0 {
					failures.Add(1)
					continue
				}
				if i%2 == 0 {
					if err := s.Restore(data); err != nil {
						failures.Add(1)
					}
				} else if err := s.Restore([]byte("malformed-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
					failures.Add(1)
				}
			}
		}()
	}

	for churner := 0; churner < 2; churner++ {
		wg.Add(1)
		go func(churner int) {
			defer wg.Done()
			defer guard()
			base := 100 + churner*10
			for i := 0; i < 40; i++ {
				guide := accStraight(base+i%4, 1+i/4)
				if err := s.AddGuide(guide); err != nil && !errors.Is(err, impl.ErrInvalidGuide) {
					failures.Add(1)
				}
				if _, err := s.Build(); err != nil {
					failures.Add(1)
				}
			}
		}(churner)
	}

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("concurrent stress deadlocked after 30s")
	}
	if failures.Load() != 0 || panics.Load() != 0 {
		t.Fatalf("concurrent stress failures=%d panics=%d", failures.Load(), panics.Load())
	}
}

// TestAcceptanceBoundaryEdges covers null/duplicate/out-of-range/non-finite and
// snapshot atomicity at the acceptance boundary.
func TestAcceptanceBoundaryEdges(t *testing.T) {
	cfg := accConfig()
	s := impl.NewStrandLobeBudget(cfg)

	if err := s.Submit(nil); !errors.Is(err, impl.ErrNoFrame) {
		t.Fatalf("nil Submit before frame = %v want ErrNoFrame", err)
	}
	if _, err := s.Build(); !errors.Is(err, impl.ErrNoFrame) {
		t.Fatalf("Build before frame = %v want ErrNoFrame", err)
	}
	if err := s.BeginFrame(1, 4, 4); err != nil {
		t.Fatal(err)
	}
	if err := s.Submit(nil); err != nil {
		t.Fatalf("nil Submit in frame: %v", err)
	}

	badLights := []impl.Light{
		{Direction: impl.Vec3{X: math.NaN(), Y: 0, Z: 0}},
		{Direction: impl.Vec3{X: 0, Y: 0, Z: 0}},
		{Direction: impl.Vec3{X: math.Inf(1), Y: 0, Z: 0}},
	}
	if err := s.AddGuide(accStraight(1, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Build(); err != nil {
		t.Fatal(err)
	}
	for i, light := range badLights {
		if _, err := s.Shade(1, 0, light); !errors.Is(err, impl.ErrInvalidLight) {
			t.Fatalf("bad light %d error=%v want ErrInvalidLight", i, err)
		}
	}

	duplicates := [][]impl.Fragment{
		{{X: -1, Y: 0, Strand: 1, Depth: 0, Alpha: 0.5, Color: impl.RGB{R: 1}}},
		{{X: 3, Y: 3, Strand: 1, Depth: math.NaN(), Alpha: 0.5, Color: impl.RGB{R: 1}}},
		{{X: 3, Y: 3, Strand: 1, Depth: -0.1, Alpha: 0.5, Color: impl.RGB{R: 1}}},
		{{X: 3, Y: 3, Strand: 1, Depth: 0, Alpha: 1.2, Color: impl.RGB{R: 1}}},
		{{X: 3, Y: 3, Strand: 1, Depth: 0, Alpha: 0.5, Color: impl.RGB{G: math.Inf(1)}}},
	}
	for i, batch := range duplicates {
		if err := s.Submit(batch); !errors.Is(err, impl.ErrInvalidFragment) {
			t.Fatalf("bad fragment batch %d error=%v want ErrInvalidFragment", i, err)
		}
	}
	if stats := s.Stats(); stats.Fragments != 0 {
		t.Fatalf("rejected batches incremented Fragments to %d", stats.Fragments)
	}

	degenerate := impl.Guide{ID: 5, Version: 1, Width: 0.1, Points: []impl.Vec3{
		{X: 1, Y: 1, Z: 1}, {X: 1, Y: 1, Z: 1}, {X: 2, Y: 1, Z: 1},
	}}
	if err := s.AddGuide(degenerate); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Build(); err != nil {
		t.Fatal(err)
	}
	tangent, ok := s.Tangent(5, 0, 0)
	if !ok || math.Abs(vecLenImpl(tangent)-1) > 1e-9 {
		t.Fatalf("degenerate tangent=%+v ok=%v want unit fallback", tangent, ok)
	}
	samples, err := s.Shade(5, 0, impl.Light{Direction: impl.Vec3{Y: 1}, Color: impl.RGB{R: 1}})
	if err != nil || len(samples) != 2 {
		t.Fatalf("degenerate shade samples=%+v err=%v", samples, err)
	}
	for _, sample := range samples {
		for _, value := range []float64{sample.Diffuse.R, sample.Primary.R, sample.Secondary.B} {
			if math.IsNaN(value) || math.IsInf(value, 0) {
				t.Fatalf("non-finite shade value %v", value)
			}
		}
	}

	before := s.Stats()
	for _, payload := range [][]byte{nil, []byte(""), []byte("not-snapshot"), []byte("{broken")} {
		if err := s.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(%q) error=%v want ErrBadSnapshot", payload, err)
		}
	}
	if after := s.Stats(); after != before {
		t.Fatalf("state mutated by rejected restores: before=%+v after=%+v", before, after)
	}
	data, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := impl.NewStrandLobeBudget(impl.StrandConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("valid Restore: %v", err)
	}
	if restored.Config() != cfg {
		t.Fatalf("restored config=%+v want %+v", restored.Config(), cfg)
	}
	if _, ok := restored.Strands(1); !ok {
		t.Fatal("restored strands missing guide 1")
	}
}

func vecLenImpl(v impl.Vec3) float64 {
	return math.Sqrt(v.X*v.X + v.Y*v.Y + v.Z*v.Z)
}

// BenchmarkAcceptanceBuildBatch profiles a full budgeted rebuild.
func BenchmarkAcceptanceBuildBatch(b *testing.B) {
	cfg := accConfig()
	cfg.MaxRebuildPerFrame = 32
	cfg.StrandsPerGuide = 2
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		s := impl.NewStrandLobeBudget(cfg)
		for id := 1; id <= 32; id++ {
			if err := s.AddGuide(accArc(id, 1, 16, -1.2, 1.2)); err != nil {
				b.Fatal(err)
			}
		}
		if err := s.BeginFrame(1, 128, 128); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if built, err := s.Build(); err != nil || built != 32 {
			b.Fatalf("Build = %d/%v", built, err)
		}
	}
}

// BenchmarkAcceptanceShadeOrbit profiles the dual-lobe shading path.
func BenchmarkAcceptanceShadeOrbit(b *testing.B) {
	cfg := accConfig()
	s := impl.NewStrandLobeBudget(cfg)
	if err := s.BeginFrame(1, 16, 16); err != nil {
		b.Fatal(err)
	}
	if err := s.AddGuide(accStraight(1, 1)); err != nil {
		b.Fatal(err)
	}
	if _, err := s.Build(); err != nil {
		b.Fatal(err)
	}
	light := impl.Light{Direction: impl.Vec3{X: 0.6, Y: 0.8, Z: 0}, Color: impl.RGB{R: 1, G: 1, B: 1}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.Shade(1, 0, light); err != nil {
			b.Fatal(err)
		}
	}
}
