package task

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-game-render-22"
)

const (
	testTilesX = 2
	testTilesY = 2
)

type operationResult struct {
	err     error
	elapsed time.Duration
}

func testConfig() impl.GateConfig {
	return impl.GateConfig{
		TilesX:          testTilesX,
		TilesY:          testTilesY,
		DepthSlices:     impl.DepthSliceCount,
		PerClusterLimit: impl.MaxLightsPerCluster,
		MaxLights:       1024,
	}
}

func mutatedConfig(mutate func(*impl.GateConfig)) impl.GateConfig {
	cfg := testConfig()
	mutate(&cfg)
	return cfg
}

func newGate(t *testing.T, cfg impl.GateConfig) *impl.ClusterLightCullingGate {
	t.Helper()
	gate, err := impl.NewClusterLightCullingGate(cfg)
	if err != nil {
		t.Fatalf("NewClusterLightCullingGate() failed: %v", err)
	}
	if gate == nil {
		t.Fatal("NewClusterLightCullingGate() returned nil without an error")
	}
	return gate
}

func testCamera(epoch uint64) impl.Camera {
	return impl.Camera{
		Epoch:       epoch,
		Position:    impl.Vec3{X: 0, Y: 0, Z: 0},
		Forward:     impl.Vec3{X: 0, Y: 0, Z: 1},
		Up:          impl.Vec3{X: 0, Y: 1, Z: 0},
		FOVYRadians: math.Pi / 2,
		AspectRatio: 1,
		NearPlane:   1,
		FarPlane:    17,
	}
}

func mutatedCamera(camera impl.Camera, mutate func(*impl.Camera)) impl.Camera {
	mutate(&camera)
	return camera
}

func newGateWithCamera(t *testing.T, cfg impl.GateConfig) *impl.ClusterLightCullingGate {
	t.Helper()
	gate := newGate(t, cfg)
	mustSetCamera(t, gate, testCamera(1))
	return gate
}

func mustSetCamera(t *testing.T, gate *impl.ClusterLightCullingGate, camera impl.Camera) {
	t.Helper()
	if err := gate.SetCamera(camera); err != nil {
		t.Fatalf("SetCamera(epoch=%d) failed: %v", camera.Epoch, err)
	}
}

func testLight(id uint32, x, y, z, radius float64, generation uint64) impl.Light {
	return impl.Light{
		ID:         id,
		Center:     impl.Vec3{X: x, Y: y, Z: z},
		Radius:     radius,
		Generation: generation,
		Enabled:    true,
	}
}

func mustAddLight(t *testing.T, gate *impl.ClusterLightCullingGate, light impl.Light) {
	t.Helper()
	if err := gate.UpsertLight(light); err != nil {
		t.Fatalf("UpsertLight(id=%d, generation=%d) failed: %v", light.ID, light.Generation, err)
	}
}

func mustBeginFrame(t *testing.T, gate *impl.ClusterLightCullingGate, frameID uint64) {
	t.Helper()
	if err := gate.BeginFrame(frameID); err != nil {
		t.Fatalf("BeginFrame(%d) failed: %v", frameID, err)
	}
}

func mustBuild(t *testing.T, gate *impl.ClusterLightCullingGate) impl.ClusterIndexPage {
	t.Helper()
	page, err := gate.Build()
	if err != nil {
		t.Fatalf("Build() failed: %v", err)
	}
	if page.FrameID == 0 {
		t.Fatal("Build() returned a page without a frame id")
	}
	return page
}

func mustCommit(t *testing.T, gate *impl.ClusterLightCullingGate, page impl.ClusterIndexPage) {
	t.Helper()
	if err := gate.CommitPage(page); err != nil {
		t.Fatalf("CommitPage(frame=%d) failed: %v", page.FrameID, err)
	}
}

func mustSnapshot(t *testing.T, gate *impl.ClusterLightCullingGate) []byte {
	t.Helper()
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot() failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot() returned an empty payload without an error")
	}
	return data
}

func mustBounds(t *testing.T, gate *impl.ClusterLightCullingGate, coord impl.ClusterCoord) impl.AABB {
	t.Helper()
	bounds, err := gate.ClusterBounds(coord)
	if err != nil {
		t.Fatalf("ClusterBounds(%+v) failed: %v", coord, err)
	}
	return bounds
}

func coord(x, y, slice int) impl.ClusterCoord {
	return impl.ClusterCoord{TileX: x, TileY: y, Slice: slice}
}

func clonePage(page impl.ClusterIndexPage) impl.ClusterIndexPage {
	out := page
	out.Clusters = make([]impl.ClusterIndex, len(page.Clusters))
	for i, cluster := range page.Clusters {
		out.Clusters[i] = impl.ClusterIndex{
			Coord:   cluster.Coord,
			Entries: append([]impl.LightIndexEntry(nil), cluster.Entries...),
		}
	}
	return out
}

func clusterAt(page impl.ClusterIndexPage, target impl.ClusterCoord) (impl.ClusterIndex, bool) {
	for _, cluster := range page.Clusters {
		if cluster.Coord == target {
			return cluster, true
		}
	}
	return impl.ClusterIndex{}, false
}

func entriesAt(t *testing.T, page impl.ClusterIndexPage, target impl.ClusterCoord) []impl.LightIndexEntry {
	t.Helper()
	cluster, ok := clusterAt(page, target)
	if !ok {
		t.Fatalf("cluster %+v is missing from the page", target)
	}
	return append([]impl.LightIndexEntry(nil), cluster.Entries...)
}

func setEntries(page *impl.ClusterIndexPage, target impl.ClusterCoord, entries []impl.LightIndexEntry) {
	for i := range page.Clusters {
		if page.Clusters[i].Coord == target {
			page.Clusters[i].Entries = append([]impl.LightIndexEntry(nil), entries...)
			return
		}
	}
}

func entriesByID(entries []impl.LightIndexEntry) []uint32 {
	out := make([]uint32, 0, len(entries))
	for _, entry := range entries {
		out = append(out, entry.ID)
	}
	return out
}

func allEntryIDs(page impl.ClusterIndexPage) []uint32 {
	out := make([]uint32, 0)
	for _, cluster := range page.Clusters {
		for _, entry := range cluster.Entries {
			out = append(out, entry.ID)
		}
	}
	return out
}

func pageEqual(a, b impl.ClusterIndexPage) bool {
	return reflect.DeepEqual(a, b)
}

func almostEqual(a, b float64) bool {
	return math.Abs(a-b) <= 1e-9
}

func p99(samples []time.Duration) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	ordered := append([]time.Duration(nil), samples...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	index := (len(ordered)*99+99)/100 - 1
	if index < 0 {
		index = 0
	}
	if index >= len(ordered) {
		index = len(ordered) - 1
	}
	return ordered[index]
}

func runConcurrent(t *testing.T, workers int, op func(int) error) []operationResult {
	t.Helper()
	start := make(chan struct{})
	results := make(chan operationResult, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(id int) {
			defer wg.Done()
			<-start
			begin := time.Now()
			var err error
			func() {
				defer func() {
					if recovered := recover(); recovered != nil {
						err = fmt.Errorf("panic: %v", recovered)
					}
				}()
				err = op(id)
			}()
			results <- operationResult{err: err, elapsed: time.Since(begin)}
		}(i)
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(results)
		close(done)
	}()
	close(start)
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("concurrent cluster light build operation timed out")
	}
	collected := make([]operationResult, 0, workers)
	for result := range results {
		collected = append(collected, result)
	}
	return collected
}

func flipped(data []byte, at int) []byte {
	out := append([]byte(nil), data...)
	if len(out) == 0 {
		return out
	}
	out[at%len(out)] ^= 0xff
	return out
}

