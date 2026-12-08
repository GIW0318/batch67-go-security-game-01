package task

import (
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-safety-sys-03"
)

func TestConcurrentMixedIsolation200K(t *testing.T) {
	const (
		workers = 16
		calls   = 200000
	)
	g := impl.NewCapsicumRightsGate(impl.ModeConfig{
		MaxDescriptors: 256,
		MaxChainDepth:  64,
		MaxViolations:  200000,
	})
	const rootBase = 100
	const roots = 16
	for i := 0; i < roots; i++ {
		if err := g.RegisterDescriptor(rootBase+i, impl.RightRead); err != nil {
			t.Fatalf("register root %d: %v", rootBase+i, err)
		}
	}
	if err := g.Enter(); err != nil {
		t.Fatalf("enter: %v", err)
	}

	var nextFD atomic.Int64
	nextFD.Store(1000)
	var acceptedGlobal atomic.Int64
	var acceptedExpansion atomic.Int64
	var unexpected atomic.Int64

	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			root := rootBase + worker%roots
			for i := 0; i < calls/workers; i++ {
				switch (i + worker) % 8 {
				case 0:
					if err := g.RequestGlobal("/etc/passwd"); err == nil {
						acceptedGlobal.Add(1)
					} else if !errors.Is(err, impl.ErrGlobalNamespaceBlocked) {
						unexpected.Add(1)
					}
				case 1:
					if err := g.LimitDescriptor(root, impl.RightRead|impl.RightWrite); err == nil {
						acceptedExpansion.Add(1)
					} else if !errors.Is(err, impl.ErrRightsExpansion) {
						unexpected.Add(1)
					}
				case 2:
					fd := int(nextFD.Add(1))
					if _, err := g.DeriveDescriptor(root, fd, impl.RightRead|impl.RightWrite); err == nil {
						acceptedExpansion.Add(1)
					} else if !errors.Is(err, impl.ErrRightsExpansion) {
						unexpected.Add(1)
					}
				case 3:
					fd := int(nextFD.Add(1))
					if _, err := g.TransferDescriptor(root, fd, impl.RightRead|impl.RightWrite); err == nil {
						acceptedExpansion.Add(1)
					} else if !errors.Is(err, impl.ErrRightsExpansion) {
						unexpected.Add(1)
					}
				case 4:
					rights, ok := g.RightsOf(root)
					if !ok || rights != impl.RightRead {
						unexpected.Add(1)
					}
				case 5:
					if err := g.Enter(); !errors.Is(err, impl.ErrAlreadyEntered) {
						unexpected.Add(1)
					}
				case 6:
					if err := g.LimitDescriptor(root, impl.RightRead); err != nil {
						unexpected.Add(1)
					}
				case 7:
					child, err := g.Fork()
					if err != nil {
						unexpected.Add(1)
						continue
					}
					if !child.Entered() || child.Generation() != g.Generation() {
						unexpected.Add(1)
					}
					if err := child.RequestGlobal("tmp"); !errors.Is(err, impl.ErrGlobalNamespaceBlocked) {
						unexpected.Add(1)
					}
					if rights, ok := child.RightsOf(root); !ok || rights != impl.RightRead {
						unexpected.Add(1)
					}
				}
			}
		}(worker)
	}
	wg.Wait()

	if acceptedGlobal.Load() != 0 || acceptedExpansion.Load() != 0 || unexpected.Load() != 0 {
		t.Fatalf("accepted global=%d accepted expansion=%d unexpected=%d",
			acceptedGlobal.Load(), acceptedExpansion.Load(), unexpected.Load())
	}
	stats := g.Stats()
	if stats.GlobalBlocked != 25000 ||
		stats.Violations != 100000 ||
		stats.Forks != 25000 ||
		stats.Descriptors != roots ||
		stats.Terminated {
		t.Fatalf("stats after 200k mixed calls = %+v", stats)
	}
}

func TestConcurrentDescriptorBudgetNeverExceedsMax(t *testing.T) {
	const (
		maxDescriptors = 32
		workers        = 64
	)
	g := impl.NewCapsicumRightsGate(impl.ModeConfig{
		MaxDescriptors: maxDescriptors,
		MaxChainDepth:  8,
		MaxViolations:  16,
	})
	var accepted atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(fd int) {
			defer wg.Done()
			if err := g.RegisterDescriptor(fd, impl.RightRead); err == nil {
				accepted.Add(1)
			} else if !errors.Is(err, impl.ErrDescriptorBudget) {
				t.Errorf("register %d: %v", fd, err)
			}
		}(i + 1)
	}
	wg.Wait()
	if accepted.Load() != maxDescriptors {
		t.Fatalf("accepted descriptors = %d, want %d", accepted.Load(), maxDescriptors)
	}
	if got := len(g.Descriptors()); got != maxDescriptors {
		t.Fatalf("descriptor count = %d, want %d", got, maxDescriptors)
	}
	if err := g.RegisterDescriptor(1000, impl.RightRead); !errors.Is(err, impl.ErrDescriptorBudget) {
		t.Fatalf("post-budget register error = %v", err)
	}
}

