package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-extent-bitmap-alloc"
)

func testExtentConfig() impl.ExtentConfig {
	return impl.ExtentConfig{
		Blocks:        64,
		MaxVolumes:    4,
		MaxPending:    2,
		CompactBudget: 2,
		BlockBytes:    8,
	}
}

func newExtentAllocator(t *testing.T, cfg impl.ExtentConfig) *impl.ExtentBitmapAllocator {
	t.Helper()
	allocator := impl.NewExtentBitmapAllocator(cfg)
	if allocator == nil {
		t.Fatal("NewExtentBitmapAllocator returned nil")
	}
	return allocator
}

func mustAttachVolume(t *testing.T, allocator *impl.ExtentBitmapAllocator, volumeID string) impl.VolumeHandle {
	t.Helper()
	handle, err := allocator.AttachVolume(volumeID)
	if err != nil {
		t.Fatalf("AttachVolume(%s): %v", volumeID, err)
	}
	return handle
}

func mustAllocateExtent(t *testing.T, allocator *impl.ExtentBitmapAllocator, handle impl.VolumeHandle, blocks int) impl.ExtentReceipt {
	t.Helper()
	receipt, err := allocator.Allocate(handle, blocks)
	if err != nil {
		t.Fatalf("Allocate(%s, %d): %v", handle.ID, blocks, err)
	}
	return receipt
}

