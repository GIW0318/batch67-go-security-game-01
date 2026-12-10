package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-dirty-page-index"
)

func testPageConfig() impl.PageConfig {
	return impl.PageConfig{
		PageSize:     64,
		MaxPages:     16,
		FlushBudget:  2,
		ExpireBudget: 4,
		MaxPending:   2,
	}
}

func newDirtyIndex(t *testing.T, cfg impl.PageConfig) *impl.DirtyPageIndex {
	t.Helper()
	index := impl.NewDirtyPageIndex(cfg)
	if index == nil {
		t.Fatal("NewDirtyPageIndex returned nil")
	}
	return index
}

func mustWritePage(t *testing.T, index *impl.DirtyPageIndex, pageID int, data string) impl.PageInfo {
	t.Helper()
	info, err := index.Write(pageID, []byte(data))
	if err != nil {
		t.Fatalf("Write(%d, %q): %v", pageID, data, err)
	}
	return info
}

func TestNewIndexStartsEmpty(t *testing.T) {
	cfg := testPageConfig()
	index := newDirtyIndex(t, cfg)
	if got := index.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := index.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := index.PageCount(); got != 0 {
		t.Fatalf("PageCount() = %d, want 0", got)
	}
	if got := index.DirtyCount(); got != 0 {
		t.Fatalf("DirtyCount() = %d, want 0", got)
	}
	if got := index.DirtyBytes(); got != 0 {
		t.Fatalf("DirtyBytes() = %d, want 0", got)
	}
	if got := index.PendingFlushes(); got != 0 {
		t.Fatalf("PendingFlushes() = %d, want 0", got)
	}
	if got := index.Pages(); len(got) != 0 {
		t.Fatalf("Pages() = %v, want no pages", got)
	}
	if got := index.DirtyQueue(); len(got) != 0 {
		t.Fatalf("DirtyQueue() = %v, want an empty queue", got)
	}
	stats := index.Stats()
	if stats.Pages != 0 || stats.Dirty != 0 || stats.DirtyBytes != 0 || stats.Queue != 0 || stats.Writes != 0 || stats.Flushes != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty index at generation 1", stats)
	}
	report := index.Reconcile()
	if !report.Consistent || report.Pages != 0 || report.Dirty != 0 || report.Queue != 0 || report.DirtyBytes != 0 || report.Generation != 1 {
		t.Fatalf("Reconcile() = %+v, want a consistent empty index", report)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testPageConfig()
	index := newDirtyIndex(t, cfg)
	wider := cfg
	wider.MaxPages = 32
	wider.FlushBudget = 4
	wider.ExpireBudget = 8
	wider.MaxPending = 4
	if err := index.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := index.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := index.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	mustWritePage(t, index, 1, "ab")
	if got := index.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after one write", got)
	}
	tooSmall := wider
	tooSmall.PageSize = 1
	if err := index.Configure(tooSmall); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure with a page size smaller than stored content = %v, want ErrInvalidArgument", err)
	}
	if got := index.Config(); got != wider {
		t.Fatalf("Config() after the rejected configuration = %+v, want %+v", got, wider)
	}
	if got := index.Generation(); got != 3 {
		t.Fatalf("Generation() after the rejected configuration = %d, want 3", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testPageConfig()
	index := newDirtyIndex(t, cfg)
	cases := []struct {
		name string
		cfg  impl.PageConfig
	}{
		{"zero page size", impl.PageConfig{PageSize: 0, MaxPages: 8, FlushBudget: 2, ExpireBudget: 2, MaxPending: 2}},
		{"zero pages", impl.PageConfig{PageSize: 64, MaxPages: 0, FlushBudget: 2, ExpireBudget: 2, MaxPending: 2}},
		{"negative flush budget", impl.PageConfig{PageSize: 64, MaxPages: 8, FlushBudget: -1, ExpireBudget: 2, MaxPending: 2}},
		{"zero expire budget", impl.PageConfig{PageSize: 64, MaxPages: 8, FlushBudget: 2, ExpireBudget: 0, MaxPending: 2}},
		{"negative pending", impl.PageConfig{PageSize: 64, MaxPages: 8, FlushBudget: 2, ExpireBudget: 2, MaxPending: -3}},
	}
	for _, testCase := range cases {
		if err := index.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := index.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := index.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := index.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := index.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestWriteStoresPageContent(t *testing.T) {
	index := newDirtyIndex(t, testPageConfig())
	info := mustWritePage(t, index, 3, "abc")
	want := impl.PageInfo{PageID: 3, Bytes: 3, Version: 1, Dirty: true, Flushes: 0, Generation: 2}
	if info != want {
		t.Fatalf("Write = %+v, want %+v", info, want)
	}
	data, ok := index.Read(3)
	if !ok || string(data) != "abc" {
		t.Fatalf("Read(3) = %q/%v, want abc", data, ok)
	}
	if got := index.PageCount(); got != 1 {
		t.Fatalf("PageCount() = %d, want 1", got)
	}
	if got := index.DirtyCount(); got != 1 {
		t.Fatalf("DirtyCount() = %d, want 1", got)
	}
	if got := index.DirtyBytes(); got != 3 {
		t.Fatalf("DirtyBytes() = %d, want 3", got)
	}
	if got := index.Pages(); len(got) != 1 || got[0] != 3 {
		t.Fatalf("Pages() = %v, want [3]", got)
	}
	if got := index.DirtyQueue(); len(got) != 1 || got[0] != 3 {
		t.Fatalf("DirtyQueue() = %v, want [3]", got)
	}
	stored, ok := index.PageInfoOf(3)
	if !ok || stored.Bytes != 3 || !stored.Dirty || stored.Version != 1 {
		t.Fatalf("PageInfoOf(3) = %+v/%v, want a dirty three byte page", stored, ok)
	}
	if _, ok := index.Read(4); ok {
		t.Fatal("Read(4) reported content for a page that was never written")
	}
	stats := index.Stats()
	if stats.Pages != 1 || stats.Dirty != 1 || stats.DirtyBytes != 3 || stats.Queue != 1 || stats.Writes != 1 || stats.WriteBytes != 3 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one dirty page of three bytes", stats)
	}
}

func TestRewriteMovesPageToQueueTail(t *testing.T) {
	index := newDirtyIndex(t, testPageConfig())
	mustWritePage(t, index, 1, "a")
	mustWritePage(t, index, 2, "bb")
	info := mustWritePage(t, index, 1, "ccc")
	if info.Version != 2 || info.Bytes != 3 || info.Generation != 4 {
		t.Fatalf("second Write(1) = %+v, want version 2 at generation 4", info)
	}
	if data, ok := index.Read(1); !ok || string(data) != "ccc" {
		t.Fatalf("Read(1) = %q/%v, want ccc", data, ok)
	}
	if got := index.DirtyQueue(); len(got) != 2 || got[0] != 2 || got[1] != 1 {
		t.Fatalf("DirtyQueue() = %v, want [2 1] after the rewrite", got)
	}
	if got := index.DirtyCount(); got != 2 {
		t.Fatalf("DirtyCount() = %d, want 2", got)
	}
	if got := index.DirtyBytes(); got != 5 {
		t.Fatalf("DirtyBytes() = %d, want 5", got)
	}
	stats := index.Stats()
	if stats.Writes != 3 || stats.WriteBytes != 6 || stats.Queue != 2 {
		t.Fatalf("Stats() = %+v, want three writes of six bytes", stats)
	}
}

func TestFlushClearsDirtyAndKeepsContent(t *testing.T) {
	index := newDirtyIndex(t, testPageConfig())
	mustWritePage(t, index, 4, "abcd")
	receipt, err := index.Flush(4)
	if err != nil {
		t.Fatalf("Flush(4): %v", err)
	}
	want := impl.FlushReceipt{PageID: 4, Bytes: 4, Version: 1, QueueLeft: 0, Generation: 3}
	if receipt != want {
		t.Fatalf("Flush(4) = %+v, want %+v", receipt, want)
	}
	if index.IsDirty(4) {
		t.Fatal("IsDirty(4) = true after an accepted write-back")
	}
	if got := index.DirtyCount(); got != 0 {
		t.Fatalf("DirtyCount() = %d, want 0", got)
	}
	if got := index.DirtyBytes(); got != 0 {
		t.Fatalf("DirtyBytes() = %d, want 0", got)
	}
	if got := index.DirtyQueue(); len(got) != 0 {
		t.Fatalf("DirtyQueue() = %v, want an empty queue", got)
	}
	if data, ok := index.Read(4); !ok || string(data) != "abcd" {
		t.Fatalf("Read(4) = %q/%v, want abcd", data, ok)
	}
	if data, err := index.ReadBack(4); err != nil || string(data) != "abcd" {
		t.Fatalf("ReadBack(4) = %q/%v, want abcd", data, err)
	}
	if _, err := index.Flush(4); !errors.Is(err, impl.ErrPageClean) {
		t.Fatalf("second Flush(4) = %v, want ErrPageClean", err)
	}
	stats := index.Stats()
	if stats.Dirty != 0 || stats.Queue != 0 || stats.Flushes != 1 || stats.FlushedBytes != 4 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one accepted write-back and one rejection", stats)
	}
}

func TestBeginCommitAndAbortFlush(t *testing.T) {
	index := newDirtyIndex(t, testPageConfig())
	mustWritePage(t, index, 3, "one")
	mustWritePage(t, index, 5, "two")
	if got := index.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 before any write-back", got)
	}
	token, err := index.BeginFlush(3)
	if err != nil {
		t.Fatalf("BeginFlush(3): %v", err)
	}
	if token.ID == "" || token.PageID != 3 || token.Version != 1 {
		t.Fatalf("BeginFlush(3) = %+v, want a token for page 3 at version 1", token)
	}
	if got := index.PendingFlushes(); got != 1 {
		t.Fatalf("PendingFlushes() = %d, want 1", got)
	}
	if got := index.Generation(); got != 3 {
		t.Fatalf("Generation() after BeginFlush = %d, want 3", got)
	}
	if !index.IsDirty(3) {
		t.Fatal("IsDirty(3) = false while a write-back is only prepared")
	}
	if _, err := index.BeginFlush(3); !errors.Is(err, impl.ErrFlushOpen) {
		t.Fatalf("second BeginFlush(3) = %v, want ErrFlushOpen", err)
	}
	receipt, err := index.CommitFlush(token)
	if err != nil {
		t.Fatalf("CommitFlush: %v", err)
	}
	if receipt.PageID != 3 || receipt.Bytes != 3 || receipt.Version != 1 || receipt.QueueLeft != 1 || receipt.Generation != 4 {
		t.Fatalf("CommitFlush = %+v, want page 3 written back at generation 4", receipt)
	}
	if got := index.PendingFlushes(); got != 0 {
		t.Fatalf("PendingFlushes() = %d, want 0", got)
	}
	if index.IsDirty(3) {
		t.Fatal("IsDirty(3) = true after CommitFlush")
	}
	if data, err := index.ReadBack(3); err != nil || string(data) != "one" {
		t.Fatalf("ReadBack(3) = %q/%v, want one", data, err)
	}
	if got := index.DirtyQueue(); len(got) != 1 || got[0] != 5 {
		t.Fatalf("DirtyQueue() = %v, want [5]", got)
	}
	if _, err := index.BeginFlush(3); !errors.Is(err, impl.ErrPageClean) {
		t.Fatalf("BeginFlush(3) on a clean page = %v, want ErrPageClean", err)
	}
	second, err := index.BeginFlush(5)
	if err != nil {
		t.Fatalf("BeginFlush(5): %v", err)
	}
	if err := index.AbortFlush(second); err != nil {
		t.Fatalf("AbortFlush: %v", err)
	}
	if got := index.PendingFlushes(); got != 0 {
		t.Fatalf("PendingFlushes() after the abort = %d, want 0", got)
	}
	if !index.IsDirty(5) {
		t.Fatal("IsDirty(5) = false after an aborted write-back")
	}
	if got := index.DirtyQueue(); len(got) != 1 || got[0] != 5 {
		t.Fatalf("DirtyQueue() after the abort = %v, want [5]", got)
	}
	if _, err := index.CommitFlush(second); !errors.Is(err, impl.ErrFlushMissing) {
		t.Fatalf("CommitFlush after the abort = %v, want ErrFlushMissing", err)
	}
	stats := index.Stats()
	if stats.Flushes != 1 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want one write-back and three rejections", stats)
	}
}

