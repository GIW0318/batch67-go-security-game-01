package task

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-safety-sys-11"
)

// sqzTargetConfig mirrors the acceptance numbers from the task statement:
// per-CPU watermark 8, global quarantine ceiling 64, generous cooldown so the
// target-one window never overlaps a cooldown expiry.
func sqzTargetConfig() impl.GateConfig {
	return impl.GateConfig{
		Classes: []impl.SizeClass{
			{Name: "slab", Size: 64, PerCPUWatermark: 8, DrainBatch: 8},
			{Name: "cache", Size: 128, PerCPUWatermark: 8, DrainBatch: 4},
		},
		CPUs:                  8,
		GlobalQuarantineLimit: 64,
		CooldownTicks:         1000,
	}
}

func sqzClassName(i int) string {
	if i%2 == 0 {
		return "slab"
	}
	return "cache"
}

// TestSQZTargetOneCooldownProtection1000 is the literal target-one protocol:
// release a bounded set, then perform 1000 allocations strictly inside the
// cooldown window; zero released addresses may be handed out again.
func TestSQZTargetOneCooldownProtection1000(t *testing.T) {
	const releasedCount = 64
	const allocOperations = 1000

	for round := 0; round < 5; round++ {
		g := impl.NewSlabQuarantineGate(sqzTargetConfig())
		released := make([]uint64, 0, releasedCount)
		releasedSet := make(map[uint64]struct{}, releasedCount)

		for i := 0; i < releasedCount; i++ {
			handle, err := g.Alloc("slab", i%8)
			if err != nil {
				t.Fatalf("round %d alloc %d: %v", round, i, err)
			}
			released = append(released, handle)
			releasedSet[handle] = struct{}{}
		}

		// Release across processors with a balanced cross-CPU mapping so the
		// freeing-CPU attribution is exercised rather than the alloc CPU.
		for i, handle := range released {
			freeCPU := (i*3 + 1) % 8
			if err := g.Free(handle, freeCPU, fmt.Sprintf("sqz/release-r%d:%d", round, i), 100); err != nil {
				t.Fatalf("round %d free %d handle %d: %v", round, i, handle, err)
			}
		}

		if depth := g.Stats().Quarantined; depth != releasedCount {
			t.Fatalf("round %d quarantined = %d, want %d", round, depth, releasedCount)
		}

		reusedBlocks := 0
		for i := 0; i < allocOperations; i++ {
			handle, err := g.Alloc("slab", i%8)
			if err != nil {
				t.Fatalf("round %d allocation op %d failed: %v", round, i, err)
			}
			if _, hit := releasedSet[handle]; hit {
				reusedBlocks++
			}
		}

		if reusedBlocks != 0 {
			t.Fatalf("target one violated: %d of %d cooldown-window allocations reused a released block (threshold 0)", reusedBlocks, allocOperations)
		}

		for handle := range releasedSet {
			rec, ok := g.Record(handle)
			if !ok {
				t.Fatalf("round %d record %d missing", round, handle)
			}
			if rec.State != impl.ObjectQuarantined {
				t.Fatalf("round %d handle %d state = %q, want quarantined", round, handle, rec.State)
			}
		}
	}
}

// TestSQZTargetOneBelowWatermarkSameGuarantee repeats the metric with queues
// well under the per-CPU watermark (cooldown-only path, no watermark drain).
func TestSQZTargetOneBelowWatermarkSameGuarantee(t *testing.T) {
	cfg := sqzTargetConfig()
	cfg.CooldownTicks = 500
	g := impl.NewSlabQuarantineGate(cfg)

	const releasedCount = 32
	releasedSet := make(map[uint64]struct{}, releasedCount)
	for i := 0; i < releasedCount; i++ {
		handle, err := g.Alloc(sqzClassName(i), i%8)
		if err != nil {
			t.Fatal(err)
		}
		releasedSet[handle] = struct{}{}
		freeCPU := (i*5 + 2) % 8
		if err := g.Free(handle, freeCPU, fmt.Sprintf("sqz/below:%d", i), 0); err != nil {
			t.Fatal(err)
		}
		if depth := g.QuarantineDepth(sqzClassName(i), freeCPU); depth > 4 {
			t.Fatalf("unexpected queue depth %d for %s cpu %d", depth, sqzClassName(i), freeCPU)
		}
	}

	reused := 0
	for i := 0; i < 1000; i++ {
		handle, err := g.Alloc(sqzClassName(i), i%8)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := releasedSet[handle]; ok {
			reused++
		}
	}
	if reused != 0 {
		t.Fatalf("below-watermark cooldown reuse = %d, want 0", reused)
	}
}

