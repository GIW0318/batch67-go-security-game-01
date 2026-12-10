package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-sparse-index-block"
)

func testSparseConfig() impl.SparseConfig {
	return impl.SparseConfig{
		BlockKeys:   4,
		MaxBlocks:   8,
		MergeBelow:  1,
		RangeBudget: 4,
	}
}

func newSparseIndex(t *testing.T, cfg impl.SparseConfig) *impl.SparseIndex {
	t.Helper()
	index := impl.NewSparseIndex(cfg)
	if index == nil {
		t.Fatal("NewSparseIndex returned nil")
	}
	return index
}

func mustPutKey(t *testing.T, index *impl.SparseIndex, key uint64, value string) impl.PutReceipt {
	t.Helper()
	receipt, err := index.Put(key, []byte(value))
	if err != nil {
		t.Fatalf("Put(%d, %q): %v", key, value, err)
	}
	return receipt
}

func TestNewIndexStartsEmpty(t *testing.T) {
	cfg := testSparseConfig()
	index := newSparseIndex(t, cfg)
	if got := index.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := index.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := index.LayoutEpoch(); got != 0 {
		t.Fatalf("LayoutEpoch() = %d, want 0", got)
	}
	if got := index.KeyCount(); got != 0 {
		t.Fatalf("KeyCount() = %d, want 0", got)
	}
	if got := index.DeletedCount(); got != 0 {
		t.Fatalf("DeletedCount() = %d, want 0", got)
	}
	if got := index.BlockCount(); got != 0 {
		t.Fatalf("BlockCount() = %d, want 0", got)
	}
	if got := index.Blocks(); len(got) != 0 {
		t.Fatalf("Blocks() = %+v, want no blocks", got)
	}
	stats := index.Stats()
	if stats.Keys != 0 || stats.Deleted != 0 || stats.Blocks != 0 || stats.Puts != 0 || stats.Compacts != 0 || stats.LayoutEpoch != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty index at generation 1", stats)
	}
	report := index.Reconcile()
	if !report.Consistent || !report.Boundaries || !report.Offsets || report.Blocks != 0 || report.Keys != 0 || report.Live != 0 || report.Deleted != 0 || report.Generation != 1 {
		t.Fatalf("Reconcile() = %+v, want a consistent empty index", report)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testSparseConfig()
	index := newSparseIndex(t, cfg)
	wider := cfg
	wider.BlockKeys = 8
	wider.MaxBlocks = 16
	wider.MergeBelow = 2
	wider.RangeBudget = 8
	if err := index.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := index.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := index.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	broken := wider
	broken.BlockKeys = 0
	if err := index.Configure(broken); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure with a zero key ceiling = %v, want ErrInvalidArgument", err)
	}
	if got := index.Config(); got != wider {
		t.Fatalf("Config() after the rejected configuration = %+v, want %+v", got, wider)
	}
	if got := index.Generation(); got != 2 {
		t.Fatalf("Generation() after the rejected configuration = %d, want 2", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testSparseConfig()
	index := newSparseIndex(t, cfg)
	cases := []struct {
		name string
		cfg  impl.SparseConfig
	}{
		{"zero keys", impl.SparseConfig{BlockKeys: 0, MaxBlocks: 4, MergeBelow: 1, RangeBudget: 2}},
		{"zero blocks", impl.SparseConfig{BlockKeys: 4, MaxBlocks: 0, MergeBelow: 1, RangeBudget: 2}},
		{"zero merge threshold", impl.SparseConfig{BlockKeys: 4, MaxBlocks: 4, MergeBelow: 0, RangeBudget: 2}},
		{"zero range budget", impl.SparseConfig{BlockKeys: 4, MaxBlocks: 4, MergeBelow: 1, RangeBudget: 0}},
		{"negative blocks", impl.SparseConfig{BlockKeys: 4, MaxBlocks: -2, MergeBelow: 1, RangeBudget: 2}},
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

func TestPutLookupAndUpdate(t *testing.T) {
	index := newSparseIndex(t, testSparseConfig())
	if got := mustPutKey(t, index, 1, "a"); got != (impl.PutReceipt{Key: 1, Block: 0, Offset: 1, Created: true, Generation: 2}) {
		t.Fatalf("Put(1) = %+v, want the first key in the first block", got)
	}
	mustPutKey(t, index, 2, "b")
	mustPutKey(t, index, 3, "c")
	mustPutKey(t, index, 4, "d")
	fifth := mustPutKey(t, index, 5, "e")
	if fifth != (impl.PutReceipt{Key: 5, Block: 1, Offset: 5, Created: true, Generation: 6}) {
		t.Fatalf("Put(5) = %+v, want the fifth key in the second block", fifth)
	}
	if got := index.KeyCount(); got != 5 {
		t.Fatalf("KeyCount() = %d, want 5", got)
	}
	if got := index.BlockCount(); got != 2 {
		t.Fatalf("BlockCount() = %d, want 2", got)
	}
	found, err := index.Lookup(3)
	if err != nil {
		t.Fatalf("Lookup(3): %v", err)
	}
	if found.Key != 3 || found.Block != 0 || found.Offset != 3 || found.Generation != 6 {
		t.Fatalf("Lookup(3) = %+v, want key 3 in block 0 at offset 3", found)
	}
	if found.Comparisons < 1 || found.Comparisons > 2 {
		t.Fatalf("Lookup(3) examined %d blocks, want one or two", found.Comparisons)
	}
	if value, ok := index.Value(3); !ok || string(value) != "c" {
		t.Fatalf("Value(3) = %q/%v, want c", value, ok)
	}
	if block, ok := index.BlockOf(5); !ok || block != 1 {
		t.Fatalf("BlockOf(5) = %d/%v, want block 1", block, ok)
	}
	firstView, ok := index.BlockView(0)
	if !ok || firstView.FirstKey != 1 || firstView.LastKey != 4 || len(firstView.Keys) != 4 || len(firstView.Offsets) != 4 {
		t.Fatalf("BlockView(0) = %+v/%v, want keys 1 to 4", firstView, ok)
	}
	if firstView.Keys[0] != 1 || firstView.Keys[3] != 4 || firstView.Offsets[0] != 1 || firstView.Offsets[3] != 4 {
		t.Fatalf("BlockView(0) content = %v/%v, want ascending keys and offsets", firstView.Keys, firstView.Offsets)
	}
	secondView, ok := index.BlockView(1)
	if !ok || len(secondView.Keys) != 1 || secondView.Keys[0] != 5 {
		t.Fatalf("BlockView(1) = %+v/%v, want only key 5", secondView, ok)
	}
	updated := mustPutKey(t, index, 2, "bb")
	if updated != (impl.PutReceipt{Key: 2, Block: 0, Offset: 6, Created: false, Generation: 7}) {
		t.Fatalf("Put(2) again = %+v, want an update at offset 6", updated)
	}
	if got := index.KeyCount(); got != 5 {
		t.Fatalf("KeyCount() after the update = %d, want 5", got)
	}
	if value, ok := index.Value(2); !ok || string(value) != "bb" {
		t.Fatalf("Value(2) = %q/%v, want bb", value, ok)
	}
	firstView, ok = index.BlockView(0)
	if !ok || len(firstView.Keys) != 4 || firstView.Offsets[1] != 6 {
		t.Fatalf("BlockView(0) after the update = %+v/%v, want key 2 at offset 6", firstView, ok)
	}
	stats := index.Stats()
	if stats.Keys != 5 || stats.Deleted != 0 || stats.Blocks != 2 || stats.Puts != 6 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want five live keys over two blocks", stats)
	}
}

func TestDeleteHidesKey(t *testing.T) {
	index := newSparseIndex(t, testSparseConfig())
	for key := uint64(1); key <= 5; key++ {
		mustPutKey(t, index, key, fmt.Sprintf("v%d", key))
	}
	if err := index.Delete(3); err != nil {
		t.Fatalf("Delete(3): %v", err)
	}
	if _, err := index.Lookup(3); !errors.Is(err, impl.ErrKeyDeleted) {
		t.Fatalf("Lookup(3) after the deletion = %v, want ErrKeyDeleted", err)
	}
	if got := index.KeyCount(); got != 4 {
		t.Fatalf("KeyCount() = %d, want 4", got)
	}
	if got := index.DeletedCount(); got != 1 {
		t.Fatalf("DeletedCount() = %d, want 1", got)
	}
	if block, ok := index.BlockOf(3); !ok || block != 0 {
		t.Fatalf("BlockOf(3) = %d/%v, want the deleted key still placed in block 0", block, ok)
	}
	if _, ok := index.Value(3); ok {
		t.Fatal("Value(3) reported a deleted key")
	}
	if err := index.Delete(3); !errors.Is(err, impl.ErrKeyDeleted) {
		t.Fatalf("second Delete(3) = %v, want ErrKeyDeleted", err)
	}
	if err := index.Delete(9); !errors.Is(err, impl.ErrKeyMissing) {
		t.Fatalf("Delete(9) = %v, want ErrKeyMissing", err)
	}
	view, ok := index.BlockView(0)
	if !ok || len(view.Keys) != 4 || view.Keys[2] != 3 {
		t.Fatalf("BlockView(0) = %+v/%v, want the deleted key still enumerated", view, ok)
	}
	stats := index.Stats()
	if stats.Keys != 4 || stats.Deleted != 1 || stats.Deletes != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one deletion and two rejections", stats)
	}
}

func TestFlushPublishesLayout(t *testing.T) {
	index := newSparseIndex(t, testSparseConfig())
	for key := uint64(1); key <= 5; key++ {
		mustPutKey(t, index, key, "x")
	}
	report, err := index.Flush()
	if err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if report != (impl.FlushReport{Blocks: 2, Keys: 5, Bytes: 5, LayoutEpoch: 1, Generation: 7}) {
		t.Fatalf("Flush = %+v, want two blocks published at layout 1", report)
	}
	if got := index.LayoutEpoch(); got != 1 {
		t.Fatalf("LayoutEpoch() = %d, want 1", got)
	}
	again, err := index.Flush()
	if err != nil {
		t.Fatalf("second Flush: %v", err)
	}
	if again != (impl.FlushReport{Blocks: 2, Keys: 5, Bytes: 5, LayoutEpoch: 1, Generation: 7}) {
		t.Fatalf("second Flush = %+v, want no change", again)
	}
	mustPutKey(t, index, 6, "yy")
	third, err := index.Flush()
	if err != nil {
		t.Fatalf("third Flush: %v", err)
	}
	if third != (impl.FlushReport{Blocks: 2, Keys: 6, Bytes: 7, LayoutEpoch: 2, Generation: 9}) {
		t.Fatalf("third Flush = %+v, want the new key published at layout 2", third)
	}
	stats := index.Stats()
	if stats.Flushes != 3 || stats.LayoutEpoch != 2 || stats.Blocks != 2 {
		t.Fatalf("Stats() = %+v, want three flushes at layout 2", stats)
	}
}

func TestBeginCommitAndAbortCompact(t *testing.T) {
	index := newSparseIndex(t, testSparseConfig())
	for key := uint64(1); key <= 5; key++ {
		mustPutKey(t, index, key, fmt.Sprintf("v%d", key))
	}
	if err := index.Delete(5); err != nil {
		t.Fatalf("Delete(5): %v", err)
	}
	plan, err := index.BeginCompact()
	if err != nil {
		t.Fatalf("BeginCompact: %v", err)
	}
	if plan.ID == "" || len(plan.Blocks) != 2 || plan.Layout != 0 || plan.Generation != 7 {
		t.Fatalf("BeginCompact = %+v, want a plan over two blocks at generation 7", plan)
	}
	if _, err := index.BeginCompact(); !errors.Is(err, impl.ErrPlanOpen) {
		t.Fatalf("second BeginCompact = %v, want ErrPlanOpen", err)
	}
	if got := index.LayoutEpoch(); got != 0 {
		t.Fatalf("LayoutEpoch() after BeginCompact = %d, want 0", got)
	}
	report, err := index.CommitCompact(plan)
	if err != nil {
		t.Fatalf("CommitCompact: %v", err)
	}
	want := impl.CompactReport{BlocksBefore: 2, BlocksAfter: 1, Merged: 1, KeysMoved: 4, LayoutEpoch: 1, Generation: 8}
	if report != want {
		t.Fatalf("CommitCompact = %+v, want %+v", report, want)
	}
	if got := index.BlockCount(); got != 1 {
		t.Fatalf("BlockCount() = %d, want 1", got)
	}
	if got := index.KeyCount(); got != 4 {
		t.Fatalf("KeyCount() = %d, want 4", got)
	}
	if _, err := index.Lookup(5); !errors.Is(err, impl.ErrKeyMissing) {
		t.Fatalf("Lookup(5) after the compaction = %v, want ErrKeyMissing", err)
	}
	view, ok := index.BlockView(0)
	if !ok || len(view.Keys) != 4 || view.Keys[0] != 1 || view.Keys[3] != 4 {
		t.Fatalf("BlockView(0) after the compaction = %+v/%v, want keys 1 to 4", view, ok)
	}
	second, err := index.BeginCompact()
	if err != nil {
		t.Fatalf("second BeginCompact: %v", err)
	}
	if err := index.AbortCompact(second); err != nil {
		t.Fatalf("AbortCompact: %v", err)
	}
	if _, err := index.CommitCompact(second); !errors.Is(err, impl.ErrPlanMissing) {
		t.Fatalf("CommitCompact after the abort = %v, want ErrPlanMissing", err)
	}
	stats := index.Stats()
	if stats.Compacts != 1 || stats.Rejected != 2 || stats.LayoutEpoch != 1 {
		t.Fatalf("Stats() = %+v, want one compaction and two rejections", stats)
	}
}

func TestPutRejectsInvalidKeys(t *testing.T) {
	index := newSparseIndex(t, testSparseConfig())
	if _, err := index.Put(0, []byte("a")); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Put(0) = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.Put(1, nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Put with an empty value = %v, want ErrInvalidArgument", err)
	}
	mustPutKey(t, index, 2, "b")
	if _, err := index.Put(1, []byte("a")); !errors.Is(err, impl.ErrKeyOrder) {
		t.Fatalf("Put with a key below every stored key = %v, want ErrKeyOrder", err)
	}
	if got := index.KeyCount(); got != 1 {
		t.Fatalf("KeyCount() = %d, want 1", got)
	}
	if got := index.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after rejected puts", got)
	}
	stats := index.Stats()
	if stats.Rejected != 3 || stats.Puts != 1 {
		t.Fatalf("Stats() = %+v, want three rejections and one accepted put", stats)
	}
}

