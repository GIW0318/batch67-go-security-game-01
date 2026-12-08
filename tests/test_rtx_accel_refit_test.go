package task

import (
	"errors"
	"math"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-render-01"
)

func smallTri(id string, x, y, z float64) impl.Triangle {
	return impl.Triangle{
		ID: id,
		V0: impl.Vec3{X: x, Y: y, Z: z},
		V1: impl.Vec3{X: x + 0.4, Y: y, Z: z},
		V2: impl.Vec3{X: x, Y: y + 0.4, Z: z},
	}
}

func newAccel(cfg impl.RefitConfig) *impl.RtxAccelRefit {
	return impl.NewRtxAccelRefit(cfg)
}

func defaultConfig() impl.RefitConfig {
	return impl.RefitConfig{
		MaxLeafSize:     2,
		BinCount:        2,
		MaxDepth:        8,
		MaxTriangles:    32,
		RefitNodeBudget: 128,
		RebinPrimBudget: 128,
	}
}

func addTri(t *testing.T, a *impl.RtxAccelRefit, tri impl.Triangle) {
	t.Helper()
	if err := a.AddTriangle(tri); err != nil {
		t.Fatalf("AddTriangle(%q) failed: %v", tri.ID, err)
	}
}

func buildScene(t *testing.T, a *impl.RtxAccelRefit) impl.RefitResult {
	t.Helper()
	result, err := a.Build()
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	return result
}

func TestAddTriangleValidation(t *testing.T) {
	a := newAccel(defaultConfig())
	if err := a.AddTriangle(impl.Triangle{ID: " "}); !errors.Is(err, impl.ErrInvalidTriangle) {
		t.Fatalf("blank id error = %v, want ErrInvalidTriangle", err)
	}
	nan := smallTri("nan", 0, 0, 0)
	nan.V1.Z = math.NaN()
	if err := a.AddTriangle(nan); !errors.Is(err, impl.ErrInvalidTriangle) {
		t.Fatalf("non finite vertex error = %v, want ErrInvalidTriangle", err)
	}
	flat := impl.Triangle{ID: "flat", V0: impl.Vec3{}, V1: impl.Vec3{X: 1}, V2: impl.Vec3{X: 2}}
	if err := a.AddTriangle(flat); !errors.Is(err, impl.ErrInvalidTriangle) {
		t.Fatalf("zero area error = %v, want ErrInvalidTriangle", err)
	}
	addTri(t, a, smallTri("ok", 0, 0, 0))
	if err := a.AddTriangle(smallTri("ok", 1, 0, 0)); !errors.Is(err, impl.ErrDuplicateTriangle) {
		t.Fatalf("duplicate id error = %v, want ErrDuplicateTriangle", err)
	}
	if got := a.RejectedCount(); got != 4 {
		t.Fatalf("RejectedCount = %d, want 4", got)
	}
	if got := a.Stats().Triangles; got != 1 {
		t.Fatalf("registered triangles = %d, want 1", got)
	}
}

func TestSceneFullCap(t *testing.T) {
	cfg := defaultConfig()
	cfg.MaxTriangles = 2
	a := newAccel(cfg)
	addTri(t, a, smallTri("a", 0, 0, 0))
	addTri(t, a, smallTri("b", 2, 0, 0))
	if err := a.AddTriangle(smallTri("c", 4, 0, 0)); !errors.Is(err, impl.ErrSceneFull) {
		t.Fatalf("over cap error = %v, want ErrSceneFull", err)
	}
	if got := a.Stats().Triangles; got != 2 {
		t.Fatalf("registered triangles = %d, want 2", got)
	}
	if got := a.RejectedCount(); got != 1 {
		t.Fatalf("RejectedCount = %d, want 1", got)
	}
}

func TestBuildEmptyScene(t *testing.T) {
	a := newAccel(defaultConfig())
	if _, err := a.Build(); !errors.Is(err, impl.ErrEmptyScene) {
		t.Fatalf("empty build error = %v, want ErrEmptyScene", err)
	}
	if got := a.NodeCount(); got != 0 {
		t.Fatalf("NodeCount = %d, want 0", got)
	}
	if got := a.Generation(); got != 0 {
		t.Fatalf("Generation = %d, want 0", got)
	}
	if _, err := a.IntersectAll(impl.Vec3{Z: 5}, impl.Vec3{Z: -1}); !errors.Is(err, impl.ErrNotBuilt) {
		t.Fatalf("query before build error = %v, want ErrNotBuilt", err)
	}
	if a.Stats().Available {
		t.Fatalf("empty accelerator reports Available")
	}
}

