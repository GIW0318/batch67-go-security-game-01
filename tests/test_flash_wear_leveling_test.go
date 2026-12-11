package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-flash-wear-leveling"
)

func testWearConfig() impl.WearConfig {
	return impl.WearConfig{
		MaxBlocks:     4,
		PagesPerBlock: 4,
		MaxWear:       2,
	}
}

func mustRegisterBlock(t *testing.T, l *impl.WearLeveler, id int) impl.Block {
	t.Helper()
	block, err := l.RegisterBlock(id)
	if err != nil {
		t.Fatalf("RegisterBlock(%d) failed: %v", id, err)
	}
	return block
}

func mustWritePage(t *testing.T, l *impl.WearLeveler, logicalID, payload string) impl.Page {
	t.Helper()
	page, err := l.WritePage(logicalID, payload)
	if err != nil {
		t.Fatalf("WritePage(%q) failed: %v", logicalID, err)
	}
	return page
}

func TestNewLevelerStartsEmpty(t *testing.T) {
	l := impl.NewWearLeveler(testWearConfig())
	block := mustRegisterBlock(t, l, 1)
	if block.ID != 1 || block.State != impl.BlockFree || block.EraseCount != 0 || block.ValidPages != 0 || block.Capacity != 4 {
		t.Fatalf("block = %+v, want a fresh four-slot block", block)
	}
	if stats := l.Stats(); stats.Blocks != 1 || stats.Active != 0 || stats.Pages != 0 {
		t.Fatalf("stats = %+v, want one empty block", stats)
	}
}

func TestConfigureReplacesWearLimits(t *testing.T) {
	l := impl.NewWearLeveler(testWearConfig())
	cfg := impl.WearConfig{MaxBlocks: 8, PagesPerBlock: 6, MaxWear: 4}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	block := mustRegisterBlock(t, l, 2)
	if block.Capacity != 6 {
		t.Fatalf("block = %+v, want the new six-slot capacity", block)
	}
}

func TestConfigureRejectsInvalidLimits(t *testing.T) {
	l := impl.NewWearLeveler(testWearConfig())
	cases := []impl.WearConfig{
		{MaxBlocks: 0, PagesPerBlock: 4, MaxWear: 2},
		{MaxBlocks: 2, PagesPerBlock: 0, MaxWear: 2},
		{MaxBlocks: 2, PagesPerBlock: 4, MaxWear: 0},
	}
	for i, cfg := range cases {
		if err := l.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d error = %v, want ErrInvalidArgument", i, err)
		}
	}
}

func TestRegisterBlockAddsFreeBlock(t *testing.T) {
	l := impl.NewWearLeveler(testWearConfig())
	mustRegisterBlock(t, l, 3)
	stored, ok := l.Block(3)
	if !ok || stored.State != impl.BlockFree || stored.Capacity != 4 {
		t.Fatalf("stored block = %+v/%v, want the free block", stored, ok)
	}
	if got := l.FreeSlots(3); got != 4 {
		t.Fatalf("FreeSlots = %d, want 4", got)
	}
	if blocks := l.Blocks(); len(blocks) != 1 || blocks[0].ID != 3 {
		t.Fatalf("Blocks = %+v, want the single block", blocks)
	}
}

func TestWritePageAllocatesIntoFreeBlock(t *testing.T) {
	l := impl.NewWearLeveler(testWearConfig())
	mustRegisterBlock(t, l, 4)
	page := mustWritePage(t, l, "page-a", "alpha")
	if page.LogicalID != "page-a" || page.BlockID != 4 || page.Index != 0 || page.Payload != "alpha" {
		t.Fatalf("page = %+v, want alpha in block 4 slot 0", page)
	}
	stored, ok := l.ReadPage("page-a")
	if !ok || stored.Payload != "alpha" || stored.BlockID != 4 {
		t.Fatalf("read page = %+v/%v, want the stored page", stored, ok)
	}
	block, ok := l.Block(4)
	if !ok || block.State != impl.BlockActive || block.ValidPages != 1 {
		t.Fatalf("block = %+v/%v, want one valid page", block, ok)
	}
	if stats := l.Stats(); stats.Pages != 1 || stats.Active != 1 {
		t.Fatalf("stats = %+v, want one live page", stats)
	}
}

