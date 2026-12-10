package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-disk-slot-allocator"
)

func testSlotConfig() impl.SlotConfig {
	return impl.SlotConfig{
		SlotLimit:   16,
		MaxDisks:    8,
		MaxPending:  2,
		EvictBudget: 2,
	}
}

func newSlotAllocator(t *testing.T, cfg impl.SlotConfig) *impl.DiskSlotAllocator {
	t.Helper()
	allocator := impl.NewDiskSlotAllocator(cfg)
	if allocator == nil {
		t.Fatal("NewDiskSlotAllocator returned nil")
	}
	return allocator
}

func mustRegisterDisk(t *testing.T, allocator *impl.DiskSlotAllocator, diskID string) impl.DiskHandle {
	t.Helper()
	handle, err := allocator.Register(diskID)
	if err != nil {
		t.Fatalf("Register(%s): %v", diskID, err)
	}
	return handle
}

func mustAttachDisk(t *testing.T, allocator *impl.DiskSlotAllocator, handle impl.DiskHandle) impl.Mount {
	t.Helper()
	mount, err := allocator.Attach(handle)
	if err != nil {
		t.Fatalf("Attach(%s): %v", handle.ID, err)
	}
	return mount
}

func TestNewAllocatorStartsEmpty(t *testing.T) {
	cfg := testSlotConfig()
	allocator := newSlotAllocator(t, cfg)
	if got := allocator.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := allocator.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := allocator.SlotLimit(); got != cfg.SlotLimit {
		t.Fatalf("SlotLimit() = %d, want %d", got, cfg.SlotLimit)
	}
	if got := allocator.SlotCount(); got != cfg.SlotLimit {
		t.Fatalf("SlotCount() = %d, want %d", got, cfg.SlotLimit)
	}
	if got := allocator.UsedSlots(); got != 0 {
		t.Fatalf("UsedSlots() = %d, want 0", got)
	}
	if got := allocator.FreeSlots(); got != cfg.SlotLimit {
		t.Fatalf("FreeSlots() = %d, want %d", got, cfg.SlotLimit)
	}
	if got := allocator.Disks(); len(got) != 0 {
		t.Fatalf("Disks() = %v, want no disks", got)
	}
	if _, ok := allocator.Disk("d1"); ok {
		t.Fatal("Disk reported a disk that was never registered")
	}
	if got := allocator.SlotView(); len(got) != cfg.SlotLimit {
		t.Fatalf("SlotView() = %+v, want %d free slots", got, cfg.SlotLimit)
	}
	if got := allocator.Mounts(); len(got) != 0 {
		t.Fatalf("Mounts() = %+v, want no mounts", got)
	}
	if _, ok := allocator.MountOf("d1"); ok {
		t.Fatal("MountOf reported a disk that is not mounted")
	}
	if got := allocator.PendingAttaches(); got != 0 {
		t.Fatalf("PendingAttaches() = %d, want 0", got)
	}
	stats := allocator.Stats()
	if stats.Disks != 0 || stats.Mounted != 0 || stats.UsedSlots != 0 || stats.FreeSlots != cfg.SlotLimit || stats.Attaches != 0 || stats.Detaches != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty allocator at generation 1", stats)
	}
	audit := allocator.Reconcile()
	if !audit.Consistent || audit.Slots != cfg.SlotLimit || audit.Used != 0 || audit.Mounts != 0 || audit.Detached != 0 || audit.Generation != 1 {
		t.Fatalf("Reconcile() = %+v, want a consistent empty allocator", audit)
	}
	handle := mustRegisterDisk(t, allocator, "d1")
	if handle.ID != "d1" || handle.Generation != 1 {
		t.Fatalf("Register = %+v, want d1 at generation 1", handle)
	}
	if got := allocator.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after the register", got)
	}
	mount := mustAttachDisk(t, allocator, handle)
	if mount.Slot != 0 || mount.DiskID != "d1" || mount.Generation != 1 {
		t.Fatalf("Attach = %+v, want d1 in slot 0 at generation 1", mount)
	}
	if got := allocator.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after the attach", got)
	}
	if got := allocator.UsedSlots(); got != 1 {
		t.Fatalf("UsedSlots() = %d, want 1", got)
	}
	if got := allocator.FreeSlots(); got != cfg.SlotLimit-1 {
		t.Fatalf("FreeSlots() = %d, want %d", got, cfg.SlotLimit-1)
	}
	view := allocator.SlotView()
	if len(view) != cfg.SlotLimit || view[0].Slot != 0 || view[0].DiskID != "d1" || !view[0].Mounted || view[0].Generation != 1 {
		t.Fatalf("SlotView() = %+v, want d1 in slot 0", view)
	}
	mounts := allocator.Mounts()
	if len(mounts) != 1 || mounts[0].Slot != 0 || mounts[0].DiskID != "d1" || mounts[0].Generation != 1 {
		t.Fatalf("Mounts() = %+v, want d1 in slot 0", mounts)
	}
	stored, ok := allocator.MountOf("d1")
	if !ok || stored.Slot != 0 || stored.Generation != 1 {
		t.Fatalf("MountOf(d1) = %+v/%v, want slot 0 at generation 1", stored, ok)
	}
	disk, ok := allocator.Disk("d1")
	if !ok || !disk.Mounted || disk.Attaches != 1 || disk.Generation != 1 {
		t.Fatalf("Disk(d1) = %+v/%v, want one mounted disk", disk, ok)
	}
	audit = allocator.Reconcile()
	if !audit.Consistent || audit.Used != 1 || audit.Mounts != 1 {
		t.Fatalf("Reconcile() = %+v, want the slot table and the handle table to agree", audit)
	}
	stats = allocator.Stats()
	if stats.Disks != 1 || stats.Mounted != 1 || stats.UsedSlots != 1 || stats.Attaches != 1 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want one mounted disk", stats)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testSlotConfig()
	allocator := newSlotAllocator(t, cfg)
	wider := impl.SlotConfig{SlotLimit: 24, MaxDisks: 12, MaxPending: 4, EvictBudget: 4}
	if err := allocator.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := allocator.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := allocator.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := allocator.SlotCount(); got != wider.SlotLimit {
		t.Fatalf("SlotCount() = %d, want %d", got, wider.SlotLimit)
	}
	invalid := []struct {
		name string
		cfg  impl.SlotConfig
	}{
		{"zero limit", impl.SlotConfig{SlotLimit: 0, MaxDisks: 8, MaxPending: 2, EvictBudget: 2}},
		{"zero disks", impl.SlotConfig{SlotLimit: 16, MaxDisks: 0, MaxPending: 2, EvictBudget: 2}},
		{"negative pending", impl.SlotConfig{SlotLimit: 16, MaxDisks: 8, MaxPending: -1, EvictBudget: 2}},
		{"zero evict budget", impl.SlotConfig{SlotLimit: 16, MaxDisks: 8, MaxPending: 2, EvictBudget: 0}},
	}
	for _, testCase := range invalid {
		if err := allocator.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := allocator.Config(); got != wider {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, wider)
	}
	if got := allocator.Generation(); got != 2 {
		t.Fatalf("Generation() after rejected configurations = %d, want 2", got)
	}
	if err := allocator.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := allocator.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after a second accepted configuration", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testSlotConfig()
	allocator := newSlotAllocator(t, cfg)
	cases := []struct {
		name string
		cfg  impl.SlotConfig
	}{
		{"empty", impl.SlotConfig{}},
		{"negative limit", impl.SlotConfig{SlotLimit: -2, MaxDisks: 8, MaxPending: 2, EvictBudget: 2}},
		{"negative disks", impl.SlotConfig{SlotLimit: 16, MaxDisks: -3, MaxPending: 2, EvictBudget: 2}},
		{"negative pending", impl.SlotConfig{SlotLimit: 16, MaxDisks: 8, MaxPending: -4, EvictBudget: 2}},
		{"negative evict", impl.SlotConfig{SlotLimit: 16, MaxDisks: 8, MaxPending: 2, EvictBudget: -1}},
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
	if err := allocator.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := allocator.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestRegisterAndAttachInSlotOrder(t *testing.T) {
	allocator := newSlotAllocator(t, testSlotConfig())
	first := mustRegisterDisk(t, allocator, "d1")
	second := mustRegisterDisk(t, allocator, "d2")
	third := mustRegisterDisk(t, allocator, "d3")
	firstMount := mustAttachDisk(t, allocator, first)
	secondMount := mustAttachDisk(t, allocator, second)
	thirdMount := mustAttachDisk(t, allocator, third)
	if firstMount.Slot != 0 || secondMount.Slot != 1 || thirdMount.Slot != 2 {
		t.Fatalf("attach slots = %d,%d,%d, want 0,1,2", firstMount.Slot, secondMount.Slot, thirdMount.Slot)
	}
	if got := allocator.UsedSlots(); got != 3 {
		t.Fatalf("UsedSlots() = %d, want 3", got)
	}
	if got := allocator.Disks(); len(got) != 3 || got[0] != "d1" || got[1] != "d2" || got[2] != "d3" {
		t.Fatalf("Disks() = %v, want [d1 d2 d3]", got)
	}
	mounts := allocator.Mounts()
	if len(mounts) != 3 || mounts[0].Slot != 0 || mounts[0].DiskID != "d1" || mounts[1].Slot != 1 || mounts[1].DiskID != "d2" || mounts[2].Slot != 2 || mounts[2].DiskID != "d3" {
		t.Fatalf("Mounts() = %+v, want d1, d2 and d3 in ascending slots", mounts)
	}
	stored, ok := allocator.MountOf("d2")
	if !ok || stored.Slot != 1 || stored.Generation != 1 {
		t.Fatalf("MountOf(d2) = %+v/%v, want slot 1 at generation 1", stored, ok)
	}
	disk, ok := allocator.Disk("d3")
	if !ok || !disk.Mounted || disk.Attaches != 1 {
		t.Fatalf("Disk(d3) = %+v/%v, want a mounted disk with one attach", disk, ok)
	}
	stats := allocator.Stats()
	if stats.Disks != 3 || stats.Mounted != 3 || stats.UsedSlots != 3 || stats.Attaches != 3 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want three mounted disks", stats)
	}
}

