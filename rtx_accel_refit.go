package task

import (
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
)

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
	mu sync.RWMutex

	cfg RefitConfig

	// triangles is the registration table. Build sorts it by id before
	// publishing so insertion order never reaches the topology.
	triangles []Triangle
	triByID   map[string]int

	nodes    []Node
	children [][2]int
	leafTris []string
	triLeaf  map[string]int

	dirty map[int]struct{}

	generation   int
	rejected     int
	hasStructure bool
	stale        bool
	failed       bool
	needsBuild   bool
}

// NewRtxAccelRefit builds an empty accelerator with the given limits.
func NewRtxAccelRefit(cfg RefitConfig) *RtxAccelRefit {
	return &RtxAccelRefit{
		cfg:     cfg,
		triByID: make(map[string]int),
		triLeaf: make(map[string]int),
		dirty:   make(map[int]struct{}),
	}
}

// Config returns the limits the accelerator was built with.
func (a *RtxAccelRefit) Config() RefitConfig {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cfg
}

// AddTriangle validates and registers one triangle.
func (a *RtxAccelRefit) AddTriangle(t Triangle) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !validTriangle(t) {
		a.rejected++
		return ErrInvalidTriangle
	}
	if _, ok := a.triByID[t.ID]; ok {
		a.rejected++
		return ErrDuplicateTriangle
	}
	if a.cfg.MaxTriangles > 0 && len(a.triangles) >= a.cfg.MaxTriangles {
		a.rejected++
		return ErrSceneFull
	}

	if a.triByID == nil {
		a.triByID = make(map[string]int)
	}
	a.triByID[t.ID] = len(a.triangles)
	a.triangles = append(a.triangles, t)

	// The published topology has no leaf for the new primitive. Refitting
	// cannot repair that, so queries stay unavailable until Build runs.
	if a.hasStructure {
		a.stale = true
		a.needsBuild = true
	}
	return nil
}

// RejectedCount reports how many registrations were rejected.
func (a *RtxAccelRefit) RejectedCount() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.rejected
}

type primInfo struct {
	id       string
	bounds   AABB
	centroid Vec3
}

type buildNode struct {
	bounds AABB
	leaf   bool
	ids    []string
	left   *buildNode
	right  *buildNode
}

// Build bins every registered triangle and publishes a new generation.
func (a *RtxAccelRefit) Build() (RefitResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if len(a.triangles) == 0 {
		return RefitResult{}, ErrEmptyScene
	}

	sorted := append([]Triangle(nil), a.triangles...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })

	prims := make([]primInfo, len(sorted))
	for i, tri := range sorted {
		b := triangleBounds(tri)
		prims[i] = primInfo{
			id:       tri.ID,
			bounds:   b,
			centroid: triangleCentroid(tri),
		}
	}

	root, err := a.buildTree(prims, 0)
	if err != nil {
		if a.hasStructure {
			a.failed = true
			a.stale = true
		}
		return RefitResult{}, err
	}

	nodes := make([]Node, 0, treeNodeCount(root))
	children := make([][2]int, 0, cap(nodes))
	leafTris := make([]string, 0, len(sorted))
	triLeaf := make(map[string]int, len(sorted))
	a.flattenTree(root, -1, 0, &nodes, &children, &leafTris, triLeaf)

	byID := make(map[string]int, len(sorted))
	for i, tri := range sorted {
		byID[tri.ID] = i
	}

	// Commit only after the whole hierarchy has been produced successfully.
	a.triangles = sorted
	a.triByID = byID
	a.nodes = nodes
	a.children = children
	a.leafTris = leafTris
	a.triLeaf = triLeaf
	a.dirty = make(map[int]struct{})
	a.generation++
	a.hasStructure = true
	a.stale = false
	a.failed = false
	a.needsBuild = false

	return RefitResult{
		Generation: a.generation,
		Nodes:      len(a.nodes),
		Rebinned:   len(a.triangles),
	}, nil
}

func (a *RtxAccelRefit) buildTree(prims []primInfo, depth int) (*buildNode, error) {
	b := primsBounds(prims)
	if len(prims) <= effectiveLeafSize(a.cfg.MaxLeafSize) {
		ids := make([]string, len(prims))
		for i := range prims {
			ids[i] = prims[i].id
		}
		return &buildNode{bounds: b, leaf: true, ids: ids}, nil
	}

	maxDepth := a.cfg.MaxDepth
	if maxDepth < 0 {
		maxDepth = 0
	}
	if depth >= maxDepth {
		return nil, ErrDepthLimit
	}

	leftPrims, rightPrims := splitPrims(prims, a.cfg.BinCount)
	left, err := a.buildTree(leftPrims, depth+1)
	if err != nil {
		return nil, err
	}
	right, err := a.buildTree(rightPrims, depth+1)
	if err != nil {
		return nil, err
	}
	return &buildNode{
		bounds: unionAABB(left.bounds, right.bounds),
		left:   left,
		right:  right,
	}, nil
}

