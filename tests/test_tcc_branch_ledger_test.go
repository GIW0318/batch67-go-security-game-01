package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-tcc-branch-ledger"
)

func testTccConfig() impl.TccConfig {
	return impl.TccConfig{
		MaxGlobals:  8,
		MaxBranches: 4,
		SealBudget:  2,
	}
}

func newCoordinator(t *testing.T, cfg impl.TccConfig) *impl.TccCoordinator {
	t.Helper()
	coordinator := impl.NewTccCoordinator(cfg)
	if coordinator == nil {
		t.Fatal("NewTccCoordinator returned nil")
	}
	return coordinator
}

func mustBegin(t *testing.T, coordinator *impl.TccCoordinator, globalID string) impl.GlobalState {
	t.Helper()
	state, err := coordinator.Begin(globalID)
	if err != nil {
		t.Fatalf("Begin(%s): %v", globalID, err)
	}
	return state
}

func mustBranch(t *testing.T, coordinator *impl.TccCoordinator, globalID, branchID string) impl.BranchState {
	t.Helper()
	state, err := coordinator.Branch(globalID, branchID)
	if err != nil {
		t.Fatalf("Branch(%s, %s): %v", globalID, branchID, err)
	}
	return state
}

func mustCommitBranch(t *testing.T, coordinator *impl.TccCoordinator, globalID, branchID string) impl.BranchReceipt {
	t.Helper()
	receipt, err := coordinator.CommitBranch(globalID, branchID)
	if err != nil {
		t.Fatalf("CommitBranch(%s, %s): %v", globalID, branchID, err)
	}
	return receipt
}

func mustBeginCommit(t *testing.T, coordinator *impl.TccCoordinator, globalID string) impl.CommitTicket {
	t.Helper()
	ticket, err := coordinator.BeginCommit(globalID)
	if err != nil {
		t.Fatalf("BeginCommit(%s): %v", globalID, err)
	}
	return ticket
}

func mustCommit(t *testing.T, coordinator *impl.TccCoordinator, globalID string) impl.CommitReceipt {
	t.Helper()
	receipt, err := coordinator.Commit(globalID)
	if err != nil {
		t.Fatalf("Commit(%s): %v", globalID, err)
	}
	return receipt
}

func mustAbort(t *testing.T, coordinator *impl.TccCoordinator, globalID string) impl.AbortReport {
	t.Helper()
	report, err := coordinator.Abort(globalID)
	if err != nil {
		t.Fatalf("Abort(%s): %v", globalID, err)
	}
	return report
}

func mustSeal(t *testing.T, coordinator *impl.TccCoordinator) impl.SealReport {
	t.Helper()
	report, err := coordinator.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	return report
}

