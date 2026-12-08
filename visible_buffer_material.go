package task

import "errors"

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering materials, submitting visible records and
// resolving the deferred pixels.
var (
	ErrInvalidMaterial   = errors.New("invalid material")
	ErrDuplicateMaterial = errors.New("material already registered")
	ErrMaterialLimit     = errors.New("material table is full")
	ErrUnknownMaterial   = errors.New("material not found")
	ErrLayoutMismatch    = errors.New("vertex layout not accepted by the material")
	ErrInvalidRecord     = errors.New("invalid visible record")
	ErrPixelRange        = errors.New("pixel outside the target")
	ErrPendingFull       = errors.New("pending table is full")
	ErrBadConfig         = errors.New("invalid target configuration")
	ErrPackRange         = errors.New("record field outside the packed range")
	ErrBadSnapshot       = errors.New("malformed visibility snapshot")
)

// Vec2 is a pair of barycentric weights.
type Vec2 struct {
	X float64
	Y float64
}

// Vec3 is a linear color.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// Material is one deferred shading material together with the vertex layouts
// it accepts.
type Material struct {
	ID      string
	Color   Vec3
	Layouts []string
}

// VisibleRecord is the per pixel visibility result of the opaque pass.
type VisibleRecord struct {
	Pixel       int
	Depth       float64
	InstanceID  int
	PrimitiveID int
	BaryU       float64
	BaryV       float64
	MaterialID  string
	LayoutID    string
	Generation  int
}

// VisibleConfig bounds the target, the pending table and the resolve work.
type VisibleConfig struct {
	Width        int
	Height       int
	BucketBudget int
	MaxPending   int
	MaxMaterials int
}

// ResolveReport summarises one resolve pass.
type ResolveReport struct {
	Resolved      int
	Stale         int
	BudgetSkipped int
	Placeholder   int
}

// BucketInfo reports the state of one material and layout bucket.
type BucketInfo struct {
	MaterialID string
	LayoutID   string
	Pending    int
	Resolved   int
	Limit      int
}

// BufferStats summarises the visible records and the resolve counters.
type BufferStats struct {
	Records    int
	Materials  int
	Pending    int
	Resolved   int
	Stale      int
	Generation int
	Layouts    int
}

// VisibleBufferMaterial owns the visible records, the pending table, the
// material buckets and the visibility generation.
type VisibleBufferMaterial struct {
	cfg VisibleConfig
}

// NewVisibleBufferMaterial builds an empty buffer with the given limits.
func NewVisibleBufferMaterial(cfg VisibleConfig) *VisibleBufferMaterial {
	return &VisibleBufferMaterial{cfg: cfg}
}

// Config returns the limits the buffer was built with.
func (v *VisibleBufferMaterial) Config() VisibleConfig {
	return v.cfg
}

// RegisterMaterial validates and stores one material and its layouts.
func (v *VisibleBufferMaterial) RegisterMaterial(m Material) error {
	return errNotImplemented
}

// MaterialCount returns the number of registered materials.
func (v *VisibleBufferMaterial) MaterialCount() int {
	return 0
}

// BeginFrame clears the pending table, the colors and the bucket counters.
func (v *VisibleBufferMaterial) BeginFrame() error {
	return errNotImplemented
}

// SubmitRecord keeps the winning visible record of one pixel.
func (v *VisibleBufferMaterial) SubmitRecord(r VisibleRecord) error {
	return errNotImplemented
}

// Record returns the winning visible record of one pixel.
func (v *VisibleBufferMaterial) Record(pixel int) (VisibleRecord, bool, error) {
	return VisibleRecord{}, false, errNotImplemented
}

// Pending lists the unresolved pixels in ascending order.
func (v *VisibleBufferMaterial) Pending() []int {
	return nil
}

// Resolve shades the pending pixels honouring the per bucket budget and the
// visibility generation.
func (v *VisibleBufferMaterial) Resolve() (ResolveReport, error) {
	return ResolveReport{}, errNotImplemented
}

// BumpVisibility raises the visibility generation and returns the new value.
func (v *VisibleBufferMaterial) BumpVisibility() int {
	return 0
}

// Generation returns the current visibility generation.
func (v *VisibleBufferMaterial) Generation() int {
	return 0
}

// Color returns the resolved color of one pixel.
func (v *VisibleBufferMaterial) Color(pixel int) (Vec3, bool, error) {
	return Vec3{}, false, errNotImplemented
}

// Bucket reports one material and layout bucket.
func (v *VisibleBufferMaterial) Bucket(materialID, layoutID string) (BucketInfo, error) {
	return BucketInfo{}, errNotImplemented
}

// PackRecord packs depth, instance, primitive and barycentrics into one word.
func (v *VisibleBufferMaterial) PackRecord(r VisibleRecord) (uint64, error) {
	return 0, errNotImplemented
}

// UnpackRecord unpacks one word into the four packed fields.
func (v *VisibleBufferMaterial) UnpackRecord(word uint64) (VisibleRecord, error) {
	return VisibleRecord{}, errNotImplemented
}

// Snapshot exports materials, records, colors, buckets and generation.
func (v *VisibleBufferMaterial) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole buffer state from a snapshot.
func (v *VisibleBufferMaterial) Restore(data []byte) error {
	return errNotImplemented
}

// Stats reports records, materials, pending pixels and resolve counters.
func (v *VisibleBufferMaterial) Stats() BufferStats {
	return BufferStats{}
}