func TestNewAllocatorStartsEmpty(t *testing.T) {
	cfg := testExtentConfig()
	allocator := newExtentAllocator(t, cfg)
	if got := allocator.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := allocator.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := allocator.BlockCount(); got != cfg.Blocks {
		t.Fatalf("BlockCount() = %d, want %d", got, cfg.Blocks)
	}
	if got := allocator.UsedBlocks(); got != 0 {
		t.Fatalf("UsedBlocks() = %d, want 0", got)
	}
	if got := allocator.FreeBlocks(); got != cfg.Blocks {
		t.Fatalf("FreeBlocks() = %d, want %d", got, cfg.Blocks)
	}
	if got := allocator.VolumeCount(); got != 0 {
		t.Fatalf("VolumeCount() = %d, want 0", got)
	}
	if got := allocator.Volumes(); len(got) != 0 {
		t.Fatalf("Volumes() = %v, want no volumes", got)
	}
	if _, ok := allocator.Volume("a"); ok {
		t.Fatal("Volume reported a volume that was never attached")
	}
	if got := allocator.Extents("a"); len(got) != 0 {
		t.Fatalf("Extents(a) = %+v, want no extents", got)
	}
	if got := allocator.PendingAllocs(); got != 0 {
		t.Fatalf("PendingAllocs() = %d, want 0", got)
	}
	if got := allocator.BitmapView("a"); len(got) != 0 {
		t.Fatalf("BitmapView(a) = %v, want no view for an unknown volume", got)
	}
	bitmap := allocator.BitmapStat()
	if bitmap.Bytes != 8 || bitmap.Words != 1 || bitmap.UsedBlocks != 0 || bitmap.FreeBlocks != cfg.Blocks || bitmap.Volumes != 0 || bitmap.Generation != 1 {
		t.Fatalf("BitmapStat() = %+v, want an empty 64 block bitmap", bitmap)
	}
	stats := allocator.Stats()
	if stats.Volumes != 0 || stats.Attached != 0 || stats.Extents != 0 || stats.AllocatedBlocks != 0 || stats.Allocs != 0 || stats.Frees != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty allocator at generation 1", stats)
	}
	audit := allocator.Reconcile()
	if !audit.Consistent || audit.Volumes != 0 || audit.Extents != 0 || audit.AllocatedBlocks != 0 || audit.BitmapUsed != 0 || audit.Generation != 1 {
		t.Fatalf("Reconcile() = %+v, want a consistent empty allocator", audit)
	}
	handle := mustAttachVolume(t, allocator, "a")
	if handle.ID != "a" || handle.Generation != 1 {
		t.Fatalf("AttachVolume = %+v, want volume a at generation 1", handle)
	}
	if got := allocator.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after the attach", got)
	}
	if got := allocator.VolumeCount(); got != 1 {
		t.Fatalf("VolumeCount() = %d, want 1", got)
	}
	info, ok := allocator.Volume("a")
	if !ok || info.Attached != true || info.Extents != 0 || info.Blocks != 0 || info.Generation != 1 {
		t.Fatalf("Volume(a) = %+v/%v, want an attached empty volume", info, ok)
	}
	receipt := mustAllocateExtent(t, allocator, handle, 8)
	if receipt.Volume != "a" || receipt.Start != 0 || receipt.Blocks != 8 || receipt.VolumeGeneration != 1 || receipt.Generation != 3 {
		t.Fatalf("Allocate = %+v, want eight blocks at start 0 of generation 3", receipt)
	}
	if got := allocator.UsedBlocks(); got != 8 {
		t.Fatalf("UsedBlocks() = %d, want 8", got)
	}
	if got := allocator.FreeBlocks(); got != cfg.Blocks-8 {
		t.Fatalf("FreeBlocks() = %d, want %d", got, cfg.Blocks-8)
	}
	extents := allocator.Extents("a")
	if len(extents) != 1 || extents[0].Start != 0 || extents[0].Blocks != 8 || extents[0].Generation != 1 {
		t.Fatalf("Extents(a) = %+v, want one run [0,8)", extents)
	}
	info, ok = allocator.Volume("a")
	if !ok || info.Extents != 1 || info.Blocks != 8 {
		t.Fatalf("Volume(a) = %+v/%v, want one extent of eight blocks", info, ok)
	}
	words := allocator.BitmapView("a")
	if len(words) != 1 || words[0] != 0xFF {
		t.Fatalf("BitmapView(a) = %v, want the low eight bits set", words)
	}
	bitmap = allocator.BitmapStat()
	if bitmap.UsedBlocks != 8 || bitmap.FreeBlocks != cfg.Blocks-8 || bitmap.Volumes != 1 || bitmap.Generation != 3 {
		t.Fatalf("BitmapStat() = %+v, want eight used blocks", bitmap)
	}
	audit = allocator.Reconcile()
	if !audit.Consistent || audit.Volumes != 1 || audit.Extents != 1 || audit.AllocatedBlocks != 8 || audit.BitmapUsed != 8 {
		t.Fatalf("Reconcile() = %+v, want the bitmap and the volume list to agree", audit)
	}
	stats = allocator.Stats()
	if stats.Volumes != 1 || stats.Attached != 1 || stats.Extents != 1 || stats.AllocatedBlocks != 8 || stats.Allocs != 1 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want one attached volume with one extent", stats)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testExtentConfig()
	allocator := newExtentAllocator(t, cfg)
	wider := impl.ExtentConfig{Blocks: 128, MaxVolumes: 8, MaxPending: 4, CompactBudget: 4, BlockBytes: 16}
	if err := allocator.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := allocator.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := allocator.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	invalid := []struct {
		name string
		cfg  impl.ExtentConfig
	}{
		{"zero blocks", impl.ExtentConfig{Blocks: 0, MaxVolumes: 4, MaxPending: 2, CompactBudget: 2, BlockBytes: 8}},
		{"zero volumes", impl.ExtentConfig{Blocks: 64, MaxVolumes: 0, MaxPending: 2, CompactBudget: 2, BlockBytes: 8}},
		{"negative pending", impl.ExtentConfig{Blocks: 64, MaxVolumes: 4, MaxPending: -1, CompactBudget: 2, BlockBytes: 8}},
		{"zero compact", impl.ExtentConfig{Blocks: 64, MaxVolumes: 4, MaxPending: 2, CompactBudget: 0, BlockBytes: 8}},
		{"zero block bytes", impl.ExtentConfig{Blocks: 64, MaxVolumes: 4, MaxPending: 2, CompactBudget: 2, BlockBytes: 0}},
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
	cfg := testExtentConfig()
	allocator := newExtentAllocator(t, cfg)
	cases := []struct {
		name string
		cfg  impl.ExtentConfig
	}{
		{"empty", impl.ExtentConfig{}},
		{"negative blocks", impl.ExtentConfig{Blocks: -8, MaxVolumes: 4, MaxPending: 2, CompactBudget: 2, BlockBytes: 8}},
		{"negative volumes", impl.ExtentConfig{Blocks: 64, MaxVolumes: -2, MaxPending: 2, CompactBudget: 2, BlockBytes: 8}},
		{"negative compact", impl.ExtentConfig{Blocks: 64, MaxVolumes: 4, MaxPending: 2, CompactBudget: -1, BlockBytes: 8}},
		{"negative block bytes", impl.ExtentConfig{Blocks: 64, MaxVolumes: 4, MaxPending: 2, CompactBudget: 2, BlockBytes: -4}},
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

func TestAttachRemountAndAllocate(t *testing.T) {
	allocator := newExtentAllocator(t, testExtentConfig())
	handle := mustAttachVolume(t, allocator, "a")
	remounted, err := allocator.Remount(handle)
	if err != nil {
		t.Fatalf("Remount: %v", err)
	}
	if remounted.ID != "a" || remounted.Generation != 2 {
		t.Fatalf("Remount = %+v, want volume a at generation 2", remounted)
	}
	if got := allocator.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after the remount", got)
	}
	first := mustAllocateExtent(t, allocator, remounted, 4)
	if first.Start != 0 || first.Blocks != 4 || first.VolumeGeneration != 2 || first.Generation != 4 {
		t.Fatalf("Allocate = %+v, want four blocks at start 0 of generation 4", first)
	}
	info, ok := allocator.Volume("a")
	if !ok || info.Generation != 2 || info.Extents != 1 || info.Blocks != 4 {
		t.Fatalf("Volume(a) = %+v/%v, want generation 2 with one extent", info, ok)
	}
	again, err := allocator.Remount(remounted)
	if err != nil {
		t.Fatalf("second Remount: %v", err)
	}
	if again.Generation != 3 {
		t.Fatalf("second Remount = %+v, want generation 3", again)
	}
	if got := allocator.Generation(); got != 5 {
		t.Fatalf("Generation() = %d, want 5 after the second remount", got)
	}
	second := mustAllocateExtent(t, allocator, again, 4)
	if second.Start != 4 || second.Blocks != 4 || second.VolumeGeneration != 3 || second.Generation != 6 {
		t.Fatalf("Allocate = %+v, want four blocks at start 4 of generation 6", second)
	}
	extents := allocator.Extents("a")
	if len(extents) != 2 || extents[0].Start != 0 || extents[0].Blocks != 4 || extents[1].Start != 4 || extents[1].Blocks != 4 {
		t.Fatalf("Extents(a) = %+v, want runs [0,4) and [4,8)", extents)
	}
	if got := allocator.UsedBlocks(); got != 8 {
		t.Fatalf("UsedBlocks() = %d, want 8", got)
	}
	stats := allocator.Stats()
	if stats.Allocs != 2 || stats.Volumes != 1 || stats.Extents != 2 || stats.AllocatedBlocks != 8 || stats.Generation != 6 {
		t.Fatalf("Stats() = %+v, want two extents over one volume", stats)
	}
}

func TestAllocateReusesFreedRun(t *testing.T) {
	allocator := newExtentAllocator(t, testExtentConfig())
	handle := mustAttachVolume(t, allocator, "a")
	mustAllocateExtent(t, allocator, handle, 4)
	mustAllocateExtent(t, allocator, handle, 2)
	if got := allocator.UsedBlocks(); got != 6 {
		t.Fatalf("UsedBlocks() = %d, want 6", got)
	}
	free, err := allocator.FreeThrough(handle, 0)
	if err != nil {
		t.Fatalf("FreeThrough: %v", err)
	}
	if free.Volume != "a" || free.Freed != 1 || free.Blocks != 4 || free.Generation != 5 {
		t.Fatalf("FreeThrough = %+v, want the run at 0 released at generation 5", free)
	}
	if got := allocator.UsedBlocks(); got != 2 {
		t.Fatalf("UsedBlocks() = %d, want 2", got)
	}
	refilled := mustAllocateExtent(t, allocator, handle, 3)
	if refilled.Start != 0 || refilled.Blocks != 3 || refilled.Generation != 6 {
		t.Fatalf("Allocate after the free = %+v, want the lowest run reused at generation 6", refilled)
	}
	extents := allocator.Extents("a")
	if len(extents) != 2 || extents[0].Start != 0 || extents[0].Blocks != 3 || extents[1].Start != 4 || extents[1].Blocks != 2 {
		t.Fatalf("Extents(a) = %+v, want runs [0,3) and [4,6)", extents)
	}
	if got := allocator.UsedBlocks(); got != 5 {
		t.Fatalf("UsedBlocks() = %d, want 5", got)
	}
	if got := allocator.FreeBlocks(); got != 59 {
		t.Fatalf("FreeBlocks() = %d, want 59", got)
	}
	audit := allocator.Reconcile()
	if !audit.Consistent || audit.AllocatedBlocks != 5 || audit.BitmapUsed != 5 || audit.Extents != 2 {
		t.Fatalf("Reconcile() = %+v, want the bitmap and the volume list to agree", audit)
	}
}

func TestTwoPhaseAllocateCommitsOnce(t *testing.T) {
	allocator := newExtentAllocator(t, testExtentConfig())
	handle := mustAttachVolume(t, allocator, "a")
	token, err := allocator.BeginAlloc(handle, 4)
	if err != nil {
		t.Fatalf("BeginAlloc: %v", err)
	}
	if token.ID == "" || token.Volume != "a" || token.VolumeGeneration != 1 || token.Blocks != 4 || token.Start != 0 {
		t.Fatalf("BeginAlloc = %+v, want a run at 0 for generation 1", token)
	}
	if got := allocator.PendingAllocs(); got != 1 {
		t.Fatalf("PendingAllocs() = %d, want 1", got)
	}
	if got := allocator.Generation(); got != 2 {
		t.Fatalf("Generation() after BeginAlloc = %d, want 2", got)
	}
	if got := allocator.UsedBlocks(); got != 0 {
		t.Fatalf("UsedBlocks() after BeginAlloc = %d, want 0", got)
	}
	receipt, err := allocator.CommitAlloc(token)
	if err != nil {
		t.Fatalf("CommitAlloc: %v", err)
	}
	if receipt.Volume != "a" || receipt.Start != 0 || receipt.Blocks != 4 || receipt.VolumeGeneration != 1 || receipt.Generation != 3 {
		t.Fatalf("CommitAlloc = %+v, want four blocks at 0 of generation 3", receipt)
	}
	if got := allocator.PendingAllocs(); got != 0 {
		t.Fatalf("PendingAllocs() after the commit = %d, want 0", got)
	}
	second, err := allocator.BeginAlloc(handle, 2)
	if err != nil {
		t.Fatalf("BeginAlloc: %v", err)
	}
	if err := allocator.AbortAlloc(second); err != nil {
		t.Fatalf("AbortAlloc: %v", err)
	}
	if got := allocator.PendingAllocs(); got != 0 {
		t.Fatalf("PendingAllocs() after the abort = %d, want 0", got)
	}
	if _, err := allocator.CommitAlloc(second); !errors.Is(err, impl.ErrAllocMissing) {
		t.Fatalf("CommitAlloc after the abort = %v, want ErrAllocMissing", err)
	}
	stats := allocator.Stats()
	if stats.Allocs != 1 || stats.Rejected != 1 || stats.Extents != 1 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want one accepted allocation and one rejection", stats)
	}
}

