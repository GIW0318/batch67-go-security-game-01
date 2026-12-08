package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"sync"
)

// Errors reported while copying the opaque source, refracting samples,
// validating depth and exchanging snapshots.
var (
	ErrInvalidConfig           = errors.New("invalid refraction config")
	ErrInvalidFrame            = errors.New("invalid refraction frame")
	ErrInvalidSource           = errors.New("invalid refraction source")
	ErrNoSource                = errors.New("refraction source not copied")
	ErrInvalidPoint            = errors.New("invalid refraction point")
	ErrInvalidChannel          = errors.New("invalid color channel")
	ErrTotalInternalReflection = errors.New("total internal reflection")
	ErrBadSnapshot             = errors.New("malformed refraction snapshot")
)

// Vec3 is one three dimensional vector.
type Vec3 struct{ X, Y, Z float64 }

// RGB is one linear color sample.
type RGB struct{ R, G, B float64 }

// Camera identifies the camera a source copy belongs to.
type Camera struct {
	ID       int
	Position Vec3
}

// RefractionConfig carries the screen offset limit, retry limit, thickness
// scale and the per channel refractive indices.
type RefractionConfig struct {
	MaxOffset  int
	MaxRetries int
	Scale      float64
	IOR        [3]float64
}

// RefractPoint is one refracting surface point.
type RefractPoint struct {
	X, Y      int
	Depth     float64
	Normal    Vec3
	Incident  Vec3
	Thickness float64
}

// RefractSource tells where a refracting sample was taken from.
type RefractSource int

// Refraction sample sources.
const (
	SourceOffset RefractSource = iota
	SourceUnoffset
	SourceEnvironment
)

// RefractResult is the outcome of one refracting sample.
type RefractResult struct {
	Color   RGB
	Source  RefractSource
	Retries int
}

// RefractStats reports the counters of the current frame.
type RefractStats struct {
	Frames         int
	Points         int
	ChannelSamples int
	Fallbacks      int
	Environment    int
	ClampedOffsets int
}

// snapshotMagic prefixes every serialized guard snapshot.
const snapshotMagic = "RDFG1\n"

// snapshotVersion is the supported snapshot payload revision.
const snapshotVersion = 1

// snapshotDTO is the serializable whole-state payload.
type snapshotDTO struct {
	Magic      string           `json:"magic"`
	Version    int              `json:"version"`
	Config     RefractionConfig `json:"config"`
	HaveFrame  bool             `json:"have_frame"`
	FrameID    int              `json:"frame_id"`
	Width      int              `json:"width"`
	Height     int              `json:"height"`
	Camera     Camera           `json:"camera"`
	Generation int              `json:"generation"`
	Colors     []RGB            `json:"colors"`
	Depths     []float64        `json:"depths"`
	EnvSet     bool             `json:"env_set"`
	Env        [6]RGB           `json:"env"`
	Output     []RGB            `json:"output"`
	Stats      RefractStats     `json:"stats"`
}

// RefractionDepthGuard owns the opaque source copy, its generation, the
// environment cube and the composited refraction output. All state is guarded
// by mu so frame publication, sampling, snapshots and restore interleave
// safely.
type RefractionDepthGuard struct {
	cfg RefractionConfig
	mu  sync.Mutex

	haveFrame  bool
	frameID    int
	width      int
	height     int
	camera     Camera
	colors     []RGB
	depths     []float64
	generation int

	envSet bool
	env    [6]RGB

	output []RGB

	stats RefractStats
}

// NewRefractionDepthGuard builds an empty guard with the given offset limit,
// retry limit, scale and refractive indices.
func NewRefractionDepthGuard(cfg RefractionConfig) *RefractionDepthGuard {
	return &RefractionDepthGuard{cfg: cfg}
}

// Config returns the offset limit, retry limit, scale and indices.
func (g *RefractionDepthGuard) Config() RefractionConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

