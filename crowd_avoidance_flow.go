package task

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"sort"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied. It is retained for compatibility with the original skeleton.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the crowd flow board.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrAgentUnknown    = errors.New("agent is not in the crowd")
	ErrAgentExists     = errors.New("agent is already in the crowd")
	ErrAgentLimit      = errors.New("crowd capacity reached")
	ErrCellUnknown     = errors.New("cell is not known")
	ErrBadSnapshot     = errors.New("malformed snapshot")
	ErrInvariant       = errors.New("neighbour grid invariant violated")
)

// CrowdConfig bounds one crowd flow board. MaxAgents may be smaller than the
// current crowd after a configuration change; existing agents are never
// dropped by a configuration or by a restore.
type CrowdConfig struct {
	MaxAgents      int // agents the board admits when adding new ones
	CellSize       int // edge of one neighbour grid cell in world units
	NeighborRadius int // distance within which two agents are neighbours
	Separation     int // separation push applied to each neighbour pair
	Speed          int // largest move one step may apply to one agent
	CompactBudget  int // cells one compaction pass may inspect
}

// CrowdAgentView reports the visible state of one crowd agent.
type CrowdAgentView struct {
	AgentID   string
	X         int
	Y         int
	VX        int
	VY        int
	Neighbors int
	Cell      int
	Revision  uint64
}

// CrowdCellView reports one neighbour grid cell.
type CrowdCellView struct {
	Cell   int
	X      int
	Y      int
	Agents int
}

// CrowdGridReport is the outcome of one neighbour grid rebuild.
type CrowdGridReport struct {
	Agents         int
	Cells          int
	Neighbors      int
	GridGeneration uint64
}

// CrowdStepReport is the outcome of one avoidance step.
type CrowdStepReport struct {
	Stepped    int
	Moved      int
	Cells      int
	Generation uint64
	Revision   uint64
}

// CrowdCompactionReport is the outcome of one bounded grid compaction pass.
type CrowdCompactionReport struct {
	Inspected  int // cells inspected in this pass
	Dropped    int // empty cells removed from the grid
	Cells      int // cells the grid currently holds
	Remaining  int // cells the pass did not reach before the cursor wrapped
	BudgetLeft int // cells the pass was allowed to inspect but did not
	Generation uint64
}

// CrowdReconcileReport is the outcome of one full grid reconciliation.
type CrowdReconcileReport struct {
	Agents     int
	Cells      int
	Neighbors  int
	Orphans    int
	Consistent bool
	Generation uint64
}

// CrowdStats counts the activity of one crowd flow board.
type CrowdStats struct {
	Agents      int
	Cells       int
	Neighbors   int
	Adds        int64
	Removes     int64
	Moves       int64
	Steps       int64
	Compactions int64
	Rejected    int64
	Generation  uint64
	Revision    uint64
}

// crowdAgent is one stored agent plus its grid cell.
type crowdAgent struct {
	view CrowdAgentView
	seq  uint64
}

// snapshotMagic prefixes every crowd flow snapshot payload.
var snapshotMagic = [8]byte{'C', 'R', 'D', 'F', 'L', 'W', '0', '1'}

const snapshotVersion uint16 = 1

// cellPackBits is the width of each coordinate packed into a cell identifier.
// World coordinates handled by the board are non-negative and far below 2^32.
const cellPackBits = 32

// cellKey encodes one non-negative cell coordinate pair as an opaque cell id.
func cellKey(cx, cy int) int {
	return (cx << cellPackBits) | int(cy&0xffffffff)
}

// cellCoords decodes a cell identifier back into its coordinate pair.
func cellCoords(key int) (cx, cy int) {
	return int(key >> cellPackBits), int(uint32(key))
}

// ringCells returns the half-width, in cells, of the square cell neighbourhood
// that is guaranteed to contain every cell holding a point within radius.
func ringCells(radius, cellSize int) int {
	if cellSize <= 0 {
		cellSize = 1
	}
	k := radius / cellSize
	if radius%cellSize != 0 {
		k++
	}
	if k < 1 {
		k = 1
	}
	return k
}

// flatCellGrid is a dense, coordinate-indexed acceleration of the sparse cell
// map. Ring queries index it directly instead of probing a hash map for every
// neighbouring cell. It is optional: when the cell coordinate bounding box is
// too large it stays nil and the map-backed ring scan is used instead.
type flatCellGrid struct {
	minCX   int
	minCY   int
	width   int
	height  int
	offsets []int // length slots+1; offsets[slot] is the start index in agents
	cursor  []int // reusable per-slot fill cursor
	agents  []*crowdAgent
}

// flatCellMaxSlots bounds the dense accelerator. Beyond it the board keeps
// the sparse map grid, so a huge coordinate spread cannot inflate the
// working set.
const flatCellMaxSlots = 1 << 20

// segment returns the flattened bucket of one cell coordinate, or nil when the
// coordinate lies outside the dense box.
func (f *flatCellGrid) segment(cx, cy int) []*crowdAgent {
	if cx < f.minCX || cy < f.minCY ||
		cx > f.minCX+f.width-1 || cy > f.minCY+f.height-1 {
		return nil
	}
	slot := (cx-f.minCX)*f.height + (cy - f.minCY)
	return f.agents[f.offsets[slot]:f.offsets[slot+1]]
}

// CrowdFlowBoard arbitrates the agent table, the neighbour grid, the
// separation step order and the compaction cursor shared by the add, move,
// step, query and restore paths.
type CrowdFlowBoard struct {
	cfg CrowdConfig

	mu             sync.Mutex
	generation     uint64
	revision       uint64
	gridGeneration uint64
	sequence       uint64
	agents         map[string]*crowdAgent
	grid           map[int][]string
	gridOf         map[string]int
	knownCells     map[int]struct{}
	gridDirty      bool
	idOrder        []string
	idPtrs         []*crowdAgent
	idOrderDirty   bool
	compactAt      int
	compactOrder   []int
	compactGridGen uint64
	flat           *flatCellGrid
	stats          CrowdStats
}

