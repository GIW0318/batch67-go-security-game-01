package task

import (
	"encoding/binary"
	"errors"
	"math"
	"sort"
	"sync"
	"time"
)

// Rejection classes reported by the cluster light culling gate. The
// implementation returns these sentinels so callers can distinguish a policy
// rejection from a malformed frame or a stale generation.
var (
	ErrInvalidConfig        = errors.New("invalid cluster light culling configuration")
	ErrInvalidCamera        = errors.New("invalid camera")
	ErrCameraEpoch          = errors.New("camera epoch must increase strictly")
	ErrNoCamera             = errors.New("camera is not set")
	ErrInvalidLight         = errors.New("invalid light")
	ErrLightGeneration      = errors.New("light generation mismatch")
	ErrLightLimit           = errors.New("light registry limit exceeded")
	ErrLightNotFound        = errors.New("light not found")
	ErrFrameOrder           = errors.New("frame id must increase strictly")
	ErrNoFrameOpen          = errors.New("no frame is open")
	ErrFrameMismatch        = errors.New("index page belongs to another frame")
	ErrFrameCommitted       = errors.New("frame already committed")
	ErrInvalidClusterCoord  = errors.New("cluster coordinate out of range")
	ErrClusterOrder         = errors.New("cluster index is not in canonical order")
	ErrPageIncomplete       = errors.New("cluster index page is incomplete")
	ErrClusterOverflow      = errors.New("cluster light index limit exceeded")
	ErrIndexOutOfRange      = errors.New("light index is not registered in this frame")
	ErrDuplicateLightIndex  = errors.New("duplicate light index in cluster")
	ErrIndexOrder           = errors.New("light indices are not strictly ascending")
	ErrStaleLightGeneration = errors.New("light generation is stale")
	ErrStaleCamera          = errors.New("camera epoch is stale")
	ErrFalsePositive        = errors.New("light does not intersect the cluster")
	ErrMissedLight          = errors.New("intersecting light is missing from the cluster")
	ErrNoCommittedPage      = errors.New("no committed cluster index page")
	ErrSnapshotMalformed    = errors.New("snapshot payload is malformed")
	ErrSnapshotChecksum     = errors.New("snapshot checksum mismatch")
	ErrSnapshotStale        = errors.New("snapshot generation is stale")
	ErrConfigMismatch       = errors.New("snapshot configuration fingerprint mismatch")
)

const (
	// DepthSliceCount is the fixed number of depth slices in one screen
	// cluster column.
	DepthSliceCount = 16
	// MaxLightsPerCluster is the hard ceiling for light indices stored in one
	// screen tile and depth slice.
	MaxLightsPerCluster = 256
	// MaxLightCount is the hard ceiling for lights registered in one gate.
	MaxLightCount = 65536
	// MaxTilesPerAxis is the hard ceiling for screen tiles along one axis.
	MaxTilesPerAxis = 512
	// MaxClusterCount is the hard ceiling for the total number of screen
	// tiles times depth slices.
	MaxClusterCount = 1 << 20
	// ClusterP99Budget is the per-frame build-and-commit latency budget used
	// by the concurrency and sustained-load checks.
	ClusterP99Budget time.Duration = 5 * time.Millisecond
)

// Vec3 is a finite three-component vector in view space.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// AABB is an axis-aligned bounding box in view space. Both corners are
// inclusive and Min must not exceed Max on any axis.
type AABB struct {
	Min Vec3
	Max Vec3
}

// Camera is one immutable camera epoch. The view basis, vertical field of
// view, aspect ratio, near plane and far plane define the screen cluster
// grid. A camera change must carry a strictly larger Epoch.
type Camera struct {
	Epoch       uint64
	Position    Vec3
	Forward     Vec3
	Up          Vec3
	FOVYRadians float64
	AspectRatio float64
	NearPlane   float64
	FarPlane    float64
}

// Light is one spherical light with a per-light generation. Updating a light
// requires the next generation; a stale generation must be rejected.
type Light struct {
	ID         uint32
	Center     Vec3
	Radius     float64
	Generation uint64
	Enabled    bool
}

// GateConfig bounds one cluster light culling gate. Zero-valued optional
// fields are replaced with documented defaults during construction; values
// above the hard ceilings are rejected instead of clamped.
type GateConfig struct {
	TilesX          int
	TilesY          int
	DepthSlices     int
	PerClusterLimit int
	MaxLights       int
}

// ClusterCoord addresses one screen tile and one depth slice.
type ClusterCoord struct {
	TileX int
	TileY int
	Slice int
}

// LightIndexEntry is one generation-stamped light index stored in a cluster.
type LightIndexEntry struct {
	ID         uint32
	Generation uint64
}

// ClusterIndex is the ordered light index list of one cluster.
type ClusterIndex struct {
	Coord   ClusterCoord
	Entries []LightIndexEntry
}

// ClusterIndexPage is one frame's complete cluster index page. Clusters are
// stored in canonical order: slice, then tile row, then tile column.
type ClusterIndexPage struct {
	FrameID     uint64
	CameraEpoch uint64
	LightEpoch  uint64
	Clusters    []ClusterIndex
}

// ValidationIssue is one rejected cluster index detail.
type ValidationIssue struct {
	Coord   ClusterCoord
	LightID uint32
	Index   int
	Kind    error
}

// ValidationReport summarizes one full page validation pass.
type ValidationReport struct {
	Valid            bool
	ClustersChecked  int
	EntriesChecked   int
	OverflowClusters int
	Issues           []ValidationIssue
}

// GateStats reports frame, build, rejection, light and snapshot counters.
type GateStats struct {
	FramesBegun           int
	FramesAbandoned       int
	FramesCommitted       int
	Builds                int
	BuildsRejected        int
	Commits               int
	CommitsRejected       int
	OverflowRejected      int
	OutOfRangeRejected    int
	FalsePositiveRejected int
	MissedRejected        int
	OrderRejected         int
	StaleRejected         int
	FrameRejected         int
	SnapshotSaves         int
	SnapshotRestores      int
	SnapshotFailures      int
	SnapshotGeneration    uint64
	LastFrameID           uint64
	LastCameraEpoch       uint64
	LastLightEpoch        uint64
	LightCount            int
}

// viewBasis is the orthonormal camera basis in which cluster AABBs and light
// centers are compared. View X follows the screen-right axis, Y the
// screen-up axis and Z the forward depth axis.
type viewBasis struct {
	right    Vec3
	up       Vec3
	fwd      Vec3
	tanHalfY float64
	aspect   float64
}

// clusterLayout is the immutable canonical cluster grid derived from one
// camera epoch and the gate configuration. coords[i] and bounds[i] describe
// the same canonical cluster slot.
type clusterLayout struct {
	tilesX int
	tilesY int
	slices int
	coords []ClusterCoord
	bounds []AABB
}

// viewLight is a light transformed once into the frame camera's view space so
// the per-cluster intersection hot path never repeats the projection.
type viewLight struct {
	id         uint32
	generation uint64
	enabled    bool
	center     Vec3
	radius     float64
}

