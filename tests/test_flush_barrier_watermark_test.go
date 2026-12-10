package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-flush-barrier-watermark"
)

func testBarrierConfig() impl.CacheConfig {
	return impl.CacheConfig{
		StartBarrier:  64,
		MaxEntries:    32,
		MaxValueSize:  16,
		BarrierBudget: 8,
		SweepBudget:   4,
	}
}

func newBarrierCache(t *testing.T, cfg impl.CacheConfig) *impl.BarrierCache {
	t.Helper()
	cache := impl.NewBarrierCache(cfg)
	if cache == nil {
		t.Fatal("NewBarrierCache returned nil")
	}
	return cache
}

func mustWriteValue(t *testing.T, cache *impl.BarrierCache, key, value string) impl.WriteReceipt {
	t.Helper()
	receipt, err := cache.Write(key, []byte(value))
	if err != nil {
		t.Fatalf("Write(%s, %q): %v", key, value, err)
	}
	return receipt
}

func mustBarrier(t *testing.T, cache *impl.BarrierCache) impl.BarrierReceipt {
	t.Helper()
	receipt, err := cache.Barrier()
	if err != nil {
		t.Fatalf("Barrier: %v", err)
	}
	return receipt
}

func TestNewCacheStartsEmpty(t *testing.T) {
	cfg := testBarrierConfig()
	cache := newBarrierCache(t, cfg)
	if got := cache.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := cache.Watermark(); got != cfg.StartBarrier {
		t.Fatalf("Watermark() = %d, want %d", got, cfg.StartBarrier)
	}
	if got := cache.EntryCount(); got != 0 {
		t.Fatalf("EntryCount() = %d, want 0", got)
	}
	if got := cache.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	if got := cache.UnflushedBytes(); got != 0 {
		t.Fatalf("UnflushedBytes() = %d, want 0", got)
	}
	if cache.BarrierOpen() {
		t.Fatal("BarrierOpen() = true for a fresh cache")
	}
	if got := cache.PendingKeys(); len(got) != 0 {
		t.Fatalf("PendingKeys() = %v, want none", got)
	}
	if got := cache.BarrierOrder(); len(got) != 0 {
		t.Fatalf("BarrierOrder() = %v, want none", got)
	}
	stats := cache.Stats()
	if stats.Entries != 0 || stats.Durable != 0 || stats.Pending != 0 || stats.Unflushed != 0 || stats.Writes != 0 || stats.Barriers != 0 || stats.Watermark != cfg.StartBarrier || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty cache at the start barrier", stats)
	}
	report := cache.Reconcile()
	if !report.Consistent || report.Entries != 0 || report.Durable != 0 || report.Pending != 0 || report.Unflushed != 0 || report.Barriers != 0 || report.Watermark != cfg.StartBarrier || report.Generation != 1 {
		t.Fatalf("Reconcile() = %+v, want a consistent empty cache", report)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testBarrierConfig()
	cache := newBarrierCache(t, cfg)
	wider := cfg
	wider.MaxEntries = 64
	wider.MaxValueSize = 32
	wider.BarrierBudget = 16
	wider.SweepBudget = 8
	if err := cache.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := cache.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	broken := wider
	broken.MaxEntries = 0
	if err := cache.Configure(broken); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure with a zero entry ceiling = %v, want ErrInvalidArgument", err)
	}
	if got := cache.Config(); got != wider {
		t.Fatalf("Config() after the rejected configuration = %+v, want %+v", got, wider)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() after the rejected configuration = %d, want 2", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testBarrierConfig()
	cache := newBarrierCache(t, cfg)
	cases := []struct {
		name string
		cfg  impl.CacheConfig
	}{
		{"zero start barrier", impl.CacheConfig{StartBarrier: 0, MaxEntries: 8, MaxValueSize: 8, BarrierBudget: 2, SweepBudget: 2}},
		{"zero entries", impl.CacheConfig{StartBarrier: 64, MaxEntries: 0, MaxValueSize: 8, BarrierBudget: 2, SweepBudget: 2}},
		{"zero value size", impl.CacheConfig{StartBarrier: 64, MaxEntries: 8, MaxValueSize: 0, BarrierBudget: 2, SweepBudget: 2}},
		{"zero barrier budget", impl.CacheConfig{StartBarrier: 64, MaxEntries: 8, MaxValueSize: 8, BarrierBudget: 0, SweepBudget: 2}},
		{"negative sweep budget", impl.CacheConfig{StartBarrier: 64, MaxEntries: 8, MaxValueSize: 8, BarrierBudget: 2, SweepBudget: -1}},
	}
	for _, testCase := range cases {
		if err := cache.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := cache.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := cache.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestWriteSealsAndReads(t *testing.T) {
	cache := newBarrierCache(t, testBarrierConfig())
	first := mustWriteValue(t, cache, "k1", "alpha")
	if first != (impl.WriteReceipt{Key: "k1", Bytes: 5, Pending: 1, Generation: 2}) {
		t.Fatalf("first Write = %+v, want one pending write at generation 2", first)
	}
	second := mustWriteValue(t, cache, "k2", "beta")
	if second != (impl.WriteReceipt{Key: "k2", Bytes: 4, Pending: 2, Generation: 3}) {
		t.Fatalf("second Write = %+v, want two pending writes at generation 3", second)
	}
	if got := cache.PendingCount(); got != 2 {
		t.Fatalf("PendingCount() = %d, want 2", got)
	}
	if got := cache.UnflushedBytes(); got != 9 {
		t.Fatalf("UnflushedBytes() = %d, want 9", got)
	}
	if got := cache.PendingKeys(); len(got) != 2 || got[0] != "k1" || got[1] != "k2" {
		t.Fatalf("PendingKeys() = %v, want [k1 k2]", got)
	}
	if !cache.Has("k1") || !cache.Has("k2") {
		t.Fatal("Has reported a buffered key as absent")
	}
	if value, ok := cache.ReadRaw("k1"); !ok || string(value) != "alpha" {
		t.Fatalf("ReadRaw(k1) = %q/%v, want alpha", value, ok)
	}
	receipt := mustBarrier(t, cache)
	if receipt != (impl.BarrierReceipt{Number: 65, Sealed: 2, Bytes: 9, Pending: 0, Watermark: 65, Generation: 4}) {
		t.Fatalf("Barrier = %+v, want barrier 65 over nine bytes", receipt)
	}
	if value, ok := cache.Read("k1"); !ok || string(value) != "alpha" {
		t.Fatalf("Read(k1) = %q/%v, want alpha after the barrier", value, ok)
	}
	if value, ok := cache.Read("k2"); !ok || string(value) != "beta" {
		t.Fatalf("Read(k2) = %q/%v, want beta after the barrier", value, ok)
	}
	if value, ok := cache.ReadRaw("k2"); !ok || string(value) != "beta" {
		t.Fatalf("ReadRaw(k2) = %q/%v, want beta", value, ok)
	}
	if got := cache.BarrierOrder(); len(got) != 1 || got[0] != 65 {
		t.Fatalf("BarrierOrder() = %v, want [65]", got)
	}
	entries, ok := cache.BarrierEntries(65)
	if !ok || len(entries) != 2 || entries[0] != "k1" || entries[1] != "k2" {
		t.Fatalf("BarrierEntries(65) = %v/%v, want [k1 k2]", entries, ok)
	}
	if got := cache.UnflushedBytes(); got != 0 {
		t.Fatalf("UnflushedBytes() = %d, want 0 after the barrier", got)
	}
	if got := cache.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0 after the barrier", got)
	}
	stats := cache.Stats()
	if stats.Entries != 2 || stats.Durable != 2 || stats.Pending != 0 || stats.Unflushed != 0 || stats.Writes != 2 || stats.WriteBytes != 9 || stats.Barriers != 1 || stats.SealedEntries != 2 || stats.BarrierBytes != 9 || stats.Watermark != 65 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want two durable entries at barrier 65", stats)
	}
}

