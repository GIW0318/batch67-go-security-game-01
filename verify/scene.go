package main

import (
	"fmt"
	"math"
	"math/rand"

	impl "gsb/batch67-go-game-render-10"
)

// encodeScale makes every source pixel carry an exact, invertible index in each
// color channel: value(i) = (i+1)/2^20. Frames used by the harness stay far
// below 2^20 pixels, so a guard that only copies color components lets us
// decode the exact source pixel of every output channel.
const encodeScale = float64(1 << 20)

// envSentinelBase is above every encoded plane value and marks an environment
// cube sample in a traced result.
const envSentinelBase = 100.0

func encodeIndex(index int) float64 { return float64(index+1) / encodeScale }

func decodeComponent(v float64) (index int, envFace int, isEnv bool) {
	if v >= 1.0 {
		face := int(math.Round(v - envSentinelBase))
		return -1, face, true
	}
	decoded := int(math.Round(v*encodeScale)) - 1
	return decoded, -1, false
}

// encodedColors builds a plane whose every channel uniquely identifies i.
func encodedColors(n int) []impl.RGB {
	colors := make([]impl.RGB, n)
	for i := range colors {
		v := encodeIndex(i)
		colors[i] = impl.RGB{R: v, G: v, B: v}
	}
	return colors
}

// sentinelCube installs six solid faces whose components decode to the face.
func sentinelCube() [6]impl.RGB {
	var cube [6]impl.RGB
	for face := 0; face < 6; face++ {
		v := envSentinelBase + float64(face)
		cube[face] = impl.RGB{R: v, G: v + 10, B: v + 20}
	}
	return cube
}

// rect is an axis-aligned screen rectangle of opaque geometry.
type rect struct {
	X0, Y0, X1, Y1 int
	Depth          float64
	Label          string
}

func (r rect) contains(x, y int) bool {
	return x >= r.X0 && x <= r.X1 && y >= r.Y0 && y <= r.Y1
}

// Scene is one constructed frame: encoded opaque planes, occluder rectangles,
// the water points to refract and the active config/environment.
type Scene struct {
	Name      string
	Width     int
	Height    int
	Colors    []impl.RGB
	Depths    []float64
	Occluders []rect
	Points    []impl.RefractPoint
	Cfg       impl.RefractionConfig
	Env       [6]impl.RGB
	EnvSet    bool
}

func defaultAcceptCfg() impl.RefractionConfig {
	return impl.RefractionConfig{MaxOffset: 16, MaxRetries: 4, Scale: 1, IOR: [3]float64{1.0, 1.33, 1.6}}
}

func highIORTirCfg() impl.RefractionConfig {
	return impl.RefractionConfig{MaxOffset: 16, MaxRetries: 4, Scale: 1, IOR: [3]float64{1.0, 1.0, 2.5}}
}

// railingScene builds a 96x96 frame with a near-depth vertical railing in front
// of a far background and a grid of water surface points.
func railingScene() *Scene {
	const w, h = 96, 96
	n := w * h
	depths := make([]float64, n)
	for i := range depths {
		depths[i] = 20
	}
	bars := []rect{
		{12, 0, 13, h - 1, 2, "rail-bar-1"},
		{30, 0, 31, h - 1, 2, "rail-bar-2"},
		{48, 0, 49, h - 1, 2, "rail-bar-3"},
		{66, 0, 67, h - 1, 2, "rail-bar-4"},
		{84, 0, 85, h - 1, 2, "rail-bar-5"},
		// horizontal rails crossing the vertical bars
		{0, 18, w - 1, 19, 2, "rail-h-1"},
		{0, 60, w - 1, 61, 2, "rail-h-2"},
	}
	for _, r := range bars {
		for y := r.Y0; y <= r.Y1; y++ {
			for x := r.X0; x <= r.X1; x++ {
				depths[y*w+x] = r.Depth
			}
		}
	}

	points := make([]impl.RefractPoint, 0, 2400)
	for y := 6; y < h-6; y += 2 {
		for x := 6; x < w-6; x += 2 {
			// Mix incidence angles so different channels reach different
			// distances; the canonical 3-4-5 vector dominates.
			p := impl.RefractPoint{
				X: x, Y: y, Depth: 5,
				Normal:    impl.Vec3{Z: 1},
				Incident:  impl.Vec3{X: 0.6, Z: -0.8},
				Thickness: 6,
			}
			switch (x + y) % 7 {
			case 0:
				p.Incident = impl.Vec3{X: 0.2, Z: -math.Sqrt(1 - 0.04)}
			case 1:
				p.Incident = impl.Vec3{X: 0.9, Z: -math.Sqrt(1 - 0.81)}
			case 2:
				p.Incident = impl.Vec3{X: -0.6, Z: -0.8}
			case 3:
				p.Incident = impl.Vec3{X: 0.45, Z: -math.Sqrt(1 - 0.2025)}
			}
			points = append(points, p)
		}
	}

	return &Scene{
		Name:  "railing-occlusion",
		Width: w, Height: h,
		Colors:    encodedColors(n),
		Depths:    depths,
		Occluders: bars,
		Points:    points,
		Cfg:       defaultAcceptCfg(),
		Env:       sentinelCube(),
		EnvSet:    true,
	}
}