func TestDetachFreesSlotAndReattachUsesIt(t *testing.T) {
	allocator := newSlotAllocator(t, testSlotConfig())
	handle := mustRegisterDisk(t, allocator, "d1")
	mount := mustAttachDisk(t, allocator, handle)
	if err := allocator.Detach(mount); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	if got := allocator.UsedSlots(); got != 0 {
		t.Fatalf("UsedSlots() = %d, want 0 after the detach", got)
	}
	if got := allocator.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after the detach", got)
	}
	if _, ok := allocator.MountOf("d1"); ok {
		t.Fatal("MountOf reported a disk after it was detached")
	}
	again := mustRegisterDisk(t, allocator, "d1")
	if again.Generation != 2 {
		t.Fatalf("Register after the detach = %+v, want generation 2", again)
	}
	remounted := mustAttachDisk(t, allocator, again)
	if remounted.Slot != 0 || remounted.Generation != 2 {
		t.Fatalf("Attach after the detach = %+v, want slot 0 at generation 2", remounted)
	}
	if got := allocator.UsedSlots(); got != 1 {
		t.Fatalf("UsedSlots() = %d, want 1", got)
	}
	if got := allocator.Generation(); got != 6 {
		t.Fatalf("Generation() = %d, want 6 after the re-attach", got)
	}
	stats := allocator.Stats()
	if stats.Attaches != 2 || stats.Detaches != 1 || stats.UsedSlots != 1 || stats.Generation != 6 {
		t.Fatalf("Stats() = %+v, want two attaches and one detach", stats)
	}
}