func TestNewCoordinatorStartsEmpty(t *testing.T) {
	cfg := testTccConfig()
	coordinator := newCoordinator(t, cfg)
	if got := coordinator.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := coordinator.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh coordinator", got)
	}
	if got := coordinator.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh coordinator", got)
	}
	if got := coordinator.GlobalCount(); got != 0 {
		t.Fatalf("GlobalCount() = %d, want 0", got)
	}
	if got := coordinator.BranchCount(); got != 0 {
		t.Fatalf("BranchCount() = %d, want 0", got)
	}
	if got := coordinator.SealedCount(); got != 0 {
		t.Fatalf("SealedCount() = %d, want 0", got)
	}
	if got := coordinator.States(); len(got) != 0 {
		t.Fatalf("States() = %+v, want none", got)
	}
	if _, ok := coordinator.State("g1"); ok {
		t.Fatal("State reported a global transaction that was never opened")
	}
	if got := coordinator.BranchView(); len(got) != 0 {
		t.Fatalf("BranchView() = %+v, want none", got)
	}
	if got := coordinator.Branches("g1"); len(got) != 0 {
		t.Fatalf("Branches(g1) = %+v, want none", got)
	}
	if _, ok := coordinator.BranchState("g1", "b1"); ok {
		t.Fatal("BranchState reported a branch that was never registered")
	}
	if got := coordinator.BranchThrough("b1"); len(got) != 0 {
		t.Fatalf("BranchThrough(b1) = %+v, want none", got)
	}
	stats := coordinator.Stats()
	if stats.Globals != 0 || stats.Branches != 0 || stats.Begins != 0 || stats.Commits != 0 || stats.Revision != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty coordinator", stats)
	}
	audit, err := coordinator.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Globals != 0 || audit.Branches != 0 || audit.TicketActive != 0 {
		t.Fatalf("Audit() = %+v, want a consistent empty coordinator", audit)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testTccConfig()
	coordinator := newCoordinator(t, cfg)
	wider := impl.TccConfig{MaxGlobals: 16, MaxBranches: 8, SealBudget: 4}
	if err := coordinator.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := coordinator.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := coordinator.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := coordinator.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want the revision untouched by Configure", got)
	}
	state := mustBegin(t, coordinator, "g1")
	if state.GlobalID != "g1" || state.State != impl.TccTrying || state.Branches != 0 || state.Revision != 1 || state.Generation != 2 {
		t.Fatalf("Begin = %+v, want a trying global at revision 1", state)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testTccConfig()
	coordinator := newCoordinator(t, cfg)
	cases := []struct {
		name string
		cfg  impl.TccConfig
	}{
		{"zero globals", impl.TccConfig{MaxGlobals: 0, MaxBranches: 4, SealBudget: 2}},
		{"zero branches", impl.TccConfig{MaxGlobals: 8, MaxBranches: 0, SealBudget: 2}},
		{"zero seal budget", impl.TccConfig{MaxGlobals: 8, MaxBranches: 4, SealBudget: 0}},
		{"negative seal budget", impl.TccConfig{MaxGlobals: 8, MaxBranches: 4, SealBudget: -1}},
	}
	for _, testCase := range cases {
		if err := coordinator.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	mustBegin(t, coordinator, "g1")
	mustBranch(t, coordinator, "g1", "b1")
	mustBranch(t, coordinator, "g1", "b2")
	if err := coordinator.Configure(impl.TccConfig{MaxGlobals: 8, MaxBranches: 1, SealBudget: 2}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the branch table = %v, want ErrInvalidArgument", err)
	}
	mustBegin(t, coordinator, "g2")
	if err := coordinator.Configure(impl.TccConfig{MaxGlobals: 1, MaxBranches: 4, SealBudget: 2}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the global records = %v, want ErrInvalidArgument", err)
	}
	if got := coordinator.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := coordinator.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := impl.TccConfig{MaxGlobals: 9, MaxBranches: 5, SealBudget: 3}
	if err := coordinator.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := coordinator.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestBeginAndBranch(t *testing.T) {
	coordinator := newCoordinator(t, testTccConfig())
	state := mustBegin(t, coordinator, "g1")
	if state.GlobalID != "g1" || state.State != impl.TccTrying || state.Branches != 0 || state.Revision != 1 {
		t.Fatalf("Begin = %+v, want a trying global at revision 1", state)
	}
	first := mustBranch(t, coordinator, "g1", "b1")
	if first.GlobalID != "g1" || first.BranchID != "b1" || first.State != impl.TccBranchTried || first.Revision != 2 {
		t.Fatalf("Branch(b1) = %+v, want a tried branch at revision 2", first)
	}
	second := mustBranch(t, coordinator, "g1", "b2")
	if second.State != impl.TccBranchTried || second.Revision != 3 {
		t.Fatalf("Branch(b2) = %+v, want a tried branch at revision 3", second)
	}
	stored, ok := coordinator.State("g1")
	if !ok || stored.State != impl.TccTrying || stored.Branches != 2 || stored.Committed != 0 || stored.RolledBack != 0 || stored.Revision != 3 {
		t.Fatalf("State(g1) = %+v/%v, want two tried branches", stored, ok)
	}
	branches := coordinator.Branches("g1")
	if len(branches) != 2 || branches[0].BranchID != "b1" || branches[1].BranchID != "b2" {
		t.Fatalf("Branches(g1) = %+v, want b1 then b2", branches)
	}
	if got := coordinator.BranchView(); len(got) != 2 {
		t.Fatalf("BranchView() = %+v, want two branches", got)
	}
	trail := coordinator.BranchThrough("b1")
	if len(trail) != 1 || trail[0].From != "" || trail[0].To != impl.TccBranchTried || trail[0].Revision != 2 {
		t.Fatalf("BranchThrough(b1) = %+v, want the registration event", trail)
	}
	stats := coordinator.Stats()
	if stats.Globals != 1 || stats.Branches != 2 || stats.Trying != 1 || stats.Begins != 1 || stats.BranchOps != 2 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want one global with two branches", stats)
	}
}

func TestCommitBranch(t *testing.T) {
	coordinator := newCoordinator(t, testTccConfig())
	mustBegin(t, coordinator, "g1")
	mustBranch(t, coordinator, "g1", "b1")
	mustBranch(t, coordinator, "g1", "b2")
	receipt := mustCommitBranch(t, coordinator, "g1", "b1")
	if receipt.GlobalID != "g1" || receipt.BranchID != "b1" || receipt.State != impl.TccBranchCommitted || receipt.Revision != 4 {
		t.Fatalf("CommitBranch = %+v, want b1 committed at revision 4", receipt)
	}
	state, ok := coordinator.State("g1")
	if !ok || state.State != impl.TccTrying || state.Branches != 2 || state.Committed != 1 || state.RolledBack != 0 {
		t.Fatalf("State(g1) = %+v/%v, want one committed branch", state, ok)
	}
	branch, ok := coordinator.BranchState("g1", "b1")
	if !ok || branch.State != impl.TccBranchCommitted {
		t.Fatalf("BranchState(g1, b1) = %+v/%v, want committed", branch, ok)
	}
	other, ok := coordinator.BranchState("g1", "b2")
	if !ok || other.State != impl.TccBranchTried {
		t.Fatalf("BranchState(g1, b2) = %+v/%v, want tried", other, ok)
	}
	trail := coordinator.BranchThrough("b1")
	if len(trail) != 2 || trail[1].From != impl.TccBranchTried || trail[1].To != impl.TccBranchCommitted || trail[1].Revision != 4 {
		t.Fatalf("BranchThrough(b1) = %+v, want the commit transition", trail)
	}
}

func TestBeginCommitAndCommit(t *testing.T) {
	coordinator := newCoordinator(t, testTccConfig())
	mustBegin(t, coordinator, "g1")
	mustBranch(t, coordinator, "g1", "b1")
	mustBranch(t, coordinator, "g1", "b2")
	mustCommitBranch(t, coordinator, "g1", "b2")
	ticket := mustBeginCommit(t, coordinator, "g1")
	if ticket.GlobalID != "g1" || ticket.Ticket != 1 || ticket.Branches != 2 || ticket.Resolved != 1 || ticket.Revision != 5 {
		t.Fatalf("BeginCommit = %+v, want one of two branches resolved at revision 5", ticket)
	}
	state, ok := coordinator.State("g1")
	if !ok || state.State != impl.TccCommitting || state.Committed != 1 {
		t.Fatalf("State(g1) = %+v/%v, want a committing global", state, ok)
	}
	receipt := mustCommit(t, coordinator, "g1")
	if receipt.GlobalID != "g1" || receipt.Ticket != 1 || receipt.Branches != 2 || receipt.Committed != 2 || receipt.RolledBack != 0 || receipt.Revision != 6 {
		t.Fatalf("Commit = %+v, want both branches committed at revision 6", receipt)
	}
	state, ok = coordinator.State("g1")
	if !ok || state.State != impl.TccCommitted || state.Committed != 2 || state.RolledBack != 0 {
		t.Fatalf("State(g1) after the commit = %+v/%v, want both branches committed", state, ok)
	}
	if branch, ok := coordinator.BranchState("g1", "b1"); !ok || branch.State != impl.TccBranchCommitted {
		t.Fatalf("BranchState(g1, b1) = %+v/%v, want committed", branch, ok)
	}
	if got := coordinator.BranchThrough("b2"); len(got) != 2 {
		t.Fatalf("BranchThrough(b2) = %+v, want two transitions", got)
	}
	stats := coordinator.Stats()
	if stats.Commits != 1 || stats.Committed != 1 || stats.Trying != 0 || stats.Committing != 0 {
		t.Fatalf("Stats() = %+v, want one committed global", stats)
	}
}

func TestRollbackAndAbort(t *testing.T) {
	coordinator := newCoordinator(t, testTccConfig())
	mustBegin(t, coordinator, "g1")
	mustBranch(t, coordinator, "g1", "b1")
	mustBranch(t, coordinator, "g1", "b2")
	if err := coordinator.Rollback("g1", "b1"); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	state, ok := coordinator.State("g1")
	if !ok || state.State != impl.TccTrying || state.RolledBack != 1 || state.Revision != 4 {
		t.Fatalf("State(g1) after the rollback = %+v/%v, want one rolled back branch", state, ok)
	}
	report := mustAbort(t, coordinator, "g1")
	if report.GlobalID != "g1" || report.RolledBack != 1 || report.Revision != 5 {
		t.Fatalf("Abort = %+v, want the remaining tried branch rolled back", report)
	}
	state, ok = coordinator.State("g1")
	if !ok || state.State != impl.TccAborted || state.RolledBack != 2 || state.Committed != 0 {
		t.Fatalf("State(g1) after the abort = %+v/%v, want an aborted global", state, ok)
	}
	if _, err := coordinator.Commit("g1"); !errors.Is(err, impl.ErrPhaseOrder) {
		t.Fatalf("Commit on an aborted global = %v, want ErrPhaseOrder", err)
	}
	reopened := mustBegin(t, coordinator, "g1")
	if reopened.State != impl.TccTrying || reopened.Branches != 0 || reopened.Revision != 6 {
		t.Fatalf("Begin after the abort = %+v, want a fresh attempt at revision 6", reopened)
	}
	mustBranch(t, coordinator, "g1", "b3")
	trail := coordinator.BranchThrough("b1")
	if len(trail) != 2 || trail[1].To != impl.TccBranchRolledBack {
		t.Fatalf("BranchThrough(b1) = %+v, want the rollback transition preserved", trail)
	}
}

func TestBeginRejectsInvalidTransactions(t *testing.T) {
	cfg := testTccConfig()
	cfg.MaxGlobals = 2
	cfg.MaxBranches = 2
	coordinator := newCoordinator(t, cfg)
	if _, err := coordinator.Begin(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Begin with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	mustBegin(t, coordinator, "g1")
	if _, err := coordinator.Begin("g1"); !errors.Is(err, impl.ErrGlobalExists) {
		t.Fatalf("duplicate Begin = %v, want ErrGlobalExists", err)
	}
	mustBranch(t, coordinator, "g1", "b1")
	mustBranch(t, coordinator, "g1", "b2")
	if _, err := coordinator.Branch("g1", "b3"); !errors.Is(err, impl.ErrBranchLimit) {
		t.Fatalf("Branch beyond the branch ceiling = %v, want ErrBranchLimit", err)
	}
	if _, err := coordinator.Branch("g2", "b1"); !errors.Is(err, impl.ErrGlobalMissing) {
		t.Fatalf("Branch on an unknown global = %v, want ErrGlobalMissing", err)
	}
	mustBegin(t, coordinator, "g2")
	if _, err := coordinator.Begin("g3"); !errors.Is(err, impl.ErrGlobalLimit) {
		t.Fatalf("Begin beyond the global ceiling = %v, want ErrGlobalLimit", err)
	}
	stats := coordinator.Stats()
	if stats.Rejected != 5 || stats.Globals != 2 || stats.Branches != 2 {
		t.Fatalf("Stats() = %+v, want five rejections and two globals", stats)
	}
}

func TestCommitRejectsWrongPhase(t *testing.T) {
	coordinator := newCoordinator(t, testTccConfig())
	mustBegin(t, coordinator, "g1")
	mustBranch(t, coordinator, "g1", "b1")
	if _, err := coordinator.Commit("g1"); !errors.Is(err, impl.ErrPhaseOrder) {
		t.Fatalf("Commit without a commit check = %v, want ErrPhaseOrder", err)
	}
	mustCommitBranch(t, coordinator, "g1", "b1")
	if _, err := coordinator.CommitBranch("g1", "b1"); !errors.Is(err, impl.ErrBranchState) {
		t.Fatalf("repeated CommitBranch = %v, want ErrBranchState", err)
	}
	if err := coordinator.Rollback("g1", "b1"); !errors.Is(err, impl.ErrBranchState) {
		t.Fatalf("Rollback of a committed branch = %v, want ErrBranchState", err)
	}
	mustBeginCommit(t, coordinator, "g1")
	mustCommit(t, coordinator, "g1")
	if _, err := coordinator.Commit("g1"); !errors.Is(err, impl.ErrPhaseOrder) {
		t.Fatalf("Commit after a completed commit = %v, want ErrPhaseOrder", err)
	}
	if err := coordinator.Rollback("g1", "b1"); !errors.Is(err, impl.ErrGlobalState) {
		t.Fatalf("Rollback on a committed global = %v, want ErrGlobalState", err)
	}
	stats := coordinator.Stats()
	if stats.Rejected != 5 || stats.Commits != 1 {
		t.Fatalf("Stats() = %+v, want five rejections and one commit", stats)
	}
}

func TestBeginCommitRejectsEmptyAndRolledBack(t *testing.T) {
	coordinator := newCoordinator(t, testTccConfig())
	mustBegin(t, coordinator, "g1")
	if _, err := coordinator.BeginCommit("g1"); !errors.Is(err, impl.ErrBranchState) {
		t.Fatalf("BeginCommit without branches = %v, want ErrBranchState", err)
	}
	mustBranch(t, coordinator, "g1", "b1")
	if err := coordinator.Rollback("g1", "b1"); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if _, err := coordinator.BeginCommit("g1"); !errors.Is(err, impl.ErrBranchState) {
		t.Fatalf("BeginCommit with no usable branch = %v, want ErrBranchState", err)
	}
	mustBranch(t, coordinator, "g1", "b2")
	mustBeginCommit(t, coordinator, "g1")
	if _, err := coordinator.BeginCommit("g1"); !errors.Is(err, impl.ErrPhaseOrder) {
		t.Fatalf("repeated BeginCommit = %v, want ErrPhaseOrder", err)
	}
	stats := coordinator.Stats()
	if stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want three rejections", stats)
	}
}

func TestGlobalAndBranchLimits(t *testing.T) {
	cfg := testTccConfig()
	cfg.MaxGlobals = 2
	cfg.MaxBranches = 2
	coordinator := newCoordinator(t, cfg)
	mustBegin(t, coordinator, "g1")
	mustBegin(t, coordinator, "g2")
	if _, err := coordinator.Begin("g3"); !errors.Is(err, impl.ErrGlobalLimit) {
		t.Fatalf("Begin beyond the global ceiling = %v, want ErrGlobalLimit", err)
	}
	mustBranch(t, coordinator, "g1", "b1")
	mustBranch(t, coordinator, "g1", "b2")
	if _, err := coordinator.Branch("g1", "b3"); !errors.Is(err, impl.ErrBranchLimit) {
		t.Fatalf("Branch beyond the branch ceiling = %v, want ErrBranchLimit", err)
	}
	mustAbort(t, coordinator, "g1")
	reopened := mustBegin(t, coordinator, "g1")
	if reopened.State != impl.TccTrying || reopened.Branches != 0 {
		t.Fatalf("Begin after the abort = %+v, want a fresh attempt", reopened)
	}
	if got := coordinator.GlobalCount(); got != 2 {
		t.Fatalf("GlobalCount() = %d, want the same two records", got)
	}
	if got := coordinator.BranchCount(); got != 0 {
		t.Fatalf("BranchCount() = %d, want the reopened attempt to start empty", got)
	}
	stats := coordinator.Stats()
	if stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want two rejections", stats)
	}
}