func TestBuildBoundsAndLeafOrder(t *testing.T) {
	cfg := defaultConfig()
	cfg.MaxLeafSize = 4
	a := newAccel(cfg)
	addTri(t, a, smallTri("c", 0, 1, 0))
	addTri(t, a, smallTri("a", 0, 0, 0))
	addTri(t, a, smallTri("d", 1, 1, 0))
	addTri(t, a, smallTri("b", 1, 0, 0))
	buildScene(t, a)
	if got := a.NodeCount(); got != 1 {
		t.Fatalf("NodeCount = %d, want a single leaf", got)
	}
	node := a.Nodes()[0]
	if !node.IsLeaf || node.TriCount != 4 {
		t.Fatalf("root = %+v, want a leaf with four triangles", node)
	}
	if node.Bounds.Min != (impl.Vec3{X: 0, Y: 0, Z: 0}) || node.Bounds.Max != (impl.Vec3{X: 1.4, Y: 1.4, Z: 0}) {
		t.Fatalf("root bounds = %+v, want the exact triangle union", node.Bounds)
	}
	ids, err := a.LeafTriangles(0)
	if err != nil {
		t.Fatalf("LeafTriangles failed: %v", err)
	}
	if want := []string{"a", "b", "c", "d"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("leaf triangles = %v, want %v", ids, want)
	}
	if _, err := a.LeafTriangles(3); !errors.Is(err, impl.ErrNodeNotFound) {
		t.Fatalf("unknown node error = %v, want ErrNodeNotFound", err)
	}
}

func TestBuildDeterministicAcrossInsertionOrder(t *testing.T) {
	cfg := defaultConfig()
	cfg.MaxLeafSize = 1
	cfg.BinCount = 2
	left := newAccel(cfg)
	right := newAccel(cfg)
	order := []impl.Triangle{
		smallTri("a", 0, 0, 0),
		smallTri("b", 3, 0, 0),
		smallTri("c", 9, 0, 0),
		smallTri("d", 12, 0, 0),
	}
	for _, tri := range order {
		addTri(t, left, tri)
	}
	for i := len(order) - 1; i >= 0; i-- {
		addTri(t, right, order[i])
	}
	buildScene(t, left)
	buildScene(t, right)
	if left.NodeCount() != right.NodeCount() {
		t.Fatalf("node count %d != %d", left.NodeCount(), right.NodeCount())
	}
	if !reflect.DeepEqual(left.Nodes(), right.Nodes()) {
		t.Fatalf("node tables differ for the same triangle set")
	}
	for index := range left.Nodes() {
		leftIDs, err := left.LeafTriangles(index)
		if err != nil {
			continue
		}
		rightIDs, err := right.LeafTriangles(index)
		if err != nil {
			t.Fatalf("right LeafTriangles(%d) failed: %v", index, err)
		}
		if !reflect.DeepEqual(leftIDs, rightIDs) {
			t.Fatalf("leaf %d membership differs: %v vs %v", index, leftIDs, rightIDs)
		}
	}
}

func TestLeafSizeRespected(t *testing.T) {
	cfg := defaultConfig()
	cfg.MaxLeafSize = 2
	a := newAccel(cfg)
	for i := 0; i < 5; i++ {
		addTri(t, a, smallTri(string(rune('a'+i)), float64(i)*2, 0, 0))
	}
	buildScene(t, a)
	total := 0
	leaves := 0
	for _, node := range a.Nodes() {
		if !node.IsLeaf {
			continue
		}
		leaves++
		if node.TriCount <= 0 || node.TriCount > 2 {
			t.Fatalf("leaf %d holds %d triangles, want 1..2", node.Index, node.TriCount)
		}
		total += node.TriCount
	}
	if leaves < 3 || total != 5 {
		t.Fatalf("leaves = %d, triangles = %d, want at least 3 leaves covering 5", leaves, total)
	}
}