func TestWriteRejectsInvalidPageAndData(t *testing.T) {
	index := newDirtyIndex(t, testPageConfig())
	if _, err := index.Write(0, []byte("x")); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Write(0) = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.Write(-1, []byte("x")); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Write(-1) = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.Write(1, nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Write with empty data = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.Write(1, make([]byte, 65)); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Write larger than the page size = %v, want ErrInvalidArgument", err)
	}
	if got := index.PageCount(); got != 0 {
		t.Fatalf("PageCount() = %d, want 0 after rejected writes", got)
	}
	if got := index.DirtyCount(); got != 0 {
		t.Fatalf("DirtyCount() = %d, want 0 after rejected writes", got)
	}
	if got := index.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 after rejected writes", got)
	}
	stats := index.Stats()
	if stats.Rejected != 4 || stats.Writes != 0 || stats.WriteBytes != 0 {
		t.Fatalf("Stats() = %+v, want four rejections and no accepted writes", stats)
	}
}

func TestUnknownPageOperationsAreRejected(t *testing.T) {
	index := newDirtyIndex(t, testPageConfig())
	if _, err := index.Flush(7); !errors.Is(err, impl.ErrPageMissing) {
		t.Fatalf("Flush(7) = %v, want ErrPageMissing", err)
	}
	if _, err := index.ReadBack(7); !errors.Is(err, impl.ErrPageMissing) {
		t.Fatalf("ReadBack(7) = %v, want ErrPageMissing", err)
	}
	if _, err := index.CommitFlush(impl.FlushToken{ID: "ghost"}); !errors.Is(err, impl.ErrFlushMissing) {
		t.Fatalf("CommitFlush with an unknown token = %v, want ErrFlushMissing", err)
	}
	if err := index.AbortFlush(impl.FlushToken{ID: "ghost"}); !errors.Is(err, impl.ErrFlushMissing) {
		t.Fatalf("AbortFlush with an unknown token = %v, want ErrFlushMissing", err)
	}
	if _, ok := index.Read(7); ok {
		t.Fatal("Read(7) reported content for an unknown page")
	}
	if _, ok := index.PageInfoOf(7); ok {
		t.Fatal("PageInfoOf(7) reported an unknown page")
	}
	if index.IsDirty(7) {
		t.Fatal("IsDirty(7) = true for an unknown page")
	}
	stats := index.Stats()
	if stats.Rejected != 4 || stats.Pages != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want four rejections and no state change", stats)
	}
}

