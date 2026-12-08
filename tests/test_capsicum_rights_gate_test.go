package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-sys-03"
)

func defaultGate() *impl.CapsicumRightsGate {
	return impl.NewCapsicumRightsGate(impl.ModeConfig{MaxDescriptors: 16, MaxChainDepth: 4, MaxViolations: 8})
}

func TestRegisterDescriptorValidatesAndRejectsDuplicates(t *testing.T) {
	g := defaultGate()
	if err := g.RegisterDescriptor(0, impl.RightRead); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero fd error = %v, want ErrInvalidRequest", err)
	}
	if err := g.RegisterDescriptor(3, 0); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty rights error = %v, want ErrInvalidRequest", err)
	}
	if err := g.RegisterDescriptor(3, impl.Rights(1<<20)); !errors.Is(err, impl.ErrRightsInvalid) {
		t.Fatalf("unknown rights error = %v, want ErrRightsInvalid", err)
	}
	if err := g.RegisterDescriptor(3, impl.RightRead|impl.RightWrite); err != nil {
		t.Fatalf("RegisterDescriptor failed: %v", err)
	}
	if err := g.RegisterDescriptor(3, impl.RightRead); !errors.Is(err, impl.ErrDescriptorExists) {
		t.Fatalf("duplicate descriptor error = %v, want ErrDescriptorExists", err)
	}
	record, ok := g.Descriptor(3)
	if !ok || record.FD != 3 || record.Rights != impl.RightRead|impl.RightWrite || record.ChainDepth != 0 {
		t.Fatalf("Descriptor(3) = %+v/%v, want a root descriptor with both rights", record, ok)
	}
	if _, ok := g.Descriptor(9); ok {
		t.Fatal("unknown descriptor reported as held")
	}
}

func TestDescriptorBudgetFailsClosed(t *testing.T) {
	g := impl.NewCapsicumRightsGate(impl.ModeConfig{MaxDescriptors: 2, MaxChainDepth: 4, MaxViolations: 8})
	if err := g.RegisterDescriptor(3, impl.RightRead); err != nil {
		t.Fatalf("RegisterDescriptor(3) failed: %v", err)
	}
	if err := g.RegisterDescriptor(4, impl.RightRead); err != nil {
		t.Fatalf("RegisterDescriptor(4) failed: %v", err)
	}
	if err := g.RegisterDescriptor(5, impl.RightRead); !errors.Is(err, impl.ErrDescriptorBudget) {
		t.Fatalf("third descriptor error = %v, want ErrDescriptorBudget", err)
	}
	if stats := g.Stats(); stats.Descriptors != 2 {
		t.Fatalf("stats = %+v, want two descriptors", stats)
	}
}

func TestEnterIsIrreversibleAndBlocksRegistration(t *testing.T) {
	g := defaultGate()
	if err := g.RegisterDescriptor(3, impl.RightRead|impl.RightWrite); err != nil {
		t.Fatalf("RegisterDescriptor failed: %v", err)
	}
	if err := g.Enter(); err != nil {
		t.Fatalf("Enter failed: %v", err)
	}
	if !g.Entered() || g.Generation() != 1 {
		t.Fatalf("entered = %v generation = %d, want entered at generation 1", g.Entered(), g.Generation())
	}
	if err := g.Enter(); !errors.Is(err, impl.ErrAlreadyEntered) {
		t.Fatalf("second Enter error = %v, want ErrAlreadyEntered", err)
	}
	if err := g.RegisterDescriptor(4, impl.RightRead); !errors.Is(err, impl.ErrCapabilityMode) {
		t.Fatalf("registration after enter error = %v, want ErrCapabilityMode", err)
	}
	if rights, ok := g.RightsOf(3); !ok || rights != impl.RightRead|impl.RightWrite {
		t.Fatalf("RightsOf(3) = %v/%v, want the held rights", rights, ok)
	}
	if stats := g.Stats(); stats.Violations != 1 || stats.Entered != true {
		t.Fatalf("stats = %+v, want one violation and entered mode", stats)
	}
}

