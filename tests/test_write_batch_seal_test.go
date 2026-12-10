package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-write-batch-seal"
)

func testBatchConfig() impl.BatchConfig {
	return impl.BatchConfig{
		BatchEntries: 8,
		MaxEntrySize: 16,
		MaxBatches:   8,
	}
}

func newBatchWriter(t *testing.T, cfg impl.BatchConfig) *impl.WriteBatchWriter {
	t.Helper()
	writer := impl.NewWriteBatchWriter(cfg)
	if writer == nil {
		t.Fatal("NewWriteBatchWriter returned nil")
	}
	return writer
}

func mustAppend(t *testing.T, writer *impl.WriteBatchWriter, value string) impl.AppendReceipt {
	t.Helper()
	receipt, err := writer.Append([]byte(value))
	if err != nil {
		t.Fatalf("Append(%q): %v", value, err)
	}
	return receipt
}

func mustSeal(t *testing.T, writer *impl.WriteBatchWriter) impl.SealReceipt {
	t.Helper()
	receipt, err := writer.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	return receipt
}

func TestNewWriterStartsEmpty(t *testing.T) {
	cfg := testBatchConfig()
	writer := newBatchWriter(t, cfg)
	if got := writer.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := writer.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := writer.Watermark(); got != 0 {
		t.Fatalf("Watermark() = %d, want 0", got)
	}
	if got := writer.EntryCount(); got != 0 {
		t.Fatalf("EntryCount() = %d, want 0", got)
	}
	if got := writer.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	if got := writer.BatchCount(); got != 0 {
		t.Fatalf("BatchCount() = %d, want 0", got)
	}
	if writer.SealOpen() {
		t.Fatal("SealOpen() = true for a fresh writer")
	}
	if got := writer.BatchView(); len(got) != 0 {
		t.Fatalf("BatchView() = %+v, want no batches", got)
	}
	stat := writer.BatchStat()
	if stat != (impl.BatchStat{Batches: 0, Entries: 0, Pending: 0, Watermark: 0, Generation: 1}) {
		t.Fatalf("BatchStat() = %+v, want an empty sealed set", stat)
	}
	stats := writer.Stats()
	if stats.Batches != 0 || stats.Entries != 0 || stats.Pending != 0 || stats.Appends != 0 || stats.Seals != 0 || stats.Watermark != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty writer at generation 1", stats)
	}
	report := writer.Reconcile()
	if !report.Consistent || report.Batches != 0 || report.Entries != 0 || report.Pending != 0 || report.Watermark != 0 || report.Generation != 1 {
		t.Fatalf("Reconcile() = %+v, want a consistent empty writer", report)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testBatchConfig()
	writer := newBatchWriter(t, cfg)
	wider := cfg
	wider.BatchEntries = 16
	wider.MaxEntrySize = 32
	wider.MaxBatches = 16
	if err := writer.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := writer.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := writer.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	broken := wider
	broken.BatchEntries = 0
	if err := writer.Configure(broken); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure with a zero batch ceiling = %v, want ErrInvalidArgument", err)
	}
	if got := writer.Config(); got != wider {
		t.Fatalf("Config() after the rejected configuration = %+v, want %+v", got, wider)
	}
	if got := writer.Generation(); got != 2 {
		t.Fatalf("Generation() after the rejected configuration = %d, want 2", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testBatchConfig()
	writer := newBatchWriter(t, cfg)
	cases := []struct {
		name string
		cfg  impl.BatchConfig
	}{
		{"zero entries", impl.BatchConfig{BatchEntries: 0, MaxEntrySize: 8, MaxBatches: 4}},
		{"zero entry size", impl.BatchConfig{BatchEntries: 4, MaxEntrySize: 0, MaxBatches: 4}},
		{"zero batches", impl.BatchConfig{BatchEntries: 4, MaxEntrySize: 8, MaxBatches: 0}},
		{"negative entry size", impl.BatchConfig{BatchEntries: 4, MaxEntrySize: -1, MaxBatches: 4}},
		{"negative entries", impl.BatchConfig{BatchEntries: -2, MaxEntrySize: 8, MaxBatches: 4}},
	}
	for _, testCase := range cases {
		if err := writer.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := writer.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := writer.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := writer.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := writer.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestAppendSealAndRead(t *testing.T) {
	writer := newBatchWriter(t, testBatchConfig())
	if got := mustAppend(t, writer, "a"); got != (impl.AppendReceipt{Seq: 1, Batch: 1, Pending: 1, Generation: 2}) {
		t.Fatalf("Append(a) = %+v, want the first entry of batch 1", got)
	}
	if got := mustAppend(t, writer, "bb"); got != (impl.AppendReceipt{Seq: 2, Batch: 1, Pending: 2, Generation: 3}) {
		t.Fatalf("Append(bb) = %+v, want the second entry of batch 1", got)
	}
	if got := mustAppend(t, writer, "ccc"); got != (impl.AppendReceipt{Seq: 3, Batch: 1, Pending: 3, Generation: 4}) {
		t.Fatalf("Append(ccc) = %+v, want the third entry of batch 1", got)
	}
	if got := writer.EntryCount(); got != 3 {
		t.Fatalf("EntryCount() = %d, want 3", got)
	}
	if got := writer.PendingCount(); got != 3 {
		t.Fatalf("PendingCount() = %d, want 3", got)
	}
	view := writer.BatchView()
	if len(view) != 1 || view[0] != (impl.BatchSummary{Number: 1, Count: 3, Sealed: false}) {
		t.Fatalf("BatchView() = %+v, want one open batch of three entries", view)
	}
	receipt := mustSeal(t, writer)
	if receipt != (impl.SealReceipt{Batch: 1, Entries: 3, Watermark: 1, Generation: 5}) {
		t.Fatalf("Seal = %+v, want batch 1 sealed at generation 5", receipt)
	}
	if got := writer.BatchCount(); got != 1 {
		t.Fatalf("BatchCount() = %d, want 1", got)
	}
	if got := writer.Watermark(); got != 1 {
		t.Fatalf("Watermark() = %d, want 1", got)
	}
	if got := writer.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	view = writer.BatchView()
	if len(view) != 1 || view[0] != (impl.BatchSummary{Number: 1, Count: 3, Sealed: true}) {
		t.Fatalf("BatchView() after the seal = %+v, want one sealed batch", view)
	}
	stat := writer.BatchStat()
	if stat != (impl.BatchStat{Batches: 1, Entries: 3, Pending: 0, Watermark: 1, Generation: 5}) {
		t.Fatalf("BatchStat() = %+v, want one sealed batch of three entries", stat)
	}
	entries, ok := writer.BatchEntries(1)
	if !ok || len(entries) != 3 || string(entries[0]) != "a" || string(entries[1]) != "bb" || string(entries[2]) != "ccc" {
		t.Fatalf("BatchEntries(1) = %q/%v, want three entries in append order", entries, ok)
	}
	if !writer.Sealed(1) {
		t.Fatal("Sealed(1) = false after the seal")
	}
	if writer.Sealed(2) {
		t.Fatal("Sealed(2) = true for a batch that was never created")
	}
	if value, ok := writer.Entry(1); !ok || string(value) != "a" {
		t.Fatalf("Entry(1) = %q/%v, want a", value, ok)
	}
	if value, ok := writer.Entry(3); !ok || string(value) != "ccc" {
		t.Fatalf("Entry(3) = %q/%v, want ccc", value, ok)
	}
	if _, ok := writer.Entry(4); ok {
		t.Fatal("Entry(4) reported an entry that was never appended")
	}
	stats := writer.Stats()
	if stats.Batches != 1 || stats.Entries != 3 || stats.Pending != 0 || stats.Appends != 3 || stats.AppendBytes != 6 || stats.Seals != 1 || stats.SealedEntries != 3 || stats.Watermark != 1 || stats.Generation != 5 {
		t.Fatalf("Stats() = %+v, want one sealed batch of three entries", stats)
	}
}

func TestBeginCommitAndAbortSeal(t *testing.T) {
	writer := newBatchWriter(t, testBatchConfig())
	mustAppend(t, writer, "a")
	mustAppend(t, writer, "b")
	token, err := writer.BeginSeal()
	if err != nil {
		t.Fatalf("BeginSeal: %v", err)
	}
	if token.ID == "" || token.Batch != 1 || token.Entries != 2 || token.Generation != 3 {
		t.Fatalf("BeginSeal = %+v, want batch 1 over two entries at generation 3", token)
	}
	if !writer.SealOpen() {
		t.Fatal("SealOpen() = false after BeginSeal")
	}
	if got := writer.Generation(); got != 3 {
		t.Fatalf("Generation() after BeginSeal = %d, want 3", got)
	}
	if _, err := writer.BeginSeal(); !errors.Is(err, impl.ErrSealOpen) {
		t.Fatalf("second BeginSeal = %v, want ErrSealOpen", err)
	}
	receipt, err := writer.CommitSeal(token)
	if err != nil {
		t.Fatalf("CommitSeal: %v", err)
	}
	if receipt != (impl.SealReceipt{Batch: 1, Entries: 2, Watermark: 1, Generation: 4}) {
		t.Fatalf("CommitSeal = %+v, want batch 1 at generation 4", receipt)
	}
	if writer.SealOpen() {
		t.Fatal("SealOpen() = true after CommitSeal")
	}
	if got := writer.BatchCount(); got != 1 {
		t.Fatalf("BatchCount() = %d, want 1", got)
	}
	if got := writer.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	if got := mustAppend(t, writer, "c"); got.Batch != 2 || got.Generation != 5 {
		t.Fatalf("Append after the commit = %+v, want batch 2 at generation 5", got)
	}
	second, err := writer.BeginSeal()
	if err != nil {
		t.Fatalf("second BeginSeal: %v", err)
	}
	if second.Batch != 2 || second.Entries != 1 || second.Generation != 5 {
		t.Fatalf("second BeginSeal = %+v, want batch 2 over one entry", second)
	}
	if err := writer.AbortSeal(second); err != nil {
		t.Fatalf("AbortSeal: %v", err)
	}
	if writer.SealOpen() {
		t.Fatal("SealOpen() = true after AbortSeal")
	}
	if got := writer.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() after the abort = %d, want 1", got)
	}
	if _, err := writer.CommitSeal(second); !errors.Is(err, impl.ErrSealMissing) {
		t.Fatalf("CommitSeal after the abort = %v, want ErrSealMissing", err)
	}
	if got := mustSeal(t, writer); got != (impl.SealReceipt{Batch: 2, Entries: 1, Watermark: 2, Generation: 6}) {
		t.Fatalf("Seal after the abort = %+v, want batch 2 sealed at generation 6", got)
	}
	stats := writer.Stats()
	if stats.Rejected != 3 || stats.Seals != 2 || stats.SealedEntries != 3 {
		t.Fatalf("Stats() = %+v, want two seals and three rejections", stats)
	}
}

func TestBatchViewAndEntries(t *testing.T) {
	writer := newBatchWriter(t, testBatchConfig())
	mustAppend(t, writer, "a")
	mustAppend(t, writer, "b")
	mustSeal(t, writer)
	mustAppend(t, writer, "c")
	mustSeal(t, writer)
	mustAppend(t, writer, "d")
	if got := writer.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7 after four appends and two seals", got)
	}
	view := writer.BatchView()
	want := []impl.BatchSummary{
		{Number: 1, Count: 2, Sealed: true},
		{Number: 2, Count: 1, Sealed: true},
		{Number: 3, Count: 1, Sealed: false},
	}
	if len(view) != len(want) {
		t.Fatalf("BatchView() = %+v, want %+v", view, want)
	}
	for i := range want {
		if view[i] != want[i] {
			t.Fatalf("BatchView()[%d] = %+v, want %+v", i, view[i], want[i])
		}
	}
	first, ok := writer.BatchEntries(1)
	if !ok || len(first) != 2 || string(first[0]) != "a" || string(first[1]) != "b" {
		t.Fatalf("BatchEntries(1) = %q/%v, want [a b]", first, ok)
	}
	second, ok := writer.BatchEntries(2)
	if !ok || len(second) != 1 || string(second[0]) != "c" {
		t.Fatalf("BatchEntries(2) = %q/%v, want [c]", second, ok)
	}
	if _, ok := writer.BatchEntries(3); ok {
		t.Fatal("BatchEntries(3) reported an open batch")
	}
	if !writer.Sealed(1) || !writer.Sealed(2) || writer.Sealed(3) {
		t.Fatal("Sealed reported the wrong batch states")
	}
	if value, ok := writer.Entry(4); !ok || string(value) != "d" {
		t.Fatalf("Entry(4) = %q/%v, want d", value, ok)
	}
	if got := writer.Watermark(); got != 2 {
		t.Fatalf("Watermark() = %d, want 2", got)
	}
	if got := writer.BatchCount(); got != 2 {
		t.Fatalf("BatchCount() = %d, want 2", got)
	}
	if got := writer.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() = %d, want 1", got)
	}
	if got := writer.EntryCount(); got != 4 {
		t.Fatalf("EntryCount() = %d, want 4", got)
	}
}

