package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-safety-sys-12"
)

func gateConfig() impl.GateConfig {
	return impl.GateConfig{
		MaxPolicyEntries:   8,
		MaxFaultInjections: 4,
		MaxUnknownMsr:      4,
		MaxVms:             4,
	}
}

func newGate() *impl.HypervisorCpuidMsrGate {
	return impl.NewHypervisorCpuidMsrGate(gateConfig())
}

func newGateWith(cfg impl.GateConfig) *impl.HypervisorCpuidMsrGate {
	return impl.NewHypervisorCpuidMsrGate(cfg)
}

func passEntry(leaf, subleaf uint32, value impl.CpuidValue) impl.CpuidEntry {
	return impl.CpuidEntry{Leaf: leaf, Subleaf: subleaf, Value: value, Action: impl.ActionPass}
}

func passRange(start, end uint32, value uint64) impl.MsrRange {
	return impl.MsrRange{Start: start, End: end, Value: value, ReadAction: impl.ActionPass, WriteAction: impl.ActionPass}
}

func mustPublish(t *testing.T, g *impl.HypervisorCpuidMsrGate, entries []impl.CpuidEntry, ranges []impl.MsrRange) string {
	t.Helper()
	generation, err := g.PublishGeneration(entries, ranges)
	if err != nil {
		t.Fatalf("PublishGeneration failed: %v", err)
	}
	if generation == "" {
		t.Fatal("PublishGeneration returned an empty generation")
	}
	return generation
}

func mustStart(t *testing.T, g *impl.HypervisorCpuidMsrGate, vmID string) {
	t.Helper()
	if err := g.StartVm(vmID); err != nil {
		t.Fatalf("StartVm(%q) failed: %v", vmID, err)
	}
}

func TestConfigAndStartRequiresPublishedGeneration(t *testing.T) {
	g := newGate()
	if got := g.Config(); got != gateConfig() {
		t.Fatalf("Config = %+v, want %+v", got, gateConfig())
	}
	if err := g.StartVm("vm-a"); !errors.Is(err, impl.ErrNoGeneration) {
		t.Fatalf("StartVm without a generation error = %v, want ErrNoGeneration", err)
	}
	if _, err := g.QueryCpuid("vm-a", 0x1, 0); !errors.Is(err, impl.ErrVmStopped) {
		t.Fatalf("query on an unknown machine error = %v, want ErrVmStopped", err)
	}
	if _, ok := g.VmState("vm-a"); ok {
		t.Fatal("VmState reported a machine that never started")
	}
	if stats := g.Stats(); stats.Generations != 0 || stats.Vms != 0 {
		t.Fatalf("Stats on an empty gate = %+v, want zero counters", stats)
	}
}

func TestPublishRejectsBadActionAndDuplicateEntry(t *testing.T) {
	g := newGate()
	bad := impl.CpuidEntry{Leaf: 0x1, Subleaf: 0, Action: "mirror"}
	if _, err := g.PublishGeneration([]impl.CpuidEntry{bad}, nil); !errors.Is(err, impl.ErrBadAction) {
		t.Fatalf("unsupported action error = %v, want ErrBadAction", err)
	}
	dup := []impl.CpuidEntry{
		passEntry(0x7, 0, impl.CpuidValue{Eax: 1}),
		passEntry(0x7, 0, impl.CpuidValue{Eax: 2}),
	}
	if _, err := g.PublishGeneration(dup, nil); !errors.Is(err, impl.ErrDuplicateEntry) {
		t.Fatalf("duplicate leaf error = %v, want ErrDuplicateEntry", err)
	}
	if _, err := g.PublishGeneration(nil, nil); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty policy error = %v, want ErrInvalidRequest", err)
	}
	if generation := g.Generation(); generation != "" {
		t.Fatalf("Generation = %q after rejected publishes, want empty", generation)
	}
}