// NewCrowdFlowBoard builds a usable, empty board with the given bounds. The
// board starts at generation 1, grid generation 0 and revision 0.
func NewCrowdFlowBoard(cfg CrowdConfig) *CrowdFlowBoard {
	return &CrowdFlowBoard{
		cfg:          cfg,
		generation:   1,
		agents:       make(map[string]*crowdAgent),
		grid:         make(map[int][]string),
		gridOf:       make(map[string]int),
		knownCells:   make(map[int]struct{}),
		gridDirty:    true,
		idOrderDirty: true,
		stats:        CrowdStats{Generation: 1},
	}
}

// Config returns the bounds the board was built with.
func (b *CrowdFlowBoard) Config() (CrowdConfig, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg, nil
}

// Configure replaces the bounds without touching agents, positions or the
// crowd count. Every bound must be positive. MaxAgents may become smaller than
// the current crowd: existing agents are preserved and Count keeps reporting
// them. A successful configuration advances the generation and marks the
// neighbour grid stale.
func (b *CrowdFlowBoard) Configure(cfg CrowdConfig) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !validConfig(cfg) {
		b.stats.Rejected++
		return ErrInvalidArgument
	}
	b.cfg = cfg
	b.generation++
	b.gridDirty = true
	// The cell coordinate space depends on CellSize, so previously observed
	// cell identifiers and the compaction sweep order no longer apply.
	b.compactOrder = nil
	b.compactAt = 0
	b.compactGridGen = 0
	b.flat = nil
	// Cell identifiers are packed from cell coordinates; a new CellSize
	// defines a fresh coordinate space, so the observed-cell registry is
	// rebuilt from the preserved agent table under the new mapping.
	known := make(map[int]struct{}, len(b.agents))
	for _, agent := range b.agents {
		known[b.cellOfLocked(agent.view.X, agent.view.Y)] = struct{}{}
	}
	b.knownCells = known
	return nil
}

func validConfig(cfg CrowdConfig) bool {
	return cfg.MaxAgents > 0 &&
		cfg.CellSize > 0 &&
		cfg.NeighborRadius > 0 &&
		cfg.Separation > 0 &&
		cfg.Speed > 0 &&
		cfg.CompactBudget > 0
}

// Generation reports the current board generation. It advances on every
// accepted configuration and every accepted step; registering, removing and
// moving agents and rebuilding the grid leave it unchanged.
func (b *CrowdFlowBoard) Generation() (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation, nil
}

// Revision reports the current revision of the board. It advances on every
// accepted registration, removal, move and step.
func (b *CrowdFlowBoard) Revision() (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revision, nil
}

// Stats returns the counters of the board.
func (b *CrowdFlowBoard) Stats() (CrowdStats, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	stats := b.stats
	stats.Agents = len(b.agents)
	stats.Cells = b.stats.Cells
	stats.Neighbors = b.stats.Neighbors
	stats.Generation = b.generation
	stats.Revision = b.revision
	return stats, nil
}

// AddAgent registers one agent at one position. The identifier must not be
// empty and must be unused, both coordinates must not be negative and the crowd
// must stay within MaxAgents.
func (b *CrowdFlowBoard) AddAgent(agentID string, x, y int) (CrowdAgentView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if agentID == "" {
		b.stats.Rejected++
		return CrowdAgentView{}, ErrInvalidArgument
	}
	if x < 0 || y < 0 {
		b.stats.Rejected++
		return CrowdAgentView{}, ErrInvalidArgument
	}
	if _, exists := b.agents[agentID]; exists {
		b.stats.Rejected++
		return CrowdAgentView{}, ErrAgentExists
	}
	if len(b.agents) >= b.cfg.MaxAgents {
		b.stats.Rejected++
		return CrowdAgentView{}, ErrAgentLimit
	}

	b.revision++
	b.sequence++
	view := CrowdAgentView{
		AgentID:  agentID,
		X:        x,
		Y:        y,
		Cell:     b.cellOfLocked(x, y),
		Revision: b.revision,
	}
	b.agents[agentID] = &crowdAgent{view: view, seq: b.sequence}
	b.knownCells[view.Cell] = struct{}{}
	b.idOrderDirty = true
	// The new agent is not in any cached bucket until the grid is rebuilt.
	b.gridDirty = true
	b.stats.Adds++
	return view, nil
}

// RemoveAgent removes one agent. The identifier must exist.
func (b *CrowdFlowBoard) RemoveAgent(agentID string) (CrowdAgentView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	agent, ok := b.agents[agentID]
	if !ok {
		b.stats.Rejected++
		return CrowdAgentView{}, ErrAgentUnknown
	}
	removed := agent.view
	delete(b.agents, agentID)
	b.idOrderDirty = true
	b.revision++
	b.stats.Removes++
	b.gridDirty = true
	return removed, nil
}

// Agent reports one crowd agent.
func (b *CrowdFlowBoard) Agent(agentID string) (CrowdAgentView, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	agent, ok := b.agents[agentID]
	if !ok {
		return CrowdAgentView{}, false, nil
	}
	return agent.view, true, nil
}

// Agents reports every crowd agent in ascending identifier order.
func (b *CrowdFlowBoard) Agents() ([]CrowdAgentView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ptrs := b.orderedLocked()
	views := make([]CrowdAgentView, 0, len(ptrs))
	for _, agent := range ptrs {
		views = append(views, agent.view)
	}
	return views, nil
}

// MoveAgent changes the position of one agent. Both coordinates must not be
// negative. The neighbour grid is marked stale.
func (b *CrowdFlowBoard) MoveAgent(agentID string, x, y int) (CrowdAgentView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	agent, ok := b.agents[agentID]
	if !ok {
		b.stats.Rejected++
		return CrowdAgentView{}, ErrAgentUnknown
	}
	if x < 0 || y < 0 {
		b.stats.Rejected++
		return CrowdAgentView{}, ErrInvalidArgument
	}
	b.revision++
	agent.view.X = x
	agent.view.Y = y
	agent.view.VX = 0
	agent.view.VY = 0
	agent.view.Revision = b.revision
	b.knownCells[b.cellOfLocked(x, y)] = struct{}{}
	b.stats.Moves++
	b.gridDirty = true
	return agent.view, nil
}

