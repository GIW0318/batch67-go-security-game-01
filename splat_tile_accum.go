package task

import "errors"

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering splats, preparing a frame and resolving
// pixels.
var (
	ErrInvalidSplat   = errors.New("invalid splat")
	ErrDuplicateSplat = errors.New("splat already registered")
	ErrSplatLimit     = errors.New("splat table is full")
	ErrSplatNotFound  = errors.New("splat not found")
	ErrBadFrame       = errors.New("invalid frame parameters")
	ErrBehindCamera   = errors.New("splat center behind the near plane")
	ErrNoFrame        = errors.New("no built frame")
	ErrTileRange      = errors.New("tile index out of range")
	ErrPixelRange     = errors.New("pixel index out of range")
	ErrBadSnapshot    = errors.New("malformed splat snapshot")
)

// Vec2 is a screen space point.
type Vec2 struct {
	X float64
	Y float64
}

// Vec3 is a point or direction in scene space.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// Mat3 is a row major three by three matrix.
type Mat3 struct {
	M [9]float64
}

// Splat is one registered gaussian sample.
type Splat struct {
	ID         string
	Center     Vec3
	Covariance Mat3
	Opacity    float64
	Color      Vec3
}

// SplatConfig bounds the splat table, tile tables and pixel accumulation.
type SplatConfig struct {
	MaxSplats           int
	TileSize            int
	TileCapacity        int
	MaxSamplesPerPixel  int
	MaxSplatsPerFrame   int
	TransmittanceCutoff float64
	MinVariance         float64
}

// FrameParams describes one camera and target.
type FrameParams struct {
	Right   Vec3
	Up      Vec3
	Forward Vec3
	FocalX  float64
	FocalY  float64
	Near    float64
	Width   int
	Height  int
}

// Bounds is a tile rectangle covered by one projected splat.
type Bounds struct {
	MinTileX int
	MinTileY int
	MaxTileX int
	MaxTileY int
}

// SplatProjection reports the screen footprint of one splat.
type SplatProjection struct {
	SplatID string
	Center  Vec2
	CovXX   float64
	CovXY   float64
	CovYY   float64
	Depth   float64
	Bounds  Bounds
}

// TileEntry is one splat registered in a tile.
type TileEntry struct {
	SplatID string
	Depth   float64
}

// PixelResult reports the accumulated color and remaining transmittance.
type PixelResult struct {
	Color         Vec3
	Transmittance float64
	Samples       int
	Truncated     bool
}

// FrameReport summarises one built frame.
type FrameReport struct {
	Frame      int
	Projected  int
	Culled     int
	Registered int
	Dropped    int
	Tiles      int
}

// SplatStats summarises the splat table and frame counters.
type SplatStats struct {
	Splats     int
	Frames     int
	Registered int
	Dropped    int
	Rejected   int
}

// SplatTileAccum owns the splat table, the tile sample tables and the
// transmittance accumulator of the current frame.
type SplatTileAccum struct {
	cfg SplatConfig
}

// NewSplatTileAccum builds an empty accumulator with the given limits.
func NewSplatTileAccum(cfg SplatConfig) *SplatTileAccum {
	return &SplatTileAccum{cfg: cfg}
}

// Config returns the limits the accumulator was built with.
func (s *SplatTileAccum) Config() SplatConfig {
	return s.cfg
}

// AddSplat validates and registers one splat.
func (s *SplatTileAccum) AddSplat(splat Splat) error {
	return errNotImplemented
}

// SplatCount returns the number of registered splats.
func (s *SplatTileAccum) SplatCount() int {
	return 0
}

// BeginFrame validates the frame parameters and resets the tile tables.
func (s *SplatTileAccum) BeginFrame(p FrameParams) error {
	return errNotImplemented
}

// Project culls and projects one splat into screen space.
func (s *SplatTileAccum) Project(splatID string) (SplatProjection, error) {
	return SplatProjection{}, errNotImplemented
}

// BuildFrame culls, projects, bins and sorts every splat of the begun frame.
func (s *SplatTileAccum) BuildFrame() (FrameReport, error) {
	return FrameReport{}, errNotImplemented
}

// TileSamples lists the samples of one tile ordered by depth and then id.
func (s *SplatTileAccum) TileSamples(tileX, tileY int) ([]TileEntry, error) {
	return nil, errNotImplemented
}

// ResolvePixel accumulates the samples of the tile that contains one pixel.
func (s *SplatTileAccum) ResolvePixel(x, y int) (PixelResult, error) {
	return PixelResult{}, errNotImplemented
}

// FrameIndex returns the index of the last begun frame.
func (s *SplatTileAccum) FrameIndex() int {
	return 0
}

// Snapshot exports splats, frame parameters, tile tables and the frame index.
func (s *SplatTileAccum) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole accumulator state from a snapshot.
func (s *SplatTileAccum) Restore(data []byte) error {
	return errNotImplemented
}

// Stats reports splats, frames, registrations and drops.
func (s *SplatTileAccum) Stats() SplatStats {
	return SplatStats{}
}