// frameSnapshot is the immutable truth snapshot captured when a frame opens.
// Build and Validate must both derive intersection truth from this exact
// camera basis, layout and light generation set. The truth cache memoizes the
// pure sphere/AABB membership per canonical cluster for the frame lifetime.
type frameSnapshot struct {
	id         uint64
	camEpoch   uint64
	lightEpoch uint64
	camera     Camera
	basis      viewBasis
	layout     *clusterLayout
	lights     []Light
	viewLights []viewLight
	byID       map[uint32]Light
	truth      [][]uint32
}

// ClusterLightCullingGate owns the light registry, camera epochs, open frame,
// committed cluster index page and snapshot generation for one render gate.
type ClusterLightCullingGate struct {
	cfg GateConfig
	mu  sync.Mutex

	camera    Camera
	hasCamera bool
	camEpoch  uint64
	layout    *clusterLayout

	lights     map[uint32]Light
	tombstones map[uint32]uint64

	lightEpoch  uint64
	lastFrameID uint64

	open      *frameSnapshot
	committed *ClusterIndexPage

	snapGen uint64
	stats   GateStats
}

func finiteFloat(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func finiteVec(value Vec3) bool {
	return finiteFloat(value.X) && finiteFloat(value.Y) && finiteFloat(value.Z)
}

func vecDot(a, b Vec3) float64 {
	return a.X*b.X + a.Y*b.Y + a.Z*b.Z
}

func vecCross(a, b Vec3) Vec3 {
	return Vec3{
		X: a.Y*b.Z - a.Z*b.Y,
		Y: a.Z*b.X - a.X*b.Z,
		Z: a.X*b.Y - a.Y*b.X,
	}
}

func vecLength(a Vec3) float64 {
	return math.Sqrt(vecDot(a, a))
}

func vecNormalize(a Vec3) Vec3 {
	length := vecLength(a)
	if length == 0 || math.IsNaN(length) || math.IsInf(length, 0) {
		return Vec3{}
	}
	return Vec3{X: a.X / length, Y: a.Y / length, Z: a.Z / length}
}

func normalizeConfig(cfg GateConfig) (GateConfig, error) {
	normalized := cfg
	if normalized.TilesX == 0 {
		normalized.TilesX = 16
	}
	if normalized.TilesY == 0 {
		normalized.TilesY = 16
	}
	if normalized.DepthSlices == 0 {
		normalized.DepthSlices = DepthSliceCount
	}
	if normalized.PerClusterLimit == 0 {
		normalized.PerClusterLimit = MaxLightsPerCluster
	}
	if normalized.MaxLights == 0 {
		normalized.MaxLights = MaxLightCount
	}

	if normalized.TilesX < 1 || normalized.TilesX > MaxTilesPerAxis {
		return GateConfig{}, ErrInvalidConfig
	}
	if normalized.TilesY < 1 || normalized.TilesY > MaxTilesPerAxis {
		return GateConfig{}, ErrInvalidConfig
	}
	// The depth grid is fixed at sixteen slices; a smaller or larger value
	// changes the slice truth and is rejected rather than accepted.
	if normalized.DepthSlices != DepthSliceCount {
		return GateConfig{}, ErrInvalidConfig
	}
	if normalized.PerClusterLimit < 1 || normalized.PerClusterLimit > MaxLightsPerCluster {
		return GateConfig{}, ErrInvalidConfig
	}
	if normalized.MaxLights < 1 || normalized.MaxLights > MaxLightCount {
		return GateConfig{}, ErrInvalidConfig
	}
	if int64(normalized.TilesX)*int64(normalized.TilesY)*int64(normalized.DepthSlices) > MaxClusterCount {
		return GateConfig{}, ErrInvalidConfig
	}
	return normalized, nil
}

// NewClusterLightCullingGate validates cfg, applies defaults and builds an
// empty gate.
func NewClusterLightCullingGate(cfg GateConfig) (*ClusterLightCullingGate, error) {
	normalized, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &ClusterLightCullingGate{
		cfg:        normalized,
		lights:     make(map[uint32]Light),
		tombstones: make(map[uint32]uint64),
	}, nil
}

// Config returns the normalized gate configuration.
func (g *ClusterLightCullingGate) Config() GateConfig {
	return g.cfg
}

func validateCamera(cam Camera) error {
	if cam.Epoch == 0 {
		return ErrInvalidCamera
	}
	if !finiteVec(cam.Position) || !finiteVec(cam.Forward) || !finiteVec(cam.Up) {
		return ErrInvalidCamera
	}
	if !finiteFloat(cam.FOVYRadians) || cam.FOVYRadians <= 0 || cam.FOVYRadians >= math.Pi {
		return ErrInvalidCamera
	}
	if !finiteFloat(cam.AspectRatio) || cam.AspectRatio <= 0 {
		return ErrInvalidCamera
	}
	if !finiteFloat(cam.NearPlane) || cam.NearPlane <= 0 {
		return ErrInvalidCamera
	}
	if !finiteFloat(cam.FarPlane) || cam.FarPlane <= cam.NearPlane {
		return ErrInvalidCamera
	}
	forward := vecNormalize(cam.Forward)
	right := vecCross(cam.Up, forward)
	if vecLength(right) < 1e-12 {
		return ErrInvalidCamera
	}
	return nil
}

func buildViewBasis(cam Camera) viewBasis {
	forward := vecNormalize(cam.Forward)
	right := vecNormalize(vecCross(cam.Up, forward))
	up := vecNormalize(vecCross(forward, right))
	return viewBasis{
		right:    right,
		up:       up,
		fwd:      forward,
		tanHalfY: math.Tan(cam.FOVYRadians / 2),
		aspect:   cam.AspectRatio,
	}
}

// frustumCellAABB returns the inclusive view-space AABB enclosing the eight
// corners of one screen-tile/depth-slice frustum cell.
func frustumCellAABB(basis viewBasis, depth0, depth1, ndcX0, ndcX1, ndcY0, ndcY1 float64) AABB {
	minX, minY, minZ := math.Inf(1), math.Inf(1), math.Inf(1)
	maxX, maxY, maxZ := math.Inf(-1), math.Inf(-1), math.Inf(-1)
	for _, depth := range [2]float64{depth0, depth1} {
		for _, ndcX := range [2]float64{ndcX0, ndcX1} {
			for _, ndcY := range [2]float64{ndcY0, ndcY1} {
				x := ndcX * depth * basis.tanHalfY * basis.aspect
				y := ndcY * depth * basis.tanHalfY
				z := depth
				minX = math.Min(minX, x)
				minY = math.Min(minY, y)
				minZ = math.Min(minZ, z)
				maxX = math.Max(maxX, x)
				maxY = math.Max(maxY, y)
				maxZ = math.Max(maxZ, z)
			}
		}
	}
	return AABB{
		Min: Vec3{X: minX, Y: minY, Z: minZ},
		Max: Vec3{X: maxX, Y: maxY, Z: maxZ},
	}
}

func buildLayout(cfg GateConfig, cam Camera, basis viewBasis) *clusterLayout {
	total := cfg.TilesX * cfg.TilesY * cfg.DepthSlices
	layout := &clusterLayout{
		tilesX: cfg.TilesX,
		tilesY: cfg.TilesY,
		slices: cfg.DepthSlices,
		coords: make([]ClusterCoord, 0, total),
		bounds: make([]AABB, 0, total),
	}
	span := cam.FarPlane - cam.NearPlane
	for slice := 0; slice < cfg.DepthSlices; slice++ {
		depth0 := cam.NearPlane + span*float64(slice)/float64(cfg.DepthSlices)
		depth1 := cam.NearPlane + span*float64(slice+1)/float64(cfg.DepthSlices)
		for tileY := 0; tileY < cfg.TilesY; tileY++ {
			ndcY0 := -1 + 2*float64(tileY)/float64(cfg.TilesY)
			ndcY1 := -1 + 2*float64(tileY+1)/float64(cfg.TilesY)
			for tileX := 0; tileX < cfg.TilesX; tileX++ {
				ndcX0 := -1 + 2*float64(tileX)/float64(cfg.TilesX)
				ndcX1 := -1 + 2*float64(tileX+1)/float64(cfg.TilesX)
				layout.coords = append(layout.coords, ClusterCoord{TileX: tileX, TileY: tileY, Slice: slice})
				layout.bounds = append(layout.bounds, frustumCellAABB(basis, depth0, depth1, ndcX0, ndcX1, ndcY0, ndcY1))
			}
		}
	}
	return layout
}

func worldToView(center Vec3, cam Camera, basis viewBasis) Vec3 {
	delta := Vec3{
		X: center.X - cam.Position.X,
		Y: center.Y - cam.Position.Y,
		Z: center.Z - cam.Position.Z,
	}
	return Vec3{
		X: vecDot(delta, basis.right),
		Y: vecDot(delta, basis.up),
		Z: vecDot(delta, basis.fwd),
	}
}

// sphereIntersectsAABB is the exact inclusive sphere/AABB overlap test used
// by both Build and ValidatePage so their intersection truth can never diverge.
func sphereIntersectsAABB(center Vec3, radius float64, box AABB) bool {
	if !finiteFloat(radius) || radius < 0 {
		return false
	}
	var dx, dy, dz float64
	if center.X < box.Min.X {
		dx = center.X - box.Min.X
	} else if center.X > box.Max.X {
		dx = center.X - box.Max.X
	}
	if center.Y < box.Min.Y {
		dy = center.Y - box.Min.Y
	} else if center.Y > box.Max.Y {
		dy = center.Y - box.Max.Y
	}
	if center.Z < box.Min.Z {
		dz = center.Z - box.Min.Z
	} else if center.Z > box.Max.Z {
		dz = center.Z - box.Max.Z
	}
	distanceSquared := dx*dx + dy*dy + dz*dz
	return distanceSquared <= radius*radius
}

func clusterIndex(cfg GateConfig, coord ClusterCoord) int {
	return (coord.Slice*cfg.TilesY+coord.TileY)*cfg.TilesX + coord.TileX
}

func coordInRange(cfg GateConfig, coord ClusterCoord) bool {
	return coord.TileX >= 0 && coord.TileX < cfg.TilesX &&
		coord.TileY >= 0 && coord.TileY < cfg.TilesY &&
		coord.Slice >= 0 && coord.Slice < cfg.DepthSlices
}

// SetCamera installs the next camera epoch. The epoch must increase strictly;
// installing the identical camera and epoch again is idempotent.
func (g *ClusterLightCullingGate) SetCamera(camera Camera) error {
	if err := validateCamera(camera); err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.hasCamera {
		if camera.Epoch < g.camEpoch {
			return ErrCameraEpoch
		}
		if camera.Epoch == g.camEpoch {
			if camera != g.camera {
				return ErrCameraEpoch
			}
			return nil
		}
	}
	g.camera = camera
	g.camEpoch = camera.Epoch
	g.hasCamera = true
	g.layout = buildLayout(g.cfg, camera, buildViewBasis(camera))
	return nil
}

// Camera returns the current camera.
func (g *ClusterLightCullingGate) Camera() Camera {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.camera
}

// CameraEpoch returns the current camera epoch.
func (g *ClusterLightCullingGate) CameraEpoch() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.camEpoch
}