func TestAllocationPacksRunsInOrder(t *testing.T) {
	allocator := newExtentAllocator(t, testExtentConfig())
	handle := mustAttachVolume(t, allocator, "a")
	first := mustAllocateExtent(t, allocator, handle, 4)
	second := mustAllocateExtent(t, allocator, handle, 4)
	third := mustAllocateExtent(t, allocator, handle, 4)
	if first.Start != 0 || second.Start != 4 || third.Start != 8 {
		t.Fatalf("allocate starts = %d,%d,%d, want 0,4,8", first.Start, second.Start, third.Start)
	}
	if first.Generation != 3 || second.Generation != 4 || third.Generation != 5 {
		t.Fatalf("allocate generations = %d,%d,%d, want 3,4,5", first.Generation, second.Generation, third.Generation)
	}
	extents := allocator.Extents("a")
	if len(extents) != 3 {
		t.Fatalf("Extents(a) = %+v, want three runs", extents)
	}
	for i, extent := range extents {
		if extent.Start != i*4 || extent.Blocks != 4 {
			t.Fatalf("Extents(a)[%d] = %+v, want a four block run at %d", i, extent, i*4)
		}
	}
	if got := allocator.UsedBlocks(); got != 12 {
		t.Fatalf("UsedBlocks() = %d, want 12", got)
	}
	if got := allocator.FreeBlocks(); got != 52 {
		t.Fatalf("FreeBlocks() = %d, want 52", got)
	}
	bitmap := allocator.BitmapStat()
	if bitmap.UsedBlocks != 12 || bitmap.FreeBlocks != 52 || bitmap.Volumes != 1 {
		t.Fatalf("BitmapStat() = %+v, want twelve used blocks", bitmap)
	}
	words := allocator.BitmapView("a")
	if len(words) != 1 || words[0] != 0xFFF {
		t.Fatalf("BitmapView(a) = %v, want the low twelve bits set", words)
	}
}