func TestTwoPhaseAttachCommitsOnce(t *testing.T) {
	allocator := newSlotAllocator(t, testSlotConfig())
	first := mustRegisterDisk(t, allocator, "d1")
	token, err := allocator.BeginAttach(first)
	if err != nil {
		t.Fatalf("BeginAttach: %v", err)
	}
	if token.ID == "" || token.DiskID != "d1" || token.Generation != 1 || token.Slot != 0 {
		t.Fatalf("BeginAttach = %+v, want d1 for slot 0 at generation 1", token)
	}
	if got := allocator.PendingAttaches(); got != 1 {
		t.Fatalf("PendingAttaches() = %d, want 1", got)
	}
	if got := allocator.Generation(); got != 2 {
		t.Fatalf("Generation() after BeginAttach = %d, want 2", got)
	}
	if got := allocator.UsedSlots(); got != 0 {
		t.Fatalf("UsedSlots() after BeginAttach = %d, want 0", got)
	}
	mount, err := allocator.CommitAttach(token)
	if err != nil {
		t.Fatalf("CommitAttach: %v", err)
	}
	if mount.Slot != 0 || mount.DiskID != "d1" || mount.Generation != 1 {
		t.Fatalf("CommitAttach = %+v, want d1 in slot 0", mount)
	}
	if got := allocator.PendingAttaches(); got != 0 {
		t.Fatalf("PendingAttaches() after the commit = %d, want 0", got)
	}
	if got := allocator.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after the commit", got)
	}
	second := mustRegisterDisk(t, allocator, "d2")
	other, err := allocator.BeginAttach(second)
	if err != nil {
		t.Fatalf("BeginAttach(d2): %v", err)
	}
	if other.Slot != 1 {
		t.Fatalf("BeginAttach(d2) = %+v, want slot 1", other)
	}
	if err := allocator.AbortAttach(other); err != nil {
		t.Fatalf("AbortAttach: %v", err)
	}
	if got := allocator.PendingAttaches(); got != 0 {
		t.Fatalf("PendingAttaches() after the abort = %d, want 0", got)
	}
	if _, err := allocator.CommitAttach(other); !errors.Is(err, impl.ErrAttachMissing) {
		t.Fatalf("CommitAttach after the abort = %v, want ErrAttachMissing", err)
	}
	stats := allocator.Stats()
	if stats.Attaches != 1 || stats.Rejected != 1 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want one accepted attach and one rejection", stats)
	}
}