func validateLight(light Light) error {
	if light.ID == 0 {
		return ErrInvalidLight
	}
	if light.Generation == 0 {
		return ErrInvalidLight
	}
	if !finiteFloat(light.Radius) || light.Radius <= 0 {
		return ErrInvalidLight
	}
	if !finiteVec(light.Center) {
		return ErrInvalidLight
	}
	return nil
}

// UpsertLight adds a light with generation one or updates an existing light
// with exactly the next generation.
func (g *ClusterLightCullingGate) UpsertLight(light Light) error {
	if err := validateLight(light); err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if existing, ok := g.lights[light.ID]; ok {
		if light.Generation != existing.Generation+1 {
			return ErrLightGeneration
		}
		g.lights[light.ID] = light
		g.lightEpoch++
		return nil
	}
	if tombstoneGeneration, ok := g.tombstones[light.ID]; ok {
		if light.Generation <= tombstoneGeneration {
			return ErrLightGeneration
		}
		delete(g.tombstones, light.ID)
		g.lights[light.ID] = light
		g.lightEpoch++
		return nil
	}
	if light.Generation != 1 {
		return ErrLightGeneration
	}
	if len(g.lights) >= g.cfg.MaxLights {
		return ErrLightLimit
	}
	g.lights[light.ID] = light
	g.lightEpoch++
	return nil
}

// RemoveLight removes one light when its generation is current. The removed
// generation is retained as a tombstone so a stale generation cannot return.
func (g *ClusterLightCullingGate) RemoveLight(id uint32, generation uint64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	light, ok := g.lights[id]
	if !ok {
		return ErrLightNotFound
	}
	if light.Generation != generation {
		return ErrLightGeneration
	}
	delete(g.lights, id)
	g.tombstones[id] = light.Generation
	g.lightEpoch++
	return nil
}

// Light returns a registered light without its behavior being rebuilt.
func (g *ClusterLightCullingGate) Light(id uint32) (Light, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	light, ok := g.lights[id]
	return light, ok
}

// LightCount returns the number of registered lights, including disabled
// lights. Removed lights are retained only as tombstones and are not counted.
func (g *ClusterLightCullingGate) LightCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.lights)
}

// LightEpoch returns the global light registry epoch.
func (g *ClusterLightCullingGate) LightEpoch() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.lightEpoch
}

