package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-inverted-index-segment"
)

func testIndexConfig() impl.IndexConfig {
	return impl.IndexConfig{
		MaxSegments:   8,
		SegmentDocs:   2,
		CompactBudget: 32,
		ScanBudget:    8,
	}
}

func newInvertedIndex(t *testing.T, cfg impl.IndexConfig) *impl.InvertedIndex {
	t.Helper()
	index := impl.NewInvertedIndex(cfg)
	if index == nil {
		t.Fatal("NewInvertedIndex returned nil")
	}
	return index
}

func mustAddDoc(t *testing.T, index *impl.InvertedIndex, docID string, words []string) impl.AddReceipt {
	t.Helper()
	receipt, err := index.Add(docID, words)
	if err != nil {
		t.Fatalf("Add(%s, %v): %v", docID, words, err)
	}
	return receipt
}

func TestNewIndexStartsEmpty(t *testing.T) {
	cfg := testIndexConfig()
	index := newInvertedIndex(t, cfg)
	if got := index.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := index.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := index.DocCount(); got != 0 {
		t.Fatalf("DocCount() = %d, want 0", got)
	}
	if got := index.TombstoneCount(); got != 0 {
		t.Fatalf("TombstoneCount() = %d, want 0", got)
	}
	if got := index.SegmentCount(); got != 0 {
		t.Fatalf("SegmentCount() = %d, want 0", got)
	}
	if got := index.WordCount(); got != 0 {
		t.Fatalf("WordCount() = %d, want 0", got)
	}
	if index.PendingPlan() {
		t.Fatal("PendingPlan() = true for a fresh index")
	}
	if got := index.SegmentIDs(); len(got) != 0 {
		t.Fatalf("SegmentIDs() = %v, want no segments", got)
	}
	if got := index.SegmentStats(); len(got) != 0 {
		t.Fatalf("SegmentStats() = %+v, want no segments", got)
	}
	if got := index.Words(); len(got) != 0 {
		t.Fatalf("Words() = %v, want no words", got)
	}
	result, err := index.Search("missing")
	if err != nil {
		t.Fatalf("Search(missing): %v", err)
	}
	if len(result.Docs) != 0 || result.Word != "missing" || result.Segments != 0 {
		t.Fatalf("Search(missing) = %+v, want no documents", result)
	}
	if got := index.Docs("missing"); len(got) != 0 {
		t.Fatalf("Docs(missing) = %v, want no documents", got)
	}
	report := index.Reconcile()
	if !report.Consistent || report.Segments != 0 || report.Docs != 0 || report.Live != 0 || report.Deleted != 0 || report.Postings != 0 || report.Generation != 1 {
		t.Fatalf("Reconcile() = %+v, want a consistent empty index", report)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testIndexConfig()
	index := newInvertedIndex(t, cfg)
	wider := cfg
	wider.MaxSegments = 16
	wider.CompactBudget = 64
	wider.ScanBudget = 16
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
	broken.SegmentDocs = 0
	if err := index.Configure(broken); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure with a zero document ceiling = %v, want ErrInvalidArgument", err)
	}
	if got := index.Config(); got != wider {
		t.Fatalf("Config() after the rejected configuration = %+v, want %+v", got, wider)
	}
	if got := index.Generation(); got != 2 {
		t.Fatalf("Generation() after the rejected configuration = %d, want 2", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testIndexConfig()
	index := newInvertedIndex(t, cfg)
	cases := []struct {
		name string
		cfg  impl.IndexConfig
	}{
		{"zero segments", impl.IndexConfig{MaxSegments: 0, SegmentDocs: 2, CompactBudget: 4, ScanBudget: 2}},
		{"zero documents", impl.IndexConfig{MaxSegments: 4, SegmentDocs: 0, CompactBudget: 4, ScanBudget: 2}},
		{"negative compact budget", impl.IndexConfig{MaxSegments: 4, SegmentDocs: 2, CompactBudget: -1, ScanBudget: 2}},
		{"zero scan budget", impl.IndexConfig{MaxSegments: 4, SegmentDocs: 2, CompactBudget: 4, ScanBudget: 0}},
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

func TestAddIndexesDocuments(t *testing.T) {
	index := newInvertedIndex(t, testIndexConfig())
	first := mustAddDoc(t, index, "d1", []string{"a", "b"})
	if first != (impl.AddReceipt{DocID: "d1", Segment: 1, Words: 2, Segments: 1, Generation: 2}) {
		t.Fatalf("first Add = %+v, want d1 in segment 1 with two words", first)
	}
	second := mustAddDoc(t, index, "d2", []string{"a"})
	if second != (impl.AddReceipt{DocID: "d2", Segment: 1, Words: 1, Segments: 1, Generation: 3}) {
		t.Fatalf("second Add = %+v, want d2 in segment 1", second)
	}
	third := mustAddDoc(t, index, "d3", []string{"b", "c"})
	if third != (impl.AddReceipt{DocID: "d3", Segment: 2, Words: 2, Segments: 2, Generation: 4}) {
		t.Fatalf("third Add = %+v, want d3 in segment 2", third)
	}
	if got := index.DocCount(); got != 3 {
		t.Fatalf("DocCount() = %d, want 3", got)
	}
	if got := index.SegmentCount(); got != 2 {
		t.Fatalf("SegmentCount() = %d, want 2", got)
	}
	if got := index.WordCount(); got != 3 {
		t.Fatalf("WordCount() = %d, want 3", got)
	}
	if got := index.SegmentIDs(); len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("SegmentIDs() = %v, want [1 2]", got)
	}
	result, err := index.Search("a")
	if err != nil {
		t.Fatalf("Search(a): %v", err)
	}
	if len(result.Docs) != 2 || result.Docs[0] != "d1" || result.Docs[1] != "d2" || result.Generation != 4 {
		t.Fatalf("Search(a) = %+v, want [d1 d2] at generation 4", result)
	}
	result, err = index.Search("b")
	if err != nil {
		t.Fatalf("Search(b): %v", err)
	}
	if len(result.Docs) != 2 || result.Docs[0] != "d1" || result.Docs[1] != "d3" {
		t.Fatalf("Search(b) = %+v, want [d1 d3]", result)
	}
	if got := index.Docs("a"); len(got) != 2 || got[0] != "d1" || got[1] != "d2" {
		t.Fatalf("Docs(a) = %v, want [d1 d2]", got)
	}
	if got := index.Docs("c"); len(got) != 1 || got[0] != "d3" {
		t.Fatalf("Docs(c) = %v, want [d3]", got)
	}
	if got := index.Words(); len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "c" {
		t.Fatalf("Words() = %v, want [a b c]", got)
	}
	info, ok := index.DocInfoOf("d1")
	if !ok || info.DocID != "d1" || info.Segment != 1 || info.Words != 2 || info.Deleted || info.Generation != 2 {
		t.Fatalf("DocInfoOf(d1) = %+v/%v, want d1 in segment 1 with two words", info, ok)
	}
	stats := index.Stats()
	if stats.Segments != 2 || stats.Docs != 3 || stats.Deleted != 0 || stats.Words != 3 || stats.Postings != 5 || stats.Adds != 3 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want three documents and five postings", stats)
	}
}

func TestDeleteHidesDocumentFromSearch(t *testing.T) {
	index := newInvertedIndex(t, testIndexConfig())
	mustAddDoc(t, index, "d1", []string{"a"})
	mustAddDoc(t, index, "d2", []string{"a"})
	mustAddDoc(t, index, "d3", []string{"a"})
	if got := index.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after three adds", got)
	}
	receipt, err := index.Delete("d1")
	if err != nil {
		t.Fatalf("Delete(d1): %v", err)
	}
	if receipt != (impl.DeleteReceipt{DocID: "d1", Segment: 1, Tombstones: 1, Generation: 5}) {
		t.Fatalf("Delete(d1) = %+v, want the first tombstone at generation 5", receipt)
	}
	result, err := index.Search("a")
	if err != nil {
		t.Fatalf("Search(a): %v", err)
	}
	if len(result.Docs) != 2 || result.Docs[0] != "d2" || result.Docs[1] != "d3" {
		t.Fatalf("Search(a) = %+v, want [d2 d3]", result)
	}
	if index.Has("d1") {
		t.Fatal("Has(d1) = true after the deletion")
	}
	if got := index.DocCount(); got != 2 {
		t.Fatalf("DocCount() = %d, want 2", got)
	}
	if got := index.TombstoneCount(); got != 1 {
		t.Fatalf("TombstoneCount() = %d, want 1", got)
	}
	info, ok := index.DocInfoOf("d1")
	if !ok || !info.Deleted || info.Segment != 1 || info.Words != 1 {
		t.Fatalf("DocInfoOf(d1) = %+v/%v, want a deleted document in segment 1", info, ok)
	}
	if _, err := index.Delete("d1"); !errors.Is(err, impl.ErrDocDeleted) {
		t.Fatalf("second Delete(d1) = %v, want ErrDocDeleted", err)
	}
	if _, err := index.Delete("zz"); !errors.Is(err, impl.ErrDocMissing) {
		t.Fatalf("Delete(zz) = %v, want ErrDocMissing", err)
	}
	stats := index.Stats()
	if stats.Docs != 2 || stats.Deleted != 1 || stats.Deletes != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one deletion and two rejections", stats)
	}
}

