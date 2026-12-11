package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-ptrace-scope-gate"
)

func testPtraceConfig() impl.PtraceConfig {
	return impl.PtraceConfig{
		MaxProcesses:     16,
		MaxTrainees:      8,
		MaxAncestorDepth: 16,
		MaxComparisons:   16,
	}
}

func registerTestProcess(t *testing.T, g *impl.PtraceScopeGate, pid, ppid int, dumpable bool) impl.Process {
	t.Helper()
	proc, err := g.RegisterProcess(pid, ppid, dumpable)
	if err != nil {
		t.Fatalf("RegisterProcess(%d) failed: %v", pid, err)
	}
	return proc
}

func registerTestChain(t *testing.T, g *impl.PtraceScopeGate) {
	t.Helper()
	registerTestProcess(t, g, 1, 0, true)
	registerTestProcess(t, g, 2, 1, true)
	registerTestProcess(t, g, 3, 2, true)
}

func TestRegisterProcessStartsAliveAndUnattached(t *testing.T) {
	g := impl.NewPtraceScopeGate(testPtraceConfig())
	proc := registerTestProcess(t, g, 1, 0, true)
	if proc.PID != 1 || proc.PPID != 0 || !proc.Dumpable || proc.State != impl.ProcAlive || proc.Tracer != 0 {
		t.Fatalf("process = %+v, want a live dumpable process without a tracer", proc)
	}
	view, ok := g.ProcessView(1)
	if !ok || view.State != impl.ProcAlive {
		t.Fatalf("ProcessView = %+v/%v, want the live process", view, ok)
	}
	if stats := g.Stats(); stats.Processes != 1 || stats.Alive != 1 || stats.Attached != 0 {
		t.Fatalf("stats = %+v, want one live process", stats)
	}
	if scope := g.Scope(); scope != impl.ScopeDescendant {
		t.Fatalf("Scope = %q, want the descendant scope", scope)
	}
}

func TestConfigureReplacesPtraceLimits(t *testing.T) {
	g := impl.NewPtraceScopeGate(testPtraceConfig())
	cfg := impl.PtraceConfig{
		MaxProcesses:     8,
		MaxTrainees:      4,
		MaxAncestorDepth: 12,
		MaxComparisons:   20,
	}
	if err := g.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := g.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 1; i <= 5; i++ {
		registerTestProcess(t, g, i, i-1, true)
	}
	if count := g.ProcessCount(); count != 5 {
		t.Fatalf("ProcessCount = %d, want 5", count)
	}
}