func newFrameSnapshot(frameID, camEpoch, lightEpoch uint64, camera Camera, layout *clusterLayout, lights map[uint32]Light) *frameSnapshot {
	snapshot := &frameSnapshot{
		id:         frameID,
		camEpoch:   camEpoch,
		lightEpoch: lightEpoch,
		camera:     camera,
		basis:      buildViewBasis(camera),
		layout:     layout,
		byID:       make(map[uint32]Light, len(lights)),
	}
	ids := make([]uint32, 0, len(lights))
	for id, light := range lights {
		snapshot.byID[id] = light
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	snapshot.lights = make([]Light, 0, len(ids))
	snapshot.viewLights = make([]viewLight, 0, len(ids))
	for _, id := range ids {
		light := lights[id]
		snapshot.lights = append(snapshot.lights, light)
		snapshot.viewLights = append(snapshot.viewLights, viewLight{
			id:         light.ID,
			generation: light.Generation,
			enabled:    light.Enabled,
			center:     worldToView(light.Center, camera, snapshot.basis),
			radius:     light.Radius,
		})
	}
	snapshot.truth = make([][]uint32, len(layout.coords))
	return snapshot
}

// BeginFrame opens frameID after capturing the current camera and light
// epochs. Frame ids must increase strictly.
func (g *ClusterLightCullingGate) BeginFrame(frameID uint64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.hasCamera || g.layout == nil {
		return ErrNoCamera
	}
	if frameID <= g.lastFrameID {
		return ErrFrameOrder
	}
	if g.open != nil {
		g.stats.FramesAbandoned++
	}
	g.open = newFrameSnapshot(frameID, g.camEpoch, g.lightEpoch, g.camera, g.layout, g.lights)
	g.lastFrameID = frameID
	g.stats.FramesBegun++
	return nil
}

// CurrentFrame returns the open frame id, if any.
func (g *ClusterLightCullingGate) CurrentFrame() (uint64, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.open == nil {
		return 0, false
	}
	return g.open.id, true
}

func (g *ClusterLightCullingGate) freshnessLocked(frame *frameSnapshot) error {
	if g.camEpoch != frame.camEpoch {
		return ErrStaleCamera
	}
	if g.lightEpoch != frame.lightEpoch {
		return ErrStaleLightGeneration
	}
	return nil
}

// buildCanonicalPage computes the canonical ordered page from one immutable
// frame truth snapshot. It returns ErrClusterOverflow without a page when any
// cluster would hold more than the hard per-cluster ceiling.
func buildCanonicalPage(frame *frameSnapshot, perClusterLimit int) (ClusterIndexPage, error) {
	page := ClusterIndexPage{
		FrameID:     frame.id,
		CameraEpoch: frame.camEpoch,
		LightEpoch:  frame.lightEpoch,
		Clusters:    make([]ClusterIndex, frame.layout.total()),
	}
	for index := 0; index < frame.layout.total(); index++ {
		coord := frame.layout.coords[index]
		box := frame.layout.bounds[index]
		var entries []LightIndexEntry
		for _, light := range frame.viewLights {
			if !light.enabled {
				continue
			}
			if sphereIntersectsAABB(light.center, light.radius, box) {
				entries = append(entries, LightIndexEntry{ID: light.id, Generation: light.generation})
			}
		}
		if len(entries) > perClusterLimit {
			return ClusterIndexPage{}, ErrClusterOverflow
		}
		page.Clusters[index] = ClusterIndex{Coord: coord, Entries: entries}
	}
	return page, nil
}

func (l *clusterLayout) total() int {
	return len(l.coords)
}

func clonePageDeep(page ClusterIndexPage) ClusterIndexPage {
	cloned := page
	cloned.Clusters = make([]ClusterIndex, len(page.Clusters))
	for index, cluster := range page.Clusters {
		cloned.Clusters[index] = ClusterIndex{
			Coord:   cluster.Coord,
			Entries: append([]LightIndexEntry(nil), cluster.Entries...),
		}
	}
	return cloned
}

// validatePageLocked runs the complete admission truth pipeline against the
// open frame snapshot. It is pure with respect to committed state; callers own
// counter accounting and publication.
func (g *ClusterLightCullingGate) validatePageLocked(page ClusterIndexPage, frame *frameSnapshot) (ValidationReport, error) {
	report := ValidationReport{}

	if page.FrameID != frame.id {
		return report, ErrFrameMismatch
	}
	if page.CameraEpoch != frame.camEpoch {
		return report, ErrStaleCamera
	}
	if page.LightEpoch != frame.lightEpoch {
		return report, ErrStaleLightGeneration
	}
	if g.camEpoch != frame.camEpoch {
		return report, ErrStaleCamera
	}
	if g.lightEpoch != frame.lightEpoch {
		return report, ErrStaleLightGeneration
	}

	clusterCount := frame.layout.total()
	if len(page.Clusters) != clusterCount {
		return report, ErrPageIncomplete
	}

	for index := 0; index < clusterCount; index++ {
		cluster := page.Clusters[index]
		report.ClustersChecked++
		expectedCoord := frame.layout.coords[index]
		coord := cluster.Coord

		if !coordInRange(g.cfg, coord) {
			report.Issues = append(report.Issues, ValidationIssue{Coord: coord, Kind: ErrInvalidClusterCoord})
			return report, ErrInvalidClusterCoord
		}
		if coord != expectedCoord {
			report.Issues = append(report.Issues, ValidationIssue{Coord: coord, Kind: ErrClusterOrder})
			return report, ErrClusterOrder
		}

		entries := cluster.Entries
		report.EntriesChecked += len(entries)
		if len(entries) > g.cfg.PerClusterLimit {
			report.OverflowClusters++
			report.Issues = append(report.Issues, ValidationIssue{Coord: coord, Kind: ErrClusterOverflow})
			return report, ErrClusterOverflow
		}

		for entryIndex, entry := range entries {
			light, known := frame.byID[entry.ID]
			if !known {
				report.Issues = append(report.Issues, ValidationIssue{
					Coord: coord, LightID: entry.ID, Index: entryIndex, Kind: ErrIndexOutOfRange,
				})
				return report, ErrIndexOutOfRange
			}
			if entry.Generation != light.Generation {
				report.Issues = append(report.Issues, ValidationIssue{
					Coord: coord, LightID: entry.ID, Index: entryIndex, Kind: ErrStaleLightGeneration,
				})
				return report, ErrStaleLightGeneration
			}
			if entryIndex > 0 {
				previousID := entries[entryIndex-1].ID
				if entry.ID == previousID {
					report.Issues = append(report.Issues, ValidationIssue{
						Coord: coord, LightID: entry.ID, Index: entryIndex, Kind: ErrDuplicateLightIndex,
					})
					return report, ErrDuplicateLightIndex
				}
				if entry.ID < previousID {
					report.Issues = append(report.Issues, ValidationIssue{
						Coord: coord, LightID: entry.ID, Index: entryIndex, Kind: ErrIndexOrder,
					})
					return report, ErrIndexOrder
				}
			}
		}

		expectedIDs := frame.truth[index]
		if expectedIDs == nil {
			expectedIDs = computeExpectedIDs(frame, index)
			frame.truth[index] = expectedIDs
		}

		cursor := 0
		for _, expectedID := range expectedIDs {
			for cursor < len(entries) && entries[cursor].ID < expectedID {
				report.Issues = append(report.Issues, ValidationIssue{
					Coord: coord, LightID: entries[cursor].ID, Index: cursor, Kind: ErrFalsePositive,
				})
				return report, ErrFalsePositive
			}
			if cursor < len(entries) && entries[cursor].ID == expectedID {
				cursor++
				continue
			}
			report.Issues = append(report.Issues, ValidationIssue{
				Coord: coord, LightID: expectedID, Kind: ErrMissedLight,
			})
			return report, ErrMissedLight
		}
		for ; cursor < len(entries); cursor++ {
			report.Issues = append(report.Issues, ValidationIssue{
				Coord: coord, LightID: entries[cursor].ID, Index: cursor, Kind: ErrFalsePositive,
			})
			return report, ErrFalsePositive
		}
	}

	report.Valid = true
	return report, nil
}

// computeExpectedIDs returns the sorted enabled light ids that intersect one
// canonical cluster, recomputing the shared exact sphere/AABB truth when the
// frame cache has not been populated.
func computeExpectedIDs(frame *frameSnapshot, index int) []uint32 {
	box := frame.layout.bounds[index]
	expected := make([]uint32, 0)
	for _, light := range frame.viewLights {
		if !light.enabled {
			continue
		}
		if sphereIntersectsAABB(light.center, light.radius, box) {
			expected = append(expected, light.id)
		}
	}
	return expected
}

func (g *ClusterLightCullingGate) accountCommitRejectionLocked(err error) {
	g.stats.CommitsRejected++
	switch {
	case errors.Is(err, ErrIndexOutOfRange):
		g.stats.OutOfRangeRejected++
	case errors.Is(err, ErrMissedLight):
		g.stats.MissedRejected++
	case errors.Is(err, ErrFalsePositive):
		g.stats.FalsePositiveRejected++
	case errors.Is(err, ErrDuplicateLightIndex), errors.Is(err, ErrIndexOrder), errors.Is(err, ErrClusterOrder):
		g.stats.OrderRejected++
	case errors.Is(err, ErrStaleLightGeneration), errors.Is(err, ErrStaleCamera):
		g.stats.StaleRejected++
	case errors.Is(err, ErrClusterOverflow):
		g.stats.OverflowRejected++
	case errors.Is(err, ErrFrameMismatch), errors.Is(err, ErrFrameCommitted),
		errors.Is(err, ErrNoFrameOpen), errors.Is(err, ErrPageIncomplete),
		errors.Is(err, ErrInvalidClusterCoord):
		g.stats.FrameRejected++
	}
}

// Build computes the canonical cluster index page for the open frame. It
// fails with ErrClusterOverflow when any cluster would exceed the per-cluster
// light index limit.
func (g *ClusterLightCullingGate) Build() (ClusterIndexPage, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	frame := g.open
	if frame == nil {
		return ClusterIndexPage{}, ErrNoFrameOpen
	}
	if err := g.freshnessLocked(frame); err != nil {
		g.stats.BuildsRejected++
		return ClusterIndexPage{}, err
	}
	page, err := buildCanonicalPage(frame, g.cfg.PerClusterLimit)
	if err != nil {
		g.stats.BuildsRejected++
		if errors.Is(err, ErrClusterOverflow) {
			g.stats.OverflowRejected++
		}
		return ClusterIndexPage{}, err
	}
	for index := range page.Clusters {
		cachedIDs := make([]uint32, 0, len(page.Clusters[index].Entries))
		for _, entry := range page.Clusters[index].Entries {
			cachedIDs = append(cachedIDs, entry.ID)
		}
		frame.truth[index] = cachedIDs
	}
	g.stats.Builds++
	return page, nil
}

// ValidatePage checks a page against the open frame's camera, light
// generations and exact sphere-AABB intersection truth without changing any
// committed state.
func (g *ClusterLightCullingGate) ValidatePage(page ClusterIndexPage) (ValidationReport, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	frame := g.open
	if frame == nil {
		return ValidationReport{}, ErrNoFrameOpen
	}
	return g.validatePageLocked(page, frame)
}

// CommitPage validates a page in full and then atomically publishes it as the
// frame's committed page. A rejected page must not change the committed page.
func (g *ClusterLightCullingGate) CommitPage(page ClusterIndexPage) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	frame := g.open
	if frame == nil {
		g.stats.CommitsRejected++
		g.stats.FrameRejected++
		if g.committed != nil && page.FrameID == g.committed.FrameID {
			return ErrFrameCommitted
		}
		return ErrNoFrameOpen
	}

	if _, err := g.validatePageLocked(page, frame); err != nil {
		g.accountCommitRejectionLocked(err)
		return err
	}

	published := clonePageDeep(page)
	g.committed = &published
	g.open = nil
	g.stats.Commits++
	g.stats.FramesCommitted++
	return nil
}