func TestRequestGlobalFailsOnlyAfterEnter(t *testing.T) {
	g := defaultGate()
	if err := g.RequestGlobal(""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty global name error = %v, want ErrInvalidRequest", err)
	}
	if err := g.RequestGlobal("/etc/passwd"); err != nil {
		t.Fatalf("global lookup before enter failed: %v", err)
	}
	if err := g.RegisterDescriptor(3, impl.RightRead); err != nil {
		t.Fatalf("RegisterDescriptor failed: %v", err)
	}
	if err := g.Enter(); err != nil {
		t.Fatalf("Enter failed: %v", err)
	}
	if err := g.RequestGlobal("/etc/passwd"); !errors.Is(err, impl.ErrGlobalNamespaceBlocked) {
		t.Fatalf("global lookup after enter error = %v, want ErrGlobalNamespaceBlocked", err)
	}
	if stats := g.Stats(); stats.GlobalBlocked != 1 {
		t.Fatalf("stats = %+v, want one blocked global lookup", stats)
	}
}

func TestLimitDescriptorReducesRights(t *testing.T) {
	g := defaultGate()
	if err := g.RegisterDescriptor(3, impl.RightAll); err != nil {
		t.Fatalf("RegisterDescriptor failed: %v", err)
	}
	if err := g.LimitDescriptor(3, impl.RightRead|impl.RightWrite); err != nil {
		t.Fatalf("LimitDescriptor failed: %v", err)
	}
	if rights, ok := g.RightsOf(3); !ok || rights != impl.RightRead|impl.RightWrite {
		t.Fatalf("RightsOf(3) = %v/%v, want read and write", rights, ok)
	}
	if err := g.LimitDescriptor(3, impl.RightRead|impl.RightWrite); err != nil {
		t.Fatalf("idempotent LimitDescriptor failed: %v", err)
	}
	if err := g.LimitDescriptor(3, impl.RightRead); err != nil {
		t.Fatalf("second reduction failed: %v", err)
	}
	if rights, _ := g.RightsOf(3); rights != impl.RightRead {
		t.Fatalf("RightsOf(3) = %v, want read only", rights)
	}
	if err := g.LimitDescriptor(9, impl.RightRead); !errors.Is(err, impl.ErrDescriptorNotFound) {
		t.Fatalf("unknown descriptor error = %v, want ErrDescriptorNotFound", err)
	}
	if err := g.LimitDescriptor(3, 0); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty rights error = %v, want ErrInvalidRequest", err)
	}
	if stats := g.Stats(); stats.RightsReduced != 2 || stats.Violations != 0 {
		t.Fatalf("stats = %+v, want two actual reductions and no violation", stats)
	}
}

func TestLimitDescriptorRejectsExpansion(t *testing.T) {
	g := defaultGate()
	if err := g.RegisterDescriptor(7, impl.RightRead); err != nil {
		t.Fatalf("RegisterDescriptor failed: %v", err)
	}
	if err := g.LimitDescriptor(7, impl.RightRead|impl.RightWrite); !errors.Is(err, impl.ErrRightsExpansion) {
		t.Fatalf("expansion error = %v, want ErrRightsExpansion", err)
	}
	if rights, _ := g.RightsOf(7); rights != impl.RightRead {
		t.Fatalf("RightsOf(7) = %v, want the original read right", rights)
	}
	if stats := g.Stats(); stats.Violations != 1 || stats.RightsReduced != 0 {
		t.Fatalf("stats = %+v, want one violation and no reduction", stats)
	}
}