func (a *RtxAccelRefit) flattenTree(
	n *buildNode,
	parent, depth int,
	nodes *[]Node,
	children *[][2]int,
	leafTris *[]string,
	triLeaf map[string]int,
) int {
	index := len(*nodes)
	node := Node{
		Index:  index,
		Parent: parent,
		Depth:  depth,
		Bounds: n.bounds,
		IsLeaf: n.leaf,
	}
	*nodes = append(*nodes, node)
	*children = append(*children, [2]int{-1, -1})

	if n.leaf {
		node.FirstTri = len(*leafTris)
		node.TriCount = len(n.ids)
		(*nodes)[index] = node
		*leafTris = append(*leafTris, n.ids...)
		for _, id := range n.ids {
			triLeaf[id] = index
		}
		return index
	}

	left := a.flattenTree(n.left, index, depth+1, nodes, children, leafTris, triLeaf)
	right := a.flattenTree(n.right, index, depth+1, nodes, children, leafTris, triLeaf)
	(*children)[index] = [2]int{left, right}
	return index
}

func treeNodeCount(n *buildNode) int {
	if n == nil {
		return 0
	}
	return 1 + treeNodeCount(n.left) + treeNodeCount(n.right)
}

func effectiveLeafSize(v int) int {
	if v <= 0 {
		return 1
	}
	return v
}

func splitPrims(prims []primInfo, binCount int) ([]primInfo, []primInfo) {
	if len(prims) < 2 {
		return prims, nil
	}

	minC := prims[0].centroid
	maxC := prims[0].centroid
	for _, p := range prims[1:] {
		minC = minVec(minC, p.centroid)
		maxC = maxVec(maxC, p.centroid)
	}
	extent := Vec3{X: maxC.X - minC.X, Y: maxC.Y - minC.Y, Z: maxC.Z - minC.Z}
	axis := longestAxis(extent)
	if coord(extent, axis) <= 0 {
		return splitMedian(prims)
	}

	if binCount < 2 {
		binCount = 2
	}
	if binCount > len(prims) {
		binCount = len(prims)
	}

	binLo := make([]AABB, binCount)
	binSeen := make([]bool, binCount)
	binCounts := make([]int, binCount)
	for _, p := range prims {
		v := coord(p.centroid, axis)
		rel := (v - coord(minC, axis)) / coord(extent, axis)
		bin := int(rel * float64(binCount))
		if bin < 0 {
			bin = 0
		}
		if bin >= binCount {
			bin = binCount - 1
		}
		if !binSeen[bin] {
			binLo[bin] = p.bounds
			binSeen[bin] = true
		} else {
			binLo[bin] = unionAABB(binLo[bin], p.bounds)
		}
		binCounts[bin]++
	}

	prefixBounds := make([]AABB, binCount)
	prefixCounts := make([]int, binCount)
	have := false
	var cur AABB
	count := 0
	for i := 0; i < binCount; i++ {
		if binCounts[i] > 0 {
			if !have {
				cur = binLo[i]
				have = true
			} else {
				cur = unionAABB(cur, binLo[i])
			}
			count += binCounts[i]
		}
		prefixBounds[i] = cur
		prefixCounts[i] = count
	}

	suffixBounds := make([]AABB, binCount)
	suffixCounts := make([]int, binCount)
	have = false
	count = 0
	for i := binCount - 1; i >= 0; i-- {
		if binCounts[i] > 0 {
			if !have {
				cur = binLo[i]
				have = true
			} else {
				cur = unionAABB(cur, binLo[i])
			}
			count += binCounts[i]
		}
		suffixBounds[i] = cur
		suffixCounts[i] = count
	}

	bestSplit := -1
	bestCost := math.Inf(1)
	bestBalance := math.MaxInt
	for split := 1; split < binCount; split++ {
		lc := prefixCounts[split-1]
		rc := suffixCounts[split]
		if lc == 0 || rc == 0 {
			continue
		}
		cost := surfaceArea(prefixBounds[split-1])*float64(lc) +
			surfaceArea(suffixBounds[split])*float64(rc)
		balance := lc - rc
		if balance < 0 {
			balance = -balance
		}
		if cost < bestCost || (cost == bestCost && balance < bestBalance) {
			bestSplit = split
			bestCost = cost
			bestBalance = balance
		}
	}
	if bestSplit < 0 {
		return splitMedian(prims)
	}

	left := make([]primInfo, 0, prefixCounts[bestSplit-1])
	right := make([]primInfo, 0, suffixCounts[bestSplit])
	for _, p := range prims {
		v := coord(p.centroid, axis)
		rel := (v - coord(minC, axis)) / coord(extent, axis)
		bin := int(rel * float64(binCount))
		if bin < 0 {
			bin = 0
		}
		if bin >= binCount {
			bin = binCount - 1
		}
		if bin < bestSplit {
			left = append(left, p)
		} else {
			right = append(right, p)
		}
	}
	if len(left) == 0 || len(right) == 0 {
		return splitMedian(prims)
	}
	return left, right
}