func TestWriteRejectsInvalidKeys(t *testing.T) {
	cfg := testBarrierConfig()
	cfg.MaxValueSize = 4
	cache := newBarrierCache(t, cfg)
	if _, err := cache.Write("", []byte("v")); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Write with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.Write("k1", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Write with an empty value = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.Write("k1", []byte("abcde")); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Write larger than the value ceiling = %v, want ErrInvalidArgument", err)
	}
	mustWriteValue(t, cache, "k1", "abc")
	if info := mustWriteValue(t, cache, "k1", "abcd"); info.Bytes != 4 || info.Generation != 3 {
		t.Fatalf("rewrite of a pending key = %+v, want four bytes at generation 3", info)
	}
	if got := cache.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() = %d, want 1", got)
	}
	if got := cache.UnflushedBytes(); got != 4 {
		t.Fatalf("UnflushedBytes() = %d, want 4", got)
	}
	if got := cache.PendingKeys(); len(got) != 1 || got[0] != "k1" {
		t.Fatalf("PendingKeys() = %v, want [k1]", got)
	}
	if _, ok := cache.Read("zz"); ok {
		t.Fatal("Read(zz) reported an unknown key")
	}
	if _, ok := cache.ReadRaw("zz"); ok {
		t.Fatal("ReadRaw(zz) reported an unknown key")
	}
	if cache.Has("zz") {
		t.Fatal("Has(zz) = true for an unknown key")
	}
	stats := cache.Stats()
	if stats.Rejected != 3 || stats.Writes != 2 || stats.Entries != 1 {
		t.Fatalf("Stats() = %+v, want three rejections and two accepted writes", stats)
	}
}

