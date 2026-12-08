package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-safety-sys-11"
)

func baseQuarantineConfig() impl.GateConfig {
	return impl.GateConfig{
		Classes: []impl.SizeClass{
			{Name: "small", Size: 32, PerCPUWatermark: 2, DrainBatch: 1},
			{Name: "large", Size: 64, PerCPUWatermark: 3, DrainBatch: 2},
		},
		CPUs:                  2,
		GlobalQuarantineLimit: 100,
		CooldownTicks:         5,
	}
}

func newQuarantineGate() *impl.SlabQuarantineGate {
	return impl.NewSlabQuarantineGate(baseQuarantineConfig())
}

func mustAlloc(t *testing.T, g *impl.SlabQuarantineGate, class string, cpu int) uint64 {
	t.Helper()
	handle, err := g.Alloc(class, cpu)
	if err != nil {
		t.Fatalf("Alloc(%q, %d) failed: %v", class, cpu, err)
	}
	return handle
}

func mustFree(t *testing.T, g *impl.SlabQuarantineGate, handle uint64, cpu int, callsite string, now uint64) {
	t.Helper()
	if err := g.Free(handle, cpu, callsite, now); err != nil {
		t.Fatalf("Free(%d) failed: %v", handle, err)
	}
}

func mustRecord(t *testing.T, g *impl.SlabQuarantineGate, handle uint64) impl.ObjectRecord {
	t.Helper()
	rec, ok := g.Record(handle)
	if !ok {
		t.Fatalf("Record(%d) not found", handle)
	}
	return rec
}

func TestAllocValidationAndFreshHandles(t *testing.T) {
	g := newQuarantineGate()
	if _, err := g.Alloc("missing", 0); !errors.Is(err, impl.ErrClassNotFound) {
		t.Fatalf("unknown class error = %v, want ErrClassNotFound", err)
	}
	if _, err := g.Alloc("small", 5); !errors.Is(err, impl.ErrCPURange) {
		t.Fatalf("cpu range error = %v, want ErrCPURange", err)
	}
	first := mustAlloc(t, g, "small", 0)
	second := mustAlloc(t, g, "small", 0)
	if first == second {
		t.Fatalf("fresh handles = %d/%d, want distinct objects", first, second)
	}
	rec := mustRecord(t, g, first)
	if rec.State != impl.ObjectLive || rec.Class != "small" || rec.CPU != 0 || rec.ReleaseSeq != 0 {
		t.Fatalf("fresh record = %+v, want a live object with no release", rec)
	}
	if stats := g.Stats(); stats.Live != 2 || stats.Allocs != 2 {
		t.Fatalf("stats = %+v, want two live objects", stats)
	}
}

func TestFreeMovesToQuarantine(t *testing.T) {
	g := newQuarantineGate()
	handle := mustAlloc(t, g, "small", 0)
	mustFree(t, g, handle, 0, "alloc.c:41", 10)
	if depth := g.QuarantineDepth("small", 0); depth != 1 {
		t.Fatalf("quarantine depth = %d, want 1", depth)
	}
	rec := mustRecord(t, g, handle)
	if rec.State != impl.ObjectQuarantined || rec.ReleaseSeq != 1 || rec.Callsite != "alloc.c:41" || rec.FreedTick != 10 {
		t.Fatalf("record after free = %+v, want one quarantined release", rec)
	}
	stats := g.Stats()
	if stats.Live != 0 || stats.Quarantined != 1 || stats.Frees != 1 {
		t.Fatalf("stats = %+v, want one quarantined object", stats)
	}
}

func TestQuarantinedObjectsNotAllocatedBeforeDrain(t *testing.T) {
	g := newQuarantineGate()
	first := mustAlloc(t, g, "small", 0)
	mustFree(t, g, first, 0, "alloc.c:51", 10)
	second := mustAlloc(t, g, "small", 0)
	if second == first {
		t.Fatalf("allocation reused quarantined handle %d before the drain", first)
	}
	if rec := mustRecord(t, g, first); rec.State != impl.ObjectQuarantined {
		t.Fatalf("record after allocation = %+v, want the object still quarantined", rec)
	}
	if moved, err := g.Drain("small", 0, 10); err != nil || moved != 0 {
		t.Fatalf("early drain = %d/%v, want nothing below the watermark or cooldown", moved, err)
	}
	if moved, err := g.Drain("small", 0, 15); err != nil || moved != 1 {
		t.Fatalf("drain after cooldown = %d/%v, want one returned object", moved, err)
	}
	if rec := mustRecord(t, g, first); rec.State != impl.ObjectFree {
		t.Fatalf("record after drain = %+v, want a free object", rec)
	}
	if reused := mustAlloc(t, g, "small", 0); reused != first {
		t.Fatalf("allocation after drain = %d, want the returned handle %d", reused, first)
	}
}