func splitMedian(prims []primInfo) ([]primInfo, []primInfo) {
	mid := len(prims) / 2
	if mid <= 0 {
		mid = 1
	}
	if mid >= len(prims) {
		mid = len(prims) - 1
	}
	return prims[:mid], prims[mid:]
}

func longestAxis(v Vec3) int {
	ax := math.Abs(v.X)
	ay := math.Abs(v.Y)
	az := math.Abs(v.Z)
	if ax >= ay && ax >= az {
		return 0
	}
	if ay >= ax && ay >= az {
		return 1
	}
	return 2
}

func coord(v Vec3, axis int) float64 {
	switch axis {
	case 0:
		return v.X
	case 1:
		return v.Y
	default:
		return v.Z
	}
}

func minVec(a, b Vec3) Vec3 {
	return Vec3{X: math.Min(a.X, b.X), Y: math.Min(a.Y, b.Y), Z: math.Min(a.Z, b.Z)}
}

func maxVec(a, b Vec3) Vec3 {
	return Vec3{X: math.Max(a.X, b.X), Y: math.Max(a.Y, b.Y), Z: math.Max(a.Z, b.Z)}
}

// MoveTriangle replaces the vertices of one registered triangle and marks its
// leaf dirty.
func (a *RtxAccelRefit) MoveTriangle(id string, v0, v1, v2 Vec3) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	index, ok := a.triByID[id]
	if !ok {
		return ErrTriangleNotFound
	}
	t := Triangle{ID: id, V0: v0, V1: v1, V2: v2}
	if !validTriangle(t) {
		return ErrInvalidTriangle
	}

	a.triangles[index] = t
	if a.hasStructure {
		leaf, ok := a.triLeaf[id]
		if !ok {
			// This can only happen for a primitive added after Build.
			a.stale = true
			a.needsBuild = true
			return nil
		}
		if a.dirty == nil {
			a.dirty = make(map[int]struct{})
		}
		a.dirty[leaf] = struct{}{}
		a.stale = true
	}
	return nil
}

// Refit recomputes dirty leaves and their ancestors and publishes a new
// generation.
func (a *RtxAccelRefit) Refit() (RefitResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !a.hasStructure {
		return RefitResult{}, ErrNotBuilt
	}
	if a.failed {
		return RefitResult{}, ErrStructureUnavailable
	}
	if a.needsBuild {
		return RefitResult{}, ErrStaleStructure
	}
	if len(a.dirty) == 0 {
		if a.stale {
			return RefitResult{}, ErrStaleStructure
		}
		return RefitResult{}, ErrNoDirtyWork
	}

	leaves := make([]int, 0, len(a.dirty))
	for leaf := range a.dirty {
		leaves = append(leaves, leaf)
	}
	sort.Ints(leaves)

	closure := make(map[int]struct{}, len(leaves)*2)
	visits := 0
	rebinned := 0
	overBudget := false
	for _, leaf := range leaves {
		if leaf < 0 || leaf >= len(a.nodes) || !a.nodes[leaf].IsLeaf {
			a.failed = true
			a.stale = true
			return RefitResult{}, ErrStructureUnavailable
		}
		rebinned += a.nodes[leaf].TriCount
		if a.cfg.RebinPrimBudget >= 0 && rebinned > a.cfg.RebinPrimBudget {
			overBudget = true
			break
		}
		for n := leaf; n >= 0; n = a.nodes[n].Parent {
			if _, seen := closure[n]; seen {
				continue
			}
			closure[n] = struct{}{}
			visits++
			if a.cfg.RefitNodeBudget >= 0 && visits > a.cfg.RefitNodeBudget {
				overBudget = true
				break
			}
		}
		if overBudget {
			break
		}
	}
	if overBudget {
		// Never publish a mixture of old and new bounds. The previous table
		// remains readable as history, but queries fail closed.
		a.failed = true
		a.stale = true
		return RefitResult{}, ErrBudgetExceeded
	}

	work := append([]Node(nil), a.nodes...)

	// Refresh dirty leaf boxes first. Their member lists never change during
	// an incremental refit.
	for _, leaf := range leaves {
		bounds, ok := a.leafBounds(leaf, a.triByID)
		if !ok {
			a.failed = true
			a.stale = true
			return RefitResult{}, ErrStructureUnavailable
		}
		work[leaf].Bounds = bounds
	}

	// Rebuild ancestors bottom-up. A node's box is valid only after both of
	// its inputs for this generation are valid.
	ancestors := make([]int, 0, len(closure))
	for n := range closure {
		if !a.nodes[n].IsLeaf {
			ancestors = append(ancestors, n)
		}
	}
	sort.Slice(ancestors, func(i, j int) bool {
		if a.nodes[ancestors[i]].Depth != a.nodes[ancestors[j]].Depth {
			return a.nodes[ancestors[i]].Depth > a.nodes[ancestors[j]].Depth
		}
		return ancestors[i] < ancestors[j]
	})
	for _, n := range ancestors {
		l, r := a.children[n][0], a.children[n][1]
		if l < 0 || r < 0 || l >= len(work) || r >= len(work) {
			a.failed = true
			a.stale = true
			return RefitResult{}, ErrStructureUnavailable
		}
		work[n].Bounds = unionAABB(work[l].Bounds, work[r].Bounds)
	}

	a.nodes = work
	a.dirty = make(map[int]struct{})
	a.generation++
	a.stale = false
	a.failed = false
	a.needsBuild = false

	return RefitResult{
		Generation: a.generation,
		Nodes:      visits,
		Rebinned:   rebinned,
	}, nil
}

