package task

import "errors"

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering triangles, building the hierarchy and
// refitting dirty leaves.
var (
	ErrInvalidTriangle      = errors.New("invalid triangle")
	ErrDuplicateTriangle    = errors.New("triangle already registered")
	ErrSceneFull            = errors.New("triangle registration is full")
	ErrEmptyScene           = errors.New("scene has no triangle")
	ErrTriangleNotFound     = errors.New("triangle not found")
	ErrDepthLimit           = errors.New("hierarchy depth limit reached")
	ErrBudgetExceeded       = errors.New("refit budget exceeded")
	ErrStructureUnavailable = errors.New("acceleration structure unavailable")
	ErrStaleStructure       = errors.New("acceleration structure is stale")
	ErrNoDirtyWork          = errors.New("no dirty leaf to refit")
	ErrNotBuilt             = errors.New("accelerator not built")
	ErrNodeNotFound         = errors.New("node not found")
	ErrBadSnapshot          = errors.New("malformed accelerator snapshot")
)

// Vec3 is a point or direction in scene space.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// AABB is an axis aligned bounding box.
type AABB struct {
	Min Vec3
	Max Vec3
}

// Triangle is one registered primitive.
type Triangle struct {
	ID string
	V0 Vec3
	V1 Vec3
	V2 Vec3
}

// RefitConfig bounds the hierarchy shape and the per frame refit work.
type RefitConfig struct {
	MaxLeafSize     int
	BinCount        int
	MaxDepth        int
	MaxTriangles    int
	RefitNodeBudget int
	RebinPrimBudget int
}

// Node is one entry of the node table. Index is the position in the table.
type Node struct {
	Index    int
	Parent   int
	Depth    int
	Bounds   AABB
	IsLeaf   bool
	FirstTri int
	TriCount int
}

// Hit reports one ray triangle intersection distance.
type Hit struct {
	TriangleID string
	T          float64
}

// RefitResult reports one committed build or refit.
type RefitResult struct {
	Generation int
	Nodes      int
	Rebinned   int
}

// SceneStats summarises the registered scene and the published structure.
type SceneStats struct {
	Triangles   int
	Nodes       int
	Leaves      int
	DirtyLeaves int
	Generation  int
	Available   bool
	Rejected    int
}

// RtxAccelRefit owns the registered triangles, the binned node table, the
// per leaf triangle table, the dirty leaf set and the published generation.
type RtxAccelRefit struct {
	cfg RefitConfig
}

// NewRtxAccelRefit builds an empty accelerator with the given limits.
func NewRtxAccelRefit(cfg RefitConfig) *RtxAccelRefit {
	return &RtxAccelRefit{cfg: cfg}
}

// Config returns the limits the accelerator was built with.
func (a *RtxAccelRefit) Config() RefitConfig {
	return a.cfg
}

// AddTriangle validates and registers one triangle.
func (a *RtxAccelRefit) AddTriangle(t Triangle) error {
	return errNotImplemented
}

// RejectedCount reports how many registrations were rejected.
func (a *RtxAccelRefit) RejectedCount() int {
	return 0
}

// Build bins every registered triangle and publishes a new generation.
func (a *RtxAccelRefit) Build() (RefitResult, error) {
	return RefitResult{}, errNotImplemented
}

// MoveTriangle replaces the vertices of one registered triangle and marks its
// leaf dirty.
func (a *RtxAccelRefit) MoveTriangle(id string, v0, v1, v2 Vec3) error {
	return errNotImplemented
}

// Refit recomputes dirty leaves and their ancestors and publishes a new
// generation.
func (a *RtxAccelRefit) Refit() (RefitResult, error) {
	return RefitResult{}, errNotImplemented
}

// Nodes returns a copy of the published node table in pre-order.
func (a *RtxAccelRefit) Nodes() []Node {
	return nil
}

// NodeCount returns the number of published nodes.
func (a *RtxAccelRefit) NodeCount() int {
	return 0
}

// Children returns the left and right child indices of an internal node.
func (a *RtxAccelRefit) Children(index int) (int, int, error) {
	return 0, 0, errNotImplemented
}

// LeafTriangles lists the triangle identifiers of one leaf in ascending
// order.
func (a *RtxAccelRefit) LeafTriangles(nodeIndex int) ([]string, error) {
	return nil, errNotImplemented
}

// IntersectAll returns every ray hit ordered by distance and then by
// triangle id.
func (a *RtxAccelRefit) IntersectAll(origin, direction Vec3) ([]Hit, error) {
	return nil, errNotImplemented
}

// IntersectLinearAll returns every ray hit by testing all triangles, using
// the same ordering as IntersectAll.
func (a *RtxAccelRefit) IntersectLinearAll(origin, direction Vec3) []Hit {
	return nil
}

// Generation returns the published structure generation.
func (a *RtxAccelRefit) Generation() int {
	return 0
}

// Available reports whether queries may be served.
func (a *RtxAccelRefit) Available() bool {
	return false
}

// Snapshot exports triangles, node table, leaf table, dirty leaves and
// generation.
func (a *RtxAccelRefit) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole accelerator state from a snapshot.
func (a *RtxAccelRefit) Restore(data []byte) error {
	return errNotImplemented
}

// Stats reports the registered scene and the published structure.
func (a *RtxAccelRefit) Stats() SceneStats {
	return SceneStats{}
}
