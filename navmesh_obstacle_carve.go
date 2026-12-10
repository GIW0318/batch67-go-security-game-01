package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
)

// Errors reported by the navigation mesh carve board.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrObstacleUnknown = errors.New("obstacle is not known")
	ErrObstacleExists  = errors.New("obstacle already exists")
	ErrObstacleLimit   = errors.New("obstacle capacity reached")
	ErrObstacleCarved  = errors.New("obstacle is still carved")
	ErrObstacleClear   = errors.New("obstacle is not carved")
	ErrStaleCarve      = errors.New("carve generation is no longer current")
	ErrStaleMesh       = errors.New("mesh generation is no longer current")
	ErrCellOutOfRange  = errors.New("cell is outside the mesh")
	ErrCellBlocked     = errors.New("cell is carved out")
	ErrUnreachable     = errors.New("target is not reachable")
	ErrBadSnapshot     = errors.New("malformed snapshot")
	ErrInvariant       = errors.New("mesh invariant violated")
)

// NavMeshConfig bounds one carve board.
type NavMeshConfig struct {
	Width         int // cells along the x axis
	Height        int // cells along the y axis
	MaxObstacles  int // obstacles the board may hold at once
	RegionSize    int // cells per cache region edge
	CompactBudget int // regions one compaction pass may inspect
}

// ObstacleView reports the visible state of one obstacle. CarveGeneration is
// zero while the obstacle is not carved.
type ObstacleView struct {
	ObstacleID      string
	X               int
	Y               int
	Width           int
	Height          int
	Carved          bool
	CarveGeneration uint64
	Revision        uint64
}

// CarveRecord reports one carved obstacle and the generation of its carve.
type CarveRecord struct {
	ObstacleID string
	Generation uint64
	Cells      int
}

// CarveReport is the outcome of one accepted carve, uncarve or move.
type CarveReport struct {
	ObstacleID     string
	Generation     uint64
	Cells          int
	MeshGeneration uint64
	Revision       uint64
}

// PathStep is one cell of a computed route.
type PathStep struct {
	X int
	Y int
}

// PathView is the outcome of one path query.
type PathView struct {
	FromX          int
	FromY          int
	ToX            int
	ToY            int
	Length         int // number of cells in the route, including both ends
	Steps          []PathStep
	MeshGeneration uint64
	Cached         bool
}

// RegionView reports one path cache region.
type RegionView struct {
	Region int
	Cells  int
	Carved int
	Stamp  uint64
}

// CompactReport is the outcome of one bounded cache compaction pass.
type CompactReport struct {
	Inspected  int // regions inspected in this pass
	Dropped    int // cached routes dropped from the inspected regions
	Regions    int // regions the mesh currently holds
	Remaining  int // regions after the inspected segment before the end
	BudgetLeft int // regions the pass was allowed to inspect but did not
	Generation uint64
}

// NavMeshStats counts the activity of one carve board.
type NavMeshStats struct {
	Obstacles      int
	Carved         int
	Cells          int
	Regions        int
	Paths          int64
	Carves         int64
	Uncaves        int64
	Moves          int64
	Compactions    int64
	Rejected       int64
	Revision       uint64
	MeshGeneration uint64
}

type pathKey struct {
	fromX int
	fromY int
	toX   int
	toY   int
}

// navObstacle is one stored obstacle plus its carve bookkeeping.
type navObstacle struct {
	view     ObstacleView
	carveGen uint64
	carved   bool
	cells    []int
	seq      uint64
}

// navPathCache is one cached route plus the mesh generation and region stamps
// it was computed under.
type navPathCache struct {
	path    PathView
	meshGen uint64
	stamps  map[int]uint64
}

// NavMeshCarveBoard arbitrates the walkable grid, dynamic obstacles, carve
// generations, path cache regions and the compaction cursor.
type NavMeshCarveBoard struct {
	cfg NavMeshConfig

	mu             sync.Mutex
	meshGeneration uint64
	carveSequence  uint64
	revision       uint64
	sequence       uint64

	obstacles    map[string]*navObstacle
	blockedCount []int
	regionCarved []int
	regionStamp  []uint64
	cache        map[pathKey]*navPathCache
	regionRoutes map[int]map[pathKey]struct{}
	compactAt    int
	stats        NavMeshStats

	bfsMark   []uint32
	bfsParent []int
	bfsQueue  []int
	bfsEpoch  uint32
}

const (
	snapshotFormat  = "gsb-navmesh-carve-board"
	snapshotVersion = 1
)

type snapshotObstacle struct {
	ID              string `json:"id"`
	X               int    `json:"x"`
	Y               int    `json:"y"`
	Width           int    `json:"width"`
	Height          int    `json:"height"`
	Carved          bool   `json:"carved"`
	CarveGeneration uint64 `json:"carveGeneration"`
	Revision        uint64 `json:"revision"`
	Seq             uint64 `json:"seq"`
	Cells           []int  `json:"cells"`
}

type snapshotPayload struct {
	Format         string             `json:"format"`
	Version        int                `json:"version"`
	Config         NavMeshConfig      `json:"config"`
	MeshGeneration uint64             `json:"meshGeneration"`
	CarveSequence  uint64             `json:"carveSequence"`
	Revision       uint64             `json:"revision"`
	Sequence       uint64             `json:"sequence"`
	CompactAt      int                `json:"compactAt"`
	Stats          NavMeshStats       `json:"stats"`
	Obstacles      []snapshotObstacle `json:"obstacles"`
}

// NewNavMeshCarveBoard builds a usable, empty board with the given bounds.
// The board starts at mesh generation 1 and revision 0.
func NewNavMeshCarveBoard(cfg NavMeshConfig) *NavMeshCarveBoard {
	return newBoard(cfg)
}