// Neighbors reports every neighbour of one agent in ascending identifier order.
// The answer is taken from the neighbour grid and the grid is rebuilt when it
// is stale, so a capacity change, a move, an add or a remove is visible to the
// next query.
func (b *CrowdFlowBoard) Neighbors(agentID string) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	agent, ok := b.agents[agentID]
	if !ok {
		b.stats.Rejected++
		return nil, ErrAgentUnknown
	}
	b.ensureGridLocked()

	radius := int64(b.cfg.NeighborRadius)
	radiusSquared := radius * radius
	minCX, maxCX, minCY, maxCY := b.ringBounds(agent.view.X, agent.view.Y)
	neighbors := make([]string, 0)

	if flat := b.flat; flat != nil {
		for cy := minCY; cy <= maxCY; cy++ {
			for cx := minCX; cx <= maxCX; cx++ {
				for _, other := range flat.segment(cx, cy) {
					if other == agent {
						continue
					}
					dx := int64(agent.view.X - other.view.X)
					dy := int64(agent.view.Y - other.view.Y)
					if dx*dx+dy*dy > radiusSquared {
						continue
					}
					neighbors = append(neighbors, other.view.AgentID)
				}
			}
		}
		sort.Strings(neighbors)
		return neighbors, nil
	}

	for cy := minCY; cy <= maxCY; cy++ {
		for cx := minCX; cx <= maxCX; cx++ {
			bucket := b.grid[cellKey(cx, cy)]
			for _, otherID := range bucket {
				if otherID == agentID {
					continue
				}
				other := b.agents[otherID]
				if other == nil {
					continue
				}
				dx := int64(agent.view.X - other.view.X)
				dy := int64(agent.view.Y - other.view.Y)
				if dx*dx+dy*dy > radiusSquared {
					continue
				}
				neighbors = append(neighbors, otherID)
			}
		}
	}
	sort.Strings(neighbors)
	return neighbors, nil
}

// AgentCell reports the grid cell currently holding one agent.
func (b *CrowdFlowBoard) AgentCell(agentID string) (CrowdCellView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	agent, ok := b.agents[agentID]
	if !ok {
		b.stats.Rejected++
		return CrowdCellView{}, ErrAgentUnknown
	}
	b.ensureGridLocked()
	cell := agent.view.Cell
	cx, cy := cellCoords(cell)
	return CrowdCellView{
		Cell:   cell,
		X:      cx,
		Y:      cy,
		Agents: len(b.grid[cell]),
	}, nil
}

// CellAt reports the grid cell holding one position.
func (b *CrowdFlowBoard) CellAt(x, y int) (CrowdCellView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if x < 0 || y < 0 {
		b.stats.Rejected++
		return CrowdCellView{}, ErrInvalidArgument
	}
	b.ensureGridLocked()
	cellSize := b.cfg.CellSize
	if cellSize <= 0 {
		cellSize = 1
	}
	cx := x / cellSize
	cy := y / cellSize
	cell := cellKey(cx, cy)
	// A cell identifier handed out by CellAt is, by definition, a known cell.
	b.knownCells[cell] = struct{}{}
	return CrowdCellView{
		Cell:   cell,
		X:      cx,
		Y:      cy,
		Agents: len(b.grid[cell]),
	}, nil
}

// CellAgents reports every agent held by one grid cell in ascending identifier
// order. A cell without agents reports an empty list.
func (b *CrowdFlowBoard) CellAgents(cell int) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cell < 0 {
		b.stats.Rejected++
		return nil, ErrCellUnknown
	}
	// Rebuild from the current agent table first so every cell currently
	// carrying an agent is registered; then reject identifiers the board has
	// never issued.
	b.ensureGridLocked()
	if _, known := b.knownCells[cell]; !known {
		b.stats.Rejected++
		return nil, ErrCellUnknown
	}
	bucket := b.grid[cell]
	ids := make([]string, 0, len(bucket))
	ids = append(ids, bucket...)
	sort.Strings(ids)
	return ids, nil
}

// Occupancy reports how many agents one grid cell holds.
func (b *CrowdFlowBoard) Occupancy(cell int) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cell < 0 {
		b.stats.Rejected++
		return 0, ErrCellUnknown
	}
	b.ensureGridLocked()
	if _, known := b.knownCells[cell]; !known {
		b.stats.Rejected++
		return 0, ErrCellUnknown
	}
	return len(b.grid[cell]), nil
}

// GridGeneration reports the generation of the neighbour grid. It advances on
// every rebuild.
func (b *CrowdFlowBoard) GridGeneration() (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.gridGeneration, nil
}

// RebuildGrid recomputes the neighbour grid from the agent table and reports
// how many agents, cells and neighbour pairs it holds.
func (b *CrowdFlowBoard) RebuildGrid() (CrowdGridReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.rebuildGridLocked()
	return CrowdGridReport{
		Agents:         len(b.agents),
		Cells:          len(b.grid),
		Neighbors:      b.stats.Neighbors,
		GridGeneration: b.gridGeneration,
	}, nil
}

// Step advances the crowd by one avoidance tick. The neighbour grid is rebuilt
// when stale, every agent is pushed away from its neighbours by the separation
// force and advanced by at most Speed cells, and the agents are visited in
// ascending identifier order so that a repeated step from the same state
// produces the same positions. Every accepted step advances the generation
// and the revision. It reports how many agents were stepped, how many changed
// position, how many cells the grid holds and the new generation and revision.
func (b *CrowdFlowBoard) Step() (CrowdStepReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	// Rebuild the dense ring table from the positions at the beginning of the
	// tick. The advance path only needs the bounded ring index; the sparse
	// cell map is rebuilt on the next cell/neighbour query. The force scan also
	// counts frame-start neighbour pairs: each pair is counted from its smaller
	// identifier while that agent is still at its start position.
	cellCount := b.rebuildStepIndexLocked()
	_, ptrs := b.orderedLocked()

	b.revision++
	revision := b.revision
	speed := b.cfg.Speed

	moved := 0
	pairs := 0
	for _, agent := range ptrs {
		forceX, forceY, neighbourCount, pairContribution := b.separationCountLocked(agent)
		agent.view.Neighbors = neighbourCount
		pairs += pairContribution

		if forceX > speed {
			forceX = speed
		} else if forceX < -speed {
			forceX = -speed
		}
		if forceY > speed {
			forceY = speed
		} else if forceY < -speed {
			forceY = -speed
		}

		nextX := agent.view.X + forceX
		nextY := agent.view.Y + forceY
		if nextX < 0 {
			nextX = 0
		}
		if nextY < 0 {
			nextY = 0
		}
		velocityX := nextX - agent.view.X
		velocityY := nextY - agent.view.Y
		agent.view.VX = velocityX
		agent.view.VY = velocityY
		agent.view.X = nextX
		agent.view.Y = nextY
		// Keep the observable cell aligned with the post-move position so the
		// cell identifier handed to callers is the one the grid rebuild uses.
		agent.view.Cell = b.cellOfLocked(agent.view.X, agent.view.Y)
		agent.view.Revision = revision
		if velocityX != 0 || velocityY != 0 {
			moved++
		}
	}

	b.stats.Neighbors = pairs
	b.generation++
	b.stats.Steps++
	b.stats.Generation = b.generation
	b.stats.Revision = b.revision
	// Positions changed; the cached buckets are stale until the next query or
	// advance rebuilds them from the agent table.
	b.gridDirty = true

	return CrowdStepReport{
		Stepped:    len(ptrs),
		Moved:      moved,
		Cells:      cellCount,
		Generation: b.generation,
		Revision:   b.revision,
	}, nil
}