func TestAttachRemountAndDetachRejectUnknown(t *testing.T) {
	allocator := newExtentAllocator(t, testExtentConfig())
	if _, err := allocator.AttachVolume(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AttachVolume with an empty name = %v, want ErrInvalidArgument", err)
	}
	handle := mustAttachVolume(t, allocator, "a")
	if _, err := allocator.AttachVolume("a"); !errors.Is(err, impl.ErrVolumeExists) {
		t.Fatalf("AttachVolume on an attached volume = %v, want ErrVolumeExists", err)
	}
	if _, err := allocator.Remount(impl.VolumeHandle{ID: "x", Generation: 1}); !errors.Is(err, impl.ErrVolumeMissing) {
		t.Fatalf("Remount of an unknown volume = %v, want ErrVolumeMissing", err)
	}
	if err := allocator.DetachVolume(impl.VolumeHandle{ID: "x", Generation: 1}); !errors.Is(err, impl.ErrVolumeMissing) {
		t.Fatalf("DetachVolume of an unknown volume = %v, want ErrVolumeMissing", err)
	}
	if got := allocator.VolumeCount(); got != 1 {
		t.Fatalf("VolumeCount() = %d, want 1", got)
	}
	if got := allocator.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after rejected operations", got)
	}
	if handle.ID != "a" || handle.Generation != 1 {
		t.Fatalf("AttachVolume = %+v, want volume a", handle)
	}
	stats := allocator.Stats()
	if stats.Rejected != 4 || stats.Volumes != 1 || stats.Allocs != 0 {
		t.Fatalf("Stats() = %+v, want four rejections", stats)
	}
}