func (a *RtxAccelRefit) leafBounds(leaf int, triByID map[string]int) (AABB, bool) {
	n := a.nodes[leaf]
	if n.FirstTri < 0 || n.TriCount <= 0 || n.FirstTri+n.TriCount > len(a.leafTris) {
		return AABB{}, false
	}
	var out AABB
	have := false
	for _, id := range a.leafTris[n.FirstTri : n.FirstTri+n.TriCount] {
		ti, ok := triByID[id]
		if !ok || ti < 0 || ti >= len(a.triangles) {
			return AABB{}, false
		}
		b := triangleBounds(a.triangles[ti])
		if !have {
			out = b
			have = true
		} else {
			out = unionAABB(out, b)
		}
	}
	return out, have
}

// Nodes returns a copy of the published node table in pre-order.
func (a *RtxAccelRefit) Nodes() []Node {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if len(a.nodes) == 0 {
		return nil
	}
	out := make([]Node, len(a.nodes))
	copy(out, a.nodes)
	return out
}

// NodeCount returns the number of published nodes.
func (a *RtxAccelRefit) NodeCount() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return len(a.nodes)
}

// Children returns the left and right child indices of an internal node.
func (a *RtxAccelRefit) Children(index int) (int, int, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if index < 0 || index >= len(a.nodes) || a.nodes[index].IsLeaf {
		return 0, 0, ErrNodeNotFound
	}
	l, r := a.children[index][0], a.children[index][1]
	if l < 0 || r < 0 {
		return 0, 0, ErrNodeNotFound
	}
	return l, r, nil
}

// LeafTriangles lists the triangle identifiers of one leaf in ascending
// order.
func (a *RtxAccelRefit) LeafTriangles(nodeIndex int) ([]string, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if nodeIndex < 0 || nodeIndex >= len(a.nodes) || !a.nodes[nodeIndex].IsLeaf {
		return nil, ErrNodeNotFound
	}
	n := a.nodes[nodeIndex]
	if n.FirstTri < 0 || n.TriCount <= 0 || n.FirstTri+n.TriCount > len(a.leafTris) {
		return nil, ErrNodeNotFound
	}
	out := make([]string, n.TriCount)
	copy(out, a.leafTris[n.FirstTri:n.FirstTri+n.TriCount])
	sort.Strings(out)
	return out, nil
}

// IntersectAll returns every ray hit ordered by distance and then by
// triangle id.
func (a *RtxAccelRefit) IntersectAll(origin, direction Vec3) ([]Hit, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	if !a.hasStructure {
		return nil, ErrNotBuilt
	}
	if a.failed {
		return nil, ErrStructureUnavailable
	}
	if a.stale {
		return nil, ErrStaleStructure
	}
	if len(a.nodes) == 0 || !finiteVec(origin) || !finiteVec(direction) {
		return nil, nil
	}

	var hits []Hit
	stack := []int{0}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if n < 0 || n >= len(a.nodes) || !rayIntersectsAABB(origin, direction, a.nodes[n].Bounds) {
			continue
		}
		if a.nodes[n].IsLeaf {
			node := a.nodes[n]
			start, end := node.FirstTri, node.FirstTri+node.TriCount
			if start < 0 || end > len(a.leafTris) {
				return nil, ErrStructureUnavailable
			}
			for _, id := range a.leafTris[start:end] {
				ti, ok := a.triByID[id]
				if !ok {
					return nil, ErrStructureUnavailable
				}
				if t, ok := intersectRayTriangle(origin, direction, a.triangles[ti]); ok {
					hits = append(hits, Hit{TriangleID: id, T: t})
				}
			}
			continue
		}
		l, r := a.children[n][0], a.children[n][1]
		if l < 0 || r < 0 {
			return nil, ErrStructureUnavailable
		}
		// Push right first so the left subtree is visited first. The final
		// hit order is explicit, but this keeps traversal deterministic.
		stack = append(stack, r, l)
	}
	sortHits(hits)
	return hits, nil
}

