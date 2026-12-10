package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-hsm-slot-allocation"
)

func testHSMConfig() impl.HSMConfig {
	return impl.HSMConfig{
		MaxSlots:        32,
		MaxHandles:      64,
		SlotReuseRounds: 2,
	}
}

func newHSM(t *testing.T, cfg impl.HSMConfig) *impl.HSMSlotAllocator {
	t.Helper()
	return impl.NewHSMSlotAllocator(cfg)
}

func allocateHSMSlot(t *testing.T, allocator *impl.HSMSlotAllocator, handleID string) impl.SlotLease {
	t.Helper()
	lease, err := allocator.Allocate(handleID)
	if err != nil {
		t.Fatalf("Allocate(%s): %v", handleID, err)
	}
	return lease
}

func releaseHSMHandle(t *testing.T, allocator *impl.HSMSlotAllocator, handleID string) impl.ReleaseReceipt {
	t.Helper()
	receipt, err := allocator.Release(handleID)
	if err != nil {
		t.Fatalf("Release(%s): %v", handleID, err)
	}
	return receipt
}

func beginHSMAllocation(t *testing.T, allocator *impl.HSMSlotAllocator, handleID string) impl.AllocationPlan {
	t.Helper()
	plan, err := allocator.BeginAllocation(handleID)
	if err != nil {
		t.Fatalf("BeginAllocation(%s): %v", handleID, err)
	}
	return plan
}

func commitHSMAllocation(t *testing.T, allocator *impl.HSMSlotAllocator, planID string) impl.AllocationReceipt {
	t.Helper()
	receipt, err := allocator.CommitAllocation(planID)
	if err != nil {
		t.Fatalf("CommitAllocation(%s): %v", planID, err)
	}
	return receipt
}

func TestNewHSMStartsEmpty(t *testing.T) {
	cfg := testHSMConfig()
	allocator := newHSM(t, cfg)
	if got := allocator.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := allocator.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := allocator.Round(); got != 0 {
		t.Fatalf("Round() = %d, want 0", got)
	}
	if got := allocator.SlotCount(); got != cfg.MaxSlots {
		t.Fatalf("SlotCount() = %d, want %d", got, cfg.MaxSlots)
	}
	if got := allocator.AllocatedCount(); got != 0 {
		t.Fatalf("AllocatedCount() = %d, want 0", got)
	}
	if got := allocator.FreeCount(); got != cfg.MaxSlots {
		t.Fatalf("FreeCount() = %d, want %d", got, cfg.MaxSlots)
	}
	if got := allocator.QuarantinedCount(); got != 0 {
		t.Fatalf("QuarantinedCount() = %d, want 0", got)
	}
	if got := allocator.PendingReclaim(); got != 0 {
		t.Fatalf("PendingReclaim() = %d, want 0", got)
	}
	if got := allocator.PendingPlans(); got != 0 {
		t.Fatalf("PendingPlans() = %d, want 0", got)
	}
	slot, ok := allocator.Slot(1)
	if !ok || slot.State != impl.SlotFree || slot.HandleID != "" {
		t.Fatalf("Slot(1) = %+v/%v, want a free slot", slot, ok)
	}
	if _, ok := allocator.Slot(0); ok {
		t.Fatal("Slot(0) succeeded, want an out-of-range rejection")
	}
	if _, ok := allocator.Slot(cfg.MaxSlots + 1); ok {
		t.Fatal("Slot beyond MaxSlots succeeded")
	}
	if got := allocator.Slots(); len(got) != cfg.MaxSlots {
		t.Fatalf("Slots() has %d entries, want %d", len(got), cfg.MaxSlots)
	}
	if got := allocator.SlotsByState(impl.SlotFree); len(got) != cfg.MaxSlots {
		t.Fatalf("SlotsByState(free) = %d, want %d", len(got), cfg.MaxSlots)
	}
	if got := allocator.Handles(); len(got) != 0 {
		t.Fatalf("Handles() = %+v, want none", got)
	}
	if got := allocator.HandlesByState(impl.HandleActive); len(got) != 0 {
		t.Fatalf("HandlesByState(active) = %+v, want none", got)
	}
	stats := allocator.Stats()
	if stats.Slots != cfg.MaxSlots || stats.Free != cfg.MaxSlots || stats.Handles != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want a free allocator at generation 1", stats)
	}
	allocateHSMSlot(t, allocator, "handle-1")
}