func TestBarrierOrderAndEntries(t *testing.T) {
	cache := newBarrierCache(t, testBarrierConfig())
	mustWriteValue(t, cache, "k1", "a")
	mustWriteValue(t, cache, "k2", "bb")
	mustWriteValue(t, cache, "k3", "ccc")
	first := mustBarrier(t, cache)
	if first.Number != 65 || first.Sealed != 3 || first.Bytes != 6 || first.Pending != 0 || first.Watermark != 65 || first.Generation != 5 {
		t.Fatalf("first Barrier = %+v, want barrier 65 over six bytes", first)
	}
	mustWriteValue(t, cache, "k4", "dddd")
	mustWriteValue(t, cache, "k5", "eeeee")
	second := mustBarrier(t, cache)
	if second.Number != 66 || second.Sealed != 2 || second.Bytes != 9 || second.Pending != 0 || second.Watermark != 66 || second.Generation != 8 {
		t.Fatalf("second Barrier = %+v, want barrier 66 over nine bytes", second)
	}
	if got := cache.BarrierOrder(); len(got) != 2 || got[0] != 65 || got[1] != 66 {
		t.Fatalf("BarrierOrder() = %v, want [65 66]", got)
	}
	firstEntries, ok := cache.BarrierEntries(65)
	if !ok || len(firstEntries) != 3 || firstEntries[0] != "k1" || firstEntries[1] != "k2" || firstEntries[2] != "k3" {
		t.Fatalf("BarrierEntries(65) = %v/%v, want [k1 k2 k3]", firstEntries, ok)
	}
	secondEntries, ok := cache.BarrierEntries(66)
	if !ok || len(secondEntries) != 2 || secondEntries[0] != "k4" || secondEntries[1] != "k5" {
		t.Fatalf("BarrierEntries(66) = %v/%v, want [k4 k5]", secondEntries, ok)
	}
	if got := cache.Watermark(); got != 66 {
		t.Fatalf("Watermark() = %d, want 66", got)
	}
	if got := cache.EntryCount(); got != 5 {
		t.Fatalf("EntryCount() = %d, want 5", got)
	}
	if got := cache.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	if got := cache.UnflushedBytes(); got != 0 {
		t.Fatalf("UnflushedBytes() = %d, want 0", got)
	}
	stats := cache.Stats()
	if stats.SealedEntries != 5 || stats.BarrierBytes != 15 || stats.Barriers != 2 || stats.Durable != 5 {
		t.Fatalf("Stats() = %+v, want five sealed entries over two barriers", stats)
	}
}