// Test 1
func TestConfigRejectsInvalidBounds(t *testing.T) {
	cases := []impl.GateConfig{
		mutatedConfig(func(c *impl.GateConfig) { c.TilesX = -1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.TilesY = -1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.TilesX = impl.MaxTilesPerAxis + 1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.TilesY = impl.MaxTilesPerAxis + 1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.DepthSlices = impl.DepthSliceCount - 1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.DepthSlices = impl.DepthSliceCount + 1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.DepthSlices = -1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.PerClusterLimit = -1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.PerClusterLimit = impl.MaxLightsPerCluster + 1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.MaxLights = -1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.MaxLights = impl.MaxLightCount + 1 }),
		mutatedConfig(func(c *impl.GateConfig) {
			c.TilesX = impl.MaxTilesPerAxis
			c.TilesY = impl.MaxTilesPerAxis
		}),
	}
	for i, cfg := range cases {
		gate, err := impl.NewClusterLightCullingGate(cfg)
		if err == nil {
			t.Fatalf("case %d: expected the invalid configuration to be rejected, got a gate", i)
		}
		if !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("case %d: expected ErrInvalidConfig, got %v", i, err)
		}
		if gate != nil {
			t.Fatalf("case %d: gate must be nil when construction fails", i)
		}
	}
}

// Test 2
func TestConfigDefaultsAndHardLimits(t *testing.T) {
	if impl.DepthSliceCount != 16 {
		t.Fatalf("DepthSliceCount = %d, want 16", impl.DepthSliceCount)
	}
	if impl.MaxLightsPerCluster != 256 {
		t.Fatalf("MaxLightsPerCluster = %d, want 256", impl.MaxLightsPerCluster)
	}
	if impl.ClusterP99Budget != 5*time.Millisecond {
		t.Fatalf("ClusterP99Budget = %v, want 5ms", impl.ClusterP99Budget)
	}
	gate := newGate(t, impl.GateConfig{})
	got := gate.Config()
	if got.TilesX != 16 || got.TilesY != 16 {
		t.Fatalf("tile defaults = (%d, %d), want (16, 16)", got.TilesX, got.TilesY)
	}
	if got.DepthSlices != impl.DepthSliceCount {
		t.Fatalf("DepthSlices = %d, want %d", got.DepthSlices, impl.DepthSliceCount)
	}
	if got.PerClusterLimit != impl.MaxLightsPerCluster {
		t.Fatalf("PerClusterLimit = %d, want %d", got.PerClusterLimit, impl.MaxLightsPerCluster)
	}
	if got.MaxLights != impl.MaxLightCount {
		t.Fatalf("MaxLights = %d, want %d", got.MaxLights, impl.MaxLightCount)
	}
	if gate.DepthSlices() != impl.DepthSliceCount {
		t.Fatalf("DepthSlices() = %d, want %d", gate.DepthSlices(), impl.DepthSliceCount)
	}
	if gate.PerClusterLimit() != impl.MaxLightsPerCluster {
		t.Fatalf("PerClusterLimit() = %d, want %d", gate.PerClusterLimit(), impl.MaxLightsPerCluster)
	}
	tilesX, tilesY := gate.Tiles()
	if tilesX != got.TilesX || tilesY != got.TilesY {
		t.Fatalf("Tiles() = (%d, %d), want (%d, %d)", tilesX, tilesY, got.TilesX, got.TilesY)
	}
	if gate.MaxLights() != got.MaxLights {
		t.Fatalf("MaxLights() = %d, want %d", gate.MaxLights(), got.MaxLights)
	}
}

// Test 3
func TestSetCameraRejectsInvalidAndNonMonotonicEpoch(t *testing.T) {
	gate := newGate(t, testConfig())
	invalid := []impl.Camera{
		mutatedCamera(testCamera(1), func(c *impl.Camera) { c.Epoch = 0 }),
		mutatedCamera(testCamera(1), func(c *impl.Camera) { c.Forward = impl.Vec3{} }),
		mutatedCamera(testCamera(1), func(c *impl.Camera) { c.Up = impl.Vec3{} }),
		mutatedCamera(testCamera(1), func(c *impl.Camera) { c.Up = impl.Vec3{X: 0, Y: 0, Z: 1} }),
		mutatedCamera(testCamera(1), func(c *impl.Camera) { c.FOVYRadians = 0 }),
		mutatedCamera(testCamera(1), func(c *impl.Camera) { c.FOVYRadians = math.Pi }),
		mutatedCamera(testCamera(1), func(c *impl.Camera) { c.AspectRatio = 0 }),
		mutatedCamera(testCamera(1), func(c *impl.Camera) { c.NearPlane = 0 }),
		mutatedCamera(testCamera(1), func(c *impl.Camera) { c.FarPlane = c.NearPlane }),
		mutatedCamera(testCamera(1), func(c *impl.Camera) { c.FarPlane = c.NearPlane - 1 }),
		mutatedCamera(testCamera(1), func(c *impl.Camera) { c.Position = impl.Vec3{X: math.NaN()} }),
	}
	for i, camera := range invalid {
		if err := gate.SetCamera(camera); !errors.Is(err, impl.ErrInvalidCamera) {
			t.Fatalf("invalid camera case %d: error = %v, want ErrInvalidCamera", i, err)
		}
	}
	camera := testCamera(2)
	mustSetCamera(t, gate, camera)
	if gate.CameraEpoch() != 2 {
		t.Fatalf("CameraEpoch() = %d, want 2", gate.CameraEpoch())
	}
	mustSetCamera(t, gate, camera)
	if err := gate.SetCamera(mutatedCamera(camera, func(c *impl.Camera) { c.Position.X = 1 })); !errors.Is(err, impl.ErrCameraEpoch) {
		t.Fatalf("same-epoch geometry change error = %v, want ErrCameraEpoch", err)
	}
	if err := gate.SetCamera(testCamera(1)); !errors.Is(err, impl.ErrCameraEpoch) {
		t.Fatalf("epoch rollback error = %v, want ErrCameraEpoch", err)
	}
	next := testCamera(3)
	next.Position.X = 1
	mustSetCamera(t, gate, next)
	if !reflect.DeepEqual(gate.Camera(), next) {
		t.Fatalf("Camera() = %+v, want %+v", gate.Camera(), next)
	}
}

// Test 4
func TestUpsertLightBindsGeneration(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	light := testLight(1, 0.5, 0.5, 1.5, 0.1, 1)
	mustAddLight(t, gate, light)
	got, ok := gate.Light(1)
	if !ok || !reflect.DeepEqual(got, light) {
		t.Fatalf("Light(1) = (%+v, %v), want %+v", got, ok, light)
	}
	if gate.LightCount() != 1 || gate.LightEpoch() != 1 {
		t.Fatalf("light count/epoch = (%d, %d), want (1, 1)", gate.LightCount(), gate.LightEpoch())
	}
	generationErrors := []impl.Light{
		testLight(1, 0.5, 0.5, 1.5, 0.1, 1),
		testLight(1, 0.5, 0.5, 1.5, 0.1, 3),
	}
	for i, candidate := range generationErrors {
		if err := gate.UpsertLight(candidate); !errors.Is(err, impl.ErrLightGeneration) {
			t.Fatalf("generation case %d: error = %v, want ErrLightGeneration", i, err)
		}
	}
	invalid := []impl.Light{
		testLight(0, 0.5, 0.5, 1.5, 0.1, 1),
		testLight(2, 0.5, 0.5, 1.5, 0, 1),
		testLight(2, 0.5, 0.5, 1.5, -0.1, 1),
		testLight(2, math.NaN(), 0.5, 1.5, 0.1, 1),
		testLight(2, 0.5, 0.5, 1.5, 0.1, 0),
	}
	for i, candidate := range invalid {
		if err := gate.UpsertLight(candidate); !errors.Is(err, impl.ErrInvalidLight) {
			t.Fatalf("invalid light case %d: error = %v, want ErrInvalidLight", i, err)
		}
	}
	updated := light
	updated.Generation = 2
	updated.Radius = 0.2
	mustAddLight(t, gate, updated)
	got, ok = gate.Light(1)
	if !ok || got.Radius != 0.2 || got.Generation != 2 {
		t.Fatalf("updated light = (%+v, %v), want radius 0.2 generation 2", got, ok)
	}
	if gate.LightEpoch() != 2 {
		t.Fatalf("LightEpoch() = %d, want 2", gate.LightEpoch())
	}
}