func newBoard(cfg NavMeshConfig) *NavMeshCarveBoard {
	cells := 0
	if cfg.Width > 0 && cfg.Height > 0 && cfg.Width <= math.MaxInt/cfg.Height {
		cells = cfg.Width * cfg.Height
	}
	regionCount := 0
	if cfg.RegionSize > 0 {
		cols := (cfg.Width-1)/cfg.RegionSize + 1
		rows := (cfg.Height-1)/cfg.RegionSize + 1
		if cfg.Width > 0 && cfg.Height > 0 && cols <= math.MaxInt/rows {
			regionCount = cols * rows
		}
	}
	return &NavMeshCarveBoard{
		cfg:            cfg,
		meshGeneration: 1,
		obstacles:      make(map[string]*navObstacle),
		blockedCount:   make([]int, cells),
		regionCarved:   make([]int, regionCount),
		regionStamp:    make([]uint64, regionCount),
		cache:          make(map[pathKey]*navPathCache),
		regionRoutes:   make(map[int]map[pathKey]struct{}),
		stats:          NavMeshStats{MeshGeneration: 1},
		bfsMark:        make([]uint32, cells),
		bfsParent:      make([]int, cells),
		bfsQueue:       make([]int, 0, cells),
	}
}

func validateConfig(cfg NavMeshConfig) error {
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.MaxObstacles <= 0 ||
		cfg.RegionSize <= 0 || cfg.CompactBudget <= 0 {
		return fmt.Errorf("%w: all bounds must be positive", ErrInvalidArgument)
	}
	if cfg.Width > math.MaxInt/cfg.Height {
		return fmt.Errorf("%w: mesh area overflows int", ErrInvalidArgument)
	}
	return nil
}

func regionLayout(cfg NavMeshConfig) (cols int, rows int, count int) {
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.RegionSize <= 0 {
		return 0, 0, 0
	}
	cols = (cfg.Width-1)/cfg.RegionSize + 1
	rows = (cfg.Height-1)/cfg.RegionSize + 1
	return cols, rows, cols * rows
}

func regionOf(cfg NavMeshConfig, x, y int) int {
	cols, _, _ := regionLayout(cfg)
	return (y/cfg.RegionSize)*cols + x/cfg.RegionSize
}

func cellIndex(cfg NavMeshConfig, x, y int) int {
	return y*cfg.Width + x
}

func inMesh(cfg NavMeshConfig, x, y int) bool {
	return x >= 0 && y >= 0 && x < cfg.Width && y < cfg.Height
}

func validateRectangle(cfg NavMeshConfig, x, y, width, height int) error {
	if width <= 0 || height <= 0 {
		return fmt.Errorf("%w: obstacle size must be positive", ErrInvalidArgument)
	}
	if x < 0 || y < 0 || width > cfg.Width-x || height > cfg.Height-y {
		return fmt.Errorf("%w: rectangle (%d,%d,%dx%d) is outside %dx%d",
			ErrInvalidArgument, x, y, width, height, cfg.Width, cfg.Height)
	}
	return nil
}

func rectangleCells(cfg NavMeshConfig, x, y, width, height int) []int {
	cells := make([]int, 0, width*height)
	for row := y; row < y+height; row++ {
		base := row * cfg.Width
		for col := x; col < x+width; col++ {
			cells = append(cells, base+col)
		}
	}
	return cells
}

func sameInts(left, right []int) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func (b *NavMeshCarveBoard) rejectLocked(err error) error {
	b.stats.Rejected++
	return err
}

func (b *NavMeshCarveBoard) countCarvedLocked() int {
	count := 0
	for _, obstacle := range b.obstacles {
		if obstacle.carved {
			count++
		}
	}
	return count
}

func (b *NavMeshCarveBoard) countBlockedCellsLocked() int {
	count := 0
	for _, blocked := range b.blockedCount {
		if blocked > 0 {
			count++
		}
	}
	return count
}

func (b *NavMeshCarveBoard) statsLocked() NavMeshStats {
	stats := b.stats
	stats.Obstacles = len(b.obstacles)
	stats.Carved = b.countCarvedLocked()
	stats.Cells = b.countBlockedCellsLocked()
	_, _, stats.Regions = regionLayout(b.cfg)
	stats.MeshGeneration = b.meshGeneration
	stats.Revision = b.revision
	return stats
}

func (b *NavMeshCarveBoard) refreshStatsLocked() {
	b.stats.Obstacles = len(b.obstacles)
	b.stats.Carved = b.countCarvedLocked()
	b.stats.Cells = b.countBlockedCellsLocked()
	_, _, b.stats.Regions = regionLayout(b.cfg)
	b.stats.MeshGeneration = b.meshGeneration
	b.stats.Revision = b.revision
}

func (b *NavMeshCarveBoard) bumpRegionsLocked(x, y, width, height int) {
	regionWidth := b.cfg.RegionSize
	firstCol := x / regionWidth
	lastCol := (x + width - 1) / regionWidth
	firstRow := y / regionWidth
	lastRow := (y + height - 1) / regionWidth
	cols, _, _ := regionLayout(b.cfg)
	for row := firstRow; row <= lastRow; row++ {
		for col := firstCol; col <= lastCol; col++ {
			region := row*cols + col
			if region >= 0 && region < len(b.regionStamp) {
				b.regionStamp[region]++
			}
		}
	}
}

func (b *NavMeshCarveBoard) changeBlockedLocked(cells []int, delta int) {
	for _, index := range cells {
		before := b.blockedCount[index]
		after := before + delta
		b.blockedCount[index] = after
		if delta > 0 && before == 0 {
			x := index % b.cfg.Width
			y := index / b.cfg.Width
			region := regionOf(b.cfg, x, y)
			b.regionCarved[region]++
		} else if delta < 0 && after == 0 {
			x := index % b.cfg.Width
			y := index / b.cfg.Width
			region := regionOf(b.cfg, x, y)
			b.regionCarved[region]--
		}
	}
}

func (b *NavMeshCarveBoard) clearCacheLocked() {
	b.cache = make(map[pathKey]*navPathCache)
	b.regionRoutes = make(map[int]map[pathKey]struct{})
}

func (b *NavMeshCarveBoard) removeCacheEntryLocked(key pathKey) {
	entry := b.cache[key]
	if entry == nil {
		return
	}
	for region := range entry.stamps {
		if routes := b.regionRoutes[region]; routes != nil {
			delete(routes, key)
			if len(routes) == 0 {
				delete(b.regionRoutes, region)
			}
		}
	}
	delete(b.cache, key)
}

