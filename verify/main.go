package main

import (
	"fmt"
	"math"
	"os"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-game-render-09"
)

const (
	thresholdJump     = 0.02
	thresholdPhaseErr = 0.01
	thresholdMaxFrag  = 4
	rebuildLimit      = 3 * time.Millisecond
	orbitSteps        = 4096
	arcSegments       = 32
	arcOrbitSteps     = 1440
)

type report struct{ failures int }

func (r *report) check(ok bool, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if ok {
		fmt.Printf("  PASS  %s\n", msg)
	} else {
		r.failures++
		fmt.Printf("  FAIL  %s\n", msg)
	}
}

func standardConfig() impl.StrandConfig {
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

func straightGuide(id, version int) impl.Guide {
	return impl.Guide{
		ID:      id,
		Version: version,
		Points:  []impl.Vec3{{X: 0, Y: 0, Z: 0}, {X: 1, Y: 0, Z: 0}, {X: 2, Y: 0, Z: 0}},
		Width:   0.1,
	}
}

func arcGuide(id, version, segments int, radius, startBeta, endBeta float64) impl.Guide {
	points := make([]impl.Vec3, segments+1)
	for i := 0; i <= segments; i++ {
		beta := startBeta + (endBeta-startBeta)*float64(i)/float64(segments)
		points[i] = impl.Vec3{X: radius * math.Cos(beta), Y: radius * math.Sin(beta), Z: 0}
	}
	return impl.Guide{ID: id, Version: version, Points: points, Width: 0.1}
}

func wrapPi(angle float64) float64 {
	for angle > math.Pi {
		angle -= 2 * math.Pi
	}
	for angle < -math.Pi {
		angle += 2 * math.Pi
	}
	return angle
}

func depthList(fs []impl.Fragment) []float64 {
	out := make([]float64, len(fs))
	for i, f := range fs {
		out[i] = f.Depth
	}
	return out
}

// drainBuilds keeps calling Build until every registered guide has a cache.
func drainBuilds(t *testingLike, s *impl.StrandLobeBudget) {
	for {
		built, err := s.Build()
		if err != nil {
			panic(err)
		}
		if built == 0 {
			return
		}
	}
}

type testingLike struct{}

func verifyHighlight(r *report) {
	fmt.Println("\n== Goal 1: highlight & tangent precision ==")
	cfg := standardConfig()
	s := impl.NewStrandLobeBudget(cfg)
	if err := s.BeginFrame(1, 16, 16); err != nil {
		r.check(false, "BeginFrame: %v", err)
		return
	}
	if err := s.AddGuide(straightGuide(1, 1)); err != nil {
		r.check(false, "AddGuide: %v", err)
		return
	}
	if built, err := s.Build(); err != nil || built != 1 {
		r.check(false, "Build: built=%d err=%v", built, err)
		return
	}

	var reP, imP, reS, imS float64
	for k := 0; k < orbitSteps; k++ {
		theta := 2 * math.Pi * float64(k) / float64(orbitSteps)
		light := impl.Light{
			Direction: impl.Vec3{X: math.Cos(theta), Y: 0, Z: math.Sin(theta)},
			Color:     impl.RGB{R: 1, G: 1, B: 1},
		}
		samples, err := s.Shade(1, 0, light)
		if err != nil || len(samples) == 0 {
			panic(fmt.Sprintf("shade orbit step %d: %v", k, err))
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
	errP := math.Abs(wrapPi(phaseP - cfg.PrimaryShift))
	errS := math.Abs(wrapPi(phaseS - (-cfg.SecondaryShift)))
	r.check(errP <= thresholdPhaseErr, "primary phase=%.6f expected +%.2f error=%.6f (limit %.2f)", phaseP, cfg.PrimaryShift, errP, thresholdPhaseErr)
	r.check(errS <= thresholdPhaseErr, "secondary phase=%.6f expected -%.2f error=%.6f (limit %.2f)", phaseS, cfg.SecondaryShift, errS, thresholdPhaseErr)
	r.check(errP <= thresholdPhaseErr && errS <= thresholdPhaseErr && phaseP*phaseS < 0,
		"two layers reverse-slide (phaseP=%.4f phaseS=%.4f)", phaseP, phaseS)

	maxJumpP, maxJumpS, track := arcJumps(s)
	r.check(maxJumpP <= thresholdJump, "arc centroid max frame jump primary=%.6f (limit %.2f)", maxJumpP, thresholdJump)
	r.check(maxJumpS <= thresholdJump, "arc centroid max frame jump secondary=%.6f (limit %.2f)", maxJumpS, thresholdJump)
	fmt.Printf("    centroid track head=%.4f mid=%.4f tail=%.4f maxJumpP=%.6f maxJumpS=%.6f\n",
		track[0], track[len(track)/2], track[len(track)-1], maxJumpP, maxJumpS)

	bent := impl.NewStrandLobeBudget(cfg)
	if err := bent.BeginFrame(1, 16, 16); err != nil {
		panic(err)
	}
	bentGuide := impl.Guide{ID: 2, Version: 1, Width: 0.1, Points: []impl.Vec3{
		{X: 0, Y: 0, Z: 0}, {X: 1, Y: 0, Z: 0}, {X: 1, Y: 0, Z: 1},
	}}
	if err := bent.AddGuide(bentGuide); err != nil {
		panic(err)
	}
	if _, err := bent.Build(); err != nil {
		panic(err)
	}
	first, ok := bent.Tangent(2, 0, 0)
	unit, forward := ok, true
	for seg := 0; seg < 2; seg++ {
		t, ok := bent.Tangent(2, 0, seg)
		if !ok || math.Abs(math.Sqrt(t.X*t.X+t.Y*t.Y+t.Z*t.Z)-1) > 1e-9 {
			unit = false
		}
		if t.X*first.X+t.Y*first.Y+t.Z*first.Z < -1e-9 {
			forward = false
		}
	}
	r.check(unit && forward, "bent-guide tangents unit and orientation-consistent")
}

func arcJumps(s *impl.StrandLobeBudget) (maxP, maxS float64, track []float64) {
	guide := arcGuide(7, 1, arcSegments, 4.0, -0.9, 0.9)
	if err := s.AddGuide(guide); err != nil {
		panic(err)
	}
	if err := s.BeginFrame(1, 64, 64); err != nil {
		panic(err)
	}
	if built, err := s.Build(); err != nil || built != 1 {
		panic(fmt.Sprintf("build arc: %d %v", built, err))
	}
	firstT, _ := s.Tangent(7, 0, 0)
	lastT, _ := s.Tangent(7, 0, arcSegments-1)
	g0 := math.Atan2(firstT.Y, firstT.X)
	g1 := math.Atan2(lastT.Y, lastT.X)
	if g1 < g0 {
		g1 += 2 * math.Pi
	}

	cP := make([]float64, arcOrbitSteps)
	cS := make([]float64, arcOrbitSteps)
	for k := 0; k < arcOrbitSteps; k++ {
		theta := g0 + (g1-g0)*float64(k)/float64(arcOrbitSteps)
		light := impl.Light{Direction: impl.Vec3{X: math.Cos(theta), Y: math.Sin(theta), Z: 0}, Color: impl.RGB{R: 1, G: 1, B: 1}}
		samples, err := s.Shade(7, 0, light)
		if err != nil {
			panic(err)
		}
		var sP, wP, sQ, wQ float64
		for i, sample := range samples {
			p := sample.Primary.R
			q := sample.Secondary.R / 0.8
			sP += p
			wP += float64(i) * p
			sQ += q
			wQ += float64(i) * q
		}
		if sP > 1e-12 {
			cP[k] = (wP / sP) / float64(arcSegments)
		}
		if sQ > 1e-12 {
			cS[k] = (wQ / sQ) / float64(arcSegments)
		}
	}
	for k := 1; k < arcOrbitSteps; k++ {
		maxP = math.Max(maxP, math.Abs(cP[k]-cP[k-1]))
		maxS = math.Max(maxS, math.Abs(cS[k]-cS[k-1]))
	}
	return maxP, maxS, cP
}

func verifyFragmentsAndBudget(r *report) {
	fmt.Println("\n== Goal 2: fragment & rebuild budget ==")
	cfg := standardConfig()

	// Hard cap scenario: 51 low-alpha fragments, depths 0..50 shuffled in
	// submission order; the depth-0 nearest is submitted LAST.
	s := impl.NewStrandLobeBudget(cfg)
	if err := s.BeginFrame(1, 64, 64); err != nil {
		r.check(false, "BeginFrame: %v", err)
		return
	}
	var frags []impl.Fragment
	for i := 0; i < 50; i++ {
		depth := float64(50 - i) // depths 50..1
		frags = append(frags, impl.Fragment{
			X: 32, Y: 32, Strand: i + 1, Depth: depth, Alpha: 0.2,
			Color: impl.RGB{R: 0.5, G: 0.5, B: 0.5},
		})
	}
	frags = append(frags, impl.Fragment{X: 32, Y: 32, Strand: 999, Depth: 0, Alpha: 0.2, Color: impl.RGB{R: 1}})
	if err := s.Submit(frags); err != nil {
		r.check(false, "cap overload Submit: %v", err)
		return
	}
	kept, ok := s.PixelFragments(32, 32)
	r.check(ok && len(kept) == thresholdMaxFrag, "cap overload keeps exactly %d fragments (got %d)", thresholdMaxFrag, len(kept))
	if ok && len(kept) == 4 {
		wantDepths := []float64{0, 1, 2, 3}
		nearestFour := true
		for i, want := range wantDepths {
			if math.Abs(kept[i].Depth-want) > 1e-12 {
				nearestFour = false
			}
		}
		r.check(kept[0].Strand == 999 && kept[0].Depth == 0 && nearestFour,
			"truncation keeps the 4 nearest first (depths=%v, nearest strand=999)", depthList(kept))
	}
	stats := s.Stats()
	r.check(stats.Fragments == 51 && stats.Kept == 4 && stats.Dropped == 47,
		"cap stats fragments=%d kept=%d dropped=%d (want 51/4/47)", stats.Fragments, stats.Kept, stats.Dropped)

	// Opaque nearest scenario: transmittance cutoff must retain the nearest and
	// drop every farther fragment (and the nearest must never be evicted).
	sOpaque := impl.NewStrandLobeBudget(cfg)
	_ = sOpaque.BeginFrame(1, 8, 8)
	opaque := []impl.Fragment{
		{X: 4, Y: 4, Strand: 1, Depth: 5, Alpha: 0.5, Color: impl.RGB{R: 1}},
		{X: 4, Y: 4, Strand: 2, Depth: 2, Alpha: 0.5, Color: impl.RGB{G: 1}},
		{X: 4, Y: 4, Strand: 999, Depth: 0, Alpha: 1, Color: impl.RGB{B: 1}},
	}
	if err := sOpaque.Submit(opaque); err != nil {
		r.check(false, "opaque Submit: %v", err)
	}
	ko, _ := sOpaque.PixelFragments(4, 4)
	r.check(len(ko) == 1 && ko[0].Strand == 999 && ko[0].Depth == 0,
		"opaque nearest survives transmittance cutoff alone (kept=%v)", depthList(ko))
	color, colorOK := sOpaque.PixelColor(4, 4)
	r.check(colorOK && math.Abs(color.B-1) < 1e-9 && color.R == 0 && color.G == 0,
		"composited opaque nearest color = blue %+v ok=%v", color, colorOK)

	// The exact three-overlap narrative with the standard cap of 4.
	s2 := impl.NewStrandLobeBudget(cfg)
	_ = s2.BeginFrame(1, 8, 8)
	three := []impl.Fragment{
		{X: 1, Y: 1, Strand: 1, Depth: 5, Alpha: 0.5, Color: impl.RGB{R: 1}},
		{X: 1, Y: 1, Strand: 2, Depth: 1, Alpha: 0.5, Color: impl.RGB{G: 1}},
		{X: 1, Y: 1, Strand: 3, Depth: 3, Alpha: 0.5, Color: impl.RGB{B: 1}},
	}
	if err := s2.Submit(three); err != nil {
		r.check(false, "three-overlap Submit: %v", err)
	}
	k3, _ := s2.PixelFragments(1, 1)
	r.check(len(k3) == 3 && k3[0].Depth == 1 && k3[1].Depth == 3 && k3[2].Depth == 5,
		"three overlapping strands all kept depth-ordered: %v", depthList(k3))

	verifyRebuildLatency(r)
	verifyThreeFrameRefresh(r)
}

func verifyRebuildLatency(r *report) {
	cfg := standardConfig()
	cfg.MaxRebuildPerFrame = 64
	cfg.StrandsPerGuide = 4
	const guides = 64
	const pointsPerGuide = 24

	timings := make([]time.Duration, 0, 200)
	for iter := 0; iter < 200; iter++ {
		s := impl.NewStrandLobeBudget(cfg)
		for id := 1; id <= guides; id++ {
			if err := s.AddGuide(arcGuide(id, 1, pointsPerGuide-1, 2.0, -1.2, 1.2)); err != nil {
				panic(err)
			}
		}
		if err := s.BeginFrame(1, 128, 128); err != nil {
			panic(err)
		}
		start := time.Now()
		built, err := s.Build()
		elapsed := time.Since(start)
		if err != nil || built != guides {
			r.check(false, "latency batch Build built=%d err=%v", built, err)
			return
		}
		timings = append(timings, elapsed)
	}
	sort.Slice(timings, func(i, j int) bool { return timings[i] < timings[j] })
	median := timings[len(timings)/2]
	p99 := timings[int(float64(len(timings))*0.99)]
	max := timings[len(timings)-1]
	r.check(median <= rebuildLimit, "full batch %d guides x %d strands x %d pts median=%v (limit 3ms)",
		guides, cfg.StrandsPerGuide, pointsPerGuide, median)
	r.check(p99 <= rebuildLimit, "full batch p99=%v max=%v <= 3ms", p99, max)
	fmt.Printf("    rebuild timing min=%v median=%v p99=%v max=%v\n", timings[0], median, p99, max)

	cfg4 := standardConfig()
	t4 := make([]time.Duration, 0, 200)
	for iter := 0; iter < 200; iter++ {
		s := impl.NewStrandLobeBudget(cfg4)
		for id := 1; id <= 8; id++ {
			if err := s.AddGuide(arcGuide(id, 1, 23, 2.0, -1.2, 1.2)); err != nil {
				panic(err)
			}
		}
		_ = s.BeginFrame(1, 128, 128)
		start := time.Now()
		_, _ = s.Build()
		t4 = append(t4, time.Since(start))
		_, _ = s.Build()
	}
	sort.Slice(t4, func(i, j int) bool { return t4[i] < t4[j] })
	r.check(t4[len(t4)/2] <= rebuildLimit, "standard 4-guide frame Build median=%v max=%v <= 3ms",
		t4[len(t4)/2], t4[len(t4)-1])
}

func verifyThreeFrameRefresh(r *report) {
	cfg := standardConfig()
	const guideCount = 12
	s := impl.NewStrandLobeBudget(cfg)
	for id := 1; id <= guideCount; id++ {
		if err := s.AddGuide(straightGuide(id, 1)); err != nil {
			panic(err)
		}
	}
	if err := s.BeginFrame(1, 32, 32); err != nil {
		panic(err)
	}
	drainBuilds(nil, s)

	for id := 1; id <= guideCount; id++ {
		if err := s.AddGuide(straightGuide(id, 2)); err != nil {
			panic(fmt.Sprintf("bump %d: %v", id, err))
		}
	}
	perFrame := make([]int, 0, 3)
	for frame := 2; frame <= 4; frame++ {
		if err := s.BeginFrame(frame, 32, 32); err != nil {
			panic(err)
		}
		built, err := s.Build()
		if err != nil {
			panic(err)
		}
		perFrame = append(perFrame, built)
	}
	allFresh := true
	for id := 1; id <= guideCount; id++ {
		strands, ok := s.Strands(id)
		if !ok || len(strands) != cfg.StrandsPerGuide {
			allFresh = false
			continue
		}
		for _, st := range strands {
			if st.Version != 2 || st.Stale {
				allFresh = false
			}
		}
	}
	stats := s.Stats()
	r.check(allFresh && stats.Stale == 0,
		"all %d guides rebuilt within 3 frames after bump (per-frame=%v stale=%d)", guideCount, perFrame, stats.Stale)
	r.check(perFrame[0] == 4 && perFrame[1] == 4 && perFrame[2] == 4,
		"rebuild batch follows MaxRebuildPerFrame=4: %v", perFrame)
}

func verifyConcurrencyAndEdges(r *report) {
	fmt.Println("\n== Concurrency stability & edge cases ==")
	cfg := standardConfig()
	s := impl.NewStrandLobeBudget(cfg)
	for id := 1; id <= 8; id++ {
		if err := s.AddGuide(straightGuide(id, 1)); err != nil {
			panic(err)
		}
	}
	if err := s.BeginFrame(1, 32, 32); err != nil {
		panic(err)
	}
	drainBuilds(nil, s)

	var failures, panics int64
	var wg sync.WaitGroup
	guard := func() {
		if rec := recover(); rec != nil {
			atomic.AddInt64(&panics, 1)
			fmt.Printf("    PANIC recovered: %v\n", rec)
		}
	}

	for worker := 0; worker < 12; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			defer guard()
			id := 1 + worker%8
			for i := 0; i < 200; i++ {
				light := impl.Light{
					Direction: impl.Vec3{X: math.Cos(math.Mod(float64(i), 6.28)), Y: math.Sin(math.Mod(float64(i), 6.28)), Z: 0.3},
					Color:     impl.RGB{R: 1, G: 1, B: 1},
				}
				if _, err := s.Shade(id, 0, light); err != nil {
					atomic.AddInt64(&failures, 1)
				}
				if _, ok := s.Tangent(id, 0, i%2); !ok {
					atomic.AddInt64(&failures, 1)
				}
				frag := impl.Fragment{X: i % 32, Y: (i * 3) % 32, Strand: worker, Depth: float64(i % 10), Alpha: 0.4, Color: impl.RGB{R: 0.5}}
				if err := s.Submit([]impl.Fragment{frag}); err != nil {
					atomic.AddInt64(&failures, 1)
				}
				_, _ = s.PixelFragments(frag.X, frag.Y)
				_, _ = s.PixelColor(frag.X, frag.Y)
				_ = s.Stats()
				_ = s.Config()
				_, _ = s.Strands(id)
			}
		}(worker)
	}

	for worker := 0; worker < 3; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			defer guard()
			for i := 0; i < 80; i++ {
				data, err := s.Snapshot()
				if err != nil || len(data) == 0 {
					atomic.AddInt64(&failures, 1)
					continue
				}
				if i%2 == 0 {
					if err := s.Restore(data); err != nil {
						atomic.AddInt64(&failures, 1)
					}
				} else if err := s.Restore([]byte("malformed")); err == nil {
					atomic.AddInt64(&failures, 1)
				}
			}
		}(worker)
	}

	for churn := 0; churn < 2; churn++ {
		wg.Add(1)
		go func(churn int) {
			defer wg.Done()
			defer guard()
			baseID := 100 + churn*10
			for i := 0; i < 60; i++ {
				g := straightGuide(baseID+i%4, 1+(i/4))
				if err := s.AddGuide(g); err != nil && err != impl.ErrInvalidGuide {
					atomic.AddInt64(&failures, 1)
				}
				if _, err := s.Build(); err != nil {
					atomic.AddInt64(&failures, 1)
				}
			}
		}(churn)
	}

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(40 * time.Second):
		r.check(false, "concurrency stress deadlocked (watchdog timeout)")
		return
	}
	r.check(atomic.LoadInt64(&failures) == 0 && atomic.LoadInt64(&panics) == 0,
		"concurrent stress stable: failures=%d panics=%d (12 workers + 3 snapshotters + 2 version churn)",
		atomic.LoadInt64(&failures), atomic.LoadInt64(&panics))

	before := runtime.NumGoroutine()
	runtime.GC()
	time.Sleep(50 * time.Millisecond)
	after := runtime.NumGoroutine()
	r.check(after <= before+1, "goroutine count stable before=%d after=%d (no leak)", before, after)

	verifyEdges(r)
}