func TestLongestAxisSplit(t *testing.T) {
	cfg := defaultConfig()
	cfg.MaxLeafSize = 2
	cfg.BinCount = 4
	a := newAccel(cfg)
	for i := 0; i < 4; i++ {
		addTri(t, a, smallTri(string(rune('a'+i)), float64(i), 0, 0))
	}
	buildScene(t, a)
	root := a.Nodes()[0]
	if root.IsLeaf {
		t.Fatalf("root is a leaf for a four triangle scene")
	}
	left, right, err := a.Children(0)
	if err != nil {
		t.Fatalf("Children failed: %v", err)
	}
	leftNode, rightNode := a.Nodes()[left], a.Nodes()[right]
	if leftNode.Bounds.Max.X > rightNode.Bounds.Min.X {
		t.Fatalf("split is not perpendicular to the longest axis: left max %v right min %v",
			leftNode.Bounds.Max, rightNode.Bounds.Min)
	}
	if _, _, err := a.Children(left); !errors.Is(err, impl.ErrNodeNotFound) {
		t.Fatalf("children of leaf error = %v, want ErrNodeNotFound", err)
	}
}

func TestMaxDepthLimit(t *testing.T) {
	cfg := defaultConfig()
	cfg.MaxLeafSize = 1
	cfg.BinCount = 2
	cfg.MaxDepth = 1
	a := newAccel(cfg)
	for i := 0; i < 4; i++ {
		addTri(t, a, smallTri(string(rune('a'+i)), float64(i)*3, 0, 0))
	}
	if _, err := a.Build(); !errors.Is(err, impl.ErrDepthLimit) {
		t.Fatalf("deep build error = %v, want ErrDepthLimit", err)
	}
	if got := a.NodeCount(); got != 0 {
		t.Fatalf("NodeCount = %d, want no published node", got)
	}
	if got := a.Generation(); got != 0 {
		t.Fatalf("Generation = %d, want 0", got)
	}
	if _, err := a.IntersectAll(impl.Vec3{Z: 5}, impl.Vec3{Z: -1}); !errors.Is(err, impl.ErrNotBuilt) {
		t.Fatalf("query after failed build error = %v, want ErrNotBuilt", err)
	}
}

func TestMoveTriangleValidationAndDirty(t *testing.T) {
	cfg := defaultConfig()
	cfg.MaxLeafSize = 3
	a := newAccel(cfg)
	for i := 0; i < 6; i++ {
		addTri(t, a, smallTri(string(rune('a'+i)), float64(i%3)*2+float64(i/3)*100, 0, 0))
	}
	buildScene(t, a)
	if err := a.MoveTriangle("ghost", impl.Vec3{}, impl.Vec3{X: 1}, impl.Vec3{Y: 1}); !errors.Is(err, impl.ErrTriangleNotFound) {
		t.Fatalf("unknown move error = %v, want ErrTriangleNotFound", err)
	}
	if err := a.MoveTriangle("a", impl.Vec3{Z: math.Inf(1)}, impl.Vec3{X: 1}, impl.Vec3{Y: 1}); !errors.Is(err, impl.ErrInvalidTriangle) {
		t.Fatalf("non finite move error = %v, want ErrInvalidTriangle", err)
	}
	if got := a.Stats().DirtyLeaves; got != 0 {
		t.Fatalf("dirty leaves after rejected moves = %d, want 0", got)
	}
	if err := a.MoveTriangle("a", impl.Vec3{X: 5}, impl.Vec3{X: 5.4}, impl.Vec3{X: 5, Y: 0.4}); err != nil {
		t.Fatalf("valid move failed: %v", err)
	}
	if got := a.Stats().DirtyLeaves; got != 1 {
		t.Fatalf("dirty leaves = %d, want 1", got)
	}
	if err := a.MoveTriangle("b", impl.Vec3{X: 2, Y: 0, Z: 2.5}, impl.Vec3{X: 2.4, Y: 0, Z: 2.5}, impl.Vec3{X: 2, Y: 0.4, Z: 2.5}); err != nil {
		t.Fatalf("second valid move failed: %v", err)
	}
	if got := a.Stats().DirtyLeaves; got != 1 {
		t.Fatalf("dirty leaves after moving a second member = %d, want still 1", got)
	}
	if err := a.MoveTriangle("d", impl.Vec3{X: 100, Y: 0, Z: 2.5}, impl.Vec3{X: 100.4, Y: 0, Z: 2.5}, impl.Vec3{X: 100, Y: 0.4, Z: 2.5}); err != nil {
		t.Fatalf("third valid move failed: %v", err)
	}
	if got := a.Stats().DirtyLeaves; got != 2 {
		t.Fatalf("dirty leaves = %d, want 2", got)
	}
}

