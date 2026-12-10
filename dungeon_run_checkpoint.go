package task

import (
	"container/heap"
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// Errors reported while starting, advancing, pausing and resuming runs.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrRunExists         = errors.New("run already exists")
	ErrRunMissing        = errors.New("run not found")
	ErrRunState          = errors.New("run is not in a usable state")
	ErrRunLimit          = errors.New("run limit reached")
	ErrPartyBusy         = errors.New("party already holds a live run")
	ErrCheckpointMissing = errors.New("checkpoint not found")
	ErrCheckpointState   = errors.New("checkpoint is not in a usable state")
	ErrCheckpointExpired = errors.New("checkpoint lease has expired")
	ErrFloorsComplete    = errors.New("run has already cleared every floor")
	ErrFloorsIncomplete  = errors.New("run has not cleared every floor")
	ErrDayBackwards      = errors.New("day does not move forward")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// Run states kept by the ledger.
const (
	RunActive    = "active"
	RunPaused    = "paused"
	RunCompleted = "completed"
	RunAbandoned = "abandoned"
)

// Checkpoint states kept by the checkpoint index.
const (
	CheckpointReady    = "ready"
	CheckpointLeased   = "leased"
	CheckpointConsumed = "consumed"
	CheckpointExpired  = "expired"
)

// RunConfig bounds one dungeon run ledger.
type RunConfig struct {
	MaxRuns       int // runs retained, live or terminal
	MaxFloors     int // floors in one run
	MaxParty      int // party members in one run
	MaxDifficulty int // difficulties 0..MaxDifficulty-1 are accepted
	CheckpointTTL int // days a resume lease stays usable
	ReclaimBudget int // checkpoint records inspected by one reclaim pass
}

// RunRequest asks to open one dungeon run.
type RunRequest struct {
	RunID      string
	PartyID    string
	LeaderID   string
	Difficulty int
	PartySize  int
	Floors     int
}

// Run is the visible record of one dungeon run. The checkpoint history
// behind the current floor stays inside the ledger.
type Run struct {
	RunID      string
	PartyID    string
	LeaderID   string
	Difficulty int
	PartySize  int
	Floors     int
	Floor      int
	State      string
	Sequence   uint64
	Generation uint64
}

// Checkpoint is the visible record of one committed floor. Expires is the
// end of the current resume lease.
type Checkpoint struct {
	RunID      string
	Floor      int
	State      string
	Expires    uint64
	Sequence   uint64
	Generation uint64
}

// ReclaimReport is the outcome of one bounded expiry pass.
type ReclaimReport struct {
	Day        uint64
	Examined   int // checkpoint records inspected in this pass
	Reclaimed  int // expired resume leases reclaimed in this pass
	Retained   int // inspected records that stayed live
	BudgetLeft int // records the pass was allowed to inspect but did not
	Generation uint64
}

// CompactionReport is the outcome of one run and checkpoint compaction.
type CompactionReport struct {
	RunsBefore         int
	RunsAfter          int
	CheckpointsBefore  int
	CheckpointsAfter   int
	RunsDropped        int // completed or abandoned runs removed
	CheckpointsDropped int // checkpoint records removed with their runs
	Generation         uint64
}

// RunStats counts the activity of one run ledger.
type RunStats struct {
	Runs           int // records retained, live or terminal
	Active         int
	Paused         int
	Completed      int
	Abandoned      int
	Checkpoints    int // checkpoint records retained
	Leases         int // resume leases currently held
	FloorsCleared  int // sum of the floors reached by retained runs
	Started        int64
	Advanced       int64
	PausedTotal    int64
	Resumed        int64
	CompletedTotal int64
	AbandonedTotal int64
	ExpiredLeases  int64
	Rejected       int64
	Generation     uint64
}

// runRecord is one run plus its creation order and terminal marker.
type runRecord struct {
	run    Run
	order  uint64
	closed bool
}

// checkpointRecord is one committed floor plus its ledger order and terminal
// marker. The records stay in the run index and are never returned as a
// whole.
type checkpointRecord struct {
	checkpoint Checkpoint
	order      uint64
	closed     bool
	leaseIndex int
}

// leaseHeap keeps only checkpoints whose resume lease is currently held. It is
// ordered by expiry so a bounded reclaim pass never has to look at checkpoints
// that do not carry a lease.
type leaseHeap []*checkpointRecord

func (h leaseHeap) Len() int { return len(h) }

func (h leaseHeap) Less(i, j int) bool {
	if h[i].checkpoint.Expires != h[j].checkpoint.Expires {
		return h[i].checkpoint.Expires < h[j].checkpoint.Expires
	}
	return h[i].order < h[j].order
}

func (h leaseHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].leaseIndex = i
	h[j].leaseIndex = j
}