func TestSealStaysWithinBudget(t *testing.T) {
	coordinator := newCoordinator(t, testTccConfig())
	for i := 1; i <= 4; i++ {
		globalID := fmt.Sprintf("g%d", i)
		branchID := fmt.Sprintf("b%d", i)
		mustBegin(t, coordinator, globalID)
		mustBranch(t, coordinator, globalID, branchID)
		mustBeginCommit(t, coordinator, globalID)
		mustCommit(t, coordinator, globalID)
	}
	if got := coordinator.Revision(); got != 16 {
		t.Fatalf("Revision() = %d, want 16 after four commits", got)
	}
	first := mustSeal(t, coordinator)
	if first.Sealed != 2 || first.Remaining != 2 || first.Branches != 2 || first.Revision != 18 {
		t.Fatalf("first Seal = %+v, want two of four resolved globals sealed", first)
	}
	second := mustSeal(t, coordinator)
	if second.Sealed != 2 || second.Remaining != 0 || second.Branches != 2 || second.Revision != 20 {
		t.Fatalf("second Seal = %+v, want the remaining resolved globals sealed", second)
	}
	empty := mustSeal(t, coordinator)
	if empty.Sealed != 0 || empty.Remaining != 0 || empty.Revision != 20 {
		t.Fatalf("empty Seal = %+v, want no change", empty)
	}
	if got := coordinator.SealedCount(); got != 4 {
		t.Fatalf("SealedCount() = %d, want 4", got)
	}
	if _, err := coordinator.Begin("g1"); !errors.Is(err, impl.ErrSealed) {
		t.Fatalf("Begin on a sealed global = %v, want ErrSealed", err)
	}
	if _, err := coordinator.Branch("g1", "bx"); !errors.Is(err, impl.ErrSealed) {
		t.Fatalf("Branch on a sealed global = %v, want ErrSealed", err)
	}
	if err := coordinator.Rollback("g1", "b1"); !errors.Is(err, impl.ErrSealed) {
		t.Fatalf("Rollback on a sealed global = %v, want ErrSealed", err)
	}
	if _, err := coordinator.Commit("g1"); !errors.Is(err, impl.ErrSealed) {
		t.Fatalf("Commit on a sealed global = %v, want ErrSealed", err)
	}
	if got := coordinator.GlobalCount(); got != 4 {
		t.Fatalf("GlobalCount() = %d, want the sealed records retained", got)
	}
}