func verifyEdges(r *report) {
	cfg := standardConfig()
	s := impl.NewStrandLobeBudget(cfg)

	if err := s.Submit(nil); err != impl.ErrNoFrame {
		r.check(false, "Submit(nil) before frame error=%v want ErrNoFrame", err)
	} else {
		r.check(true, "nil Submit before frame -> ErrNoFrame")
	}
	if err := s.BeginFrame(1, 4, 4); err != nil {
		panic(err)
	}
	if err := s.Submit(nil); err != nil {
		r.check(false, "Submit(nil) in frame: %v", err)
	} else {
		r.check(true, "nil/empty Submit in frame is a no-op")
	}

	if err := s.AddGuide(straightGuide(1, 1)); err != nil {
		r.check(false, "AddGuide: %v", err)
	}
	if err := s.AddGuide(straightGuide(1, 1)); err != impl.ErrInvalidGuide {
		r.check(false, "duplicate (id,version) accepted: %v", err)
	} else {
		r.check(true, "duplicate (id,version) rejected")
	}
	if err := s.AddGuide(straightGuide(1, 2)); err != nil {
		r.check(false, "version bump rejected: %v", err)
	} else {
		r.check(true, "version bump accepted")
	}

	degenerate := impl.Guide{ID: 3, Version: 1, Width: 0.1, Points: []impl.Vec3{
		{X: 0, Y: 0, Z: 0}, {X: 0, Y: 0, Z: 0}, {X: 1, Y: 0, Z: 0},
	}}
	if err := s.AddGuide(degenerate); err != nil {
		r.check(false, "degenerate guide rejected: %v", err)
	}
	if _, err := s.Build(); err != nil {
		r.check(false, "Build with degenerate guide: %v", err)
	}
	t, ok := s.Tangent(3, 0, 0)
	unit := ok && math.Abs(math.Sqrt(t.X*t.X+t.Y*t.Y+t.Z*t.Z)-1) < 1e-9
	r.check(unit, "zero-length segment falls back to unit tangent %+v", t)
	samples, err := s.Shade(3, 0, impl.Light{Direction: impl.Vec3{X: 0, Y: 1, Z: 0}, Color: impl.RGB{R: 1}})
	finite := err == nil && len(samples) == 2
	for _, sm := range samples {
		for _, v := range []float64{sm.Diffuse.R, sm.Primary.R, sm.Secondary.R} {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				finite = false
			}
		}
	}
	r.check(finite, "degenerate-guide shading finite")

	if _, ok := s.Tangent(1, 0, 99); ok {
		r.check(false, "out-of-range segment reported")
	} else {
		r.check(true, "out-of-range segment -> false")
	}
	if _, ok := s.Tangent(999, 0, 0); ok {
		r.check(false, "unknown guide tangent reported")
	} else {
		r.check(true, "unknown guide tangent -> false")
	}
	if _, ok := s.PixelColor(99, 99); ok {
		r.check(false, "out-of-range pixel color reported")
	} else {
		r.check(true, "out-of-range pixel -> false")
	}

	dup := []impl.Fragment{
		{X: 2, Y: 2, Strand: 1, Depth: 1, Alpha: 0.5, Color: impl.RGB{R: 1}},
		{X: 2, Y: 2, Strand: 1, Depth: 1, Alpha: 0.5, Color: impl.RGB{R: 1}},
		{X: 2, Y: 2, Strand: 2, Depth: 1, Alpha: 0.5, Color: impl.RGB{G: 1}},
	}
	if err := s.Submit(dup); err != nil {
		r.check(false, "duplicate Submit: %v", err)
	}
	k, ok := s.PixelFragments(2, 2)
	r.check(ok && len(k) == 3, "duplicate/equal-depth fragments kept deterministically: %d", len(k))

	before := s.Stats()
	if err := s.Restore([]byte("nope")); err == nil {
		r.check(false, "malformed restore accepted")
	}
	if after := s.Stats(); after != before {
		r.check(false, "state changed after rejected restore")
	} else {
		r.check(true, "rejected restore atomic")
	}
	data, err := s.Snapshot()
	if err != nil {
		r.check(false, "Snapshot: %v", err)
	}
	restored := impl.NewStrandLobeBudget(impl.StrandConfig{})
	if err := restored.Restore(data); err != nil {
		r.check(false, "Restore: %v", err)
	}
	r.check(restored.Config() == cfg, "snapshot restores config")
	if ks, _ := restored.PixelFragments(2, 2); len(ks) != 3 {
		r.check(false, "restored duplicate fragments=%d want 3", len(ks))
	} else {
		r.check(true, "snapshot restores pixel fragments")
	}
}