func TestDrainAtWatermarkReturnsBatch(t *testing.T) {
	cfg := baseQuarantineConfig()
	cfg.Classes[0].PerCPUWatermark = 2
	cfg.Classes[0].DrainBatch = 2
	g := impl.NewSlabQuarantineGate(cfg)
	first := mustAlloc(t, g, "small", 0)
	second := mustAlloc(t, g, "small", 0)
	mustFree(t, g, first, 0, "alloc.c:61", 10)
	mustFree(t, g, second, 0, "alloc.c:62", 10)
	if moved, err := g.Drain("small", 0, 10); err != nil || moved != 2 {
		t.Fatalf("drain at watermark = %d/%v, want the whole batch", moved, err)
	}
	if depth := g.QuarantineDepth("small", 0); depth != 0 {
		t.Fatalf("depth after drain = %d, want 0", depth)
	}
	if got := mustAlloc(t, g, "small", 0); got != first {
		t.Fatalf("first allocation after drain = %d, want %d", got, first)
	}
	if got := mustAlloc(t, g, "small", 0); got != second {
		t.Fatalf("second allocation after drain = %d, want %d", got, second)
	}
}

func TestDrainRespectsBatchLimit(t *testing.T) {
	cfg := baseQuarantineConfig()
	cfg.Classes[0].PerCPUWatermark = 1
	cfg.Classes[0].DrainBatch = 1
	g := impl.NewSlabQuarantineGate(cfg)
	first := mustAlloc(t, g, "small", 0)
	second := mustAlloc(t, g, "small", 0)
	mustFree(t, g, first, 0, "alloc.c:71", 10)
	mustFree(t, g, second, 0, "alloc.c:72", 11)
	if moved, err := g.Drain("small", 0, 11); err != nil || moved != 1 {
		t.Fatalf("batch drain = %d/%v, want one object", moved, err)
	}
	if depth := g.QuarantineDepth("small", 0); depth != 1 {
		t.Fatalf("depth after batch drain = %d, want 1", depth)
	}
	if got := mustAlloc(t, g, "small", 0); got != first {
		t.Fatalf("allocation after batch drain = %d, want the oldest %d", got, first)
	}
}

func TestGlobalLimitForcesOldestReturn(t *testing.T) {
	cfg := baseQuarantineConfig()
	cfg.Classes[0].PerCPUWatermark = 10
	cfg.GlobalQuarantineLimit = 2
	g := impl.NewSlabQuarantineGate(cfg)
	first := mustAlloc(t, g, "small", 0)
	second := mustAlloc(t, g, "small", 0)
	third := mustAlloc(t, g, "small", 0)
	mustFree(t, g, first, 0, "alloc.c:81", 10)
	mustFree(t, g, second, 0, "alloc.c:82", 11)
	mustFree(t, g, third, 0, "alloc.c:83", 12)
	if rec := mustRecord(t, g, first); rec.State != impl.ObjectFree {
		t.Fatalf("oldest record = %+v, want an early return under global pressure", rec)
	}
	if rec := mustRecord(t, g, third); rec.State != impl.ObjectQuarantined {
		t.Fatalf("newest record = %+v, want it still quarantined", rec)
	}
	if depth := g.QuarantineDepth("small", 0); depth != 2 {
		t.Fatalf("depth at the global limit = %d, want 2", depth)
	}
	if stats := g.Stats(); stats.ForcedDrains != 1 {
		t.Fatalf("forced drains = %d, want 1", stats.ForcedDrains)
	}
	if got := mustAlloc(t, g, "small", 0); got != first {
		t.Fatalf("allocation after global pressure = %d, want the returned %d", got, first)
	}
}

func TestPressureReturnsOldestBatch(t *testing.T) {
	cfg := baseQuarantineConfig()
	cfg.Classes[0].PerCPUWatermark = 10
	cfg.Classes[0].DrainBatch = 1
	g := impl.NewSlabQuarantineGate(cfg)
	first := mustAlloc(t, g, "small", 0)
	second := mustAlloc(t, g, "small", 0)
	mustFree(t, g, first, 0, "alloc.c:91", 10)
	mustFree(t, g, second, 0, "alloc.c:92", 11)
	if moved := g.Pressure(); moved != 1 {
		t.Fatalf("pressure returned = %d, want one oldest object", moved)
	}
	if rec := mustRecord(t, g, first); rec.State != impl.ObjectFree {
		t.Fatalf("oldest record after pressure = %+v, want it returned", rec)
	}
	if depth := g.QuarantineDepth("small", 0); depth != 1 {
		t.Fatalf("depth after pressure = %d, want 1", depth)
	}
	if stats := g.Stats(); stats.ForcedDrains != 1 {
		t.Fatalf("forced drains = %d, want 1", stats.ForcedDrains)
	}
}