func (b *NavMeshCarveBoard) indexPathLocked(key pathKey, steps []PathStep) map[int]uint64 {
	stamps := make(map[int]uint64)
	seen := make(map[int]struct{})
	for _, step := range steps {
		region := regionOf(b.cfg, step.X, step.Y)
		if _, ok := seen[region]; ok {
			continue
		}
		seen[region] = struct{}{}
		stamps[region] = b.regionStamp[region]
		if b.regionRoutes[region] == nil {
			b.regionRoutes[region] = make(map[pathKey]struct{})
		}
		b.regionRoutes[region][key] = struct{}{}
	}
	return stamps
}

func (b *NavMeshCarveBoard) stampsCurrentLocked(stamps map[int]uint64) bool {
	for region, stamp := range stamps {
		if region >= len(b.regionStamp) || b.regionStamp[region] != stamp {
			return false
		}
	}
	return true
}

// Config returns the bounds the board was built with.
func (b *NavMeshCarveBoard) Config() (NavMeshConfig, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg, nil
}

// Configure replaces the bounds after validating every registered rectangle.
// A successful configuration advances the mesh generation and clears the cache.
func (b *NavMeshCarveBoard) Configure(cfg NavMeshConfig) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if err := validateConfig(cfg); err != nil {
		return b.rejectLocked(err)
	}
	for _, obstacle := range b.obstacles {
		view := obstacle.view
		if err := validateRectangle(cfg, view.X, view.Y, view.Width, view.Height); err != nil {
			return b.rejectLocked(err)
		}
	}

	oldWidth := b.cfg.Width
	oldBlocked := b.blockedCount
	newCells := cfg.Width * cfg.Height
	newBlocked := make([]int, newCells)
	if oldWidth == cfg.Width {
		copy(newBlocked, oldBlocked)
	} else {
		for index, count := range oldBlocked {
			if count == 0 {
				continue
			}
			x := index % oldWidth
			y := index / oldWidth
			newBlocked[cellIndex(cfg, x, y)] = count
		}
	}

	_, _, regionCount := regionLayout(cfg)
	newRegionCarved := make([]int, regionCount)
	for index, count := range newBlocked {
		if count > 0 {
			region := regionOf(cfg, index%cfg.Width, index/cfg.Width)
			newRegionCarved[region]++
		}
	}

	b.cfg = cfg
	b.blockedCount = newBlocked
	b.regionCarved = newRegionCarved
	b.regionStamp = make([]uint64, regionCount)
	b.bfsMark = make([]uint32, newCells)
	b.bfsParent = make([]int, newCells)
	b.bfsQueue = make([]int, 0, newCells)
	b.bfsEpoch = 0
	b.compactAt = 0
	for _, obstacle := range b.obstacles {
		if obstacle.carved {
			obstacle.cells = rectangleCells(cfg, obstacle.view.X, obstacle.view.Y,
				obstacle.view.Width, obstacle.view.Height)
		}
	}
	b.clearCacheLocked()
	b.meshGeneration++
	b.refreshStatsLocked()
	return nil
}

// MeshGeneration reports the current mesh generation.
func (b *NavMeshCarveBoard) MeshGeneration() (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.meshGeneration, nil
}

// Revision reports the current board revision.
func (b *NavMeshCarveBoard) Revision() (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revision, nil
}

// Stats returns a consistent snapshot of the board counters.
func (b *NavMeshCarveBoard) Stats() (NavMeshStats, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.statsLocked(), nil
}

// AddObstacle registers one axis-aligned obstacle. A fresh obstacle is not carved.
func (b *NavMeshCarveBoard) AddObstacle(obstacleID string, x, y, width, height int) (ObstacleView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if obstacleID == "" {
		return ObstacleView{}, b.rejectLocked(fmt.Errorf("%w: obstacle id is empty", ErrInvalidArgument))
	}
	if err := validateRectangle(b.cfg, x, y, width, height); err != nil {
		return ObstacleView{}, b.rejectLocked(err)
	}
	if _, exists := b.obstacles[obstacleID]; exists {
		return ObstacleView{}, b.rejectLocked(fmt.Errorf("%w: %s", ErrObstacleExists, obstacleID))
	}
	if len(b.obstacles) >= b.cfg.MaxObstacles {
		return ObstacleView{}, b.rejectLocked(fmt.Errorf("%w: %s", ErrObstacleLimit, obstacleID))
	}

	b.revision++
	b.sequence++
	view := ObstacleView{
		ObstacleID:      obstacleID,
		X:               x,
		Y:               y,
		Width:           width,
		Height:          height,
		Carved:          false,
		CarveGeneration: 0,
		Revision:        b.revision,
	}
	b.obstacles[obstacleID] = &navObstacle{view: view, seq: b.sequence}
	b.refreshStatsLocked()
	return view, nil
}

// RemoveObstacle removes one uncarved obstacle.
func (b *NavMeshCarveBoard) RemoveObstacle(obstacleID string) (ObstacleView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if obstacleID == "" {
		return ObstacleView{}, b.rejectLocked(fmt.Errorf("%w: obstacle id is empty", ErrInvalidArgument))
	}
	obstacle, ok := b.obstacles[obstacleID]
	if !ok {
		return ObstacleView{}, b.rejectLocked(fmt.Errorf("%w: %s", ErrObstacleUnknown, obstacleID))
	}
	if obstacle.carved {
		return ObstacleView{}, b.rejectLocked(fmt.Errorf("%w: %s", ErrObstacleCarved, obstacleID))
	}

	view := obstacle.view
	delete(b.obstacles, obstacleID)
	b.revision++
	b.refreshStatsLocked()
	return view, nil
}

// Obstacle reports one registered obstacle.
func (b *NavMeshCarveBoard) Obstacle(obstacleID string) (ObstacleView, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if obstacleID == "" {
		return ObstacleView{}, false, b.rejectLocked(fmt.Errorf("%w: obstacle id is empty", ErrInvalidArgument))
	}
	obstacle, ok := b.obstacles[obstacleID]
	if !ok {
		return ObstacleView{}, false, nil
	}
	return obstacle.view, true, nil
}