func TestDocsAndSearchWithinOneSegment(t *testing.T) {
	index := newInvertedIndex(t, testIndexConfig())
	mustAddDoc(t, index, "d1", []string{"a", "b"})
	mustAddDoc(t, index, "d2", []string{"a"})
	mustAddDoc(t, index, "d3", []string{"c"})
	if got := index.Docs("a"); len(got) != 2 || got[0] != "d1" || got[1] != "d2" {
		t.Fatalf("Docs(a) = %v, want [d1 d2]", got)
	}
	result, err := index.Search("a")
	if err != nil {
		t.Fatalf("Search(a): %v", err)
	}
	if len(result.Docs) != 2 || result.Docs[0] != "d1" || result.Docs[1] != "d2" {
		t.Fatalf("Search(a) = %+v, want [d1 d2]", result)
	}
	if got := index.Docs("b"); len(got) != 1 || got[0] != "d1" {
		t.Fatalf("Docs(b) = %v, want [d1]", got)
	}
	result, err = index.Search("b")
	if err != nil {
		t.Fatalf("Search(b): %v", err)
	}
	if len(result.Docs) != 1 || result.Docs[0] != "d1" {
		t.Fatalf("Search(b) = %+v, want [d1]", result)
	}
	if got := index.Docs("c"); len(got) != 1 || got[0] != "d3" {
		t.Fatalf("Docs(c) = %v, want [d3]", got)
	}
	if got := index.Docs("missing"); len(got) != 0 {
		t.Fatalf("Docs(missing) = %v, want no documents", got)
	}
	if got := index.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4", got)
	}
}

