package task

import (
	"errors"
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
	global   string
	state    string
	revision uint64
}

// tccTicket is the result of one commit check.
type tccTicket struct {
	id       uint64
	branches int
	resolved int
	revision uint64
}

// tccGlobal is one global transaction record.
type tccGlobal struct {
	id       string
	state    string
	sealed   bool
	branches map[string]*tccBranch
	ticket   *tccTicket
	revision uint64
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
	trails     map[string][]BranchEvent
	stats      TccStats
}

// NewTccCoordinator builds an empty coordinator at generation 1 and revision
// 0. No global transaction is open and no branch is registered.
func NewTccCoordinator(cfg TccConfig) *TccCoordinator {
	return &TccCoordinator{
		cfg:        cfg,
		generation: 1,
		globals:    make(map[string]*tccGlobal),
		trails:     make(map[string][]BranchEvent),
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
	return c.branchCountLocked()
}

// SealedCount reports how many global records are sealed.
func (c *TccCoordinator) SealedCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	sealed := 0
	for _, global := range c.globals {
		if global.sealed {
			sealed++
		}
	}
	return sealed
}

// Stats returns the counters of the coordinator.
func (c *TccCoordinator) Stats() TccStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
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
	copy(events, trail)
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

// Configure replaces the bounds without touching global transactions, branches
// or their states. Every bound must be positive, MaxGlobals must not be
// smaller than the retained global records and MaxBranches must not be smaller
// than the largest branch table. A successful configuration advances the
// generation only.
func (c *TccCoordinator) Configure(cfg TccConfig) error {
	return ErrNotImplemented
}

// Begin opens one global transaction. The identifier must not be empty, a
// global transaction that is still open rejects a second Begin and a new
// record must stay within MaxGlobals. Re-opening a resolved global identifier
// starts a fresh attempt and clears its current branch table.
func (c *TccCoordinator) Begin(globalID string) (GlobalState, error) {
	return GlobalState{}, ErrNotImplemented
}

// Branch registers one branch of one global transaction. Both identifiers must
// not be empty, the global transaction must be trying, the branch must not be
// registered already and the branch table must stay within MaxBranches. A
// registered branch starts in the tried state.
func (c *TccCoordinator) Branch(globalID, branchID string) (BranchState, error) {
	return BranchState{}, ErrNotImplemented
}

// CommitBranch commits one tried branch of a trying global transaction. The
// branch must exist and must still be tried.
func (c *TccCoordinator) CommitBranch(globalID, branchID string) (BranchReceipt, error) {
	return BranchReceipt{}, ErrNotImplemented
}

// BeginCommit runs the first phase of the global commit. The global
// transaction must be trying, must hold at least one branch and every branch
// must be tried or already committed. A global transaction that is not trying
// is reported as a phase order error. It records the branch table and the
// revision the check was made at and returns a ticket.
func (c *TccCoordinator) BeginCommit(globalID string) (CommitTicket, error) {
	return CommitTicket{}, ErrNotImplemented
}

// Commit runs the second phase of the global commit. The global transaction
// must be committing; any other state is reported as a phase order error. The
// branch table and the revision must still match the recorded check; a branch
// that rolled back after the check makes the commit abort and be reported as a
// recheck failure. An accepted commit commits every remaining tried branch.
func (c *TccCoordinator) Commit(globalID string) (CommitReceipt, error) {
	return CommitReceipt{}, ErrNotImplemented
}

// Rollback rolls back one tried branch. The global transaction must be trying
// or committing and the branch must still be tried.
func (c *TccCoordinator) Rollback(globalID, branchID string) error {
	return ErrNotImplemented
}

// Abort aborts one trying or committing global transaction and rolls back
// every remaining tried branch.
func (c *TccCoordinator) Abort(globalID string) (AbortReport, error) {
	return AbortReport{}, ErrNotImplemented
}

// Seal seals at most SealBudget resolved global transactions in ascending
// identifier order. A sealed global transaction rejects every further
// mutation. A pass that seals nothing leaves the revision unchanged.
func (c *TccCoordinator) Seal() (SealReport, error) {
	return SealReport{}, ErrNotImplemented
}

// Audit reconciles the branch ledger with the global states: every branch
// belongs to its global, a committed global holds only committed branches, an
// aborted global holds only rolled back branches and a commit ticket is active
// exactly while a global is committing.
func (c *TccCoordinator) Audit() (TccAudit, error) {
	return TccAudit{}, ErrNotImplemented
}

// Snapshot exports the coordinator as opaque bytes.
func (c *TccCoordinator) Snapshot() ([]byte, error) {
	return nil, ErrNotImplemented
}

// Restore replaces the whole coordinator state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched. A
// snapshot whose revision is older than the live revision is rejected, so a
// restored coordinator never moves its global states backwards.
func (c *TccCoordinator) Restore(data []byte) error {
	return ErrNotImplemented
}