func finiteFloat(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func finiteVec(v Vec3) bool {
	return finiteFloat(v.X) && finiteFloat(v.Y) && finiteFloat(v.Z)
}

func finiteRGB(c RGB) bool {
	return finiteFloat(c.R) && finiteFloat(c.G) && finiteFloat(c.B)
}

// vecLength returns the Euclidean norm. The common bounded game-vector path
// uses a single squared sum + sqrt (the hot path calls this several times per
// channel); Hypot is only the overflow/non-finite fallback.
func vecLength(x, y, z float64) float64 {
	squared := x*x + y*y + z*z
	if finiteFloat(squared) && squared > 0 {
		return math.Sqrt(squared)
	}
	hypot := math.Hypot(math.Hypot(x, y), z)
	if finiteFloat(hypot) && hypot > 0 {
		return hypot
	}
	return 0
}

// planeLength returns width*height while rejecting dimension overflow.
func planeLength(width, height int) (int, bool) {
	if width <= 0 || height <= 0 {
		return 0, false
	}
	const maxInt = int(^uint(0) >> 1)
	if width > maxInt/height {
		return 0, false
	}
	return width * height, true
}

func pointInBounds(p RefractPoint, width, height int) bool {
	return p.X >= 0 && p.X < width && p.Y >= 0 && p.Y < height
}

// validConfig mirrors the constructor contract: non-negative budgets, a
// positive finite thickness scale and strictly positive finite indices.
func validConfig(cfg RefractionConfig) bool {
	if cfg.MaxOffset < 0 || cfg.MaxRetries < 0 {
		return false
	}
	if !finiteFloat(cfg.Scale) || cfg.Scale <= 0 {
		return false
	}
	for _, ior := range cfg.IOR {
		if !finiteFloat(ior) || ior <= 0 {
			return false
		}
	}
	return true
}

// BeginFrame copies the opaque color and depth planes once and publishes a new
// source generation. Everything is validated before any state is touched, so a
// rejected frame leaves the previously published generation intact.
func (g *RefractionDepthGuard) BeginFrame(frameID, width, height int, camera Camera, colors []RGB, depths []float64) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !validConfig(g.cfg) {
		return ErrInvalidConfig
	}
	if frameID < 0 || width <= 0 || height <= 0 {
		return ErrInvalidFrame
	}
	count, ok := planeLength(width, height)
	if !ok || len(colors) != count || len(depths) != count {
		return ErrInvalidSource
	}
	if camera.ID < 0 || !finiteVec(camera.Position) {
		return ErrInvalidSource
	}
	for i := 0; i < count; i++ {
		if !finiteRGB(colors[i]) {
			return ErrInvalidSource
		}
	}
	for i := 0; i < count; i++ {
		depth := depths[i]
		if !finiteFloat(depth) || depth < 0 {
			return ErrInvalidSource
		}
	}

	// Defensive copies: the caller may reuse or mutate its slices after the
	// call and the published generation must stay frozen.
	copiedColors := append([]RGB(nil), colors...)
	copiedDepths := append([]float64(nil), depths...)

	g.haveFrame = true
	g.frameID = frameID
	g.width = width
	g.height = height
	g.camera = camera
	g.colors = copiedColors
	g.depths = copiedDepths
	g.generation++
	g.output = make([]RGB, count)

	// Per-frame counters restart for the freshly published frame; Frames is
	// the cumulative number of published frames since creation/Reset.
	g.stats.Points = 0
	g.stats.ChannelSamples = 0
	g.stats.Fallbacks = 0
	g.stats.Environment = 0
	g.stats.ClampedOffsets = 0
	g.stats.Frames++

	return nil
}

// Generation returns the generation of the published source copy.
func (g *RefractionDepthGuard) Generation() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation
}

// Camera returns the camera of the published source copy.
func (g *RefractionDepthGuard) Camera() (Camera, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.camera, g.haveFrame
}

// SetEnvironment installs the six environment cube faces in the order positive
// X, negative X, positive Y, negative Y, positive Z, negative Z.
func (g *RefractionDepthGuard) SetEnvironment(cube [6]RGB) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.env = cube
	g.envSet = true
	return nil
}

// Environment returns the six environment cube faces.
func (g *RefractionDepthGuard) Environment() ([6]RGB, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.env, g.envSet
}