// Obstacles reports every registered obstacle in ascending identifier order.
func (b *NavMeshCarveBoard) Obstacles() ([]ObstacleView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	ids := make([]string, 0, len(b.obstacles))
	for id := range b.obstacles {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	views := make([]ObstacleView, 0, len(ids))
	for _, id := range ids {
		views = append(views, b.obstacles[id].view)
	}
	return views, nil
}

// MoveObstacle relocates one obstacle. A carved obstacle is restored at the old
// origin and carved again at the new origin under a fresh carve generation.
func (b *NavMeshCarveBoard) MoveObstacle(obstacleID string, x, y int, meshGeneration uint64) (ObstacleView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if obstacleID == "" {
		return ObstacleView{}, b.rejectLocked(fmt.Errorf("%w: obstacle id is empty", ErrInvalidArgument))
	}
	obstacle, ok := b.obstacles[obstacleID]
	if !ok {
		return ObstacleView{}, b.rejectLocked(fmt.Errorf("%w: %s", ErrObstacleUnknown, obstacleID))
	}
	old := obstacle.view
	if err := validateRectangle(b.cfg, x, y, old.Width, old.Height); err != nil {
		return ObstacleView{}, b.rejectLocked(fmt.Errorf("%w: %w", ErrInvalidArgument, ErrCellOutOfRange))
	}
	if meshGeneration != b.meshGeneration {
		return ObstacleView{}, b.rejectLocked(fmt.Errorf("%w: supplied %d, current %d",
			ErrStaleMesh, meshGeneration, b.meshGeneration))
	}

	oldCells := obstacle.cells
	b.changeBlockedLocked(oldCells, -1)
	b.bumpRegionsLocked(old.X, old.Y, old.Width, old.Height)

	obstacle.view.X = x
	obstacle.view.Y = y

	if obstacle.carved {
		newCells := rectangleCells(b.cfg, x, y, old.Width, old.Height)
		b.carveSequence++
		obstacle.carveGen = b.carveSequence
		obstacle.cells = newCells
		obstacle.view.Carved = true
		obstacle.view.CarveGeneration = obstacle.carveGen
		b.changeBlockedLocked(newCells, 1)
		b.bumpRegionsLocked(x, y, old.Width, old.Height)
	}

	b.revision++
	b.meshGeneration++
	b.stats.Moves++
	obstacle.view.Revision = b.revision
	b.clearCacheLocked()
	b.refreshStatsLocked()
	return obstacle.view, nil
}

// Carve removes one obstacle rectangle from the walkable grid and assigns a
// fresh carve generation.
func (b *NavMeshCarveBoard) Carve(obstacleID string, meshGeneration uint64) (CarveReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if obstacleID == "" {
		return CarveReport{}, b.rejectLocked(fmt.Errorf("%w: obstacle id is empty", ErrInvalidArgument))
	}
	obstacle, ok := b.obstacles[obstacleID]
	if !ok {
		return CarveReport{}, b.rejectLocked(fmt.Errorf("%w: %s", ErrObstacleUnknown, obstacleID))
	}
	if obstacle.carved {
		return CarveReport{}, b.rejectLocked(fmt.Errorf("%w: %s", ErrObstacleCarved, obstacleID))
	}
	if meshGeneration != b.meshGeneration {
		return CarveReport{}, b.rejectLocked(fmt.Errorf("%w: supplied %d, current %d",
			ErrStaleMesh, meshGeneration, b.meshGeneration))
	}

	view := obstacle.view
	cells := rectangleCells(b.cfg, view.X, view.Y, view.Width, view.Height)
	b.carveSequence++
	generation := b.carveSequence

	obstacle.carved = true
	obstacle.carveGen = generation
	obstacle.cells = cells
	obstacle.view.Carved = true
	obstacle.view.CarveGeneration = generation

	b.changeBlockedLocked(cells, 1)
	b.bumpRegionsLocked(view.X, view.Y, view.Width, view.Height)
	b.revision++
	b.meshGeneration++
	b.stats.Carves++
	obstacle.view.Revision = b.revision
	b.clearCacheLocked()
	b.refreshStatsLocked()

	return CarveReport{
		ObstacleID:     obstacleID,
		Generation:     generation,
		Cells:          len(cells),
		MeshGeneration: b.meshGeneration,
		Revision:       b.revision,
	}, nil
}

// Uncarve restores the exact cells of a carved obstacle after verifying its
// current carve generation and the caller's mesh generation.
func (b *NavMeshCarveBoard) Uncarve(obstacleID string, carveGeneration, meshGeneration uint64) (CarveReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if obstacleID == "" {
		return CarveReport{}, b.rejectLocked(fmt.Errorf("%w: obstacle id is empty", ErrInvalidArgument))
	}
	obstacle, ok := b.obstacles[obstacleID]
	if !ok {
		return CarveReport{}, b.rejectLocked(fmt.Errorf("%w: %s", ErrObstacleUnknown, obstacleID))
	}
	if !obstacle.carved {
		return CarveReport{}, b.rejectLocked(fmt.Errorf("%w: %s", ErrObstacleClear, obstacleID))
	}
	if carveGeneration != obstacle.carveGen {
		return CarveReport{}, b.rejectLocked(fmt.Errorf("%w: obstacle %s supplied %d, current %d",
			ErrStaleCarve, obstacleID, carveGeneration, obstacle.carveGen))
	}
	if meshGeneration != b.meshGeneration {
		return CarveReport{}, b.rejectLocked(fmt.Errorf("%w: supplied %d, current %d",
			ErrStaleMesh, meshGeneration, b.meshGeneration))
	}
	for _, index := range obstacle.cells {
		if index < 0 || index >= len(b.blockedCount) || b.blockedCount[index] <= 0 {
			return CarveReport{}, b.rejectLocked(fmt.Errorf("%w: carve region for %s is not present",
				ErrInvariant, obstacleID))
		}
	}

	view := obstacle.view
	generation := obstacle.carveGen
	cells := obstacle.cells
	cellCount := len(cells)

	b.changeBlockedLocked(cells, -1)
	b.bumpRegionsLocked(view.X, view.Y, view.Width, view.Height)

	obstacle.carved = false
	obstacle.carveGen = 0
	obstacle.cells = nil
	obstacle.view.Carved = false
	obstacle.view.CarveGeneration = 0

	b.revision++
	b.meshGeneration++
	b.stats.Uncaves++
	obstacle.view.Revision = b.revision
	b.clearCacheLocked()
	b.refreshStatsLocked()

	return CarveReport{
		ObstacleID:     obstacleID,
		Generation:     generation,
		Cells:          cellCount,
		MeshGeneration: b.meshGeneration,
		Revision:       b.revision,
	}, nil
}

// CarveGeneration reports the current carve generation of one obstacle.
func (b *NavMeshCarveBoard) CarveGeneration(obstacleID string) (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if obstacleID == "" {
		return 0, b.rejectLocked(fmt.Errorf("%w: obstacle id is empty", ErrInvalidArgument))
	}
	obstacle, ok := b.obstacles[obstacleID]
	if !ok {
		return 0, b.rejectLocked(fmt.Errorf("%w: %s", ErrObstacleUnknown, obstacleID))
	}
	return obstacle.carveGen, nil
}

// Carved reports every carved obstacle in ascending identifier order.
func (b *NavMeshCarveBoard) Carved() ([]CarveRecord, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	ids := make([]string, 0, b.countCarvedLocked())
	for id, obstacle := range b.obstacles {
		if obstacle.carved {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	records := make([]CarveRecord, 0, len(ids))
	for _, id := range ids {
		obstacle := b.obstacles[id]
		records = append(records, CarveRecord{
			ObstacleID: id,
			Generation: obstacle.carveGen,
			Cells:      len(obstacle.cells),
		})
	}
	return records, nil
}

// Blocked reports whether one cell has a positive carve reference count.
func (b *NavMeshCarveBoard) Blocked(x, y int) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !inMesh(b.cfg, x, y) {
		return false, b.rejectLocked(fmt.Errorf("%w: (%d,%d)", ErrCellOutOfRange, x, y))
	}
	return b.blockedCount[cellIndex(b.cfg, x, y)] > 0, nil
}

// Walkable reports whether one cell is inside the mesh and not carved out.
func (b *NavMeshCarveBoard) Walkable(x, y int) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !inMesh(b.cfg, x, y) {
		return false, b.rejectLocked(fmt.Errorf("%w: (%d,%d)", ErrCellOutOfRange, x, y))
	}
	return b.blockedCount[cellIndex(b.cfg, x, y)] == 0, nil
}

func (b *NavMeshCarveBoard) nextBFSGenerationLocked() uint32 {
	b.bfsEpoch++
	if b.bfsEpoch == 0 {
		b.bfsMark = make([]uint32, len(b.blockedCount))
		b.bfsEpoch = 1
	}
	return b.bfsEpoch
}

func (b *NavMeshCarveBoard) searchPathLocked(start, target int) ([]PathStep, error) {
	width := b.cfg.Width
	height := b.cfg.Height
	epoch := b.nextBFSGenerationLocked()
	mark := b.bfsMark
	parent := b.bfsParent
	queue := b.bfsQueue[:0]
	if cap(queue) < len(b.blockedCount) {
		queue = make([]int, 0, len(b.blockedCount))
		b.bfsQueue = queue
	}

	mark[start] = epoch
	parent[start] = -1
	queue = append(queue, start)

	for head := 0; head < len(queue); head++ {
		current := queue[head]
		if current == target {
			break
		}
		x := current % width
		y := current / width

		if x > 0 {
			next := current - 1
			if b.blockedCount[next] == 0 && mark[next] != epoch {
				mark[next] = epoch
				parent[next] = current
				queue = append(queue, next)
			}
		}
		if x+1 < width {
			next := current + 1
			if b.blockedCount[next] == 0 && mark[next] != epoch {
				mark[next] = epoch
				parent[next] = current
				queue = append(queue, next)
			}
		}
		if y > 0 {
			next := current - width
			if b.blockedCount[next] == 0 && mark[next] != epoch {
				mark[next] = epoch
				parent[next] = current
				queue = append(queue, next)
			}
		}
		if y+1 < height {
			next := current + width
			if b.blockedCount[next] == 0 && mark[next] != epoch {
				mark[next] = epoch
				parent[next] = current
				queue = append(queue, next)
			}
		}
	}

	if mark[target] != epoch {
		return nil, ErrUnreachable
	}

	steps := make([]PathStep, 0)
	for current := target; ; current = parent[current] {
		steps = append(steps, PathStep{X: current % width, Y: current / width})
		if current == start {
			break
		}
	}
	for left, right := 0, len(steps)-1; left < right; left, right = left+1, right-1 {
		steps[left], steps[right] = steps[right], steps[left]
	}
	return steps, nil
}

func (b *NavMeshCarveBoard) reachableLocked(start, target int) bool {
	epoch := b.nextBFSGenerationLocked()
	mark := b.bfsMark
	width := b.cfg.Width
	height := b.cfg.Height
	queue := b.bfsQueue[:0]
	if cap(queue) < len(b.blockedCount) {
		queue = make([]int, 0, len(b.blockedCount))
		b.bfsQueue = queue
	}

	mark[start] = epoch
	queue = append(queue, start)
	for head := 0; head < len(queue); head++ {
		current := queue[head]
		if current == target {
			return true
		}
		x := current % width
		y := current / width
		neighbors := [4]int{}
		count := 0
		if x > 0 {
			neighbors[count] = current - 1
			count++
		}
		if x+1 < width {
			neighbors[count] = current + 1
			count++
		}
		if y > 0 {
			neighbors[count] = current - width
			count++
		}
		if y+1 < height {
			neighbors[count] = current + width
			count++
		}
		for i := 0; i < count; i++ {
			next := neighbors[i]
			if b.blockedCount[next] == 0 && mark[next] != epoch {
				mark[next] = epoch
				queue = append(queue, next)
			}
		}
	}
	return false
}

// Path returns a shortest four-neighbor route for the current mesh generation.
func (b *NavMeshCarveBoard) Path(fromX, fromY, toX, toY int, meshGeneration uint64) (PathView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !inMesh(b.cfg, fromX, fromY) {
		return PathView{}, b.rejectLocked(fmt.Errorf("%w: origin (%d,%d)", ErrCellOutOfRange, fromX, fromY))
	}
	if !inMesh(b.cfg, toX, toY) {
		return PathView{}, b.rejectLocked(fmt.Errorf("%w: destination (%d,%d)", ErrCellOutOfRange, toX, toY))
	}
	if meshGeneration != b.meshGeneration {
		return PathView{}, b.rejectLocked(fmt.Errorf("%w: supplied %d, current %d",
			ErrStaleMesh, meshGeneration, b.meshGeneration))
	}

	from := cellIndex(b.cfg, fromX, fromY)
	to := cellIndex(b.cfg, toX, toY)
	if b.blockedCount[from] > 0 {
		return PathView{}, b.rejectLocked(fmt.Errorf("%w: origin (%d,%d)", ErrCellBlocked, fromX, fromY))
	}
	if b.blockedCount[to] > 0 {
		return PathView{}, b.rejectLocked(fmt.Errorf("%w: destination (%d,%d)", ErrCellBlocked, toX, toY))
	}

	key := pathKey{fromX: fromX, fromY: fromY, toX: toX, toY: toY}
	if entry, ok := b.cache[key]; ok && entry.meshGen == b.meshGeneration &&
		b.stampsCurrentLocked(entry.stamps) {
		view := entry.path
		view.Cached = true
		entry.path.Cached = true
		b.stats.Paths++
		return view, nil
	}
	if _, ok := b.cache[key]; ok {
		b.removeCacheEntryLocked(key)
	}

	steps, err := b.searchPathLocked(from, to)
	if err != nil {
		return PathView{}, b.rejectLocked(err)
	}

	view := PathView{
		FromX:          fromX,
		FromY:          fromY,
		ToX:            toX,
		ToY:            toY,
		Length:         len(steps),
		Steps:          steps,
		MeshGeneration: b.meshGeneration,
		Cached:         false,
	}
	stamps := b.indexPathLocked(key, steps)
	b.cache[key] = &navPathCache{path: view, meshGen: b.meshGeneration, stamps: stamps}
	b.stats.Paths++
	return view, nil
}

// Reachable reports connectivity without populating the route cache.
func (b *NavMeshCarveBoard) Reachable(fromX, fromY, toX, toY int, meshGeneration uint64) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !inMesh(b.cfg, fromX, fromY) {
		return false, b.rejectLocked(fmt.Errorf("%w: origin (%d,%d)", ErrCellOutOfRange, fromX, fromY))
	}
	if !inMesh(b.cfg, toX, toY) {
		return false, b.rejectLocked(fmt.Errorf("%w: destination (%d,%d)", ErrCellOutOfRange, toX, toY))
	}
	if meshGeneration != b.meshGeneration {
		return false, b.rejectLocked(fmt.Errorf("%w: supplied %d, current %d",
			ErrStaleMesh, meshGeneration, b.meshGeneration))
	}
	from := cellIndex(b.cfg, fromX, fromY)
	to := cellIndex(b.cfg, toX, toY)
	if b.blockedCount[from] > 0 || b.blockedCount[to] > 0 {
		return false, b.rejectLocked(ErrCellBlocked)
	}
	return b.reachableLocked(from, to), nil
}