// Test 5
func TestLightRegistryLimitAndRemoval(t *testing.T) {
	cfg := testConfig()
	cfg.MaxLights = 3
	gate := newGateWithCamera(t, cfg)
	for i := 1; i <= 3; i++ {
		mustAddLight(t, gate, testLight(uint32(i), 0.5, 0.5, 1.5, 0.1, 1))
	}
	if err := gate.UpsertLight(testLight(4, 0.5, 0.5, 1.5, 0.1, 1)); !errors.Is(err, impl.ErrLightLimit) {
		t.Fatalf("light limit error = %v, want ErrLightLimit", err)
	}
	if err := gate.RemoveLight(2, 2); !errors.Is(err, impl.ErrLightGeneration) {
		t.Fatalf("stale removal error = %v, want ErrLightGeneration", err)
	}
	if err := gate.RemoveLight(99, 1); !errors.Is(err, impl.ErrLightNotFound) {
		t.Fatalf("unknown removal error = %v, want ErrLightNotFound", err)
	}
	if err := gate.RemoveLight(2, 1); err != nil {
		t.Fatalf("RemoveLight(2, 1) failed: %v", err)
	}
	if gate.LightCount() != 2 {
		t.Fatalf("LightCount() = %d, want 2", gate.LightCount())
	}
	if err := gate.UpsertLight(testLight(2, 0.5, 0.5, 1.5, 0.1, 1)); !errors.Is(err, impl.ErrLightGeneration) {
		t.Fatalf("re-add at tombstoned generation error = %v, want ErrLightGeneration", err)
	}
	mustAddLight(t, gate, testLight(2, 0.5, 0.5, 1.5, 0.1, 2))
	disabled := testLight(1, 0.5, 0.5, 1.5, 0.1, 2)
	disabled.Enabled = false
	mustAddLight(t, gate, disabled)
	stored, ok := gate.Light(1)
	if !ok || stored.Enabled {
		t.Fatalf("disabled light = (%+v, %v), want registered and disabled", stored, ok)
	}
	mustBeginFrame(t, gate, 1)
	page := mustBuild(t, gate)
	for _, entry := range allEntryIDs(page) {
		if entry == 1 {
			t.Fatal("a disabled light must not appear in the cluster index page")
		}
	}
	mustCommit(t, gate, page)
}

// Test 6
func TestBeginFrameRequiresCameraAndIncreasingIDs(t *testing.T) {
	gate := newGate(t, testConfig())
	if err := gate.BeginFrame(1); !errors.Is(err, impl.ErrNoCamera) {
		t.Fatalf("frame without camera error = %v, want ErrNoCamera", err)
	}
	mustSetCamera(t, gate, testCamera(1))
	mustBeginFrame(t, gate, 2)
	if frameID, ok := gate.CurrentFrame(); !ok || frameID != 2 {
		t.Fatalf("CurrentFrame() = (%d, %v), want (2, true)", frameID, ok)
	}
	if err := gate.BeginFrame(2); !errors.Is(err, impl.ErrFrameOrder) {
		t.Fatalf("duplicate frame id error = %v, want ErrFrameOrder", err)
	}
	if err := gate.BeginFrame(1); !errors.Is(err, impl.ErrFrameOrder) {
		t.Fatalf("frame rollback error = %v, want ErrFrameOrder", err)
	}
	mustBeginFrame(t, gate, 3)
	if gate.Stats().FramesAbandoned != 1 {
		t.Fatalf("FramesAbandoned = %d, want 1", gate.Stats().FramesAbandoned)
	}
	page := mustBuild(t, gate)
	mustCommit(t, gate, page)
	if err := gate.BeginFrame(3); !errors.Is(err, impl.ErrFrameOrder) {
		t.Fatalf("committed frame id reuse error = %v, want ErrFrameOrder", err)
	}
	mustBeginFrame(t, gate, 4)
	if frameID, ok := gate.CurrentFrame(); !ok || frameID != 4 {
		t.Fatalf("CurrentFrame() = (%d, %v), want (4, true)", frameID, ok)
	}
	if gate.Stats().FramesBegun != 3 {
		t.Fatalf("FramesBegun = %d, want 3", gate.Stats().FramesBegun)
	}
}

// Test 7
func TestBuildProducesCanonicalClusterPage(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	mustBeginFrame(t, gate, 7)
	page := mustBuild(t, gate)
	if page.FrameID != 7 {
		t.Fatalf("FrameID = %d, want 7", page.FrameID)
	}
	if page.CameraEpoch != 1 {
		t.Fatalf("CameraEpoch = %d, want 1", page.CameraEpoch)
	}
	if page.LightEpoch != 0 {
		t.Fatalf("LightEpoch = %d, want 0", page.LightEpoch)
	}
	expected := testTilesX * testTilesY * impl.DepthSliceCount
	if len(page.Clusters) != expected {
		t.Fatalf("cluster count = %d, want %d", len(page.Clusters), expected)
	}
	for i := 0; i < expected; i++ {
		slice := i / (testTilesX * testTilesY)
		remainder := i % (testTilesX * testTilesY)
		tileY := remainder / testTilesX
		tileX := remainder % testTilesX
		want := impl.ClusterCoord{TileX: tileX, TileY: tileY, Slice: slice}
		if page.Clusters[i].Coord != want {
			t.Fatalf("cluster %d coord = %+v, want %+v", i, page.Clusters[i].Coord, want)
		}
		if len(page.Clusters[i].Entries) != 0 {
			t.Fatalf("cluster %d has %d entries, want 0", i, len(page.Clusters[i].Entries))
		}
	}
	report, err := gate.ValidatePage(page)
	if err != nil {
		t.Fatalf("ValidatePage() failed: %v", err)
	}
	if !report.Valid || len(report.Issues) != 0 || report.ClustersChecked != expected {
		t.Fatalf("report = %+v, want a valid report with %d clusters", report, expected)
	}
	mustCommit(t, gate, page)
	stats := gate.Stats()
	if stats.Builds != 1 || stats.Commits != 1 || stats.FramesCommitted != 1 {
		t.Fatalf("stats = %+v, want one build and one commit", stats)
	}
	committed, ok := gate.CommittedPage()
	if !ok || !pageEqual(committed, page) {
		t.Fatalf("CommittedPage() = (%+v, %v), want the built page", committed, ok)
	}
}

// Test 8
func TestBuildCullsLightsBySphereIntersection(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	mustAddLight(t, gate, testLight(10, 0.5, 0.5, 1.5, 0.1, 1))
	mustAddLight(t, gate, testLight(20, -0.5, 0.5, 1.5, 0.1, 1))
	mustAddLight(t, gate, testLight(30, 0.5, 0.5, 3.5, 0.1, 1))
	disabled := testLight(40, 0.5, 0.5, 1.5, 0.1, 1)
	disabled.Enabled = false
	mustAddLight(t, gate, disabled)
	mustAddLight(t, gate, testLight(50, 0.5, 0.5, 0.5, 0.1, 1))
	mustAddLight(t, gate, testLight(60, 0.5, 0.5, 20, 0.1, 1))
	mustBeginFrame(t, gate, 1)
	page := mustBuild(t, gate)
	if got := entriesByID(entriesAt(t, page, coord(1, 1, 0))); !reflect.DeepEqual(got, []uint32{10}) {
		t.Fatalf("cluster (1,1,0) ids = %v, want [10]", got)
	}
	if got := entriesByID(entriesAt(t, page, coord(0, 1, 0))); !reflect.DeepEqual(got, []uint32{20}) {
		t.Fatalf("cluster (0,1,0) ids = %v, want [20]", got)
	}
	if got := entriesByID(entriesAt(t, page, coord(1, 1, 2))); !reflect.DeepEqual(got, []uint32{30}) {
		t.Fatalf("cluster (1,1,2) ids = %v, want [30]", got)
	}
	if ids := allEntryIDs(page); len(ids) != 3 {
		t.Fatalf("page entry ids = %v, want exactly three entries", ids)
	}
	for _, cluster := range page.Clusters {
		for _, entry := range cluster.Entries {
			if entry.ID == 40 || entry.ID == 50 || entry.ID == 60 {
				t.Fatalf("light %d must not be culled into any cluster", entry.ID)
			}
			if entry.Generation != 1 {
				t.Fatalf("light %d generation = %d, want 1", entry.ID, entry.Generation)
			}
		}
	}
	mustCommit(t, gate, page)
}