func TestBeginCommitAndAbortBarrier(t *testing.T) {
	cache := newBarrierCache(t, testBarrierConfig())
	mustWriteValue(t, cache, "k1", "one")
	mustWriteValue(t, cache, "k2", "two")
	token, err := cache.BeginBarrier()
	if err != nil {
		t.Fatalf("BeginBarrier: %v", err)
	}
	if token.ID == "" || token.Number != 65 || token.Entries != 2 || token.Generation != 3 {
		t.Fatalf("BeginBarrier = %+v, want barrier 65 over two writes at generation 3", token)
	}
	if !cache.BarrierOpen() {
		t.Fatal("BarrierOpen() = false after BeginBarrier")
	}
	if got := cache.Generation(); got != 3 {
		t.Fatalf("Generation() after BeginBarrier = %d, want 3", got)
	}
	if _, err := cache.BeginBarrier(); !errors.Is(err, impl.ErrBarrierOpen) {
		t.Fatalf("second BeginBarrier = %v, want ErrBarrierOpen", err)
	}
	receipt, err := cache.CommitBarrier(token)
	if err != nil {
		t.Fatalf("CommitBarrier: %v", err)
	}
	if receipt != (impl.BarrierReceipt{Number: 65, Sealed: 2, Bytes: 6, Pending: 0, Watermark: 65, Generation: 4}) {
		t.Fatalf("CommitBarrier = %+v, want barrier 65 at generation 4", receipt)
	}
	if cache.BarrierOpen() {
		t.Fatal("BarrierOpen() = true after CommitBarrier")
	}
	if _, err := cache.BeginBarrier(); !errors.Is(err, impl.ErrBarrierEmpty) {
		t.Fatalf("BeginBarrier without pending writes = %v, want ErrBarrierEmpty", err)
	}
	mustWriteValue(t, cache, "k3", "three")
	second, err := cache.BeginBarrier()
	if err != nil {
		t.Fatalf("second BeginBarrier: %v", err)
	}
	if second.Number != 66 || second.Entries != 1 || second.Generation != 5 {
		t.Fatalf("second BeginBarrier = %+v, want barrier 66 over one write", second)
	}
	if err := cache.AbortBarrier(second); err != nil {
		t.Fatalf("AbortBarrier: %v", err)
	}
	if cache.BarrierOpen() {
		t.Fatal("BarrierOpen() = true after AbortBarrier")
	}
	if got := cache.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() after the abort = %d, want 1", got)
	}
	if _, err := cache.CommitBarrier(second); !errors.Is(err, impl.ErrBarrierMissing) {
		t.Fatalf("CommitBarrier after the abort = %v, want ErrBarrierMissing", err)
	}
	stats := cache.Stats()
	if stats.Rejected != 3 || stats.Barriers != 1 || stats.SealedEntries != 2 {
		t.Fatalf("Stats() = %+v, want one barrier and three rejections", stats)
	}
}