// ClearCache drops every cached route and reports how many were dropped.
func (b *NavMeshCarveBoard) ClearCache() (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	dropped := len(b.cache)
	b.clearCacheLocked()
	return dropped, nil
}

// CachedPaths reports how many routes are currently cached.
func (b *NavMeshCarveBoard) CachedPaths() (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.cache), nil
}

func (b *NavMeshCarveBoard) regionViewLocked(region int) RegionView {
	cols, _, _ := regionLayout(b.cfg)
	column := region % cols
	row := region / cols
	edge := b.cfg.RegionSize
	x0 := column * edge
	y0 := row * edge
	x1 := x0 + edge
	if x1 > b.cfg.Width {
		x1 = b.cfg.Width
	}
	y1 := y0 + edge
	if y1 > b.cfg.Height {
		y1 = b.cfg.Height
	}
	cells := (x1 - x0) * (y1 - y0)
	return RegionView{
		Region: region,
		Cells:  cells,
		Carved: b.regionCarved[region],
		Stamp:  b.regionStamp[region],
	}
}

// RegionAt reports the cache region containing one cell.
func (b *NavMeshCarveBoard) RegionAt(x, y int) (RegionView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !inMesh(b.cfg, x, y) {
		return RegionView{}, b.rejectLocked(fmt.Errorf("%w: (%d,%d)", ErrCellOutOfRange, x, y))
	}
	return b.regionViewLocked(regionOf(b.cfg, x, y)), nil
}