// BuildAndCommit computes the canonical page in parallel-friendly fashion and
// linearizes the publication at the single commit point. Concurrent callers
// may compute identical truth, but exactly one page can be published.
func (g *ClusterLightCullingGate) BuildAndCommit() (ClusterIndexPage, error) {
	g.mu.Lock()
	frame := g.open
	if frame == nil {
		g.stats.CommitsRejected++
		g.stats.FrameRejected++
		if g.committed != nil {
			g.mu.Unlock()
			return ClusterIndexPage{}, ErrFrameCommitted
		}
		g.mu.Unlock()
		return ClusterIndexPage{}, ErrNoFrameOpen
	}
	if err := g.freshnessLocked(frame); err != nil {
		g.stats.BuildsRejected++
		g.mu.Unlock()
		return ClusterIndexPage{}, err
	}
	limit := g.cfg.PerClusterLimit
	g.mu.Unlock()

	page, err := buildCanonicalPage(frame, limit)
	if err != nil {
		g.mu.Lock()
		g.stats.BuildsRejected++
		if errors.Is(err, ErrClusterOverflow) {
			g.stats.OverflowRejected++
		}
		g.mu.Unlock()
		return ClusterIndexPage{}, err
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if g.open != frame {
		g.stats.CommitsRejected++
		g.stats.FrameRejected++
		if g.committed != nil && g.committed.FrameID == frame.id {
			return ClusterIndexPage{}, ErrFrameCommitted
		}
		return ClusterIndexPage{}, ErrNoFrameOpen
	}
	if err := g.freshnessLocked(frame); err != nil {
		g.accountCommitRejectionLocked(err)
		return ClusterIndexPage{}, err
	}
	if _, err := g.validatePageLocked(page, frame); err != nil {
		g.accountCommitRejectionLocked(err)
		return ClusterIndexPage{}, err
	}

	published := clonePageDeep(page)
	g.committed = &published
	g.open = nil
	g.stats.Commits++
	g.stats.FramesCommitted++
	return page, nil
}

// CommittedPage returns a deep copy of the last committed page.
func (g *ClusterLightCullingGate) CommittedPage() (ClusterIndexPage, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.committed == nil {
		return ClusterIndexPage{}, false
	}
	return clonePageDeep(*g.committed), true
}

func (g *ClusterLightCullingGate) clusterEntriesLocked(coord ClusterCoord) ([]LightIndexEntry, error) {
	if g.committed == nil {
		return nil, ErrNoCommittedPage
	}
	if !coordInRange(g.cfg, coord) {
		return nil, ErrInvalidClusterCoord
	}
	if g.committed.CameraEpoch != g.camEpoch {
		return nil, ErrStaleCamera
	}
	if g.committed.LightEpoch != g.lightEpoch {
		return nil, ErrStaleLightGeneration
	}
	index := clusterIndex(g.cfg, coord)
	if index < 0 || index >= len(g.committed.Clusters) {
		return nil, ErrInvalidClusterCoord
	}
	return append([]LightIndexEntry(nil), g.committed.Clusters[index].Entries...), nil
}

// ClusterLights returns the sorted light ids of one committed cluster.
func (g *ClusterLightCullingGate) ClusterLights(coord ClusterCoord) ([]uint32, error) {
	entries, err := g.ClusterEntries(coord)
	if err != nil {
		return nil, err
	}
	ids := make([]uint32, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.ID)
	}
	return ids, nil
}