func TestPageCapacityIsEnforced(t *testing.T) {
	cfg := testPageConfig()
	cfg.MaxPages = 2
	cfg.FlushBudget = 1
	index := newDirtyIndex(t, cfg)
	mustWritePage(t, index, 1, "a")
	mustWritePage(t, index, 2, "b")
	if _, err := index.Write(3, []byte("c")); !errors.Is(err, impl.ErrPageCapacity) {
		t.Fatalf("Write beyond the page ceiling = %v, want ErrPageCapacity", err)
	}
	if got := index.PageCount(); got != 2 {
		t.Fatalf("PageCount() = %d, want 2", got)
	}
	if got := index.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3", got)
	}
	rewritten := mustWritePage(t, index, 1, "aa")
	if rewritten.Version != 2 || rewritten.Generation != 4 || rewritten.Bytes != 2 {
		t.Fatalf("Write on an existing page = %+v, want a rewrite at generation 4", rewritten)
	}
	if got := index.PageCount(); got != 2 {
		t.Fatalf("PageCount() = %d, want 2 after the rewrite", got)
	}
	if _, err := index.Flush(1); err != nil {
		t.Fatalf("Flush(1): %v", err)
	}
	report, err := index.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if report.Examined != 2 || report.Evicted != 1 || report.Bytes != 2 || report.DirtySkipped != 1 || report.BudgetLeft != 2 {
		t.Fatalf("Expire = %+v, want page 1 evicted and page 2 skipped", report)
	}
	if got := index.PageCount(); got != 1 {
		t.Fatalf("PageCount() = %d, want 1 after the eviction", got)
	}
	if info := mustWritePage(t, index, 3, "c"); info.PageID != 3 || info.Version != 1 {
		t.Fatalf("Write after the eviction = %+v, want a fresh page 3", info)
	}
	stats := index.Stats()
	if stats.Rejected != 1 || stats.Expired != 1 || stats.Pages != 2 {
		t.Fatalf("Stats() = %+v, want one rejection and one eviction", stats)
	}
}