func TestDeriveDescriptorSubsetAndChain(t *testing.T) {
	g := defaultGate()
	if err := g.RegisterDescriptor(10, impl.RightRead|impl.RightWrite|impl.RightSeek); err != nil {
		t.Fatalf("RegisterDescriptor failed: %v", err)
	}
	record, err := g.DeriveDescriptor(10, 11, impl.RightRead)
	if err != nil {
		t.Fatalf("DeriveDescriptor failed: %v", err)
	}
	if record.FD != 11 || record.Rights != impl.RightRead || record.SourceFD != 10 || record.ChainDepth != 1 {
		t.Fatalf("derived record = %+v, want read only, sourced from 10 at depth 1", record)
	}
	record, err = g.DeriveDescriptor(11, 12, impl.RightRead)
	if err != nil {
		t.Fatalf("second DeriveDescriptor failed: %v", err)
	}
	if record.SourceFD != 11 || record.ChainDepth != 2 {
		t.Fatalf("second derived record = %+v, want depth 2 sourced from 11", record)
	}
	if _, err := g.DeriveDescriptor(99, 13, impl.RightRead); !errors.Is(err, impl.ErrDescriptorNotFound) {
		t.Fatalf("derive from unknown parent error = %v, want ErrDescriptorNotFound", err)
	}
	if _, err := g.DeriveDescriptor(10, 11, impl.RightRead); !errors.Is(err, impl.ErrDescriptorExists) {
		t.Fatalf("derive onto an existing fd error = %v, want ErrDescriptorExists", err)
	}
	if _, err := g.DeriveDescriptor(10, 14, 0); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("derive with empty rights error = %v, want ErrInvalidRequest", err)
	}
	if stats := g.Stats(); stats.Derivatives != 2 {
		t.Fatalf("stats = %+v, want two derived descriptors", stats)
	}
}

func TestDeriveDescriptorChainBudget(t *testing.T) {
	g := impl.NewCapsicumRightsGate(impl.ModeConfig{MaxDescriptors: 16, MaxChainDepth: 2, MaxViolations: 8})
	if err := g.RegisterDescriptor(10, impl.RightAll); err != nil {
		t.Fatalf("RegisterDescriptor failed: %v", err)
	}
	if _, err := g.DeriveDescriptor(10, 11, impl.RightRead); err != nil {
		t.Fatalf("first derive failed: %v", err)
	}
	if _, err := g.DeriveDescriptor(11, 12, impl.RightRead); err != nil {
		t.Fatalf("second derive failed: %v", err)
	}
	if _, err := g.DeriveDescriptor(12, 13, impl.RightRead); !errors.Is(err, impl.ErrChainDepth) {
		t.Fatalf("over-depth derive error = %v, want ErrChainDepth", err)
	}
	if _, ok := g.Descriptor(13); ok {
		t.Fatal("over-depth derive created a descriptor")
	}
}

func TestTransferDescriptorGivesDeclaredSubset(t *testing.T) {
	g := defaultGate()
	if err := g.RegisterDescriptor(20, impl.RightRead|impl.RightWrite); err != nil {
		t.Fatalf("RegisterDescriptor failed: %v", err)
	}
	record, err := g.TransferDescriptor(20, 21, impl.RightRead)
	if err != nil {
		t.Fatalf("TransferDescriptor failed: %v", err)
	}
	if record.FD != 21 || record.Rights != impl.RightRead || record.SourceFD != 20 || record.ChainDepth != 1 {
		t.Fatalf("transferred record = %+v, want read only, sourced from 20 at depth 1", record)
	}
	if rights, ok := g.RightsOf(21); !ok || rights&impl.RightWrite != 0 {
		t.Fatalf("RightsOf(21) = %v/%v, want no write right", rights, ok)
	}
	if stats := g.Stats(); stats.Transfers != 1 {
		t.Fatalf("stats = %+v, want one transfer", stats)
	}
}

func TestTransferCannotExceedSenderRights(t *testing.T) {
	g := defaultGate()
	if err := g.RegisterDescriptor(20, impl.RightRead); err != nil {
		t.Fatalf("RegisterDescriptor failed: %v", err)
	}
	if _, err := g.TransferDescriptor(20, 22, impl.RightRead|impl.RightWrite); !errors.Is(err, impl.ErrRightsExpansion) {
		t.Fatalf("expanding transfer error = %v, want ErrRightsExpansion", err)
	}
	if _, ok := g.Descriptor(22); ok {
		t.Fatal("expanding transfer created a descriptor")
	}
	if _, err := g.TransferDescriptor(20, 20, impl.RightRead); !errors.Is(err, impl.ErrDescriptorExists) {
		t.Fatalf("transfer onto the sender fd error = %v, want ErrDescriptorExists", err)
	}
	if stats := g.Stats(); stats.Transfers != 0 || stats.Violations != 1 {
		t.Fatalf("stats = %+v, want no transfer and one violation", stats)
	}
}