func TestEvictReapsStaleMountsWithinBudget(t *testing.T) {
	cfg := testSlotConfig()
	cfg.EvictBudget = 1
	allocator := newSlotAllocator(t, cfg)
	for i := 1; i <= 4; i++ {
		handle := mustRegisterDisk(t, allocator, fmt.Sprintf("d%d", i))
		mustAttachDisk(t, allocator, handle)
	}
	mounts := allocator.Mounts()
	if len(mounts) != 4 {
		t.Fatalf("Mounts() = %+v, want four mounts", mounts)
	}
	for i := 0; i < 3; i++ {
		if err := allocator.Detach(mounts[i]); err != nil {
			t.Fatalf("Detach(slot %d): %v", mounts[i].Slot, err)
		}
	}
	if got := allocator.UsedSlots(); got != 1 {
		t.Fatalf("UsedSlots() = %d, want 1", got)
	}
	first, err := allocator.Evict()
	if err != nil {
		t.Fatalf("first Evict: %v", err)
	}
	if first.Examined != 1 || first.Evicted != 1 || first.BudgetLeft != 0 || first.Generation != 13 {
		t.Fatalf("first Evict = %+v, want one stale record reaped at generation 13", first)
	}
	second, err := allocator.Evict()
	if err != nil {
		t.Fatalf("second Evict: %v", err)
	}
	if second.Examined != 1 || second.Evicted != 1 || second.BudgetLeft != 0 || second.Generation != 14 {
		t.Fatalf("second Evict = %+v, want one stale record reaped at generation 14", second)
	}
	third, err := allocator.Evict()
	if err != nil {
		t.Fatalf("third Evict: %v", err)
	}
	if third.Examined != 1 || third.Evicted != 1 || third.BudgetLeft != 0 || third.Generation != 15 {
		t.Fatalf("third Evict = %+v, want the last stale record reaped at generation 15", third)
	}
	empty, err := allocator.Evict()
	if err != nil {
		t.Fatalf("empty Evict: %v", err)
	}
	if empty.Examined != 0 || empty.Evicted != 0 || empty.BudgetLeft != cfg.EvictBudget || empty.Generation != 15 {
		t.Fatalf("empty Evict = %+v, want no change at generation 15", empty)
	}
	stats := allocator.Stats()
	if stats.Detaches != 3 || stats.Evicted != 3 || stats.UsedSlots != 1 || stats.Generation != 15 {
		t.Fatalf("Stats() = %+v, want three detaches and three reaped records", stats)
	}
}