// IntersectLinearAll returns every ray hit by testing all triangles, using
// the same ordering as IntersectAll.
func (a *RtxAccelRefit) IntersectLinearAll(origin, direction Vec3) []Hit {
	a.mu.RLock()
	defer a.mu.RUnlock()

	if !finiteVec(origin) || !finiteVec(direction) {
		return nil
	}
	var hits []Hit
	for _, tri := range a.triangles {
		if t, ok := intersectRayTriangle(origin, direction, tri); ok {
			hits = append(hits, Hit{TriangleID: tri.ID, T: t})
		}
	}
	sortHits(hits)
	return hits
}

func sortHits(hits []Hit) {
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].T != hits[j].T {
			return hits[i].T < hits[j].T
		}
		return hits[i].TriangleID < hits[j].TriangleID
	})
}

// Generation returns the published structure generation.
func (a *RtxAccelRefit) Generation() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.generation
}

// Available reports whether queries may be served.
func (a *RtxAccelRefit) Available() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.hasStructure && !a.stale && !a.failed
}

type snapshotData struct {
	Magic        string      `json:"magic"`
	Version      int         `json:"version"`
	Config       RefitConfig `json:"config"`
	Triangles    []Triangle  `json:"triangles"`
	Nodes        []Node      `json:"nodes"`
	Children     [][2]int    `json:"children"`
	LeafTable    []string    `json:"leaf_table"`
	DirtyLeaves  []int       `json:"dirty_leaves"`
	Generation   int         `json:"generation"`
	Rejected     int         `json:"rejected"`
	HasStructure bool        `json:"has_structure"`
	Stale        bool        `json:"stale"`
	Failed       bool        `json:"failed"`
	NeedsBuild   bool        `json:"needs_build"`
}

const (
	snapshotMagic   = "rtx-accel-refit"
	snapshotVersion = 1
)

// Snapshot exports triangles, node table, leaf table, dirty leaves and
// generation.
func (a *RtxAccelRefit) Snapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	dirty := make([]int, 0, len(a.dirty))
	for leaf := range a.dirty {
		dirty = append(dirty, leaf)
	}
	sort.Ints(dirty)

	data := snapshotData{
		Magic:        snapshotMagic,
		Version:      snapshotVersion,
		Config:       a.cfg,
		Triangles:    append([]Triangle(nil), a.triangles...),
		Nodes:        append([]Node(nil), a.nodes...),
		Children:     append([][2]int(nil), a.children...),
		LeafTable:    append([]string(nil), a.leafTris...),
		DirtyLeaves:  dirty,
		Generation:   a.generation,
		Rejected:     a.rejected,
		HasStructure: a.hasStructure,
		Stale:        a.stale,
		Failed:       a.failed,
		NeedsBuild:   a.needsBuild,
	}
	return json.Marshal(data)
}

// Restore replaces the whole accelerator state from a snapshot.
func (a *RtxAccelRefit) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snap snapshotData
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if snap.Magic != snapshotMagic || snap.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	restored, err := validateSnapshot(snap)
	if err != nil {
		return ErrBadSnapshot
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg = restored.cfg
	a.triangles = restored.triangles
	a.triByID = restored.triByID
	a.nodes = restored.nodes
	a.children = restored.children
	a.leafTris = restored.leafTris
	a.triLeaf = restored.triLeaf
	a.dirty = restored.dirty
	a.generation = restored.generation
	a.rejected = restored.rejected
	a.hasStructure = restored.hasStructure
	a.stale = restored.stale
	a.failed = restored.failed
	a.needsBuild = restored.needsBuild
	return nil
}