func TestPublishEnforcesEntryBudget(t *testing.T) {
	g := newGateWith(impl.GateConfig{MaxPolicyEntries: 2, MaxFaultInjections: 4, MaxUnknownMsr: 4, MaxVms: 4})
	entries := []impl.CpuidEntry{
		passEntry(0x1, 0, impl.CpuidValue{}),
		passEntry(0x2, 0, impl.CpuidValue{}),
		passEntry(0x3, 0, impl.CpuidValue{}),
	}
	if _, err := g.PublishGeneration(entries, nil); !errors.Is(err, impl.ErrPolicyBudget) {
		t.Fatalf("over budget error = %v, want ErrPolicyBudget", err)
	}
	if generation := g.Generation(); generation != "" {
		t.Fatalf("Generation = %q after rejected publish, want empty", generation)
	}
	first := mustPublish(t, g, entries[:2], nil)
	if got := g.Generation(); got != first {
		t.Fatalf("Generation = %q, want %q", got, first)
	}
}

func TestStartStopAndGenerationBinding(t *testing.T) {
	g := newGate()
	gen1 := mustPublish(t, g, []impl.CpuidEntry{passEntry(0x1, 0, impl.CpuidValue{})}, nil)
	mustStart(t, g, "vm-a")
	state, ok := g.VmState("vm-a")
	if !ok || !state.Running || state.Generation != gen1 {
		t.Fatalf("VmState after start = %+v/%v, want running on %q", state, ok, gen1)
	}
	if err := g.StartVm("vm-a"); !errors.Is(err, impl.ErrVmRunning) {
		t.Fatalf("second StartVm error = %v, want ErrVmRunning", err)
	}
	if err := g.StopVm("vm-a"); err != nil {
		t.Fatalf("StopVm failed: %v", err)
	}
	if state, _ := g.VmState("vm-a"); state.Running {
		t.Fatalf("VmState after stop = %+v, want stopped", state)
	}
	if err := g.StopVm("vm-a"); !errors.Is(err, impl.ErrVmStopped) {
		t.Fatalf("second StopVm error = %v, want ErrVmStopped", err)
	}
	gen2 := mustPublish(t, g, []impl.CpuidEntry{passEntry(0x2, 0, impl.CpuidValue{})}, nil)
	if gen2 == gen1 {
		t.Fatalf("second publish reused generation %q", gen1)
	}
	mustStart(t, g, "vm-a")
	if state, _ := g.VmState("vm-a"); state.Generation != gen2 {
		t.Fatalf("restarted machine generation = %q, want %q", state.Generation, gen2)
	}
}

func TestQueryCpuidPassThroughReturnsStoredValue(t *testing.T) {
	g := newGate()
	value := impl.CpuidValue{Eax: 0x0000000b, Ebx: 0x00000002, Ecx: 0x00000003, Edx: 0x00000004}
	mustPublish(t, g, []impl.CpuidEntry{passEntry(0x7, 0, value)}, nil)
	mustStart(t, g, "vm-a")
	got, err := g.QueryCpuid("vm-a", 0x7, 0)
	if err != nil {
		t.Fatalf("QueryCpuid failed: %v", err)
	}
	if got != value {
		t.Fatalf("QueryCpuid = %+v, want %+v", got, value)
	}
	if stats := g.Stats(); stats.CpuidCalls != 1 {
		t.Fatalf("cpuid calls = %d, want 1", stats.CpuidCalls)
	}
}

func TestQueryCpuidMaskClearsOnlyMaskedBits(t *testing.T) {
	g := newGate()
	value := impl.CpuidValue{Eax: 0x0000ffff, Ebx: 0x0000ffff, Ecx: 0x0000ffff, Edx: 0x0000ffff}
	entry := impl.CpuidEntry{
		Leaf:      0x7,
		Subleaf:   1,
		Value:     value,
		ClearMask: 0x0000000f,
		Action:    impl.ActionMask,
	}
	mustPublish(t, g, []impl.CpuidEntry{entry}, nil)
	mustStart(t, g, "vm-a")
	got, err := g.QueryCpuid("vm-a", 0x7, 1)
	if err != nil {
		t.Fatalf("QueryCpuid failed: %v", err)
	}
	want := impl.CpuidValue{Eax: 0x0000fff0, Ebx: 0x0000fff0, Ecx: 0x0000fff0, Edx: 0x0000fff0}
	if got != want {
		t.Fatalf("masked value = %+v, want %+v", got, want)
	}
}