// refractionOffset computes the base screen displacement (in pixels) of one
// color channel.
//
// The incident vector is the propagation direction toward the surface and the
// normal points back toward the incident side. The lateral displacement over
// the point thickness is Thickness*Scale*tan(thetaT), where the per-channel
// index bends the transverse component. The critical-angle contract used by
// the guard is ior*sin(thetaI)^2 > 1: beyond it the ray undergoes total
// internal reflection and the caller must use the environment cube.
func refractionOffset(cfg RefractionConfig, p RefractPoint, channel int) (ox, oy int, totalInternalReflection, clamped bool) {
	ior := cfg.IOR[channel]

	ix, iy, iz := p.Incident.X, p.Incident.Y, p.Incident.Z
	if length := vecLength(ix, iy, iz); length < 1e-12 {
		ix, iy, iz = 0, 0, -1
	} else {
		ix, iy, iz = ix/length, iy/length, iz/length
	}

	nx, ny, nz := p.Normal.X, p.Normal.Y, p.Normal.Z
	if length := vecLength(nx, ny, nz); length < 1e-12 {
		nx, ny, nz = 0, 0, 1
	} else {
		nx, ny, nz = nx/length, ny/length, nz/length
	}

	// Transverse (screen-plane) part of the incident direction.
	dot := ix*nx + iy*ny + iz*nz
	tx := ix - dot*nx
	ty := iy - dot*ny
	tz := iz - dot*nz
	sinIncident := vecLength(tx, ty, tz)
	if sinIncident > 1 {
		sinIncident = 1
	}

	sinTransmittedSquared := ior * sinIncident * sinIncident
	if sinTransmittedSquared > 1.0 {
		return 0, 0, true, false
	}

	cosTransmitted := math.Sqrt(math.Max(0, 1-sinTransmittedSquared))
	tanTransmitted := 0.0
	if cosTransmitted > 1e-12 {
		tanTransmitted = math.Sqrt(sinTransmittedSquared) / cosTransmitted
	} else {
		tanTransmitted = 1e6
	}

	dirX, dirY := 0.0, 0.0
	if sinIncident > 1e-12 {
		dirX = tx / sinIncident
		dirY = ty / sinIncident
	}

	reach := p.Thickness * cfg.Scale * tanTransmitted
	rawX := reach * dirX
	rawY := reach * dirY

	// Keep the float->int conversion finite and bounded before the configured
	// per-axis limit clamp.
	const hugeRaw = 1e9
	if !finiteFloat(rawX) || math.Abs(rawX) > hugeRaw {
		rawX = math.Copysign(hugeRaw, rawX)
	}
	if !finiteFloat(rawY) || math.Abs(rawY) > hugeRaw {
		rawY = math.Copysign(hugeRaw, rawY)
	}
	ox = int(math.Round(rawX))
	oy = int(math.Round(rawY))

	limit := cfg.MaxOffset
	if ox > limit {
		ox = limit
		clamped = true
	} else if ox < -limit {
		ox = -limit
		clamped = true
	}
	if oy > limit {
		oy = limit
		clamped = true
	} else if oy < -limit {
		oy = -limit
		clamped = true
	}
	return ox, oy, false, clamped
}

// clampCoordinate folds a sampled coordinate into the valid screen rectangle
// by edge clamping. It never wraps to the opposite edge, which is what used to
// produce the thin colored seam around the screen border.
func clampCoordinate(value, extent int) int {
	if value < 0 {
		return 0
	}
	if value >= extent {
		return extent - 1
	}
	return value
}

// environmentFace selects one cube face from the total-internal-reflection
// direction: the reflected ray's dominant axis and sign. Face order is +X,
// -X, +Y, -Y, +Z, -Z.
func environmentFace(p RefractPoint) int {
	ix, iy, iz := p.Incident.X, p.Incident.Y, p.Incident.Z
	if length := vecLength(ix, iy, iz); length < 1e-12 {
		ix, iy, iz = 0, 0, -1
	} else {
		ix, iy, iz = ix/length, iy/length, iz/length
	}
	nx, ny, nz := p.Normal.X, p.Normal.Y, p.Normal.Z
	if length := vecLength(nx, ny, nz); length < 1e-12 {
		nx, ny, nz = 0, 0, 1
	} else {
		nx, ny, nz = nx/length, ny/length, nz/length
	}

	dot := ix*nx + iy*ny + iz*nz
	rx := ix - 2*dot*nx
	ry := iy - 2*dot*ny
	rz := iz - 2*dot*nz

	absX, absY, absZ := math.Abs(rx), math.Abs(ry), math.Abs(rz)
	switch {
	case absX >= absY && absX >= absZ:
		if rx >= 0 {
			return 0
		}
		return 1
	case absY >= absZ:
		if ry >= 0 {
			return 2
		}
		return 3
	default:
		if rz >= 0 {
			return 4
		}
		return 5
	}
}