func (h *leaseHeap) Push(value any) {
	record := value.(*checkpointRecord)
	record.leaseIndex = len(*h)
	*h = append(*h, record)
}

func (h *leaseHeap) Pop() any {
	old := *h
	n := len(old)
	record := old[n-1]
	old[n-1] = nil
	record.leaseIndex = -1
	*h = old[:n-1]
	return record
}

// DungeonRunCheckpoint arbitrates dungeon runs, floor checkpoints, resume
// leases and checkpoint expiry over one shared book.
type DungeonRunCheckpoint struct {
	cfg RunConfig

	mu          sync.Mutex
	day         uint64
	generation  uint64
	sequence    uint64
	recordOrder uint64
	cursor      uint64
	runs        map[string]*runRecord
	checkpoints map[string][]*checkpointRecord
	byParty     map[string][]string
	partyActive map[string]string
	leases      leaseHeap
	stats       RunStats
}

// NewDungeonRunCheckpoint builds a usable, empty ledger with the given
// bounds. The ledger starts at day 0 and generation 1.
func NewDungeonRunCheckpoint(cfg RunConfig) *DungeonRunCheckpoint {
	return &DungeonRunCheckpoint{
		cfg:         cfg,
		generation:  1,
		runs:        make(map[string]*runRecord),
		checkpoints: make(map[string][]*checkpointRecord),
		byParty:     make(map[string][]string),
		partyActive: make(map[string]string),
		stats:       RunStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (c *DungeonRunCheckpoint) Config() RunConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces the bounds, advances the generation and leaves every
// live run and checkpoint in place. Invalid bounds are rejected unchanged.
func (c *DungeonRunCheckpoint) Configure(cfg RunConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !validRunConfig(cfg) {
		return c.rejectLocked(ErrInvalidArgument)
	}
	c.cfg = cfg
	c.generation++
	c.stats.Generation = c.generation
	return nil
}

// Day reports the current ledger day.
func (c *DungeonRunCheckpoint) Day() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.day
}

// AdvanceDay moves the ledger to a day that is not earlier than the current
// one.
func (c *DungeonRunCheckpoint) AdvanceDay(day uint64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if day < c.day {
		return c.rejectLocked(ErrDayBackwards)
	}
	c.day = day
	return nil
}

// Generation reports the current book generation. Configure advances it.
func (c *DungeonRunCheckpoint) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// StartRun opens one active run at floor zero. The run identifier must be
// new, the party, leader and bounds must be valid, the run headroom must not
// be exhausted and the party must not already hold a live run.
func (c *DungeonRunCheckpoint) StartRun(req RunRequest) (Run, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if req.RunID == "" || req.PartyID == "" || req.LeaderID == "" ||
		req.PartySize <= 0 || req.PartySize > c.cfg.MaxParty ||
		req.Floors <= 0 || req.Floors > c.cfg.MaxFloors ||
		req.Difficulty < 0 || req.Difficulty >= c.cfg.MaxDifficulty {
		return Run{}, c.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := c.runs[req.RunID]; exists {
		return Run{}, c.rejectLocked(ErrRunExists)
	}
	if _, busy := c.partyActive[req.PartyID]; busy {
		return Run{}, c.rejectLocked(ErrPartyBusy)
	}
	if len(c.runs) >= c.cfg.MaxRuns {
		return Run{}, c.rejectLocked(ErrRunLimit)
	}

	run := Run{
		RunID:      req.RunID,
		PartyID:    req.PartyID,
		LeaderID:   req.LeaderID,
		Difficulty: req.Difficulty,
		PartySize:  req.PartySize,
		Floors:     req.Floors,
		State:      RunActive,
		Sequence:   c.sequence + 1,
		Generation: c.generation,
	}
	c.sequence = run.Sequence
	c.runs[run.RunID] = &runRecord{run: run, order: run.Sequence}
	c.byParty[run.PartyID] = append(c.byParty[run.PartyID], run.RunID)
	c.partyActive[run.PartyID] = run.RunID
	c.stats.Runs++
	c.stats.Active++
	c.stats.Started++
	return run, nil
}

// AdvanceFloor commits the next floor of one active run, records a fresh
// checkpoint that expires CheckpointTTL days after the given day and
// advances the ledger sequence. A run that has cleared every floor cannot
// advance further.
func (c *DungeonRunCheckpoint) AdvanceFloor(runID string, day uint64) (Checkpoint, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if runID == "" {
		return Checkpoint{}, c.rejectLocked(ErrInvalidArgument)
	}
	record, ok := c.runs[runID]
	if !ok {
		return Checkpoint{}, c.rejectLocked(ErrRunMissing)
	}
	if record.run.State != RunActive {
		return Checkpoint{}, c.rejectLocked(ErrRunState)
	}
	if day < c.day {
		return Checkpoint{}, c.rejectLocked(ErrDayBackwards)
	}
	if record.run.Floor >= record.run.Floors {
		return Checkpoint{}, c.rejectLocked(ErrFloorsComplete)
	}

	c.day = day
	c.recordOrder++
	record.run.Floor++
	checkpoint := Checkpoint{
		RunID:      runID,
		Floor:      record.run.Floor,
		State:      CheckpointReady,
		Expires:    addDays(day, c.cfg.CheckpointTTL),
		Sequence:   uint64(record.run.Floor),
		Generation: c.generation,
	}
	checkpointRecord := &checkpointRecord{
		checkpoint: checkpoint,
		order:      c.recordOrder,
		leaseIndex: -1,
	}
	c.checkpoints[runID] = append(c.checkpoints[runID], checkpointRecord)
	c.stats.Advanced++
	c.stats.Checkpoints++
	c.stats.FloorsCleared++
	return checkpoint, nil
}

// Pause moves one active run that has at least one checkpoint to the paused
// state and places a resume lease on its latest checkpoint.
func (c *DungeonRunCheckpoint) Pause(runID string, day uint64) (Checkpoint, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if runID == "" {
		return Checkpoint{}, c.rejectLocked(ErrInvalidArgument)
	}
	record, ok := c.runs[runID]
	if !ok {
		return Checkpoint{}, c.rejectLocked(ErrRunMissing)
	}
	if record.run.State != RunActive {
		return Checkpoint{}, c.rejectLocked(ErrRunState)
	}
	if day < c.day {
		return Checkpoint{}, c.rejectLocked(ErrDayBackwards)
	}
	checkpoints := c.checkpoints[runID]
	if len(checkpoints) == 0 {
		return Checkpoint{}, c.rejectLocked(ErrCheckpointMissing)
	}
	checkpointRecord := checkpoints[len(checkpoints)-1]
	if checkpointRecord.checkpoint.State == CheckpointLeased || checkpointRecord.checkpoint.State == CheckpointExpired {
		return Checkpoint{}, c.rejectLocked(ErrCheckpointState)
	}

	c.day = day
	checkpointRecord.checkpoint.State = CheckpointLeased
	checkpointRecord.checkpoint.Expires = addDays(day, c.cfg.CheckpointTTL)
	heap.Push(&c.leases, checkpointRecord)
	record.run.State = RunPaused
	c.stats.PausedTotal++
	c.stats.Leases++
	c.stats.Active--
	c.stats.Paused++
	return checkpointRecord.checkpoint, nil
}

// Resume consumes the live resume lease of one paused run and returns it to
// the active state. The lease may be consumed exactly once, and a lease whose
// expiry is at or before the given day is rejected.
func (c *DungeonRunCheckpoint) Resume(runID string, day uint64) (Run, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if runID == "" {
		return Run{}, c.rejectLocked(ErrInvalidArgument)
	}
	record, ok := c.runs[runID]
	if !ok {
		return Run{}, c.rejectLocked(ErrRunMissing)
	}
	if record.run.State != RunPaused {
		return Run{}, c.rejectLocked(ErrRunState)
	}
	if day < c.day {
		return Run{}, c.rejectLocked(ErrDayBackwards)
	}
	checkpoints := c.checkpoints[runID]
	if len(checkpoints) == 0 {
		return Run{}, c.rejectLocked(ErrCheckpointMissing)
	}
	checkpointRecord := checkpoints[len(checkpoints)-1]
	if checkpointRecord.checkpoint.State != CheckpointLeased {
		return Run{}, c.rejectLocked(ErrCheckpointState)
	}
	c.day = day
	if checkpointRecord.checkpoint.Expires <= day {
		c.expireLeaseLocked(record, checkpointRecord)
		return Run{}, c.rejectLocked(ErrCheckpointExpired)
	}

	c.detachLeaseLocked(checkpointRecord)
	checkpointRecord.checkpoint.State = CheckpointConsumed
	record.run.State = RunActive
	c.stats.Leases--
	c.stats.Paused--
	c.stats.Active++
	c.stats.Resumed++
	return record.run, nil
}

// Abandon moves one active or paused run to the abandoned state and releases
// its resume lease.
func (c *DungeonRunCheckpoint) Abandon(runID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if runID == "" {
		return c.rejectLocked(ErrInvalidArgument)
	}
	record, ok := c.runs[runID]
	if !ok {
		return c.rejectLocked(ErrRunMissing)
	}
	if record.run.State != RunActive && record.run.State != RunPaused {
		return c.rejectLocked(ErrRunState)
	}
	if record.run.State == RunPaused {
		checkpoints := c.checkpoints[runID]
		if len(checkpoints) > 0 {
			checkpointRecord := checkpoints[len(checkpoints)-1]
			c.detachLeaseLocked(checkpointRecord)
			if checkpointRecord.checkpoint.State == CheckpointLeased {
				checkpointRecord.checkpoint.State = CheckpointConsumed
				c.stats.Leases--
			}
		}
		c.stats.Paused--
	} else {
		c.stats.Active--
	}
	record.run.State = RunAbandoned
	delete(c.partyActive, record.run.PartyID)
	c.stats.Abandoned++
	c.stats.AbandonedTotal++
	return nil
}

// Complete closes one active run that has cleared every floor.
func (c *DungeonRunCheckpoint) Complete(runID string) (Run, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if runID == "" {
		return Run{}, c.rejectLocked(ErrInvalidArgument)
	}
	record, ok := c.runs[runID]
	if !ok {
		return Run{}, c.rejectLocked(ErrRunMissing)
	}
	if record.run.State != RunActive {
		return Run{}, c.rejectLocked(ErrRunState)
	}
	if record.run.Floor < record.run.Floors {
		return Run{}, c.rejectLocked(ErrFloorsIncomplete)
	}
	record.run.State = RunCompleted
	delete(c.partyActive, record.run.PartyID)
	c.stats.Active--
	c.stats.Completed++
	c.stats.CompletedTotal++
	return record.run, nil
}

// Run reports one run, including terminal records that have not been
// compacted yet.
func (c *DungeonRunCheckpoint) Run(runID string) (Run, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	record, ok := c.runs[runID]
	if !ok {
		return Run{}, false
	}
	return record.run, true
}

// ActiveRun reports the live run of one party, if any.
func (c *DungeonRunCheckpoint) ActiveRun(partyID string) (Run, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	runID, ok := c.partyActive[partyID]
	if !ok {
		return Run{}, false
	}
	record, ok := c.runs[runID]
	if !ok || (record.run.State != RunActive && record.run.State != RunPaused) {
		return Run{}, false
	}
	return record.run, true
}

// PartyRuns reports every run of one party in creation order, including
// terminal records that have not been compacted yet.
func (c *DungeonRunCheckpoint) PartyRuns(partyID string) []Run {
	c.mu.Lock()
	defer c.mu.Unlock()
	runIDs := c.byParty[partyID]
	runs := make([]Run, 0, len(runIDs))
	for _, runID := range runIDs {
		if record, ok := c.runs[runID]; ok {
			runs = append(runs, record.run)
		}
	}
	return runs
}

// Checkpoint reports the latest checkpoint of one run, including terminal
// records that have not been compacted yet.
func (c *DungeonRunCheckpoint) Checkpoint(runID string) (Checkpoint, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	checkpoints := c.checkpoints[runID]
	if len(checkpoints) == 0 {
		return Checkpoint{}, false
	}
	return checkpoints[len(checkpoints)-1].checkpoint, true
}

// Checkpoints reports every checkpoint of one run in commit order, including
// terminal records that have not been compacted yet.
func (c *DungeonRunCheckpoint) Checkpoints(runID string) []Checkpoint {
	c.mu.Lock()
	defer c.mu.Unlock()
	records := c.checkpoints[runID]
	checkpoints := make([]Checkpoint, 0, len(records))
	for _, record := range records {
		checkpoints = append(checkpoints, record.checkpoint)
	}
	return checkpoints
}

// Reclaim moves the ledger to the given day and reclaims resume leases whose
// expiry is at or before it. One pass inspects at most ReclaimBudget
// checkpoint records and resumes from where the previous pass stopped. A run
// whose lease expires is abandoned.
func (c *DungeonRunCheckpoint) Reclaim(day uint64) (ReclaimReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if day < c.day {
		return ReclaimReport{}, c.rejectLocked(ErrDayBackwards)
	}
	c.day = day
	budget := c.cfg.ReclaimBudget
	if budget > maxReclaimInspect {
		budget = maxReclaimInspect
	}
	report := ReclaimReport{Day: day, Generation: c.generation}
	for report.Examined < budget && c.leases.Len() > 0 {
		record := c.leases[0]
		if record.checkpoint.Expires > day {
			remaining := budget - report.Examined
			retained := c.leases.Len()
			if retained > remaining {
				retained = remaining
			}
			report.Examined += retained
			report.Retained += retained
			break
		}
		heap.Pop(&c.leases)
		runRecord, ok := c.runs[record.checkpoint.RunID]
		if !ok || runRecord.run.State != RunPaused {
			record.checkpoint.State = CheckpointConsumed
			c.stats.Leases--
			report.Examined++
			continue
		}
		c.expireLeaseLocked(runRecord, record)
		report.Examined++
		report.Reclaimed++
	}
	report.BudgetLeft = c.cfg.ReclaimBudget - report.Examined
	return report, nil
}

// Compact drops completed and abandoned run records together with their
// checkpoints. Live runs, their checkpoints and checkpoint order must be
// preserved.
func (c *DungeonRunCheckpoint) Compact() (CompactionReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	report := CompactionReport{
		RunsBefore:        len(c.runs),
		Generation:        c.generation,
		CheckpointsBefore: c.stats.Checkpoints,
	}
	for runID, record := range c.runs {
		if record.run.State != RunCompleted && record.run.State != RunAbandoned {
			continue
		}
		if record.run.State == RunCompleted {
			c.stats.Completed--
		} else {
			c.stats.Abandoned--
		}
		c.stats.Runs--
		c.stats.FloorsCleared -= record.run.Floor
		delete(c.runs, runID)

		checkpointRecords := c.checkpoints[runID]
		for _, checkpointRecord := range checkpointRecords {
			c.detachLeaseLocked(checkpointRecord)
			c.stats.Checkpoints--
			report.CheckpointsDropped++
		}
		delete(c.checkpoints, runID)
		report.RunsDropped++
	}
	for partyID, runIDs := range c.byParty {
		filtered := runIDs[:0]
		for _, runID := range runIDs {
			if _, exists := c.runs[runID]; exists {
				filtered = append(filtered, runID)
			}
		}
		if len(filtered) == 0 {
			delete(c.byParty, partyID)
		} else {
			c.byParty[partyID] = filtered
		}
	}
	report.RunsAfter = len(c.runs)
	report.CheckpointsAfter = c.stats.Checkpoints
	return report, nil
}

// Stats reports the counters of the ledger.
func (c *DungeonRunCheckpoint) Stats() RunStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

// Snapshot exports the ledger as opaque bytes.
func (c *DungeonRunCheckpoint) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	runs := make([]Run, 0, len(c.runs))
	for _, record := range c.runs {
		runs = append(runs, record.run)
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].Sequence < runs[j].Sequence })

	type orderedCheckpoint struct {
		checkpoint Checkpoint
		order      uint64
	}
	ordered := make([]orderedCheckpoint, 0, c.stats.Checkpoints)
	for _, records := range c.checkpoints {
		for _, record := range records {
			ordered = append(ordered, orderedCheckpoint{checkpoint: record.checkpoint, order: record.order})
		}
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].order < ordered[j].order })
	checkpoints := make([]Checkpoint, 0, len(ordered))
	for _, item := range ordered {
		checkpoints = append(checkpoints, item.checkpoint)
	}

	partyIndex := make(map[string][]string, len(c.byParty))
	for partyID, runIDs := range c.byParty {
		partyIndex[partyID] = append([]string(nil), runIDs...)
	}
	snapshot := dungeonRunSnapshot{
		Version:     snapshotVersion,
		Config:      c.cfg,
		Day:         c.day,
		Generation:  c.generation,
		Sequence:    c.sequence,
		RecordOrder: c.recordOrder,
		Cursor:      c.cursor,
		Runs:        runs,
		Checkpoints: checkpoints,
		PartyIndex:  partyIndex,
		Stats:       c.stats,
	}
	return marshalDungeonRunSnapshot(snapshot)
}