func TestRewriteInvalidatesOldSlot(t *testing.T) {
	l := impl.NewWearLeveler(testWearConfig())
	mustRegisterBlock(t, l, 5)
	mustWritePage(t, l, "page-b", "old")
	page := mustWritePage(t, l, "page-b", "new")
	if page.Index != 1 || page.Payload != "new" {
		t.Fatalf("page = %+v, want the rewritten page at slot 1", page)
	}
	block, ok := l.Block(5)
	if !ok || block.ValidPages != 1 {
		t.Fatalf("block = %+v/%v, want one valid page after rewrite", block, ok)
	}
	if stats := l.Stats(); stats.Pages != 1 || stats.Invalid != 1 {
		t.Fatalf("stats = %+v, want one live page and one invalid slot", stats)
	}
}

func TestInvalidateFreesLogicalPage(t *testing.T) {
	l := impl.NewWearLeveler(testWearConfig())
	mustRegisterBlock(t, l, 6)
	mustWritePage(t, l, "page-c", "value")
	freed, err := l.Invalidate("page-c")
	if err != nil {
		t.Fatalf("Invalidate failed: %v", err)
	}
	if freed.LogicalID != "page-c" {
		t.Fatalf("page = %+v, want the invalidated page", freed)
	}
	if _, ok := l.ReadPage("page-c"); ok {
		t.Fatalf("ReadPage after invalidate = true, want false")
	}
	block, ok := l.Block(6)
	if !ok || block.ValidPages != 0 {
		t.Fatalf("block = %+v/%v, want no valid pages", block, ok)
	}
}

func TestPlanGCPicksInvalidHeavyBlock(t *testing.T) {
	l := impl.NewWearLeveler(testWearConfig())
	mustRegisterBlock(t, l, 1)
	mustRegisterBlock(t, l, 2)
	for i := 0; i < 4; i++ {
		mustWritePage(t, l, fmt.Sprintf("hot-%d", i), "value")
	}
	mustWritePage(t, l, "cold-0", "value")
	for i := 0; i < 2; i++ {
		if _, err := l.Invalidate(fmt.Sprintf("hot-%d", i)); err != nil {
			t.Fatalf("Invalidate hot-%d failed: %v", i, err)
		}
	}
	candidate, ok := l.PlanGC()
	if !ok || candidate.ID != 1 || candidate.ValidPages != 2 {
		t.Fatalf("candidate = %+v/%v, want block 1 with two valid pages", candidate, ok)
	}
}

func TestCollectGarbageMovesValidPages(t *testing.T) {
	l := impl.NewWearLeveler(testWearConfig())
	mustRegisterBlock(t, l, 1)
	mustRegisterBlock(t, l, 2)
	for i := 0; i < 4; i++ {
		mustWritePage(t, l, fmt.Sprintf("page-%d", i), "value")
	}
	mustWritePage(t, l, "tail", "value")
	for i := 0; i < 2; i++ {
		if _, err := l.Invalidate(fmt.Sprintf("page-%d", i)); err != nil {
			t.Fatalf("Invalidate page-%d failed: %v", i, err)
		}
	}
	result, err := l.CollectGarbage(1, 2)
	if err != nil {
		t.Fatalf("CollectGarbage failed: %v", err)
	}
	if result.Source != 1 || result.Target != 2 || result.Moved != 2 || !result.Erased || result.Wear != 1 {
		t.Fatalf("result = %+v, want two pages moved and one erase", result)
	}
	source, ok := l.Block(1)
	if !ok || source.State != impl.BlockFree || source.EraseCount != 1 || source.ValidPages != 0 {
		t.Fatalf("source block = %+v/%v, want the erased free block", source, ok)
	}
	moved, ok := l.ReadPage("page-2")
	if !ok || moved.BlockID != 2 {
		t.Fatalf("page-2 = %+v/%v, want it remapped to block 2", moved, ok)
	}
	if stats := l.Stats(); stats.GCs != 1 || stats.Moved != 2 || stats.Erased != 1 {
		t.Fatalf("stats = %+v, want one collection", stats)
	}
}

func TestRegisterBlockRejectsDuplicateID(t *testing.T) {
	l := impl.NewWearLeveler(testWearConfig())
	mustRegisterBlock(t, l, 7)
	if _, err := l.RegisterBlock(7); !errors.Is(err, impl.ErrBlockExists) {
		t.Fatalf("duplicate block error = %v, want ErrBlockExists", err)
	}
	if got := l.Stats().Blocks; got != 1 {
		t.Fatalf("Blocks = %d, want the original block only", got)
	}
}