// ClusterEntries returns the generation-stamped light indices of one committed
// cluster.
func (g *ClusterLightCullingGate) ClusterEntries(coord ClusterCoord) ([]LightIndexEntry, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.clusterEntriesLocked(coord)
}

// ClusterBounds returns the view-space AABB covered by one screen tile and
// depth slice.
func (g *ClusterLightCullingGate) ClusterBounds(coord ClusterCoord) (AABB, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.layout == nil {
		return AABB{}, ErrNoCamera
	}
	if !coordInRange(g.cfg, coord) {
		return AABB{}, ErrInvalidClusterCoord
	}
	index := clusterIndex(g.cfg, coord)
	return g.layout.bounds[index], nil
}

// Stats returns a consistent snapshot of the gate counters.
func (g *ClusterLightCullingGate) Stats() GateStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	stats := g.stats
	stats.SnapshotGeneration = g.snapGen
	stats.LastFrameID = g.lastFrameID
	stats.LastCameraEpoch = g.camEpoch
	stats.LastLightEpoch = g.lightEpoch
	stats.LightCount = len(g.lights)
	return stats
}

// SnapshotGeneration returns the generation of the last successful snapshot
// or restore.
func (g *ClusterLightCullingGate) SnapshotGeneration() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.snapGen
}

// DepthSlices returns the configured number of depth slices.
func (g *ClusterLightCullingGate) DepthSlices() int { return g.cfg.DepthSlices }

// PerClusterLimit returns the configured per-cluster light index limit.
func (g *ClusterLightCullingGate) PerClusterLimit() int { return g.cfg.PerClusterLimit }

// Tiles returns the configured screen tile counts.
func (g *ClusterLightCullingGate) Tiles() (int, int) { return g.cfg.TilesX, g.cfg.TilesY }

// MaxLights returns the configured light registry capacity.
func (g *ClusterLightCullingGate) MaxLights() int { return g.cfg.MaxLights }

const snapshotMagic = "CLCGATE1"

// snapshotCounterFields is the fixed order of persisted GateStats counters.
var snapshotCounterFields = []struct {
	get func(GateStats) uint64
	set func(*GateStats, uint64)
}{
	{func(s GateStats) uint64 { return uint64(s.FramesBegun) }, func(s *GateStats, v uint64) { s.FramesBegun = int(v) }},
	{func(s GateStats) uint64 { return uint64(s.FramesAbandoned) }, func(s *GateStats, v uint64) { s.FramesAbandoned = int(v) }},
	{func(s GateStats) uint64 { return uint64(s.FramesCommitted) }, func(s *GateStats, v uint64) { s.FramesCommitted = int(v) }},
	{func(s GateStats) uint64 { return uint64(s.Builds) }, func(s *GateStats, v uint64) { s.Builds = int(v) }},
	{func(s GateStats) uint64 { return uint64(s.BuildsRejected) }, func(s *GateStats, v uint64) { s.BuildsRejected = int(v) }},
	{func(s GateStats) uint64 { return uint64(s.Commits) }, func(s *GateStats, v uint64) { s.Commits = int(v) }},
	{func(s GateStats) uint64 { return uint64(s.CommitsRejected) }, func(s *GateStats, v uint64) { s.CommitsRejected = int(v) }},
	{func(s GateStats) uint64 { return uint64(s.OverflowRejected) }, func(s *GateStats, v uint64) { s.OverflowRejected = int(v) }},
	{func(s GateStats) uint64 { return uint64(s.OutOfRangeRejected) }, func(s *GateStats, v uint64) { s.OutOfRangeRejected = int(v) }},
	{func(s GateStats) uint64 { return uint64(s.FalsePositiveRejected) }, func(s *GateStats, v uint64) { s.FalsePositiveRejected = int(v) }},
	{func(s GateStats) uint64 { return uint64(s.MissedRejected) }, func(s *GateStats, v uint64) { s.MissedRejected = int(v) }},
	{func(s GateStats) uint64 { return uint64(s.OrderRejected) }, func(s *GateStats, v uint64) { s.OrderRejected = int(v) }},
	{func(s GateStats) uint64 { return uint64(s.StaleRejected) }, func(s *GateStats, v uint64) { s.StaleRejected = int(v) }},
	{func(s GateStats) uint64 { return uint64(s.FrameRejected) }, func(s *GateStats, v uint64) { s.FrameRejected = int(v) }},
	{func(s GateStats) uint64 { return uint64(s.SnapshotSaves) }, func(s *GateStats, v uint64) { s.SnapshotSaves = int(v) }},
	{func(s GateStats) uint64 { return uint64(s.SnapshotRestores) }, func(s *GateStats, v uint64) { s.SnapshotRestores = int(v) }},
	{func(s GateStats) uint64 { return uint64(s.SnapshotFailures) }, func(s *GateStats, v uint64) { s.SnapshotFailures = int(v) }},
}

func fnv1a64(data []byte) uint64 {
	hash := uint64(14695981039346656037)
	for _, value := range data {
		hash ^= uint64(value)
		hash *= 1099511628211
	}
	return hash
}

func configFingerprint(cfg GateConfig) uint64 {
	var buffer []byte
	buffer = binary.LittleEndian.AppendUint64(buffer, uint64(int64(cfg.TilesX)))
	buffer = binary.LittleEndian.AppendUint64(buffer, uint64(int64(cfg.TilesY)))
	buffer = binary.LittleEndian.AppendUint64(buffer, uint64(int64(cfg.DepthSlices)))
	buffer = binary.LittleEndian.AppendUint64(buffer, uint64(int64(cfg.PerClusterLimit)))
	buffer = binary.LittleEndian.AppendUint64(buffer, uint64(int64(cfg.MaxLights)))
	return fnv1a64(buffer)
}

func appendVec3(buffer []byte, value Vec3) []byte {
	buffer = binary.LittleEndian.AppendUint64(buffer, math.Float64bits(value.X))
	buffer = binary.LittleEndian.AppendUint64(buffer, math.Float64bits(value.Y))
	buffer = binary.LittleEndian.AppendUint64(buffer, math.Float64bits(value.Z))
	return buffer
}

func appendCamera(buffer []byte, cam Camera) []byte {
	buffer = binary.LittleEndian.AppendUint64(buffer, cam.Epoch)
	buffer = appendVec3(buffer, cam.Position)
	buffer = appendVec3(buffer, cam.Forward)
	buffer = appendVec3(buffer, cam.Up)
	buffer = binary.LittleEndian.AppendUint64(buffer, math.Float64bits(cam.FOVYRadians))
	buffer = binary.LittleEndian.AppendUint64(buffer, math.Float64bits(cam.AspectRatio))
	buffer = binary.LittleEndian.AppendUint64(buffer, math.Float64bits(cam.NearPlane))
	buffer = binary.LittleEndian.AppendUint64(buffer, math.Float64bits(cam.FarPlane))
	return buffer
}

type snapReader struct {
	data []byte
	pos  int
	err  error
}

func (r *snapReader) malformed() {
	if r.err == nil {
		r.err = ErrSnapshotMalformed
	}
}