func validateSnapshot(snap snapshotData) (*RtxAccelRefit, error) {
	if snap.Generation < 0 || snap.Rejected < 0 {
		return nil, ErrBadSnapshot
	}
	if snap.Config.MaxTriangles > 0 && len(snap.Triangles) > snap.Config.MaxTriangles {
		return nil, ErrBadSnapshot
	}
	if !snap.HasStructure {
		if len(snap.Nodes) != 0 || len(snap.Children) != 0 || len(snap.LeafTable) != 0 || len(snap.DirtyLeaves) != 0 {
			return nil, ErrBadSnapshot
		}
		if snap.Generation != 0 || snap.Stale || snap.Failed || snap.NeedsBuild {
			return nil, ErrBadSnapshot
		}
	} else if len(snap.Nodes) == 0 || len(snap.Children) != len(snap.Nodes) {
		return nil, ErrBadSnapshot
	}

	ids := make(map[string]struct{}, len(snap.Triangles))
	byID := make(map[string]int, len(snap.Triangles))
	for i, tri := range snap.Triangles {
		if !validTriangle(tri) {
			return nil, ErrBadSnapshot
		}
		if _, ok := ids[tri.ID]; ok {
			return nil, ErrBadSnapshot
		}
		ids[tri.ID] = struct{}{}
		byID[tri.ID] = i
	}

	dirty := make(map[int]struct{}, len(snap.DirtyLeaves))
	for _, leaf := range snap.DirtyLeaves {
		if leaf < 0 || leaf >= len(snap.Nodes) || !snap.Nodes[leaf].IsLeaf {
			return nil, ErrBadSnapshot
		}
		if _, ok := dirty[leaf]; ok {
			return nil, ErrBadSnapshot
		}
		dirty[leaf] = struct{}{}
	}

	if snap.HasStructure {
		if snap.Generation == 0 {
			return nil, ErrBadSnapshot
		}
		if err := validateNodeTable(snap, byID, ids); err != nil {
			return nil, err
		}
	} else if len(snap.Triangles) > 0 && snap.NeedsBuild {
		return nil, ErrBadSnapshot
	}
	if len(dirty) > 0 && !snap.Stale {
		return nil, ErrBadSnapshot
	}
	if snap.NeedsBuild && !snap.Stale {
		return nil, ErrBadSnapshot
	}

	restored := &RtxAccelRefit{
		cfg:          snap.Config,
		triangles:    append([]Triangle(nil), snap.Triangles...),
		triByID:      byID,
		nodes:        append([]Node(nil), snap.Nodes...),
		children:     append([][2]int(nil), snap.Children...),
		leafTris:     append([]string(nil), snap.LeafTable...),
		triLeaf:      make(map[string]int),
		dirty:        dirty,
		generation:   snap.Generation,
		rejected:     snap.Rejected,
		hasStructure: snap.HasStructure,
		stale:        snap.Stale,
		failed:       snap.Failed,
		needsBuild:   snap.NeedsBuild,
	}
	for i, node := range restored.nodes {
		if node.IsLeaf {
			for _, id := range restored.leafTris[node.FirstTri : node.FirstTri+node.TriCount] {
				restored.triLeaf[id] = i
			}
		}
	}
	return restored, nil
}

func validateNodeTable(snap snapshotData, byID map[string]int, ids map[string]struct{}) error {
	nodes := snap.Nodes
	children := snap.Children
	reachable := make(map[int]struct{}, len(nodes))
	if err := validateReachability(0, -1, 0, nodes, children, reachable); err != nil {
		return err
	}
	if len(reachable) != len(nodes) {
		return ErrBadSnapshot
	}

	dirty := make(map[int]struct{}, len(snap.DirtyLeaves))
	for _, leaf := range snap.DirtyLeaves {
		dirty[leaf] = struct{}{}
	}
	dirtyAncestors := make(map[int]struct{})
	for leaf := range dirty {
		for n := leaf; n >= 0; n = nodes[n].Parent {
			dirtyAncestors[n] = struct{}{}
		}
	}

	leafCovered := make([]bool, len(snap.LeafTable))
	seenTri := make(map[string]struct{}, len(snap.Triangles))

	for i, n := range nodes {
		if n.Index != i {
			return ErrBadSnapshot
		}
		if n.Depth < 0 || !finiteAABB(n.Bounds) || !orderedAABB(n.Bounds) {
			return ErrBadSnapshot
		}
		if i == 0 {
			if n.Parent != -1 {
				return ErrBadSnapshot
			}
		} else {
			if n.Parent < 0 || n.Parent >= i {
				return ErrBadSnapshot
			}
			if nodes[n.Parent].Depth+1 != n.Depth {
				return ErrBadSnapshot
			}
		}

		l, r := children[i][0], children[i][1]
		if n.IsLeaf {
			if l != -1 || r != -1 || n.TriCount <= 0 || n.FirstTri < 0 {
				return ErrBadSnapshot
			}
			end := n.FirstTri + n.TriCount
			if end > len(snap.LeafTable) {
				return ErrBadSnapshot
			}
			for j := n.FirstTri; j < end; j++ {
				if leafCovered[j] {
					return ErrBadSnapshot
				}
				leafCovered[j] = true
				id := snap.LeafTable[j]
				if _, ok := byID[id]; !ok {
					return ErrBadSnapshot
				}
				if _, ok := seenTri[id]; ok {
					return ErrBadSnapshot
				}
				seenTri[id] = struct{}{}
				if j > n.FirstTri && snap.LeafTable[j-1] >= id {
					return ErrBadSnapshot
				}
			}
			if _, affected := dirtyAncestors[i]; !affected {
				got, ok := boundsForSnapshotLeaf(n, snap.LeafTable, byID, snap.Triangles)
				if !ok || !equalAABB(got, n.Bounds) {
					return ErrBadSnapshot
				}
			}
		} else {
			if n.TriCount != 0 || n.FirstTri != 0 || l < 0 || r < 0 || l >= len(nodes) || r >= len(nodes) {
				return ErrBadSnapshot
			}
			if l == i || r == i || l == r {
				return ErrBadSnapshot
			}
			if _, affected := dirtyAncestors[i]; !affected {
				want := unionAABB(nodes[l].Bounds, nodes[r].Bounds)
				if !equalAABB(want, n.Bounds) {
					return ErrBadSnapshot
				}
			}
		}
	}

	for _, covered := range leafCovered {
		if !covered {
			return ErrBadSnapshot
		}
	}
	if !snap.NeedsBuild {
		for id := range ids {
			if _, ok := seenTri[id]; !ok {
				return ErrBadSnapshot
			}
		}
	}
	return nil
}

