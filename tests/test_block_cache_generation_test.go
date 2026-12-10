package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-block-cache-generation"
)

func testCacheConfig() impl.CacheConfig {
	return impl.CacheConfig{
		Levels:      2,
		Capacity:    4,
		EvictBudget: 8,
		MaxKeys:     8,
		MaxValueLen: 16,
		MaxTickets:  2,
	}
}

func newBlockCache(t *testing.T, cfg impl.CacheConfig) *impl.VersionedBlockCache {
	t.Helper()
	cache := impl.NewVersionedBlockCache(cfg)
	if cache == nil {
		t.Fatal("NewVersionedBlockCache returned nil")
	}
	return cache
}

func mustPutBlock(t *testing.T, cache *impl.VersionedBlockCache, key, value string) impl.StoreReport {
	t.Helper()
	report, err := cache.Put(key, value)
	if err != nil {
		t.Fatalf("Put(%q, %q): %v", key, value, err)
	}
	return report
}

func mustFlushCache(t *testing.T, cache *impl.VersionedBlockCache) impl.FlushReport {
	t.Helper()
	report, err := cache.Flush()
	if err != nil {
		t.Fatalf("Flush: %v", err)
	}
	return report
}

func mustCompactCache(t *testing.T, cache *impl.VersionedBlockCache) impl.CompactReport {
	t.Helper()
	report, err := cache.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	return report
}

func mustReadBlock(t *testing.T, cache *impl.VersionedBlockCache, key string) (string, impl.LoadReport) {
	t.Helper()
	value, report, err := cache.Read(key)
	if err != nil {
		t.Fatalf("Read(%q): %v", key, err)
	}
	return value, report
}