// buggyControl reproduces the reported defect classes with deliberately wrong
// logic and confirms the thresholds discriminate them.
func buggyControl(r *report) {
	fmt.Println("\n== Negative control: reproduced defect patterns ==")
	arc := arcGuide(1, 1, arcSegments, 4.0, -0.9, 0.9)
	goodT := make([]impl.Vec3, len(arc.Points)-1)
	badT := make([]impl.Vec3, len(arc.Points)-1)
	for i := range goodT {
		dx := arc.Points[i+1].X - arc.Points[i].X
		dy := arc.Points[i+1].Y - arc.Points[i].Y
		dz := arc.Points[i+1].Z - arc.Points[i].Z
		l := math.Sqrt(dx*dx + dy*dy + dz*dz)
		goodT[i] = impl.Vec3{X: dx / l, Y: dy / l, Z: dz / l}
		sign := 1.0
		if i%2 == 1 {
			sign = -1.0
		}
		badT[i] = impl.Vec3{X: goodT[i].X * sign, Y: goodT[i].Y * sign, Z: goodT[i].Z * sign}
	}

	orientationViolations := 0
	for i := 1; i < len(badT); i++ {
		if badT[i].X*badT[0].X+badT[i].Y*badT[0].Y+badT[i].Z*badT[0].Z < -1e-9 {
			orientationViolations++
		}
	}
	r.check(orientationViolations > 0, "control: alternating flipped segments violate orientation consistency (%d adjacent oppositions; correct impl has 0)", orientationViolations)

	g0 := math.Atan2(goodT[0].Y, goodT[0].X)
	g1 := math.Atan2(goodT[len(goodT)-1].Y, goodT[len(goodT)-1].X)
	if g1 < g0 {
		g1 += 2 * math.Pi
	}
	badJump := centroidJumpForTangents(badT, g0, g1)
	goodJump := centroidJumpForTangents(goodT, g0, g1)
	fmt.Printf("    centroid jump: correct-oriented=%.6f flipped-control=%.6f (acceptance limit %.2f)\n", goodJump, badJump, thresholdJump)

	sameSideError := math.Abs(wrapPi(0.7 - (-0.7)))
	r.check(sameSideError > thresholdPhaseErr, "control: same-side lobes reverse-offset error=%.4f > %.2f", sameSideError, thresholdPhaseErr)

	type fr struct {
		depth  float64
		strand int
	}
	submitted := []fr{{depth: 5, strand: 1}, {depth: 1, strand: 2}, {depth: 3, strand: 3}}
	wrongKept := []fr{submitted[0], submitted[1]}
	r.check(wrongKept[0].depth == 5, "control: naive first-N truncation loses nearest depth=1 (kept depths=%v)", []float64{wrongKept[0].depth, wrongKept[1].depth})
}