func TestRefitPublishesNewGeneration(t *testing.T) {
	cfg := defaultConfig()
	cfg.MaxLeafSize = 3
	a := newAccel(cfg)
	for i := 0; i < 6; i++ {
		addTri(t, a, smallTri(string(rune('a'+i)), float64(i%3)*2+float64(i/3)*100, 0, 0))
	}
	first := buildScene(t, a)
	if first.Generation != 1 || first.Rebinned != 6 {
		t.Fatalf("build result = %+v, want generation 1 with 6 binned triangles", first)
	}
	if err := a.MoveTriangle("a", impl.Vec3{X: 0, Y: 0, Z: 5}, impl.Vec3{X: 0.4, Y: 0, Z: 5}, impl.Vec3{X: 0, Y: 0.4, Z: 5}); err != nil {
		t.Fatalf("move failed: %v", err)
	}
	result, err := a.Refit()
	if err != nil {
		t.Fatalf("Refit failed: %v", err)
	}
	if result.Generation != 2 || result.Rebinned != 3 {
		t.Fatalf("refit result = %+v, want generation 2 with 3 rebinned triangles", result)
	}
	if got := a.Stats().DirtyLeaves; got != 0 {
		t.Fatalf("dirty leaves after refit = %d, want 0", got)
	}
	if _, err := a.Refit(); !errors.Is(err, impl.ErrNoDirtyWork) {
		t.Fatalf("idle refit error = %v, want ErrNoDirtyWork", err)
	}
	if got := a.Generation(); got != 2 {
		t.Fatalf("generation = %d, want 2", got)
	}
}

func TestRefitNodeBudgetFailsClosed(t *testing.T) {
	cfg := defaultConfig()
	cfg.MaxLeafSize = 3
	cfg.BinCount = 2
	cfg.RefitNodeBudget = 2
	a := newAccel(cfg)
	for i := 0; i < 6; i++ {
		addTri(t, a, smallTri(string(rune('a'+i)), float64(i%3)*2+float64(i/3)*100, 0, 0))
	}
	buildScene(t, a)
	if err := a.MoveTriangle("a", impl.Vec3{X: 0, Y: 0, Z: 3}, impl.Vec3{X: 0.4, Y: 0, Z: 3}, impl.Vec3{X: 0, Y: 0.4, Z: 3}); err != nil {
		t.Fatalf("move failed: %v", err)
	}
	if err := a.MoveTriangle("d", impl.Vec3{X: 100, Y: 0, Z: 3}, impl.Vec3{X: 100.4, Y: 0, Z: 3}, impl.Vec3{X: 100, Y: 0.4, Z: 3}); err != nil {
		t.Fatalf("move failed: %v", err)
	}
	if _, err := a.Refit(); !errors.Is(err, impl.ErrBudgetExceeded) {
		t.Fatalf("over budget refit error = %v, want ErrBudgetExceeded", err)
	}
	if a.Stats().Available {
		t.Fatalf("over budget refit left the structure available")
	}
	if got := a.Generation(); got != 1 {
		t.Fatalf("generation = %d, want the published generation 1", got)
	}
	if _, err := a.IntersectAll(impl.Vec3{X: 0.1, Y: 0.1, Z: 5}, impl.Vec3{Z: -1}); !errors.Is(err, impl.ErrStructureUnavailable) {
		t.Fatalf("query on unavailable structure error = %v, want ErrStructureUnavailable", err)
	}
	if _, err := a.Build(); err != nil {
		t.Fatalf("rebuild failed: %v", err)
	}
	if !a.Stats().Available {
		t.Fatalf("rebuild left the structure unavailable")
	}
	if hits, err := a.IntersectAll(impl.Vec3{X: 0.1, Y: 0.1, Z: 5}, impl.Vec3{Z: -1}); err != nil || len(hits) != 1 {
		t.Fatalf("query after rebuild = %v/%v, want one hit", hits, err)
	}
}