// Restore replaces the whole ledger state with one snapshot atomically. The
// snapshot carries its own bounds.
func (c *DungeonRunCheckpoint) Restore(data []byte) error {
	var snapshot dungeonRunSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return c.rejectRestore()
	}
	restored, err := buildLedgerFromSnapshot(snapshot)
	if err != nil {
		return c.rejectRestore()
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = restored.cfg
	c.day = restored.day
	c.generation = restored.generation
	c.sequence = restored.sequence
	c.recordOrder = restored.recordOrder
	c.cursor = restored.cursor
	c.runs = restored.runs
	c.checkpoints = restored.checkpoints
	c.byParty = restored.byParty
	c.partyActive = restored.partyActive
	c.leases = restored.leases
	c.stats = restored.stats
	return nil
}

func (c *DungeonRunCheckpoint) rejectRestore() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stats.Rejected++
	return ErrBadSnapshot
}

// dungeonRunSnapshot is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the checkpoint index or the party
// index directly.
type dungeonRunSnapshot struct {
	Version     int
	Config      RunConfig
	Day         uint64
	Generation  uint64
	Sequence    uint64
	RecordOrder uint64
	Cursor      uint64
	Runs        []Run
	Checkpoints []Checkpoint
	PartyIndex  map[string][]string
	Stats       RunStats
}