func TestSnapshotRoundTripKeepsLedger(t *testing.T) {
	cfg := testTccConfig()
	coordinator := newCoordinator(t, cfg)
	mustBegin(t, coordinator, "g1")
	mustBranch(t, coordinator, "g1", "b1")
	mustBranch(t, coordinator, "g1", "b2")
	mustBeginCommit(t, coordinator, "g1")
	mustCommit(t, coordinator, "g1")
	mustBegin(t, coordinator, "g2")
	mustBranch(t, coordinator, "g2", "b3")
	mustCommitBranch(t, coordinator, "g2", "b3")
	revision := coordinator.Revision()
	data, err := coordinator.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewTccCoordinator(impl.TccConfig{MaxGlobals: 1, MaxBranches: 1, SealBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != coordinator.Generation() {
		t.Fatalf("Generation() after restore = %d, want %d", got, coordinator.Generation())
	}
	if got := fresh.Revision(); got != revision {
		t.Fatalf("Revision() after restore = %d, want %d", got, revision)
	}
	if got := fresh.GlobalCount(); got != 2 {
		t.Fatalf("GlobalCount() after restore = %d, want 2", got)
	}
	committed, ok := fresh.State("g1")
	if !ok || committed.State != impl.TccCommitted || committed.Branches != 2 || committed.Committed != 2 {
		t.Fatalf("State(g1) after restore = %+v/%v, want a committed global", committed, ok)
	}
	open, ok := fresh.State("g2")
	if !ok || open.State != impl.TccTrying || open.Branches != 1 || open.Committed != 1 {
		t.Fatalf("State(g2) after restore = %+v/%v, want a trying global", open, ok)
	}
	if got := fresh.BranchThrough("b1"); len(got) != 2 {
		t.Fatalf("BranchThrough(b1) after restore = %+v, want two transitions", got)
	}
	audit, err := fresh.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Globals != 2 || audit.Branches != 3 {
		t.Fatalf("Audit() after restore = %+v, want a consistent ledger", audit)
	}
	mustBegin(t, fresh, "g3")
	mustBranch(t, fresh, "g3", "b4")
	mustBeginCommit(t, fresh, "g3")
	mustCommit(t, fresh, "g3")
	sealed := mustSeal(t, fresh)
	if sealed.Sealed != 2 || sealed.Remaining != 0 {
		t.Fatalf("Seal after restore = %+v, want the two resolved globals sealed", sealed)
	}
	if got := fresh.SealedCount(); got != 2 {
		t.Fatalf("SealedCount() = %d, want 2", got)
	}
}

func TestRestoreRejectsBadPayload(t *testing.T) {
	coordinator := newCoordinator(t, testTccConfig())
	mustBegin(t, coordinator, "g1")
	mustBranch(t, coordinator, "g1", "b1")
	good, err := coordinator.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-ledger-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := coordinator.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		state, ok := coordinator.State("g1")
		if !ok || state.State != impl.TccTrying || state.Branches != 1 {
			t.Fatalf("State(g1) after rejected payload %d = %+v/%v, want the live attempt", i, state, ok)
		}
		if got := coordinator.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", i, got)
		}
	}
	next := mustBranch(t, coordinator, "g1", "b2")
	if next.State != impl.TccBranchTried || next.Revision != 3 {
		t.Fatalf("Branch after rejected payloads = %+v, want revision 3", next)
	}
}