func TestFlushAllStaysWithinBudget(t *testing.T) {
	cfg := testPageConfig()
	cfg.FlushBudget = 2
	index := newDirtyIndex(t, cfg)
	for pageID := 1; pageID <= 5; pageID++ {
		mustWritePage(t, index, pageID, fmt.Sprintf("p%d", pageID))
	}
	if got := index.Generation(); got != 6 {
		t.Fatalf("Generation() = %d, want 6 after five writes", got)
	}
	first, err := index.FlushAll()
	if err != nil {
		t.Fatalf("FlushAll: %v", err)
	}
	if first.Examined != 2 || first.Flushed != 2 || first.Bytes != 4 || first.BudgetLeft != 0 || first.Generation != 7 {
		t.Fatalf("first FlushAll = %+v, want two pages written back at generation 7", first)
	}
	second, err := index.FlushAll()
	if err != nil {
		t.Fatalf("second FlushAll: %v", err)
	}
	if second.Examined != 2 || second.Flushed != 2 || second.Bytes != 4 || second.BudgetLeft != 0 || second.Generation != 8 {
		t.Fatalf("second FlushAll = %+v, want two pages written back at generation 8", second)
	}
	third, err := index.FlushAll()
	if err != nil {
		t.Fatalf("third FlushAll: %v", err)
	}
	if third.Examined != 1 || third.Flushed != 1 || third.Bytes != 2 || third.BudgetLeft != 1 || third.Generation != 9 {
		t.Fatalf("third FlushAll = %+v, want the last page written back at generation 9", third)
	}
	empty, err := index.FlushAll()
	if err != nil {
		t.Fatalf("empty FlushAll: %v", err)
	}
	if empty.Examined != 0 || empty.Flushed != 0 || empty.Bytes != 0 || empty.BudgetLeft != cfg.FlushBudget || empty.Generation != 9 {
		t.Fatalf("empty FlushAll = %+v, want no change at generation 9", empty)
	}
	if got := index.DirtyCount(); got != 0 {
		t.Fatalf("DirtyCount() = %d, want 0", got)
	}
	if got := index.DirtyQueue(); len(got) != 0 {
		t.Fatalf("DirtyQueue() = %v, want an empty queue", got)
	}
	if data, err := index.ReadBack(5); err != nil || string(data) != "p5" {
		t.Fatalf("ReadBack(5) = %q/%v, want p5", data, err)
	}
	stats := index.Stats()
	if stats.Flushes != 5 || stats.FlushedBytes != 10 || stats.Dirty != 0 || stats.Queue != 0 {
		t.Fatalf("Stats() = %+v, want five write-backs of ten bytes", stats)
	}
}

