package task

import "errors"

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering cameras and instances and while
// publishing the stereo command table.
var (
	ErrBadEye            = errors.New("eye index must be zero or one")
	ErrBadMatrix         = errors.New("invalid view projection matrix")
	ErrCameraMissing     = errors.New("camera missing for an eye")
	ErrInvalidInstance   = errors.New("invalid instance")
	ErrDuplicateInstance = errors.New("instance already registered")
	ErrInstanceLimit     = errors.New("instance table is full")
	ErrInstanceNotFound  = errors.New("instance not found")
	ErrBadMask           = errors.New("view mask outside the two view bits")
	ErrBadSlice          = errors.New("empty eye slice target")
	ErrNoCommands        = errors.New("no published command table")
	ErrStaleMasks        = errors.New("view masks do not match the cameras")
	ErrBadSnapshot       = errors.New("malformed stereo snapshot")
)

// Vec3 is a point in world space.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// Mat4 is a row major four by four matrix applied as M times a column
// vector (x, y, z, 1).
type Mat4 struct {
	M [16]float64
}

// Instance is one instanced draw candidate with its declared view mask.
type Instance struct {
	ID         string
	Center     Vec3
	Radius     float64
	ViewMask   uint8
	IndexCount int
}

// DrawItem is one entry of the published command table.
type DrawItem struct {
	InstanceID string
	ViewMask   uint8
	IndexCount int
}

// FrameReport summarises one command table build.
type FrameReport struct {
	Instances    int
	Culled       int
	Dropped      int
	LeftCount    int
	RightCount   int
	LeftIndices  int
	RightIndices int
	InvalidEyes  []int
	Generation   int
}

// StereoConfig bounds the instance table and the per eye index budget.
type StereoConfig struct {
	MaxInstances  int
	MaxEyeIndices int
}

// StereoStats summarises instances and published command tables.
type StereoStats struct {
	Instances  int
	Commands   int
	Builds     int
	Culled     int
	Dropped    int
	Generation int
}

// StereoViewMask owns the two cameras, the per instance view masks, the eye
// slice bindings and the published command table.
type StereoViewMask struct {
	cfg StereoConfig
}

// NewStereoViewMask builds an empty stereo view model with the given limits.
func NewStereoViewMask(cfg StereoConfig) *StereoViewMask {
	return &StereoViewMask{cfg: cfg}
}

// Config returns the limits the model was built with.
func (s *StereoViewMask) Config() StereoConfig {
	return s.cfg
}

// SetCamera stores the view projection matrix of one eye.
func (s *StereoViewMask) SetCamera(eye int, viewProj Mat4) error {
	return errNotImplemented
}

// CameraGeneration returns the generation of the camera pair.
func (s *StereoViewMask) CameraGeneration() int {
	return 0
}

// AddInstance validates and registers one instance.
func (s *StereoViewMask) AddInstance(inst Instance) error {
	return errNotImplemented
}

// InstanceCount returns the number of registered instances.
func (s *StereoViewMask) InstanceCount() int {
	return 0
}

// BindSlice binds the output target slice of one eye.
func (s *StereoViewMask) BindSlice(eye int, target string) error {
	return errNotImplemented
}

// ClearSlice removes the output target binding of one eye.
func (s *StereoViewMask) ClearSlice(eye int) error {
	return errNotImplemented
}

// SliceTarget returns the bound target of one eye.
func (s *StereoViewMask) SliceTarget(eye int) (string, error) {
	return "", errNotImplemented
}

// CullSphere returns the raw visibility bits of one instance for the two
// cameras.
func (s *StereoViewMask) CullSphere(instanceID string) (uint8, error) {
	return 0, errNotImplemented
}

// BuildCommands culls every instance, seals the masks and publishes the
// command table.
func (s *StereoViewMask) BuildCommands() (FrameReport, error) {
	return FrameReport{}, errNotImplemented
}

// Commands returns the published command table ordered by instance id.
func (s *StereoViewMask) Commands() ([]DrawItem, error) {
	return nil, errNotImplemented
}

// EyeIndices returns the published index count of one eye.
func (s *StereoViewMask) EyeIndices(eye int) (int, error) {
	return 0, errNotImplemented
}

// EyeValid reports whether one eye produced a usable output this frame.
func (s *StereoViewMask) EyeValid(eye int) bool {
	return false
}

// EyeMask returns the published view mask of one instance.
func (s *StereoViewMask) EyeMask(instanceID string) (uint8, error) {
	return 0, errNotImplemented
}

// Snapshot exports cameras, instances, slice bindings and the command table.
func (s *StereoViewMask) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole stereo state from a snapshot.
func (s *StereoViewMask) Restore(data []byte) error {
	return errNotImplemented
}

// Stats reports instances, command tables and culling counters.
func (s *StereoViewMask) Stats() StereoStats {
	return StereoStats{}
}