func TestQueryCpuidFaultActionAndUnknownLeaf(t *testing.T) {
	g := newGate()
	fault := impl.CpuidEntry{Leaf: 0x80000001, Subleaf: 0, Action: impl.ActionFault}
	mustPublish(t, g, []impl.CpuidEntry{fault}, nil)
	mustStart(t, g, "vm-a")
	if _, err := g.QueryCpuid("vm-a", 0x80000001, 0); !errors.Is(err, impl.ErrCpuidFault) {
		t.Fatalf("fault entry error = %v, want ErrCpuidFault", err)
	}
	if _, err := g.QueryCpuid("vm-a", 0x80000008, 0); !errors.Is(err, impl.ErrCpuidFault) {
		t.Fatalf("unknown leaf error = %v, want ErrCpuidFault", err)
	}
	state, ok := g.VmState("vm-a")
	if !ok || state.Faults != 1 || state.Unknown != 1 {
		t.Fatalf("state after faults = %+v, want one fault and one unknown access", state)
	}
	if stats := g.Stats(); stats.Faults != 1 || stats.Unknown != 1 {
		t.Fatalf("stats after faults = %+v, want one fault and one unknown access", stats)
	}
	if err := g.StopVm("vm-a"); err != nil {
		t.Fatalf("StopVm failed: %v", err)
	}
	if _, err := g.QueryCpuid("vm-a", 0x1, 0); !errors.Is(err, impl.ErrVmStopped) {
		t.Fatalf("query on a stopped machine error = %v, want ErrVmStopped", err)
	}
}

func TestMsrReadWriteWithinAllowedRange(t *testing.T) {
	g := newGate()
	mustPublish(t, g, nil, []impl.MsrRange{passRange(0x10, 0x1f, 0xabcd)})
	mustStart(t, g, "vm-a")
	value, err := g.ReadMsr("vm-a", 0x18)
	if err != nil {
		t.Fatalf("ReadMsr failed: %v", err)
	}
	if value != 0xabcd {
		t.Fatalf("initial msr value = %#x, want %#x", value, 0xabcd)
	}
	if err := g.WriteMsr("vm-a", 0x18, 0x1234); err != nil {
		t.Fatalf("WriteMsr failed: %v", err)
	}
	value, err = g.ReadMsr("vm-a", 0x18)
	if err != nil || value != 0x1234 {
		t.Fatalf("msr read after write = %#x/%v, want %#x", value, err, 0x1234)
	}
	if stats := g.Stats(); stats.MsrReads != 2 || stats.MsrWrites != 1 {
		t.Fatalf("msr counters = %+v, want two reads and one write", stats)
	}
}

func TestMsrFaultForDeniedAndUnknownAddress(t *testing.T) {
	g := newGate()
	denied := impl.MsrRange{Start: 0xc0000000, End: 0xc00000ff, ReadAction: impl.ActionFault, WriteAction: impl.ActionFault}
	mustPublish(t, g, nil, []impl.MsrRange{denied})
	mustStart(t, g, "vm-a")
	if _, err := g.ReadMsr("vm-a", 0xc0000010); !errors.Is(err, impl.ErrMsrFault) {
		t.Fatalf("denied range read error = %v, want ErrMsrFault", err)
	}
	if err := g.WriteMsr("vm-a", 0xc0000010, 1); !errors.Is(err, impl.ErrMsrFault) {
		t.Fatalf("denied range write error = %v, want ErrMsrFault", err)
	}
	if _, err := g.ReadMsr("vm-a", 0x2e); !errors.Is(err, impl.ErrMsrFault) {
		t.Fatalf("unknown address read error = %v, want ErrMsrFault", err)
	}
	if state, _ := g.VmState("vm-a"); state.Unknown != 1 {
		t.Fatalf("unknown register count = %d, want 1", state.Unknown)
	}
}