func TestAllocateRejectsInvalidRuns(t *testing.T) {
	cfg := testExtentConfig()
	allocator := newExtentAllocator(t, cfg)
	handle := mustAttachVolume(t, allocator, "a")
	if _, err := allocator.Allocate(handle, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Allocate with zero blocks = %v, want ErrInvalidArgument", err)
	}
	if _, err := allocator.Allocate(handle, -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Allocate with negative blocks = %v, want ErrInvalidArgument", err)
	}
	if _, err := allocator.Allocate(handle, 65); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Allocate beyond the block count = %v, want ErrInvalidArgument", err)
	}
	if _, err := allocator.BeginAlloc(handle, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginAlloc with zero blocks = %v, want ErrInvalidArgument", err)
	}
	if _, err := allocator.FreeThrough(handle, -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("FreeThrough with a negative offset = %v, want ErrInvalidArgument", err)
	}
	mustAllocateExtent(t, allocator, handle, 32)
	mustAllocateExtent(t, allocator, handle, 32)
	if got := allocator.UsedBlocks(); got != cfg.Blocks {
		t.Fatalf("UsedBlocks() = %d, want the whole block count", got)
	}
	if _, err := allocator.Allocate(handle, 1); !errors.Is(err, impl.ErrNoSpace) {
		t.Fatalf("Allocate without a free run = %v, want ErrNoSpace", err)
	}
	stats := allocator.Stats()
	if stats.Rejected != 6 || stats.Allocs != 2 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want six rejections and two allocations", stats)
	}
}