// Refract samples one refracting point with the per channel offsets, the depth
// guard and the environment fallback.
func (g *RefractionDepthGuard) Refract(p RefractPoint) (RefractResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !g.haveFrame {
		return RefractResult{}, ErrNoSource
	}
	if !pointInBounds(p, g.width, g.height) {
		return RefractResult{}, ErrInvalidPoint
	}
	g.stats.Points++

	// Resolve the three base channel offsets up front. A critical-angle
	// channel reroutes the whole point to the environment cube instead of
	// sampling the screen at a grazing, hard-breaking offset.
	var base [3][2]int
	for channel := 0; channel < 3; channel++ {
		ox, oy, tir, clamped := refractionOffset(g.cfg, p, channel)
		if clamped {
			g.stats.ClampedOffsets++
		}
		if tir {
			color := RGB{}
			if g.envSet {
				color = g.env[environmentFace(p)]
			}
			index := p.Y*g.width + p.X
			g.output[index] = color
			g.stats.Environment++
			return RefractResult{Color: color, Source: SourceEnvironment, Retries: 0}, nil
		}
		base[channel] = [2]int{ox, oy}
	}

	// Depth-guarded retry ladder. Level 0 uses the full offset; retry level
	// level shrinks every channel displacement by 1/(level+1). A candidate
	// target is accepted only when its opaque depth is at or behind the
	// refracting surface (depth >= p.Depth). A nearer depth is a foreground
	// occluder (for example the railing) and the sample is rejected rather
	// than copied.
	maxRetries := g.cfg.MaxRetries
	for level := 0; level <= maxRetries; level++ {
		divisor := level + 1
		var targetIndex [3]int
		allAccepted := true

		for channel := 0; channel < 3; channel++ {
			offsetX := base[channel][0] / divisor
			offsetY := base[channel][1] / divisor
			targetX := clampCoordinate(p.X+offsetX, g.width)
			targetY := clampCoordinate(p.Y+offsetY, g.height)
			index := targetY*g.width + targetX
			targetIndex[channel] = index

			if g.depths[index] < p.Depth {
				allAccepted = false
				break
			}
		}

		if allAccepted {
			var color RGB
			for channel := 0; channel < 3; channel++ {
				sample := g.colors[targetIndex[channel]]
				switch channel {
				case 0:
					color.R = sample.R
				case 1:
					color.G = sample.G
				case 2:
					color.B = sample.B
				}
			}
			index := p.Y*g.width + p.X
			g.output[index] = color
			g.stats.ChannelSamples += 3
			return RefractResult{Color: color, Source: SourceOffset, Retries: level}, nil
		}
	}

	// Every offset level reached a nearer occluder: fall back to the unoffset
	// source pixel under the surface point, which is the opaque background
	// the sheet refracts.
	anchor := p.Y*g.width + p.X
	color := g.colors[anchor]
	g.output[anchor] = color
	g.stats.ChannelSamples += 3
	g.stats.Fallbacks++
	return RefractResult{Color: color, Source: SourceUnoffset, Retries: maxRetries}, nil
}

// Offset returns the clamped screen offset of one color channel.
func (g *RefractionDepthGuard) Offset(p RefractPoint, channel int) (int, int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if channel < 0 || channel > 2 {
		return 0, 0, ErrInvalidChannel
	}
	if !g.haveFrame {
		return 0, 0, ErrNoSource
	}
	if !pointInBounds(p, g.width, g.height) {
		return 0, 0, ErrInvalidPoint
	}

	ox, oy, tir, clamped := refractionOffset(g.cfg, p, channel)
	if tir {
		return 0, 0, ErrTotalInternalReflection
	}
	if clamped {
		g.stats.ClampedOffsets++
	}
	return ox, oy, nil
}