// edgeSeamScene concentrates points on the four borders with extreme thickness
// and outward grazing incidence that would wrap under a modulo sampler.
func edgeSeamScene() *Scene {
	const w, h = 48, 48
	n := w * h
	depths := make([]float64, n)
	for i := range depths {
		depths[i] = 20
	}
	// IOR max 1.2 keeps the X=0.9 grazing case below the TIR gate
	// (1.2*0.81=0.972) so the border offset path is exercised.
	cfg := impl.RefractionConfig{MaxOffset: 16, MaxRetries: 4, Scale: 1, IOR: [3]float64{1.0, 1.1, 1.2}}
	points := make([]impl.RefractPoint, 0, 4*w+64)
	mk := func(x, y int, inc impl.Vec3, thick float64) impl.RefractPoint {
		return impl.RefractPoint{X: x, Y: y, Depth: 5, Normal: impl.Vec3{Z: 1}, Incident: inc, Thickness: thick}
	}
	for y := 0; y < h; y++ {
		// left edge: negative transverse direction must clamp to x=0
		points = append(points, mk(0, y, impl.Vec3{X: -0.9, Z: -math.Sqrt(1 - 0.81)}, 100))
		// right edge: positive transverse direction must clamp to x=w-1
		points = append(points, mk(w-1, y, impl.Vec3{X: 0.9, Z: -math.Sqrt(1 - 0.81)}, 100))
	}
	for x := 0; x < w; x++ {
		// top edge: negative Y transverse clamps to y=0
		points = append(points, mk(x, 0, impl.Vec3{Y: -0.9, Z: -math.Sqrt(1 - 0.81)}, 100))
		// bottom edge: positive Y transverse clamps to y=h-1
		points = append(points, mk(x, h-1, impl.Vec3{Y: 0.9, Z: -math.Sqrt(1 - 0.81)}, 100))
	}
	rng := rand.New(rand.NewSource(20261209))
	for i := 0; i < 128; i++ {
		x := rng.Intn(w)
		y := rng.Intn(h)
		ax := rng.Float64()*1.8 - 0.9
		az := -math.Sqrt(math.Max(0, 1-ax*ax))
		points = append(points, mk(x, y, impl.Vec3{X: ax, Z: az}, 2+rng.Float64()*90))
	}
	return &Scene{
		Name:  "screen-edge-seams",
		Width: w, Height: h,
		Colors: encodedColors(n), Depths: depths,
		Points: points, Cfg: cfg,
		Env: sentinelCube(), EnvSet: true,
	}
}