// Capacity reports the current MaxAgents bound.
func (b *CrowdFlowBoard) Capacity() (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg.MaxAgents, nil
}

// Count reports how many agents the crowd holds.
func (b *CrowdFlowBoard) Count() (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.agents), nil
}

// OverCapacity reports how many agents exceed the current MaxAgents bound. A
// crowd that grew before the bound was lowered reports a positive value until
// enough agents leave; no operation drops agents to reach the bound.
func (b *CrowdFlowBoard) OverCapacity() (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if excess := len(b.agents) - b.cfg.MaxAgents; excess > 0 {
		return excess, nil
	}
	return 0, nil
}

// Compact inspects at most CompactBudget grid cells, continuing where the
// previous pass stopped and wrapping at the end, and drops empty cells. It
// reports how many cells it inspected, how many it dropped, how many the grid
// holds, how many it did not reach and how much of the budget was left. A pass
// that drops a cell advances the generation.
func (b *CrowdFlowBoard) Compact() (CrowdCompactionReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.compactOrder == nil || b.compactGridGen != b.gridGeneration {
		b.compactOrder = sortedCellKeysLocked(b.grid)
		b.compactAt = 0
		b.compactGridGen = b.gridGeneration
	}
	b.stats.Compactions++

	budget := b.cfg.CompactBudget
	inspected := 0
	dropped := 0
	for inspected < budget && b.compactAt < len(b.compactOrder) {
		cell := b.compactOrder[b.compactAt]
		b.compactAt++
		inspected++

		bucket := b.grid[cell]
		if len(bucket) == 0 {
			if _, exists := b.grid[cell]; exists {
				delete(b.grid, cell)
				dropped++
			}
			continue
		}

		kept := make([]string, 0, len(bucket))
		for _, id := range bucket {
			if _, present := b.agents[id]; present {
				kept = append(kept, id)
			}
		}
		if len(kept) == 0 {
			delete(b.grid, cell)
			dropped++
		} else {
			b.grid[cell] = kept
		}
	}

	remaining := len(b.compactOrder) - b.compactAt
	if b.compactAt >= len(b.compactOrder) {
		// Sweep finished: wrap the cursor and start a fresh ordered sweep.
		b.compactAt = 0
		b.compactOrder = sortedCellKeysLocked(b.grid)
		b.compactGridGen = b.gridGeneration
	}

	b.stats.Cells = len(b.grid)
	if dropped > 0 {
		b.generation++
	}

	return CrowdCompactionReport{
		Inspected:  inspected,
		Dropped:    dropped,
		Cells:      len(b.grid),
		Remaining:  remaining,
		BudgetLeft: budget - inspected,
		Generation: b.generation,
	}, nil
}

// Reconcile rebuilds the neighbour grid and reports whether the cached grid
// agreed with the agent table before the rebuild.
func (b *CrowdFlowBoard) Reconcile() (CrowdReconcileReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	consistent, orphans := b.checkConsistencyLocked()
	b.rebuildGridLocked()

	return CrowdReconcileReport{
		Agents:     len(b.agents),
		Cells:      len(b.grid),
		Neighbors:  b.stats.Neighbors,
		Orphans:    orphans,
		Consistent: consistent,
		Generation: b.generation,
	}, nil
}

// Snapshot exports the board as opaque bytes. The payload carries every agent,
// its position and velocity, and the bounds, even when the crowd is larger than
// the current capacity.
func (b *CrowdFlowBoard) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	_, ptrs := b.orderedLocked()
	encoder := newSnapshotEncoder()
	encoder.writeMagic()
	encoder.u16(snapshotVersion)

	encoder.i64(int64(b.cfg.MaxAgents))
	encoder.i64(int64(b.cfg.CellSize))
	encoder.i64(int64(b.cfg.NeighborRadius))
	encoder.i64(int64(b.cfg.Separation))
	encoder.i64(int64(b.cfg.Speed))
	encoder.i64(int64(b.cfg.CompactBudget))

	encoder.u64(b.generation)
	encoder.u64(b.revision)
	encoder.u64(b.gridGeneration)
	encoder.u64(b.sequence)

	encoder.i64(b.stats.Adds)
	encoder.i64(b.stats.Removes)
	encoder.i64(b.stats.Moves)
	encoder.i64(b.stats.Steps)
	encoder.i64(b.stats.Compactions)
	encoder.i64(b.stats.Rejected)

	encoder.u32(uint32(len(ptrs)))
	for _, agent := range ptrs {
		view := agent.view
		encoder.writeString(view.AgentID)
		encoder.i64(int64(view.X))
		encoder.i64(int64(view.Y))
		encoder.i64(int64(view.VX))
		encoder.i64(int64(view.VY))
		encoder.u64(view.Revision)
		encoder.u64(agent.seq)
	}

	payload := encoder.bytes()
	checksum := crc32.ChecksumIEEE(payload)
	out := make([]byte, 0, len(payload)+4)
	out = append(out, payload...)
	var checksumBytes [4]byte
	binary.LittleEndian.PutUint32(checksumBytes[:], checksum)
	out = append(out, checksumBytes[:]...)
	return out, nil
}