// Test 9
func TestClusterBoundsCoverTilesAndDepthSlices(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	first := mustBounds(t, gate, coord(0, 0, 0))
	if !almostEqual(first.Min.X, -2) || !almostEqual(first.Min.Y, -2) || !almostEqual(first.Min.Z, 1) {
		t.Fatalf("cluster (0,0,0) min = %+v, want (-2,-2,1)", first.Min)
	}
	if !almostEqual(first.Max.X, 0) || !almostEqual(first.Max.Y, 0) || !almostEqual(first.Max.Z, 2) {
		t.Fatalf("cluster (0,0,0) max = %+v, want (0,0,2)", first.Max)
	}
	right := mustBounds(t, gate, coord(1, 0, 0))
	if !almostEqual(right.Min.X, 0) || !almostEqual(right.Max.X, 2) {
		t.Fatalf("cluster (1,0,0) x range = [%v,%v], want [0,2]", right.Min.X, right.Max.X)
	}
	nextSlice := mustBounds(t, gate, coord(0, 0, 1))
	if !almostEqual(nextSlice.Min.Z, 2) || !almostEqual(nextSlice.Max.Z, 3) {
		t.Fatalf("cluster (0,0,1) z range = [%v,%v], want [2,3]", nextSlice.Min.Z, nextSlice.Max.Z)
	}
	last := mustBounds(t, gate, coord(1, 1, 15))
	if !almostEqual(last.Min.Z, 16) || !almostEqual(last.Max.Z, 17) {
		t.Fatalf("cluster (1,1,15) z range = [%v,%v], want [16,17]", last.Min.Z, last.Max.Z)
	}
	if !almostEqual(last.Min.X, 0) || !almostEqual(last.Max.X, 17) {
		t.Fatalf("cluster (1,1,15) x range = [%v,%v], want [0,17]", last.Min.X, last.Max.X)
	}
	if !almostEqual(first.Max.Z, nextSlice.Min.Z) {
		t.Fatalf("adjacent slices do not meet: %v != %v", first.Max.Z, nextSlice.Min.Z)
	}
	if !almostEqual(first.Max.X, right.Min.X) {
		t.Fatalf("adjacent tiles do not meet: %v != %v", first.Max.X, right.Min.X)
	}
	invalid := []impl.ClusterCoord{
		coord(-1, 0, 0),
		coord(0, -1, 0),
		coord(0, 0, -1),
		coord(testTilesX, 0, 0),
		coord(0, testTilesY, 0),
		coord(0, 0, impl.DepthSliceCount),
	}
	for i, target := range invalid {
		if _, err := gate.ClusterBounds(target); !errors.Is(err, impl.ErrInvalidClusterCoord) {
			t.Fatalf("invalid coord case %d: error = %v, want ErrInvalidClusterCoord", i, err)
		}
	}
	empty := newGate(t, testConfig())
	if _, err := empty.ClusterBounds(coord(0, 0, 0)); !errors.Is(err, impl.ErrNoCamera) {
		t.Fatalf("bounds without camera error = %v, want ErrNoCamera", err)
	}
}

// Test 10
func TestBuildUsesExactlySixteenDepthSlices(t *testing.T) {
	if impl.DepthSliceCount != 16 {
		t.Fatalf("DepthSliceCount = %d, want 16", impl.DepthSliceCount)
	}
	for _, slices := range []int{8, 15, 17, -1} {
		cfg := testConfig()
		cfg.DepthSlices = slices
		if _, err := impl.NewClusterLightCullingGate(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("DepthSlices=%d error = %v, want ErrInvalidConfig", slices, err)
		}
	}
	gate := newGateWithCamera(t, testConfig())
	mustBeginFrame(t, gate, 1)
	page := mustBuild(t, gate)
	if len(page.Clusters) != testTilesX*testTilesY*impl.DepthSliceCount {
		t.Fatalf("cluster count = %d, want 16 slices", len(page.Clusters))
	}
	if _, err := gate.ClusterBounds(coord(0, 0, 15)); err != nil {
		t.Fatalf("slice 15 must be addressable: %v", err)
	}
	if _, err := gate.ClusterBounds(coord(0, 0, 16)); !errors.Is(err, impl.ErrInvalidClusterCoord) {
		t.Fatalf("slice 16 error = %v, want ErrInvalidClusterCoord", err)
	}
	tampered := clonePage(page)
	tampered.Clusters[len(tampered.Clusters)-1].Coord.Slice = impl.DepthSliceCount
	_, err := gate.ValidatePage(tampered)
	if !errors.Is(err, impl.ErrInvalidClusterCoord) && !errors.Is(err, impl.ErrClusterOrder) {
		t.Fatalf("slice-16 page error = %v, want ErrInvalidClusterCoord or ErrClusterOrder", err)
	}
	mustCommit(t, gate, page)
}

// Test 11
func TestPerClusterLimitExactly256(t *testing.T) {
	cfg := testConfig()
	cfg.MaxLights = 512
	gate := newGateWithCamera(t, cfg)
	for id := 1; id <= impl.MaxLightsPerCluster; id++ {
		mustAddLight(t, gate, testLight(uint32(id), -0.5, -0.5, 1.5, 0.05, 1))
	}
	if gate.LightCount() != impl.MaxLightsPerCluster {
		t.Fatalf("LightCount() = %d, want %d", gate.LightCount(), impl.MaxLightsPerCluster)
	}
	mustBeginFrame(t, gate, 1)
	page := mustBuild(t, gate)
	entries := entriesAt(t, page, coord(0, 0, 0))
	if len(entries) != impl.MaxLightsPerCluster {
		t.Fatalf("cluster entries = %d, want %d", len(entries), impl.MaxLightsPerCluster)
	}
	for i := 1; i < len(entries); i++ {
		if entries[i-1].ID >= entries[i].ID {
			t.Fatalf("entries are not strictly ascending at %d: %d >= %d", i, entries[i-1].ID, entries[i].ID)
		}
		if entries[i].Generation != 1 {
			t.Fatalf("entry %d generation = %d, want 1", entries[i].ID, entries[i].Generation)
		}
	}
	mustCommit(t, gate, page)
	lights, err := gate.ClusterLights(coord(0, 0, 0))
	if err != nil {
		t.Fatalf("ClusterLights() failed: %v", err)
	}
	if len(lights) != impl.MaxLightsPerCluster {
		t.Fatalf("committed cluster lights = %d, want %d", len(lights), impl.MaxLightsPerCluster)
	}
	if gate.Stats().OverflowRejected != 0 {
		t.Fatalf("OverflowRejected = %d, want 0 at the exact limit", gate.Stats().OverflowRejected)
	}
}

// Test 12
func TestClusterOverflowAt257Rejected(t *testing.T) {
	cfg := testConfig()
	cfg.MaxLights = 512
	gate := newGateWithCamera(t, cfg)
	for id := 1; id <= impl.MaxLightsPerCluster+1; id++ {
		mustAddLight(t, gate, testLight(uint32(id), -0.5, -0.5, 1.5, 0.05, 1))
	}
	mustBeginFrame(t, gate, 1)
	page, err := gate.Build()
	if !errors.Is(err, impl.ErrClusterOverflow) {
		t.Fatalf("Build() error = %v, want ErrClusterOverflow", err)
	}
	if page.FrameID != 0 {
		t.Fatalf("overflow build returned frame %d, want zero page", page.FrameID)
	}
	stats := gate.Stats()
	if stats.BuildsRejected != 1 || stats.OverflowRejected != 1 {
		t.Fatalf("stats after overflow = %+v, want one build and one overflow rejection", stats)
	}
	if _, ok := gate.CommittedPage(); ok {
		t.Fatal("an overflowing frame must not publish a page")
	}
	if _, ok := gate.CurrentFrame(); !ok {
		t.Fatal("the rejected frame must stay open for inspection or abandonment")
	}
	if _, err := gate.Build(); !errors.Is(err, impl.ErrClusterOverflow) {
		t.Fatalf("second overflow build error = %v, want ErrClusterOverflow", err)
	}
	if gate.Stats().OverflowRejected != 2 {
		t.Fatalf("OverflowRejected = %d, want 2", gate.Stats().OverflowRejected)
	}
	mustBeginFrame(t, gate, 2)
	if gate.Stats().FramesAbandoned != 1 {
		t.Fatalf("FramesAbandoned = %d, want 1", gate.Stats().FramesAbandoned)
	}
}

