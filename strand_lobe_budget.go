package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering guides, deriving strands, shading,
// submitting fragments and exchanging snapshots.
var (
	ErrInvalidConfig   = errors.New("invalid strand config")
	ErrInvalidFrame    = errors.New("invalid strand frame")
	ErrNoFrame         = errors.New("strand frame not begun")
	ErrInvalidGuide    = errors.New("invalid guide")
	ErrNotBuilt        = errors.New("strands not built")
	ErrInvalidLight    = errors.New("invalid light")
	ErrInvalidFragment = errors.New("invalid fragment")
	ErrBadSnapshot     = errors.New("malformed strand snapshot")
)

// Vec3 is one three dimensional vector.
type Vec3 struct{ X, Y, Z float64 }

// RGB is one linear color sample.
type RGB struct{ R, G, B float64 }

// StrandConfig carries the strand fan out, rebuild budget, per pixel fragment
// budget and the two specular lobe parameters.
type StrandConfig struct {
	StrandsPerGuide      int
	MaxRebuildPerFrame   int
	MaxFragmentsPerPixel int
	MinTransmittance     float64
	PrimaryShift         float64
	SecondaryShift       float64
	PrimaryExponent      float64
	SecondaryExponent    float64
	HairColor            RGB
}

// Guide is one registered guide curve.
type Guide struct {
	ID      int
	Version int
	Points  []Vec3
	Width   float64
}

// Strand is one derived strand of a guide version.
type Strand struct {
	GuideID int
	Index   int
	Version int
	Points  []Vec3
	Stale   bool
}

// Light is one directional light with its color.
type Light struct {
	Direction Vec3
	Color     RGB
}

// ShadeSample is the shading of one strand segment.
type ShadeSample struct {
	Segment   int
	Diffuse   RGB
	Primary   RGB
	Secondary RGB
}

// Fragment is one submitted hair fragment.
type Fragment struct {
	X      int
	Y      int
	Strand int
	Depth  float64
	Alpha  float64
	Color  RGB
}

// StrandStats reports the counters of the current frame and the strand cache.
type StrandStats struct {
	Frame     int
	Guides    int
	Built     int
	Rebuilt   int
	Stale     int
	Fragments int
	Kept      int
	Dropped   int
}

// StrandLobeBudget owns the guide table, the derived strand cache, the rebuild
// cursor, the per pixel fragment lists and the two lobe parameters.
type StrandLobeBudget struct {
	cfg StrandConfig
	mu  sync.Mutex
}

// NewStrandLobeBudget builds an empty strand budget with the given fan out and
// limits.
func NewStrandLobeBudget(cfg StrandConfig) *StrandLobeBudget {
	return &StrandLobeBudget{cfg: cfg}
}

// Config returns the fan out, budgets and lobe parameters.
func (s *StrandLobeBudget) Config() StrandConfig {
	return s.cfg
}

// BeginFrame opens one frame with its screen size.
func (s *StrandLobeBudget) BeginFrame(frame, width, height int) error {
	return errNotImplemented
}

// AddGuide registers or replaces one guide curve.
func (s *StrandLobeBudget) AddGuide(guide Guide) error {
	return errNotImplemented
}

// Build derives the strands of every guide whose version changed inside the
// rebuild budget and returns how many guides were rebuilt.
func (s *StrandLobeBudget) Build() (int, error) {
	return 0, errNotImplemented
}

// Strands returns the cached strands of one guide.
func (s *StrandLobeBudget) Strands(guideID int) ([]Strand, bool) {
	return nil, false
}

// Tangent returns the oriented tangent of one strand segment.
func (s *StrandLobeBudget) Tangent(guideID, strand, segment int) (Vec3, bool) {
	return Vec3{}, false
}

// Shade computes the diffuse term and the two offset specular lobes of one
// strand.
func (s *StrandLobeBudget) Shade(guideID, strand int, light Light) ([]ShadeSample, error) {
	return nil, errNotImplemented
}

// Submit registers fragments for the current frame and culls each pixel to its
// budget.
func (s *StrandLobeBudget) Submit(fragments []Fragment) error {
	return errNotImplemented
}

// PixelFragments returns the fragments kept for one pixel ordered by depth.
func (s *StrandLobeBudget) PixelFragments(x, y int) ([]Fragment, bool) {
	return nil, false
}

// PixelColor returns the front to back composited color of one pixel.
func (s *StrandLobeBudget) PixelColor(x, y int) (RGB, bool) {
	return RGB{}, false
}

// Stats reports the frame and strand cache counters.
func (s *StrandLobeBudget) Stats() StrandStats {
	return StrandStats{}
}

// Snapshot exports the guide table, strand cache, rebuild cursor, pixel
// fragments and stats.
func (s *StrandLobeBudget) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole strand state from a snapshot.
func (s *StrandLobeBudget) Restore(data []byte) error {
	return errNotImplemented
}

// Reset drops the frame, guides, strands, pixel fragments and stats but keeps
// the configured fan out and limits.
func (s *StrandLobeBudget) Reset() {}