func TestViolationThresholdTerminatesGate(t *testing.T) {
	g := impl.NewCapsicumRightsGate(impl.ModeConfig{MaxDescriptors: 8, MaxChainDepth: 2, MaxViolations: 2})
	if err := g.RegisterDescriptor(3, impl.RightRead); err != nil {
		t.Fatalf("RegisterDescriptor failed: %v", err)
	}
	if err := g.Enter(); err != nil {
		t.Fatalf("Enter failed: %v", err)
	}
	if err := g.RequestGlobal("first"); !errors.Is(err, impl.ErrGlobalNamespaceBlocked) {
		t.Fatalf("first blocked lookup error = %v, want ErrGlobalNamespaceBlocked", err)
	}
	if err := g.RequestGlobal("second"); !errors.Is(err, impl.ErrGlobalNamespaceBlocked) {
		t.Fatalf("second blocked lookup error = %v, want ErrGlobalNamespaceBlocked", err)
	}
	if stats := g.Stats(); stats.Violations != 2 || !stats.Terminated {
		t.Fatalf("stats = %+v, want two violations and a terminated process", stats)
	}
	if err := g.RequestGlobal("third"); !errors.Is(err, impl.ErrProcessTerminated) {
		t.Fatalf("lookup after termination error = %v, want ErrProcessTerminated", err)
	}
	if err := g.LimitDescriptor(3, impl.RightRead); !errors.Is(err, impl.ErrProcessTerminated) {
		t.Fatalf("descriptor operation after termination error = %v, want ErrProcessTerminated", err)
	}
	if err := g.Enter(); !errors.Is(err, impl.ErrProcessTerminated) {
		t.Fatalf("enter after termination error = %v, want ErrProcessTerminated", err)
	}
}

func TestForkInheritsModeAndRights(t *testing.T) {
	g := defaultGate()
	if err := g.RegisterDescriptor(30, impl.RightRead); err != nil {
		t.Fatalf("RegisterDescriptor failed: %v", err)
	}
	if err := g.Enter(); err != nil {
		t.Fatalf("Enter failed: %v", err)
	}
	child, err := g.Fork()
	if err != nil {
		t.Fatalf("Fork failed: %v", err)
	}
	if child == g {
		t.Fatal("Fork returned the parent gate")
	}
	if !child.Entered() || child.Generation() != g.Generation() {
		t.Fatalf("child entered = %v generation = %d, want inherited mode at generation %d", child.Entered(), child.Generation(), g.Generation())
	}
	record, ok := child.Descriptor(30)
	if !ok || record.Rights != impl.RightRead || !record.Inherited {
		t.Fatalf("child descriptor = %+v/%v, want an inherited read descriptor", record, ok)
	}
	if rights, ok := child.RightsOf(30); !ok || rights != impl.RightRead {
		t.Fatalf("child RightsOf(30) = %v/%v, want read", rights, ok)
	}
	if err := child.RequestGlobal("tmp"); !errors.Is(err, impl.ErrGlobalNamespaceBlocked) {
		t.Fatalf("child global lookup error = %v, want the inherited mode to block it", err)
	}
	if _, err := child.DeriveDescriptor(30, 31, impl.RightRead|impl.RightWrite); !errors.Is(err, impl.ErrRightsExpansion) {
		t.Fatalf("child expansion error = %v, want ErrRightsExpansion", err)
	}
	if stats := g.Stats(); stats.Forks != 1 {
		t.Fatalf("parent stats = %+v, want one fork", stats)
	}
}