// TestSQZCooldownBoundaryTiming proves protection is time-bounded: before the
// cooldown the queue is withheld; at the boundary the batch returns and the
// handle is reusable, so the gate is not permanently leaking objects.
func TestSQZCooldownBoundaryTiming(t *testing.T) {
	cfg := sqzTargetConfig()
	cfg.Classes[0].PerCPUWatermark = 10
	cfg.Classes[0].DrainBatch = 1
	cfg.CooldownTicks = 5
	g := impl.NewSlabQuarantineGate(cfg)

	handle, err := g.Alloc("slab", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Free(handle, 0, "sqz/cd-boundary", 10); err != nil {
		t.Fatal(err)
	}
	if moved, err := g.Drain("slab", 0, 14); err != nil || moved != 0 {
		t.Fatalf("drain at 14 = (%d,%v), want (0,nil)", moved, err)
	}
	if rec, _ := g.Record(handle); rec.State != impl.ObjectQuarantined {
		t.Fatalf("state before boundary = %q, want quarantined", rec.State)
	}
	if moved, err := g.Drain("slab", 0, 15); err != nil || moved != 1 {
		t.Fatalf("drain at 15 = (%d,%v), want (1,nil)", moved, err)
	}
	if rec, _ := g.Record(handle); rec.State != impl.ObjectFree {
		t.Fatalf("state after boundary = %q, want free", rec.State)
	}
	if reused, err := g.Alloc("slab", 0); err != nil || reused != handle {
		t.Fatalf("post-cooldown alloc = (%d,%v), want %d", reused, err, handle)
	}
}

// TestSQZWatermarkEightBatch pins the acceptance watermark value 8: reaching
// it returns a full batch even at the same tick (watermark path).
func TestSQZWatermarkEightBatch(t *testing.T) {
	cfg := sqzTargetConfig()
	g := impl.NewSlabQuarantineGate(cfg)

	handles := make([]uint64, 8)
	for i := range handles {
		h, err := g.Alloc("slab", 3)
		if err != nil {
			t.Fatal(err)
		}
		handles[i] = h
		if err := g.Free(h, 3, fmt.Sprintf("sqz/wm8:%d", i), 0); err != nil {
			t.Fatal(err)
		}
	}
	if depth := g.QuarantineDepth("slab", 3); depth != 8 {
		t.Fatalf("depth = %d, want 8 at watermark", depth)
	}
	if moved, err := g.Drain("slab", 3, 0); err != nil || moved != 8 {
		t.Fatalf("watermark drain = (%d,%v), want 8", moved, err)
	}
	if depth := g.QuarantineDepth("slab", 3); depth != 0 {
		t.Fatalf("depth after drain = %d, want 0", depth)
	}
	for i, want := range handles {
		got, err := g.Alloc("slab", 3)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("FIFO reuse position %d = handle %d, want %d", i, got, want)
		}
	}
}