// Pixel returns one composited refraction pixel of the current frame.
func (g *RefractionDepthGuard) Pixel(x, y int) (RGB, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.haveFrame || x < 0 || y < 0 || x >= g.width || y >= g.height {
		return RGB{}, false
	}
	return g.output[y*g.width+x], true
}

// Depth returns one depth of the opaque source copy.
func (g *RefractionDepthGuard) Depth(x, y int) (float64, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.haveFrame || x < 0 || y < 0 || x >= g.width || y >= g.height {
		return 0, false
	}
	return g.depths[y*g.width+x], true
}

// Stats reports the counters of the current frame.
func (g *RefractionDepthGuard) Stats() RefractStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

// Snapshot exports the config, source generation, camera, planes, environment,
// output pixels and stats as one versioned byte payload.
func (g *RefractionDepthGuard) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	dto := snapshotDTO{
		Magic:      snapshotMagic,
		Version:    snapshotVersion,
		Config:     g.cfg,
		HaveFrame:  g.haveFrame,
		FrameID:    g.frameID,
		Width:      g.width,
		Height:     g.height,
		Camera:     g.camera,
		Generation: g.generation,
		Colors:     g.colors,
		Depths:     g.depths,
		EnvSet:     g.envSet,
		Env:        g.env,
		Output:     g.output,
		Stats:      g.stats,
	}

	var buffer bytes.Buffer
	buffer.WriteString(snapshotMagic)
	if err := json.NewEncoder(&buffer).Encode(&dto); err != nil {
		return nil, ErrBadSnapshot
	}
	return buffer.Bytes(), nil
}

// Restore replaces the whole guard state from a snapshot. A malformed payload
// is rejected with ErrBadSnapshot and leaves the current state untouched.
func (g *RefractionDepthGuard) Restore(data []byte) error {
	magicLength := len(snapshotMagic)
	if len(data) < magicLength || string(data[:magicLength]) != snapshotMagic {
		return ErrBadSnapshot
	}

	var dto snapshotDTO
	if err := json.Unmarshal(data[magicLength:], &dto); err != nil {
		return ErrBadSnapshot
	}
	if dto.Version != snapshotVersion || dto.Magic != snapshotMagic {
		return ErrBadSnapshot
	}

	var planeCount int
	if dto.HaveFrame {
		count, ok := planeLength(dto.Width, dto.Height)
		if !ok || len(dto.Colors) != count || len(dto.Depths) != count {
			return ErrBadSnapshot
		}
		if len(dto.Output) != 0 && len(dto.Output) != count {
			return ErrBadSnapshot
		}
		if dto.Generation < 0 || dto.Camera.ID < 0 {
			return ErrBadSnapshot
		}
		planeCount = count
	} else if len(dto.Colors) != 0 || len(dto.Depths) != 0 || len(dto.Output) != 0 {
		return ErrBadSnapshot
	}

	output := dto.Output
	if dto.HaveFrame && len(output) != planeCount {
		output = make([]RGB, planeCount)
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.cfg = dto.Config
	g.haveFrame = dto.HaveFrame
	g.frameID = dto.FrameID
	g.width = dto.Width
	g.height = dto.Height
	g.camera = dto.Camera
	g.generation = dto.Generation
	g.colors = dto.Colors
	g.depths = dto.Depths
	g.envSet = dto.EnvSet
	g.env = dto.Env
	g.output = output
	g.stats = dto.Stats
	return nil
}

// Reset drops the source, generation, output pixels, environment and stats but
// keeps the configured limits and indices.
func (g *RefractionDepthGuard) Reset() {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.haveFrame = false
	g.frameID = 0
	g.width = 0
	g.height = 0
	g.camera = Camera{}
	g.colors = nil
	g.depths = nil
	g.generation = 0
	g.envSet = false
	g.env = [6]RGB{}
	g.output = nil
	g.stats = RefractStats{}
}