func TestPendingAllocRejectsUnknownAndExcess(t *testing.T) {
	cfg := testExtentConfig()
	cfg.MaxPending = 1
	allocator := newExtentAllocator(t, cfg)
	handle := mustAttachVolume(t, allocator, "a")
	if _, err := allocator.CommitAlloc(impl.AllocToken{ID: "ghost"}); !errors.Is(err, impl.ErrAllocMissing) {
		t.Fatalf("CommitAlloc with an unknown token = %v, want ErrAllocMissing", err)
	}
	if err := allocator.AbortAlloc(impl.AllocToken{ID: "ghost"}); !errors.Is(err, impl.ErrAllocMissing) {
		t.Fatalf("AbortAlloc with an unknown token = %v, want ErrAllocMissing", err)
	}
	if _, err := allocator.BeginAlloc(impl.VolumeHandle{ID: "x", Generation: 1}, 4); !errors.Is(err, impl.ErrVolumeMissing) {
		t.Fatalf("BeginAlloc on an unknown volume = %v, want ErrVolumeMissing", err)
	}
	token, err := allocator.BeginAlloc(handle, 4)
	if err != nil {
		t.Fatalf("BeginAlloc: %v", err)
	}
	if _, err := allocator.BeginAlloc(handle, 4); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("BeginAlloc beyond the pending ceiling = %v, want ErrPendingLimit", err)
	}
	if got := allocator.PendingAllocs(); got != 1 {
		t.Fatalf("PendingAllocs() = %d, want 1", got)
	}
	if got := allocator.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after rejected operations", got)
	}
	if err := allocator.AbortAlloc(token); err != nil {
		t.Fatalf("AbortAlloc: %v", err)
	}
	stats := allocator.Stats()
	if stats.Rejected != 4 || stats.Allocs != 0 {
		t.Fatalf("Stats() = %+v, want four rejections", stats)
	}
}

func TestVolumeCapacityIsEnforced(t *testing.T) {
	cfg := testExtentConfig()
	cfg.MaxVolumes = 2
	allocator := newExtentAllocator(t, cfg)
	mustAttachVolume(t, allocator, "a")
	mustAttachVolume(t, allocator, "b")
	if _, err := allocator.AttachVolume("c"); !errors.Is(err, impl.ErrVolumeLimit) {
		t.Fatalf("AttachVolume beyond the ceiling = %v, want ErrVolumeLimit", err)
	}
	if got := allocator.VolumeCount(); got != 2 {
		t.Fatalf("VolumeCount() = %d, want 2", got)
	}
	if got := allocator.Volumes(); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("Volumes() = %v, want [a b]", got)
	}
	stats := allocator.Stats()
	if stats.Volumes != 2 || stats.Attached != 2 || stats.Rejected != 1 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want two attached volumes and one rejection", stats)
	}
}