func TestNewCacheStartsEmpty(t *testing.T) {
	cfg := testCacheConfig()
	cache := newBlockCache(t, cfg)
	if got := cache.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := cache.Version(); got != 1 {
		t.Fatalf("Version() = %d, want 1", got)
	}
	if got := cache.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0", got)
	}
	if got := cache.Keys(); len(got) != 0 {
		t.Fatalf("Keys() = %+v, want none", got)
	}
	if got := cache.FileView(); len(got) != 0 {
		t.Fatalf("FileView() = %+v, want none", got)
	}
	if got := cache.CacheKeys(); len(got) != 0 {
		t.Fatalf("CacheKeys() = %+v, want none", got)
	}
	if _, ok := cache.CacheEntryOf("key-a"); ok {
		t.Fatal("CacheEntryOf reported a block that was never loaded")
	}
	if _, ok := cache.Get("key-a"); ok {
		t.Fatal("Get reported a value that was never written")
	}
	stats := cache.Stats()
	if stats.Keys != 0 || stats.Files != 0 || stats.Cached != 0 || stats.Loads != 0 || stats.Version != 1 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty cache at version 1", stats)
	}
	parity, err := cache.Verify()
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !parity.Consistent || parity.Cached != 0 || parity.Keys != 0 || parity.Version != 1 || parity.Stale != 0 {
		t.Fatalf("Verify() = %+v, want a consistent empty cache", parity)
	}
	first := mustPutBlock(t, cache, "key-a", "v1")
	if first.Key != "key-a" || first.Version != 1 || first.Level != 0 || first.Bytes != 2 || first.Revision != 1 {
		t.Fatalf("Put = %+v, want two bytes in the memtable at revision 1", first)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testCacheConfig()
	cache := newBlockCache(t, cfg)
	wider := impl.CacheConfig{
		Levels:      3,
		Capacity:    8,
		EvictBudget: 16,
		MaxKeys:     16,
		MaxValueLen: 32,
		MaxTickets:  4,
	}
	if err := cache.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := cache.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := cache.Version(); got != 1 {
		t.Fatalf("Version() = %d, want the file version untouched by Configure", got)
	}
	report := mustPutBlock(t, cache, "key-a", "abc")
	if report.Bytes != 3 || report.Revision != 1 || report.Generation != 2 {
		t.Fatalf("Put = %+v, want three bytes at generation 2", report)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testCacheConfig()
	cache := newBlockCache(t, cfg)
	cases := []struct {
		name string
		cfg  impl.CacheConfig
	}{
		{"zero levels", impl.CacheConfig{Levels: 0, Capacity: 2, EvictBudget: 2, MaxKeys: 2, MaxValueLen: 8, MaxTickets: 1}},
		{"single level", impl.CacheConfig{Levels: 1, Capacity: 2, EvictBudget: 2, MaxKeys: 2, MaxValueLen: 8, MaxTickets: 1}},
		{"zero capacity", impl.CacheConfig{Levels: 2, Capacity: 0, EvictBudget: 2, MaxKeys: 2, MaxValueLen: 8, MaxTickets: 1}},
		{"zero budget", impl.CacheConfig{Levels: 2, Capacity: 2, EvictBudget: 0, MaxKeys: 2, MaxValueLen: 8, MaxTickets: 1}},
		{"zero keys", impl.CacheConfig{Levels: 2, Capacity: 2, EvictBudget: 2, MaxKeys: 0, MaxValueLen: 8, MaxTickets: 1}},
		{"zero value limit", impl.CacheConfig{Levels: 2, Capacity: 2, EvictBudget: 2, MaxKeys: 2, MaxValueLen: 0, MaxTickets: 1}},
		{"zero tickets", impl.CacheConfig{Levels: 2, Capacity: 2, EvictBudget: 2, MaxKeys: 2, MaxValueLen: 8, MaxTickets: 0}},
	}
	for _, testCase := range cases {
		if err := cache.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := cache.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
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

func TestPutFlushCompactAndGet(t *testing.T) {
	cache := newBlockCache(t, testCacheConfig())
	mustPutBlock(t, cache, "key-a", "v1")
	mustPutBlock(t, cache, "key-b", "v2")
	flushed := mustFlushCache(t, cache)
	if flushed.File != 1 || flushed.Level != 0 || flushed.Keys != 2 || flushed.Bytes != 4 {
		t.Fatalf("Flush = %+v, want two keys in the first level zero file", flushed)
	}
	if flushed.Version != 1 || flushed.Generation != 2 {
		t.Fatalf("Flush = %+v, want version 1 at generation 2", flushed)
	}
	mustPutBlock(t, cache, "key-c", "v3")
	compacted := mustCompactCache(t, cache)
	if compacted.Level != 0 || compacted.Target != 1 || compacted.Moved != 1 || compacted.FilesBefore != 1 || compacted.FilesAfter != 1 {
		t.Fatalf("Compact = %+v, want one level zero file merged into level one", compacted)
	}
	if compacted.Version != 2 || compacted.Generation != 3 || compacted.Evicted != 0 {
		t.Fatalf("Compact = %+v, want version 2 at generation 3", compacted)
	}
	if got := cache.Version(); got != 2 {
		t.Fatalf("Version() = %d, want 2 after the compaction", got)
	}
	for key, want := range map[string]string{"key-a": "v1", "key-b": "v2", "key-c": "v3"} {
		if value, ok := cache.Get(key); !ok || value != want {
			t.Fatalf("Get(%s) = %q/%v, want %q", key, value, ok, want)
		}
	}
	if got := cache.Keys(); len(got) != 3 || got[0] != "key-a" || got[1] != "key-b" || got[2] != "key-c" {
		t.Fatalf("Keys() = %+v, want three ordered keys", got)
	}
	files := cache.FileView()
	if len(files) != 1 || files[0].ID != 2 || files[0].Level != 1 || files[0].Keys != 2 || files[0].Version != 2 {
		t.Fatalf("FileView() = %+v, want the compacted level one file at version 2", files)
	}
	stats := cache.Stats()
	if stats.Keys != 3 || stats.Files != 1 || stats.Version != 2 || stats.Compactions != 1 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want three keys in one file at version 2", stats)
	}
}

func TestReadLoadsAndCaches(t *testing.T) {
	cache := newBlockCache(t, testCacheConfig())
	mustPutBlock(t, cache, "key-a", "alpha")
	mustFlushCache(t, cache)
	value, first := mustReadBlock(t, cache, "key-a")
	if value != "alpha" || first.Version != 1 || first.File != 1 || first.Level != 0 || first.Bytes != 5 {
		t.Fatalf("first Read = %q/%+v, want alpha from the first file", value, first)
	}
	if !first.Miss || first.Hits != 0 || first.Generation != 2 {
		t.Fatalf("first Read = %+v, want a miss at generation 2", first)
	}
	again, second := mustReadBlock(t, cache, "key-a")
	if again != "alpha" || second.Miss || second.Hits != 1 || second.Version != 1 {
		t.Fatalf("second Read = %q/%+v, want a cached hit", again, second)
	}
	entry, ok := cache.CacheEntryOf("key-a")
	if !ok || entry.Version != 1 || entry.Bytes != 5 || entry.Hits != 1 || entry.Stale {
		t.Fatalf("CacheEntryOf(key-a) = %+v/%v, want one current block with one hit", entry, ok)
	}
	keys := cache.CacheKeys()
	if len(keys) != 1 || keys[0].Key != "key-a" || keys[0].Version != 1 || keys[0].Hits != 1 {
		t.Fatalf("CacheKeys() = %+v, want one block for key-a", keys)
	}
	stats := cache.Stats()
	if stats.Cached != 1 || stats.Hits != 1 || stats.Misses != 1 || stats.Loads != 1 || stats.Bytes != 5 {
		t.Fatalf("Stats() = %+v, want one load and one hit", stats)
	}
}

func TestReadRawMatchesCachedRead(t *testing.T) {
	cache := newBlockCache(t, testCacheConfig())
	mustPutBlock(t, cache, "key-a", "alpha")
	mustFlushCache(t, cache)
	rawValue, raw, err := cache.ReadRaw("key-a")
	if err != nil {
		t.Fatalf("ReadRaw(key-a): %v", err)
	}
	if rawValue != "alpha" || raw.Version != 1 || raw.File != 1 || raw.Level != 0 || raw.Bytes != 5 {
		t.Fatalf("ReadRaw = %q/%+v, want alpha from the first file", rawValue, raw)
	}
	if got := cache.CacheKeys(); len(got) != 0 {
		t.Fatalf("CacheKeys() after a direct read = %+v, want an untouched cache", got)
	}
	cached, load := mustReadBlock(t, cache, "key-a")
	if cached != rawValue || !load.Miss {
		t.Fatalf("Read after ReadRaw = %q/%+v, want the same bytes on a miss", cached, load)
	}
	if again, hit := mustReadBlock(t, cache, "key-a"); again != rawValue || hit.Miss || hit.Hits != 1 {
		t.Fatalf("second Read = %q/%+v, want a hit on the same bytes", again, hit)
	}
	rawAgain, rawReport, err := cache.ReadRaw("key-a")
	if err != nil {
		t.Fatalf("second ReadRaw(key-a): %v", err)
	}
	if rawAgain != rawValue || rawReport.Version != raw.Version || rawReport.Bytes != raw.Bytes {
		t.Fatalf("second ReadRaw = %q/%+v, want the same direct result", rawAgain, rawReport)
	}
	stats := cache.Stats()
	if stats.Cached != 1 || stats.Loads != 1 || stats.Hits != 1 {
		t.Fatalf("Stats() = %+v, want the direct reads to leave the counters alone", stats)
	}
}

func TestEvictDropsOverflowingEntries(t *testing.T) {
	cfg := testCacheConfig()
	cfg.Capacity = 3
	cache := newBlockCache(t, cfg)
	keys := []string{"key-a", "key-b", "key-c", "key-d", "key-e"}
	for _, key := range keys {
		mustPutBlock(t, cache, key, "v")
	}
	mustFlushCache(t, cache)
	for _, key := range keys {
		if _, report := mustReadBlock(t, cache, key); !report.Miss {
			t.Fatalf("Read(%s) = %+v, want a first miss", key, report)
		}
	}
	if got := cache.Stats().Cached; got != 5 {
		t.Fatalf("Stats().Cached = %d, want five loaded blocks", got)
	}
	report, err := cache.Evict()
	if err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if report.Examined != 5 || report.Evicted != 2 || report.Stale != 0 || report.Entries != 3 || report.BudgetLeft != 3 {
		t.Fatalf("Evict = %+v, want two overflow entries dropped", report)
	}
	remaining := cache.CacheKeys()
	if len(remaining) != 3 || remaining[0].Key != "key-c" || remaining[1].Key != "key-d" || remaining[2].Key != "key-e" {
		t.Fatalf("CacheKeys() = %+v, want the three newest blocks", remaining)
	}
	stats := cache.Stats()
	if stats.Cached != 3 || stats.Evictions != 2 || stats.Loads != 5 {
		t.Fatalf("Stats() = %+v, want three cached blocks after the pass", stats)
	}
	empty, err := cache.Evict()
	if err != nil {
		t.Fatalf("second Evict: %v", err)
	}
	if empty.Examined != 0 || empty.Evicted != 0 || empty.Entries != 3 || empty.BudgetLeft != 8 {
		t.Fatalf("second Evict = %+v, want no further work", empty)
	}
}

func TestReadRejectsUnknownKey(t *testing.T) {
	cache := newBlockCache(t, testCacheConfig())
	if _, _, err := cache.Read(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Read with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, _, err := cache.Read("ghost"); !errors.Is(err, impl.ErrKeyMissing) {
		t.Fatalf("Read with an unknown key = %v, want ErrKeyMissing", err)
	}
	if _, _, err := cache.ReadRaw(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ReadRaw with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, _, err := cache.ReadRaw("ghost"); !errors.Is(err, impl.ErrKeyMissing) {
		t.Fatalf("ReadRaw with an unknown key = %v, want ErrKeyMissing", err)
	}
	stats := cache.Stats()
	if stats.Rejected != 4 || stats.Loads != 0 || stats.Cached != 0 {
		t.Fatalf("Stats() = %+v, want four rejections and no cached blocks", stats)
	}
}

func TestPutRejectsBadInput(t *testing.T) {
	cfg := testCacheConfig()
	cache := newBlockCache(t, cfg)
	if _, err := cache.Put("", "v"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Put with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.Put("key-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Put with an empty value = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.Put("key-a", "0123456789012345x"); !errors.Is(err, impl.ErrValueTooLarge) {
		t.Fatalf("Put above the value limit = %v, want ErrValueTooLarge", err)
	}
	for i := 0; i < cfg.MaxKeys; i++ {
		mustPutBlock(t, cache, fmt.Sprintf("fill-%d", i), "v")
	}
	if _, err := cache.Put("overflow", "v"); !errors.Is(err, impl.ErrKeyLimit) {
		t.Fatalf("Put beyond the key limit = %v, want ErrKeyLimit", err)
	}
	overwritten := mustPutBlock(t, cache, "fill-0", "v2")
	if overwritten.Revision != uint64(cfg.MaxKeys+1) {
		t.Fatalf("overwriting Put = %+v, want revision %d", overwritten, cfg.MaxKeys+1)
	}
	stats := cache.Stats()
	if stats.Rejected != 4 || stats.Keys != cfg.MaxKeys || stats.Revision != uint64(cfg.MaxKeys+1) {
		t.Fatalf("Stats() = %+v, want four rejections over %d keys", stats, cfg.MaxKeys)
	}
}

func TestPrefetchRejectsUnknownTicket(t *testing.T) {
	cfg := testCacheConfig()
	cache := newBlockCache(t, cfg)
	if _, err := cache.CommitPrefetch(impl.PrefetchTicket{ID: "ghost"}); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("CommitPrefetch with an unknown ticket = %v, want ErrTicketMissing", err)
	}
	if err := cache.AbortPrefetch(impl.PrefetchTicket{ID: "ghost"}); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("AbortPrefetch with an unknown ticket = %v, want ErrTicketMissing", err)
	}
	if _, err := cache.BeginPrefetch(nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginPrefetch with no keys = %v, want ErrInvalidArgument", err)
	}
	tooMany := make([]string, cfg.MaxKeys+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("batch-%d", i)
	}
	if _, err := cache.BeginPrefetch(tooMany); !errors.Is(err, impl.ErrBatchTooLarge) {
		t.Fatalf("BeginPrefetch above the batch limit = %v, want ErrBatchTooLarge", err)
	}
	if _, err := cache.BeginPrefetch([]string{"key-a"}); err != nil {
		t.Fatalf("BeginPrefetch: %v", err)
	}
	if _, err := cache.BeginPrefetch([]string{"key-b"}); err != nil {
		t.Fatalf("second BeginPrefetch: %v", err)
	}
	if _, err := cache.BeginPrefetch([]string{"key-c"}); !errors.Is(err, impl.ErrTicketLimit) {
		t.Fatalf("third BeginPrefetch = %v, want ErrTicketLimit", err)
	}
	if got := cache.Stats().Rejected; got != 5 {
		t.Fatalf("Stats().Rejected = %d, want 5", got)
	}
}

func TestCapacityQuota(t *testing.T) {
	cfg := testCacheConfig()
	cfg.Capacity = 2
	cache := newBlockCache(t, cfg)
	mustPutBlock(t, cache, "key-a", "v1")
	mustPutBlock(t, cache, "key-b", "v2")
	mustPutBlock(t, cache, "key-c", "v3")
	mustFlushCache(t, cache)
	for _, key := range []string{"key-a", "key-b", "key-c"} {
		if _, report := mustReadBlock(t, cache, key); !report.Miss {
			t.Fatalf("Read(%s) = %+v, want a first miss", key, report)
		}
	}
	if got := cache.Stats().Cached; got != 3 {
		t.Fatalf("Stats().Cached = %d, want three blocks above the capacity", got)
	}
	parity, err := cache.Verify()
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if parity.Consistent || parity.Cached != 3 {
		t.Fatalf("Verify() = %+v, want an over-capacity cache reported as inconsistent", parity)
	}
	report, err := cache.Evict()
	if err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if report.Examined != 3 || report.Evicted != 1 || report.Entries != 2 || report.BudgetLeft != 5 {
		t.Fatalf("Evict = %+v, want one entry dropped to fit the capacity", report)
	}
	if got := cache.CacheKeys(); len(got) != 2 || got[0].Key != "key-b" || got[1].Key != "key-c" {
		t.Fatalf("CacheKeys() = %+v, want the two newest blocks", got)
	}
	parity, err = cache.Verify()
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !parity.Consistent || parity.Cached != 2 {
		t.Fatalf("Verify() = %+v, want a consistent cache after the pass", parity)
	}
	if got := cache.Stats().Cached; got != 2 {
		t.Fatalf("Stats().Cached = %d, want 2", got)
	}
}

func TestKeyQuota(t *testing.T) {
	cfg := testCacheConfig()
	cfg.MaxKeys = 3
	cache := newBlockCache(t, cfg)
	mustPutBlock(t, cache, "key-a", "v1")
	mustPutBlock(t, cache, "key-b", "v2")
	mustPutBlock(t, cache, "key-c", "v3")
	if _, err := cache.Put("key-d", "v4"); !errors.Is(err, impl.ErrKeyLimit) {
		t.Fatalf("Put beyond the key quota = %v, want ErrKeyLimit", err)
	}
	overwritten := mustPutBlock(t, cache, "key-a", "v1b")
	if overwritten.Revision != 4 || overwritten.Bytes != 3 {
		t.Fatalf("overwriting Put = %+v, want revision 4", overwritten)
	}
	if got := cache.Keys(); len(got) != 3 {
		t.Fatalf("Keys() = %+v, want three keys", got)
	}
	stats := cache.Stats()
	if stats.Rejected != 1 || stats.Keys != 3 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want one rejection and four accepted writes", stats)
	}
}

func TestSnapshotRoundTripKeepsVersion(t *testing.T) {
	cfg := testCacheConfig()
	cache := newBlockCache(t, cfg)
	mustPutBlock(t, cache, "key-a", "v1")
	mustPutBlock(t, cache, "key-b", "v2")
	mustFlushCache(t, cache)
	mustPutBlock(t, cache, "key-c", "v3")
	mustCompactCache(t, cache)
	if value, report := mustReadBlock(t, cache, "key-a"); value != "v1" || report.Version != 2 || !report.Miss {
		t.Fatalf("Read(key-a) = %q/%+v, want v1 loaded from version 2", value, report)
	}
	data, err := cache.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewVersionedBlockCache(impl.CacheConfig{
		Levels:      2,
		Capacity:    2,
		EvictBudget: 2,
		MaxKeys:     4,
		MaxValueLen: 8,
		MaxTickets:  1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Version(); got != 2 {
		t.Fatalf("Version() after restore = %d, want 2", got)
	}
	if got := fresh.Generation(); got != 3 {
		t.Fatalf("Generation() after restore = %d, want 3", got)
	}
	if got := fresh.Revision(); got != 3 {
		t.Fatalf("Revision() after restore = %d, want 3", got)
	}
	if got := fresh.Keys(); len(got) != 3 || got[0] != "key-a" || got[2] != "key-c" {
		t.Fatalf("Keys() after restore = %+v, want three keys", got)
	}
	for key, want := range map[string]string{"key-a": "v1", "key-b": "v2", "key-c": "v3"} {
		if value, ok := fresh.Get(key); !ok || value != want {
			t.Fatalf("Get(%s) after restore = %q/%v, want %q", key, value, ok, want)
		}
	}
	if got := fresh.FileView(); len(got) != 1 || got[0].Level != 1 || got[0].Version != 2 {
		t.Fatalf("FileView() after restore = %+v, want the compacted file at version 2", got)
	}
	keys := fresh.CacheKeys()
	if len(keys) != 1 || keys[0].Key != "key-a" || keys[0].Version != 2 {
		t.Fatalf("CacheKeys() after restore = %+v, want the cached block of version 2", keys)
	}
	if value, report := mustReadBlock(t, fresh, "key-a"); value != "v1" || report.Miss || report.Hits != 1 {
		t.Fatalf("Read(key-a) after restore = %q/%+v, want a cached hit", value, report)
	}
	continued := mustPutBlock(t, fresh, "key-d", "v4")
	if continued.Revision != 4 || continued.Version != 2 {
		t.Fatalf("Put after restore = %+v, want revision 4 at version 2", continued)
	}
	flushed := mustFlushCache(t, fresh)
	if flushed.Keys != 2 || flushed.Version != 2 || flushed.Generation != 4 {
		t.Fatalf("Flush after restore = %+v, want two keys at generation 4", flushed)
	}
	if value, report := mustReadBlock(t, fresh, "key-b"); value != "v2" || report.Version != 2 || !report.Miss {
		t.Fatalf("Read(key-b) after restore = %q/%+v, want v2 from version 2", value, report)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	cache := newBlockCache(t, testCacheConfig())
	mustPutBlock(t, cache, "key-a", "v1")
	mustFlushCache(t, cache)
	if _, report := mustReadBlock(t, cache, "key-a"); !report.Miss {
		t.Fatalf("Read(key-a) = %+v, want a first miss", report)
	}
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
		if value, ok := cache.Get("key-a"); !ok || value != "v1" {
			t.Fatalf("Get(key-a) after rejected payload %d = %q/%v, want v1", i, value, ok)
		}
		if got := cache.Version(); got != 1 {
			t.Fatalf("Version() after rejected payload %d = %d, want 1", i, got)
		}
		if got := cache.CacheKeys(); len(got) != 1 || got[0].Version != 1 {
			t.Fatalf("CacheKeys() after rejected payload %d = %+v, want the live block", i, got)
		}
		if got := cache.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
	}
	continued := mustPutBlock(t, cache, "key-b", "v2")
	if continued.Revision != 2 {
		t.Fatalf("Put after rejected payloads = %+v, want revision 2", continued)
	}
}

func TestParallelReadsOfDistinctKeys(t *testing.T) {
	cfg := testCacheConfig()
	cfg.Capacity = 8
	cfg.MaxKeys = 8
	cache := newBlockCache(t, cfg)
	const readers = 6
	for i := 0; i < readers; i++ {
		mustPutBlock(t, cache, fmt.Sprintf("key-%d", i), fmt.Sprintf("value-%d", i))
	}
	mustFlushCache(t, cache)
	var wg sync.WaitGroup
	failures := make(chan error, readers*2)
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			key := fmt.Sprintf("key-%d", index)
			value, report, err := cache.Read(key)
			if err != nil {
				failures <- fmt.Errorf("Read(%s): %w", key, err)
				return
			}
			if !report.Miss || value != fmt.Sprintf("value-%d", index) {
				failures <- fmt.Errorf("Read(%s) = %q/%+v, want a miss with the stored value", key, value, report)
			}
		}(i)
	}
	wg.Wait()
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			key := fmt.Sprintf("key-%d", index)
			value, report, err := cache.Read(key)
			if err != nil {
				failures <- fmt.Errorf("second Read(%s): %w", key, err)
				return
			}
			if report.Miss || report.Hits != 1 || value != fmt.Sprintf("value-%d", index) {
				failures <- fmt.Errorf("second Read(%s) = %q/%+v, want a hit", key, value, report)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel read: %v", err)
	}
	stats := cache.Stats()
	if stats.Cached != readers || stats.Loads != readers || stats.Misses != readers || stats.Hits != readers {
		t.Fatalf("Stats() = %+v, want %d loads and %d hits", stats, readers, readers)
	}
	if got := cache.CacheKeys(); len(got) != readers {
		t.Fatalf("CacheKeys() = %+v, want %d blocks", got, readers)
	}
	parity, err := cache.Verify()
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !parity.Consistent || parity.Cached != readers || parity.Stale != 0 {
		t.Fatalf("Verify() = %+v, want %d consistent cached blocks", parity, readers)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want reads to leave the generation alone", got)
	}
}