func TestRebinPrimBudgetFailsClosed(t *testing.T) {
	cfg := defaultConfig()
	cfg.MaxLeafSize = 3
	cfg.BinCount = 2
	cfg.RebinPrimBudget = 2
	a := newAccel(cfg)
	for i := 0; i < 6; i++ {
		addTri(t, a, smallTri(string(rune('a'+i)), float64(i%3)*2+float64(i/3)*100, 0, 0))
	}
	buildScene(t, a)
	if err := a.MoveTriangle("a", impl.Vec3{X: 0, Y: 0, Z: 3}, impl.Vec3{X: 0.4, Y: 0, Z: 3}, impl.Vec3{X: 0, Y: 0.4, Z: 3}); err != nil {
		t.Fatalf("move failed: %v", err)
	}
	if _, err := a.Refit(); !errors.Is(err, impl.ErrBudgetExceeded) {
		t.Fatalf("over rebin budget error = %v, want ErrBudgetExceeded", err)
	}
	if a.Available() {
		t.Fatalf("over rebin budget left the structure available")
	}
}

func TestAccelMatchesLinearAfterMoves(t *testing.T) {
	cfg := defaultConfig()
	cfg.MaxLeafSize = 2
	cfg.BinCount = 2
	a := newAccel(cfg)
	addTri(t, a, smallTri("low", 0, 0, 0))
	addTri(t, a, smallTri("high", 0, 0, 2))
	addTri(t, a, smallTri("far", 6, 6, 0))
	buildScene(t, a)
	origin := impl.Vec3{X: 0.1, Y: 0.1, Z: 5}
	direction := impl.Vec3{Z: -1}
	hits, err := a.IntersectAll(origin, direction)
	if err != nil {
		t.Fatalf("IntersectAll failed: %v", err)
	}
	want := []impl.Hit{{TriangleID: "high", T: 3}, {TriangleID: "low", T: 5}}
	if len(hits) != 2 || hits[0].TriangleID != "high" || hits[1].TriangleID != "low" {
		t.Fatalf("hits = %+v, want high then low", hits)
	}
	if math.Abs(hits[0].T-want[0].T) > 1e-9 || math.Abs(hits[1].T-want[1].T) > 1e-9 {
		t.Fatalf("hit distances = %+v, want %+v", hits, want)
	}
	if err := a.MoveTriangle("low", impl.Vec3{X: 0, Y: 0, Z: 4}, impl.Vec3{X: 0.4, Y: 0, Z: 4}, impl.Vec3{X: 0, Y: 0.4, Z: 4}); err != nil {
		t.Fatalf("move failed: %v", err)
	}
	if _, err := a.Refit(); err != nil {
		t.Fatalf("Refit failed: %v", err)
	}
	accelHits, err := a.IntersectAll(origin, direction)
	if err != nil {
		t.Fatalf("IntersectAll failed: %v", err)
	}
	linearHits := a.IntersectLinearAll(origin, direction)
	if !reflect.DeepEqual(accelHits, linearHits) {
		t.Fatalf("accel hits %+v differ from linear %+v", accelHits, linearHits)
	}
	if len(accelHits) != 2 || accelHits[0].TriangleID != "low" || accelHits[0].T != 1 {
		t.Fatalf("hits after move = %+v, want low at distance 1 first", accelHits)
	}
	side, err := a.IntersectAll(impl.Vec3{X: 6.1, Y: 6.1, Z: 5}, impl.Vec3{Z: -1})
	if err != nil {
		t.Fatalf("side query failed: %v", err)
	}
	if len(side) != 1 || side[0].TriangleID != "far" {
		t.Fatalf("side hits = %+v, want only far", side)
	}
	if !reflect.DeepEqual(side, a.IntersectLinearAll(impl.Vec3{X: 6.1, Y: 6.1, Z: 5}, impl.Vec3{Z: -1})) {
		t.Fatalf("side query disagrees with the linear reference")
	}
}