func TestRegisterRejectsInvalidDuplicateAndLimit(t *testing.T) {
	cfg := testSlotConfig()
	cfg.MaxDisks = 2
	allocator := newSlotAllocator(t, cfg)
	if _, err := allocator.Register(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Register with an empty name = %v, want ErrInvalidArgument", err)
	}
	first := mustRegisterDisk(t, allocator, "d1")
	mustAttachDisk(t, allocator, first)
	if _, err := allocator.Register("d1"); !errors.Is(err, impl.ErrDiskMounted) {
		t.Fatalf("Register of a mounted disk = %v, want ErrDiskMounted", err)
	}
	mustRegisterDisk(t, allocator, "d2")
	if _, err := allocator.Register("d3"); !errors.Is(err, impl.ErrDiskLimit) {
		t.Fatalf("Register beyond the disk ceiling = %v, want ErrDiskLimit", err)
	}
	if _, err := allocator.Attach(impl.DiskHandle{ID: "d9", Generation: 1}); !errors.Is(err, impl.ErrDiskMissing) {
		t.Fatalf("Attach of an unknown disk = %v, want ErrDiskMissing", err)
	}
	if got := allocator.Disks(); len(got) != 2 || got[0] != "d1" || got[1] != "d2" {
		t.Fatalf("Disks() = %v, want [d1 d2]", got)
	}
	if got := allocator.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after rejected operations", got)
	}
	stats := allocator.Stats()
	if stats.Rejected != 4 || stats.Disks != 2 || stats.Mounted != 1 {
		t.Fatalf("Stats() = %+v, want four rejections", stats)
	}
}

func TestAttachAndDetachRejectUnknownMounts(t *testing.T) {
	allocator := newSlotAllocator(t, testSlotConfig())
	first := mustRegisterDisk(t, allocator, "d1")
	mustRegisterDisk(t, allocator, "d2")
	mount := mustAttachDisk(t, allocator, first)
	if _, err := allocator.Attach(first); !errors.Is(err, impl.ErrDiskMounted) {
		t.Fatalf("Attach of a mounted disk = %v, want ErrDiskMounted", err)
	}
	if err := allocator.Detach(impl.Mount{Slot: 0, DiskID: "d9", Generation: 1}); !errors.Is(err, impl.ErrMountMissing) {
		t.Fatalf("Detach of an unknown disk = %v, want ErrMountMissing", err)
	}
	if err := allocator.Detach(impl.Mount{Slot: 5, DiskID: "d1", Generation: 1}); !errors.Is(err, impl.ErrMountMissing) {
		t.Fatalf("Detach from a wrong slot = %v, want ErrMountMissing", err)
	}
	if _, err := allocator.CommitAttach(impl.AttachToken{ID: "ghost"}); !errors.Is(err, impl.ErrAttachMissing) {
		t.Fatalf("CommitAttach with an unknown token = %v, want ErrAttachMissing", err)
	}
	if err := allocator.AbortAttach(impl.AttachToken{ID: "ghost"}); !errors.Is(err, impl.ErrAttachMissing) {
		t.Fatalf("AbortAttach with an unknown token = %v, want ErrAttachMissing", err)
	}
	if got := allocator.UsedSlots(); got != 1 {
		t.Fatalf("UsedSlots() = %d, want 1", got)
	}
	if got := allocator.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after rejected operations", got)
	}
	if mount.Slot != 0 || mount.DiskID != "d1" {
		t.Fatalf("Attach = %+v, want d1 in slot 0", mount)
	}
	stats := allocator.Stats()
	if stats.Rejected != 5 || stats.Detaches != 0 {
		t.Fatalf("Stats() = %+v, want five rejections and no detach", stats)
	}
}

func TestCommitAttachRejectsTakenSlot(t *testing.T) {
	allocator := newSlotAllocator(t, testSlotConfig())
	first := mustRegisterDisk(t, allocator, "d1")
	second := mustRegisterDisk(t, allocator, "d2")
	token, err := allocator.BeginAttach(first)
	if err != nil {
		t.Fatalf("BeginAttach(d1): %v", err)
	}
	mount := mustAttachDisk(t, allocator, second)
	if mount.Slot != 0 {
		t.Fatalf("Attach(d2) = %+v, want the first free slot", mount)
	}
	if _, err := allocator.CommitAttach(token); !errors.Is(err, impl.ErrAttachStale) {
		t.Fatalf("CommitAttach after the slot was taken = %v, want ErrAttachStale", err)
	}
	if got := allocator.UsedSlots(); got != 1 {
		t.Fatalf("UsedSlots() = %d, want 1", got)
	}
	if got := allocator.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after the rejected commit", got)
	}
	stored, ok := allocator.MountOf("d2")
	if !ok || stored.Slot != 0 {
		t.Fatalf("MountOf(d2) = %+v/%v, want slot 0", stored, ok)
	}
}