func TestParallelBranchesSeparateGlobals(t *testing.T) {
	cfg := testTccConfig()
	cfg.MaxGlobals = 8
	cfg.MaxBranches = 2
	coordinator := newCoordinator(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			globalID := fmt.Sprintf("g-%d", index)
			branchID := fmt.Sprintf("b-%d", index)
			if _, err := coordinator.Begin(globalID); err != nil {
				failures <- fmt.Errorf("Begin(%s): %w", globalID, err)
				return
			}
			if _, err := coordinator.Branch(globalID, branchID); err != nil {
				failures <- fmt.Errorf("Branch(%s, %s): %w", globalID, branchID, err)
				return
			}
			if _, err := coordinator.CommitBranch(globalID, branchID); err != nil {
				failures <- fmt.Errorf("CommitBranch(%s, %s): %w", globalID, branchID, err)
				return
			}
			if _, err := coordinator.BeginCommit(globalID); err != nil {
				failures <- fmt.Errorf("BeginCommit(%s): %w", globalID, err)
				return
			}
			if _, err := coordinator.Commit(globalID); err != nil {
				failures <- fmt.Errorf("Commit(%s): %w", globalID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel global: %v", err)
	}
	if got := coordinator.GlobalCount(); got != workers {
		t.Fatalf("GlobalCount() = %d, want %d", got, workers)
	}
	if got := coordinator.BranchCount(); got != workers {
		t.Fatalf("BranchCount() = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		globalID := fmt.Sprintf("g-%d", i)
		state, ok := coordinator.State(globalID)
		if !ok || state.State != impl.TccCommitted || state.Committed != 1 {
			t.Fatalf("State(%s) = %+v/%v, want a committed global", globalID, state, ok)
		}
	}
	if got := coordinator.Revision(); got != workers*5 {
		t.Fatalf("Revision() = %d, want %d after five accepted steps per global", got, workers*5)
	}
	stats := coordinator.Stats()
	if stats.Commits != workers || stats.Begins != workers || stats.BranchOps != workers*2 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want %d committed globals and no rejections", stats, workers)
	}
}
