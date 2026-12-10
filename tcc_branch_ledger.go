package task

import (
	"container/heap"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the transaction coordinator.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrGlobalMissing   = errors.New("global transaction is not known")
	ErrGlobalExists    = errors.New("global transaction is already open")
	ErrGlobalLimit     = errors.New("global transaction capacity reached")
	ErrGlobalState     = errors.New("global transaction is not in a usable state")
	ErrBranchMissing   = errors.New("branch is not known")
	ErrBranchExists    = errors.New("branch is already registered")
	ErrBranchLimit     = errors.New("branch capacity reached")
	ErrBranchState     = errors.New("branch is not in a usable state")
	ErrPhaseOrder      = errors.New("two-phase order was not respected")
	ErrCommitRecheck   = errors.New("branch ledger changed after the commit check")
	ErrSealed          = errors.New("global transaction is sealed")
	ErrStaleSnapshot   = errors.New("snapshot revision is older than the live ledger")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Global transaction states.
const (
	TccTrying     = "trying"
	TccCommitting = "committing"
	TccCommitted  = "committed"
	TccAborted    = "aborted"
)

// Branch states.
const (
	TccBranchTried      = "tried"
	TccBranchCommitted  = "committed"
	TccBranchRolledBack = "rolledback"
)

// TccConfig bounds one coordinator. MaxGlobals counts global transaction
// records; MaxBranches counts branches one global may hold; SealBudget is the
// number of resolved globals one seal pass may seal.
type TccConfig struct {
	MaxGlobals  int
	MaxBranches int
	SealBudget  int
}

// GlobalState is the visible state of one global transaction.
type GlobalState struct {
	GlobalID   string
	State      string
	Branches   int
	Committed  int
	RolledBack int
	Revision   uint64
	Generation uint64
}

// BranchState is the visible state of one branch.
type BranchState struct {
	GlobalID string
	BranchID string
	State    string
	Revision uint64
}

// BranchEvent is one branch transition kept by the ledger trail.
type BranchEvent struct {
	GlobalID string
	BranchID string
	From     string
	To       string
	Revision uint64
}

// CommitTicket is the outcome of the commit check of one global transaction.
type CommitTicket struct {
	GlobalID string
	Ticket   uint64
	Branches int
	Resolved int
	Revision uint64
}

// BranchReceipt is the outcome of one accepted branch decision.
type BranchReceipt struct {
	GlobalID string
	BranchID string
	State    string
	Revision uint64
}

// CommitReceipt is the outcome of one accepted global commit.
type CommitReceipt struct {
	GlobalID   string
	Ticket     uint64
	Branches   int
	Committed  int
	RolledBack int
	Revision   uint64
}

// AbortReport is the outcome of one accepted global abort.
type AbortReport struct {
	GlobalID   string
	RolledBack int
	Revision   uint64
}

// SealReport is the outcome of one bounded seal pass.
type SealReport struct {
	Sealed     int
	Remaining  int
	Branches   int
	Revision   uint64
	Generation uint64
}

// TccStats counts the activity of one coordinator.
type TccStats struct {
	Globals    int
	Branches   int
	Trying     int
	Committing int
	Committed  int
	Aborted    int
	Sealed     int
	Begins     int64
	BranchOps  int64
	Commits    int64
	Rollbacks  int64
	Aborts     int64
	Rejected   int64
	Revision   uint64
	Generation uint64
}

// TccAudit reconciles the branch ledger with the global states.
type TccAudit struct {
	Globals      int
	Branches     int
	Tried        int
	Committed    int
	RolledBack   int
	TicketActive int
	Consistent   bool
	Revision     uint64
	Generation   uint64
}

// tccBranch is one branch record.
type tccBranch struct {
	id       string
	state    string
	revision uint64
}

// tccTicket is the result of one commit check.
type tccTicket struct {
	id       uint64
	branches int
	resolved int
	revision uint64
	attempt  uint64
}

// tccGlobal is one global transaction record.
type tccGlobal struct {
	id       string
	state    string
	sealed   bool
	branches map[string]*tccBranch
	ticket   *tccTicket
	revision uint64
	attempt  uint64
	sealPos  int
}

// tccEvent is the compact internal form of one branch transition. The
// branch identifier is the key of the trail map.
type tccEvent struct {
	global   string
	from     string
	to       string
	revision uint64
}

// tccSealHeap orders resolved, unsealed globals by identifier. A global is in
// the heap at most once, so a seal pass never has to scan the whole table.
type tccSealHeap []*tccGlobal

func (h tccSealHeap) Len() int           { return len(h) }
func (h tccSealHeap) Less(i, j int) bool { return h[i].id < h[j].id }
func (h tccSealHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].sealPos = i
	h[j].sealPos = j
}
func (h *tccSealHeap) Push(value any) {
	global := value.(*tccGlobal)
	global.sealPos = len(*h)
	*h = append(*h, global)
}
func (h *tccSealHeap) Pop() any {
	old := *h
	last := len(old) - 1
	global := old[last]
	old[last] = nil
	*h = old[:last]
	global.sealPos = -1
	return global
}

