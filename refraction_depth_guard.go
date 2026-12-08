package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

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

// RefractionDepthGuard owns the opaque source copy, its generation, the
// environment cube and the composited refraction output.
type RefractionDepthGuard struct {
	cfg RefractionConfig
	mu  sync.Mutex
}

// NewRefractionDepthGuard builds an empty guard with the given offset limit,
// retry limit, scale and refractive indices.
func NewRefractionDepthGuard(cfg RefractionConfig) *RefractionDepthGuard {
	return &RefractionDepthGuard{cfg: cfg}
}

// Config returns the offset limit, retry limit, scale and indices.
func (g *RefractionDepthGuard) Config() RefractionConfig {
	return g.cfg
}

// BeginFrame copies the opaque color and depth planes once and publishes a new
// source generation.
func (g *RefractionDepthGuard) BeginFrame(frameID, width, height int, camera Camera, colors []RGB, depths []float64) error {
	return errNotImplemented
}

// Generation returns the generation of the published source copy.
func (g *RefractionDepthGuard) Generation() int {
	return 0
}

// Camera returns the camera of the published source copy.
func (g *RefractionDepthGuard) Camera() (Camera, bool) {
	return Camera{}, false
}

// SetEnvironment installs the six environment cube faces in the order positive
// X, negative X, positive Y, negative Y, positive Z, negative Z.
func (g *RefractionDepthGuard) SetEnvironment(cube [6]RGB) error {
	return errNotImplemented
}

// Environment returns the six environment cube faces.
func (g *RefractionDepthGuard) Environment() ([6]RGB, bool) {
	return [6]RGB{}, false
}

// Refract samples one refracting point with the per channel offsets, the depth
// guard and the environment fallback.
func (g *RefractionDepthGuard) Refract(p RefractPoint) (RefractResult, error) {
	return RefractResult{}, errNotImplemented
}

// Offset returns the clamped screen offset of one color channel.
func (g *RefractionDepthGuard) Offset(p RefractPoint, channel int) (int, int, error) {
	return 0, 0, errNotImplemented
}

// Pixel returns one composited refraction pixel of the current frame.
func (g *RefractionDepthGuard) Pixel(x, y int) (RGB, bool) {
	return RGB{}, false
}

// Depth returns one depth of the opaque source copy.
func (g *RefractionDepthGuard) Depth(x, y int) (float64, bool) {
	return 0, false
}

// Stats reports the counters of the current frame.
func (g *RefractionDepthGuard) Stats() RefractStats {
	return RefractStats{}
}

// Snapshot exports the config, source generation, camera, planes, environment,
// output pixels and stats.
func (g *RefractionDepthGuard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole guard state from a snapshot.
func (g *RefractionDepthGuard) Restore(data []byte) error {
	return errNotImplemented
}

// Reset drops the source, generation, output pixels, environment and stats but
// keeps the configured limits and indices.
func (g *RefractionDepthGuard) Reset() {}
