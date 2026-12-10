package task

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	impl "gsb/batch67-go-infra-edge-cache-purge"
)

func zzRSSBytes() uint64 {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				value, _ := strconv.ParseUint(fields[1], 10, 64)
				return value * 1024
			}
		}
	}
	return 0
}

func zzP99(values []time.Duration) time.Duration {
	sorted := append([]time.Duration(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	index := int(float64(len(sorted))*0.99+0.999) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return sorted[index]
}

func zzMustIntegrate(t *testing.T, cache *impl.TaggedCache) {
	t.Helper()
	report, err := cache.Integrity()
	if err != nil {
		t.Fatalf("Integrity: %v", err)
	}
	if !report.Consistent {
		t.Fatalf("Integrity inconsistent: %+v", report)
	}
	if got := cache.EntryCount(); got != report.Entries {
		t.Fatalf("EntryCount=%d integrity=%d", got, report.Entries)
	}
	if got := cache.TagCount(); got != report.Tags {
		t.Fatalf("TagCount=%d integrity=%d", got, report.Tags)
	}
	if got := cache.Bytes(); got != report.Bytes || report.Bytes != report.Expected {
		t.Fatalf("Bytes=%d report=%+v", got, report)
	}
}

func TestZZPurgeStaleAfterCompactionAndKeyPurge(t *testing.T) {
	cfg := impl.CacheConfig{
		TagCapacity:   4,
		EntryCapacity: 16,
		ByteBudget:    1 << 20,
		TagOverhead:   8,
		MaxEntryBytes: 1024,
		CompactBudget: 2,
	}
	cache := impl.NewTaggedCache(cfg)
	mustStore(t, cache, "a", "tag-one", "alpha")
	mustStore(t, cache, "b", "tag-one", "bravo")

	tagTicket, err := cache.BeginFetch("a", "tag-one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cache.PurgeTag("tag-one"); err != nil {
		t.Fatal(err)
	}
	compact, err := cache.Compact()
	if err != nil || compact.Removed != 1 || compact.TagsAfter != 0 {
		t.Fatalf("compact after purge = %+v, %v", compact, err)
	}
	if _, err := cache.CompleteFetch(tagTicket, []byte("resurrected")); !errors.Is(err, impl.ErrPurgeStale) {
		t.Fatalf("late tag fetch = %v, want ErrPurgeStale", err)
	}
	if body, ok := cache.FetchIfPresent("a"); ok || string(body) != "" {
		t.Fatalf("purged key resurrected: %q/%v", body, ok)
	}
	zzMustIntegrate(t, cache)

	mustStore(t, cache, "c", "tag-two", "charlie")
	keyTicket, err := cache.BeginFetch("c", "tag-two")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cache.PurgeKey("c"); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.CompleteFetch(keyTicket, []byte("old-c")); !errors.Is(err, impl.ErrPurgeStale) {
		t.Fatalf("late key fetch = %v, want ErrPurgeStale", err)
	}
	if _, ok := cache.FetchIfPresent("c"); ok {
		t.Fatal("key purged by PurgeKey was resurrected")
	}
	zzMustIntegrate(t, cache)
}

func TestZZBudgetLedgerRecoversAcrossOverwritePurgeCompact(t *testing.T) {
	cfg := impl.CacheConfig{
		TagCapacity:   2,
		EntryCapacity: 16,
		ByteBudget:    100,
		TagOverhead:   10,
		MaxEntryBytes: 100,
		CompactBudget: 2,
	}
	cache := impl.NewTaggedCache(cfg)
	mustStore(t, cache, "a", "t1", "12345")
	mustStore(t, cache, "b", "t1", "12345")
	if got := cache.Bytes(); got != 20 {
		t.Fatalf("Bytes after two t1 entries = %d, want 20", got)
	}
	mustStore(t, cache, "a", "t1", "1234567890")
	if got := cache.Bytes(); got != 25 {
		t.Fatalf("Bytes after growing overwrite = %d, want 25", got)
	}
	mustStore(t, cache, "a", "t1", "1")
	if got := cache.Bytes(); got != 16 {
		t.Fatalf("Bytes after shrinking overwrite = %d, want 16", got)
	}
	mustStore(t, cache, "c", "t2", strings.Repeat("x", 70))
	if got := cache.Bytes(); got != 96 {
		t.Fatalf("Bytes after second tag = %d, want 96", got)
	}

	before := cache.Bytes()
	if _, err := cache.Store("d", "t1", []byte("12345")); !errors.Is(err, impl.ErrBudget) {
		t.Fatalf("budget overflow store = %v, want ErrBudget", err)
	}
	if _, err := cache.Store("c", "t2", []byte(strings.Repeat("y", 75))); !errors.Is(err, impl.ErrBudget) {
		t.Fatalf("budget overflow overwrite = %v, want ErrBudget", err)
	}
	if got := cache.Bytes(); got != before || cache.EntryCount() != 3 {
		t.Fatalf("rejected budget write changed state bytes=%d entries=%d", got, cache.EntryCount())
	}
	zzMustIntegrate(t, cache)

	if _, err := cache.PurgeKey("b"); err != nil {
		t.Fatal(err)
	}
	if got := cache.Bytes(); got != 91 {
		t.Fatalf("Bytes after PurgeKey b = %d, want 91", got)
	}
	mustStore(t, cache, "c", "t2", strings.Repeat("y", 75))
	if got := cache.Bytes(); got != 96 {
		t.Fatalf("Bytes after fit overwrite = %d, want 96", got)
	}
	if _, err := cache.PurgeTag("t1"); err != nil {
		t.Fatal(err)
	}
	if got, ok := cache.TagStat("t1"); !ok || got.Entries != 0 || got.Bytes != 0 {
		t.Fatalf("purged t1 stat = %+v/%v", got, ok)
	}
	if got := cache.Bytes(); got != 95 {
		t.Fatalf("Bytes after PurgeTag t1 = %d, want 95", got)
	}
	compact, err := cache.Compact()
	if err != nil || compact.Removed != 1 || compact.Bytes != 10 || compact.TagsAfter != 1 {
		t.Fatalf("compact empty t1 = %+v, %v", compact, err)
	}
	if got := cache.Bytes(); got != 85 {
		t.Fatalf("Bytes after compact = %d, want 85", got)
	}
	if _, err := cache.PurgeTag("t2"); err != nil {
		t.Fatal(err)
	}
	compact, err = cache.Compact()
	if err != nil || compact.Removed != 1 || compact.TagsAfter != 0 {
		t.Fatalf("final compact = %+v, %v", compact, err)
	}
	if got := cache.Bytes(); got != 0 {
		t.Fatalf("Bytes after all reclaimed = %d, want 0", got)
	}
	zzMustIntegrate(t, cache)
}

func TestZZCompactRoundRobinReachesLateEmptyTag(t *testing.T) {
	cfg := impl.CacheConfig{
		TagCapacity:   4,
		EntryCapacity: 8,
		ByteBudget:    1 << 20,
		TagOverhead:   1,
		MaxEntryBytes: 64,
		CompactBudget: 1,
	}
	cache := impl.NewTaggedCache(cfg)
	for i := 0; i < 4; i++ {
		tag := fmt.Sprintf("t%d", i)
		mustStore(t, cache, fmt.Sprintf("k%d", i), tag, "v")
	}
	if _, err := cache.PurgeKey("k3"); err != nil {
		t.Fatal(err)
	}
	for pass := 0; pass < 3; pass++ {
		report, err := cache.Compact()
		if err != nil || report.Examined != 1 || report.Removed != 0 {
			t.Fatalf("pass %d = %+v, %v", pass, report, err)
		}
	}
	report, err := cache.Compact()
	if err != nil || report.Examined != 1 || report.Removed != 1 || report.TagsAfter != 3 {
		t.Fatalf("late empty tag pass = %+v, %v", report, err)
	}
	if got := cache.Tags(); len(got) != 3 || got[0] != "t0" {
		t.Fatalf("tags after fair compaction = %+v", got)
	}
	zzMustIntegrate(t, cache)
}

func TestZZSnapshotPreservesPurgeEpochsAndTickets(t *testing.T) {
	cfg := impl.CacheConfig{
		TagCapacity:   8,
		EntryCapacity: 16,
		ByteBudget:    1 << 20,
		TagOverhead:   16,
		MaxEntryBytes: 1024,
		CompactBudget: 4,
	}
	cache := impl.NewTaggedCache(cfg)
	mustStore(t, cache, "a", "t", "alpha")
	ticket, err := cache.BeginFetch("a", "t")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cache.PurgeTag("t"); err != nil {
		t.Fatal(err)
	}
	data, err := cache.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := impl.NewTaggedCache(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.CompleteFetch(ticket, []byte("late")); !errors.Is(err, impl.ErrPurgeStale) {
		t.Fatalf("restored late ticket = %v, want ErrPurgeStale", err)
	}
	if got := restored.TagCount(); got != 1 {
		t.Fatalf("restored empty tag count = %d, want 1", got)
	}
	zzMustIntegrate(t, restored)
}

func TestZZPerformance50kEntries64TagsCompactBound(t *testing.T) {
	if testing.Short() {
		t.Skip("performance probe")
	}
	cfg := impl.CacheConfig{
		TagCapacity:   64,
		EntryCapacity: 50000,
		ByteBudget:    64 << 20,
		TagOverhead:   16,
		MaxEntryBytes: 4096,
		CompactBudget: 32,
	}
	cache := impl.NewTaggedCache(cfg)
	for i := 0; i < 50000; i++ {
		key := fmt.Sprintf("key-%05d", i)
		tag := fmt.Sprintf("tag-%02d", i%64)
		body := []byte(fmt.Sprintf("payload-%05d", i))
		if _, err := cache.Store(key, tag, body); err != nil {
			t.Fatalf("store %d: %v", i, err)
		}
	}
	runtime.GC()
	runtime.GC()
	rss := zzRSSBytes()
	t.Logf("50k setup RSS=%.2f MiB bytes=%d", float64(rss)/1048576, cache.Bytes())
	if rss > 64<<20 {
		t.Fatalf("RSS=%d exceeds 64 MiB", rss)
	}
	zzMustIntegrate(t, cache)

	times := make([]time.Duration, 0, 300)
	for i := 0; i < 300; i++ {
		start := time.Now()
		report, err := cache.Compact()
		elapsed := time.Since(start)
		if err != nil {
			t.Fatal(err)
		}
		if report.Examined > 32 {
			t.Fatalf("examined=%d exceeds 32", report.Examined)
		}
		if i == 0 {
			t.Logf("active compact first report=%+v took=%s", report, elapsed)
		}
		times = append(times, elapsed)
	}
	p99 := zzP99(times)
	t.Logf("active Compact p99=%s max=%s", p99, times[len(times)-1])
	if p99 > 5*time.Millisecond {
		t.Fatalf("Compact p99=%s exceeds 5ms", p99)
	}

	for tag := 0; tag < 64; tag++ {
		if _, err := cache.PurgeTag(fmt.Sprintf("tag-%02d", tag)); err != nil {
			t.Fatal(err)
		}
	}
	first, err := cache.Compact()
	if err != nil || first.Examined != 32 || first.Removed != 32 || first.TagsAfter != 32 {
		t.Fatalf("first empty compact = %+v, %v", first, err)
	}
	second, err := cache.Compact()
	if err != nil || second.Examined != 32 || second.Removed != 32 || second.TagsAfter != 0 {
		t.Fatalf("second empty compact = %+v, %v", second, err)
	}
	empty, err := cache.Compact()
	if err != nil || empty.Examined != 0 || empty.Removed != 0 || empty.BudgetLeft != 32 {
		t.Fatalf("empty compact = %+v, %v", empty, err)
	}
	zzMustIntegrate(t, cache)
	runtime.GC()
	runtime.GC()
	finalRSS := zzRSSBytes()
	t.Logf("final RSS=%.2f MiB", float64(finalRSS)/1048576)
	if finalRSS > 64<<20 {
		t.Fatalf("final RSS=%d exceeds 64 MiB", finalRSS)
	}
}