func TestExecKeepsCapabilityMode(t *testing.T) {
	g := defaultGate()
	if err := g.RegisterDescriptor(3, impl.RightRead); err != nil {
		t.Fatalf("RegisterDescriptor failed: %v", err)
	}
	if err := g.Exec(); err != nil {
		t.Fatalf("Exec before enter failed: %v", err)
	}
	if g.Entered() {
		t.Fatal("Exec before enter entered capability mode")
	}
	if err := g.Enter(); err != nil {
		t.Fatalf("Enter failed: %v", err)
	}
	if err := g.Exec(); err != nil {
		t.Fatalf("Exec failed: %v", err)
	}
	if !g.Entered() || g.Generation() != 1 {
		t.Fatalf("entered = %v generation = %d, want mode retained across exec", g.Entered(), g.Generation())
	}
	if rights, ok := g.RightsOf(3); !ok || rights != impl.RightRead {
		t.Fatalf("RightsOf(3) after exec = %v/%v, want read retained", rights, ok)
	}
	if stats := g.Stats(); stats.Execs != 2 {
		t.Fatalf("stats = %+v, want two exec calls", stats)
	}
}

func TestConcurrentEnterSucceedsOnce(t *testing.T) {
	g := defaultGate()
	if err := g.RegisterDescriptor(3, impl.RightRead); err != nil {
		t.Fatalf("RegisterDescriptor failed: %v", err)
	}
	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- g.Enter()
		}()
	}
	wg.Wait()
	close(errs)
	succeeded := 0
	for err := range errs {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, impl.ErrAlreadyEntered):
		default:
			t.Fatalf("concurrent Enter error = %v, want nil or ErrAlreadyEntered", err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("successful Enter calls = %d, want exactly 1", succeeded)
	}
	if !g.Entered() || g.Generation() != 1 {
		t.Fatalf("entered = %v generation = %d, want a single generation", g.Entered(), g.Generation())
	}
}

func TestSnapshotRestorePreservesEnteredState(t *testing.T) {
	g := impl.NewCapsicumRightsGate(impl.ModeConfig{MaxDescriptors: 8, MaxChainDepth: 3, MaxViolations: 5})
	if err := g.RegisterDescriptor(40, impl.RightAll); err != nil {
		t.Fatalf("RegisterDescriptor(40) failed: %v", err)
	}
	if err := g.RegisterDescriptor(41, impl.RightRead); err != nil {
		t.Fatalf("RegisterDescriptor(41) failed: %v", err)
	}
	if err := g.LimitDescriptor(40, impl.RightRead); err != nil {
		t.Fatalf("LimitDescriptor failed: %v", err)
	}
	if err := g.Enter(); err != nil {
		t.Fatalf("Enter failed: %v", err)
	}
	if err := g.RequestGlobal("first"); !errors.Is(err, impl.ErrGlobalNamespaceBlocked) {
		t.Fatalf("blocked lookup error = %v, want ErrGlobalNamespaceBlocked", err)
	}
	if _, err := g.DeriveDescriptor(41, 42, impl.RightRead); err != nil {
		t.Fatalf("DeriveDescriptor failed: %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewCapsicumRightsGate(impl.ModeConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Config() != g.Config() || restored.Stats() != g.Stats() {
		t.Fatalf("restored cfg %+v stats %+v, want %+v and %+v", restored.Config(), restored.Stats(), g.Config(), g.Stats())
	}
	if !restored.Entered() || restored.Generation() != 1 {
		t.Fatalf("restored entered = %v generation = %d, want the original mode", restored.Entered(), restored.Generation())
	}
	record, ok := restored.Descriptor(40)
	if !ok || record.Rights != impl.RightRead {
		t.Fatalf("restored descriptor 40 = %+v/%v, want the reduced rights", record, ok)
	}
	derived, ok := restored.Descriptor(42)
	if !ok || derived.SourceFD != 41 || derived.ChainDepth != 1 {
		t.Fatalf("restored descriptor 42 = %+v/%v, want the chain preserved", derived, ok)
	}
	if err := restored.Enter(); !errors.Is(err, impl.ErrAlreadyEntered) {
		t.Fatalf("Enter after restore error = %v, want ErrAlreadyEntered", err)
	}
	before := restored.Stats()
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil Restore error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore([]byte("not a capability snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadSnapshot", err)
	}
	if after := restored.Stats(); after != before {
		t.Fatalf("stats after failed restore = %+v, want %+v", after, before)
	}
}
