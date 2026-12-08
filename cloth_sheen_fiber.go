package task

import "errors"

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering cloth materials, publishing fiber pages
// and shading with the sheen lobe.
var (
	ErrInvalidMaterial      = errors.New("invalid cloth material")
	ErrDuplicateMaterial    = errors.New("material already registered")
	ErrMaterialLimit        = errors.New("material table is full")
	ErrMaterialNotFound     = errors.New("material not found")
	ErrBadPage              = errors.New("malformed fiber page")
	ErrGenerationRegression = errors.New("fiber page generation regressed")
	ErrOutsidePage          = errors.New("fiber uv outside the page")
	ErrBadCoverage          = errors.New("coverage outside the valid range")
	ErrBadSnapshot          = errors.New("malformed sheen snapshot")
)

// Vec2 is a texture space coordinate or direction.
type Vec2 struct {
	X float64
	Y float64
}

// Vec3 is a direction or color in linear space.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// ClothMaterial is one registered fabric appearance.
type ClothMaterial struct {
	ID            string
	BaseColor     Vec3
	SheenColor    Vec3
	SheenStrength float64
	Roughness     float64
	Opacity       float64
}

// FiberPage is one double buffered fiber direction texture page.
type FiberPage struct {
	Generation int
	Width      int
	Height     int
	Fibers     []Vec2
}

// SheenConfig bounds taps, materials and coverage levels.
type SheenConfig struct {
	MaxTaps           int
	MaxMaterials      int
	CoverageLevels    int
	CoverageThreshold float64
	Hysteresis        float64
}

// ShadeInput describes one shaded pixel sample.
type ShadeInput struct {
	MaterialID     string
	FiberUV        Vec2
	DU             Vec3
	DV             Vec3
	Normal         Vec3
	View           Vec3
	Light          Vec3
	LightColor     Vec3
	Coverage       float64
	PageGeneration int
}

// ShadeResult reports the mixed color and the sheen energy split.
type ShadeResult struct {
	Color        Vec3
	SheenShare   float64
	DiffuseShare float64
	Taps         int
	Stale        bool
	Isotropic    bool
}

// SheenStats summarises materials, pages and shading counters.
type SheenStats struct {
	Materials       int
	PageGeneration  int
	PagePublishes   int
	Shaded          int
	Stale           int
	Isotropic       int
	CoverageUpdates int
}

// ClothSheenFiber owns materials, the bound fiber page and the per material
// coverage level.
type ClothSheenFiber struct {
	cfg SheenConfig
}

// NewClothSheenFiber builds an empty sheen model with the given limits.
func NewClothSheenFiber(cfg SheenConfig) *ClothSheenFiber {
	return &ClothSheenFiber{cfg: cfg}
}

// Config returns the limits the model was built with.
func (c *ClothSheenFiber) Config() SheenConfig {
	return c.cfg
}

// RegisterMaterial validates and stores one cloth material.
func (c *ClothSheenFiber) RegisterMaterial(m ClothMaterial) error {
	return errNotImplemented
}

// MaterialCount returns the number of registered materials.
func (c *ClothSheenFiber) MaterialCount() int {
	return 0
}

// PublishPage swaps in a whole fiber page and its generation.
func (c *ClothSheenFiber) PublishPage(page FiberPage) error {
	return errNotImplemented
}

// PageGeneration returns the generation of the bound fiber page.
func (c *ClothSheenFiber) PageGeneration() int {
	return 0
}

// AdvanceCoverage moves the stored coverage level of one material and returns
// the resulting level.
func (c *ClothSheenFiber) AdvanceCoverage(materialID string, coverage float64) (int, error) {
	return 0, errNotImplemented
}

// CoverageLevel returns the stored coverage level of one material.
func (c *ClothSheenFiber) CoverageLevel(materialID string) (int, error) {
	return 0, errNotImplemented
}

// Shade evaluates the sheen lobe and the energy split for one sample.
func (c *ClothSheenFiber) Shade(in ShadeInput) (ShadeResult, error) {
	return ShadeResult{}, errNotImplemented
}

// FiberDirection returns the texture space fiber direction at one uv.
func (c *ClothSheenFiber) FiberDirection(uv Vec2) (Vec2, error) {
	return Vec2{}, errNotImplemented
}

// Snapshot exports materials, the bound page, coverage levels and counters.
func (c *ClothSheenFiber) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole sheen state from a snapshot.
func (c *ClothSheenFiber) Restore(data []byte) error {
	return errNotImplemented
}

// Stats reports materials, page generations and shading counters.
func (c *ClothSheenFiber) Stats() SheenStats {
	return SheenStats{}
}