func TestBeginCommitAndAbortCompact(t *testing.T) {
	index := newInvertedIndex(t, testIndexConfig())
	mustAddDoc(t, index, "d1", []string{"a"})
	mustAddDoc(t, index, "d2", []string{"a"})
	mustAddDoc(t, index, "d3", []string{"a"})
	mustAddDoc(t, index, "d4", []string{"b"})
	if _, err := index.Delete("d2"); err != nil {
		t.Fatalf("Delete(d2): %v", err)
	}
	plan, err := index.BeginCompact()
	if err != nil {
		t.Fatalf("BeginCompact: %v", err)
	}
	if plan.ID == "" || len(plan.Segments) != 2 || plan.Docs != 3 || plan.Generation != 6 {
		t.Fatalf("BeginCompact = %+v, want a plan over two segments and three live documents", plan)
	}
	if !index.PendingPlan() {
		t.Fatal("PendingPlan() = false after BeginCompact")
	}
	if got := index.Generation(); got != 6 {
		t.Fatalf("Generation() after BeginCompact = %d, want 6", got)
	}
	report, err := index.CommitCompact(plan)
	if err != nil {
		t.Fatalf("CommitCompact: %v", err)
	}
	want := impl.CompactReport{SegmentsBefore: 2, SegmentsAfter: 2, DocsBefore: 3, DocsAfter: 3, Dropped: 1, Generation: 7}
	if report != want {
		t.Fatalf("CommitCompact = %+v, want %+v", report, want)
	}
	if index.PendingPlan() {
		t.Fatal("PendingPlan() = true after CommitCompact")
	}
	result, err := index.Search("a")
	if err != nil {
		t.Fatalf("Search(a) after the compaction: %v", err)
	}
	if len(result.Docs) != 2 || result.Docs[0] != "d1" || result.Docs[1] != "d3" {
		t.Fatalf("Search(a) after the compaction = %+v, want [d1 d3]", result)
	}
	if got := index.Docs("a"); len(got) != 2 || got[0] != "d1" || got[1] != "d3" {
		t.Fatalf("Docs(a) after the compaction = %v, want [d1 d3]", got)
	}
	if got := index.TombstoneCount(); got != 0 {
		t.Fatalf("TombstoneCount() after the compaction = %d, want 0", got)
	}
	if got := index.DocCount(); got != 3 {
		t.Fatalf("DocCount() after the compaction = %d, want 3", got)
	}
	second, err := index.BeginCompact()
	if err != nil {
		t.Fatalf("second BeginCompact: %v", err)
	}
	if _, err := index.BeginCompact(); !errors.Is(err, impl.ErrPlanOpen) {
		t.Fatalf("BeginCompact with an open plan = %v, want ErrPlanOpen", err)
	}
	if err := index.AbortCompact(second); err != nil {
		t.Fatalf("AbortCompact: %v", err)
	}
	if index.PendingPlan() {
		t.Fatal("PendingPlan() = true after AbortCompact")
	}
	if got := index.Generation(); got != 7 {
		t.Fatalf("Generation() after the abort = %d, want 7", got)
	}
	if _, err := index.CommitCompact(second); !errors.Is(err, impl.ErrPlanMissing) {
		t.Fatalf("CommitCompact after the abort = %v, want ErrPlanMissing", err)
	}
	stats := index.Stats()
	if stats.Compactions != 1 || stats.Rejected != 2 || stats.Deleted != 0 {
		t.Fatalf("Stats() = %+v, want one compaction and two rejections", stats)
	}
}