func (r *snapReader) u8() byte {
	if r.err != nil {
		return 0
	}
	if r.pos+1 > len(r.data) {
		r.malformed()
		return 0
	}
	value := r.data[r.pos]
	r.pos++
	return value
}

func (r *snapReader) u32() uint32 {
	if r.err != nil {
		return 0
	}
	if r.pos+4 > len(r.data) {
		r.malformed()
		return 0
	}
	value := binary.LittleEndian.Uint32(r.data[r.pos:])
	r.pos += 4
	return value
}

func (r *snapReader) u64() uint64 {
	if r.err != nil {
		return 0
	}
	if r.pos+8 > len(r.data) {
		r.malformed()
		return 0
	}
	value := binary.LittleEndian.Uint64(r.data[r.pos:])
	r.pos += 8
	return value
}

func (r *snapReader) f64() float64 { return math.Float64frombits(r.u64()) }

func (r *snapReader) vec3() Vec3 {
	return Vec3{X: r.f64(), Y: r.f64(), Z: r.f64()}
}

func (r *snapReader) camera() Camera {
	return Camera{
		Epoch:       r.u64(),
		Position:    r.vec3(),
		Forward:     r.vec3(),
		Up:          r.vec3(),
		FOVYRadians: r.f64(),
		AspectRatio: r.f64(),
		NearPlane:   r.f64(),
		FarPlane:    r.f64(),
	}
}

type snapshotData struct {
	configFP     uint64
	cfg          GateConfig
	generation   uint64
	hasCamera    bool
	camera       Camera
	camEpoch     uint64
	lightEpoch   uint64
	lights       map[uint32]Light
	tombstones   map[uint32]uint64
	hasOpen      bool
	openID       uint64
	openCamEp    uint64
	openLightEp  uint64
	lastFrameID  uint64
	hasCommitted bool
	committed    ClusterIndexPage
	counters     GateStats
}

func decodeSnapshot(data []byte) (*snapshotData, error) {
	if len(data) < 14+8 {
		return nil, ErrSnapshotMalformed
	}
	if string(data[:len(snapshotMagic)]) != snapshotMagic {
		return nil, ErrSnapshotMalformed
	}
	if binary.LittleEndian.Uint16(data[8:10]) != 1 {
		return nil, ErrSnapshotMalformed
	}
	bodyLength := int(binary.LittleEndian.Uint32(data[10:14]))
	if bodyLength < 0 || len(data) != 14+bodyLength+8 {
		return nil, ErrSnapshotMalformed
	}
	storedChecksum := binary.LittleEndian.Uint64(data[len(data)-8:])
	if fnv1a64(data[:len(data)-8]) != storedChecksum {
		return nil, ErrSnapshotChecksum
	}

	reader := &snapReader{data: data[14 : 14+bodyLength]}
	snap := &snapshotData{
		lights:     make(map[uint32]Light),
		tombstones: make(map[uint32]uint64),
	}
	snap.configFP = reader.u64()
	snap.cfg = GateConfig{
		TilesX:          int(reader.u64()),
		TilesY:          int(reader.u64()),
		DepthSlices:     int(reader.u64()),
		PerClusterLimit: int(reader.u64()),
		MaxLights:       int(reader.u64()),
	}
	snap.generation = reader.u64()

	snap.hasCamera = reader.u8() == 1
	if snap.hasCamera {
		snap.camera = reader.camera()
		snap.camEpoch = snap.camera.Epoch
	}
	snap.lightEpoch = reader.u64()

	lightCount := reader.u32()
	for i := uint32(0); i < lightCount; i++ {
		light := Light{
			ID:         reader.u32(),
			Center:     reader.vec3(),
			Radius:     reader.f64(),
			Generation: reader.u64(),
			Enabled:    reader.u8() == 1,
		}
		snap.lights[light.ID] = light
	}

	tombstoneCount := reader.u32()
	for i := uint32(0); i < tombstoneCount; i++ {
		id := reader.u32()
		generation := reader.u64()
		snap.tombstones[id] = generation
	}

	snap.hasOpen = reader.u8() == 1
	if snap.hasOpen {
		snap.openID = reader.u64()
		snap.openCamEp = reader.u64()
		snap.openLightEp = reader.u64()
	}
	snap.lastFrameID = reader.u64()

	snap.hasCommitted = reader.u8() == 1
	if snap.hasCommitted {
		page := ClusterIndexPage{
			FrameID:     reader.u64(),
			CameraEpoch: reader.u64(),
			LightEpoch:  reader.u64(),
		}
		clusterCount := reader.u32()
		page.Clusters = make([]ClusterIndex, clusterCount)
		for i := uint32(0); i < clusterCount; i++ {
			cluster := ClusterIndex{Coord: ClusterCoord{
				TileX: int(int32(reader.u32())),
				TileY: int(int32(reader.u32())),
				Slice: int(int32(reader.u32())),
			}}
			entryCount := reader.u32()
			cluster.Entries = make([]LightIndexEntry, entryCount)
			for j := uint32(0); j < entryCount; j++ {
				cluster.Entries[j] = LightIndexEntry{ID: reader.u32(), Generation: reader.u64()}
			}
			page.Clusters[i] = cluster
		}
		snap.committed = page
	}

	for _, field := range snapshotCounterFields {
		field.set(&snap.counters, reader.u64())
	}

	if reader.err != nil {
		return nil, reader.err
	}
	if reader.pos != len(reader.data) {
		return nil, ErrSnapshotMalformed
	}
	return snap, nil
}