// Regions reports every cache region in ascending region order.
func (b *NavMeshCarveBoard) Regions() ([]RegionView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, _, count := regionLayout(b.cfg)
	regions := make([]RegionView, 0, count)
	for region := 0; region < count; region++ {
		regions = append(regions, b.regionViewLocked(region))
	}
	return regions, nil
}

// Compact inspects one bounded contiguous segment of the region cursor and
// removes stale cached routes from those regions.
func (b *NavMeshCarveBoard) Compact() (CompactReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.stats.Compactions++
	_, _, regionCount := regionLayout(b.cfg)
	report := CompactReport{Regions: regionCount, Generation: b.meshGeneration}
	if regionCount == 0 {
		report.BudgetLeft = b.cfg.CompactBudget
		return report, nil
	}
	if b.compactAt < 0 || b.compactAt >= regionCount {
		b.compactAt = 0
	}

	start := b.compactAt
	available := regionCount - start
	inspected := b.cfg.CompactBudget
	if inspected > available {
		inspected = available
	}
	end := start + inspected
	report.Inspected = inspected
	report.Remaining = regionCount - end
	report.BudgetLeft = b.cfg.CompactBudget - inspected

	staleKeys := make(map[pathKey]struct{})
	for region := start; region < end; region++ {
		for key := range b.regionRoutes[region] {
			entry := b.cache[key]
			if entry != nil && entry.meshGen != b.meshGeneration {
				staleKeys[key] = struct{}{}
			}
		}
	}
	for key := range staleKeys {
		b.removeCacheEntryLocked(key)
		report.Dropped++
	}

	b.compactAt = end
	if b.compactAt >= regionCount {
		b.compactAt = 0
	}
	if report.Dropped > 0 {
		b.meshGeneration++
		report.Generation = b.meshGeneration
	}
	b.refreshStatsLocked()
	return report, nil
}