func TestPublishRejectsOverlappingMsrRanges(t *testing.T) {
	g := newGate()
	ranges := []impl.MsrRange{
		{Start: 0x100, End: 0x1ff, ReadAction: impl.ActionPass, WriteAction: impl.ActionPass},
		{Start: 0x180, End: 0x2ff, ReadAction: impl.ActionPass, WriteAction: impl.ActionPass},
	}
	if _, err := g.PublishGeneration(nil, ranges); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("overlapping ranges error = %v, want ErrInvalidRequest", err)
	}
	inverted := []impl.MsrRange{{Start: 0x300, End: 0x200, ReadAction: impl.ActionPass, WriteAction: impl.ActionPass}}
	if _, err := g.PublishGeneration(nil, inverted); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("inverted range error = %v, want ErrInvalidRequest", err)
	}
	if generation := g.Generation(); generation != "" {
		t.Fatalf("Generation = %q after rejected publish, want empty", generation)
	}
}

func TestHotUpdateKeepsRunningMachineOnOldGeneration(t *testing.T) {
	g := newGate()
	gen1 := mustPublish(t, g, []impl.CpuidEntry{passEntry(0x1, 0, impl.CpuidValue{Eax: 1})}, nil)
	mustStart(t, g, "vm-a")
	gen2 := mustPublish(t, g, []impl.CpuidEntry{passEntry(0x1, 0, impl.CpuidValue{Eax: 2})}, nil)
	if gen2 == gen1 {
		t.Fatalf("hot update reused generation %q", gen1)
	}
	value, err := g.QueryCpuid("vm-a", 0x1, 0)
	if err != nil || value.Eax != 1 {
		t.Fatalf("running machine read = %+v/%v, want the old generation value 1", value, err)
	}
	if state, _ := g.VmState("vm-a"); state.Generation != gen1 {
		t.Fatalf("binding after hot update = %q, want %q", state.Generation, gen1)
	}
	mustStart(t, g, "vm-b")
	value, err = g.QueryCpuid("vm-b", 0x1, 0)
	if err != nil || value.Eax != 2 {
		t.Fatalf("new machine read = %+v/%v, want the current generation value 2", value, err)
	}
	if err := g.SwitchGeneration("vm-a"); err != nil {
		t.Fatalf("SwitchGeneration failed: %v", err)
	}
	value, err = g.QueryCpuid("vm-a", 0x1, 0)
	if err != nil || value.Eax != 2 {
		t.Fatalf("switched machine read = %+v/%v, want the new generation value 2", value, err)
	}
	if state, _ := g.VmState("vm-a"); state.Generation != gen2 || !state.Switched {
		t.Fatalf("binding after switch = %+v, want %q marked switched", state, gen2)
	}
}

func TestFaultBudgetFailsClosed(t *testing.T) {
	g := newGateWith(impl.GateConfig{MaxPolicyEntries: 4, MaxFaultInjections: 2, MaxUnknownMsr: 8, MaxVms: 2})
	fault := impl.CpuidEntry{Leaf: 0x6, Subleaf: 0, Action: impl.ActionFault}
	mustPublish(t, g, []impl.CpuidEntry{fault}, nil)
	mustStart(t, g, "vm-a")
	for i := 0; i < 2; i++ {
		if _, err := g.QueryCpuid("vm-a", 0x6, 0); !errors.Is(err, impl.ErrCpuidFault) {
			t.Fatalf("fault %d error = %v, want ErrCpuidFault", i+1, err)
		}
	}
	if _, err := g.QueryCpuid("vm-a", 0x6, 0); !errors.Is(err, impl.ErrFaultBudget) {
		t.Fatalf("query past the fault budget error = %v, want ErrFaultBudget", err)
	}
	state, ok := g.VmState("vm-a")
	if !ok || state.Running {
		t.Fatalf("state after exhausted fault budget = %+v, want a stopped machine", state)
	}
}