func TestConfigureHSMBoundsAdvancesGeneration(t *testing.T) {
	cfg := testHSMConfig()
	allocator := newHSM(t, cfg)
	wider := cfg
	wider.MaxSlots = 40
	wider.MaxHandles = 80
	wider.SlotReuseRounds = 3
	if err := allocator.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := allocator.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := allocator.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
	if got := allocator.SlotCount(); got != wider.MaxSlots {
		t.Fatalf("SlotCount() = %d, want %d", got, wider.MaxSlots)
	}
	if got := allocator.FreeCount(); got != wider.MaxSlots {
		t.Fatalf("FreeCount() = %d, want %d", got, wider.MaxSlots)
	}
}

func TestConfigureRejectsInvalidHSMBounds(t *testing.T) {
	cfg := testHSMConfig()
	allocator := newHSM(t, cfg)
	cases := []struct {
		name string
		cfg  impl.HSMConfig
	}{
		{"zero slots", impl.HSMConfig{MaxSlots: 0, MaxHandles: 2, SlotReuseRounds: 2}},
		{"negative handles", impl.HSMConfig{MaxSlots: 2, MaxHandles: -1, SlotReuseRounds: 2}},
		{"zero rounds", impl.HSMConfig{MaxSlots: 2, MaxHandles: 2, SlotReuseRounds: 0}},
		{"negative slots", impl.HSMConfig{MaxSlots: -4, MaxHandles: 2, SlotReuseRounds: 2}},
	}
	for _, testCase := range cases {
		if err := allocator.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := allocator.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := allocator.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxHandles = 96
	if err := allocator.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := allocator.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestAllocateHSMFirstSlot(t *testing.T) {
	allocator := newHSM(t, testHSMConfig())
	lease := allocateHSMSlot(t, allocator, "handle-1")
	if lease.HandleID != "handle-1" || lease.SlotID != 1 {
		t.Fatalf("Allocate = %+v, want handle-1 in slot 1", lease)
	}
	if lease.Round != 0 || lease.Revision != 1 || lease.Generation != 1 {
		t.Fatalf("Allocate = %+v, want round 0 at revision 1 and generation 1", lease)
	}
	handle, ok := allocator.Handle("handle-1")
	if !ok || handle.State != impl.HandleActive || handle.SlotID != 1 || handle.Revision != 1 {
		t.Fatalf("Handle(handle-1) = %+v/%v, want an active handle in slot 1", handle, ok)
	}
	slot, ok := allocator.Slot(1)
	if !ok || slot.State != impl.SlotAllocated || slot.HandleID != "handle-1" {
		t.Fatalf("Slot(1) = %+v/%v, want an allocated slot for handle-1", slot, ok)
	}
	if got := allocator.FreeCount(); got != 31 {
		t.Fatalf("FreeCount() = %d, want 31", got)
	}
	if got := allocator.AllocatedCount(); got != 1 {
		t.Fatalf("AllocatedCount() = %d, want 1", got)
	}
	stats := allocator.Stats()
	if stats.Allocated != 1 || stats.Handles != 1 || stats.Active != 1 || stats.Allocations != 1 {
		t.Fatalf("Stats() = %+v, want one allocation", stats)
	}
}

func TestAllocateHSMSequentialSlots(t *testing.T) {
	allocator := newHSM(t, testHSMConfig())
	first := allocateHSMSlot(t, allocator, "handle-1")
	second := allocateHSMSlot(t, allocator, "handle-2")
	third := allocateHSMSlot(t, allocator, "handle-3")
	if first.SlotID != 1 || second.SlotID != 2 || third.SlotID != 3 {
		t.Fatalf("slots = %d, %d, %d, want the lowest free slots 1, 2, 3", first.SlotID, second.SlotID, third.SlotID)
	}
	if got := allocator.AllocatedCount(); got != 3 {
		t.Fatalf("AllocatedCount() = %d, want 3", got)
	}
	if got := allocator.FreeCount(); got != 29 {
		t.Fatalf("FreeCount() = %d, want 29", got)
	}
	if got := allocator.SlotsByState(impl.SlotAllocated); len(got) != 3 {
		t.Fatalf("SlotsByState(allocated) has %d entries, want 3", len(got))
	}
	if got := allocator.HandlesByState(impl.HandleActive); len(got) != 3 {
		t.Fatalf("HandlesByState(active) has %d entries, want 3", len(got))
	}
	released := releaseHSMHandle(t, allocator, "handle-2")
	if released.SlotID != 2 || released.QuarantineRounds != 2 || released.Round != 0 || released.Revision != 4 {
		t.Fatalf("Release = %+v, want slot 2 quarantined for two rounds at revision 4", released)
	}
	slot, ok := allocator.Slot(2)
	if !ok || slot.State != impl.SlotQuarantined || slot.HandleID != "handle-2" {
		t.Fatalf("Slot(2) after release = %+v/%v, want a quarantined slot", slot, ok)
	}
	if got := allocator.FreeCount(); got != 28 {
		t.Fatalf("FreeCount() after release = %d, want 28", got)
	}
	if got := allocator.QuarantinedCount(); got != 1 {
		t.Fatalf("QuarantinedCount() = %d, want 1", got)
	}
	if got := allocator.PendingReclaim(); got != 1 {
		t.Fatalf("PendingReclaim() = %d, want 1", got)
	}
	handle, ok := allocator.Handle("handle-2")
	if !ok || handle.State != impl.HandleReleased || handle.SlotID != 2 {
		t.Fatalf("Handle(handle-2) = %+v/%v, want a released tombstone in slot 2", handle, ok)
	}
}

func TestTwoPhaseHSMAllocationCommits(t *testing.T) {
	allocator := newHSM(t, testHSMConfig())
	plan := beginHSMAllocation(t, allocator, "handle-1")
	if plan.HandleID != "handle-1" || plan.SlotID != 1 || plan.Revision != 0 {
		t.Fatalf("BeginAllocation = %+v, want slot 1 reserved at revision 0", plan)
	}
	if got := allocator.PendingPlans(); got != 1 {
		t.Fatalf("PendingPlans() = %d, want 1", got)
	}
	slot, ok := allocator.Slot(1)
	if !ok || slot.State != impl.SlotReserved || slot.HandleID != "" {
		t.Fatalf("Slot(1) while reserved = %+v/%v, want a reservation without a handle", slot, ok)
	}
	if got := allocator.FreeCount(); got != 31 {
		t.Fatalf("FreeCount() while reserved = %d, want 31", got)
	}
	receipt := commitHSMAllocation(t, allocator, plan.PlanID)
	if receipt.HandleID != "handle-1" || receipt.SlotID != 1 || receipt.Revision != 1 {
		t.Fatalf("CommitAllocation = %+v, want handle-1 in slot 1 at revision 1", receipt)
	}
	if got := allocator.PendingPlans(); got != 0 {
		t.Fatalf("PendingPlans() after commit = %d, want 0", got)
	}
	handle, ok := allocator.Handle("handle-1")
	if !ok || handle.State != impl.HandleActive || handle.SlotID != 1 {
		t.Fatalf("Handle(handle-1) after commit = %+v/%v, want an active handle", handle, ok)
	}
	slot, ok = allocator.Slot(1)
	if !ok || slot.State != impl.SlotAllocated || slot.HandleID != "handle-1" {
		t.Fatalf("Slot(1) after commit = %+v/%v, want an allocated slot", slot, ok)
	}
}

func TestAuditHSMAfterAllocateAndRelease(t *testing.T) {
	allocator := newHSM(t, testHSMConfig())
	allocateHSMSlot(t, allocator, "handle-1")
	allocateHSMSlot(t, allocator, "handle-2")
	releaseHSMHandle(t, allocator, "handle-2")
	audit, err := allocator.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Slots != 32 || audit.Handles != 2 {
		t.Fatalf("Audit = %+v, want 32 slots and two handles", audit)
	}
	if audit.Allocated != 1 || audit.Quarantined != 1 || audit.Reserved != 0 || audit.Free != 30 {
		t.Fatalf("Audit = %+v, want one allocated, one quarantined and 30 free slots", audit)
	}
	if audit.Inconsistent != 0 {
		t.Fatalf("Audit reports %d inconsistencies, want 0", audit.Inconsistent)
	}
	if audit.Generation != 1 {
		t.Fatalf("Audit generation = %d, want 1", audit.Generation)
	}
}

func TestAllocateHSMRejectsDuplicateAndInvalid(t *testing.T) {
	allocator := newHSM(t, testHSMConfig())
	if _, err := allocator.Allocate(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Allocate with an empty handle = %v, want ErrInvalidArgument", err)
	}
	first := allocateHSMSlot(t, allocator, "handle-1")
	if _, err := allocator.Allocate("handle-1"); !errors.Is(err, impl.ErrHandleActive) {
		t.Fatalf("duplicate Allocate = %v, want ErrHandleActive", err)
	}
	handle, ok := allocator.Handle("handle-1")
	if !ok || handle.State != impl.HandleActive || handle.SlotID != first.SlotID {
		t.Fatalf("Handle(handle-1) after a rejected duplicate = %+v/%v, want the accepted allocation", handle, ok)
	}
	if got := allocator.Stats().Rejected; got != 2 {
		t.Fatalf("Stats().Rejected = %d, want 2", got)
	}
}

func TestReleaseHSMRejectsUnknownAndReleased(t *testing.T) {
	allocator := newHSM(t, testHSMConfig())
	if _, err := allocator.Release("handle-9"); !errors.Is(err, impl.ErrHandleUnknown) {
		t.Fatalf("Release of an unknown handle = %v, want ErrHandleUnknown", err)
	}
	if _, err := allocator.Release(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Release of an empty handle = %v, want ErrInvalidArgument", err)
	}
	allocateHSMSlot(t, allocator, "handle-1")
	releaseHSMHandle(t, allocator, "handle-1")
	if _, err := allocator.Release("handle-1"); !errors.Is(err, impl.ErrHandleReleased) {
		t.Fatalf("repeated Release = %v, want ErrHandleReleased", err)
	}
	stats := allocator.Stats()
	if stats.Releases != 1 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want one release and three rejections", stats)
	}
}

func TestAllocateHSMRejectsQuarantinedHandle(t *testing.T) {
	allocator := newHSM(t, testHSMConfig())
	allocateHSMSlot(t, allocator, "handle-1")
	releaseHSMHandle(t, allocator, "handle-1")
	if _, err := allocator.Allocate("handle-1"); !errors.Is(err, impl.ErrHandleQuarantine) {
		t.Fatalf("Allocate on a released handle = %v, want ErrHandleQuarantine", err)
	}
	second := allocateHSMSlot(t, allocator, "handle-2")
	if second.SlotID != 2 {
		t.Fatalf("Allocate(handle-2) = slot %d, want the lowest free slot 2", second.SlotID)
	}
}

func TestHandleCapacityRejectsExtraAllocations(t *testing.T) {
	cfg := testHSMConfig()
	cfg.MaxSlots = 8
	cfg.MaxHandles = 3
	allocator := newHSM(t, cfg)
	for i := 0; i < 3; i++ {
		allocateHSMSlot(t, allocator, fmt.Sprintf("handle-%d", i))
	}
	if _, err := allocator.Allocate("handle-3"); !errors.Is(err, impl.ErrHandleCapacity) {
		t.Fatalf("Allocate beyond MaxHandles = %v, want ErrHandleCapacity", err)
	}
	if got := allocator.AllocatedCount(); got != 3 {
		t.Fatalf("AllocatedCount() = %d, want 3", got)
	}
	if got := len(allocator.Handles()); got != 3 {
		t.Fatalf("Handles() has %d entries, want 3", got)
	}
	stats := allocator.Stats()
	if stats.Handles != 3 || stats.Active != 3 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want three active handles and one rejection", stats)
	}
}

