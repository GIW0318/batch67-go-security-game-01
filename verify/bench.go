package main

import (
	"fmt"
	"math/rand"
	"sort"
	"time"

	impl "gsb/batch67-go-game-render-10"
)

// TimingResult summarizes per-frame Refract-loop wall time.
type TimingResult struct {
	Rounds int     `json:"rounds"`
	Points int     `json:"points"`
	MinMS  float64 `json:"min_ms"`
	P50MS  float64 `json:"p50_ms"`
	P99MS  float64 `json:"p99_ms"`
	MaxMS  float64 `json:"max_ms"`
}

func newRand(seed int64) *rand.Rand { return rand.New(rand.NewSource(seed)) }

// measureFrameBudget builds a representative 1200-point water frame and times
// the full Refract loop for many rounds. The guard is rebuilt each round so
// stats/output stay fresh, matching a per-frame workload.
func measureFrameBudget() TimingResult {
	const w, h = 64, 64
	const pointCount = 1200
	cfg := defaultAcceptCfg()

	build := func() (*impl.RefractionDepthGuard, []impl.RefractPoint, []impl.RGB, []float64) {
		colors := encodedColors(w * h)
		depths := make([]float64, w*h)
		rng := newRand(99)
		for i := range depths {
			if rng.Intn(10) == 0 {
				depths[i] = 2 // near occluder speckle
			} else {
				depths[i] = 20
			}
		}
		points := make([]impl.RefractPoint, pointCount)
		rng2 := newRand(1234)
		for i := range points {
			points[i] = impl.RefractPoint{
				X: 2 + rng2.Intn(w-4), Y: 2 + rng2.Intn(h-4), Depth: 5,
				Normal:    impl.Vec3{Z: 1},
				Incident:  impl.Vec3{X: 0.6, Z: -0.8},
				Thickness: 6,
			}
		}
		g := impl.NewRefractionDepthGuard(cfg)
		_ = g.SetEnvironment(sentinelCube())
		_ = g.BeginFrame(1, w, h, impl.Camera{ID: 1, Position: impl.Vec3{Z: 3}}, colors, depths)
		return g, points, colors, depths
	}

	// Warmup (includes any cache/branch setup).
	g, points, _, _ := build()
	for _, p := range points {
		_, _ = g.Refract(p)
	}

	rounds := 300
	samples := make([]float64, 0, rounds)
	var totalSamples int
	for r := 0; r < rounds; r++ {
		g, points, _, _ := build()
		start := time.Now()
		for _, p := range points {
			if _, err := g.Refract(p); err != nil {
				panic(fmt.Sprintf("bench Refract: %v", err))
			}
		}
		elapsed := time.Since(start).Seconds() * 1000
		samples = append(samples, elapsed)
		totalSamples += g.Stats().ChannelSamples
	}
	sort.Float64s(samples)
	res := TimingResult{
		Rounds: rounds, Points: pointCount,
		MinMS: samples[0],
		P50MS: samples[len(samples)/2],
		P99MS: samples[int(float64(len(samples))*0.99)],
		MaxMS: samples[len(samples)-1],
	}
	_ = totalSamples
	return res
}