func TestCompactDropsDetachedEmptyVolumes(t *testing.T) {
	cfg := testExtentConfig()
	cfg.CompactBudget = 1
	allocator := newExtentAllocator(t, cfg)
	first := mustAttachVolume(t, allocator, "a")
	if err := allocator.DetachVolume(first); err != nil {
		t.Fatalf("DetachVolume(a): %v", err)
	}
	second := mustAttachVolume(t, allocator, "b")
	if err := allocator.DetachVolume(second); err != nil {
		t.Fatalf("DetachVolume(b): %v", err)
	}
	report, err := allocator.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.Examined != 2 || report.Dropped != 1 || report.Blocks != 0 || report.BudgetLeft != 0 || report.Generation != 6 {
		t.Fatalf("first Compact = %+v, want volume a dropped at generation 6", report)
	}
	if got := allocator.VolumeCount(); got != 1 {
		t.Fatalf("VolumeCount() = %d, want 1", got)
	}
	if got := allocator.Volumes(); len(got) != 1 || got[0] != "b" {
		t.Fatalf("Volumes() = %v, want [b]", got)
	}
	secondReport, err := allocator.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if secondReport.Examined != 1 || secondReport.Dropped != 1 || secondReport.BudgetLeft != 1 || secondReport.Generation != 7 {
		t.Fatalf("second Compact = %+v, want volume b dropped at generation 7", secondReport)
	}
	empty, err := allocator.Compact()
	if err != nil {
		t.Fatalf("empty Compact: %v", err)
	}
	if empty.Examined != 0 || empty.Dropped != 0 || empty.BudgetLeft != cfg.CompactBudget || empty.Generation != 7 {
		t.Fatalf("empty Compact = %+v, want no change at generation 7", empty)
	}
	if got := allocator.VolumeCount(); got != 0 {
		t.Fatalf("VolumeCount() = %d, want 0", got)
	}
	stats := allocator.Stats()
	if stats.Compactions != 2 || stats.Rejected != 0 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want two compaction passes", stats)
	}
}