// Restore replaces the whole board state with one snapshot atomically. The
// payload is restored exactly as saved: every agent it carries is kept with its
// position and velocity, even when the crowd is larger than MaxAgents, and the
// neighbour grid is rebuilt from the restored agent table. A malformed payload
// is rejected with ErrBadSnapshot and leaves the current state untouched.
func (b *CrowdFlowBoard) Restore(data []byte) error {
	state, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	agents := make(map[string]*crowdAgent, len(state.agents))
	for i := range state.agents {
		agent := state.agents[i]
		agents[agent.view.AgentID] = &agent
	}

	b.cfg = state.cfg
	b.generation = state.generation
	b.revision = state.revision
	b.gridGeneration = state.gridGen
	b.sequence = state.sequence
	b.stats = state.stats
	b.stats.Agents = len(agents)
	b.stats.Cells = 0
	b.stats.Neighbors = 0
	b.agents = agents
	b.grid = make(map[int][]string)
	b.gridOf = make(map[string]int)
	b.knownCells = make(map[int]struct{})
	b.gridDirty = true
	b.idOrder = nil
	b.idOrderDirty = true
	b.compactOrder = nil
	b.compactAt = 0
	b.compactGridGen = 0
	b.flat = nil
	b.idOrder = nil
	b.idPtrs = nil
	b.idOrderDirty = true

	b.rebuildGridLocked()
	return nil
}

// cellOfLocked maps a world position to its grid cell identifier.
func (b *CrowdFlowBoard) cellOfLocked(x, y int) int {
	cellSize := b.cfg.CellSize
	if cellSize <= 0 {
		cellSize = 1
	}
	return cellKey(x/cellSize, y/cellSize)
}

// orderedLocked returns the agents in ascending identifier order together with
// their stored pointers. The cached order is rebuilt only after the agent set
// changed, so steady-state steps and queries never re-sort or re-hash ids.
func (b *CrowdFlowBoard) orderedLocked() ([]string, []*crowdAgent) {
	if !b.idOrderDirty && b.idOrder != nil && b.idPtrs != nil {
		return b.idOrder, b.idPtrs
	}
	type orderedAgent struct {
		id    string
		agent *crowdAgent
	}
	ordered := make([]orderedAgent, 0, len(b.agents))
	for id, agent := range b.agents {
		ordered = append(ordered, orderedAgent{id: id, agent: agent})
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].id < ordered[j].id })
	ids := make([]string, len(ordered))
	ptrs := make([]*crowdAgent, len(ordered))
	for i, entry := range ordered {
		ids[i] = entry.id
		ptrs[i] = entry.agent
	}
	b.idOrder = ids
	b.idPtrs = ptrs
	b.idOrderDirty = false
	return ids, ptrs
}

// ensureGridLocked rebuilds the grid whenever the agent table, positions or
// bounds may have changed since the last rebuild.
func (b *CrowdFlowBoard) ensureGridLocked() {
	if b.gridDirty {
		b.rebuildGridLocked()
	}
}

// ringBounds returns the cell-coordinate range that can contain a neighbour of
// a position within the configured radius. It is the exact floor range of the
// radius interval around the position (clamped to the non-negative plane), so
// the number of visited cells stays a function of the config only.
func (b *CrowdFlowBoard) ringBounds(x, y int) (minCX, maxCX, minCY, maxCY int) {
	cellSize := b.cfg.CellSize
	if cellSize <= 0 {
		cellSize = 1
	}
	radius := b.cfg.NeighborRadius
	minCX = 0
	if x > radius {
		minCX = (x - radius) / cellSize
	}
	maxCX = (x + radius) / cellSize
	minCY = 0
	if y > radius {
		minCY = (y - radius) / cellSize
	}
	maxCY = (y + radius) / cellSize
	return minCX, maxCX, minCY, maxCY
}

// rebuildGridLocked fully rebuilds the bucket index, the dense ring table and
// the neighbour pair count from the current agent table.
func (b *CrowdFlowBoard) rebuildGridLocked() {
	cellCount := b.rebuildIndexLocked()
	_, ptrs := b.orderedLocked()
	b.stats.Neighbors = b.countNeighbourPairsLocked(ptrs)
	b.stats.Cells = cellCount
}

// rebuildIndexLocked refreshes the sparse cell buckets, the grid-of-agent
// index and the dense ring table without recounting pairs. Existing backing
// arrays are reused so a per-tick rebuild stays allocation-light. It returns
// the number of populated cells.
func (b *CrowdFlowBoard) rebuildIndexLocked() int {
	_, ptrs := b.orderedLocked()

	for cell, bucket := range b.grid {
		b.grid[cell] = bucket[:0]
	}
	for id := range b.gridOf {
		delete(b.gridOf, id)
	}

	minCX, minCY := 0, 0
	maxCX, maxCY := -1, -1
	haveBounds := false
	for _, agent := range ptrs {
		id := agent.view.AgentID
		cell := b.cellOfLocked(agent.view.X, agent.view.Y)
		agent.view.Cell = cell
		b.gridOf[id] = cell
		cx, cy := cellCoords(cell)
		if !haveBounds {
			minCX, minCY = cx, cy
			maxCX, maxCY = cx, cy
			haveBounds = true
		} else {
			if cx < minCX {
				minCX = cx
			}
			if cy < minCY {
				minCY = cy
			}
			if cx > maxCX {
				maxCX = cx
			}
			if cy > maxCY {
				maxCY = cy
			}
		}
		bucket := b.grid[cell]
		b.grid[cell] = append(bucket, id)
		b.knownCells[cell] = struct{}{}
	}

	for cell, bucket := range b.grid {
		if len(bucket) == 0 {
			delete(b.grid, cell)
		}
	}

	b.flat = b.buildFlatGridLocked(ptrs, minCX, minCY, maxCX, maxCY, haveBounds)
	b.gridGeneration++
	b.gridDirty = false
	b.stats.Cells = len(b.grid)
	return len(b.grid)
}