func TestChainDepthAndBoundaryBudgets(t *testing.T) {
	g := impl.NewCapsicumRightsGate(impl.ModeConfig{
		MaxDescriptors: 16,
		MaxChainDepth:  8,
		MaxViolations:  4,
	})
	if err := g.RegisterDescriptor(1, impl.RightRead); err != nil {
		t.Fatalf("register root: %v", err)
	}
	parent := 1
	for depth := 1; depth <= 8; depth++ {
		fd := parent + 1
		record, err := g.DeriveDescriptor(parent, fd, impl.RightRead)
		if err != nil {
			t.Fatalf("derive depth %d: %v", depth, err)
		}
		if record.ChainDepth != depth || record.SourceFD != parent {
			t.Fatalf("record at depth %d = %+v", depth, record)
		}
		parent = fd
	}
	if _, err := g.DeriveDescriptor(parent, parent+1, impl.RightRead); !errors.Is(err, impl.ErrChainDepth) {
		t.Fatalf("over-depth derive error = %v", err)
	}
	if got := len(g.Descriptors()); got != 9 {
		t.Fatalf("descriptor count after chain = %d, want 9", got)
	}

	zero := impl.NewCapsicumRightsGate(impl.ModeConfig{MaxDescriptors: 0, MaxChainDepth: 0, MaxViolations: 0})
	if err := zero.RegisterDescriptor(1, impl.RightRead); !errors.Is(err, impl.ErrDescriptorBudget) {
		t.Fatalf("zero descriptor budget error = %v", err)
	}
	if err := zero.Enter(); err != nil {
		t.Fatalf("zero-config enter: %v", err)
	}
	if err := zero.RequestGlobal("x"); !errors.Is(err, impl.ErrGlobalNamespaceBlocked) {
		t.Fatalf("zero violation budget lookup error = %v", err)
	}
	if !zero.Stats().Terminated {
		t.Fatal("zero violation budget did not fail closed")
	}
}

func TestRepeatedRightsExpansionTerminates(t *testing.T) {
	g := impl.NewCapsicumRightsGate(impl.ModeConfig{
		MaxDescriptors: 8,
		MaxChainDepth:  4,
		MaxViolations:  2,
	})
	if err := g.RegisterDescriptor(5, impl.RightRead); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := g.Enter(); err != nil {
		t.Fatalf("enter: %v", err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		err := g.LimitDescriptor(5, impl.RightRead|impl.RightWrite)
		if !errors.Is(err, impl.ErrRightsExpansion) {
			t.Fatalf("attempt %d error = %v", attempt, err)
		}
	}
	if stats := g.Stats(); stats.Violations != 2 || !stats.Terminated {
		t.Fatalf("stats after repeated expansion = %+v", stats)
	}
	if err := g.LimitDescriptor(5, impl.RightRead|impl.RightWrite); !errors.Is(err, impl.ErrProcessTerminated) {
		t.Fatalf("post-termination expansion error = %v", err)
	}
	if rights, ok := g.RightsOf(5); !ok || rights != impl.RightRead {
		t.Fatalf("rights after rejected expansions = %v/%v", rights, ok)
	}
}

func TestRestoreRejectsTamperedSnapshotAtomically(t *testing.T) {
	g := defaultGate()
	if err := g.RegisterDescriptor(7, impl.RightRead); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := g.Enter(); err != nil {
		t.Fatalf("enter: %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	stats := raw["stats"].(map[string]any)
	stats["Descriptors"] = float64(2)
	tampered, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("encode tampered snapshot: %v", err)
	}
	before := g.Stats()
	if err := g.Restore(tampered); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("tampered restore error = %v", err)
	}
	if after := g.Stats(); after != before {
		t.Fatalf("state changed after rejected restore: before=%+v after=%+v", before, after)
	}
	if err := g.Restore([]byte("null")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("null restore error = %v", err)
	}
}

func BenchmarkConstantTimeLookup(b *testing.B) {
	for _, size := range []int{1, 1024} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			g := impl.NewCapsicumRightsGate(impl.ModeConfig{
				MaxDescriptors: size,
				MaxChainDepth:  8,
				MaxViolations:  8,
			})
			for fd := 1; fd <= size; fd++ {
				if err := g.RegisterDescriptor(fd, impl.RightRead); err != nil {
					b.Fatal(err)
				}
			}
			b.ResetTimer()
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, ok := g.RightsOf(1); !ok {
					b.Fatal("descriptor disappeared")
				}
			}
		})
	}
}

func BenchmarkEnteredDecision(b *testing.B) {
	g := defaultGate()
	if err := g.Enter(); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if !g.Entered() {
			b.Fatal("capability mode was lost")
		}
	}
}

func FuzzRestoreNeverPanicsOrViolatesBudgets(f *testing.F) {
	g := defaultGate()
	if err := g.RegisterDescriptor(3, impl.RightRead); err != nil {
		f.Fatal(err)
	}
	if err := g.Enter(); err != nil {
		f.Fatal(err)
	}
	snapshot, err := g.Snapshot()
	if err != nil {
		f.Fatal(err)
	}
	f.Add(snapshot)
	f.Add([]byte{})
	f.Add([]byte("null"))
	f.Add([]byte(`{"magic":"capsicum-rights-gate","version":1}`))

	f.Fuzz(func(t *testing.T, data []byte) {
		restored := impl.NewCapsicumRightsGate(impl.ModeConfig{})
		if err := restored.Restore(data); err != nil {
			if !errors.Is(err, impl.ErrBadSnapshot) {
				t.Fatalf("restore error = %v, want ErrBadSnapshot", err)
			}
			return
		}
		cfg := restored.Config()
		records := restored.Descriptors()
		stats := restored.Stats()
		if len(records) > cfg.MaxDescriptors {
			t.Fatalf("restored %d descriptors over budget %d", len(records), cfg.MaxDescriptors)
		}
		for _, record := range records {
			if record.ChainDepth > cfg.MaxChainDepth {
				t.Fatalf("restored chain depth %d over budget %d", record.ChainDepth, cfg.MaxChainDepth)
			}
		}
		if stats.Descriptors != len(records) {
			t.Fatalf("stats descriptors = %d, want %d", stats.Descriptors, len(records))
		}
	})
}