func TestAddRejectsInvalidDocuments(t *testing.T) {
	index := newInvertedIndex(t, testIndexConfig())
	if _, err := index.Add("", []string{"a"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Add with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.Add("d1", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Add without words = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.Add("d1", []string{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Add with an empty word list = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.Add("d1", []string{""}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Add with an empty word = %v, want ErrInvalidArgument", err)
	}
	mustAddDoc(t, index, "d1", []string{"a"})
	if _, err := index.Add("d1", []string{"b"}); !errors.Is(err, impl.ErrDocExists) {
		t.Fatalf("duplicate Add = %v, want ErrDocExists", err)
	}
	if got := index.DocCount(); got != 1 {
		t.Fatalf("DocCount() = %d, want 1", got)
	}
	if got := index.SegmentCount(); got != 1 {
		t.Fatalf("SegmentCount() = %d, want 1", got)
	}
	stats := index.Stats()
	if stats.Rejected != 5 || stats.Adds != 1 || stats.Postings != 1 {
		t.Fatalf("Stats() = %+v, want five rejections and one accepted add", stats)
	}
}

func TestDeleteRejectsUnknownDocument(t *testing.T) {
	index := newInvertedIndex(t, testIndexConfig())
	mustAddDoc(t, index, "d1", []string{"a"})
	mustAddDoc(t, index, "d2", []string{"a"})
	if _, err := index.Delete("zz"); !errors.Is(err, impl.ErrDocMissing) {
		t.Fatalf("Delete(zz) = %v, want ErrDocMissing", err)
	}
	receipt, err := index.Delete("d1")
	if err != nil {
		t.Fatalf("Delete(d1): %v", err)
	}
	if receipt.DocID != "d1" || receipt.Segment != 1 || receipt.Tombstones != 1 || receipt.Generation != 4 {
		t.Fatalf("Delete(d1) = %+v, want the first tombstone at generation 4", receipt)
	}
	if _, err := index.Delete("d1"); !errors.Is(err, impl.ErrDocDeleted) {
		t.Fatalf("second Delete(d1) = %v, want ErrDocDeleted", err)
	}
	if index.Has("zz") {
		t.Fatal("Has(zz) = true for an unknown document")
	}
	if _, ok := index.DocInfoOf("zz"); ok {
		t.Fatal("DocInfoOf(zz) reported an unknown document")
	}
	stats := index.Stats()
	if stats.Rejected != 2 || stats.Deletes != 1 || stats.Docs != 1 || stats.Deleted != 1 {
		t.Fatalf("Stats() = %+v, want one deletion and two rejections", stats)
	}
}

func TestSegmentLimitAndCompaction(t *testing.T) {
	cfg := testIndexConfig()
	cfg.MaxSegments = 2
	cfg.SegmentDocs = 2
	index := newInvertedIndex(t, cfg)
	for i := 1; i <= 4; i++ {
		mustAddDoc(t, index, fmt.Sprintf("d%d", i), []string{"a"})
	}
	if got := index.Generation(); got != 5 {
		t.Fatalf("Generation() = %d, want 5", got)
	}
	if _, err := index.Add("d5", []string{"a"}); !errors.Is(err, impl.ErrSegmentLimit) {
		t.Fatalf("Add without a free segment = %v, want ErrSegmentLimit", err)
	}
	if got := index.SegmentCount(); got != 2 {
		t.Fatalf("SegmentCount() = %d, want 2", got)
	}
	if got := index.Generation(); got != 5 {
		t.Fatalf("Generation() after the rejected add = %d, want 5", got)
	}
	if _, err := index.Delete("d1"); err != nil {
		t.Fatalf("Delete(d1): %v", err)
	}
	report, err := index.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	want := impl.CompactReport{SegmentsBefore: 2, SegmentsAfter: 2, DocsBefore: 3, DocsAfter: 3, Dropped: 1, Generation: 7}
	if report != want {
		t.Fatalf("Compact = %+v, want %+v", report, want)
	}
	mustAddDoc(t, index, "d5", []string{"a"})
	result, err := index.Search("a")
	if err != nil {
		t.Fatalf("Search(a): %v", err)
	}
	if len(result.Docs) != 4 || result.Docs[0] != "d2" || result.Docs[1] != "d3" || result.Docs[2] != "d4" || result.Docs[3] != "d5" {
		t.Fatalf("Search(a) = %+v, want [d2 d3 d4 d5]", result)
	}
	if got := index.SegmentCount(); got != 2 {
		t.Fatalf("SegmentCount() = %d, want 2", got)
	}
}

func TestCompactBudgetIsEnforced(t *testing.T) {
	cfg := testIndexConfig()
	cfg.CompactBudget = 2
	index := newInvertedIndex(t, cfg)
	mustAddDoc(t, index, "d1", []string{"a"})
	mustAddDoc(t, index, "d2", []string{"a"})
	mustAddDoc(t, index, "d3", []string{"a"})
	if got := index.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4", got)
	}
	if _, err := index.Compact(); !errors.Is(err, impl.ErrCompactBudget) {
		t.Fatalf("Compact with a small budget = %v, want ErrCompactBudget", err)
	}
	if got := index.SegmentCount(); got != 2 {
		t.Fatalf("SegmentCount() after the rejected compaction = %d, want 2", got)
	}
	if got := index.Generation(); got != 4 {
		t.Fatalf("Generation() after the rejected compaction = %d, want 4", got)
	}
	wider := cfg
	wider.CompactBudget = 8
	if err := index.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	report, err := index.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	want := impl.CompactReport{SegmentsBefore: 2, SegmentsAfter: 2, DocsBefore: 3, DocsAfter: 3, Dropped: 0, Generation: 6}
	if report != want {
		t.Fatalf("Compact = %+v, want %+v", report, want)
	}
}

func TestUnknownLookupsAndStats(t *testing.T) {
	index := newInvertedIndex(t, testIndexConfig())
	mustAddDoc(t, index, "d1", []string{"a"})
	mustAddDoc(t, index, "d2", []string{"b"})
	if _, ok := index.SegmentStat(9); ok {
		t.Fatal("SegmentStat(9) reported an unknown segment")
	}
	stat, ok := index.SegmentStat(1)
	want := impl.SegmentStat{ID: 1, Docs: 2, Live: 2, Deleted: 0, Words: 2, Generation: 3}
	if !ok || stat != want {
		t.Fatalf("SegmentStat(1) = %+v/%v, want %+v", stat, ok, want)
	}
	if got := index.SegmentStats(); len(got) != 1 || got[0] != want {
		t.Fatalf("SegmentStats() = %+v, want [%+v]", got, want)
	}
	if got := index.SegmentIDs(); len(got) != 1 || got[0] != 1 {
		t.Fatalf("SegmentIDs() = %v, want [1]", got)
	}
	if got := index.Words(); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("Words() = %v, want [a b]", got)
	}
	scanned, err := index.Scan("", 8)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(scanned) != 2 || scanned[0] != "d1" || scanned[1] != "d2" {
		t.Fatalf("Scan(, 8) = %v, want [d1 d2]", scanned)
	}
	scanned, err = index.Scan("d2", 8)
	if err != nil {
		t.Fatalf("Scan(d2, 8): %v", err)
	}
	if len(scanned) != 1 || scanned[0] != "d2" {
		t.Fatalf("Scan(d2, 8) = %v, want [d2]", scanned)
	}
	if _, err := index.Scan("", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Scan with a zero limit = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.Scan("", 9); !errors.Is(err, impl.ErrScanLimit) {
		t.Fatalf("Scan beyond the budget = %v, want ErrScanLimit", err)
	}
	report := index.Reconcile()
	if !report.Consistent || report.Segments != 1 || report.Docs != 2 || report.Live != 2 || report.Deleted != 0 || report.Postings != 2 || report.Generation != 3 {
		t.Fatalf("Reconcile() = %+v, want a consistent single segment", report)
	}
	stats := index.Stats()
	if stats.Rejected != 2 || stats.Adds != 2 || stats.Segments != 1 {
		t.Fatalf("Stats() = %+v, want two accepted adds and two rejections", stats)
	}
}

func TestSnapshotRoundTripKeepsIndex(t *testing.T) {
	cfg := testIndexConfig()
	index := newInvertedIndex(t, cfg)
	mustAddDoc(t, index, "d1", []string{"a"})
	mustAddDoc(t, index, "d2", []string{"a"})
	mustAddDoc(t, index, "d3", []string{"b"})
	if _, err := index.Delete("d2"); err != nil {
		t.Fatalf("Delete(d2): %v", err)
	}
	data, err := index.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewInvertedIndex(impl.IndexConfig{MaxSegments: 2, SegmentDocs: 4, CompactBudget: 4, ScanBudget: 2})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 5 {
		t.Fatalf("Generation() after restore = %d, want 5", got)
	}
	if got := fresh.DocCount(); got != 2 {
		t.Fatalf("DocCount() after restore = %d, want 2", got)
	}
	if got := fresh.TombstoneCount(); got != 1 {
		t.Fatalf("TombstoneCount() after restore = %d, want 1", got)
	}
	if got := fresh.SegmentCount(); got != 2 {
		t.Fatalf("SegmentCount() after restore = %d, want 2", got)
	}
	result, err := fresh.Search("a")
	if err != nil {
		t.Fatalf("Search(a) after restore: %v", err)
	}
	if len(result.Docs) != 1 || result.Docs[0] != "d1" {
		t.Fatalf("Search(a) after restore = %+v, want [d1]", result)
	}
	if got := fresh.Docs("b"); len(got) != 1 || got[0] != "d3" {
		t.Fatalf("Docs(b) after restore = %v, want [d3]", got)
	}
	stats := fresh.Stats()
	if stats.Adds != 3 || stats.Deletes != 1 || stats.Docs != 2 || stats.Deleted != 1 {
		t.Fatalf("Stats() after restore = %+v, want three adds and one deletion", stats)
	}
	if receipt := mustAddDoc(t, fresh, "d4", []string{"a"}); receipt.Generation != 6 || receipt.Segment != 2 {
		t.Fatalf("Add after restore = %+v, want d4 in segment 2 at generation 6", receipt)
	}
	result, err = fresh.Search("a")
	if err != nil {
		t.Fatalf("Search(a) after the add: %v", err)
	}
	if len(result.Docs) != 2 || result.Docs[0] != "d1" || result.Docs[1] != "d4" {
		t.Fatalf("Search(a) after the add = %+v, want [d1 d4]", result)
	}
	report, err := fresh.Compact()
	if err != nil {
		t.Fatalf("Compact after restore: %v", err)
	}
	if report.DocsAfter != 3 || report.Dropped != 1 || report.Generation != 7 {
		t.Fatalf("Compact after restore = %+v, want three live documents and one tombstone dropped", report)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	index := newInvertedIndex(t, testIndexConfig())
	mustAddDoc(t, index, "d1", []string{"a"})
	mustAddDoc(t, index, "d2", []string{"a"})
	good, err := index.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-an-index-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := index.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := index.DocCount(); got != 2 {
			t.Fatalf("DocCount() after rejected payload %d = %d, want 2", i, got)
		}
		if got := index.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", i, got)
		}
		result, err := index.Search("a")
		if err != nil || len(result.Docs) != 2 {
			t.Fatalf("Search(a) after rejected payload %d = %+v/%v, want [d1 d2]", i, result, err)
		}
	}
	if receipt := mustAddDoc(t, index, "d3", []string{"b"}); receipt.Generation != 4 {
		t.Fatalf("Add after rejected payloads = %+v, want generation 4", receipt)
	}
	if got := index.SegmentCount(); got != 2 {
		t.Fatalf("SegmentCount() = %d, want 2", got)
	}
}

func TestParallelDistinctDocuments(t *testing.T) {
	cfg := testIndexConfig()
	cfg.MaxSegments = 16
	cfg.SegmentDocs = 2
	index := newInvertedIndex(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			docID := fmt.Sprintf("doc-%d", worker)
			word := fmt.Sprintf("w%d", worker)
			if _, err := index.Add(docID, []string{word}); err != nil {
				failures <- fmt.Errorf("Add(%s): %w", docID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel add: %v", err)
	}
	if got := index.DocCount(); got != workers {
		t.Fatalf("DocCount() = %d, want %d", got, workers)
	}
	if got := index.SegmentCount(); got != 3 {
		t.Fatalf("SegmentCount() = %d, want 3", got)
	}
	if got := index.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7 after six adds", got)
	}
	for i := 0; i < workers; i++ {
		docID := fmt.Sprintf("doc-%d", i)
		result, err := index.Search(fmt.Sprintf("w%d", i))
		if err != nil {
			t.Fatalf("Search(w%d): %v", i, err)
		}
		if len(result.Docs) != 1 || result.Docs[0] != docID {
			t.Fatalf("Search(w%d) = %+v, want [%s]", i, result, docID)
		}
	}
	stats := index.Stats()
	if stats.Adds != workers || stats.Rejected != 0 || stats.Docs != workers {
		t.Fatalf("Stats() = %+v, want six accepted adds", stats)
	}
}