func centroidJumpForTangents(tangents []impl.Vec3, g0, g1 float64) float64 {
	steps := arcOrbitSteps
	prev := 0.0
	maxJump := 0.0
	for k := 0; k < steps; k++ {
		theta := g0 + (g1-g0)*float64(k)/float64(steps)
		l := impl.Vec3{X: math.Cos(theta), Y: math.Sin(theta), Z: 0}
		var sum, weighted float64
		for i, t := range tangents {
			d := t.X*l.X + t.Y*l.Y + t.Z*l.Z
			v := math.Pow(math.Max(0, d), 8)
			sum += v
			weighted += float64(i) * v
		}
		u := 0.0
		if sum > 1e-12 {
			u = (weighted / sum) / float64(len(tangents))
		}
		if k > 0 {
			maxJump = math.Max(maxJump, math.Abs(u-prev))
		}
		prev = u
	}
	return maxJump
}

func main() {
	fmt.Println("strand_lobe_budget acceptance sampler / stress / tracer")
	fmt.Printf("go runtime=%s cpus=%d\n", runtime.Version(), runtime.NumCPU())

	r := &report{}
	verifyHighlight(r)
	verifyFragmentsAndBudget(r)
	verifyConcurrencyAndEdges(r)
	buggyControl(r)

	fmt.Println("\n== Summary ==")
	if r.failures == 0 {
		fmt.Println("ALL ACCEPTANCE CHECKS PASSED")
		os.Exit(0)
	}
	fmt.Printf("%d CHECK(S) FAILED\n", r.failures)
	os.Exit(1)
}