func TestLookupRangeRejectsBadBounds(t *testing.T) {
	cfg := testSparseConfig()
	index := newSparseIndex(t, cfg)
	for key := uint64(1); key <= 5; key++ {
		mustPutKey(t, index, key, "x")
	}
	if _, err := index.Lookup(9); !errors.Is(err, impl.ErrKeyMissing) {
		t.Fatalf("Lookup(9) = %v, want ErrKeyMissing", err)
	}
	if _, err := index.LookupRange(4, 2, 4); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("LookupRange with inverted bounds = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.LookupRange(1, 5, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("LookupRange with a zero limit = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.LookupRange(1, 5, cfg.RangeBudget+1); !errors.Is(err, impl.ErrRangeLimit) {
		t.Fatalf("LookupRange beyond the budget = %v, want ErrRangeLimit", err)
	}
	results, err := index.LookupRange(1, 5, 2)
	if err != nil {
		t.Fatalf("LookupRange(1, 5, 2): %v", err)
	}
	if len(results) != 2 || results[0].Key != 1 || results[1].Key != 2 {
		t.Fatalf("LookupRange(1, 5, 2) = %+v, want keys 1 and 2", results)
	}
	stats := index.Stats()
	if stats.Rejected != 4 || stats.Keys != 5 {
		t.Fatalf("Stats() = %+v, want four rejections and five keys", stats)
	}
}

func TestBlockLimitIsEnforced(t *testing.T) {
	cfg := testSparseConfig()
	cfg.MaxBlocks = 2
	cfg.BlockKeys = 2
	index := newSparseIndex(t, cfg)
	mustPutKey(t, index, 1, "a")
	mustPutKey(t, index, 2, "b")
	mustPutKey(t, index, 3, "c")
	mustPutKey(t, index, 4, "d")
	if _, err := index.Put(5, []byte("e")); !errors.Is(err, impl.ErrBlockLimit) {
		t.Fatalf("Put without a free block = %v, want ErrBlockLimit", err)
	}
	if got := index.BlockCount(); got != 2 {
		t.Fatalf("BlockCount() = %d, want 2", got)
	}
	if got := index.Generation(); got != 5 {
		t.Fatalf("Generation() = %d, want 5", got)
	}
	if err := index.Delete(1); err != nil {
		t.Fatalf("Delete(1): %v", err)
	}
	if err := index.Delete(2); err != nil {
		t.Fatalf("Delete(2): %v", err)
	}
	report, err := index.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	want := impl.CompactReport{BlocksBefore: 2, BlocksAfter: 1, Merged: 1, KeysMoved: 2, LayoutEpoch: 1, Generation: 8}
	if report != want {
		t.Fatalf("Compact = %+v, want %+v", report, want)
	}
	receipt := mustPutKey(t, index, 5, "e")
	if receipt.Generation != 9 {
		t.Fatalf("Put after the compaction = %+v, want generation 9", receipt)
	}
	if got := index.BlockCount(); got != 2 {
		t.Fatalf("BlockCount() = %d, want 2", got)
	}
}

func TestMergeBelowThreshold(t *testing.T) {
	cfg := testSparseConfig()
	cfg.BlockKeys = 4
	cfg.MergeBelow = 2
	index := newSparseIndex(t, cfg)
	for key := uint64(1); key <= 7; key++ {
		mustPutKey(t, index, key, fmt.Sprintf("v%d", key))
	}
	if got := index.BlockCount(); got != 2 {
		t.Fatalf("BlockCount() = %d, want 2", got)
	}
	for key := uint64(1); key <= 3; key++ {
		if err := index.Delete(key); err != nil {
			t.Fatalf("Delete(%d): %v", key, err)
		}
	}
	report, err := index.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	want := impl.CompactReport{BlocksBefore: 2, BlocksAfter: 1, Merged: 1, KeysMoved: 4, LayoutEpoch: 1, Generation: 12}
	if report != want {
		t.Fatalf("Compact = %+v, want %+v", report, want)
	}
	view, ok := index.BlockView(0)
	if !ok || len(view.Keys) != 4 || view.Keys[0] != 4 || view.Keys[3] != 7 {
		t.Fatalf("BlockView(0) = %+v/%v, want keys 4 to 7", view, ok)
	}
	blocks := index.Blocks()
	if len(blocks) != 1 || blocks[0].FirstKey != 4 || blocks[0].LastKey != 7 || blocks[0].Keys != 4 || blocks[0].Live != 4 || blocks[0].Offset != 4 {
		t.Fatalf("Blocks() = %+v, want one block from key 4 to key 7", blocks)
	}
}

func TestUnknownLookups(t *testing.T) {
	index := newSparseIndex(t, testSparseConfig())
	mustPutKey(t, index, 1, "a")
	mustPutKey(t, index, 2, "b")
	if _, ok := index.BlockView(9); ok {
		t.Fatal("BlockView(9) reported an unknown block")
	}
	if _, ok := index.BlockOf(9); ok {
		t.Fatal("BlockOf(9) reported an unknown key")
	}
	if _, ok := index.Value(9); ok {
		t.Fatal("Value(9) reported an unknown key")
	}
	blocks := index.Blocks()
	want := impl.BlockRef{ID: 0, FirstKey: 1, LastKey: 2, Keys: 2, Live: 2, Offset: 1, Generation: 3}
	if len(blocks) != 1 || blocks[0] != want {
		t.Fatalf("Blocks() = %+v, want [%+v]", blocks, want)
	}
	stats := index.Stats()
	if stats.Keys != 2 || stats.Blocks != 1 || stats.Puts != 2 {
		t.Fatalf("Stats() = %+v, want two keys in one block", stats)
	}
}

func TestSnapshotRoundTripKeepsIndex(t *testing.T) {
	cfg := testSparseConfig()
	index := newSparseIndex(t, cfg)
	for key := uint64(1); key <= 5; key++ {
		mustPutKey(t, index, key, fmt.Sprintf("v%d", key))
	}
	if _, err := index.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	data, err := index.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewSparseIndex(impl.SparseConfig{BlockKeys: 2, MaxBlocks: 1, MergeBelow: 1, RangeBudget: 2})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.KeyCount(); got != 5 {
		t.Fatalf("KeyCount() after restore = %d, want 5", got)
	}
	if got := fresh.BlockCount(); got != 2 {
		t.Fatalf("BlockCount() after restore = %d, want 2", got)
	}
	if got := fresh.LayoutEpoch(); got != 1 {
		t.Fatalf("LayoutEpoch() after restore = %d, want 1", got)
	}
	if got := fresh.Generation(); got != 7 {
		t.Fatalf("Generation() after restore = %d, want 7", got)
	}
	found, err := fresh.Lookup(3)
	if err != nil {
		t.Fatalf("Lookup(3) after restore: %v", err)
	}
	if found.Block != 0 || found.Offset != 3 {
		t.Fatalf("Lookup(3) after restore = %+v, want key 3 in block 0 at offset 3", found)
	}
	if value, ok := fresh.Value(3); !ok || string(value) != "v3" {
		t.Fatalf("Value(3) after restore = %q/%v, want v3", value, ok)
	}
	view, ok := fresh.BlockView(0)
	if !ok || len(view.Keys) != 4 || view.Keys[0] != 1 || view.Keys[3] != 4 {
		t.Fatalf("BlockView(0) after restore = %+v/%v, want keys 1 to 4", view, ok)
	}
	mustPutKey(t, fresh, 6, "v6")
	report, err := fresh.Flush()
	if err != nil {
		t.Fatalf("Flush after restore: %v", err)
	}
	if report.LayoutEpoch != 2 || report.Generation != 9 || report.Keys != 6 {
		t.Fatalf("Flush after restore = %+v, want layout 2 with six keys", report)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	index := newSparseIndex(t, testSparseConfig())
	mustPutKey(t, index, 1, "a")
	mustPutKey(t, index, 2, "b")
	if _, err := index.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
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
		[]byte("not-a-sparse-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := index.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := index.KeyCount(); got != 2 {
			t.Fatalf("KeyCount() after rejected payload %d = %d, want 2", i, got)
		}
		if got := index.LayoutEpoch(); got != 1 {
			t.Fatalf("LayoutEpoch() after rejected payload %d = %d, want 1", i, got)
		}
		if got := index.Generation(); got != 4 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 4", i, got)
		}
		if value, ok := index.Value(1); !ok || string(value) != "a" {
			t.Fatalf("Value(1) after rejected payload %d = %q/%v, want a", i, value, ok)
		}
	}
	if receipt := mustPutKey(t, index, 3, "c"); receipt.Generation != 5 {
		t.Fatalf("Put after rejected payloads = %+v, want generation 5", receipt)
	}
	if got := index.KeyCount(); got != 3 {
		t.Fatalf("KeyCount() = %d, want 3", got)
	}
}