func validateReachability(n, parent, depth int, nodes []Node, children [][2]int, seen map[int]struct{}) error {
	if n < 0 || n >= len(nodes) {
		return ErrBadSnapshot
	}
	if _, ok := seen[n]; ok {
		return ErrBadSnapshot
	}
	seen[n] = struct{}{}
	if nodes[n].Parent != parent || nodes[n].Depth != depth {
		return ErrBadSnapshot
	}
	if nodes[n].IsLeaf {
		return nil
	}
	for _, c := range children[n] {
		if err := validateReachability(c, n, depth+1, nodes, children, seen); err != nil {
			return err
		}
	}
	return nil
}

func boundsForSnapshotLeaf(n Node, leafTable []string, byID map[string]int, triangles []Triangle) (AABB, bool) {
	var out AABB
	have := false
	for _, id := range leafTable[n.FirstTri : n.FirstTri+n.TriCount] {
		ti, ok := byID[id]
		if !ok {
			return AABB{}, false
		}
		b := triangleBounds(triangles[ti])
		if !have {
			out = b
			have = true
		} else {
			out = unionAABB(out, b)
		}
	}
	return out, have
}

// Stats reports the registered scene and the published structure.
func (a *RtxAccelRefit) Stats() SceneStats {
	a.mu.RLock()
	defer a.mu.RUnlock()

	leaves := 0
	for _, n := range a.nodes {
		if n.IsLeaf {
			leaves++
		}
	}
	return SceneStats{
		Triangles:   len(a.triangles),
		Nodes:       len(a.nodes),
		Leaves:      leaves,
		DirtyLeaves: len(a.dirty),
		Generation:  a.generation,
		Available:   a.hasStructure && !a.stale && !a.failed,
		Rejected:    a.rejected,
	}
}

func validTriangle(t Triangle) bool {
	if strings.TrimSpace(t.ID) == "" {
		return false
	}
	if !finiteVec(t.V0) || !finiteVec(t.V1) || !finiteVec(t.V2) {
		return false
	}
	e1 := subVec(t.V1, t.V0)
	e2 := subVec(t.V2, t.V0)
	c := crossVec(e1, e2)
	area2 := dotVec(c, c)
	if !finite(area2) {
		return false
	}
	scale := math.Max(math.Max(math.Abs(e1.X), math.Abs(e1.Y)), math.Abs(e1.Z))
	scale = math.Max(scale, math.Max(math.Max(math.Abs(e2.X), math.Abs(e2.Y)), math.Abs(e2.Z)))
	tol := 1e-12 * scale * scale
	if tol < 1e-30 {
		tol = 1e-30
	}
	return math.Sqrt(area2) > tol
}

func triangleBounds(t Triangle) AABB {
	return AABB{
		Min: Vec3{X: math.Min(t.V0.X, math.Min(t.V1.X, t.V2.X)), Y: math.Min(t.V0.Y, math.Min(t.V1.Y, t.V2.Y)), Z: math.Min(t.V0.Z, math.Min(t.V1.Z, t.V2.Z))},
		Max: Vec3{X: math.Max(t.V0.X, math.Max(t.V1.X, t.V2.X)), Y: math.Max(t.V0.Y, math.Max(t.V1.Y, t.V2.Y)), Z: math.Max(t.V0.Z, math.Max(t.V1.Z, t.V2.Z))},
	}
}