func TestSweepHSMReclaimsWithinBudget(t *testing.T) {
	cfg := testHSMConfig()
	cfg.MaxSlots = 8
	cfg.MaxHandles = 8
	allocator := newHSM(t, cfg)
	for i := 0; i < 3; i++ {
		allocateHSMSlot(t, allocator, fmt.Sprintf("handle-%d", i))
	}
	for i := 0; i < 3; i++ {
		releaseHSMHandle(t, allocator, fmt.Sprintf("handle-%d", i))
	}
	reclaimed := 0
	for round := 0; round < cfg.SlotReuseRounds; round++ {
		report, err := allocator.Sweep()
		if err != nil {
			t.Fatalf("Sweep round %d: %v", round, err)
		}
		if report.Round != uint64(round+1) {
			t.Fatalf("Sweep round %d reported round %d, want %d", round, report.Round, round+1)
		}
		if report.Examined < 0 || report.Examined > cfg.MaxSlots {
			t.Fatalf("Sweep round %d examined %d slots, want at most %d", round, report.Examined, cfg.MaxSlots)
		}
		if report.BudgetLeft != cfg.MaxSlots-report.Examined {
			t.Fatalf("Sweep round %d budget left = %d, want %d", round, report.BudgetLeft, cfg.MaxSlots-report.Examined)
		}
		reclaimed += report.Reclaimed
	}
	if reclaimed != 3 {
		t.Fatalf("sweeps reclaimed %d slots, want 3", reclaimed)
	}
	if got := allocator.QuarantinedCount(); got != 0 {
		t.Fatalf("QuarantinedCount() = %d, want 0", got)
	}
	if got := allocator.PendingReclaim(); got != 0 {
		t.Fatalf("PendingReclaim() = %d, want 0", got)
	}
	if got := allocator.FreeCount(); got != cfg.MaxSlots {
		t.Fatalf("FreeCount() = %d, want %d", got, cfg.MaxSlots)
	}
	if got := allocator.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reclaiming slots", got)
	}
	reused := allocateHSMSlot(t, allocator, "handle-3")
	if reused.SlotID != 1 {
		t.Fatalf("Allocate after reclaim = slot %d, want the lowest free slot 1", reused.SlotID)
	}
	if _, ok := allocator.Handle("handle-0"); ok {
		t.Fatal("released handle tombstone survived the reclaim")
	}
}