func TestReconcileAfterSeals(t *testing.T) {
	writer := newBatchWriter(t, testBatchConfig())
	mustAppend(t, writer, "a")
	mustAppend(t, writer, "b")
	mustSeal(t, writer)
	mustAppend(t, writer, "c")
	mustAppend(t, writer, "d")
	mustAppend(t, writer, "e")
	mustSeal(t, writer)
	mustAppend(t, writer, "f")
	report := writer.Reconcile()
	want := impl.ReconcileReport{Batches: 2, Entries: 5, Pending: 1, Watermark: 2, Consistent: true, Generation: 9}
	if report != want {
		t.Fatalf("Reconcile() = %+v, want %+v", report, want)
	}
	if got := writer.EntryCount(); got != 6 {
		t.Fatalf("EntryCount() = %d, want 6", got)
	}
	if got := writer.BatchCount(); got != 2 {
		t.Fatalf("BatchCount() = %d, want 2", got)
	}
	if got := writer.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() = %d, want 1", got)
	}
	if got := writer.Watermark(); got != 2 {
		t.Fatalf("Watermark() = %d, want 2", got)
	}
}

func TestAppendRejectsInvalidEntries(t *testing.T) {
	cfg := testBatchConfig()
	cfg.BatchEntries = 2
	cfg.MaxEntrySize = 4
	writer := newBatchWriter(t, cfg)
	if _, err := writer.Append(nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Append with an empty payload = %v, want ErrInvalidArgument", err)
	}
	if _, err := writer.Append([]byte("abcde")); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Append larger than the entry ceiling = %v, want ErrInvalidArgument", err)
	}
	mustAppend(t, writer, "a")
	mustAppend(t, writer, "b")
	if _, err := writer.Append([]byte("c")); !errors.Is(err, impl.ErrBatchFull) {
		t.Fatalf("Append beyond the batch ceiling = %v, want ErrBatchFull", err)
	}
	if got := writer.PendingCount(); got != 2 {
		t.Fatalf("PendingCount() = %d, want 2", got)
	}
	if got := writer.EntryCount(); got != 2 {
		t.Fatalf("EntryCount() = %d, want 2", got)
	}
	stats := writer.Stats()
	if stats.Rejected != 3 || stats.Appends != 2 || stats.Pending != 2 {
		t.Fatalf("Stats() = %+v, want two accepted appends and three rejections", stats)
	}
}