func triangleCentroid(t Triangle) Vec3 {
	return Vec3{
		X: (t.V0.X + t.V1.X + t.V2.X) / 3,
		Y: (t.V0.Y + t.V1.Y + t.V2.Y) / 3,
		Z: (t.V0.Z + t.V1.Z + t.V2.Z) / 3,
	}
}

func primsBounds(p []primInfo) AABB {
	out := p[0].bounds
	for _, prim := range p[1:] {
		out = unionAABB(out, prim.bounds)
	}
	return out
}

func unionAABB(a, b AABB) AABB {
	return AABB{Min: minVec(a.Min, b.Min), Max: maxVec(a.Max, b.Max)}
}

func surfaceArea(b AABB) float64 {
	dx := math.Max(0, b.Max.X-b.Min.X)
	dy := math.Max(0, b.Max.Y-b.Min.Y)
	dz := math.Max(0, b.Max.Z-b.Min.Z)
	return dx*dy + dy*dz + dz*dx
}

func subVec(a, b Vec3) Vec3 { return Vec3{X: a.X - b.X, Y: a.Y - b.Y, Z: a.Z - b.Z} }
func crossVec(a, b Vec3) Vec3 {
	return Vec3{X: a.Y*b.Z - a.Z*b.Y, Y: a.Z*b.X - a.X*b.Z, Z: a.X*b.Y - a.Y*b.X}
}
func dotVec(a, b Vec3) float64 { return a.X*b.X + a.Y*b.Y + a.Z*b.Z }
func finite(v float64) bool    { return !math.IsNaN(v) && !math.IsInf(v, 0) }
func finiteVec(v Vec3) bool    { return finite(v.X) && finite(v.Y) && finite(v.Z) }
func finiteAABB(b AABB) bool   { return finiteVec(b.Min) && finiteVec(b.Max) }
func orderedAABB(b AABB) bool  { return b.Min.X <= b.Max.X && b.Min.Y <= b.Max.Y && b.Min.Z <= b.Max.Z }
func equalAABB(a, b AABB) bool { return a == b }

const rayEpsilon = 1e-12

func rayIntersectsAABB(origin, direction Vec3, b AABB) bool {
	tmin := math.Inf(-1)
	tmax := math.Inf(1)

	for axis := 0; axis < 3; axis++ {
		o := coord(origin, axis)
		d := coord(direction, axis)
		lo := coord(b.Min, axis)
		hi := coord(b.Max, axis)
		extent := math.Max(1, hi-lo)
		eps := rayEpsilon * extent
		if d == 0 {
			if o < lo-eps || o > hi+eps {
				return false
			}
			continue
		}
		t1 := (lo - o) / d
		t2 := (hi - o) / d
		if t1 > t2 {
			t1, t2 = t2, t1
		}
		if t1 > tmin {
			tmin = t1
		}
		if t2 < tmax {
			tmax = t2
		}
		if tmin > tmax {
			return false
		}
	}
	return tmax >= -rayEpsilon
}

func intersectRayTriangle(origin, direction Vec3, t Triangle) (float64, bool) {
	e1 := subVec(t.V1, t.V0)
	e2 := subVec(t.V2, t.V0)
	s := subVec(origin, t.V0)

	// Normalize the determinant calculation. This keeps nearly parallel and
	// very large/small scenes out of overflow and underflow ranges; the ray
	// parameter itself is unchanged by this common scale factor.
	scale := math.Max(absVec(e1), math.Max(absVec(e2), math.Max(absVec(direction), absVec(s))))
	if scale == 0 || !finite(scale) {
		return 0, false
	}
	e1 = Vec3{X: e1.X / scale, Y: e1.Y / scale, Z: e1.Z / scale}
	e2 = Vec3{X: e2.X / scale, Y: e2.Y / scale, Z: e2.Z / scale}
	direction = Vec3{X: direction.X / scale, Y: direction.Y / scale, Z: direction.Z / scale}
	s = Vec3{X: s.X / scale, Y: s.Y / scale, Z: s.Z / scale}

	pvec := crossVec(direction, e2)
	det := dotVec(e1, pvec)
	if math.Abs(det) <= rayEpsilon {
		return 0, false
	}
	invDet := 1 / det
	u := invDet * dotVec(s, pvec)
	if u < -rayEpsilon || u > 1+rayEpsilon {
		return 0, false
	}
	qvec := crossVec(s, e1)
	v := invDet * dotVec(direction, qvec)
	if v < -rayEpsilon || u+v > 1+rayEpsilon {
		return 0, false
	}
	dist := invDet * dotVec(e2, qvec)
	if dist < 0 {
		return 0, false
	}
	return dist, true
}

func absVec(v Vec3) float64 {
	return math.Max(math.Abs(v.X), math.Max(math.Abs(v.Y), math.Abs(v.Z)))
}