// Validate checks the grid, obstacle records, carve generations, cache and counters.
func (b *NavMeshCarveBoard) Validate() error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if err := validateConfig(b.cfg); err != nil {
		return fmt.Errorf("%w: %v", ErrInvariant, err)
	}
	cellCount := b.cfg.Width * b.cfg.Height
	_, _, regionCount := regionLayout(b.cfg)
	if len(b.blockedCount) != cellCount || len(b.bfsMark) != cellCount ||
		len(b.bfsParent) != cellCount {
		return fmt.Errorf("%w: grid arrays have wrong size", ErrInvariant)
	}
	if len(b.regionCarved) != regionCount || len(b.regionStamp) != regionCount {
		return fmt.Errorf("%w: region arrays have wrong size", ErrInvariant)
	}
	if b.stats.MeshGeneration != b.meshGeneration || b.stats.Revision != b.revision {
		return fmt.Errorf("%w: generation counters disagree", ErrInvariant)
	}
	if b.stats.Obstacles != len(b.obstacles) {
		return fmt.Errorf("%w: obstacle counter disagrees", ErrInvariant)
	}

	coverage := make([]int, cellCount)
	regionCounts := make([]int, regionCount)
	carvedCount := 0
	for id, obstacle := range b.obstacles {
		view := obstacle.view
		if view.ObstacleID != id {
			return fmt.Errorf("%w: obstacle map key and view id disagree", ErrInvariant)
		}
		if view.Width != obstacle.view.Width || view.Height != obstacle.view.Height {
			return fmt.Errorf("%w: obstacle geometry changed", ErrInvariant)
		}
		if err := validateRectangle(b.cfg, view.X, view.Y, view.Width, view.Height); err != nil {
			return fmt.Errorf("%w: %v", ErrInvariant, err)
		}
		expectedCells := rectangleCells(b.cfg, view.X, view.Y, view.Width, view.Height)
		if obstacle.carved {
			carvedCount++
			if !view.Carved || obstacle.carveGen == 0 || view.CarveGeneration != obstacle.carveGen {
				return fmt.Errorf("%w: carved generation mismatch for %s", ErrInvariant, id)
			}
			if !sameInts(obstacle.cells, expectedCells) {
				return fmt.Errorf("%w: carve cells mismatch for %s", ErrInvariant, id)
			}
			for _, index := range obstacle.cells {
				if index < 0 || index >= cellCount || b.blockedCount[index] <= 0 {
					return fmt.Errorf("%w: carve cell is absent from grid for %s", ErrInvariant, id)
				}
				coverage[index]++
			}
		} else {
			if view.Carved || obstacle.carveGen != 0 || view.CarveGeneration != 0 || len(obstacle.cells) != 0 {
				return fmt.Errorf("%w: uncarved obstacle has carve state for %s", ErrInvariant, id)
			}
		}
	}
	if carvedCount != b.stats.Carved {
		return fmt.Errorf("%w: carved counter disagrees", ErrInvariant)
	}
	blockedUnique := 0
	for index, count := range b.blockedCount {
		if count == 0 {
			continue
		}
		blockedUnique++
		if coverage[index] != count {
			return fmt.Errorf("%w: grid reference count disagrees at cell %d", ErrInvariant, index)
		}
		region := regionOf(b.cfg, index%b.cfg.Width, index/b.cfg.Width)
		regionCounts[region]++
	}
	if blockedUnique != b.stats.Cells {
		return fmt.Errorf("%w: blocked cell counter disagrees", ErrInvariant)
	}
	for region, count := range regionCounts {
		if b.regionCarved[region] != count {
			return fmt.Errorf("%w: region %d carved count disagrees", ErrInvariant, region)
		}
	}
	if b.compactAt < 0 || b.compactAt >= regionCount {
		return fmt.Errorf("%w: compaction cursor is out of range", ErrInvariant)
	}

	for key, entry := range b.cache {
		if entry == nil {
			return fmt.Errorf("%w: nil cache entry", ErrInvariant)
		}
		route := entry.path
		if entry.meshGen != b.meshGeneration || route.MeshGeneration != b.meshGeneration {
			return fmt.Errorf("%w: cached route is not current", ErrInvariant)
		}
		if route.FromX != key.fromX || route.FromY != key.fromY ||
			route.ToX != key.toX || route.ToY != key.toY {
			return fmt.Errorf("%w: cache key disagrees with route endpoints", ErrInvariant)
		}
		if len(route.Steps) != route.Length || route.Length <= 0 {
			return fmt.Errorf("%w: route length disagrees", ErrInvariant)
		}
		for i, step := range route.Steps {
			if !inMesh(b.cfg, step.X, step.Y) {
				return fmt.Errorf("%w: route step outside mesh", ErrInvariant)
			}
			index := cellIndex(b.cfg, step.X, step.Y)
			if b.blockedCount[index] != 0 {
				return fmt.Errorf("%w: route crosses a carved cell", ErrInvariant)
			}
			if i == 0 {
				if step.X != route.FromX || step.Y != route.FromY {
					return fmt.Errorf("%w: route start disagrees", ErrInvariant)
				}
			} else {
				previous := route.Steps[i-1]
				if absInt(step.X-previous.X)+absInt(step.Y-previous.Y) != 1 {
					return fmt.Errorf("%w: route is not four-neighbor contiguous", ErrInvariant)
				}
			}
		}
		last := route.Steps[len(route.Steps)-1]
		if last.X != route.ToX || last.Y != route.ToY {
			return fmt.Errorf("%w: route end disagrees", ErrInvariant)
		}
		for region, stamp := range entry.stamps {
			if region < 0 || region >= regionCount || b.regionStamp[region] != stamp {
				return fmt.Errorf("%w: route region stamp is stale", ErrInvariant)
			}
			if _, ok := b.regionRoutes[region][key]; !ok {
				return fmt.Errorf("%w: route region index missing", ErrInvariant)
			}
		}
	}
	for region, routes := range b.regionRoutes {
		if region < 0 || region >= regionCount {
			return fmt.Errorf("%w: region index out of range", ErrInvariant)
		}
		for key := range routes {
			if _, ok := b.cache[key]; !ok {
				return fmt.Errorf("%w: region index points to missing route", ErrInvariant)
			}
		}
	}
	return nil
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