const (
	snapshotVersion   = 1
	maxReclaimInspect = 32
)

func (c *DungeonRunCheckpoint) rejectLocked(err error) error {
	c.stats.Rejected++
	return err
}

func addDays(day uint64, days int) uint64 {
	if days <= 0 {
		return day
	}
	delta := uint64(days)
	if ^uint64(0)-day < delta {
		return ^uint64(0)
	}
	return day + delta
}

func (c *DungeonRunCheckpoint) detachLeaseLocked(record *checkpointRecord) {
	if record.leaseIndex >= 0 && record.leaseIndex < len(c.leases) && c.leases[record.leaseIndex] == record {
		heap.Remove(&c.leases, record.leaseIndex)
		return
	}
	record.leaseIndex = -1
}

func (c *DungeonRunCheckpoint) expireLeaseLocked(runRecord *runRecord, checkpointRecord *checkpointRecord) {
	c.detachLeaseLocked(checkpointRecord)
	if checkpointRecord.checkpoint.State == CheckpointLeased {
		c.stats.Leases--
	}
	checkpointRecord.checkpoint.State = CheckpointExpired
	if runRecord.run.State == RunPaused {
		c.stats.Paused--
	} else if runRecord.run.State == RunActive {
		c.stats.Active--
	}
	runRecord.run.State = RunAbandoned
	delete(c.partyActive, runRecord.run.PartyID)
	c.stats.AbandonedTotal++
	c.stats.Abandoned++
	c.stats.ExpiredLeases++
}