func TestSnapshotRoundTripKeepsHSMTables(t *testing.T) {
	cfg := testHSMConfig()
	allocator := newHSM(t, cfg)
	allocateHSMSlot(t, allocator, "handle-1")
	allocateHSMSlot(t, allocator, "handle-2")
	releaseHSMHandle(t, allocator, "handle-2")
	data, err := allocator.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewHSMSlotAllocator(impl.HSMConfig{MaxSlots: 2, MaxHandles: 2, SlotReuseRounds: 2})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.AllocatedCount(); got != 1 {
		t.Fatalf("AllocatedCount() after restore = %d, want 1", got)
	}
	if got := fresh.QuarantinedCount(); got != 1 {
		t.Fatalf("QuarantinedCount() after restore = %d, want 1", got)
	}
	slot, ok := fresh.Slot(2)
	if !ok || slot.State != impl.SlotQuarantined || slot.HandleID != "handle-2" {
		t.Fatalf("Slot(2) after restore = %+v/%v, want the quarantined mapping", slot, ok)
	}
	lease := allocateHSMSlot(t, fresh, "handle-3")
	if lease.SlotID != 3 {
		t.Fatalf("Allocate after restore = slot %d, want slot 3 because slot 2 is quarantined", lease.SlotID)
	}
	releaseHSMHandle(t, fresh, "handle-1")
	for i := 0; i < cfg.SlotReuseRounds; i++ {
		if _, err := fresh.Sweep(); err != nil {
			t.Fatalf("Sweep after restore: %v", err)
		}
	}
	reused := allocateHSMSlot(t, fresh, "handle-4")
	if reused.SlotID != 1 {
		t.Fatalf("Allocate after post-restore reclaim = slot %d, want slot 1", reused.SlotID)
	}
}