func TestExpireEvictsOnlyCleanPages(t *testing.T) {
	cfg := testPageConfig()
	cfg.ExpireBudget = 3
	index := newDirtyIndex(t, cfg)
	mustWritePage(t, index, 1, "aa")
	mustWritePage(t, index, 2, "bbb")
	mustWritePage(t, index, 3, "cccc")
	mustWritePage(t, index, 4, "d")
	if _, err := index.Flush(1); err != nil {
		t.Fatalf("Flush(1): %v", err)
	}
	if _, err := index.Flush(2); err != nil {
		t.Fatalf("Flush(2): %v", err)
	}
	if got := index.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7 before the expiry pass", got)
	}
	report, err := index.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if report.Examined != 3 || report.Evicted != 2 || report.Bytes != 5 || report.DirtySkipped != 1 || report.BudgetLeft != 0 || report.Generation != 8 {
		t.Fatalf("Expire = %+v, want two clean pages evicted at generation 8", report)
	}
	if got := index.PageCount(); got != 2 {
		t.Fatalf("PageCount() = %d, want 2", got)
	}
	if got := index.DirtyCount(); got != 2 {
		t.Fatalf("DirtyCount() = %d, want 2", got)
	}
	if _, ok := index.Read(1); ok {
		t.Fatal("Read(1) reported an evicted page")
	}
	if _, err := index.ReadBack(1); !errors.Is(err, impl.ErrPageMissing) {
		t.Fatalf("ReadBack(1) after the eviction = %v, want ErrPageMissing", err)
	}
	second, err := index.Expire()
	if err != nil {
		t.Fatalf("second Expire: %v", err)
	}
	if second.Examined != 2 || second.Evicted != 0 || second.Bytes != 0 || second.DirtySkipped != 2 || second.BudgetLeft != 1 || second.Generation != 8 {
		t.Fatalf("second Expire = %+v, want the dirty pages kept at generation 8", second)
	}
	stats := index.Stats()
	if stats.Expired != 2 || stats.Pages != 2 || stats.Dirty != 2 || stats.Generation != 8 {
		t.Fatalf("Stats() = %+v, want two evictions and two dirty pages", stats)
	}
}