// Snapshot exports the canonical board state as JSON. Cached routes are excluded.
func (b *NavMeshCarveBoard) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	payload := snapshotPayload{
		Format:         snapshotFormat,
		Version:        snapshotVersion,
		Config:         b.cfg,
		MeshGeneration: b.meshGeneration,
		CarveSequence:  b.carveSequence,
		Revision:       b.revision,
		Sequence:       b.sequence,
		CompactAt:      b.compactAt,
		Stats:          b.statsLocked(),
		Obstacles:      make([]snapshotObstacle, 0, len(b.obstacles)),
	}
	ids := make([]string, 0, len(b.obstacles))
	for id := range b.obstacles {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		obstacle := b.obstacles[id]
		item := snapshotObstacle{
			ID:              obstacle.view.ObstacleID,
			X:               obstacle.view.X,
			Y:               obstacle.view.Y,
			Width:           obstacle.view.Width,
			Height:          obstacle.view.Height,
			Carved:          obstacle.carved,
			CarveGeneration: obstacle.carveGen,
			Revision:        obstacle.view.Revision,
			Seq:             obstacle.seq,
		}
		if obstacle.carved {
			item.Cells = append([]int(nil), obstacle.cells...)
		}
		payload.Obstacles = append(payload.Obstacles, item)
	}
	return json.MarshalIndent(payload, "", "  ")
}

func decodeSnapshot(data []byte) (*NavMeshCarveBoard, error) {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	if payload.Format != snapshotFormat || payload.Version != snapshotVersion {
		return nil, errors.New("unsupported snapshot format")
	}
	if err := validateConfig(payload.Config); err != nil {
		return nil, err
	}
	if payload.MeshGeneration == 0 || payload.Revision < 0 {
		return nil, errors.New("invalid snapshot generations")
	}
	if payload.CompactAt < 0 {
		return nil, errors.New("invalid compaction cursor")
	}

	board := newBoard(payload.Config)
	seen := make(map[string]struct{})
	maxCarveGeneration := uint64(0)
	for _, item := range payload.Obstacles {
		if item.ID == "" {
			return nil, errors.New("snapshot obstacle has empty id")
		}
		if _, duplicate := seen[item.ID]; duplicate {
			return nil, fmt.Errorf("duplicate snapshot obstacle %s", item.ID)
		}
		seen[item.ID] = struct{}{}
		if err := validateRectangle(payload.Config, item.X, item.Y, item.Width, item.Height); err != nil {
			return nil, err
		}

		obstacle := &navObstacle{
			view: ObstacleView{
				ObstacleID:      item.ID,
				X:               item.X,
				Y:               item.Y,
				Width:           item.Width,
				Height:          item.Height,
				Carved:          item.Carved,
				CarveGeneration: item.CarveGeneration,
				Revision:        item.Revision,
			},
			seq: item.Seq,
		}

		if item.Carved {
			if item.CarveGeneration == 0 {
				return nil, fmt.Errorf("carved snapshot obstacle %s has zero generation", item.ID)
			}
			expectedCells := rectangleCells(payload.Config, item.X, item.Y, item.Width, item.Height)
			if !sameInts(item.Cells, expectedCells) {
				return nil, fmt.Errorf("snapshot carve cells do not match rectangle for %s", item.ID)
			}
			obstacle.carved = true
			obstacle.carveGen = item.CarveGeneration
			obstacle.cells = append([]int(nil), item.Cells...)
			if item.CarveGeneration > maxCarveGeneration {
				maxCarveGeneration = item.CarveGeneration
			}
			for _, index := range obstacle.cells {
				board.blockedCount[index]++
			}
		} else if item.CarveGeneration != 0 || len(item.Cells) != 0 {
			return nil, fmt.Errorf("uncarved snapshot obstacle %s has carve state", item.ID)
		}
		board.obstacles[item.ID] = obstacle
	}

	_, _, regionCount := regionLayout(payload.Config)
	if payload.CompactAt >= regionCount {
		return nil, errors.New("compaction cursor outside snapshot regions")
	}
	for index, count := range board.blockedCount {
		if count > 0 {
			region := regionOf(payload.Config, index%payload.Config.Width, index/payload.Config.Width)
			board.regionCarved[region]++
		}
	}

	board.meshGeneration = payload.MeshGeneration
	board.carveSequence = payload.CarveSequence
	board.revision = payload.Revision
	board.sequence = payload.Sequence
	board.compactAt = payload.CompactAt
	board.stats = payload.Stats
	board.stats.MeshGeneration = board.meshGeneration
	board.stats.Revision = board.revision
	if board.carveSequence < maxCarveGeneration {
		return nil, errors.New("carve sequence is behind restored carve generations")
	}
	if err := board.Validate(); err != nil {
		return nil, err
	}
	return board, nil
}

// Restore atomically replaces the live board after fully validating the payload.
func (b *NavMeshCarveBoard) Restore(data []byte) error {
	candidate, err := decodeSnapshot(data)
	if err != nil {
		b.mu.Lock()
		b.stats.Rejected++
		b.mu.Unlock()
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfg = candidate.cfg
	b.meshGeneration = candidate.meshGeneration
	b.carveSequence = candidate.carveSequence
	b.revision = candidate.revision
	b.sequence = candidate.sequence
	b.obstacles = candidate.obstacles
	b.blockedCount = candidate.blockedCount
	b.regionCarved = candidate.regionCarved
	b.regionStamp = candidate.regionStamp
	b.cache = candidate.cache
	b.regionRoutes = candidate.regionRoutes
	b.compactAt = candidate.compactAt
	b.stats = candidate.stats
	b.bfsMark = candidate.bfsMark
	b.bfsParent = candidate.bfsParent
	b.bfsQueue = candidate.bfsQueue
	b.bfsEpoch = candidate.bfsEpoch
	return nil
}