// TestSQZTargetTwoGlobalCap64 is the literal target-two protocol: a flood far
// above 64 entries must never observe more than 64 global quarantine entries,
// forced oldest returns keep the cap, and every object is eventually
// reclaimable exactly once (no leak, no loss, no duplicate handout).
func TestSQZTargetTwoGlobalCap64(t *testing.T) {
	const objectCount = 600

	for round := 0; round < 4; round++ {
		g := impl.NewSlabQuarantineGate(sqzTargetConfig())

		type released struct {
			handle  uint64
			class   string
			freeCPU int
		}
		releases := make([]released, 0, objectCount)
		returnCount := make(map[string]int)

		for i := 0; i < objectCount; i++ {
			class := sqzClassName(i)
			allocCPU := i % 8
			handle, err := g.Alloc(class, allocCPU)
			if err != nil {
				t.Fatalf("round %d alloc %d: %v", round, i, err)
			}
			freeCPU := (i*5 + 2) % 8
			releases = append(releases, released{handle: handle, class: class, freeCPU: freeCPU})
			returnCount[fmt.Sprintf("%s#%d", class, freeCPU)]++
		}

		peakQuarantined := 0
		for i, rel := range releases {
			if err := g.Free(rel.handle, rel.freeCPU, fmt.Sprintf("sqz/flood-r%d:%d", round, i), uint64(i%1000)); err != nil {
				t.Fatalf("round %d flood free %d: %v", round, i, err)
			}
			current := g.Stats().Quarantined
			if current > 64 {
				t.Fatalf("round %d global quarantine = %d after free %d, hard cap 64 exceeded", round, current, i)
			}
			if current > peakQuarantined {
				peakQuarantined = current
			}
		}
		if peakQuarantined != 64 {
			t.Fatalf("round %d peak quarantine = %d, want saturation at 64", round, peakQuarantined)
		}
		if stats := g.Stats(); stats.ForcedDrains == 0 || stats.Returned < objectCount-64 {
			t.Fatalf("round %d stats = %+v, want forced pressure returns", round, stats)
		}

		for {
			if moved := g.Pressure(); moved == 0 {
				break
			}
		}
		if q := g.Stats().Quarantined; q != 0 {
			t.Fatalf("round %d quarantine after pressure flush = %d, want 0", round, q)
		}

		reclaimed := make(map[uint64]struct{}, objectCount)
		for classIndex := 0; classIndex < 2; classIndex++ {
			class := sqzClassName(classIndex)
			for cpu := 0; cpu < 8; cpu++ {
				key := fmt.Sprintf("%s#%d", class, cpu)
				for n := 0; n < returnCount[key]; n++ {
					handle, err := g.Alloc(class, cpu)
					if err != nil {
						t.Fatalf("round %d reclaim %s cpu %d #%d: %v", round, class, cpu, n, err)
					}
					if _, dup := reclaimed[handle]; dup {
						t.Fatalf("round %d handle %d handed out twice during reclaim", round, handle)
					}
					reclaimed[handle] = struct{}{}
				}
			}
		}
		if len(reclaimed) != objectCount {
			t.Fatalf("round %d reclaimed distinct handles = %d, want %d", round, len(reclaimed), objectCount)
		}
		for _, rel := range releases {
			if _, ok := reclaimed[rel.handle]; !ok {
				t.Fatalf("round %d handle %d (%s/cpu%d) lost after pressure cycle", round, rel.handle, rel.class, rel.freeCPU)
			}
		}
		if records := g.Records(); len(records) != objectCount {
			t.Fatalf("round %d records = %d, want exactly %d objects (no minting during reclaim)", round, len(records), objectCount)
		}
	}
}