// Test 13
func TestCommitRejectsOutOfRangeIndex(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	mustAddLight(t, gate, testLight(10, 0.5, 0.5, 1.5, 0.1, 1))
	mustBeginFrame(t, gate, 1)
	page := mustBuild(t, gate)
	tampered := clonePage(page)
	entries := entriesAt(t, tampered, coord(1, 1, 0))
	entries[0].ID = impl.MaxLightCount + 1
	setEntries(&tampered, coord(1, 1, 0), entries)
	for i := 0; i < 100; i++ {
		if err := gate.CommitPage(tampered); !errors.Is(err, impl.ErrIndexOutOfRange) {
			t.Fatalf("attempt %d: error = %v, want ErrIndexOutOfRange", i, err)
		}
	}
	stats := gate.Stats()
	if stats.CommitsRejected != 100 || stats.OutOfRangeRejected != 100 {
		t.Fatalf("stats = %+v, want 100 out-of-range rejections", stats)
	}
	if _, ok := gate.CommittedPage(); ok {
		t.Fatal("a rejected page must not be committed")
	}
	mustCommit(t, gate, page)
}

// Test 14
func TestCommitRejectsMissedIntersectingLight(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	mustAddLight(t, gate, testLight(10, 0.5, 0.5, 1.5, 0.1, 1))
	mustAddLight(t, gate, testLight(20, 0.7, 0.5, 1.5, 0.1, 1))
	mustBeginFrame(t, gate, 1)
	page := mustBuild(t, gate)
	tampered := clonePage(page)
	entries := entriesAt(t, tampered, coord(1, 1, 0))
	if len(entries) != 2 {
		t.Fatalf("cluster entries = %d, want 2", len(entries))
	}
	setEntries(&tampered, coord(1, 1, 0), entries[:1])
	for i := 0; i < 100; i++ {
		if err := gate.CommitPage(tampered); !errors.Is(err, impl.ErrMissedLight) {
			t.Fatalf("attempt %d: error = %v, want ErrMissedLight", i, err)
		}
	}
	stats := gate.Stats()
	if stats.CommitsRejected != 100 || stats.MissedRejected != 100 {
		t.Fatalf("stats = %+v, want 100 missed-light rejections", stats)
	}
	if _, ok := gate.CommittedPage(); ok {
		t.Fatal("a page with a missed light must not be committed")
	}
	mustCommit(t, gate, page)
}

// Test 15
func TestCommitRejectsFalsePositiveLight(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	mustAddLight(t, gate, testLight(10, 0.5, 0.5, 1.5, 0.1, 1))
	mustAddLight(t, gate, testLight(20, -0.5, -0.5, 1.5, 0.1, 1))
	mustBeginFrame(t, gate, 1)
	page := mustBuild(t, gate)
	tampered := clonePage(page)
	entries := entriesAt(t, tampered, coord(1, 1, 0))
	entries = append(entries, impl.LightIndexEntry{ID: 20, Generation: 1})
	setEntries(&tampered, coord(1, 1, 0), entries)
	for i := 0; i < 100; i++ {
		if err := gate.CommitPage(tampered); !errors.Is(err, impl.ErrFalsePositive) {
			t.Fatalf("attempt %d: error = %v, want ErrFalsePositive", i, err)
		}
	}
	stats := gate.Stats()
	if stats.CommitsRejected != 100 || stats.FalsePositiveRejected != 100 {
		t.Fatalf("stats = %+v, want 100 false-positive rejections", stats)
	}
	if _, ok := gate.CommittedPage(); ok {
		t.Fatal("a page with a false-positive light must not be committed")
	}
	mustCommit(t, gate, page)
}

// Test 16
func TestCommitRejectsDuplicateAndUnsortedEntries(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	mustAddLight(t, gate, testLight(10, 0.5, 0.5, 1.5, 0.1, 1))
	mustAddLight(t, gate, testLight(20, 0.7, 0.5, 1.5, 0.1, 1))
	mustBeginFrame(t, gate, 1)
	page := mustBuild(t, gate)
	target := coord(1, 1, 0)
	original := entriesAt(t, page, target)
	if len(original) != 2 {
		t.Fatalf("cluster entries = %d, want 2", len(original))
	}
	duplicate := clonePage(page)
	dupEntries := []impl.LightIndexEntry{original[0], original[0], original[1]}
	setEntries(&duplicate, target, dupEntries)
	if err := gate.CommitPage(duplicate); !errors.Is(err, impl.ErrDuplicateLightIndex) {
		t.Fatalf("duplicate error = %v, want ErrDuplicateLightIndex", err)
	}
	unsorted := clonePage(page)
	setEntries(&unsorted, target, []impl.LightIndexEntry{original[1], original[0]})
	if err := gate.CommitPage(unsorted); !errors.Is(err, impl.ErrIndexOrder) {
		t.Fatalf("unsorted error = %v, want ErrIndexOrder", err)
	}
	wrongOrder := clonePage(page)
	wrongOrder.Clusters[0], wrongOrder.Clusters[1] = wrongOrder.Clusters[1], wrongOrder.Clusters[0]
	if err := gate.CommitPage(wrongOrder); !errors.Is(err, impl.ErrClusterOrder) {
		t.Fatalf("cluster order error = %v, want ErrClusterOrder", err)
	}
	if gate.Stats().OrderRejected != 3 {
		t.Fatalf("OrderRejected = %d, want 3", gate.Stats().OrderRejected)
	}
	if _, ok := gate.CommittedPage(); ok {
		t.Fatal("order-rejected pages must not be committed")
	}
	mustCommit(t, gate, page)
}

// Test 17
func TestCommitRejectsStaleEntryGeneration(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	mustAddLight(t, gate, testLight(10, 0.5, 0.5, 1.5, 0.1, 1))
	mustBeginFrame(t, gate, 1)
	page := mustBuild(t, gate)
	tampered := clonePage(page)
	entries := entriesAt(t, tampered, coord(1, 1, 0))
	entries[0].Generation = 2
	setEntries(&tampered, coord(1, 1, 0), entries)
	for i := 0; i < 100; i++ {
		if err := gate.CommitPage(tampered); !errors.Is(err, impl.ErrStaleLightGeneration) {
			t.Fatalf("attempt %d: error = %v, want ErrStaleLightGeneration", i, err)
		}
	}
	stats := gate.Stats()
	if stats.CommitsRejected != 100 || stats.StaleRejected != 100 {
		t.Fatalf("stats = %+v, want 100 stale-generation rejections", stats)
	}
	if _, ok := gate.CommittedPage(); ok {
		t.Fatal("a stale-generation page must not be committed")
	}
	mustCommit(t, gate, page)
}

// Test 18
func TestCommitRejectsStalePageLightEpoch(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	mustAddLight(t, gate, testLight(10, 0.5, 0.5, 1.5, 0.1, 1))
	mustBeginFrame(t, gate, 1)
	page := mustBuild(t, gate)
	if page.LightEpoch != 1 {
		t.Fatalf("page LightEpoch = %d, want 1", page.LightEpoch)
	}
	updated := testLight(10, 0.5, 0.5, 1.5, 0.2, 2)
	mustAddLight(t, gate, updated)
	if err := gate.CommitPage(page); !errors.Is(err, impl.ErrStaleLightGeneration) {
		t.Fatalf("stale page commit error = %v, want ErrStaleLightGeneration", err)
	}
	if _, err := gate.Build(); !errors.Is(err, impl.ErrStaleLightGeneration) {
		t.Fatalf("stale frame build error = %v, want ErrStaleLightGeneration", err)
	}
	if gate.Stats().StaleRejected != 1 || gate.Stats().BuildsRejected != 1 {
		t.Fatalf("stats = %+v, want one stale commit and one stale build", gate.Stats())
	}
	mustBeginFrame(t, gate, 2)
	next := mustBuild(t, gate)
	if next.LightEpoch != 2 {
		t.Fatalf("next page LightEpoch = %d, want 2", next.LightEpoch)
	}
	mustCommit(t, gate, next)
}