// rebuildStepIndexLocked prepares the ring index for one advance tick from the
// current agent table at frame start. It prefers the dense coordinate table,
// whose ring queries are direct slice segments. When the coordinate box is too
// large for the bounded dense accelerator (or the crowd is empty) it falls back
// to a full sparse-map index rebuild, so the map-backed scan used by the force
// path is never left reading a stale or empty grid.
func (b *CrowdFlowBoard) rebuildStepIndexLocked() int {
	_, ptrs := b.orderedLocked()

	minCX, minCY := 0, 0
	maxCX, maxCY := -1, -1
	haveBounds := false
	for _, agent := range ptrs {
		cell := b.cellOfLocked(agent.view.X, agent.view.Y)
		agent.view.Cell = cell
		cx, cy := cellCoords(cell)
		if !haveBounds {
			minCX, minCY = cx, cy
			maxCX, maxCY = cx, cy
			haveBounds = true
		} else {
			if cx < minCX {
				minCX = cx
			}
			if cy < minCY {
				minCY = cy
			}
			if cx > maxCX {
				maxCX = cx
			}
			if cy > maxCY {
				maxCY = cy
			}
		}
	}

	flat := b.buildFlatGridLocked(ptrs, minCX, minCY, maxCX, maxCY, haveBounds)
	if flat != nil {
		b.flat = flat
		cellCount := 0
		offsets := flat.offsets
		for slot := 0; slot < len(offsets)-1; slot++ {
			if offsets[slot+1] > offsets[slot] {
				cellCount++
			}
		}
		b.gridGeneration++
		b.gridDirty = false
		b.stats.Cells = cellCount
		return cellCount
	}

	// The dense accelerator is unavailable: rebuild the sparse buckets and the
	// cell-of-agent index so the map-backed ring scan sees every current agent.
	return b.rebuildIndexLocked()
}

// buildFlatGridLocked builds the dense pointer table used by the hot ring
// scans. Buckets are contiguous segments in one pointer slice with a prefix
// offset table, so a ring cell is a direct slice bounds pair. The offset,
// cursor and agent arrays are reused across rebuilds when they fit.
func (b *CrowdFlowBoard) buildFlatGridLocked(ptrs []*crowdAgent, minCX, minCY, maxCX, maxCY int, haveBounds bool) *flatCellGrid {
	if !haveBounds || len(ptrs) == 0 {
		return nil
	}
	width := maxCX - minCX + 1
	height := maxCY - minCY + 1
	slots := width * height
	if slots <= 0 || slots > flatCellMaxSlots {
		return nil
	}

	flat := b.flat
	if flat == nil {
		flat = &flatCellGrid{}
		b.flat = flat
	}
	if cap(flat.offsets) < slots+1 {
		flat.offsets = make([]int, slots+1)
	} else {
		flat.offsets = flat.offsets[:slots+1]
	}
	if cap(flat.cursor) < slots+1 {
		flat.cursor = make([]int, slots+1)
	} else {
		flat.cursor = flat.cursor[:slots+1]
	}
	if cap(flat.agents) < len(ptrs) {
		flat.agents = make([]*crowdAgent, len(ptrs))
	} else {
		flat.agents = flat.agents[:len(ptrs)]
	}
	flat.minCX = minCX
	flat.minCY = minCY
	flat.width = width
	flat.height = height

	clear(flat.offsets)
	slotOf := func(cx, cy int) int {
		return (cx-minCX)*height + (cy - minCY)
	}
	for _, agent := range ptrs {
		cx, cy := cellCoords(agent.view.Cell)
		flat.offsets[slotOf(cx, cy)+1]++
	}
	for slot := 1; slot <= slots; slot++ {
		flat.offsets[slot] += flat.offsets[slot-1]
	}
	copy(flat.cursor, flat.offsets)
	for _, agent := range ptrs {
		cx, cy := cellCoords(agent.view.Cell)
		slot := slotOf(cx, cy)
		pos := flat.cursor[slot]
		flat.agents[pos] = agent
		flat.cursor[slot] = pos + 1
	}
	return flat
}

// countNeighbourPairsLocked scans the bounded cell ring of every agent and
// returns the number of unordered neighbour pairs. It also refreshes each
// agent's cached neighbour count. The visited cell range is derived from the
// configured radius and cell size, never from the total number of cells.
func (b *CrowdFlowBoard) countNeighbourPairsLocked(ptrs []*crowdAgent) int {
	radius := int64(b.cfg.NeighborRadius)
	radiusSquared := radius * radius
	pairs := 0

	if flat := b.flat; flat != nil {
		for _, agent := range ptrs {
			selfID := agent.view.AgentID
			minCX, maxCX, minCY, maxCY := b.ringBounds(agent.view.X, agent.view.Y)
			neighbourCount := 0
			for cy := minCY; cy <= maxCY; cy++ {
				for cx := minCX; cx <= maxCX; cx++ {
					for _, other := range flat.segment(cx, cy) {
						if other == agent {
							continue
						}
						dx := int64(agent.view.X - other.view.X)
						dy := int64(agent.view.Y - other.view.Y)
						if dx*dx+dy*dy > radiusSquared {
							continue
						}
						neighbourCount++
						if other.view.AgentID > selfID {
							pairs++
						}
					}
				}
			}
			agent.view.Neighbors = neighbourCount
		}
		return pairs
	}

	for _, agent := range ptrs {
		selfID := agent.view.AgentID
		minCX, maxCX, minCY, maxCY := b.ringBounds(agent.view.X, agent.view.Y)
		neighbourCount := 0
		for cy := minCY; cy <= maxCY; cy++ {
			for cx := minCX; cx <= maxCX; cx++ {
				bucket := b.grid[cellKey(cx, cy)]
				for _, otherID := range bucket {
					if otherID == selfID {
						continue
					}
					other := b.agents[otherID]
					if other == nil {
						continue
					}
					dx := int64(agent.view.X - other.view.X)
					dy := int64(agent.view.Y - other.view.Y)
					if dx*dx+dy*dy > radiusSquared {
						continue
					}
					neighbourCount++
					if otherID > selfID {
						pairs++
					}
				}
			}
		}
		agent.view.Neighbors = neighbourCount
	}
	return pairs
}