// TestSQZCrossCPUAccounting verifies the attribution root cause directly: a
// release on CPU 1 must land in the CPU-1 queue with CPU-1 watermark and
// cooldown accounting, leaving the allocating CPU-0 queue empty.
func TestSQZCrossCPUAccounting(t *testing.T) {
	cfg := sqzTargetConfig()
	cfg.Classes[0].PerCPUWatermark = 2
	cfg.Classes[0].DrainBatch = 1
	cfg.CooldownTicks = 5
	g := impl.NewSlabQuarantineGate(cfg)

	handle, err := g.Alloc("slab", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Free(handle, 1, "sqz/cross-cpu", 10); err != nil {
		t.Fatal(err)
	}
	if depth := g.QuarantineDepth("slab", 1); depth != 1 {
		t.Fatalf("freeing-cpu depth = %d, want 1", depth)
	}
	if depth := g.QuarantineDepth("slab", 0); depth != 0 {
		t.Fatalf("allocating-cpu depth = %d, want 0 (mis-attribution regression)", depth)
	}
	rec, ok := g.Record(handle)
	if !ok || rec.CPU != 1 || rec.ReleaseSeq != 1 {
		t.Fatalf("record = %+v ok=%v, want CPU=1 ReleaseSeq=1", rec, ok)
	}
	if moved, err := g.Drain("slab", 0, 20); err != nil || moved != 0 {
		t.Fatalf("drain on alloc cpu = (%d,%v), want (0,nil)", moved, err)
	}
	if moved, err := g.Drain("slab", 1, 14); err != nil || moved != 0 {
		t.Fatalf("drain before cooldown on free cpu = (%d,%v), want (0,nil)", moved, err)
	}
	if moved, err := g.Drain("slab", 1, 15); err != nil || moved != 1 {
		t.Fatalf("drain at cooldown on free cpu = (%d,%v), want (1,nil)", moved, err)
	}
}

// TestSQZConcurrentMixedLifecycle runs alloc/free/drain/pressure/read/snapshot
// traffic across many goroutines. It is the stability probe (run under -race
// repeatedly): no crash, no race, no deadlock, cap never observed above 64,
// and the gate never enters terminated state from balanced lifecycles.
func TestSQZConcurrentMixedLifecycle(t *testing.T) {
	const workers = 16
	const rounds = 120

	g := impl.NewSlabQuarantineGate(sqzTargetConfig())
	var failures atomic.Int64
	var maxQuarantined atomic.Int64
	var maxDepth atomic.Int64

	stopReapers := make(chan struct{})
	var reaperWG sync.WaitGroup
	for r := 0; r < 2; r++ {
		reaperWG.Add(1)
		go func() {
			defer reaperWG.Done()
			for {
				select {
				case <-stopReapers:
					return
				default:
				}
				for classIndex := 0; classIndex < 2; classIndex++ {
					class := sqzClassName(classIndex)
					for cpu := 0; cpu < 8; cpu++ {
						if _, err := g.Drain(class, cpu, uint64(1_000_000+cpu)); err != nil {
							failures.Add(1)
							return
						}
						if d := g.QuarantineDepth(class, cpu); int64(d) > maxDepth.Load() {
							maxDepth.Store(int64(d))
						}
					}
				}
				if moved := g.Pressure(); moved < 0 {
					failures.Add(1)
				}
				runtime.Gosched()
			}
		}()
	}

	stopReaders := make(chan struct{})
	var readerWG sync.WaitGroup
	readerWG.Add(1)
	go func() {
		defer readerWG.Done()
		for {
			select {
			case <-stopReaders:
				return
			default:
			}
			_ = g.Records()
			_ = g.Reports()
			_ = g.Config()
			if data, err := g.Snapshot(); err != nil || len(data) == 0 {
				failures.Add(1)
				return
			}
			if q := g.Stats().Quarantined; int64(q) > maxQuarantined.Load() {
				maxQuarantined.Store(int64(q))
			}
			runtime.Gosched()
		}
	}()

	var workerWG sync.WaitGroup
	for w := 0; w < workers; w++ {
		workerWG.Add(1)
		go func(worker int) {
			defer workerWG.Done()
			cpu := worker % 8
			for i := 0; i < rounds; i++ {
				class := sqzClassName(worker + i)
				handle, err := g.Alloc(class, cpu)
				if err != nil {
					failures.Add(1)
					t.Errorf("worker %d alloc round %d: %v", worker, i, err)
					return
				}
				tick := uint64(i*7 + worker + 1)
				if err := g.Free(handle, cpu, fmt.Sprintf("sqz/conc-w%d-i%d", worker, i), tick); err != nil {
					failures.Add(1)
					t.Errorf("worker %d free round %d handle %d: %v", worker, i, handle, err)
					return
				}
				if i%11 == 0 {
					_ = g.Pressure()
				}
				if i%13 == 0 {
					_, _ = g.Drain(class, cpu, tick+1_000_000)
				}
			}
		}(w)
	}
	workerWG.Wait()
	close(stopReapers)
	close(stopReaders)
	reaperWG.Wait()
	readerWG.Wait()

	if failures.Load() != 0 {
		t.Fatalf("concurrent lifecycle reported %d failures", failures.Load())
	}
	if g.Terminated() {
		t.Fatal("balanced concurrent lifecycle terminated the gate (unexpected double free)")
	}
	if maxQ := maxQuarantined.Load(); maxQ > 64 {
		t.Fatalf("observed global quarantine peak %d > 64", maxQ)
	}

	// Final flush must drain every queue; the gate stays usable afterwards.
	for {
		if moved := g.Pressure(); moved == 0 {
			break
		}
	}
	if q := g.Stats().Quarantined; q != 0 {
		t.Fatalf("post-stress quarantine = %d, want 0", q)
	}
	if _, err := g.Alloc("slab", 0); err != nil {
		t.Fatalf("gate unusable after stress: %v", err)
	}
}

// TestSQZConcurrentDoubleFreeStorm hammers one freshly released handle from
// many goroutines: exactly one release succeeds, exactly one duplicate is
// recorded as ErrDoubleFree and the gate terminates; everything else is a
// safe rejection. Under -race this must not crash or deadlock.
func TestSQZConcurrentDoubleFreeStorm(t *testing.T) {
	for round := 0; round < 10; round++ {
		g := impl.NewSlabQuarantineGate(sqzTargetConfig())
		handle, err := g.Alloc("slab", 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := g.Free(handle, 0, "sqz/storm-first", 1); err != nil {
			t.Fatal(err)
		}

		const stormers = 32
		var wg sync.WaitGroup
		var doubleFrees, terminatedErrors, otherErrors atomic.Int64
		for i := 0; i < stormers; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				err := g.Free(handle, i%8, fmt.Sprintf("sqz/storm-dup-%d", i), uint64(i+2))
				switch {
				case err == nil:
					otherErrors.Add(1)
				case errors.Is(err, impl.ErrDoubleFree):
					doubleFrees.Add(1)
				case errors.Is(err, impl.ErrGateTerminated):
					terminatedErrors.Add(1)
				default:
					otherErrors.Add(1)
				}
			}(i)
		}
		wg.Wait()

		if otherErrors.Load() != 0 {
			t.Fatalf("round %d unexpected errors in storm: %d", round, otherErrors.Load())
		}
		if doubleFrees.Load() != 1 {
			t.Fatalf("round %d ErrDoubleFree count = %d, want exactly 1", round, doubleFrees.Load())
		}
		if !g.Terminated() {
			t.Fatalf("round %d gate not terminated after storm", round)
		}
		reports := g.Reports()
		if len(reports) != 1 || reports[0].Handle != handle {
			t.Fatalf("round %d reports = %+v, want exactly one report for %d", round, reports, handle)
		}
		if stats := g.Stats(); stats.DoubleFrees != 1 {
			t.Fatalf("round %d DoubleFrees counter = %d, want 1", round, stats.DoubleFrees)
		}
		if depth := g.QuarantineDepth("slab", 0); depth != 1 {
			t.Fatalf("round %d quarantine depth = %d, want first release preserved", round, depth)
		}
	}
}