func TestDoubleFreeDetection(t *testing.T) {
	g := newQuarantineGate()
	handle := mustAlloc(t, g, "small", 0)
	mustFree(t, g, handle, 0, "alloc.c:11", 10)
	if err := g.Free(handle, 0, "alloc.c:22", 11); !errors.Is(err, impl.ErrDoubleFree) {
		t.Fatalf("second free error = %v, want ErrDoubleFree", err)
	}
	if !g.Terminated() {
		t.Fatalf("gate not terminated after a double free")
	}
	if stats := g.Stats(); stats.DoubleFrees != 1 {
		t.Fatalf("double free counter = %d, want 1", stats.DoubleFrees)
	}
	report, ok := g.Report(handle)
	if !ok {
		t.Fatalf("Report(%d) not found", handle)
	}
	if report.FirstSeq != 1 || report.SecondSeq != 2 || report.FirstCallsite != "alloc.c:11" ||
		report.SecondCallsite != "alloc.c:22" || report.Class != "small" || report.CPU != 0 {
		t.Fatalf("report = %+v, want both release sites and sequences", report)
	}
	if depth := g.QuarantineDepth("small", 0); depth != 1 {
		t.Fatalf("depth after double free = %d, want the first release kept", depth)
	}
}

func TestTerminatedRejectsMutations(t *testing.T) {
	g := newQuarantineGate()
	first := mustAlloc(t, g, "small", 0)
	second := mustAlloc(t, g, "small", 0)
	mustFree(t, g, first, 0, "alloc.c:31", 10)
	if err := g.Free(first, 0, "alloc.c:32", 11); !errors.Is(err, impl.ErrDoubleFree) {
		t.Fatalf("double free error = %v, want ErrDoubleFree", err)
	}
	if _, err := g.Alloc("small", 0); !errors.Is(err, impl.ErrGateTerminated) {
		t.Fatalf("allocation after termination error = %v, want ErrGateTerminated", err)
	}
	if err := g.Free(second, 0, "alloc.c:33", 12); !errors.Is(err, impl.ErrGateTerminated) {
		t.Fatalf("free after termination error = %v, want ErrGateTerminated", err)
	}
	if rec := mustRecord(t, g, second); rec.State != impl.ObjectLive {
		t.Fatalf("record after termination = %+v, want reads still working", rec)
	}
}

func TestCrossCPUQuarantineAttribution(t *testing.T) {
	g := newQuarantineGate()
	handle := mustAlloc(t, g, "small", 0)
	mustFree(t, g, handle, 1, "alloc.c:77", 10)
	if depth := g.QuarantineDepth("small", 1); depth != 1 {
		t.Fatalf("depth on the freeing cpu = %d, want 1", depth)
	}
	if depth := g.QuarantineDepth("small", 0); depth != 0 {
		t.Fatalf("depth on the allocating cpu = %d, want 0", depth)
	}
	if rec := mustRecord(t, g, handle); rec.CPU != 1 {
		t.Fatalf("record cpu = %d, want the freeing cpu", rec.CPU)
	}
	if moved, err := g.Drain("small", 0, 20); err != nil || moved != 0 {
		t.Fatalf("drain on the allocating cpu = %d/%v, want nothing", moved, err)
	}
	if moved, err := g.Drain("small", 1, 20); err != nil || moved != 1 {
		t.Fatalf("drain on the freeing cpu = %d/%v, want one object", moved, err)
	}
}

func TestDrainCooldownGate(t *testing.T) {
	cfg := baseQuarantineConfig()
	cfg.Classes[0].PerCPUWatermark = 10
	g := impl.NewSlabQuarantineGate(cfg)
	handle := mustAlloc(t, g, "small", 0)
	mustFree(t, g, handle, 0, "alloc.c:101", 10)
	if moved, err := g.Drain("small", 0, 14); err != nil || moved != 0 {
		t.Fatalf("drain before the cooldown = %d/%v, want nothing", moved, err)
	}
	if moved, err := g.Drain("small", 0, 15); err != nil || moved != 1 {
		t.Fatalf("drain at the cooldown = %d/%v, want one object", moved, err)
	}
}