func TestRejectsInvalidPtraceConfigAndScope(t *testing.T) {
	g := impl.NewPtraceScopeGate(testPtraceConfig())
	if err := g.Configure(impl.PtraceConfig{MaxProcesses: 0, MaxTrainees: 4, MaxAncestorDepth: 8, MaxComparisons: 8}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero process limit error = %v, want ErrInvalidArgument", err)
	}
	if err := g.Configure(impl.PtraceConfig{MaxProcesses: 4, MaxTrainees: 4, MaxAncestorDepth: 0, MaxComparisons: 8}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero depth limit error = %v, want ErrInvalidArgument", err)
	}
	if err := g.SetScope("sideways"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("invalid scope error = %v, want ErrInvalidArgument", err)
	}
	if got := g.Config(); got != testPtraceConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestIsDescendantWalksTheProcessTree(t *testing.T) {
	g := impl.NewPtraceScopeGate(testPtraceConfig())
	registerTestChain(t, g)
	descendant, err := g.IsDescendant(1, 3)
	if err != nil || !descendant {
		t.Fatalf("IsDescendant(1, 3) = %v/%v, want true", descendant, err)
	}
	if descendant, err := g.IsDescendant(2, 1); err != nil || descendant {
		t.Fatalf("IsDescendant(2, 1) = %v/%v, want false", descendant, err)
	}
	if descendant, err := g.IsDescendant(3, 3); err != nil || descendant {
		t.Fatalf("IsDescendant(3, 3) = %v/%v, want false for a non-strict ancestor", descendant, err)
	}
	if _, err := g.IsDescendant(99, 3); !errors.Is(err, impl.ErrProcessNotFound) {
		t.Fatalf("unknown ancestor error = %v, want ErrProcessNotFound", err)
	}
}

func TestAttachDescendantSucceeds(t *testing.T) {
	g := impl.NewPtraceScopeGate(testPtraceConfig())
	registerTestChain(t, g)
	attached, err := g.Attach(3, 1)
	if err != nil {
		t.Fatalf("Attach failed: %v", err)
	}
	if attached.Tracer != 1 || attached.State != impl.ProcAlive {
		t.Fatalf("process = %+v, want the target traced by process one", attached)
	}
	tracer, err := g.TracerOf(3)
	if err != nil || tracer != 1 {
		t.Fatalf("TracerOf = %d/%v, want 1", tracer, err)
	}
	trainees, err := g.ListTrainees(1)
	if err != nil || len(trainees) != 1 || trainees[0].PID != 3 {
		t.Fatalf("trainees = %+v/%v, want process three", trainees, err)
	}
	if stats := g.Stats(); stats.Attached != 1 {
		t.Fatalf("stats = %+v, want one attachment", stats)
	}
	if count := g.AttachedCount(); count != 1 {
		t.Fatalf("AttachedCount = %d, want 1", count)
	}
}

func TestDetachReleasesTracer(t *testing.T) {
	g := impl.NewPtraceScopeGate(testPtraceConfig())
	registerTestChain(t, g)
	if _, err := g.Attach(3, 1); err != nil {
		t.Fatalf("Attach failed: %v", err)
	}
	detached, err := g.Detach(3, 1)
	if err != nil {
		t.Fatalf("Detach failed: %v", err)
	}
	if detached.Tracer != 0 {
		t.Fatalf("process = %+v, want no tracer after detach", detached)
	}
	if _, err := g.Detach(3, 1); !errors.Is(err, impl.ErrNotTracer) {
		t.Fatalf("second detach error = %v, want ErrNotTracer", err)
	}
	if tracer, err := g.TracerOf(3); err != nil || tracer != 0 {
		t.Fatalf("TracerOf = %d/%v, want no tracer", tracer, err)
	}
	if stats := g.Stats(); stats.Detached != 1 || stats.Attached != 1 {
		t.Fatalf("stats = %+v, want one attachment and one detach", stats)
	}
}

func TestExitProcessReleasesTracerAndBlocksAttach(t *testing.T) {
	g := impl.NewPtraceScopeGate(testPtraceConfig())
	registerTestChain(t, g)
	if _, err := g.Attach(3, 1); err != nil {
		t.Fatalf("Attach failed: %v", err)
	}
	exited, err := g.ExitProcess(3)
	if err != nil {
		t.Fatalf("ExitProcess failed: %v", err)
	}
	if exited.State != impl.ProcExited || exited.Tracer != 0 {
		t.Fatalf("process = %+v, want the exited state without a tracer", exited)
	}
	if _, err := g.Attach(3, 1); !errors.Is(err, impl.ErrProcessExited) {
		t.Fatalf("attach after exit error = %v, want ErrProcessExited", err)
	}
	if tracer, err := g.TracerOf(3); err != nil || tracer != 0 {
		t.Fatalf("TracerOf = %d/%v, want no tracer", tracer, err)
	}
	if stats := g.Stats(); stats.Alive != 2 || stats.Attached != 1 {
		t.Fatalf("stats = %+v, want two alive processes", stats)
	}
}

func TestRejectNonDescendantAttach(t *testing.T) {
	g := impl.NewPtraceScopeGate(testPtraceConfig())
	registerTestChain(t, g)
	registerTestProcess(t, g, 20, 0, true)
	if _, err := g.Attach(20, 2); !errors.Is(err, impl.ErrNotDescendant) {
		t.Fatalf("non-descendant attach error = %v, want ErrNotDescendant", err)
	}
	if _, err := g.Attach(2, 20); !errors.Is(err, impl.ErrNotDescendant) {
		t.Fatalf("reverse attach error = %v, want ErrNotDescendant", err)
	}
	if tracer, err := g.TracerOf(20); err != nil || tracer != 0 {
		t.Fatalf("TracerOf = %d/%v, want no tracer", tracer, err)
	}
	if stats := g.Stats(); stats.Rejected != 2 || stats.Attached != 0 {
		t.Fatalf("stats = %+v, want two rejections", stats)
	}
}

func TestRejectNonDumpableAndSelfAttach(t *testing.T) {
	g := impl.NewPtraceScopeGate(testPtraceConfig())
	registerTestChain(t, g)
	if _, err := g.SetDumpable(2, false); err != nil {
		t.Fatalf("SetDumpable failed: %v", err)
	}
	if _, err := g.Attach(2, 1); !errors.Is(err, impl.ErrNotDumpable) {
		t.Fatalf("non-dumpable attach error = %v, want ErrNotDumpable", err)
	}
	if _, err := g.Attach(2, 2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("self attach error = %v, want ErrInvalidArgument", err)
	}
	if _, err := g.SetDumpable(2, true); err != nil {
		t.Fatalf("SetDumpable failed: %v", err)
	}
	if _, err := g.Attach(2, 1); err != nil {
		t.Fatalf("Attach after enabling dumpable failed: %v", err)
	}
}

func TestRejectUnknownProcessAndSecondTracer(t *testing.T) {
	g := impl.NewPtraceScopeGate(testPtraceConfig())
	registerTestChain(t, g)
	registerTestProcess(t, g, 4, 0, true)
	if _, err := g.Attach(99, 1); !errors.Is(err, impl.ErrProcessNotFound) {
		t.Fatalf("unknown target error = %v, want ErrProcessNotFound", err)
	}
	if _, err := g.Attach(3, 99); !errors.Is(err, impl.ErrProcessNotFound) {
		t.Fatalf("unknown tracer error = %v, want ErrProcessNotFound", err)
	}
	if err := g.SetScope(impl.ScopeGlobal); err != nil {
		t.Fatalf("SetScope failed: %v", err)
	}
	if _, err := g.Attach(2, 1); err != nil {
		t.Fatalf("Attach failed: %v", err)
	}
	if _, err := g.Attach(2, 4); !errors.Is(err, impl.ErrAlreadyTraced) {
		t.Fatalf("second tracer error = %v, want ErrAlreadyTraced", err)
	}
	if tracer, err := g.TracerOf(2); err != nil || tracer != 1 {
		t.Fatalf("TracerOf = %d/%v, want the first tracer", tracer, err)
	}
	if stats := g.Stats(); stats.Attached != 1 || stats.Rejected != 3 {
		t.Fatalf("stats = %+v, want one attachment and three rejections", stats)
	}
}

func TestProcessCapacityIsEnforced(t *testing.T) {
	cfg := testPtraceConfig()
	cfg.MaxProcesses = 2
	g := impl.NewPtraceScopeGate(cfg)
	registerTestProcess(t, g, 1, 0, true)
	registerTestProcess(t, g, 2, 1, true)
	if _, err := g.RegisterProcess(3, 2, true); !errors.Is(err, impl.ErrProcessCap) {
		t.Fatalf("process over capacity error = %v, want ErrProcessCap", err)
	}
	if _, err := g.ExitProcess(1); err != nil {
		t.Fatalf("ExitProcess failed: %v", err)
	}
	if _, err := g.PurgeProcess(1); err != nil {
		t.Fatalf("PurgeProcess failed: %v", err)
	}
	registerTestProcess(t, g, 3, 2, true)
	if count := g.ProcessCount(); count != 2 {
		t.Fatalf("ProcessCount = %d, want the released slot reused", count)
	}
}

func TestTraineeCapacityIsEnforced(t *testing.T) {
	cfg := testPtraceConfig()
	cfg.MaxTrainees = 1
	g := impl.NewPtraceScopeGate(cfg)
	if err := g.SetScope(impl.ScopeGlobal); err != nil {
		t.Fatalf("SetScope failed: %v", err)
	}
	registerTestProcess(t, g, 10, 0, true)
	registerTestProcess(t, g, 11, 0, true)
	registerTestProcess(t, g, 12, 0, true)
	if _, err := g.Attach(11, 10); err != nil {
		t.Fatalf("Attach failed: %v", err)
	}
	if _, err := g.Attach(12, 10); !errors.Is(err, impl.ErrTraineeCap) {
		t.Fatalf("trainee over capacity error = %v, want ErrTraineeCap", err)
	}
	if tracer, err := g.TracerOf(12); err != nil || tracer != 0 {
		t.Fatalf("TracerOf = %d/%v, want no tracer", tracer, err)
	}
}

func TestReparentRejectsCyclesAndUnknownParents(t *testing.T) {
	g := impl.NewPtraceScopeGate(testPtraceConfig())
	registerTestChain(t, g)
	if _, err := g.Reparent(1, 3); !errors.Is(err, impl.ErrCycle) {
		t.Fatalf("cycle error = %v, want ErrCycle", err)
	}
	if _, err := g.Reparent(2, 2); !errors.Is(err, impl.ErrCycle) {
		t.Fatalf("self parent error = %v, want ErrCycle", err)
	}
	if _, err := g.Reparent(2, 99); !errors.Is(err, impl.ErrProcessNotFound) {
		t.Fatalf("unknown parent error = %v, want ErrProcessNotFound", err)
	}
	if view, ok := g.ProcessView(2); !ok || view.PPID != 1 {
		t.Fatalf("process = %+v/%v, want the parent unchanged", view, ok)
	}
}

func TestSnapshotRestoresTreeAndTracers(t *testing.T) {
	g := impl.NewPtraceScopeGate(testPtraceConfig())
	registerTestChain(t, g)
	if _, err := g.Attach(3, 1); err != nil {
		t.Fatalf("Attach failed: %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewPtraceScopeGate(testPtraceConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if tracer, err := restored.TracerOf(3); err != nil || tracer != 1 {
		t.Fatalf("TracerOf = %d/%v, want the restored tracer", tracer, err)
	}
	if descendant, err := restored.IsDescendant(1, 3); err != nil || !descendant {
		t.Fatalf("IsDescendant = %v/%v, want true", descendant, err)
	}
	if _, err := restored.Attach(2, 1); err != nil {
		t.Fatalf("Attach after restore failed: %v", err)
	}
	if err := restored.Restore([]byte("{bad")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if tracer, err := restored.TracerOf(3); err != nil || tracer != 1 {
		t.Fatalf("TracerOf after rejected restore = %d/%v, want the tracer intact", tracer, err)
	}
}

func TestConcurrentDistinctTargets(t *testing.T) {
	cfg := testPtraceConfig()
	cfg.MaxProcesses = 16
	cfg.MaxTrainees = 8
	g := impl.NewPtraceScopeGate(cfg)
	registerTestProcess(t, g, 100, 0, true)
	const workers = 8
	for i := 0; i < workers; i++ {
		registerTestProcess(t, g, 101+i, 100, true)
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = g.Attach(101+i, 100)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("attach %d failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		if tracer, err := g.TracerOf(101 + i); err != nil || tracer != 100 {
			t.Fatalf("tracer of %d = %d/%v, want 100", 101+i, tracer, err)
		}
	}
	if stats := g.Stats(); stats.Attached != workers {
		t.Fatalf("stats = %+v, want %d attachments", stats, workers)
	}
}