func TestSealRejectsEmptyBatch(t *testing.T) {
	writer := newBatchWriter(t, testBatchConfig())
	if _, err := writer.Seal(); !errors.Is(err, impl.ErrBatchEmpty) {
		t.Fatalf("Seal on an empty batch = %v, want ErrBatchEmpty", err)
	}
	mustAppend(t, writer, "a")
	if got := mustSeal(t, writer); got != (impl.SealReceipt{Batch: 1, Entries: 1, Watermark: 1, Generation: 3}) {
		t.Fatalf("Seal = %+v, want batch 1 sealed at generation 3", got)
	}
	if _, err := writer.Seal(); !errors.Is(err, impl.ErrBatchEmpty) {
		t.Fatalf("second Seal on an empty batch = %v, want ErrBatchEmpty", err)
	}
	stats := writer.Stats()
	if stats.Rejected != 2 || stats.Seals != 1 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want one seal and two rejections", stats)
	}
}

func TestBatchLimitIsEnforced(t *testing.T) {
	cfg := testBatchConfig()
	cfg.MaxBatches = 2
	writer := newBatchWriter(t, cfg)
	mustAppend(t, writer, "a")
	mustSeal(t, writer)
	mustAppend(t, writer, "b")
	mustSeal(t, writer)
	mustAppend(t, writer, "c")
	if _, err := writer.Seal(); !errors.Is(err, impl.ErrBatchLimit) {
		t.Fatalf("Seal beyond the batch limit = %v, want ErrBatchLimit", err)
	}
	if got := writer.Watermark(); got != 2 {
		t.Fatalf("Watermark() = %d, want 2", got)
	}
	if got := writer.BatchCount(); got != 2 {
		t.Fatalf("BatchCount() = %d, want 2", got)
	}
	if got := writer.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() = %d, want 1", got)
	}
	if got := writer.EntryCount(); got != 3 {
		t.Fatalf("EntryCount() = %d, want 3", got)
	}
	if got := writer.Generation(); got != 6 {
		t.Fatalf("Generation() = %d, want 6", got)
	}
	stats := writer.Stats()
	if stats.Rejected != 1 || stats.Seals != 2 {
		t.Fatalf("Stats() = %+v, want two seals and one rejection", stats)
	}
}