func TestSnapshotRestorePreservesQueues(t *testing.T) {
	cfg := baseQuarantineConfig()
	cfg.Classes[0].PerCPUWatermark = 10
	cfg.Classes[0].DrainBatch = 2
	g := impl.NewSlabQuarantineGate(cfg)
	first := mustAlloc(t, g, "small", 0)
	second := mustAlloc(t, g, "small", 0)
	mustFree(t, g, first, 0, "alloc.c:111", 10)
	mustFree(t, g, second, 0, "alloc.c:112", 11)
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewSlabQuarantineGate(baseQuarantineConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if depth := restored.QuarantineDepth("small", 0); depth != 2 {
		t.Fatalf("restored depth = %d, want 2", depth)
	}
	if rec := mustRecord(t, restored, first); rec.State != impl.ObjectQuarantined || rec.ReleaseSeq != 1 {
		t.Fatalf("restored first record = %+v, want the original release", rec)
	}
	if rec := mustRecord(t, restored, second); rec.ReleaseSeq != 1 {
		t.Fatalf("restored second record = %+v, want its release sequence", rec)
	}
	if moved, err := restored.Drain("small", 0, 15); err != nil || moved != 2 {
		t.Fatalf("restored drain = %d/%v, want both objects", moved, err)
	}
	if got := mustAlloc(t, restored, "small", 0); got != first {
		t.Fatalf("first allocation after restore = %d, want %d", got, first)
	}
	if got := mustAlloc(t, restored, "small", 0); got != second {
		t.Fatalf("second allocation after restore = %d, want %d", got, second)
	}
}

func TestRestoreRejectsBadSnapshot(t *testing.T) {
	g := newQuarantineGate()
	handle := mustAlloc(t, g, "small", 0)
	mustFree(t, g, handle, 0, "alloc.c:121", 10)
	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage restore error = %v, want ErrBadSnapshot", err)
	}
	if depth := g.QuarantineDepth("small", 0); depth != 1 {
		t.Fatalf("depth after bad restore = %d, want 1", depth)
	}
	if err := g.Free(handle, 0, "alloc.c:122", 12); !errors.Is(err, impl.ErrDoubleFree) {
		t.Fatalf("double free after bad restore error = %v, want ErrDoubleFree", err)
	}
}

func TestStatsCounters(t *testing.T) {
	cfg := baseQuarantineConfig()
	cfg.Classes[0].PerCPUWatermark = 1
	cfg.Classes[0].DrainBatch = 1
	g := impl.NewSlabQuarantineGate(cfg)
	first := mustAlloc(t, g, "small", 0)
	second := mustAlloc(t, g, "small", 0)
	mustFree(t, g, first, 0, "alloc.c:131", 10)
	if moved, err := g.Drain("small", 0, 10); err != nil || moved != 1 {
		t.Fatalf("drain = %d/%v, want one object", moved, err)
	}
	if got := mustAlloc(t, g, "small", 0); got != first {
		t.Fatalf("reused handle = %d, want %d", got, first)
	}
	if second == 0 {
		t.Fatalf("second handle is zero")
	}
	stats := g.Stats()
	if stats.Live != 2 || stats.Quarantined != 0 || stats.Free != 0 {
		t.Fatalf("state stats = %+v, want two live objects", stats)
	}
	if stats.Allocs != 3 || stats.Frees != 1 || stats.Drains != 1 || stats.Returned != 1 {
		t.Fatalf("counter stats = %+v, want three allocations and one drained release", stats)
	}
}

func TestRecordsOrderAndReportLookup(t *testing.T) {
	g := newQuarantineGate()
	first := mustAlloc(t, g, "small", 0)
	second := mustAlloc(t, g, "large", 1)
	third := mustAlloc(t, g, "small", 0)
	records := g.Records()
	if len(records) != 3 || records[0].Handle != first || records[1].Handle != second || records[2].Handle != third {
		t.Fatalf("records = %+v, want handle order", records)
	}
	if reports := g.Reports(); len(reports) != 0 {
		t.Fatalf("reports before any double free = %+v, want none", reports)
	}
	if err := g.Free(9999, 0, "alloc.c:141", 1); !errors.Is(err, impl.ErrObjectNotFound) {
		t.Fatalf("unknown handle error = %v, want ErrObjectNotFound", err)
	}
	if err := g.Free(second, 0, "   ", 2); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank callsite error = %v, want ErrInvalidRequest", err)
	}
	mustFree(t, g, first, 0, "alloc.c:11", 10)
	if err := g.Free(first, 0, "alloc.c:22", 11); !errors.Is(err, impl.ErrDoubleFree) {
		t.Fatalf("double free error = %v, want ErrDoubleFree", err)
	}
	if reports := g.Reports(); len(reports) != 1 {
		t.Fatalf("reports = %+v, want one double free report", reports)
	}
	report, ok := g.Report(first)
	if !ok || report.FirstCallsite != "alloc.c:11" || report.SecondCallsite != "alloc.c:22" {
		t.Fatalf("report = %+v/%v, want both callsites", report, ok)
	}
}