func TestSlotCeilingIsEnforced(t *testing.T) {
	cfg := testSlotConfig()
	cfg.SlotLimit = 2
	allocator := newSlotAllocator(t, cfg)
	first := mustRegisterDisk(t, allocator, "d1")
	second := mustRegisterDisk(t, allocator, "d2")
	mustRegisterDisk(t, allocator, "d3")
	mustAttachDisk(t, allocator, first)
	mustAttachDisk(t, allocator, second)
	if _, err := allocator.Attach(impl.DiskHandle{ID: "d3", Generation: 1}); !errors.Is(err, impl.ErrSlotFull) {
		t.Fatalf("Attach beyond the slot ceiling = %v, want ErrSlotFull", err)
	}
	if got := allocator.UsedSlots(); got != 2 {
		t.Fatalf("UsedSlots() = %d, want 2", got)
	}
	if got := allocator.FreeSlots(); got != 0 {
		t.Fatalf("FreeSlots() = %d, want 0", got)
	}
	mounts := allocator.Mounts()
	if err := allocator.Detach(mounts[0]); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	if got := allocator.FreeSlots(); got != 1 {
		t.Fatalf("FreeSlots() = %d, want 1 after the detach", got)
	}
	fresh := mustRegisterDisk(t, allocator, "d1")
	attached := mustAttachDisk(t, allocator, fresh)
	if attached.Slot != 0 || attached.Generation != 2 {
		t.Fatalf("Attach after the detach = %+v, want slot 0 at generation 2", attached)
	}
	stats := allocator.Stats()
	if stats.Rejected != 1 || stats.UsedSlots != 2 || stats.Attaches != 3 {
		t.Fatalf("Stats() = %+v, want one rejection and three attaches", stats)
	}
}

func TestPendingAttachBudgetIsEnforced(t *testing.T) {
	cfg := testSlotConfig()
	cfg.MaxPending = 1
	allocator := newSlotAllocator(t, cfg)
	first := mustRegisterDisk(t, allocator, "d1")
	second := mustRegisterDisk(t, allocator, "d2")
	token, err := allocator.BeginAttach(first)
	if err != nil {
		t.Fatalf("BeginAttach(d1): %v", err)
	}
	if _, err := allocator.BeginAttach(second); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("BeginAttach beyond the pending ceiling = %v, want ErrPendingLimit", err)
	}
	if err := allocator.AbortAttach(token); err != nil {
		t.Fatalf("AbortAttach: %v", err)
	}
	other, err := allocator.BeginAttach(second)
	if err != nil {
		t.Fatalf("BeginAttach(d2): %v", err)
	}
	mount, err := allocator.CommitAttach(other)
	if err != nil {
		t.Fatalf("CommitAttach: %v", err)
	}
	if mount.Slot != 0 || mount.DiskID != "d2" {
		t.Fatalf("CommitAttach = %+v, want d2 in slot 0", mount)
	}
	stats := allocator.Stats()
	if stats.Attaches != 1 || stats.Rejected != 1 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want one accepted attach and one rejection", stats)
	}
}