// thinWallScene puts a 2px near wall in a large bright background and sprinkles
// water points around it to check retries recover background colors.
func thinWallScene() *Scene {
	const w, h = 64, 64
	n := w * h
	depths := make([]float64, n)
	for i := range depths {
		depths[i] = 20
	}
	wall := rect{31, 4, 32, h - 5, 2, "thin-wall"}
	for y := wall.Y0; y <= wall.Y1; y++ {
		for x := wall.X0; x <= wall.X1; x++ {
			depths[y*w+x] = wall.Depth
		}
	}
	points := make([]impl.RefractPoint, 0, 1600)
	for y := 4; y < h-4; y++ {
		for x := 4; x < w-4; x += 1 {
			if (x+y)%2 != 0 {
				continue
			}
			points = append(points, impl.RefractPoint{
				X: x, Y: y, Depth: 5, Normal: impl.Vec3{Z: 1},
				Incident:  impl.Vec3{X: 0.6, Z: -0.8},
				Thickness: 6,
			})
		}
	}
	return &Scene{
		Name: "thin-wall-no-black", Width: w, Height: h,
		Colors: encodedColors(n), Depths: depths, Occluders: []rect{wall},
		Points: points, Cfg: defaultAcceptCfg(),
		Env: sentinelCube(), EnvSet: true,
	}
}

// harshBudgetScene forces every base target onto a near occluder so the retry
// ladder runs to the configured maximum for most points.
func harshBudgetScene(points int, maxRetries int) *Scene {
	const w, h = 80, 80
	n := w * h
	depths := make([]float64, n)
	for i := range depths {
		// Only the surface anchor column neighborhood is far; every offset
		// target (nonzero displacement) lands on depth 1.
		depths[i] = 1
	}
	// A single far pixel per row is placed at the anchor itself by the caller
	// when needed; here anchors stay at depth 1 too, so the guard exhausts and
	// falls back to the unoffset source.
	pts := make([]impl.RefractPoint, 0, points)
	rng := rand.New(rand.NewSource(777))
	for i := 0; i < points; i++ {
		x := 8 + rng.Intn(w-16)
		y := 8 + rng.Intn(h-16)
		pts = append(pts, impl.RefractPoint{
			X: x, Y: y, Depth: 5, Normal: impl.Vec3{Z: 1},
			Incident:  impl.Vec3{X: 0.6, Z: -0.8},
			Thickness: 6,
		})
		// The surface anchor itself is the valid far background (as in the
		// official unoffset-fallback test); every non-zero offset target is on
		// the depth-1 near plane.
		depths[y*w+x] = 20
	}
	cfg := defaultAcceptCfg()
	cfg.MaxRetries = maxRetries
	return &Scene{
		Name: "harsh-retry-budget", Width: w, Height: h,
		Colors: encodedColors(n), Depths: depths, Points: pts, Cfg: cfg,
		Env: sentinelCube(), EnvSet: true,
	}
}

func (s *Scene) index(x, y int) int { return y*s.Width + x }

func (s *Scene) depthAt(x, y int) float64 { return s.Depths[s.index(x, y)] }

func (s *Scene) String() string {
	return fmt.Sprintf("%s (%dx%d, %d points, maxRetries=%d)", s.Name, s.Width, s.Height, len(s.Points), s.Cfg.MaxRetries)
}

// tirReproScene is the pinned critical-angle case from the official tests:
// IOR[2]=2.5 with grazing X=0.9 must route to the environment, not the screen.
func tirReproScene() *Scene {
	const w, h = 32, 32
	n := w * h
	depths := make([]float64, n)
	for i := range depths {
		depths[i] = 10
	}
	points := []impl.RefractPoint{
		{X: 8, Y: 12, Depth: 5, Normal: impl.Vec3{Z: 1}, Incident: impl.Vec3{X: 0.9, Z: -math.Sqrt(1 - 0.81)}, Thickness: 6},
		{X: 16, Y: 12, Depth: 5, Normal: impl.Vec3{Z: 1}, Incident: impl.Vec3{X: 0.9, Z: -math.Sqrt(1 - 0.81)}, Thickness: 6},
		{X: 8, Y: 12, Depth: 5, Normal: impl.Vec3{Z: 1}, Incident: impl.Vec3{X: 0.6, Z: -0.8}, Thickness: 6},
	}
	return &Scene{
		Name: "tir-critical-edge", Width: w, Height: h,
		Colors: encodedColors(n), Depths: depths, Points: points,
		Cfg: highIORTirCfg(), Env: sentinelCube(), EnvSet: true,
	}
}
