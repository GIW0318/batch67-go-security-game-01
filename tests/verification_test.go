package task

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-safety-sys-12"
)

func verificationConfig() impl.GateConfig {
	return impl.GateConfig{
		MaxPolicyEntries:   1024,
		MaxFaultInjections: 4096,
		MaxUnknownMsr:      4096,
		MaxVms:             8,
	}
}

func TestVerificationUnauthorizedAccessNeverPassesThrough(t *testing.T) {
	g := newGateWith(verificationConfig())
	visible := impl.CpuidValue{Eax: ^uint64(0), Ebx: ^uint64(0), Ecx: ^uint64(0), Edx: ^uint64(0)}
	entries := []impl.CpuidEntry{
		{Leaf: 0x7, Subleaf: 0, Value: visible, ClearMask: ^uint64(0), Action: impl.ActionMask},
		passEntry(0x1, 0, impl.CpuidValue{Eax: 0x1234}),
	}
	ranges := []impl.MsrRange{
		{Start: 0x100, End: 0x1ff, ReadAction: impl.ActionFault, WriteAction: impl.ActionFault},
		passRange(0x200, 0x20f, 0x55),
	}
	mustPublish(t, g, entries, ranges)
	mustStart(t, g, "vm-a")

	for i := 0; i < 1000; i++ {
		got, err := g.QueryCpuid("vm-a", 0x7, 0)
		if err != nil {
			t.Fatalf("query %d on masked leaf failed: %v", i, err)
		}
		if got != (impl.CpuidValue{}) {
			t.Fatalf("query %d leaked hidden feature bits: %+v", i, got)
		}
	}
	for i := 0; i < 1000; i++ {
		value, err := g.ReadMsr("vm-a", 0x180)
		if !errors.Is(err, impl.ErrMsrFault) || value != 0 {
			t.Fatalf("denied MSR read %d = %#x/%v, want zero with ErrMsrFault", i, value, err)
		}
	}
	for i := 0; i < 1000; i++ {
		value, err := g.ReadMsr("vm-a", 0x9000)
		if !errors.Is(err, impl.ErrMsrFault) || value != 0 {
			t.Fatalf("unknown MSR read %d = %#x/%v, want zero with ErrMsrFault", i, value, err)
		}
	}
	for i := 0; i < 1000; i++ {
		value, err := g.QueryCpuid("vm-a", 0xffffffff, 0)
		if !errors.Is(err, impl.ErrCpuidFault) || value != (impl.CpuidValue{}) {
			t.Fatalf("unknown CPUID %d = %+v/%v, want zero with ErrCpuidFault", i, value, err)
		}
	}
}

func TestVerificationConcurrentGenerationIsWholeAndStable(t *testing.T) {
	g := newGateWith(verificationConfig())
	const leaves = 256
	makeEntries := func(tag uint64) []impl.CpuidEntry {
		entries := make([]impl.CpuidEntry, 0, leaves)
		for i := 0; i < leaves; i++ {
			entries = append(entries, passEntry(uint32(i), 0, impl.CpuidValue{Eax: tag, Ebx: tag, Ecx: tag, Edx: tag}))
		}
		return entries
	}

	initial := mustPublish(t, g, makeEntries(1), []impl.MsrRange{passRange(0x100, 0x1ff, 0x1111)})
	_ = initial
	mustStart(t, g, "vm-a")

	var stop atomic.Bool
	var wg sync.WaitGroup
	var leaks atomic.Int64

	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(offset int) {
			defer wg.Done()
			for i := 0; !stop.Load(); i++ {
				leaf := uint32((i + offset) % leaves)
				value, err := g.QueryCpuid("vm-a", leaf, 0)
				if err != nil {
					if !errors.Is(err, impl.ErrVmStopped) {
						leaks.Add(1)
					}
					continue
				}
				if value.Eax == 0 || value.Ebx != value.Eax || value.Ecx != value.Eax || value.Edx != value.Eax {
					leaks.Add(1)
				}
				msr, err := g.ReadMsr("vm-a", 0x190)
				if err != nil || msr != 0x1111 {
					leaks.Add(1)
				}
			}
		}(worker)
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		for tag := uint64(2); !stop.Load(); tag++ {
			if _, err := g.PublishGeneration(makeEntries(tag), []impl.MsrRange{passRange(0x100, 0x1ff, 0x1111)}); err != nil {
				leaks.Add(1)
				return
			}
			if err := g.SwitchGeneration("vm-a"); err != nil && !errors.Is(err, impl.ErrVmStopped) {
				leaks.Add(1)
				return
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for !stop.Load() {
			data, err := g.Snapshot()
			if err != nil {
				leaks.Add(1)
				return
			}
			var target = impl.NewHypervisorCpuidMsrGate(verificationConfig())
			if err := target.Restore(data); err != nil {
				leaks.Add(1)
				return
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		var value uint64
		for !stop.Load() {
			value++
			if err := g.WriteMsr("vm-a", 0x180, value); err != nil && !errors.Is(err, impl.ErrVmStopped) {
				leaks.Add(1)
				return
			}
		}
	}()

	// Allow the publisher/switch loop to run long enough to exercise several
	// generation transitions while the readers keep sampling.
	for i := 0; i < 2000; i++ {
		if g.Stats().CpuidCalls > 10000 && g.Stats().Generations >= 16 {
			break
		}
	}
	stop.Store(true)
	wg.Wait()
	if leaks.Load() != 0 {
		t.Fatalf("concurrent policy samples observed %d mixed, zero, or unexpected results", leaks.Load())
	}
}

func TestVerificationEmptyAndBoundaryInputsAreFailClosed(t *testing.T) {
	g := newGateWith(verificationConfig())
	if err := g.StartVm(""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty StartVm error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.QueryCpuid("", 0, 0); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty QueryCpuid error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.ReadMsr("", 0); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty ReadMsr error = %v, want ErrInvalidRequest", err)
	}

	emptySnapshot, err := g.Snapshot()
	if err != nil {
		t.Fatalf("empty Snapshot failed: %v", err)
	}
	if err := impl.NewHypervisorCpuidMsrGate(verificationConfig()).Restore(emptySnapshot); err != nil {
		t.Fatalf("restore empty gate snapshot failed: %v", err)
	}
}

func BenchmarkVerificationCpuidDecision256(b *testing.B) {
	g := impl.NewHypervisorCpuidMsrGate(verificationConfig())
	entries := make([]impl.CpuidEntry, 0, 256)
	for i := 0; i < 256; i++ {
		entries = append(entries, passEntry(uint32(i), 0, impl.CpuidValue{Eax: uint64(i)}))
	}
	if _, err := g.PublishGeneration(entries, nil); err != nil {
		b.Fatal(err)
	}
	if err := g.StartVm("vm-bench"); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := g.QueryCpuid("vm-bench", uint32(i&255), 0); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkVerificationMsrDecision256(b *testing.B) {
	g := impl.NewHypervisorCpuidMsrGate(verificationConfig())
	ranges := make([]impl.MsrRange, 0, 256)
	for i := 0; i < 256; i++ {
		start := uint32(0x1000 + i*4)
		ranges = append(ranges, passRange(start, start+3, uint64(i)))
	}
	if _, err := g.PublishGeneration(nil, ranges); err != nil {
		b.Fatal(err)
	}
	if err := g.StartVm("vm-bench"); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := g.ReadMsr("vm-bench", uint32(0x1000+(i&255)*4)); err != nil {
			b.Fatal(err)
		}
	}
}