func TestSnapshotRoundTripKeepsMounts(t *testing.T) {
	cfg := testSlotConfig()
	allocator := newSlotAllocator(t, cfg)
	first := mustRegisterDisk(t, allocator, "d1")
	mustAttachDisk(t, allocator, first)
	second := mustRegisterDisk(t, allocator, "d2")
	mount := mustAttachDisk(t, allocator, second)
	if err := allocator.Detach(mount); err != nil {
		t.Fatalf("Detach(d2): %v", err)
	}
	data, err := allocator.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewDiskSlotAllocator(impl.SlotConfig{SlotLimit: 1, MaxDisks: 1, MaxPending: 1, EvictBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 6 {
		t.Fatalf("Generation() after restore = %d, want 6", got)
	}
	if got := fresh.SlotLimit(); got != cfg.SlotLimit {
		t.Fatalf("SlotLimit() after restore = %d, want %d", got, cfg.SlotLimit)
	}
	if got := fresh.UsedSlots(); got != 1 {
		t.Fatalf("UsedSlots() after restore = %d, want 1", got)
	}
	if got := fresh.Disks(); len(got) != 2 || got[0] != "d1" || got[1] != "d2" {
		t.Fatalf("Disks() after restore = %v, want [d1 d2]", got)
	}
	stored, ok := fresh.MountOf("d1")
	if !ok || stored.Slot != 0 || stored.Generation != 1 {
		t.Fatalf("MountOf(d1) after restore = %+v/%v, want slot 0 at generation 1", stored, ok)
	}
	detached, ok := fresh.Disk("d2")
	if !ok || detached.Mounted || detached.Attaches != 1 || detached.Generation != 2 {
		t.Fatalf("Disk(d2) after restore = %+v/%v, want a detached disk at generation 2", detached, ok)
	}
	stats := fresh.Stats()
	if stats.Disks != 2 || stats.Mounted != 1 || stats.Attaches != 2 || stats.Detaches != 1 || stats.Generation != 6 {
		t.Fatalf("Stats() after restore = %+v, want the snapshot counters", stats)
	}
	third := mustRegisterDisk(t, fresh, "d3")
	attached := mustAttachDisk(t, fresh, third)
	if attached.Slot != 1 || attached.Generation != 1 {
		t.Fatalf("Attach after restore = %+v, want slot 1", attached)
	}
	if got := fresh.UsedSlots(); got != 2 {
		t.Fatalf("UsedSlots() after the attach = %d, want 2", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	allocator := newSlotAllocator(t, testSlotConfig())
	handle := mustRegisterDisk(t, allocator, "d1")
	mustAttachDisk(t, allocator, handle)
	data, err := allocator.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(data))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-slot-snapshot"),
		data[:len(data)/2],
		data[:len(data)-1],
	}
	for i, payload := range payloads {
		if err := allocator.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := allocator.UsedSlots(); got != 1 {
			t.Fatalf("UsedSlots() after rejected payload %d = %d, want 1", i, got)
		}
		if got := allocator.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", i, got)
		}
	}
	next := mustRegisterDisk(t, allocator, "d2")
	if next.Generation != 1 {
		t.Fatalf("Register after rejected payloads = %+v, want generation 1", next)
	}
	stats := allocator.Stats()
	if stats.Disks != 2 || stats.Rejected != 0 || stats.Mounted != 1 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live allocator untouched", stats)
	}
}

func TestParallelDisksRegisterAndAttach(t *testing.T) {
	cfg := testSlotConfig()
	cfg.MaxDisks = 8
	allocator := newSlotAllocator(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			diskID := fmt.Sprintf("d%d", index)
			handle, err := allocator.Register(diskID)
			if err != nil {
				failures <- fmt.Errorf("Register(%s): %w", diskID, err)
				return
			}
			if _, err := allocator.Attach(handle); err != nil {
				failures <- fmt.Errorf("Attach(%s): %w", diskID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel disk: %v", err)
	}
	if got := allocator.UsedSlots(); got != workers {
		t.Fatalf("UsedSlots() = %d, want %d", got, workers)
	}
	if got := allocator.Generation(); got != 13 {
		t.Fatalf("Generation() = %d, want 13 after six registers and six attaches", got)
	}
	mounts := allocator.Mounts()
	if len(mounts) != workers {
		t.Fatalf("Mounts() = %+v, want %d mounts", mounts, workers)
	}
	for i, mount := range mounts {
		if mount.Slot != i {
			t.Fatalf("Mounts()[%d] = %+v, want slot %d", i, mount, i)
		}
	}
	audit := allocator.Reconcile()
	if !audit.Consistent || audit.Used != workers || audit.Mounts != workers {
		t.Fatalf("Reconcile() = %+v, want six consistent mounts", audit)
	}
	stats := allocator.Stats()
	if stats.Disks != workers || stats.Mounted != workers || stats.Attaches != workers || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six mounted disks", stats)
	}
}