// separationCountLocked sums the deterministic separation push of one agent
// over its bounded ring and reports the neighbour count plus the number of
// unordered pairs this agent owns as the smaller identifier. The scan order is
// fixed by the cell rings and sorted buckets; the vector sum is independent of
// accumulation order.
func (b *CrowdFlowBoard) separationCountLocked(agent *crowdAgent) (forceX, forceY, neighbourCount, pairContribution int) {
	radius := int64(b.cfg.NeighborRadius)
	radiusSquared := radius * radius
	separation := b.cfg.Separation
	selfID := agent.view.AgentID
	minCX, maxCX, minCY, maxCY := b.ringBounds(agent.view.X, agent.view.Y)

	apply := func(other *crowdAgent) {
		rx := agent.view.X - other.view.X
		ry := agent.view.Y - other.view.Y
		if int64(rx)*int64(rx)+int64(ry)*int64(ry) > radiusSquared {
			return
		}
		neighbourCount++
		if other.view.AgentID > selfID {
			pairContribution++
		}
		if rx == 0 && ry == 0 {
			// Coincident agents get a deterministic horizontal split so
			// identical starting positions still separate.
			if selfID < other.view.AgentID {
				rx, ry = -1, 0
			} else {
				rx, ry = 1, 0
			}
		}
		if rx > 0 {
			forceX += separation
		} else if rx < 0 {
			forceX -= separation
		}
		if ry > 0 {
			forceY += separation
		} else if ry < 0 {
			forceY -= separation
		}
	}

	if flat := b.flat; flat != nil {
		// Clip the exact radius ring to the dense box once per agent; the inner
		// loop indexes the contiguous prefix segments directly instead of paying
		// per-cell coordinate decoding and bounds checks.
		loCX, hiCX := minCX, maxCX
		if flat.minCX > loCX {
			loCX = flat.minCX
		}
		if boxMaxCX := flat.minCX + flat.width - 1; boxMaxCX < hiCX {
			hiCX = boxMaxCX
		}
		loCY, hiCY := minCY, maxCY
		if flat.minCY > loCY {
			loCY = flat.minCY
		}
		if boxMaxCY := flat.minCY + flat.height - 1; boxMaxCY < hiCY {
			hiCY = boxMaxCY
		}
		if loCX <= hiCX && loCY <= hiCY {
			for cy := loCY; cy <= hiCY; cy++ {
				rowCY := cy - flat.minCY
				for cx := loCX; cx <= hiCX; cx++ {
					slot := (cx-flat.minCX)*flat.height + rowCY
					bucket := flat.agents[flat.offsets[slot]:flat.offsets[slot+1]]
					for _, other := range bucket {
						if other == agent {
							continue
						}
						rx := agent.view.X - other.view.X
						ry := agent.view.Y - other.view.Y
						if int64(rx)*int64(rx)+int64(ry)*int64(ry) > radiusSquared {
							continue
						}
						neighbourCount++
						if other.view.AgentID > selfID {
							pairContribution++
						}
						if rx == 0 && ry == 0 {
							if selfID < other.view.AgentID {
								rx, ry = -1, 0
							} else {
								rx, ry = 1, 0
							}
						}
						if rx > 0 {
							forceX += separation
						} else if rx < 0 {
							forceX -= separation
						}
						if ry > 0 {
							forceY += separation
						} else if ry < 0 {
							forceY -= separation
						}
					}
				}
			}
		}
		return forceX, forceY, neighbourCount, pairContribution
	}

	for cy := minCY; cy <= maxCY; cy++ {
		for cx := minCX; cx <= maxCX; cx++ {
			bucket := b.grid[cellKey(cx, cy)]
			for _, otherID := range bucket {
				if otherID == selfID {
					continue
				}
				other := b.agents[otherID]
				if other == nil {
					continue
				}
				apply(other)
			}
		}
	}
	return forceX, forceY, neighbourCount, pairContribution
}

// checkConsistencyLocked compares the cached grid placement with the agent
// table. It returns whether they agree and how many placement/orphan
// discrepancies were found.
func (b *CrowdFlowBoard) checkConsistencyLocked() (bool, int) {
	orphans := 0
	for _, bucket := range b.grid {
		for _, id := range bucket {
			if _, present := b.agents[id]; !present {
				orphans++
			}
		}
	}
	for id, agent := range b.agents {
		cell, cached := b.gridOf[id]
		if !cached || cell != b.cellOfLocked(agent.view.X, agent.view.Y) {
			orphans++
		}
	}
	return orphans == 0, orphans
}

func sortedCellKeysLocked(grid map[int][]string) []int {
	keys := make([]int, 0, len(grid))
	for cell := range grid {
		keys = append(keys, cell)
	}
	sort.Ints(keys)
	return keys
}

// snapshotEncoder is a tiny deterministic little-endian payload writer.
type snapshotEncoder struct {
	buf bytes.Buffer
}

func newSnapshotEncoder() *snapshotEncoder {
	return &snapshotEncoder{}
}

func (e *snapshotEncoder) writeMagic() {
	e.buf.Write(snapshotMagic[:])
}

func (e *snapshotEncoder) u16(value uint16) {
	var encoded [2]byte
	binary.LittleEndian.PutUint16(encoded[:], value)
	e.buf.Write(encoded[:])
}

func (e *snapshotEncoder) u32(value uint32) {
	var encoded [4]byte
	binary.LittleEndian.PutUint32(encoded[:], value)
	e.buf.Write(encoded[:])
}

func (e *snapshotEncoder) u64(value uint64) {
	var encoded [8]byte
	binary.LittleEndian.PutUint64(encoded[:], value)
	e.buf.Write(encoded[:])
}

func (e *snapshotEncoder) i64(value int64) {
	e.u64(uint64(value))
}

func (e *snapshotEncoder) writeString(value string) {
	e.u32(uint32(len(value)))
	e.buf.WriteString(value)
}

func (e *snapshotEncoder) bytes() []byte {
	return e.buf.Bytes()
}

// snapshotState is the decoded, fully validated content of one payload.
type snapshotState struct {
	cfg        CrowdConfig
	generation uint64
	revision   uint64
	gridGen    uint64
	sequence   uint64
	stats      CrowdStats
	agents     []crowdAgent
}