// Test 19
func TestCommitRejectsStaleCameraPage(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	mustAddLight(t, gate, testLight(10, 0.5, 0.5, 1.5, 0.1, 1))
	mustBeginFrame(t, gate, 1)
	page := mustBuild(t, gate)
	nextCamera := testCamera(2)
	nextCamera.Position.X = 0.25
	mustSetCamera(t, gate, nextCamera)
	if err := gate.CommitPage(page); !errors.Is(err, impl.ErrStaleCamera) {
		t.Fatalf("stale camera commit error = %v, want ErrStaleCamera", err)
	}
	if _, err := gate.Build(); !errors.Is(err, impl.ErrStaleCamera) {
		t.Fatalf("stale camera build error = %v, want ErrStaleCamera", err)
	}
	if gate.Stats().StaleRejected != 1 {
		t.Fatalf("StaleRejected = %d, want 1", gate.Stats().StaleRejected)
	}
	mustBeginFrame(t, gate, 2)
	nextPage := mustBuild(t, gate)
	if nextPage.CameraEpoch != 2 {
		t.Fatalf("next page CameraEpoch = %d, want 2", nextPage.CameraEpoch)
	}
	mustCommit(t, gate, nextPage)
}

// Test 20
func TestCommitRejectsWrongFrameAndIncompletePage(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	mustAddLight(t, gate, testLight(10, 0.5, 0.5, 1.5, 0.1, 1))
	mustBeginFrame(t, gate, 5)
	page := mustBuild(t, gate)
	wrongFrame := clonePage(page)
	wrongFrame.FrameID = 6
	if err := gate.CommitPage(wrongFrame); !errors.Is(err, impl.ErrFrameMismatch) {
		t.Fatalf("wrong-frame error = %v, want ErrFrameMismatch", err)
	}
	incomplete := clonePage(page)
	incomplete.Clusters = incomplete.Clusters[:len(incomplete.Clusters)-1]
	if err := gate.CommitPage(incomplete); !errors.Is(err, impl.ErrPageIncomplete) {
		t.Fatalf("incomplete-page error = %v, want ErrPageIncomplete", err)
	}
	empty := clonePage(page)
	empty.Clusters = nil
	if err := gate.CommitPage(empty); !errors.Is(err, impl.ErrPageIncomplete) {
		t.Fatalf("empty-page error = %v, want ErrPageIncomplete", err)
	}
	staleCamera := clonePage(page)
	staleCamera.CameraEpoch = 99
	if err := gate.CommitPage(staleCamera); !errors.Is(err, impl.ErrStaleCamera) {
		t.Fatalf("stale-camera header error = %v, want ErrStaleCamera", err)
	}
	staleLight := clonePage(page)
	staleLight.LightEpoch = 99
	if err := gate.CommitPage(staleLight); !errors.Is(err, impl.ErrStaleLightGeneration) {
		t.Fatalf("stale-light header error = %v, want ErrStaleLightGeneration", err)
	}
	stats := gate.Stats()
	if stats.CommitsRejected != 5 || stats.FrameRejected != 3 || stats.StaleRejected != 2 {
		t.Fatalf("stats = %+v, want 5 rejected, 3 frame, 2 stale", stats)
	}
	mustCommit(t, gate, page)
}

// Test 21
func TestCommitPublishesAndFrameCloses(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	mustAddLight(t, gate, testLight(10, 0.5, 0.5, 1.5, 0.1, 1))
	mustBeginFrame(t, gate, 1)
	page := mustBuild(t, gate)
	mustCommit(t, gate, page)
	committed, ok := gate.CommittedPage()
	if !ok || committed.FrameID != 1 {
		t.Fatalf("CommittedPage() = (%+v, %v), want frame 1", committed, ok)
	}
	if _, err := gate.Build(); !errors.Is(err, impl.ErrNoFrameOpen) {
		t.Fatalf("build after commit error = %v, want ErrNoFrameOpen", err)
	}
	if err := gate.CommitPage(page); !errors.Is(err, impl.ErrFrameCommitted) {
		t.Fatalf("second commit error = %v, want ErrFrameCommitted", err)
	}
	mustBeginFrame(t, gate, 2)
	if frameID, ok := gate.CurrentFrame(); !ok || frameID != 2 {
		t.Fatalf("CurrentFrame() = (%d, %v), want (2, true)", frameID, ok)
	}
	if err := gate.BeginFrame(1); !errors.Is(err, impl.ErrFrameOrder) {
		t.Fatalf("frame 1 reuse error = %v, want ErrFrameOrder", err)
	}
	stats := gate.Stats()
	if stats.FramesCommitted != 1 || stats.Commits != 1 || stats.FramesBegun != 2 {
		t.Fatalf("stats = %+v, want one commit and two begun frames", stats)
	}
}