func TestUnknownMsrBudgetFailsClosed(t *testing.T) {
	g := newGateWith(impl.GateConfig{MaxPolicyEntries: 4, MaxFaultInjections: 8, MaxUnknownMsr: 2, MaxVms: 2})
	mustPublish(t, g, nil, []impl.MsrRange{passRange(0x10, 0x10, 1)})
	mustStart(t, g, "vm-a")
	for i := 0; i < 2; i++ {
		if _, err := g.ReadMsr("vm-a", 0x9999); !errors.Is(err, impl.ErrMsrFault) {
			t.Fatalf("unknown read %d error = %v, want ErrMsrFault", i+1, err)
		}
	}
	if _, err := g.ReadMsr("vm-a", 0x9999); !errors.Is(err, impl.ErrUnknownBudget) {
		t.Fatalf("read past the unknown budget error = %v, want ErrUnknownBudget", err)
	}
	if stats := g.Stats(); stats.Rejections != 1 {
		t.Fatalf("rejections after the unknown budget = %d, want 1", stats.Rejections)
	}
}

func TestSnapshotRestoreKeepsBindingsAndCounters(t *testing.T) {
	g := newGate()
	gen1 := mustPublish(t, g, []impl.CpuidEntry{passEntry(0x1, 0, impl.CpuidValue{Eax: 9})}, nil)
	mustStart(t, g, "vm-a")
	if _, err := g.QueryCpuid("vm-a", 0x1, 0); err != nil {
		t.Fatalf("QueryCpuid failed: %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newGate()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	state, ok := restored.VmState("vm-a")
	if !ok || !state.Running || state.Generation != gen1 {
		t.Fatalf("restored binding = %+v/%v, want running on %q", state, ok, gen1)
	}
	if stats := restored.Stats(); stats.Generations != 1 || stats.CpuidCalls != 1 {
		t.Fatalf("restored stats = %+v, want one generation and one call", stats)
	}
	value, err := restored.QueryCpuid("vm-a", 0x1, 0)
	if err != nil || value.Eax != 9 {
		t.Fatalf("restored query = %+v/%v, want the snapshotted entry", value, err)
	}
}

func TestRestoreRejectsMalformedAndMissingGeneration(t *testing.T) {
	g := newGate()
	gen1 := mustPublish(t, g, []impl.CpuidEntry{passEntry(0x1, 0, impl.CpuidValue{})}, nil)
	mustStart(t, g, "vm-a")
	target := newGate()
	if err := target.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := target.Restore([]byte("not a gate snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage restore error = %v, want ErrBadSnapshot", err)
	}
	if generation := target.Generation(); generation != "" {
		t.Fatalf("target generation after failed restores = %q, want empty", generation)
	}
	if err := g.PurgeGeneration(gen1); !errors.Is(err, impl.ErrGenerationConflict) {
		t.Fatalf("purge of a bound generation error = %v, want ErrGenerationConflict", err)
	}
	if err := g.StopVm("vm-a"); err != nil {
		t.Fatalf("StopVm failed: %v", err)
	}
	if err := g.PurgeGeneration(gen1); err != nil {
		t.Fatalf("PurgeGeneration after stop failed: %v", err)
	}
	stale, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot after purge failed: %v", err)
	}
	if err := target.Restore(stale); !errors.Is(err, impl.ErrGenerationConflict) {
		t.Fatalf("restore with a vanished generation error = %v, want ErrGenerationConflict", err)
	}
}