func TestSnapshotRestoreKeepsDirtyLeaves(t *testing.T) {
	cfg := defaultConfig()
	cfg.MaxLeafSize = 3
	a := newAccel(cfg)
	for i := 0; i < 6; i++ {
		addTri(t, a, smallTri(string(rune('a'+i)), float64(i%3)*2+float64(i/3)*100, 0, 0))
	}
	buildScene(t, a)
	if err := a.MoveTriangle("a", impl.Vec3{X: 0, Y: 0, Z: 6}, impl.Vec3{X: 0.4, Y: 0, Z: 6}, impl.Vec3{X: 0, Y: 0.4, Z: 6}); err != nil {
		t.Fatalf("move failed: %v", err)
	}
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newAccel(defaultConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Generation() != a.Generation() {
		t.Fatalf("generation %d != %d", restored.Generation(), a.Generation())
	}
	if restored.Stats().DirtyLeaves != 1 {
		t.Fatalf("dirty leaves after restore = %d, want 1", restored.Stats().DirtyLeaves)
	}
	if !reflect.DeepEqual(restored.Nodes(), a.Nodes()) {
		t.Fatalf("restored node table differs")
	}
	before := restored.Stats()
	if err := restored.Restore([]byte("not a snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if after := restored.Stats(); after != before {
		t.Fatalf("stats after bad restore = %+v, want %+v", after, before)
	}
	result, err := restored.Refit()
	if err != nil {
		t.Fatalf("Refit after restore failed: %v", err)
	}
	if result.Generation != 2 || result.Rebinned != 3 {
		t.Fatalf("refit after restore = %+v, want generation 2 with 3 rebinned triangles", result)
	}
	origin := impl.Vec3{X: 0.1, Y: 0.1, Z: 8}
	direction := impl.Vec3{Z: -1}
	hits, err := restored.IntersectAll(origin, direction)
	if err != nil {
		t.Fatalf("IntersectAll failed: %v", err)
	}
	if !reflect.DeepEqual(hits, restored.IntersectLinearAll(origin, direction)) {
		t.Fatalf("restored accelerator disagrees with the linear reference")
	}
}

func TestConcurrentRefitAdvancesOnce(t *testing.T) {
	cfg := defaultConfig()
	cfg.MaxLeafSize = 3
	a := newAccel(cfg)
	for i := 0; i < 6; i++ {
		addTri(t, a, smallTri(string(rune('a'+i)), float64(i%3)*2+float64(i/3)*100, 0, 0))
	}
	buildScene(t, a)
	if err := a.MoveTriangle("a", impl.Vec3{X: 0, Y: 0, Z: 2.5}, impl.Vec3{X: 0.4, Y: 0, Z: 2.5}, impl.Vec3{X: 0, Y: 0.4, Z: 2.5}); err != nil {
		t.Fatalf("move failed: %v", err)
	}
	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := a.Refit()
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	successes := 0
	idle := 0
	for err := range errs {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, impl.ErrNoDirtyWork):
			idle++
		default:
			t.Fatalf("concurrent refit error = %v", err)
		}
	}
	if successes != 1 || idle != workers-1 {
		t.Fatalf("successes = %d, idle = %d, want 1 and %d", successes, idle, workers-1)
	}
	if got := a.Generation(); got != 2 {
		t.Fatalf("generation = %d, want 2", got)
	}
	origin := impl.Vec3{X: 0.1, Y: 0.1, Z: 6}
	direction := impl.Vec3{Z: -1}
	if !reflect.DeepEqual(
		mustHits(t, a, origin, direction),
		a.IntersectLinearAll(origin, direction),
	) {
		t.Fatalf("concurrent refit produced a structure that disagrees with the linear reference")
	}
}

func mustHits(t *testing.T, a *impl.RtxAccelRefit, origin, direction impl.Vec3) []impl.Hit {
	t.Helper()
	hits, err := a.IntersectAll(origin, direction)
	if err != nil {
		t.Fatalf("IntersectAll failed: %v", err)
	}
	return hits
}