// decodeSnapshot validates the magic, version, checksum and strict structure
// of a payload. Any truncation, corruption or unsupported content yields
// ErrBadSnapshot without touching the live board.
func decodeSnapshot(data []byte) (snapshotState, error) {
	var state snapshotState
	if len(data) < len(snapshotMagic)+2+4 {
		return state, ErrBadSnapshot
	}
	checksumAt := len(data) - 4
	wantChecksum := binary.LittleEndian.Uint32(data[checksumAt:])
	if crc32.ChecksumIEEE(data[:checksumAt]) != wantChecksum {
		return state, ErrBadSnapshot
	}

	decoder := &snapshotDecoder{data: data[:checksumAt]}
	magic, ok := decoder.read(len(snapshotMagic))
	if !ok || string(magic) != string(snapshotMagic[:]) {
		return state, ErrBadSnapshot
	}
	version, ok := decoder.u16()
	if !ok || version != snapshotVersion {
		return state, ErrBadSnapshot
	}

	maxAgents, ok := decoder.i64()
	if !ok {
		return state, ErrBadSnapshot
	}
	cellSize, ok := decoder.i64()
	if !ok {
		return state, ErrBadSnapshot
	}
	neighborRadius, ok := decoder.i64()
	if !ok {
		return state, ErrBadSnapshot
	}
	separation, ok := decoder.i64()
	if !ok {
		return state, ErrBadSnapshot
	}
	speed, ok := decoder.i64()
	if !ok {
		return state, ErrBadSnapshot
	}
	compactBudget, ok := decoder.i64()
	if !ok {
		return state, ErrBadSnapshot
	}
	state.cfg = CrowdConfig{
		MaxAgents:      int(maxAgents),
		CellSize:       int(cellSize),
		NeighborRadius: int(neighborRadius),
		Separation:     int(separation),
		Speed:          int(speed),
		CompactBudget:  int(compactBudget),
	}
	if !validConfig(state.cfg) {
		return state, ErrBadSnapshot
	}

	if state.generation, ok = decoder.u64(); !ok {
		return state, ErrBadSnapshot
	}
	if state.revision, ok = decoder.u64(); !ok {
		return state, ErrBadSnapshot
	}
	if state.gridGen, ok = decoder.u64(); !ok {
		return state, ErrBadSnapshot
	}
	if state.sequence, ok = decoder.u64(); !ok {
		return state, ErrBadSnapshot
	}

	adds, ok := decoder.i64()
	if !ok {
		return state, ErrBadSnapshot
	}
	removes, ok := decoder.i64()
	if !ok {
		return state, ErrBadSnapshot
	}
	moves, ok := decoder.i64()
	if !ok {
		return state, ErrBadSnapshot
	}
	steps, ok := decoder.i64()
	if !ok {
		return state, ErrBadSnapshot
	}
	compactions, ok := decoder.i64()
	if !ok {
		return state, ErrBadSnapshot
	}
	rejected, ok := decoder.i64()
	if !ok {
		return state, ErrBadSnapshot
	}
	state.stats = CrowdStats{
		Adds:        adds,
		Removes:     removes,
		Moves:       moves,
		Steps:       steps,
		Compactions: compactions,
		Rejected:    rejected,
		Generation:  state.generation,
		Revision:    state.revision,
	}

	agentCount32, ok := decoder.u32()
	if !ok {
		return state, ErrBadSnapshot
	}
	agentCount := int(agentCount32)
	if agentCount < 0 || agentCount > len(data) {
		return state, ErrBadSnapshot
	}
	state.agents = make([]crowdAgent, 0, agentCount)
	seenIDs := make(map[string]struct{}, agentCount)
	for i := 0; i < agentCount; i++ {
		id, ok := decoder.stringValue()
		if !ok || id == "" {
			return state, ErrBadSnapshot
		}
		if _, duplicate := seenIDs[id]; duplicate {
			return state, ErrBadSnapshot
		}
		seenIDs[id] = struct{}{}

		x, ok := decoder.i64()
		if !ok || x < 0 {
			return state, ErrBadSnapshot
		}
		y, ok := decoder.i64()
		if !ok || y < 0 {
			return state, ErrBadSnapshot
		}
		vx, ok := decoder.i64()
		if !ok {
			return state, ErrBadSnapshot
		}
		vy, ok := decoder.i64()
		if !ok {
			return state, ErrBadSnapshot
		}
		agentRevision, ok := decoder.u64()
		if !ok {
			return state, ErrBadSnapshot
		}
		seq, ok := decoder.u64()
		if !ok {
			return state, ErrBadSnapshot
		}
		state.agents = append(state.agents, crowdAgent{
			view: CrowdAgentView{
				AgentID:  id,
				X:        int(x),
				Y:        int(y),
				VX:       int(vx),
				VY:       int(vy),
				Revision: agentRevision,
			},
			seq: seq,
		})
	}

	if decoder.pos != len(decoder.data) {
		return state, ErrBadSnapshot
	}
	return state, nil
}

// snapshotDecoder reads little-endian fields with strict bounds checks.
type snapshotDecoder struct {
	data []byte
	pos  int
}

func (d *snapshotDecoder) read(size int) ([]byte, bool) {
	if size < 0 || d.pos+size > len(d.data) {
		return nil, false
	}
	chunk := d.data[d.pos : d.pos+size]
	d.pos += size
	return chunk, true
}

func (d *snapshotDecoder) u16() (uint16, bool) {
	chunk, ok := d.read(2)
	if !ok {
		return 0, false
	}
	return binary.LittleEndian.Uint16(chunk), true
}

func (d *snapshotDecoder) u32() (uint32, bool) {
	chunk, ok := d.read(4)
	if !ok {
		return 0, false
	}
	return binary.LittleEndian.Uint32(chunk), true
}

func (d *snapshotDecoder) u64() (uint64, bool) {
	chunk, ok := d.read(8)
	if !ok {
		return 0, false
	}
	return binary.LittleEndian.Uint64(chunk), true
}

func (d *snapshotDecoder) i64() (int64, bool) {
	value, ok := d.u64()
	return int64(value), ok
}

func (d *snapshotDecoder) stringValue() (string, bool) {
	length32, ok := d.u32()
	if !ok {
		return "", false
	}
	length := int(length32)
	chunk, ok := d.read(length)
	if !ok {
		return "", false
	}
	return string(chunk), true
}

// guard against an unused invariant sentinel in future wiring.
var _ = ErrInvariant