func TestBatchFillIsEnforced(t *testing.T) {
	cfg := testBatchConfig()
	cfg.BatchEntries = 4
	writer := newBatchWriter(t, cfg)
	for _, value := range []string{"a", "b", "c", "d"} {
		mustAppend(t, writer, value)
	}
	if _, err := writer.Append([]byte("e")); !errors.Is(err, impl.ErrBatchFull) {
		t.Fatalf("Append beyond the batch ceiling = %v, want ErrBatchFull", err)
	}
	if got := mustSeal(t, writer); got != (impl.SealReceipt{Batch: 1, Entries: 4, Watermark: 1, Generation: 6}) {
		t.Fatalf("first Seal = %+v, want batch 1 with four entries", got)
	}
	for _, value := range []string{"e", "f", "g", "h"} {
		mustAppend(t, writer, value)
	}
	if got := mustSeal(t, writer); got != (impl.SealReceipt{Batch: 2, Entries: 4, Watermark: 2, Generation: 11}) {
		t.Fatalf("second Seal = %+v, want batch 2 with four entries", got)
	}
	if got := writer.EntryCount(); got != 8 {
		t.Fatalf("EntryCount() = %d, want 8", got)
	}
	if got := writer.BatchCount(); got != 2 {
		t.Fatalf("BatchCount() = %d, want 2", got)
	}
	entries, ok := writer.BatchEntries(2)
	if !ok || len(entries) != 4 || string(entries[0]) != "e" || string(entries[3]) != "h" {
		t.Fatalf("BatchEntries(2) = %q/%v, want the second batch in append order", entries, ok)
	}
}