func TestTruncateDropsLaterBatches(t *testing.T) {
	cache := newBarrierCache(t, testBarrierConfig())
	mustWriteValue(t, cache, "k1", "aa")
	mustWriteValue(t, cache, "k2", "bbb")
	if got := mustBarrier(t, cache); got.Number != 65 {
		t.Fatalf("first Barrier = %+v, want barrier 65", got)
	}
	mustWriteValue(t, cache, "k3", "cccc")
	mustWriteValue(t, cache, "k4", "ddddd")
	if got := mustBarrier(t, cache); got.Number != 66 {
		t.Fatalf("second Barrier = %+v, want barrier 66", got)
	}
	report, err := cache.Truncate(65)
	if err != nil {
		t.Fatalf("Truncate(65): %v", err)
	}
	if report != (impl.TruncateReport{Dropped: 2, Bytes: 9, Watermark: 65, Generation: 8}) {
		t.Fatalf("Truncate(65) = %+v, want two dropped writes at watermark 65", report)
	}
	if _, ok := cache.Read("k3"); ok {
		t.Fatal("Read(k3) reported a truncated write")
	}
	if _, ok := cache.ReadRaw("k3"); ok {
		t.Fatal("ReadRaw(k3) reported a truncated write")
	}
	if cache.Has("k3") {
		t.Fatal("Has(k3) = true for a truncated write")
	}
	if got := cache.EntryCount(); got != 2 {
		t.Fatalf("EntryCount() = %d, want 2", got)
	}
	if got := cache.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	if got := cache.Watermark(); got != 65 {
		t.Fatalf("Watermark() = %d, want 65", got)
	}
	if got := cache.BarrierOrder(); len(got) != 1 || got[0] != 65 {
		t.Fatalf("BarrierOrder() = %v, want [65]", got)
	}
	swept, err := cache.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if swept != (impl.SweepReport{Examined: 2, Reclaimed: 2, Bytes: 9, BudgetLeft: 2, Watermark: 65, Generation: 9}) {
		t.Fatalf("Sweep = %+v, want two records reclaimed at generation 9", swept)
	}
	if got := cache.EntryCount(); got != 2 {
		t.Fatalf("EntryCount() after the sweep = %d, want 2", got)
	}
	if value, ok := cache.Read("k1"); !ok || string(value) != "aa" {
		t.Fatalf("Read(k1) = %q/%v, want aa", value, ok)
	}
	stats := cache.Stats()
	if stats.Truncates != 1 || stats.Sweeps != 1 || stats.Reclaimed != 2 || stats.Entries != 2 {
		t.Fatalf("Stats() = %+v, want one truncation and two reclaimed records", stats)
	}
}

func TestSweepStaysWithinBudget(t *testing.T) {
	cache := newBarrierCache(t, testBarrierConfig())
	mustWriteValue(t, cache, "k1", "a")
	mustWriteValue(t, cache, "k2", "bb")
	mustWriteValue(t, cache, "k3", "ccc")
	mustWriteValue(t, cache, "k4", "dddd")
	mustBarrier(t, cache)
	mustWriteValue(t, cache, "k5", "eeeee")
	mustWriteValue(t, cache, "k6", "ffffff")
	mustBarrier(t, cache)
	report, err := cache.Truncate(64)
	if err != nil {
		t.Fatalf("Truncate(64): %v", err)
	}
	if report.Dropped != 6 || report.Bytes != 21 || report.Watermark != 64 {
		t.Fatalf("Truncate(64) = %+v, want six dropped writes at watermark 64", report)
	}
	first, err := cache.Sweep()
	if err != nil {
		t.Fatalf("first Sweep: %v", err)
	}
	if first != (impl.SweepReport{Examined: 4, Reclaimed: 4, Bytes: 10, BudgetLeft: 0, Watermark: 64, Generation: 11}) {
		t.Fatalf("first Sweep = %+v, want four records reclaimed", first)
	}
	second, err := cache.Sweep()
	if err != nil {
		t.Fatalf("second Sweep: %v", err)
	}
	if second != (impl.SweepReport{Examined: 2, Reclaimed: 2, Bytes: 11, BudgetLeft: 2, Watermark: 64, Generation: 12}) {
		t.Fatalf("second Sweep = %+v, want two records reclaimed", second)
	}
	third, err := cache.Sweep()
	if err != nil {
		t.Fatalf("third Sweep: %v", err)
	}
	if third != (impl.SweepReport{Examined: 0, Reclaimed: 0, Bytes: 0, BudgetLeft: 4, Watermark: 64, Generation: 12}) {
		t.Fatalf("third Sweep = %+v, want nothing left at generation 12", third)
	}
	if got := cache.EntryCount(); got != 0 {
		t.Fatalf("EntryCount() = %d, want 0", got)
	}
	if got := cache.BarrierOrder(); len(got) != 0 {
		t.Fatalf("BarrierOrder() = %v, want none", got)
	}
}