func TestUnknownPageAndBlockRejected(t *testing.T) {
	l := impl.NewWearLeveler(testWearConfig())
	mustRegisterBlock(t, l, 8)
	mustRegisterBlock(t, l, 9)
	if _, err := l.Invalidate("missing"); !errors.Is(err, impl.ErrPageNotFound) {
		t.Fatalf("unknown page error = %v, want ErrPageNotFound", err)
	}
	if _, err := l.CollectGarbage(99, 8); !errors.Is(err, impl.ErrBlockNotFound) {
		t.Fatalf("unknown block error = %v, want ErrBlockNotFound", err)
	}
	if _, err := l.CollectGarbage(8, 8); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("same block error = %v, want ErrInvalidArgument", err)
	}
	if stats := l.Stats(); stats.GCs != 0 {
		t.Fatalf("stats = %+v, want no collections", stats)
	}
}

func TestBlockCapEnforced(t *testing.T) {
	cfg := testWearConfig()
	cfg.MaxBlocks = 2
	l := impl.NewWearLeveler(cfg)
	mustRegisterBlock(t, l, 1)
	mustRegisterBlock(t, l, 2)
	if _, err := l.RegisterBlock(3); !errors.Is(err, impl.ErrBlockCap) {
		t.Fatalf("block cap error = %v, want ErrBlockCap", err)
	}
	if stats := l.Stats(); stats.Blocks != 2 {
		t.Fatalf("stats = %+v, want two blocks", stats)
	}
}

func TestWearBudgetEnforced(t *testing.T) {
	cfg := testWearConfig()
	cfg.MaxWear = 1
	l := impl.NewWearLeveler(cfg)
	mustRegisterBlock(t, l, 1)
	mustRegisterBlock(t, l, 2)
	for i := 0; i < 4; i++ {
		mustWritePage(t, l, fmt.Sprintf("gone-%d", i), "value")
	}
	for i := 0; i < 4; i++ {
		if _, err := l.Invalidate(fmt.Sprintf("gone-%d", i)); err != nil {
			t.Fatalf("Invalidate gone-%d failed: %v", i, err)
		}
	}
	if _, err := l.CollectGarbage(1, 2); err != nil {
		t.Fatalf("first CollectGarbage failed: %v", err)
	}
	if _, err := l.CollectGarbage(1, 2); !errors.Is(err, impl.ErrWearLimit) {
		t.Fatalf("second erase error = %v, want ErrWearLimit", err)
	}
	if got := l.EraseCount(1); got != 1 {
		t.Fatalf("EraseCount = %d, want the single erase", got)
	}
}

func TestSnapshotRestoresMappingsAndWear(t *testing.T) {
	l := impl.NewWearLeveler(testWearConfig())
	mustRegisterBlock(t, l, 1)
	mustRegisterBlock(t, l, 2)
	for i := 0; i < 4; i++ {
		mustWritePage(t, l, fmt.Sprintf("snap-%d", i), "value")
	}
	mustWritePage(t, l, "snap-tail", "tail")
	if _, err := l.Invalidate("snap-0"); err != nil {
		t.Fatalf("Invalidate failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewWearLeveler(testWearConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	page, ok := restored.ReadPage("snap-tail")
	if !ok || page.BlockID != 2 || page.Payload != "tail" {
		t.Fatalf("restored page = %+v/%v, want the tail page in block 2", page, ok)
	}
	block, ok := restored.Block(2)
	if !ok || block.ValidPages != 1 || block.State != impl.BlockActive {
		t.Fatalf("restored block = %+v/%v, want one valid page", block, ok)
	}
	if got := restored.FreeSlots(1); got != 1 {
		t.Fatalf("FreeSlots = %d, want the one released slot", got)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentWritesOnDifferentPages(t *testing.T) {
	l := impl.NewWearLeveler(testWearConfig())
	for id := 1; id <= 4; id++ {
		mustRegisterBlock(t, l, id)
	}
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = l.WritePage(fmt.Sprintf("page-%02d", i), fmt.Sprintf("payload-%d", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("write %d failed: %v", i, err)
		}
	}
	if got := len(l.Pages()); got != workers {
		t.Fatalf("Pages = %d, want %d", got, workers)
	}
	if stats := l.Stats(); stats.Pages != workers || stats.Active != 2 {
		t.Fatalf("stats = %+v, want %d live pages across two active blocks", stats, workers)
	}
}