// validRunConfig reports whether the bounds are usable.
func validRunConfig(cfg RunConfig) bool {
	return cfg.MaxRuns > 0 &&
		cfg.MaxFloors > 0 &&
		cfg.MaxParty > 0 &&
		cfg.MaxDifficulty > 0 &&
		cfg.CheckpointTTL > 0 &&
		cfg.ReclaimBudget > 0
}

func validSnapshotRun(run Run) bool {
	return run.RunID != "" &&
		run.PartyID != "" &&
		run.LeaderID != "" &&
		run.PartySize > 0 &&
		run.Floors > 0 &&
		run.Difficulty >= 0 &&
		run.Floor >= 0 && run.Floor <= run.Floors &&
		run.State != "" &&
		run.Sequence > 0 &&
		run.Generation > 0
}

func validRunState(state string) bool {
	return state == RunActive || state == RunPaused || state == RunCompleted || state == RunAbandoned
}

func validCheckpointState(state string) bool {
	return state == CheckpointReady || state == CheckpointLeased || state == CheckpointConsumed || state == CheckpointExpired
}

func buildLedgerFromSnapshot(snapshot dungeonRunSnapshot) (*DungeonRunCheckpoint, error) {
	if snapshot.Version != snapshotVersion || !validRunConfig(snapshot.Config) || snapshot.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	runs := append([]Run(nil), snapshot.Runs...)
	sort.Slice(runs, func(i, j int) bool { return runs[i].Sequence < runs[j].Sequence })
	runByID := make(map[string]Run, len(runs))
	partyIDs := make(map[string][]string)
	sequenceOwners := make(map[uint64]string, len(runs))
	var maximumSequence uint64
	activeCount, pausedCount, completedCount, abandonedCount := 0, 0, 0, 0
	floorsCleared := 0
	activeParties := make(map[string]string)

	for _, run := range runs {
		if !validSnapshotRun(run) || !validRunState(run.State) {
			return nil, ErrBadSnapshot
		}
		if _, exists := runByID[run.RunID]; exists {
			return nil, ErrBadSnapshot
		}
		if owner, exists := sequenceOwners[run.Sequence]; exists && owner != "" {
			return nil, ErrBadSnapshot
		}
		sequenceOwners[run.Sequence] = run.RunID
		if run.Sequence > maximumSequence {
			maximumSequence = run.Sequence
		}
		runByID[run.RunID] = run
		partyIDs[run.PartyID] = append(partyIDs[run.PartyID], run.RunID)
		floorsCleared += run.Floor

		switch run.State {
		case RunActive:
			activeCount++
		case RunPaused:
			pausedCount++
		case RunCompleted:
			completedCount++
		case RunAbandoned:
			abandonedCount++
		}
		if run.State == RunActive || run.State == RunPaused {
			if existing, exists := activeParties[run.PartyID]; exists && existing != run.RunID {
				return nil, ErrBadSnapshot
			}
			activeParties[run.PartyID] = run.RunID
		}
	}

	checkpoints := append([]Checkpoint(nil), snapshot.Checkpoints...)
	checkpointByRun := make(map[string][]Checkpoint)
	leaseCount := 0
	for _, checkpoint := range checkpoints {
		run, exists := runByID[checkpoint.RunID]
		if !exists || checkpoint.Floor < 1 || checkpoint.Floor > run.Floors ||
			!validCheckpointState(checkpoint.State) || checkpoint.Expires == 0 ||
			checkpoint.Sequence != uint64(checkpoint.Floor) || checkpoint.Generation == 0 {
			return nil, ErrBadSnapshot
		}
		checkpointByRun[checkpoint.RunID] = append(checkpointByRun[checkpoint.RunID], checkpoint)
		if checkpoint.State == CheckpointLeased {
			leaseCount++
		}
	}

	for _, run := range runs {
		records := checkpointByRun[run.RunID]
		if len(records) != run.Floor {
			return nil, ErrBadSnapshot
		}
		for index, checkpoint := range records {
			if checkpoint.Floor != index+1 {
				return nil, ErrBadSnapshot
			}
			if checkpoint.State == CheckpointLeased && index != len(records)-1 {
				return nil, ErrBadSnapshot
			}
			if checkpoint.State == CheckpointExpired && index != len(records)-1 {
				return nil, ErrBadSnapshot
			}
		}
		if run.State == RunCompleted && run.Floor != run.Floors {
			return nil, ErrBadSnapshot
		}
		if run.State == RunPaused {
			if len(records) == 0 || records[len(records)-1].State != CheckpointLeased {
				return nil, ErrBadSnapshot
			}
			continue
		}
		if len(records) > 0 && records[len(records)-1].State == CheckpointLeased {
			return nil, ErrBadSnapshot
		}
		if len(records) > 0 && records[len(records)-1].State == CheckpointExpired && run.State != RunAbandoned {
			return nil, ErrBadSnapshot
		}
		if run.State == RunActive || run.State == RunCompleted {
			if len(records) > 0 {
				lastState := records[len(records)-1].State
				if lastState != CheckpointReady && lastState != CheckpointConsumed {
					return nil, ErrBadSnapshot
				}
			}
		}
	}
	if snapshot.Sequence < maximumSequence {
		return nil, ErrBadSnapshot
	}
	if snapshot.RecordOrder < uint64(len(checkpoints)) {
		return nil, ErrBadSnapshot
	}

	for partyID, expectedRuns := range partyIDs {
		actualRuns, exists := snapshot.PartyIndex[partyID]
		if !exists || len(actualRuns) != len(expectedRuns) {
			return nil, ErrBadSnapshot
		}
		for index := range expectedRuns {
			if actualRuns[index] != expectedRuns[index] {
				return nil, ErrBadSnapshot
			}
		}
	}
	if len(snapshot.PartyIndex) != len(partyIDs) {
		return nil, ErrBadSnapshot
	}
	for partyID, runIDs := range snapshot.PartyIndex {
		if partyID == "" {
			return nil, ErrBadSnapshot
		}
		seen := make(map[string]struct{}, len(runIDs))
		for _, runID := range runIDs {
			run, exists := runByID[runID]
			if !exists || run.PartyID != partyID {
				return nil, ErrBadSnapshot
			}
			if _, duplicate := seen[runID]; duplicate {
				return nil, ErrBadSnapshot
			}
			seen[runID] = struct{}{}
		}
	}

	stats := snapshot.Stats
	if stats.Runs != len(runs) || stats.Active != activeCount || stats.Paused != pausedCount ||
		stats.Completed != completedCount || stats.Abandoned != abandonedCount ||
		stats.Checkpoints != len(checkpoints) || stats.Leases != leaseCount ||
		stats.FloorsCleared != floorsCleared || stats.Generation != snapshot.Generation ||
		stats.Started < 0 || uint64(stats.Started) != snapshot.Sequence ||
		stats.Advanced < 0 || uint64(stats.Advanced) != snapshot.RecordOrder ||
		stats.PausedTotal < int64(pausedCount) || stats.CompletedTotal < int64(completedCount) ||
		stats.AbandonedTotal < int64(abandonedCount) || stats.ExpiredLeases > stats.AbandonedTotal {
		return nil, ErrBadSnapshot
	}
	if stats.Started < 0 || stats.Advanced < 0 || stats.PausedTotal < 0 || stats.Resumed < 0 ||
		stats.CompletedTotal < 0 || stats.AbandonedTotal < 0 || stats.ExpiredLeases < 0 ||
		stats.Rejected < 0 {
		return nil, ErrBadSnapshot
	}

	restored := &DungeonRunCheckpoint{
		cfg:         snapshot.Config,
		day:         snapshot.Day,
		generation:  snapshot.Generation,
		sequence:    snapshot.Sequence,
		recordOrder: snapshot.RecordOrder,
		cursor:      snapshot.Cursor,
		runs:        make(map[string]*runRecord, len(runs)),
		checkpoints: make(map[string][]*checkpointRecord, len(checkpointByRun)),
		byParty:     make(map[string][]string, len(partyIDs)),
		partyActive: make(map[string]string, len(activeParties)),
		stats:       stats,
	}
	for _, run := range runs {
		closed := run.State == RunCompleted || run.State == RunAbandoned
		restored.runs[run.RunID] = &runRecord{run: run, order: run.Sequence, closed: closed}
	}
	for index, checkpoint := range checkpoints {
		record := &checkpointRecord{
			checkpoint: checkpoint,
			order:      uint64(index + 1),
			closed:     false,
			leaseIndex: -1,
		}
		restored.checkpoints[checkpoint.RunID] = append(restored.checkpoints[checkpoint.RunID], record)
		if checkpoint.State == CheckpointLeased {
			heap.Push(&restored.leases, record)
		}
	}
	for partyID, runIDs := range partyIDs {
		restored.byParty[partyID] = append([]string(nil), runIDs...)
	}
	for partyID, runID := range activeParties {
		restored.partyActive[partyID] = runID
	}
	return restored, nil
}

// marshalDungeonRunSnapshot encodes a snapshot.
func marshalDungeonRunSnapshot(snap dungeonRunSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}