func TestSnapshotRoundTripKeepsPages(t *testing.T) {
	cfg := testPageConfig()
	index := newDirtyIndex(t, cfg)
	mustWritePage(t, index, 2, "alpha")
	mustWritePage(t, index, 5, "beta")
	if _, err := index.Flush(2); err != nil {
		t.Fatalf("Flush(2): %v", err)
	}
	data, err := index.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewDirtyPageIndex(impl.PageConfig{PageSize: 8, MaxPages: 8, FlushBudget: 1, ExpireBudget: 1, MaxPending: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.PageCount(); got != 2 {
		t.Fatalf("PageCount() after restore = %d, want 2", got)
	}
	if got := fresh.DirtyCount(); got != 1 {
		t.Fatalf("DirtyCount() after restore = %d, want 1", got)
	}
	if got := fresh.Generation(); got != 4 {
		t.Fatalf("Generation() after restore = %d, want 4", got)
	}
	if content, ok := fresh.Read(2); !ok || string(content) != "alpha" {
		t.Fatalf("Read(2) after restore = %q/%v, want alpha", content, ok)
	}
	if content, ok := fresh.Read(5); !ok || string(content) != "beta" {
		t.Fatalf("Read(5) after restore = %q/%v, want beta", content, ok)
	}
	if content, err := fresh.ReadBack(2); err != nil || string(content) != "alpha" {
		t.Fatalf("ReadBack(2) after restore = %q/%v, want alpha", content, err)
	}
	stats := fresh.Stats()
	if stats.Writes != 2 || stats.Flushes != 1 || stats.Pages != 2 {
		t.Fatalf("Stats() after restore = %+v, want two writes and one write-back", stats)
	}
	if info := mustWritePage(t, fresh, 7, "gamma"); info.Generation != 5 {
		t.Fatalf("Write after restore = %+v, want generation 5", info)
	}
	receipt, err := fresh.Flush(5)
	if err != nil {
		t.Fatalf("Flush(5) after restore: %v", err)
	}
	if receipt.Generation != 6 || receipt.Bytes != 4 {
		t.Fatalf("Flush(5) after restore = %+v, want four bytes at generation 6", receipt)
	}
	if content, err := fresh.ReadBack(5); err != nil || string(content) != "beta" {
		t.Fatalf("ReadBack(5) after restore = %q/%v, want beta", content, err)
	}
	if got := fresh.DirtyCount(); got != 1 {
		t.Fatalf("DirtyCount() after the writes = %d, want 1", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	index := newDirtyIndex(t, testPageConfig())
	mustWritePage(t, index, 2, "alpha")
	mustWritePage(t, index, 5, "beta")
	if _, err := index.Flush(5); err != nil {
		t.Fatalf("Flush(5): %v", err)
	}
	good, err := index.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-page-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := index.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if content, ok := index.Read(2); !ok || string(content) != "alpha" {
			t.Fatalf("Read(2) after rejected payload %d = %q/%v, want alpha", i, content, ok)
		}
		if got := index.DirtyCount(); got != 1 {
			t.Fatalf("DirtyCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := index.Generation(); got != 4 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 4", i, got)
		}
	}
	if info := mustWritePage(t, index, 9, "x"); info.Generation != 5 {
		t.Fatalf("Write after rejected payloads = %+v, want generation 5", info)
	}
	if got := index.PageCount(); got != 3 {
		t.Fatalf("PageCount() = %d, want 3", got)
	}
}

func TestParallelPagesWriteAndFlush(t *testing.T) {
	cfg := testPageConfig()
	cfg.MaxPages = 16
	cfg.MaxPending = 8
	cfg.FlushBudget = 4
	index := newDirtyIndex(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			pageID := worker + 1
			content := fmt.Sprintf("page-%d", worker)
			if _, err := index.Write(pageID, []byte(content)); err != nil {
				failures <- fmt.Errorf("Write(%d): %w", pageID, err)
				return
			}
			if _, err := index.Flush(pageID); err != nil {
				failures <- fmt.Errorf("Flush(%d): %w", pageID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel page: %v", err)
	}
	if got := index.PageCount(); got != workers {
		t.Fatalf("PageCount() = %d, want %d", got, workers)
	}
	if got := index.DirtyCount(); got != 0 {
		t.Fatalf("DirtyCount() = %d, want 0", got)
	}
	if got := index.DirtyQueue(); len(got) != 0 {
		t.Fatalf("DirtyQueue() = %v, want an empty queue", got)
	}
	if got := index.PendingFlushes(); got != 0 {
		t.Fatalf("PendingFlushes() = %d, want 0", got)
	}
	for i := 0; i < workers; i++ {
		pageID := i + 1
		want := fmt.Sprintf("page-%d", i)
		if data, err := index.ReadBack(pageID); err != nil || string(data) != want {
			t.Fatalf("ReadBack(%d) = %q/%v, want %q", pageID, data, err, want)
		}
	}
	if got := index.Generation(); got != 13 {
		t.Fatalf("Generation() = %d, want 13 after six writes and six write-backs", got)
	}
	stats := index.Stats()
	if stats.Writes != workers || stats.Flushes != workers || stats.Rejected != 0 || stats.Dirty != 0 {
		t.Fatalf("Stats() = %+v, want six accepted writes and six write-backs", stats)
	}
}