// TestSQZBoundaryInputs covers null/empty configs, blank sites, out-of-range
// CPUs, unknown handles/classes and malformed snapshots.
func TestSQZBoundaryInputs(t *testing.T) {
	empty := impl.NewSlabQuarantineGate(impl.GateConfig{})
	if _, err := empty.Alloc("anything", 0); !errors.Is(err, impl.ErrClassNotFound) {
		t.Fatalf("empty config alloc err = %v, want ErrClassNotFound", err)
	}
	if _, err := empty.Drain("anything", 0, 1); !errors.Is(err, impl.ErrClassNotFound) {
		t.Fatalf("empty config drain err = %v, want ErrClassNotFound", err)
	}
	if empty.QuarantineDepth("anything", 0) != 0 || empty.Pressure() != 0 {
		t.Fatal("empty gate queues/pressure must be zero")
	}
	if stats := empty.Stats(); stats != (impl.QuarantineStats{}) {
		t.Fatalf("empty stats = %+v, want zero value", stats)
	}
	if data, err := empty.Snapshot(); err != nil || len(data) == 0 {
		t.Fatalf("empty snapshot failed: %v", err)
	} else {
		restoredEmpty := impl.NewSlabQuarantineGate(impl.GateConfig{})
		if err := restoredEmpty.Restore(data); err != nil {
			t.Fatalf("restore empty snapshot: %v", err)
		}
	}

	g := impl.NewSlabQuarantineGate(sqzTargetConfig())
	handle, err := g.Alloc("slab", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Alloc("missing", 0); !errors.Is(err, impl.ErrClassNotFound) {
		t.Fatalf("unknown class = %v", err)
	}
	if _, err := g.Alloc("slab", -1); !errors.Is(err, impl.ErrCPURange) {
		t.Fatalf("negative cpu alloc = %v", err)
	}
	if _, err := g.Alloc("slab", 8); !errors.Is(err, impl.ErrCPURange) {
		t.Fatalf("cpu == CPUs alloc = %v", err)
	}
	if err := g.Free(999999, 0, "sqz/nope", 1); !errors.Is(err, impl.ErrObjectNotFound) {
		t.Fatalf("unknown handle free = %v", err)
	}
	for _, site := range []string{"", "   ", "\t\n"} {
		if err := g.Free(handle, 0, site, 1); !errors.Is(err, impl.ErrInvalidRequest) {
			t.Fatalf("blank callsite %q err = %v, want ErrInvalidRequest", site, err)
		}
	}
	if err := g.Free(handle, -1, "sqz/bad-cpu", 1); !errors.Is(err, impl.ErrCPURange) {
		t.Fatalf("negative cpu free = %v", err)
	}
	if err := g.Free(handle, 99, "sqz/bad-cpu", 1); !errors.Is(err, impl.ErrCPURange) {
		t.Fatalf("out-of-range cpu free = %v", err)
	}
	if rec, _ := g.Record(handle); rec.State != impl.ObjectLive {
		t.Fatalf("rejected frees must not change state, got %q", rec.State)
	}
	if _, err := g.Drain("missing", 0, 1); !errors.Is(err, impl.ErrClassNotFound) {
		t.Fatalf("drain unknown class = %v", err)
	}
	if _, err := g.Drain("slab", 8, 1); !errors.Is(err, impl.ErrCPURange) {
		t.Fatalf("drain bad cpu = %v", err)
	}

	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage restore = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore([]byte(`{"magic":"wrong","version":1}`)); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("wrong magic restore = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore([]byte(`{"magic":"gsb-batch67-go-safety-sys-11","version":1}`)); err != nil {
		t.Fatalf("valid header with empty state should restore cleanly or reject, got %v", err)
	}
	// The header-only document is structurally valid (empty gate); restore it.
	if depth := g.QuarantineDepth("slab", 0); depth != 0 {
		t.Fatalf("restore of empty snapshot replaced gate; depth=%d", depth)
	}
}

// TestSQZSnapshotOfTerminatedGate preserves the termination and reports.
func TestSQZSnapshotOfTerminatedGate(t *testing.T) {
	g := impl.NewSlabQuarantineGate(sqzTargetConfig())
	handle, err := g.Alloc("slab", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Free(handle, 0, "sqz/term-first", 10); err != nil {
		t.Fatal(err)
	}
	if err := g.Free(handle, 0, "sqz/term-second", 11); !errors.Is(err, impl.ErrDoubleFree) {
		t.Fatalf("double free = %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := impl.NewSlabQuarantineGate(impl.GateConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("restore terminated snapshot: %v", err)
	}
	if !restored.Terminated() {
		t.Fatal("restored gate should be terminated")
	}
	if _, err := restored.Alloc("slab", 0); !errors.Is(err, impl.ErrGateTerminated) {
		t.Fatalf("restored alloc = %v, want ErrGateTerminated", err)
	}
	report, ok := restored.Report(handle)
	if !ok || report.FirstCallsite != "sqz/term-first" || report.SecondCallsite != "sqz/term-second" {
		t.Fatalf("restored report = %+v ok=%v", report, ok)
	}
}

func BenchmarkSQZAllocFreeCycle(b *testing.B) {
	cfg := sqzTargetConfig()
	cfg.GlobalQuarantineLimit = 1_000_000
	g := impl.NewSlabQuarantineGate(cfg)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		handle, err := g.Alloc("slab", i%8)
		if err != nil {
			b.Fatal(err)
		}
		if err := g.Free(handle, i%8, "bench/cycle", uint64(i)); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSQZConcurrentMixed(b *testing.B) {
	g := impl.NewSlabQuarantineGate(sqzTargetConfig())
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			cpu := i % 8
			class := sqzClassName(i)
			handle, err := g.Alloc(class, cpu)
			if err != nil {
				b.Fatal(err)
			}
			if err := g.Free(handle, cpu, "bench/conc", uint64(i)); err != nil {
				b.Fatal(err)
			}
			if i%64 == 0 {
				_ = g.Pressure()
			}
			i++
		}
	})
}