// Test 22
func TestClusterLightsValidatesCoordAndPageState(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	if _, err := gate.ClusterLights(coord(0, 0, 0)); !errors.Is(err, impl.ErrNoCommittedPage) {
		t.Fatalf("lights before commit error = %v, want ErrNoCommittedPage", err)
	}
	mustAddLight(t, gate, testLight(10, 0.5, 0.5, 1.5, 0.1, 1))
	mustBeginFrame(t, gate, 1)
	page := mustBuild(t, gate)
	mustCommit(t, gate, page)
	empty, err := gate.ClusterLights(coord(0, 0, 0))
	if err != nil {
		t.Fatalf("ClusterLights(empty) failed: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("empty cluster lights = %v, want empty", empty)
	}
	entries, err := gate.ClusterEntries(coord(1, 1, 0))
	if err != nil {
		t.Fatalf("ClusterEntries() failed: %v", err)
	}
	if len(entries) != 1 || entries[0].ID != 10 || entries[0].Generation != 1 {
		t.Fatalf("ClusterEntries() = %+v, want light 10 generation 1", entries)
	}
	if _, err := gate.ClusterLights(coord(testTilesX, 0, 0)); !errors.Is(err, impl.ErrInvalidClusterCoord) {
		t.Fatalf("invalid coord error = %v, want ErrInvalidClusterCoord", err)
	}
	nextCamera := testCamera(2)
	nextCamera.Position.X = 0.1
	mustSetCamera(t, gate, nextCamera)
	if _, err := gate.ClusterLights(coord(1, 1, 0)); !errors.Is(err, impl.ErrStaleCamera) {
		t.Fatalf("camera-stale page error = %v, want ErrStaleCamera", err)
	}
	if _, ok := gate.CommittedPage(); !ok {
		t.Fatal("a camera change must not erase the last committed page")
	}

	lightGate := newGateWithCamera(t, testConfig())
	mustAddLight(t, lightGate, testLight(10, 0.5, 0.5, 1.5, 0.1, 1))
	mustBeginFrame(t, lightGate, 1)
	lightPage := mustBuild(t, lightGate)
	mustCommit(t, lightGate, lightPage)
	mustAddLight(t, lightGate, testLight(10, 0.5, 0.5, 1.5, 0.2, 2))
	if _, err := lightGate.ClusterLights(coord(1, 1, 0)); !errors.Is(err, impl.ErrStaleLightGeneration) {
		t.Fatalf("light-stale page error = %v, want ErrStaleLightGeneration", err)
	}
}

// Test 23
func TestConcurrentBuildAndCommit128Linearized(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	for id := uint32(1); id <= 8; id++ {
		mustAddLight(t, gate, testLight(id, 0.5, 0.5, 1.5, 0.1, 1))
	}
	mustBeginFrame(t, gate, 1)
	results := runConcurrent(t, 128, func(int) error {
		_, err := gate.BuildAndCommit()
		return err
	})
	success, rejected := 0, 0
	durations := make([]time.Duration, 0, len(results))
	for _, result := range results {
		durations = append(durations, result.elapsed)
		switch {
		case result.err == nil:
			success++
		case errors.Is(result.err, impl.ErrFrameCommitted) || errors.Is(result.err, impl.ErrNoFrameOpen):
			rejected++
		default:
			t.Fatalf("unexpected concurrent build error: %v", result.err)
		}
	}
	if success != 1 || rejected != 127 {
		t.Fatalf("success/rejected = (%d, %d), want (1, 127)", success, rejected)
	}
	stats := gate.Stats()
	if stats.Commits != 1 || stats.FramesCommitted != 1 {
		t.Fatalf("stats = %+v, want exactly one committed frame", stats)
	}
	if _, ok := gate.CommittedPage(); !ok {
		t.Fatal("the winning concurrent build must publish a page")
	}
	if got := p99(durations); got > impl.ClusterP99Budget {
		t.Fatalf("p99 build latency = %v, exceeds %v", got, impl.ClusterP99Budget)
	}
}

// Test 24
func TestConcurrentMixedValidInvalidCommits(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	mustAddLight(t, gate, testLight(10, 0.5, 0.5, 1.5, 0.1, 1))
	mustBeginFrame(t, gate, 1)
	valid := mustBuild(t, gate)
	tampered := clonePage(valid)
	target := coord(1, 1, 0)
	setEntries(&tampered, target, nil)
	if err := gate.CommitPage(clonePage(tampered)); !errors.Is(err, impl.ErrMissedLight) {
		t.Fatalf("pre-concurrency tampered page error = %v, want ErrMissedLight", err)
	}
	results := runConcurrent(t, 128, func(id int) error {
		if id%2 == 0 {
			return gate.CommitPage(clonePage(valid))
		}
		return gate.CommitPage(clonePage(tampered))
	})
	success, rejected := 0, 0
	durations := make([]time.Duration, 0, len(results))
	for _, result := range results {
		durations = append(durations, result.elapsed)
		switch {
		case result.err == nil:
			success++
		case errors.Is(result.err, impl.ErrMissedLight):
			rejected++
		case errors.Is(result.err, impl.ErrFrameCommitted) || errors.Is(result.err, impl.ErrNoFrameOpen):
			rejected++
		default:
			t.Fatalf("unexpected concurrent commit error: %v", result.err)
		}
	}
	if success != 1 || rejected != 127 {
		t.Fatalf("success/rejected = (%d, %d), want (1, 127)", success, rejected)
	}
	stats := gate.Stats()
	if stats.Commits != 1 || stats.FramesCommitted != 1 || stats.CommitsRejected != 128 {
		t.Fatalf("stats = %+v, want one commit and 128 rejections", stats)
	}
	if stats.MissedRejected < 1 {
		t.Fatalf("MissedRejected = %d, want at least 1", stats.MissedRejected)
	}
	if got := p99(durations); got > impl.ClusterP99Budget {
		t.Fatalf("p99 mixed commit latency = %v, exceeds %v", got, impl.ClusterP99Budget)
	}
}

// Test 25
func TestSnapshotRoundTripPreservesState(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	mustAddLight(t, gate, testLight(10, 0.5, 0.5, 1.5, 0.1, 1))
	mustAddLight(t, gate, testLight(20, -0.5, -0.5, 1.5, 0.1, 1))
	mustBeginFrame(t, gate, 1)
	page := mustBuild(t, gate)
	mustCommit(t, gate, page)
	snapshot := mustSnapshot(t, gate)
	generation := gate.SnapshotGeneration()
	pageBefore, ok := gate.CommittedPage()
	if !ok {
		t.Fatal("CommittedPage() must be present before snapshot")
	}
	lightsBefore, err := gate.ClusterLights(coord(1, 1, 0))
	if err != nil {
		t.Fatalf("ClusterLights() failed: %v", err)
	}

	restored := newGate(t, testConfig())
	if err := restored.Restore(snapshot); err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}
	if restored.SnapshotGeneration() != generation {
		t.Fatalf("SnapshotGeneration() = %d, want %d", restored.SnapshotGeneration(), generation)
	}
	pageAfter, ok := restored.CommittedPage()
	if !ok || !pageEqual(pageAfter, pageBefore) {
		t.Fatalf("restored page = (%+v, %v), want the original page", pageAfter, ok)
	}
	lightsAfter, err := restored.ClusterLights(coord(1, 1, 0))
	if err != nil {
		t.Fatalf("restored ClusterLights() failed: %v", err)
	}
	if !reflect.DeepEqual(lightsAfter, lightsBefore) {
		t.Fatalf("restored lights = %v, want %v", lightsAfter, lightsBefore)
	}
	if restored.CameraEpoch() != 1 || restored.LightEpoch() != 2 {
		t.Fatalf("restored epochs = (%d, %d), want (1, 2)", restored.CameraEpoch(), restored.LightEpoch())
	}
	if restored.Stats().SnapshotRestores != 1 {
		t.Fatalf("SnapshotRestores = %d, want 1", restored.Stats().SnapshotRestores)
	}
	mustBeginFrame(t, restored, 2)
	next := mustBuild(t, restored)
	if next.FrameID != 2 {
		t.Fatalf("frame after restore = %d, want 2", next.FrameID)
	}
	mustCommit(t, restored, next)
}

// Test 26
func TestSnapshotRestoreFailureAtomic(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	mustAddLight(t, gate, testLight(10, 0.5, 0.5, 1.5, 0.1, 1))
	mustBeginFrame(t, gate, 1)
	page := mustBuild(t, gate)
	mustCommit(t, gate, page)
	snapshot := mustSnapshot(t, gate)
	pageBefore, ok := gate.CommittedPage()
	if !ok {
		t.Fatal("CommittedPage() must be present before corruption tests")
	}
	lightsBefore, err := gate.ClusterLights(coord(1, 1, 0))
	if err != nil {
		t.Fatalf("ClusterLights() failed: %v", err)
	}
	cameraEpochBefore := gate.CameraEpoch()
	lightEpochBefore := gate.LightEpoch()
	statsBefore := gate.Stats()
	corruptions := [][]byte{
		nil,
		{},
		[]byte("not a snapshot"),
		snapshot[:len(snapshot)/2],
		flipped(snapshot, 0),
		flipped(snapshot, len(snapshot)/4),
		flipped(snapshot, len(snapshot)/2),
		flipped(snapshot, len(snapshot)-1),
		append(append([]byte(nil), snapshot...), []byte("trailing-garbage")...),
	}
	for i, corrupt := range corruptions {
		if err := gate.Restore(corrupt); err == nil {
			t.Fatalf("corruption %d: Restore() accepted a damaged snapshot", i)
		}
		pageAfter, ok := gate.CommittedPage()
		if !ok || !pageEqual(pageAfter, pageBefore) {
			t.Fatalf("corruption %d: committed page changed", i)
		}
		lightsAfter, err := gate.ClusterLights(coord(1, 1, 0))
		if err != nil || !reflect.DeepEqual(lightsAfter, lightsBefore) {
			t.Fatalf("corruption %d: committed lights changed: %v %v", i, lightsAfter, err)
		}
		if gate.CameraEpoch() != cameraEpochBefore || gate.LightEpoch() != lightEpochBefore {
			t.Fatalf("corruption %d: epochs changed to (%d, %d)", i, gate.CameraEpoch(), gate.LightEpoch())
		}
		stats := gate.Stats()
		if stats.FramesCommitted != statsBefore.FramesCommitted ||
			stats.Commits != statsBefore.Commits ||
			stats.CommitsRejected != statsBefore.CommitsRejected ||
			stats.SnapshotRestores != statsBefore.SnapshotRestores {
			t.Fatalf("corruption %d: state counters changed: %+v", i, stats)
		}
	}
	if gate.Stats().SnapshotFailures != len(corruptions) {
		t.Fatalf("SnapshotFailures = %d, want %d", gate.Stats().SnapshotFailures, len(corruptions))
	}
	if err := gate.Restore(snapshot); err != nil {
		t.Fatalf("valid restore after corruption tests failed: %v", err)
	}
}