func TestParallelDistinctKeys(t *testing.T) {
	index := newSparseIndex(t, testSparseConfig())
	const workers = 6
	for i := 0; i < workers; i++ {
		mustPutKey(t, index, uint64(i+1), fmt.Sprintf("old-%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			key := uint64(worker + 1)
			value := fmt.Sprintf("new-%d", worker)
			if _, err := index.Put(key, []byte(value)); err != nil {
				failures <- fmt.Errorf("Put(%d): %w", key, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel put: %v", err)
	}
	if got := index.KeyCount(); got != workers {
		t.Fatalf("KeyCount() = %d, want %d", got, workers)
	}
	if got := index.BlockCount(); got != 2 {
		t.Fatalf("BlockCount() = %d, want 2", got)
	}
	if got := index.Generation(); got != 13 {
		t.Fatalf("Generation() = %d, want 13 after six inserts and six updates", got)
	}
	for i := 0; i < workers; i++ {
		key := uint64(i + 1)
		want := fmt.Sprintf("new-%d", i)
		if value, ok := index.Value(key); !ok || string(value) != want {
			t.Fatalf("Value(%d) = %q/%v, want %q", key, value, ok, want)
		}
		found, err := index.Lookup(key)
		if err != nil {
			t.Fatalf("Lookup(%d): %v", key, err)
		}
		if found.Key != key {
			t.Fatalf("Lookup(%d) = %+v, want the same key", key, found)
		}
	}
	stats := index.Stats()
	if stats.Puts != 12 || stats.Rejected != 0 || stats.Keys != workers || stats.Blocks != 2 {
		t.Fatalf("Stats() = %+v, want twelve accepted puts", stats)
	}
}