func TestEntryLimitAndValueSize(t *testing.T) {
	cfg := testBarrierConfig()
	cfg.MaxEntries = 2
	cfg.MaxValueSize = 4
	cache := newBarrierCache(t, cfg)
	mustWriteValue(t, cache, "k1", "aaaa")
	mustWriteValue(t, cache, "k2", "bbbb")
	if _, err := cache.Write("k3", []byte("c")); !errors.Is(err, impl.ErrEntryLimit) {
		t.Fatalf("Write beyond the entry ceiling = %v, want ErrEntryLimit", err)
	}
	if info := mustWriteValue(t, cache, "k1", "x"); info.Bytes != 1 || info.Generation != 4 {
		t.Fatalf("rewrite at the entry ceiling = %+v, want one byte at generation 4", info)
	}
	if _, err := cache.Write("k2", []byte("bbbbb")); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("rewrite larger than the value ceiling = %v, want ErrInvalidArgument", err)
	}
	if got := cache.EntryCount(); got != 2 {
		t.Fatalf("EntryCount() = %d, want 2", got)
	}
	if got := cache.PendingCount(); got != 2 {
		t.Fatalf("PendingCount() = %d, want 2", got)
	}
	stats := cache.Stats()
	if stats.Rejected != 2 || stats.Writes != 3 || stats.Entries != 2 {
		t.Fatalf("Stats() = %+v, want three accepted writes and two rejections", stats)
	}
}

func TestBarrierBudgetStaysWithinLimit(t *testing.T) {
	cfg := testBarrierConfig()
	cfg.BarrierBudget = 2
	cache := newBarrierCache(t, cfg)
	mustWriteValue(t, cache, "k1", "a")
	mustWriteValue(t, cache, "k2", "bb")
	mustWriteValue(t, cache, "k3", "ccc")
	mustWriteValue(t, cache, "k4", "dddd")
	mustWriteValue(t, cache, "k5", "eeeee")
	first := mustBarrier(t, cache)
	if first != (impl.BarrierReceipt{Number: 65, Sealed: 2, Bytes: 3, Pending: 3, Watermark: 65, Generation: 7}) {
		t.Fatalf("first Barrier = %+v, want two writes sealed at barrier 65", first)
	}
	if got := cache.BarrierOrder(); len(got) != 1 || got[0] != 65 {
		t.Fatalf("BarrierOrder() = %v, want [65]", got)
	}
	entries, ok := cache.BarrierEntries(65)
	if !ok || len(entries) != 2 || entries[0] != "k1" || entries[1] != "k2" {
		t.Fatalf("BarrierEntries(65) = %v/%v, want [k1 k2]", entries, ok)
	}
	if got := cache.PendingKeys(); len(got) != 3 || got[0] != "k3" || got[1] != "k4" || got[2] != "k5" {
		t.Fatalf("PendingKeys() = %v, want [k3 k4 k5]", got)
	}
	if got := cache.UnflushedBytes(); got != 12 {
		t.Fatalf("UnflushedBytes() = %d, want 12", got)
	}
	second := mustBarrier(t, cache)
	if second.Number != 66 || second.Sealed != 2 || second.Bytes != 7 || second.Pending != 1 || second.Watermark != 66 || second.Generation != 8 {
		t.Fatalf("second Barrier = %+v, want two writes sealed at barrier 66", second)
	}
	third := mustBarrier(t, cache)
	if third.Number != 67 || third.Sealed != 1 || third.Bytes != 5 || third.Pending != 0 || third.Watermark != 67 || third.Generation != 9 {
		t.Fatalf("third Barrier = %+v, want the last write sealed at barrier 67", third)
	}
	empty := mustBarrier(t, cache)
	if empty.Number != 67 || empty.Sealed != 0 || empty.Bytes != 0 || empty.Pending != 0 || empty.Watermark != 67 || empty.Generation != 9 {
		t.Fatalf("empty Barrier = %+v, want no change at generation 9", empty)
	}
	if got := cache.BarrierOrder(); len(got) != 3 || got[0] != 65 || got[1] != 66 || got[2] != 67 {
		t.Fatalf("BarrierOrder() = %v, want [65 66 67]", got)
	}
	for i := 1; i <= 5; i++ {
		key := fmt.Sprintf("k%d", i)
		if _, ok := cache.Read(key); !ok {
			t.Fatalf("Read(%s) is not durable after its barrier", key)
		}
	}
}