// Test 27
func TestSnapshotStaleGenerationRejected(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	mustAddLight(t, gate, testLight(10, 0.5, 0.5, 1.5, 0.1, 1))
	mustBeginFrame(t, gate, 1)
	firstPage := mustBuild(t, gate)
	mustCommit(t, gate, firstPage)
	firstSnapshot := mustSnapshot(t, gate)
	firstGeneration := gate.SnapshotGeneration()

	mustAddLight(t, gate, testLight(10, 0.5, 0.5, 1.5, 0.2, 2))
	mustBeginFrame(t, gate, 2)
	secondPage := mustBuild(t, gate)
	mustCommit(t, gate, secondPage)
	secondSnapshot := mustSnapshot(t, gate)
	secondGeneration := gate.SnapshotGeneration()
	if secondGeneration <= firstGeneration {
		t.Fatalf("snapshot generation did not advance: %d", secondGeneration)
	}
	if err := gate.Restore(firstSnapshot); !errors.Is(err, impl.ErrSnapshotStale) {
		t.Fatalf("stale snapshot error = %v, want ErrSnapshotStale", err)
	}
	current, ok := gate.CommittedPage()
	if !ok || !pageEqual(current, secondPage) {
		t.Fatal("a stale restore must not roll back the current page")
	}
	if err := gate.Restore(secondSnapshot); err != nil {
		t.Fatalf("current snapshot restore failed: %v", err)
	}
	foreignConfig := testConfig()
	foreignConfig.TilesX = 3
	foreignConfig.TilesY = 3
	foreign := newGate(t, foreignConfig)
	if err := foreign.Restore(secondSnapshot); !errors.Is(err, impl.ErrConfigMismatch) {
		t.Fatalf("foreign snapshot error = %v, want ErrConfigMismatch", err)
	}
	if _, ok := foreign.CommittedPage(); ok {
		t.Fatal("a config-mismatched restore must not populate the gate")
	}
	if foreign.LightCount() != 0 {
		t.Fatalf("foreign gate light count = %d, want 0", foreign.LightCount())
	}
}

// Test 28
func TestRejectionRate100PercentUnderRepeatedTamper(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	mustAddLight(t, gate, testLight(10, 0.5, 0.5, 1.5, 0.1, 1))
	mustAddLight(t, gate, testLight(20, 0.7, 0.5, 1.5, 0.1, 1))
	mustAddLight(t, gate, testLight(30, -0.5, -0.5, 1.5, 0.1, 1))
	mustBeginFrame(t, gate, 1)
	valid := mustBuild(t, gate)
	target := coord(1, 1, 0)
	original := entriesAt(t, valid, target)
	if len(original) != 2 {
		t.Fatalf("cluster entries = %d, want 2", len(original))
	}
	outOfRange := clonePage(valid)
	outRangeEntries := append([]impl.LightIndexEntry(nil), original...)
	outRangeEntries[0].ID = impl.MaxLightCount + 1
	setEntries(&outOfRange, target, outRangeEntries)
	missed := clonePage(valid)
	setEntries(&missed, target, original[:1])
	falsePositive := clonePage(valid)
	falseEntries := append([]impl.LightIndexEntry(nil), original...)
	falseEntries = append(falseEntries, impl.LightIndexEntry{ID: 30, Generation: 1})
	setEntries(&falsePositive, target, falseEntries)
	stale := clonePage(valid)
	staleEntries := append([]impl.LightIndexEntry(nil), original...)
	staleEntries[0].Generation = 2
	setEntries(&stale, target, staleEntries)
	duplicate := clonePage(valid)
	dupEntries := []impl.LightIndexEntry{original[0], original[0], original[1]}
	setEntries(&duplicate, target, dupEntries)
	variants := []impl.ClusterIndexPage{outOfRange, missed, falsePositive, stale, duplicate}
	for i := 0; i < 100; i++ {
		if err := gate.CommitPage(variants[i%len(variants)]); err == nil {
			t.Fatalf("tamper iteration %d was accepted", i)
		}
	}
	stats := gate.Stats()
	if stats.CommitsRejected != 100 {
		t.Fatalf("CommitsRejected = %d, want 100", stats.CommitsRejected)
	}
	if stats.OutOfRangeRejected != 20 || stats.MissedRejected != 20 || stats.FalsePositiveRejected != 20 ||
		stats.StaleRejected != 20 || stats.OrderRejected != 20 {
		t.Fatalf("rejection counters = %+v, want 20 of each class", stats)
	}
	if _, ok := gate.CommittedPage(); ok {
		t.Fatal("no tampered page may be committed")
	}
	mustCommit(t, gate, valid)
}

// Test 29
func TestBoundaryTangencyAndGridEdges(t *testing.T) {
	gate := newGateWithCamera(t, testConfig())
	mustAddLight(t, gate, testLight(10, 0.2, -0.5, 1.5, 0.2, 1))
	mustAddLight(t, gate, testLight(20, -0.2, -0.5, 1.5, 0.2, 1))
	mustAddLight(t, gate, testLight(30, 0.5, 0.5, 1.0, 0.1, 1))
	mustAddLight(t, gate, testLight(40, 0.5, 0.5, 17.0, 0.1, 1))
	mustAddLight(t, gate, testLight(50, 0.5, 0.5, 0.5, 0.1, 1))
	mustAddLight(t, gate, testLight(60, 0.5, 0.5, 17.5, 0.1, 1))
	mustAddLight(t, gate, testLight(70, -10, 0.5, 1.5, 0.1, 1))
	mustBeginFrame(t, gate, 1)
	page := mustBuild(t, gate)
	if ids := entriesByID(entriesAt(t, page, coord(0, 0, 0))); !reflect.DeepEqual(ids, []uint32{10, 20}) {
		t.Fatalf("tile (0,0) slice 0 ids = %v, want [10 20]", ids)
	}
	if ids := entriesByID(entriesAt(t, page, coord(1, 0, 0))); !reflect.DeepEqual(ids, []uint32{10, 20}) {
		t.Fatalf("tile (1,0) slice 0 ids = %v, want [10 20]", ids)
	}
	if ids := entriesByID(entriesAt(t, page, coord(1, 1, 0))); !reflect.DeepEqual(ids, []uint32{30}) {
		t.Fatalf("tile (1,1) slice 0 ids = %v, want [30]", ids)
	}
	if ids := entriesByID(entriesAt(t, page, coord(1, 1, 15))); !reflect.DeepEqual(ids, []uint32{40}) {
		t.Fatalf("tile (1,1) slice 15 ids = %v, want [40]", ids)
	}
	seen := map[uint32]bool{}
	for _, id := range allEntryIDs(page) {
		seen[id] = true
	}
	for _, absent := range []uint32{50, 60, 70} {
		if seen[absent] {
			t.Fatalf("out-of-grid light %d was culled", absent)
		}
	}
	for slice := 0; slice < impl.DepthSliceCount; slice++ {
		for tileY := 0; tileY < testTilesY; tileY++ {
			for tileX := 0; tileX < testTilesX; tileX++ {
				bounds := mustBounds(t, gate, coord(tileX, tileY, slice))
				if bounds.Min.X > bounds.Max.X || bounds.Min.Y > bounds.Max.Y || bounds.Min.Z > bounds.Max.Z {
					t.Fatalf("invalid bounds at (%d,%d,%d): %+v", tileX, tileY, slice, bounds)
				}
			}
		}
	}
	mustCommit(t, gate, page)
}

// Test 30
func TestBuildP99WithinFiveMilliseconds(t *testing.T) {
	cfg := testConfig()
	cfg.TilesX = 8
	cfg.TilesY = 8
	cfg.MaxLights = 256
	gate := newGateWithCamera(t, cfg)
	id := uint32(1)
	for z := 0; z < 4; z++ {
		for y := 0; y < 4; y++ {
			for x := 0; x < 4; x++ {
				mustAddLight(t, gate, testLight(id, float64(x)-1.5, float64(y)-1.5, 2+float64(z)*3, 1, 1))
				id++
			}
		}
	}
	durations := make([]time.Duration, 0, 128)
	for frame := uint64(1); frame <= 128; frame++ {
		begin := time.Now()
		mustBeginFrame(t, gate, frame)
		page := mustBuild(t, gate)
		mustCommit(t, gate, page)
		durations = append(durations, time.Since(begin))
	}
	if got := p99(durations); got > impl.ClusterP99Budget {
		t.Fatalf("p99 frame build latency = %v, exceeds %v", got, impl.ClusterP99Budget)
	}
	stats := gate.Stats()
	if stats.FramesCommitted != 128 || stats.Builds != 128 || stats.Commits != 128 {
		t.Fatalf("stats = %+v, want 128 committed frames", stats)
	}
	if stats.OverflowRejected != 0 {
		t.Fatalf("OverflowRejected = %d, want 0", stats.OverflowRejected)
	}
}