// TccCoordinator arbitrates global transaction states and the branch ledger
// of a distributed transaction.
type TccCoordinator struct {
	cfg TccConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	ticketSeq  uint64
	globals    map[string]*tccGlobal
	trails     map[string][]tccEvent
	stats      TccStats
	sealQueue  tccSealHeap
}

// NewTccCoordinator builds an empty coordinator at generation 1 and revision
// 0. No global transaction is open and no branch is registered.
func NewTccCoordinator(cfg TccConfig) *TccCoordinator {
	return &TccCoordinator{
		cfg:        cfg,
		generation: 1,
		globals:    make(map[string]*tccGlobal),
		trails:     make(map[string][]tccEvent),
		stats:      TccStats{Generation: 1},
	}
}

// Config returns the bounds the coordinator was built with.
func (c *TccCoordinator) Config() TccConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Generation reports the current configuration generation.
func (c *TccCoordinator) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// Revision reports the current state revision.
func (c *TccCoordinator) Revision() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.revision
}

// GlobalCount reports how many global transaction records are retained.
func (c *TccCoordinator) GlobalCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.globals)
}

// BranchCount reports how many branch records the current attempts hold.
func (c *TccCoordinator) BranchCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats.Branches
}

// SealedCount reports how many global records are sealed.
func (c *TccCoordinator) SealedCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats.Sealed
}

// Stats returns the counters of the coordinator.
func (c *TccCoordinator) Stats() TccStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	stats := c.stats
	stats.Globals = len(c.globals)
	stats.Revision = c.revision
	stats.Generation = c.generation
	return stats
}

// State reports one global transaction.
func (c *TccCoordinator) State(globalID string) (GlobalState, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	global, ok := c.globals[globalID]
	if !ok {
		return GlobalState{}, false
	}
	return c.globalStateLocked(global), true
}