func TestUnknownBatchAndEntryLookups(t *testing.T) {
	writer := newBatchWriter(t, testBatchConfig())
	mustAppend(t, writer, "a")
	mustSeal(t, writer)
	if _, ok := writer.BatchEntries(9); ok {
		t.Fatal("BatchEntries(9) reported an unknown batch")
	}
	if writer.Sealed(9) {
		t.Fatal("Sealed(9) = true for an unknown batch")
	}
	if _, ok := writer.Entry(9); ok {
		t.Fatal("Entry(9) reported an unknown entry")
	}
	if _, ok := writer.Entry(0); ok {
		t.Fatal("Entry(0) reported an unknown entry")
	}
	stat := writer.BatchStat()
	if stat != (impl.BatchStat{Batches: 1, Entries: 1, Pending: 0, Watermark: 1, Generation: 3}) {
		t.Fatalf("BatchStat() = %+v, want one sealed entry", stat)
	}
	report := writer.Reconcile()
	if report != (impl.ReconcileReport{Batches: 1, Entries: 1, Pending: 0, Watermark: 1, Consistent: true, Generation: 3}) {
		t.Fatalf("Reconcile() = %+v, want a consistent writer", report)
	}
}

func TestSnapshotRoundTripKeepsBatches(t *testing.T) {
	cfg := testBatchConfig()
	writer := newBatchWriter(t, cfg)
	mustAppend(t, writer, "a")
	mustAppend(t, writer, "bb")
	mustAppend(t, writer, "ccc")
	mustSeal(t, writer)
	mustAppend(t, writer, "dd")
	mustAppend(t, writer, "ee")
	data, err := writer.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewWriteBatchWriter(impl.BatchConfig{BatchEntries: 2, MaxEntrySize: 2, MaxBatches: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Watermark(); got != 1 {
		t.Fatalf("Watermark() after restore = %d, want 1", got)
	}
	if got := fresh.BatchCount(); got != 1 {
		t.Fatalf("BatchCount() after restore = %d, want 1", got)
	}
	if got := fresh.EntryCount(); got != 5 {
		t.Fatalf("EntryCount() after restore = %d, want 5", got)
	}
	if got := fresh.PendingCount(); got != 2 {
		t.Fatalf("PendingCount() after restore = %d, want 2", got)
	}
	if got := fresh.Generation(); got != 7 {
		t.Fatalf("Generation() after restore = %d, want 7", got)
	}
	entries, ok := fresh.BatchEntries(1)
	if !ok || len(entries) != 3 || string(entries[0]) != "a" || string(entries[2]) != "ccc" {
		t.Fatalf("BatchEntries(1) after restore = %q/%v, want three entries", entries, ok)
	}
	if value, ok := fresh.Entry(4); !ok || string(value) != "dd" {
		t.Fatalf("Entry(4) after restore = %q/%v, want dd", value, ok)
	}
	view := fresh.BatchView()
	if len(view) != 2 || view[1] != (impl.BatchSummary{Number: 2, Count: 2, Sealed: false}) {
		t.Fatalf("BatchView() after restore = %+v, want one sealed and one open batch", view)
	}
	report := fresh.Reconcile()
	if report != (impl.ReconcileReport{Batches: 1, Entries: 3, Pending: 2, Watermark: 1, Consistent: true, Generation: 7}) {
		t.Fatalf("Reconcile() after restore = %+v, want the restored sealed set", report)
	}
	sealed := mustSeal(t, fresh)
	if sealed != (impl.SealReceipt{Batch: 2, Entries: 2, Watermark: 2, Generation: 8}) {
		t.Fatalf("Seal after restore = %+v, want batch 2 sealed at generation 8", sealed)
	}
	second, ok := fresh.BatchEntries(2)
	if !ok || len(second) != 2 || string(second[0]) != "dd" || string(second[1]) != "ee" {
		t.Fatalf("BatchEntries(2) = %q/%v, want [dd ee]", second, ok)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	writer := newBatchWriter(t, testBatchConfig())
	mustAppend(t, writer, "a")
	mustSeal(t, writer)
	good, err := writer.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-batch-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := writer.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := writer.EntryCount(); got != 1 {
			t.Fatalf("EntryCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := writer.Watermark(); got != 1 {
			t.Fatalf("Watermark() after rejected payload %d = %d, want 1", i, got)
		}
		if got := writer.BatchCount(); got != 1 {
			t.Fatalf("BatchCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := writer.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", i, got)
		}
	}
	if got := mustAppend(t, writer, "b"); got.Generation != 4 || got.Batch != 2 {
		t.Fatalf("Append after rejected payloads = %+v, want batch 2 at generation 4", got)
	}
	if got := writer.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() = %d, want 1", got)
	}
}

func TestParallelDistinctAppends(t *testing.T) {
	writer := newBatchWriter(t, testBatchConfig())
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			value := fmt.Sprintf("v%d", worker)
			if _, err := writer.Append([]byte(value)); err != nil {
				failures <- fmt.Errorf("Append(%s): %w", value, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel append: %v", err)
	}
	if got := writer.EntryCount(); got != workers {
		t.Fatalf("EntryCount() = %d, want %d", got, workers)
	}
	if got := writer.PendingCount(); got != workers {
		t.Fatalf("PendingCount() = %d, want %d", got, workers)
	}
	if got := writer.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7 after six appends", got)
	}
	receipt := mustSeal(t, writer)
	if receipt != (impl.SealReceipt{Batch: 1, Entries: workers, Watermark: 1, Generation: 8}) {
		t.Fatalf("Seal = %+v, want one batch over six entries", receipt)
	}
	entries, ok := writer.BatchEntries(1)
	if !ok || len(entries) != workers {
		t.Fatalf("BatchEntries(1) = %q/%v, want six entries", entries, ok)
	}
	seen := make(map[string]bool, workers)
	for _, entry := range entries {
		seen[string(entry)] = true
	}
	for i := 0; i < workers; i++ {
		want := fmt.Sprintf("v%d", i)
		if !seen[want] {
			t.Fatalf("BatchEntries(1) misses %q", want)
		}
	}
	if got := writer.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	stats := writer.Stats()
	if stats.Appends != workers || stats.Seals != 1 || stats.Rejected != 0 || stats.Entries != workers {
		t.Fatalf("Stats() = %+v, want six accepted appends in one sealed batch", stats)
	}
}