func (g *ClusterLightCullingGate) encodeSnapshotBodyLocked() []byte {
	var body []byte
	body = binary.LittleEndian.AppendUint64(body, configFingerprint(g.cfg))
	body = binary.LittleEndian.AppendUint64(body, uint64(int64(g.cfg.TilesX)))
	body = binary.LittleEndian.AppendUint64(body, uint64(int64(g.cfg.TilesY)))
	body = binary.LittleEndian.AppendUint64(body, uint64(int64(g.cfg.DepthSlices)))
	body = binary.LittleEndian.AppendUint64(body, uint64(int64(g.cfg.PerClusterLimit)))
	body = binary.LittleEndian.AppendUint64(body, uint64(int64(g.cfg.MaxLights)))
	body = binary.LittleEndian.AppendUint64(body, g.snapGen)

	if g.hasCamera {
		body = append(body, 1)
		body = appendCamera(body, g.camera)
	} else {
		body = append(body, 0)
	}
	body = binary.LittleEndian.AppendUint64(body, g.lightEpoch)

	lightIDs := make([]uint32, 0, len(g.lights))
	for id := range g.lights {
		lightIDs = append(lightIDs, id)
	}
	sort.Slice(lightIDs, func(i, j int) bool { return lightIDs[i] < lightIDs[j] })
	body = binary.LittleEndian.AppendUint32(body, uint32(len(lightIDs)))
	for _, id := range lightIDs {
		light := g.lights[id]
		body = binary.LittleEndian.AppendUint32(body, light.ID)
		body = appendVec3(body, light.Center)
		body = binary.LittleEndian.AppendUint64(body, math.Float64bits(light.Radius))
		body = binary.LittleEndian.AppendUint64(body, light.Generation)
		if light.Enabled {
			body = append(body, 1)
		} else {
			body = append(body, 0)
		}
	}

	tombstoneIDs := make([]uint32, 0, len(g.tombstones))
	for id := range g.tombstones {
		tombstoneIDs = append(tombstoneIDs, id)
	}
	sort.Slice(tombstoneIDs, func(i, j int) bool { return tombstoneIDs[i] < tombstoneIDs[j] })
	body = binary.LittleEndian.AppendUint32(body, uint32(len(tombstoneIDs)))
	for _, id := range tombstoneIDs {
		body = binary.LittleEndian.AppendUint32(body, id)
		body = binary.LittleEndian.AppendUint64(body, g.tombstones[id])
	}

	if g.open != nil {
		body = append(body, 1)
		body = binary.LittleEndian.AppendUint64(body, g.open.id)
		body = binary.LittleEndian.AppendUint64(body, g.open.camEpoch)
		body = binary.LittleEndian.AppendUint64(body, g.open.lightEpoch)
	} else {
		body = append(body, 0)
	}
	body = binary.LittleEndian.AppendUint64(body, g.lastFrameID)

	if g.committed != nil {
		body = append(body, 1)
		page := g.committed
		body = binary.LittleEndian.AppendUint64(body, page.FrameID)
		body = binary.LittleEndian.AppendUint64(body, page.CameraEpoch)
		body = binary.LittleEndian.AppendUint64(body, page.LightEpoch)
		body = binary.LittleEndian.AppendUint32(body, uint32(len(page.Clusters)))
		for _, cluster := range page.Clusters {
			body = binary.LittleEndian.AppendUint32(body, uint32(cluster.Coord.TileX))
			body = binary.LittleEndian.AppendUint32(body, uint32(cluster.Coord.TileY))
			body = binary.LittleEndian.AppendUint32(body, uint32(cluster.Coord.Slice))
			body = binary.LittleEndian.AppendUint32(body, uint32(len(cluster.Entries)))
			for _, entry := range cluster.Entries {
				body = binary.LittleEndian.AppendUint32(body, entry.ID)
				body = binary.LittleEndian.AppendUint64(body, entry.Generation)
			}
		}
	} else {
		body = append(body, 0)
	}

	for _, field := range snapshotCounterFields {
		body = binary.LittleEndian.AppendUint64(body, field.get(g.stats))
	}
	return body
}

// Snapshot serializes the configuration fingerprint, camera, light registry,
// open frame, committed page and counters behind an integrity checksum.
func (g *ClusterLightCullingGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.snapGen++
	g.stats.SnapshotSaves++
	body := g.encodeSnapshotBodyLocked()
	payload := make([]byte, 0, 14+len(body)+8)
	payload = append(payload, snapshotMagic...)
	payload = binary.LittleEndian.AppendUint16(payload, 1)
	payload = binary.LittleEndian.AppendUint32(payload, uint32(len(body)))
	payload = append(payload, body...)
	payload = binary.LittleEndian.AppendUint64(payload, fnv1a64(payload))
	return payload, nil
}

// validateDecodedSnapshot performs full semantic validation of a decoded
// snapshot before any live gate state is touched.
func validateDecodedSnapshot(snap *snapshotData) error {
	if _, err := normalizeConfig(snap.cfg); err != nil {
		return ErrSnapshotMalformed
	}
	if snap.hasCamera {
		if err := validateCamera(snap.camera); err != nil {
			return ErrSnapshotMalformed
		}
	}
	for _, light := range snap.lights {
		if err := validateLight(light); err != nil {
			return ErrSnapshotMalformed
		}
	}
	for id, generation := range snap.tombstones {
		if generation == 0 {
			return ErrSnapshotMalformed
		}
		if _, active := snap.lights[id]; active {
			return ErrSnapshotMalformed
		}
	}
	if snap.hasCommitted {
		if err := validateSnapshotPageStructure(snap.cfg, snap.committed); err != nil {
			return err
		}
	}
	return nil
}

// validateSnapshotPageStructure checks the persisted page's own canonical
// shape and hard limits. It intentionally does not re-run epoch freshness or
// sphere/AABB truth: a committed page may legitimately carry an older camera
// or light epoch after a hot update and remains retained-but-stale until a
// newer frame is admitted. The checksum and configuration fingerprint already
// guarantee payload integrity and configuration identity.
func validateSnapshotPageStructure(cfg GateConfig, page ClusterIndexPage) error {
	clusterCount := cfg.TilesX * cfg.TilesY * cfg.DepthSlices
	if len(page.Clusters) != clusterCount {
		return ErrSnapshotMalformed
	}
	tileCount := cfg.TilesX * cfg.TilesY
	for index, cluster := range page.Clusters {
		coord := cluster.Coord
		if !coordInRange(cfg, coord) {
			return ErrSnapshotMalformed
		}
		expected := ClusterCoord{
			TileX: index % cfg.TilesX,
			TileY: (index / cfg.TilesX) % cfg.TilesY,
			Slice: index / tileCount,
		}
		if coord != expected {
			return ErrSnapshotMalformed
		}
		if len(cluster.Entries) > cfg.PerClusterLimit {
			return ErrSnapshotMalformed
		}
		for entryIndex, entry := range cluster.Entries {
			if entry.ID == 0 || entry.Generation == 0 {
				return ErrSnapshotMalformed
			}
			if entryIndex > 0 {
				previousID := cluster.Entries[entryIndex-1].ID
				if entry.ID == previousID || entry.ID < previousID {
					return ErrSnapshotMalformed
				}
			}
		}
	}
	return nil
}

// Restore validates a snapshot in full and then atomically replaces the gate
// state. A failed restore must leave the previous state untouched.
func (g *ClusterLightCullingGate) Restore(data []byte) error {
	snap, err := decodeSnapshot(data)
	if err != nil {
		g.mu.Lock()
		g.stats.SnapshotFailures++
		g.mu.Unlock()
		return err
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if snap.configFP != configFingerprint(g.cfg) || snap.cfg != g.cfg {
		g.stats.SnapshotFailures++
		return ErrConfigMismatch
	}
	if snap.generation < g.snapGen {
		g.stats.SnapshotFailures++
		return ErrSnapshotStale
	}
	if err := validateDecodedSnapshot(snap); err != nil {
		g.stats.SnapshotFailures++
		return err
	}

	// All checks passed: replace the complete state in one locked swap so no
	// observer can ever see a half-restored index page, registry or epochs.
	g.camera = snap.camera
	g.hasCamera = snap.hasCamera
	g.camEpoch = snap.camEpoch
	g.lightEpoch = snap.lightEpoch
	g.lastFrameID = snap.lastFrameID
	g.snapGen = snap.generation
	g.lights = snap.lights
	g.tombstones = snap.tombstones
	if snap.hasCamera {
		g.layout = buildLayout(g.cfg, g.camera, buildViewBasis(g.camera))
	} else {
		g.layout = nil
	}
	if snap.hasOpen {
		g.open = newFrameSnapshot(snap.openID, snap.openCamEp, snap.openLightEp, g.camera, g.layout, g.lights)
	} else {
		g.open = nil
	}
	if snap.hasCommitted {
		page := snap.committed
		g.committed = &page
	} else {
		g.committed = nil
	}
	g.stats = snap.counters
	g.stats.SnapshotRestores++
	return nil
}