// States reports every global transaction in ascending identifier order.
func (c *TccCoordinator) States() []GlobalState {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := make([]string, 0, len(c.globals))
	for id := range c.globals {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	states := make([]GlobalState, 0, len(ids))
	for _, id := range ids {
		states = append(states, c.globalStateLocked(c.globals[id]))
	}
	return states
}

// BranchState reports one branch of one global transaction.
func (c *TccCoordinator) BranchState(globalID, branchID string) (BranchState, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	global, ok := c.globals[globalID]
	if !ok {
		return BranchState{}, false
	}
	branch, ok := global.branches[branchID]
	if !ok {
		return BranchState{}, false
	}
	return BranchState{
		GlobalID: globalID,
		BranchID: branch.id,
		State:    branch.state,
		Revision: branch.revision,
	}, true
}

// Branches reports every branch of one global transaction in ascending
// identifier order.
func (c *TccCoordinator) Branches(globalID string) []BranchState {
	c.mu.Lock()
	defer c.mu.Unlock()
	global, ok := c.globals[globalID]
	if !ok {
		return nil
	}
	ids := make([]string, 0, len(global.branches))
	for id := range global.branches {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	branches := make([]BranchState, 0, len(ids))
	for _, id := range ids {
		branch := global.branches[id]
		branches = append(branches, BranchState{
			GlobalID: globalID,
			BranchID: branch.id,
			State:    branch.state,
			Revision: branch.revision,
		})
	}
	return branches
}

// BranchView reports every branch of every retained global transaction,
// ordered by global identifier and then by branch identifier.
func (c *TccCoordinator) BranchView() []BranchState {
	c.mu.Lock()
	defer c.mu.Unlock()
	globalIDs := make([]string, 0, len(c.globals))
	for id := range c.globals {
		globalIDs = append(globalIDs, id)
	}
	sort.Strings(globalIDs)
	view := make([]BranchState, 0, c.branchCountLocked())
	for _, globalID := range globalIDs {
		global := c.globals[globalID]
		branchIDs := make([]string, 0, len(global.branches))
		for id := range global.branches {
			branchIDs = append(branchIDs, id)
		}
		sort.Strings(branchIDs)
		for _, branchID := range branchIDs {
			branch := global.branches[branchID]
			view = append(view, BranchState{
				GlobalID: globalID,
				BranchID: branch.id,
				State:    branch.state,
				Revision: branch.revision,
			})
		}
	}
	return view
}

// BranchThrough reports the transition trail of one branch identifier in
// ascending revision order. The trail survives re-opening a global
// transaction under the same identifier.
func (c *TccCoordinator) BranchThrough(branchID string) []BranchEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	trail := c.trails[branchID]
	events := make([]BranchEvent, len(trail))
	for index, event := range trail {
		events[index] = BranchEvent{
			GlobalID: event.global,
			BranchID: branchID,
			From:     event.from,
			To:       event.to,
			Revision: event.revision,
		}
	}
	return events
}

// globalStateLocked builds the visible state of one global transaction. The
// caller holds c.mu.
func (c *TccCoordinator) globalStateLocked(global *tccGlobal) GlobalState {
	committed := 0
	rolledBack := 0
	for _, branch := range global.branches {
		switch branch.state {
		case TccBranchCommitted:
			committed++
		case TccBranchRolledBack:
			rolledBack++
		}
	}
	return GlobalState{
		GlobalID:   global.id,
		State:      global.state,
		Branches:   len(global.branches),
		Committed:  committed,
		RolledBack: rolledBack,
		Revision:   global.revision,
		Generation: c.generation,
	}
}

// branchCountLocked counts the branch records of every current attempt. The
// caller holds c.mu.
func (c *TccCoordinator) branchCountLocked() int {
	total := 0
	for _, global := range c.globals {
		total += len(global.branches)
	}
	return total
}

func validGlobalState(state string) bool {
	switch state {
	case TccTrying, TccCommitting, TccCommitted, TccAborted:
		return true
	default:
		return false
	}
}

func validBranchState(state string) bool {
	switch state {
	case TccBranchTried, TccBranchCommitted, TccBranchRolledBack:
		return true
	default:
		return false
	}
}

func resolvedGlobal(global *tccGlobal) bool {
	return resolvedState(global) && !global.sealed
}

func resolvedState(global *tccGlobal) bool {
	return global.state == TccCommitted || global.state == TccAborted
}

func (c *TccCoordinator) rejectLocked(err error) error {
	c.stats.Rejected++
	return err
}

func (c *TccCoordinator) addGlobalStateLocked(state string, delta int) {
	switch state {
	case TccTrying:
		c.stats.Trying += delta
	case TccCommitting:
		c.stats.Committing += delta
	case TccCommitted:
		c.stats.Committed += delta
	case TccAborted:
		c.stats.Aborted += delta
	}
}

func (c *TccCoordinator) setGlobalStateLocked(global *tccGlobal, state string) {
	if global.state == state {
		return
	}
	if validGlobalState(global.state) {
		c.addGlobalStateLocked(global.state, -1)
	}
	global.state = state
	c.addGlobalStateLocked(state, 1)
}

func (c *TccCoordinator) addTrailLocked(globalID, branchID, from, to string, revision uint64) {
	c.trails[branchID] = append(c.trails[branchID], tccEvent{
		global:   globalID,
		from:     from,
		to:       to,
		revision: revision,
	})
}

func (c *TccCoordinator) syncSealQueueLocked(global *tccGlobal) {
	if resolvedGlobal(global) {
		if global.sealPos < 0 {
			heap.Push(&c.sealQueue, global)
		}
		return
	}
	if global.sealPos >= 0 {
		heap.Remove(&c.sealQueue, global.sealPos)
	}
}

func (c *TccCoordinator) resolvedBranchCountLocked(global *tccGlobal) int {
	resolved := 0
	for _, branch := range global.branches {
		if branch.state != TccBranchTried {
			resolved++
		}
	}
	return resolved
}

func (c *TccCoordinator) branchDecisionCountsLocked(global *tccGlobal) (committed, rolledBack int) {
	for _, branch := range global.branches {
		switch branch.state {
		case TccBranchCommitted:
			committed++
		case TccBranchRolledBack:
			rolledBack++
		}
	}
	return committed, rolledBack
}

// abortLocked makes an attempt irrevocably aborted. All branches that have not
// already been rolled back are compensated, so an aborted global always owns an
// all-rolled-back branch ledger. It returns the number of branch transitions.
func (c *TccCoordinator) abortLocked(global *tccGlobal) int {
	if global.sealPos >= 0 {
		heap.Remove(&c.sealQueue, global.sealPos)
	}
	c.revision++
	moved := 0
	for branchID, branch := range global.branches {
		if branch.state == TccBranchRolledBack {
			continue
		}
		from := branch.state
		branch.state = TccBranchRolledBack
		branch.revision = c.revision
		c.addTrailLocked(global.id, branchID, from, TccBranchRolledBack, c.revision)
		moved++
	}
	global.ticket = nil
	c.setGlobalStateLocked(global, TccAborted)
	global.revision = c.revision
	c.stats.Rollbacks += int64(moved)
	c.stats.Revision = c.revision
	c.syncSealQueueLocked(global)
	return moved
}

func (c *TccCoordinator) refreshCurrentStatsLocked() {
	c.stats.Globals = len(c.globals)
	c.stats.Branches = 0
	c.stats.Trying = 0
	c.stats.Committing = 0
	c.stats.Committed = 0
	c.stats.Aborted = 0
	c.stats.Sealed = 0
	for _, global := range c.globals {
		c.stats.Branches += len(global.branches)
		c.addGlobalStateLocked(global.state, 1)
		if global.sealed {
			c.stats.Sealed++
		}
	}
	c.stats.Revision = c.revision
	c.stats.Generation = c.generation
}

// Configure replaces the bounds without touching global transactions, branches
// or their states. Every bound must be positive, MaxGlobals must not be
// smaller than the retained global records and MaxBranches must not be smaller
// than the largest branch table. A successful configuration advances the
// generation only.
func (c *TccCoordinator) Configure(cfg TccConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cfg.MaxGlobals <= 0 || cfg.MaxBranches <= 0 || cfg.SealBudget <= 0 || cfg.MaxGlobals < len(c.globals) {
		return c.rejectLocked(ErrInvalidArgument)
	}
	for _, global := range c.globals {
		if len(global.branches) > cfg.MaxBranches {
			return c.rejectLocked(ErrInvalidArgument)
		}
	}
	c.cfg = cfg
	c.generation++
	c.stats.Generation = c.generation
	return nil
}

// Begin opens one global transaction. The identifier must not be empty, a
// global transaction that is still open rejects a second Begin and a new
// record must stay within MaxGlobals. Re-opening a resolved global identifier
// starts a fresh attempt and clears its current branch table.
func (c *TccCoordinator) Begin(globalID string) (GlobalState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if globalID == "" {
		return GlobalState{}, c.rejectLocked(ErrInvalidArgument)
	}
	global, exists := c.globals[globalID]
	if exists {
		if global.sealed {
			return GlobalState{}, c.rejectLocked(ErrSealed)
		}
		if global.state == TccTrying || global.state == TccCommitting {
			return GlobalState{}, c.rejectLocked(ErrGlobalExists)
		}
		if global.state != TccCommitted && global.state != TccAborted {
			return GlobalState{}, c.rejectLocked(ErrGlobalState)
		}
		if global.sealPos >= 0 {
			heap.Remove(&c.sealQueue, global.sealPos)
		}
		c.stats.Branches -= len(global.branches)
		c.setGlobalStateLocked(global, TccTrying)
		global.branches = make(map[string]*tccBranch)
		global.ticket = nil
		global.sealed = false
		global.attempt++
		c.revision++
		global.revision = c.revision
		c.stats.Begins++
		c.stats.Revision = c.revision
		return c.globalStateLocked(global), nil
	}
	if len(c.globals) >= c.cfg.MaxGlobals {
		return GlobalState{}, c.rejectLocked(ErrGlobalLimit)
	}
	c.revision++
	global = &tccGlobal{
		id:       globalID,
		state:    TccTrying,
		branches: make(map[string]*tccBranch),
		revision: c.revision,
		attempt:  1,
		sealPos:  -1,
	}
	c.globals[globalID] = global
	c.stats.Globals = len(c.globals)
	c.addGlobalStateLocked(TccTrying, 1)
	c.stats.Begins++
	c.stats.Revision = c.revision
	return c.globalStateLocked(global), nil
}

// Branch registers one branch of one global transaction. Both identifiers must
// not be empty, the global transaction must be trying, the branch must not be
// registered already and the branch table must stay within MaxBranches. A
// registered branch starts in the tried state.
func (c *TccCoordinator) Branch(globalID, branchID string) (BranchState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if globalID == "" || branchID == "" {
		return BranchState{}, c.rejectLocked(ErrInvalidArgument)
	}
	global, ok := c.globals[globalID]
	if !ok {
		return BranchState{}, c.rejectLocked(ErrGlobalMissing)
	}
	if global.sealed {
		return BranchState{}, c.rejectLocked(ErrSealed)
	}
	if global.state != TccTrying {
		return BranchState{}, c.rejectLocked(ErrGlobalState)
	}
	if _, exists := global.branches[branchID]; exists {
		return BranchState{}, c.rejectLocked(ErrBranchExists)
	}
	if len(global.branches) >= c.cfg.MaxBranches {
		return BranchState{}, c.rejectLocked(ErrBranchLimit)
	}
	c.revision++
	branch := &tccBranch{id: branchID, state: TccBranchTried, revision: c.revision}
	global.branches[branchID] = branch
	global.revision = c.revision
	c.stats.Branches++
	c.stats.BranchOps++
	c.stats.Revision = c.revision
	c.addTrailLocked(globalID, branchID, "", TccBranchTried, c.revision)
	return BranchState{
		GlobalID: globalID,
		BranchID: branchID,
		State:    branch.state,
		Revision: branch.revision,
	}, nil
}

// CommitBranch commits one tried branch of a trying global transaction. The
// branch must exist and must still be tried.
func (c *TccCoordinator) CommitBranch(globalID, branchID string) (BranchReceipt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if globalID == "" || branchID == "" {
		return BranchReceipt{}, c.rejectLocked(ErrInvalidArgument)
	}
	global, ok := c.globals[globalID]
	if !ok {
		return BranchReceipt{}, c.rejectLocked(ErrGlobalMissing)
	}
	if global.sealed {
		return BranchReceipt{}, c.rejectLocked(ErrSealed)
	}
	if global.state != TccTrying {
		return BranchReceipt{}, c.rejectLocked(ErrGlobalState)
	}
	branch, ok := global.branches[branchID]
	if !ok {
		return BranchReceipt{}, c.rejectLocked(ErrBranchMissing)
	}
	if branch.state != TccBranchTried {
		return BranchReceipt{}, c.rejectLocked(ErrBranchState)
	}
	c.revision++
	branch.state = TccBranchCommitted
	branch.revision = c.revision
	global.revision = c.revision
	c.stats.BranchOps++
	c.stats.Revision = c.revision
	c.addTrailLocked(globalID, branchID, TccBranchTried, TccBranchCommitted, c.revision)
	return BranchReceipt{
		GlobalID: globalID,
		BranchID: branchID,
		State:    branch.state,
		Revision: branch.revision,
	}, nil
}

// BeginCommit runs the first phase of the global commit. The global
// transaction must be trying, must hold at least one branch and every branch
// must be tried or already committed. A global transaction that is not trying
// is reported as a phase order error. It records the branch table and the
// revision the check was made at and returns a ticket.
func (c *TccCoordinator) BeginCommit(globalID string) (CommitTicket, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if globalID == "" {
		return CommitTicket{}, c.rejectLocked(ErrInvalidArgument)
	}
	global, ok := c.globals[globalID]
	if !ok {
		return CommitTicket{}, c.rejectLocked(ErrGlobalMissing)
	}
	if global.sealed {
		return CommitTicket{}, c.rejectLocked(ErrSealed)
	}
	if global.state != TccTrying {
		return CommitTicket{}, c.rejectLocked(ErrPhaseOrder)
	}
	usable := 0
	resolvedBranches := 0
	for _, branch := range global.branches {
		switch branch.state {
		case TccBranchTried:
			usable++
		case TccBranchCommitted:
			usable++
			resolvedBranches++
		case TccBranchRolledBack:
			resolvedBranches++
		default:
			return CommitTicket{}, c.rejectLocked(ErrBranchState)
		}
	}
	if len(global.branches) == 0 || usable == 0 {
		return CommitTicket{}, c.rejectLocked(ErrBranchState)
	}
	c.revision++
	c.ticketSeq++
	ticket := &tccTicket{
		id:       c.ticketSeq,
		branches: len(global.branches),
		resolved: resolvedBranches,
		revision: c.revision,
		attempt:  global.attempt,
	}
	global.ticket = ticket
	global.revision = c.revision
	c.setGlobalStateLocked(global, TccCommitting)
	c.stats.Revision = c.revision
	return CommitTicket{
		GlobalID: globalID,
		Ticket:   ticket.id,
		Branches: ticket.branches,
		Resolved: ticket.resolved,
		Revision: ticket.revision,
	}, nil
}

// Commit runs the second phase of the global commit. The global transaction
// must be committing; any other state is reported as a phase order error. The
// branch table and the revision must still match the recorded check; a branch
// that rolled back after the check makes the commit abort and be reported as a
// recheck failure. An accepted commit commits every remaining tried branch.
func (c *TccCoordinator) Commit(globalID string) (CommitReceipt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if globalID == "" {
		return CommitReceipt{}, c.rejectLocked(ErrInvalidArgument)
	}
	global, ok := c.globals[globalID]
	if !ok {
		return CommitReceipt{}, c.rejectLocked(ErrGlobalMissing)
	}
	if global.sealed {
		return CommitReceipt{}, c.rejectLocked(ErrSealed)
	}
	if global.state != TccCommitting {
		return CommitReceipt{}, c.rejectLocked(ErrPhaseOrder)
	}
	ticket := global.ticket
	if ticket == nil {
		return CommitReceipt{}, c.rejectLocked(ErrPhaseOrder)
	}

	consistent := ticket.id > 0 && ticket.revision == c.revision &&
		ticket.attempt == global.attempt && ticket.branches == len(global.branches) &&
		ticket.resolved == c.resolvedBranchCountLocked(global)
	rolledBack := 0
	for _, branch := range global.branches {
		switch branch.state {
		case TccBranchTried, TccBranchCommitted:
		case TccBranchRolledBack:
			rolledBack++
			consistent = false
		default:
			consistent = false
		}
	}
	if !consistent || rolledBack != 0 {
		c.abortLocked(global)
		c.stats.Aborts++
		return CommitReceipt{}, c.rejectLocked(ErrCommitRecheck)
	}

	c.revision++
	for branchID, branch := range global.branches {
		if branch.state != TccBranchTried {
			continue
		}
		branch.state = TccBranchCommitted
		branch.revision = c.revision
		c.addTrailLocked(globalID, branchID, TccBranchTried, TccBranchCommitted, c.revision)
	}
	global.ticket = nil
	global.revision = c.revision
	c.setGlobalStateLocked(global, TccCommitted)
	c.syncSealQueueLocked(global)
	committed, rolled := c.branchDecisionCountsLocked(global)
	c.stats.Commits++
	c.stats.Revision = c.revision
	return CommitReceipt{
		GlobalID:   globalID,
		Ticket:     ticket.id,
		Branches:   len(global.branches),
		Committed:  committed,
		RolledBack: rolled,
		Revision:   c.revision,
	}, nil
}

// Rollback rolls back one tried branch. The global transaction must be trying
// or committing and the branch must still be tried.
func (c *TccCoordinator) Rollback(globalID, branchID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if globalID == "" || branchID == "" {
		return c.rejectLocked(ErrInvalidArgument)
	}
	global, ok := c.globals[globalID]
	if !ok {
		return c.rejectLocked(ErrGlobalMissing)
	}
	if global.sealed {
		return c.rejectLocked(ErrSealed)
	}
	if global.state != TccTrying && global.state != TccCommitting {
		return c.rejectLocked(ErrGlobalState)
	}
	branch, ok := global.branches[branchID]
	if !ok {
		return c.rejectLocked(ErrBranchMissing)
	}
	if branch.state != TccBranchTried {
		return c.rejectLocked(ErrBranchState)
	}
	c.revision++
	branch.state = TccBranchRolledBack
	branch.revision = c.revision
	global.revision = c.revision
	c.stats.BranchOps++
	c.stats.Rollbacks++
	c.stats.Revision = c.revision
	c.addTrailLocked(globalID, branchID, TccBranchTried, TccBranchRolledBack, c.revision)
	return nil
}

// Abort aborts one trying or committing global transaction and rolls back
// every remaining tried branch.
func (c *TccCoordinator) Abort(globalID string) (AbortReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if globalID == "" {
		return AbortReport{}, c.rejectLocked(ErrInvalidArgument)
	}
	global, ok := c.globals[globalID]
	if !ok {
		return AbortReport{}, c.rejectLocked(ErrGlobalMissing)
	}
	if global.sealed {
		return AbortReport{}, c.rejectLocked(ErrSealed)
	}
	if global.state != TccTrying && global.state != TccCommitting {
		return AbortReport{}, c.rejectLocked(ErrGlobalState)
	}
	rolledBack := c.abortLocked(global)
	c.stats.Aborts++
	return AbortReport{
		GlobalID:   globalID,
		RolledBack: rolledBack,
		Revision:   c.revision,
	}, nil
}

// Seal seals at most SealBudget resolved global transactions in ascending
// identifier order. A sealed global transaction rejects every further
// mutation. A pass that seals nothing leaves the revision unchanged.
func (c *TccCoordinator) Seal() (SealReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	budget := c.cfg.SealBudget
	if budget > 32 {
		budget = 32
	}
	sealed := 0
	branches := 0
	for sealed < budget && len(c.sealQueue) > 0 {
		global := heap.Pop(&c.sealQueue).(*tccGlobal)
		if global.sealed || !resolvedState(global) {
			continue
		}
		c.revision++
		global.sealed = true
		global.revision = c.revision
		c.stats.Sealed++
		sealed++
		branches += len(global.branches)
	}
	c.stats.Revision = c.revision
	return SealReport{
		Sealed:     sealed,
		Remaining:  len(c.sealQueue),
		Branches:   branches,
		Revision:   c.revision,
		Generation: c.generation,
	}, nil
}

// Audit reconciles the branch ledger with the global states: every branch
// belongs to its global, a committed global holds only committed branches, an
// aborted global holds only rolled back branches and a commit ticket is active
// exactly while a global is committing.
func (c *TccCoordinator) Audit() (TccAudit, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	audit := TccAudit{
		Globals:    len(c.globals),
		Revision:   c.revision,
		Generation: c.generation,
	}
	consistent := true
	trying, committing, committedGlobals, aborted := 0, 0, 0, 0
	sealedGlobals := 0
	resolvedUnsealed := 0
	for globalID, global := range c.globals {
		if globalID != global.id || globalID == "" || !validGlobalState(global.state) || global.attempt == 0 {
			consistent = false
		}
		if global.revision == 0 || global.revision > c.revision {
			consistent = false
		}
		if global.sealed && !resolvedState(global) {
			consistent = false
		}
		if global.sealed {
			sealedGlobals++
		}
		if resolvedGlobal(global) {
			resolvedUnsealed++
		}
		switch global.state {
		case TccTrying:
			trying++
			if global.ticket != nil {
				consistent = false
			}
		case TccCommitting:
			committing++
			if global.ticket == nil {
				consistent = false
			}
		case TccCommitted:
			committedGlobals++
			if global.ticket != nil {
				consistent = false
			}
			for _, branch := range global.branches {
				if branch.state != TccBranchCommitted {
					consistent = false
				}
			}
		case TccAborted:
			aborted++
			if global.ticket != nil {
				consistent = false
			}
			for _, branch := range global.branches {
				if branch.state != TccBranchRolledBack {
					consistent = false
				}
			}
		}
		if len(global.branches) > c.cfg.MaxBranches {
			consistent = false
		}
		if ticket := global.ticket; ticket != nil {
			audit.TicketActive++
			if global.state != TccCommitting || ticket.id == 0 || ticket.id > c.ticketSeq ||
				ticket.revision > global.revision || ticket.attempt != global.attempt ||
				ticket.branches != len(global.branches) ||
				ticket.resolved > c.resolvedBranchCountLocked(global) {
				consistent = false
			}
		}
		for branchID, branch := range global.branches {
			if branchID != branch.id || branchID == "" || !validBranchState(branch.state) ||
				branch.revision == 0 || branch.revision > global.revision {
				consistent = false
			}
			audit.Branches++
			switch branch.state {
			case TccBranchTried:
				audit.Tried++
			case TccBranchCommitted:
				audit.Committed++
			case TccBranchRolledBack:
				audit.RolledBack++
			}
		}
	}
	if len(c.globals) > c.cfg.MaxGlobals || audit.Globals != c.stats.Globals ||
		audit.Branches != c.stats.Branches || trying != c.stats.Trying ||
		committing != c.stats.Committing || committedGlobals != c.stats.Committed ||
		aborted != c.stats.Aborted || sealedGlobals != c.stats.Sealed ||
		c.stats.Revision != c.revision || c.stats.Generation != c.generation ||
		len(c.sealQueue) != resolvedUnsealed {
		consistent = false
	}
	if audit.Tried+audit.Committed+audit.RolledBack != audit.Branches {
		consistent = false
	}
	for position, global := range c.sealQueue {
		if global == nil || global.sealPos != position || !resolvedGlobal(global) {
			consistent = false
			break
		}
	}
	audit.Consistent = consistent
	return audit, nil
}

// Snapshot exports the coordinator as opaque bytes.
func (c *TccCoordinator) Snapshot() ([]byte, error) {
	c.mu.Lock()
	snapshot := tccSnapshotData{
		Version:    tccSnapshotVersion,
		Config:     c.cfg,
		Generation: c.generation,
		Revision:   c.revision,
		TicketSeq:  c.ticketSeq,
		Globals:    make(map[string]tccSnapshotGlobal, len(c.globals)),
		Trails:     make(map[string][]tccSnapshotEvent, len(c.trails)),
		Stats:      c.stats,
	}
	for globalID, global := range c.globals {
		storedGlobal := tccSnapshotGlobal{
			ID:       global.id,
			State:    global.state,
			Sealed:   global.sealed,
			Revision: global.revision,
			Attempt:  global.attempt,
			Branches: make(map[string]tccSnapshotBranch, len(global.branches)),
		}
		if global.ticket != nil {
			storedGlobal.Ticket = &tccSnapshotTicket{
				ID:       global.ticket.id,
				Branches: global.ticket.branches,
				Resolved: global.ticket.resolved,
				Revision: global.ticket.revision,
				Attempt:  global.ticket.attempt,
			}
		}
		for branchID, branch := range global.branches {
			storedGlobal.Branches[branchID] = tccSnapshotBranch{
				ID:       branch.id,
				State:    branch.state,
				Revision: branch.revision,
			}
		}
		snapshot.Globals[globalID] = storedGlobal
	}
	for branchID, trail := range c.trails {
		storedTrail := make([]tccSnapshotEvent, len(trail))
		for index, event := range trail {
			storedTrail[index] = tccSnapshotEvent{
				GlobalID: event.global,
				From:     event.from,
				To:       event.to,
				Revision: event.revision,
			}
		}
		snapshot.Trails[branchID] = storedTrail
	}
	c.mu.Unlock()

	payload, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope := tccSnapshotEnvelope{
		Magic:    tccSnapshotMagic,
		Checksum: fmt.Sprintf("%x", sum),
		Payload:  payload,
	}
	return json.Marshal(envelope)
}

// Restore replaces the whole coordinator state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched. A
// snapshot whose revision is older than the live revision is rejected, so a
// restored coordinator never moves its global states backwards.
func (c *TccCoordinator) Restore(data []byte) error {
	var envelope tccSnapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil || envelope.Magic != tccSnapshotMagic || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != fmt.Sprintf("%x", sum) {
		return ErrBadSnapshot
	}
	var snapshot tccSnapshotData
	if err := json.Unmarshal(envelope.Payload, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if err := validateSnapshotData(&snapshot); err != nil {
		return ErrBadSnapshot
	}
	restored, err := buildRestoredCoordinator(&snapshot)
	if err != nil {
		return ErrBadSnapshot
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if snapshot.Revision < c.revision {
		return ErrStaleSnapshot
	}
	c.cfg = restored.cfg
	c.generation = restored.generation
	c.revision = restored.revision
	c.ticketSeq = restored.ticketSeq
	c.globals = restored.globals
	c.trails = restored.trails
	c.stats = restored.stats
	c.sealQueue = restored.sealQueue
	return nil
}

const (
	tccSnapshotVersion = 1
	tccSnapshotMagic   = "tcc-branch-ledger:v1"
)

type tccSnapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type tccSnapshotData struct {
	Version    int                           `json:"version"`
	Config     TccConfig                     `json:"config"`
	Generation uint64                        `json:"generation"`
	Revision   uint64                        `json:"revision"`
	TicketSeq  uint64                        `json:"ticket_seq"`
	Globals    map[string]tccSnapshotGlobal  `json:"globals"`
	Trails     map[string][]tccSnapshotEvent `json:"trails"`
	Stats      TccStats                      `json:"stats"`
}

type tccSnapshotGlobal struct {
	ID       string                       `json:"id"`
	State    string                       `json:"state"`
	Sealed   bool                         `json:"sealed"`
	Revision uint64                       `json:"revision"`
	Attempt  uint64                       `json:"attempt"`
	Branches map[string]tccSnapshotBranch `json:"branches"`
	Ticket   *tccSnapshotTicket           `json:"ticket,omitempty"`
}

type tccSnapshotBranch struct {
	ID       string `json:"id"`
	State    string `json:"state"`
	Revision uint64 `json:"revision"`
}

type tccSnapshotTicket struct {
	ID       uint64 `json:"id"`
	Branches int    `json:"branches"`
	Resolved int    `json:"resolved"`
	Revision uint64 `json:"revision"`
	Attempt  uint64 `json:"attempt"`
}

type tccSnapshotEvent struct {
	GlobalID string `json:"global_id"`
	From     string `json:"from"`
	To       string `json:"to"`
	Revision uint64 `json:"revision"`
}

func validateSnapshotData(snapshot *tccSnapshotData) error {
	if snapshot.Version != tccSnapshotVersion || snapshot.Config.MaxGlobals <= 0 ||
		snapshot.Config.MaxBranches <= 0 || snapshot.Config.SealBudget <= 0 ||
		snapshot.Generation == 0 || len(snapshot.Globals) > snapshot.Config.MaxGlobals ||
		snapshot.Stats.Revision != snapshot.Revision || snapshot.Stats.Generation != snapshot.Generation ||
		snapshot.Stats.Begins < 0 || snapshot.Stats.BranchOps < 0 || snapshot.Stats.Commits < 0 ||
		snapshot.Stats.Rollbacks < 0 || snapshot.Stats.Aborts < 0 || snapshot.Stats.Rejected < 0 {
		return ErrBadSnapshot
	}
	for globalID, global := range snapshot.Globals {
		if globalID == "" || globalID != global.ID || !validGlobalState(global.State) ||
			global.Revision == 0 || global.Revision > snapshot.Revision || global.Attempt == 0 ||
			len(global.Branches) > snapshot.Config.MaxBranches ||
			(global.Sealed && global.State != TccCommitted && global.State != TccAborted) {
			return ErrBadSnapshot
		}
		for branchID, branch := range global.Branches {
			if branchID == "" || branchID != branch.ID || !validBranchState(branch.State) ||
				branch.Revision == 0 || branch.Revision > global.Revision {
				return ErrBadSnapshot
			}
		}
		switch global.State {
		case TccTrying:
			if global.Ticket != nil {
				return ErrBadSnapshot
			}
		case TccCommitting:
			ticket := global.Ticket
			if ticket == nil || ticket.ID == 0 || ticket.ID > snapshot.TicketSeq ||
				ticket.Branches != len(global.Branches) || ticket.Revision > global.Revision ||
				ticket.Attempt != global.Attempt || ticket.Resolved < 0 || ticket.Resolved > ticket.Branches {
				return ErrBadSnapshot
			}
			resolved := 0
			for _, branch := range global.Branches {
				if branch.State != TccBranchTried {
					resolved++
				}
			}
			if ticket.Resolved > resolved {
				return ErrBadSnapshot
			}
		case TccCommitted:
			if global.Ticket != nil {
				return ErrBadSnapshot
			}
			for _, branch := range global.Branches {
				if branch.State != TccBranchCommitted {
					return ErrBadSnapshot
				}
			}
		case TccAborted:
			if global.Ticket != nil {
				return ErrBadSnapshot
			}
			for _, branch := range global.Branches {
				if branch.State != TccBranchRolledBack {
					return ErrBadSnapshot
				}
			}
		}
	}
	for branchID, trail := range snapshot.Trails {
		if branchID == "" {
			return ErrBadSnapshot
		}
		for _, event := range trail {
			if event.GlobalID == "" || event.Revision == 0 || event.Revision > snapshot.Revision ||
				(event.From != "" && !validBranchState(event.From)) || !validBranchState(event.To) {
				return ErrBadSnapshot
			}
		}
	}
	return nil
}

func buildRestoredCoordinator(snapshot *tccSnapshotData) (*TccCoordinator, error) {
	restored := &TccCoordinator{
		cfg:        snapshot.Config,
		generation: snapshot.Generation,
		revision:   snapshot.Revision,
		ticketSeq:  snapshot.TicketSeq,
		globals:    make(map[string]*tccGlobal, len(snapshot.Globals)),
		trails:     make(map[string][]tccEvent, len(snapshot.Trails)),
		stats:      snapshot.Stats,
		sealQueue:  make(tccSealHeap, 0, len(snapshot.Globals)),
	}
	for globalID, storedGlobal := range snapshot.Globals {
		global := &tccGlobal{
			id:       storedGlobal.ID,
			state:    storedGlobal.State,
			sealed:   storedGlobal.Sealed,
			branches: make(map[string]*tccBranch, len(storedGlobal.Branches)),
			revision: storedGlobal.Revision,
			attempt:  storedGlobal.Attempt,
			sealPos:  -1,
		}
		if storedGlobal.Ticket != nil {
			global.ticket = &tccTicket{
				id:       storedGlobal.Ticket.ID,
				branches: storedGlobal.Ticket.Branches,
				resolved: storedGlobal.Ticket.Resolved,
				revision: storedGlobal.Ticket.Revision,
				attempt:  storedGlobal.Ticket.Attempt,
			}
		}
		for branchID, storedBranch := range storedGlobal.Branches {
			global.branches[branchID] = &tccBranch{
				id:       storedBranch.ID,
				state:    storedBranch.State,
				revision: storedBranch.Revision,
			}
		}
		restored.globals[globalID] = global
	}
	for branchID, storedTrail := range snapshot.Trails {
		trail := make([]tccEvent, len(storedTrail))
		for index, storedEvent := range storedTrail {
			trail[index] = tccEvent{
				global:   storedEvent.GlobalID,
				from:     storedEvent.From,
				to:       storedEvent.To,
				revision: storedEvent.Revision,
			}
		}
		restored.trails[branchID] = trail
	}
	restored.refreshCurrentStatsLocked()
	for _, global := range restored.globals {
		if resolvedGlobal(global) {
			global.sealPos = len(restored.sealQueue)
			restored.sealQueue = append(restored.sealQueue, global)
		}
	}
	heap.Init(&restored.sealQueue)
	for position, global := range restored.sealQueue {
		global.sealPos = position
	}
	return restored, nil
}