func TestUnknownBarrierAndTruncateBounds(t *testing.T) {
	cache := newBarrierCache(t, testBarrierConfig())
	if _, ok := cache.BarrierEntries(99); ok {
		t.Fatal("BarrierEntries(99) reported an unknown barrier")
	}
	if _, err := cache.CommitBarrier(impl.BarrierToken{ID: "ghost"}); !errors.Is(err, impl.ErrBarrierMissing) {
		t.Fatalf("CommitBarrier with an unknown token = %v, want ErrBarrierMissing", err)
	}
	if err := cache.AbortBarrier(impl.BarrierToken{ID: "ghost"}); !errors.Is(err, impl.ErrBarrierMissing) {
		t.Fatalf("AbortBarrier with an unknown token = %v, want ErrBarrierMissing", err)
	}
	if _, err := cache.Truncate(63); !errors.Is(err, impl.ErrTruncateRange) {
		t.Fatalf("Truncate below the start barrier = %v, want ErrTruncateRange", err)
	}
	if _, err := cache.Truncate(65); !errors.Is(err, impl.ErrTruncateRange) {
		t.Fatalf("Truncate above the watermark = %v, want ErrTruncateRange", err)
	}
	swept, err := cache.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if swept != (impl.SweepReport{Examined: 0, Reclaimed: 0, Bytes: 0, BudgetLeft: 4, Watermark: 64, Generation: 1}) {
		t.Fatalf("Sweep on an empty cache = %+v, want no change", swept)
	}
	report := cache.Reconcile()
	if !report.Consistent || report.Entries != 0 || report.Barriers != 0 || report.Watermark != 64 || report.Generation != 1 {
		t.Fatalf("Reconcile() = %+v, want a consistent empty cache", report)
	}
	stats := cache.Stats()
	if stats.Rejected != 4 || stats.Sweeps != 1 {
		t.Fatalf("Stats() = %+v, want four rejections and one sweep", stats)
	}
}