func TestRestoreRejectsUnreadableHSMPayload(t *testing.T) {
	allocator := newHSM(t, testHSMConfig())
	allocateHSMSlot(t, allocator, "handle-1")
	good, err := allocator.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	payloads := [][]byte{
		nil,
		[]byte("not-an-hsm-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := allocator.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d) = %v, want ErrBadSnapshot", i, err)
		}
		if got := allocator.AllocatedCount(); got != 1 {
			t.Fatalf("AllocatedCount() after payload %d = %d, want 1", i, got)
		}
		if got := allocator.SlotCount(); got != 32 {
			t.Fatalf("SlotCount() after payload %d = %d, want 32", i, got)
		}
		handle, ok := allocator.Handle("handle-1")
		if !ok || handle.State != impl.HandleActive || handle.SlotID != 1 {
			t.Fatalf("Handle(handle-1) after payload %d = %+v/%v, want the live allocation", i, handle, ok)
		}
	}
	second := allocateHSMSlot(t, allocator, "handle-2")
	if second.SlotID != 2 || second.Revision != 2 {
		t.Fatalf("Allocate after rejected payloads = %+v, want slot 2 at revision 2", second)
	}
}

func TestParallelHSMAllocationsUseDistinctHandles(t *testing.T) {
	cfg := testHSMConfig()
	cfg.MaxSlots = 16
	cfg.MaxHandles = 16
	allocator := newHSM(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			handleID := fmt.Sprintf("handle-%d", index)
			if _, err := allocator.Allocate(handleID); err != nil {
				failures <- fmt.Errorf("Allocate(%s): %w", handleID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel allocation: %v", err)
	}
	if got := allocator.AllocatedCount(); got != 6 {
		t.Fatalf("AllocatedCount() = %d, want 6", got)
	}
	if got := allocator.FreeCount(); got != 10 {
		t.Fatalf("FreeCount() = %d, want 10", got)
	}
	seen := make(map[int]struct{}, 6)
	for i := 0; i < 6; i++ {
		handleID := fmt.Sprintf("handle-%d", i)
		handle, ok := allocator.Handle(handleID)
		if !ok || handle.State != impl.HandleActive {
			t.Fatalf("Handle(%s) = %+v/%v, want an active handle", handleID, handle, ok)
		}
		if _, duplicate := seen[handle.SlotID]; duplicate {
			t.Fatalf("slot %d was handed to two handles", handle.SlotID)
		}
		seen[handle.SlotID] = struct{}{}
	}
	stats := allocator.Stats()
	if stats.Allocations != 6 || stats.Rejected != 0 || stats.Handles != 6 {
		t.Fatalf("Stats() = %+v, want six allocations", stats)
	}
}