func TestSnapshotRoundTripKeepsVolumes(t *testing.T) {
	cfg := testExtentConfig()
	allocator := newExtentAllocator(t, cfg)
	first := mustAttachVolume(t, allocator, "a")
	mustAllocateExtent(t, allocator, first, 8)
	second := mustAttachVolume(t, allocator, "b")
	mustAllocateExtent(t, allocator, second, 4)
	if err := allocator.DetachVolume(second); err != nil {
		t.Fatalf("DetachVolume(b): %v", err)
	}
	data, err := allocator.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewExtentBitmapAllocator(impl.ExtentConfig{Blocks: 8, MaxVolumes: 1, MaxPending: 1, CompactBudget: 1, BlockBytes: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 6 {
		t.Fatalf("Generation() after restore = %d, want 6", got)
	}
	if got := fresh.VolumeCount(); got != 2 {
		t.Fatalf("VolumeCount() after restore = %d, want 2", got)
	}
	if got := fresh.Volumes(); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("Volumes() after restore = %v, want [a b]", got)
	}
	if got := fresh.UsedBlocks(); got != 12 {
		t.Fatalf("UsedBlocks() after restore = %d, want 12", got)
	}
	alpha, ok := fresh.Volume("a")
	if !ok || !alpha.Attached || alpha.Extents != 1 || alpha.Blocks != 8 || alpha.Generation != 1 {
		t.Fatalf("Volume(a) after restore = %+v/%v, want an attached volume with one extent", alpha, ok)
	}
	beta, ok := fresh.Volume("b")
	if !ok || beta.Attached || beta.Extents != 1 || beta.Blocks != 4 || beta.Generation != 1 {
		t.Fatalf("Volume(b) after restore = %+v/%v, want a detached volume with one extent", beta, ok)
	}
	extents := fresh.Extents("a")
	if len(extents) != 1 || extents[0].Start != 0 || extents[0].Blocks != 8 {
		t.Fatalf("Extents(a) after restore = %+v, want [0,8)", extents)
	}
	other := fresh.Extents("b")
	if len(other) != 1 || other[0].Start != 8 || other[0].Blocks != 4 {
		t.Fatalf("Extents(b) after restore = %+v, want [8,12)", other)
	}
	bitmap := fresh.BitmapStat()
	if bitmap.UsedBlocks != 12 || bitmap.FreeBlocks != cfg.Blocks-12 || bitmap.Volumes != 2 || bitmap.Generation != 6 {
		t.Fatalf("BitmapStat() after restore = %+v, want twelve used blocks", bitmap)
	}
	audit := fresh.Reconcile()
	if !audit.Consistent || audit.AllocatedBlocks != 12 || audit.BitmapUsed != 12 || audit.Extents != 2 {
		t.Fatalf("Reconcile() after restore = %+v, want the bitmap and the volume list to agree", audit)
	}
	next := mustAllocateExtent(t, fresh, impl.VolumeHandle{ID: "a", Generation: 1}, 4)
	if next.Start != 12 || next.Blocks != 4 || next.Generation != 7 {
		t.Fatalf("Allocate after restore = %+v, want four blocks at 12 of generation 7", next)
	}
	stats := fresh.Stats()
	if stats.Volumes != 2 || stats.Extents != 3 || stats.AllocatedBlocks != 16 || stats.Allocs != 3 {
		t.Fatalf("Stats() after restore = %+v, want three extents over two volumes", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	allocator := newExtentAllocator(t, testExtentConfig())
	handle := mustAttachVolume(t, allocator, "a")
	mustAllocateExtent(t, allocator, handle, 8)
	data, err := allocator.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(data))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-bitmap-snapshot"),
		data[:len(data)/2],
		data[:len(data)-1],
	}
	for i, payload := range payloads {
		if err := allocator.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := allocator.UsedBlocks(); got != 8 {
			t.Fatalf("UsedBlocks() after rejected payload %d = %d, want 8", i, got)
		}
		if got := allocator.Extents("a"); len(got) != 1 {
			t.Fatalf("Extents(a) after rejected payload %d = %+v, want one run", i, got)
		}
		if got := allocator.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", i, got)
		}
	}
	next := mustAllocateExtent(t, allocator, handle, 4)
	if next.Start != 8 || next.Generation != 4 {
		t.Fatalf("Allocate after rejected payloads = %+v, want start 8 at generation 4", next)
	}
	stats := allocator.Stats()
	if stats.Allocs != 2 || stats.Rejected != 0 || stats.Extents != 2 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live allocator untouched", stats)
	}
}

func TestParallelVolumesAllocateIndependently(t *testing.T) {
	cfg := testExtentConfig()
	cfg.MaxVolumes = 8
	allocator := newExtentAllocator(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			volumeID := fmt.Sprintf("v%d", index)
			handle, err := allocator.AttachVolume(volumeID)
			if err != nil {
				failures <- fmt.Errorf("AttachVolume(%s): %w", volumeID, err)
				return
			}
			if _, err := allocator.Allocate(handle, 4); err != nil {
				failures <- fmt.Errorf("Allocate(%s): %w", volumeID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel volume: %v", err)
	}
	if got := allocator.VolumeCount(); got != workers {
		t.Fatalf("VolumeCount() = %d, want %d", got, workers)
	}
	if got := allocator.UsedBlocks(); got != workers*4 {
		t.Fatalf("UsedBlocks() = %d, want %d", got, workers*4)
	}
	if got := allocator.Generation(); got != 13 {
		t.Fatalf("Generation() = %d, want 13 after six attaches and six allocations", got)
	}
	audit := allocator.Reconcile()
	if !audit.Consistent || audit.Volumes != workers || audit.Extents != workers || audit.AllocatedBlocks != workers*4 || audit.BitmapUsed != workers*4 {
		t.Fatalf("Reconcile() = %+v, want six consistent volumes", audit)
	}
	stats := allocator.Stats()
	if stats.Volumes != workers || stats.Attached != workers || stats.Extents != workers || stats.Allocs != workers || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six attached volumes with one extent each", stats)
	}
}