func TestSnapshotRoundTripKeepsWatermark(t *testing.T) {
	cfg := testBarrierConfig()
	cache := newBarrierCache(t, cfg)
	mustWriteValue(t, cache, "k1", "v1")
	mustWriteValue(t, cache, "k2", "v2")
	mustBarrier(t, cache)
	mustWriteValue(t, cache, "k3", "v3")
	data, err := cache.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewBarrierCache(impl.CacheConfig{StartBarrier: 64, MaxEntries: 2, MaxValueSize: 2, BarrierBudget: 1, SweepBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Watermark(); got != 65 {
		t.Fatalf("Watermark() after restore = %d, want 65", got)
	}
	if got := fresh.EntryCount(); got != 3 {
		t.Fatalf("EntryCount() after restore = %d, want 3", got)
	}
	if got := fresh.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() after restore = %d, want 1", got)
	}
	if got := fresh.Generation(); got != 5 {
		t.Fatalf("Generation() after restore = %d, want 5", got)
	}
	if value, ok := fresh.Read("k1"); !ok || string(value) != "v1" {
		t.Fatalf("Read(k1) after restore = %q/%v, want v1", value, ok)
	}
	if value, ok := fresh.ReadRaw("k3"); !ok || string(value) != "v3" {
		t.Fatalf("ReadRaw(k3) after restore = %q/%v, want v3", value, ok)
	}
	stats := fresh.Stats()
	if stats.Writes != 3 || stats.Barriers != 1 || stats.SealedEntries != 2 || stats.Watermark != 65 {
		t.Fatalf("Stats() after restore = %+v, want three writes and one barrier", stats)
	}
	receipt := mustBarrier(t, fresh)
	if receipt.Number != 66 || receipt.Sealed != 1 || receipt.Bytes != 2 || receipt.Watermark != 66 || receipt.Generation != 6 {
		t.Fatalf("Barrier after restore = %+v, want barrier 66 at generation 6", receipt)
	}
	if value, ok := fresh.Read("k3"); !ok || string(value) != "v3" {
		t.Fatalf("Read(k3) after the barrier = %q/%v, want v3", value, ok)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	cache := newBarrierCache(t, testBarrierConfig())
	mustWriteValue(t, cache, "k1", "v1")
	mustWriteValue(t, cache, "k2", "v2")
	mustBarrier(t, cache)
	good, err := cache.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-cache-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := cache.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if value, ok := cache.Read("k1"); !ok || string(value) != "v1" {
			t.Fatalf("Read(k1) after rejected payload %d = %q/%v, want v1", i, value, ok)
		}
		if got := cache.EntryCount(); got != 2 {
			t.Fatalf("EntryCount() after rejected payload %d = %d, want 2", i, got)
		}
		if got := cache.Watermark(); got != 65 {
			t.Fatalf("Watermark() after rejected payload %d = %d, want 65", i, got)
		}
		if got := cache.Generation(); got != 4 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 4", i, got)
		}
	}
	if info := mustWriteValue(t, cache, "k3", "v3"); info.Generation != 5 {
		t.Fatalf("Write after rejected payloads = %+v, want generation 5", info)
	}
	if got := cache.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() = %d, want 1", got)
	}
}

func TestParallelDistinctWrites(t *testing.T) {
	cache := newBarrierCache(t, testBarrierConfig())
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			key := fmt.Sprintf("k%d", worker)
			value := fmt.Sprintf("v%d", worker)
			if _, err := cache.Write(key, []byte(value)); err != nil {
				failures <- fmt.Errorf("Write(%s): %w", key, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel write: %v", err)
	}
	if got := cache.EntryCount(); got != workers {
		t.Fatalf("EntryCount() = %d, want %d", got, workers)
	}
	if got := cache.PendingCount(); got != workers {
		t.Fatalf("PendingCount() = %d, want %d", got, workers)
	}
	if got := cache.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7 after six writes", got)
	}
	receipt := mustBarrier(t, cache)
	if receipt.Number != 65 || receipt.Sealed != workers || receipt.Watermark != 65 || receipt.Generation != 8 {
		t.Fatalf("Barrier = %+v, want six writes sealed at barrier 65", receipt)
	}
	for i := 0; i < workers; i++ {
		key := fmt.Sprintf("k%d", i)
		want := fmt.Sprintf("v%d", i)
		if value, ok := cache.Read(key); !ok || string(value) != want {
			t.Fatalf("Read(%s) = %q/%v, want %q", key, value, ok, want)
		}
	}
	if got := cache.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	if got := cache.UnflushedBytes(); got != 0 {
		t.Fatalf("UnflushedBytes() = %d, want 0", got)
	}
	stats := cache.Stats()
	if stats.Writes != workers || stats.Barriers != 1 || stats.Rejected != 0 || stats.Durable != workers {
		t.Fatalf("Stats() = %+v, want six durable writes", stats)
	}
}
