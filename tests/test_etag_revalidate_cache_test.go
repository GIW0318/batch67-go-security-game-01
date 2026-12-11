package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-etag-revalidate-cache"
)

func testEtagConfig() impl.EtagConfig {
	return impl.EtagConfig{
		MaxEntries:     4,
		MaxBytes:       5000,
		MaxOriginBytes: 3000,
		MaxEntryBytes:  2000,
		TTLTicks:       50,
	}
}

func newTestCache(t *testing.T, cfg impl.EtagConfig) *impl.EtagCache {
	t.Helper()
	return impl.NewEtagCache(cfg)
}

func mustPut(t *testing.T, c *impl.EtagCache, key, origin, etag string, size int64, tick int64) impl.CacheEntry {
	t.Helper()
	e, err := c.Put(key, origin, etag, size, tick)
	if err != nil {
		t.Fatalf("Put(%q) failed: %v", key, err)
	}
	return e
}

func TestNewCacheStartsEmpty(t *testing.T) {
	c := newTestCache(t, testEtagConfig())
	if got := c.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := c.BytesUsed(); got != 0 {
		t.Fatalf("BytesUsed() = %d, want 0", got)
	}
	if got := c.RemainingBytes(); got != 5000 {
		t.Fatalf("RemainingBytes() = %d, want 5000", got)
	}
	e := mustPut(t, c, "k1", "origin-a", "v1", 120, 7)
	if e.Key != "k1" || e.Origin != "origin-a" || e.ETag != "v1" || e.Size != 120 ||
		e.Generation != 1 || e.State != impl.EntryFresh || e.LastUsed != 7 {
		t.Fatalf("entry = %+v, want a fresh first-generation entry", e)
	}
	if got := c.Stats().Entries; got != 1 {
		t.Fatalf("Stats().Entries = %d, want 1", got)
	}
}

func TestConfigureReplacesCacheLimits(t *testing.T) {
	c := newTestCache(t, testEtagConfig())
	cfg := impl.EtagConfig{
		MaxEntries:     6,
		MaxBytes:       9000,
		MaxOriginBytes: 5000,
		MaxEntryBytes:  3000,
		TTLTicks:       80,
	}
	if err := c.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := c.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		mustPut(t, c, fmt.Sprintf("cfg-%d", i), "origin-a", "v1", 10, 1)
	}
	if got := c.Usage(); got != 6 {
		t.Fatalf("Usage() = %d, want 6", got)
	}
	if got := c.BytesUsed(); got != 60 {
		t.Fatalf("BytesUsed() = %d, want 60", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	c := newTestCache(t, testEtagConfig())
	cases := []impl.EtagConfig{
		{MaxEntries: 0, MaxBytes: 5000, MaxOriginBytes: 3000, MaxEntryBytes: 2000, TTLTicks: 50},
		{MaxEntries: 4, MaxBytes: 0, MaxOriginBytes: 3000, MaxEntryBytes: 2000, TTLTicks: 50},
		{MaxEntries: 4, MaxBytes: 5000, MaxOriginBytes: 0, MaxEntryBytes: 2000, TTLTicks: 50},
		{MaxEntries: 4, MaxBytes: 5000, MaxOriginBytes: 3000, MaxEntryBytes: 0, TTLTicks: 50},
		{MaxEntries: 4, MaxBytes: 5000, MaxOriginBytes: 3000, MaxEntryBytes: 2000, TTLTicks: 0},
	}
	for i, cfg := range cases {
		if err := c.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := c.Config(); got != testEtagConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestPutRecordsEntryAndBytes(t *testing.T) {
	c := newTestCache(t, testEtagConfig())
	mustPut(t, c, "k1", "origin-a", "v1", 300, 3)
	e, ok := c.Get("k1", 5)
	if !ok || e.ETag != "v1" || e.Size != 300 || e.Origin != "origin-a" {
		t.Fatalf("Get() = %+v/%v, want the stored entry", e, ok)
	}
	if got := c.BytesUsed(); got != 300 {
		t.Fatalf("BytesUsed() = %d, want 300", got)
	}
	if got := c.BytesByOrigin("origin-a"); got != 300 {
		t.Fatalf("BytesByOrigin() = %d, want 300", got)
	}
	if got := c.SizeOf("k1"); got != 300 {
		t.Fatalf("SizeOf() = %d, want 300", got)
	}
	if got := c.Order(); len(got) != 1 || got[0] != "k1" {
		t.Fatalf("Order() = %v, want [k1]", got)
	}
	if got := c.Stats().Hits; got != 1 {
		t.Fatalf("Stats().Hits = %d, want 1", got)
	}
}

func TestRevalidateMatchingETagKeepsBody(t *testing.T) {
	c := newTestCache(t, testEtagConfig())
	mustPut(t, c, "k1", "origin-a", "v1", 300, 1)
	e, notModified, err := c.Revalidate("k1", "v1", 300, 10)
	if err != nil {
		t.Fatalf("Revalidate failed: %v", err)
	}
	if !notModified {
		t.Fatalf("Revalidate notModified = false, want true")
	}
	if e.Generation != 1 || e.ETag != "v1" || e.Size != 300 || e.LastUsed != 10 {
		t.Fatalf("entry = %+v, want the unchanged first-generation entry", e)
	}
	if got := c.BytesUsed(); got != 300 {
		t.Fatalf("BytesUsed() = %d, want 300", got)
	}
	if got := c.Stats().NotModified; got != 1 {
		t.Fatalf("Stats().NotModified = %d, want 1", got)
	}
}

func TestRevalidateChangedETagReplacesBody(t *testing.T) {
	c := newTestCache(t, testEtagConfig())
	mustPut(t, c, "k1", "origin-a", "v1", 300, 1)
	e, notModified, err := c.Revalidate("k1", "v2", 180, 12)
	if err != nil {
		t.Fatalf("Revalidate failed: %v", err)
	}
	if notModified {
		t.Fatalf("Revalidate notModified = true, want false")
	}
	if e.Generation != 2 || e.ETag != "v2" || e.Size != 180 || e.State != impl.EntryFresh {
		t.Fatalf("entry = %+v, want the second-generation body of 180 bytes", e)
	}
	if got := c.BytesUsed(); got != 180 {
		t.Fatalf("BytesUsed() = %d, want 180", got)
	}
	if got := c.BytesByOrigin("origin-a"); got != 180 {
		t.Fatalf("BytesByOrigin() = %d, want 180", got)
	}
	if got := c.GenerationOf("k1"); got != 2 {
		t.Fatalf("GenerationOf() = %d, want 2", got)
	}
	if got := c.Stats().Replaced; got != 1 {
		t.Fatalf("Stats().Replaced = %d, want 1", got)
	}
}

func TestTouchRevivesStaleEntry(t *testing.T) {
	c := newTestCache(t, testEtagConfig())
	mustPut(t, c, "k1", "origin-a", "v1", 200, 1)
	if err := c.MarkStale("k1"); err != nil {
		t.Fatalf("MarkStale failed: %v", err)
	}
	stale, ok := c.Get("k1", 5)
	if !ok || stale.State != impl.EntryStale {
		t.Fatalf("Get() = %+v/%v, want the stale entry", stale, ok)
	}
	fresh, err := c.Touch("k1", 40)
	if err != nil {
		t.Fatalf("Touch failed: %v", err)
	}
	if fresh.State != impl.EntryFresh || fresh.LastUsed != 40 {
		t.Fatalf("entry = %+v, want the entry fresh at tick 40", fresh)
	}
	stats := c.Stats()
	if stats.Fresh != 1 || stats.Stale != 0 {
		t.Fatalf("stats = %+v, want one fresh entry", stats)
	}
}

func TestPutRejectsBadIdentity(t *testing.T) {
	c := newTestCache(t, testEtagConfig())
	cases := []struct {
		key    string
		origin string
		etag   string
		size   int64
		want   error
	}{
		{"", "origin-a", "v1", 10, impl.ErrInvalidArgument},
		{"k1", "", "v1", 10, impl.ErrInvalidArgument},
		{"k1", "origin-a", "", 10, impl.ErrInvalidArgument},
		{"k1", "origin-a", "v1", 0, impl.ErrInvalidArgument},
		{"k1", "origin-a", "v1", 2001, impl.ErrEntryTooLarge},
	}
	for i, tc := range cases {
		if _, err := c.Put(tc.key, tc.origin, tc.etag, tc.size, 1); !errors.Is(err, tc.want) {
			t.Fatalf("case %d: Put error = %v, want %v", i, err, tc.want)
		}
	}
	if got := c.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := c.BytesUsed(); got != 0 {
		t.Fatalf("BytesUsed() = %d, want 0", got)
	}
}

func TestGetRejectsUnknownKey(t *testing.T) {
	c := newTestCache(t, testEtagConfig())
	if _, ok := c.Get("missing", 1); ok {
		t.Fatalf("Get(missing) = true, want false")
	}
	if got := c.Stats().Misses; got != 1 {
		t.Fatalf("Stats().Misses = %d, want 1", got)
	}
	if err := c.EvictKey("missing"); !errors.Is(err, impl.ErrEntryNotFound) {
		t.Fatalf("EvictKey error = %v, want ErrEntryNotFound", err)
	}
	if err := c.MarkStale("missing"); !errors.Is(err, impl.ErrEntryNotFound) {
		t.Fatalf("MarkStale error = %v, want ErrEntryNotFound", err)
	}
}

func TestRevalidateRejectsUnknownKey(t *testing.T) {
	c := newTestCache(t, testEtagConfig())
	if _, _, err := c.Revalidate("missing", "v1", 100, 1); !errors.Is(err, impl.ErrEntryNotFound) {
		t.Fatalf("Revalidate unknown error = %v, want ErrEntryNotFound", err)
	}
	if got := c.BytesUsed(); got != 0 {
		t.Fatalf("BytesUsed() = %d, want 0", got)
	}
	if got := c.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
}

func TestExpireOnlyDropsOldStaleEntries(t *testing.T) {
	c := newTestCache(t, testEtagConfig())
	mustPut(t, c, "old", "origin-a", "v1", 100, 0)
	mustPut(t, c, "fresh", "origin-a", "v1", 100, 0)
	mustPut(t, c, "newer", "origin-a", "v1", 100, 100)
	if err := c.MarkStale("old"); err != nil {
		t.Fatalf("MarkStale(old) failed: %v", err)
	}
	if err := c.MarkStale("newer"); err != nil {
		t.Fatalf("MarkStale(newer) failed: %v", err)
	}
	if got := c.Expire(120); got != 1 {
		t.Fatalf("Expire() = %d, want 1", got)
	}
	if _, ok := c.Get("old", 120); ok {
		t.Fatalf("old entry still cached after expiry")
	}
	if e, ok := c.Get("newer", 120); !ok || e.State != impl.EntryStale {
		t.Fatalf("newer entry = %+v/%v, want it kept as stale", e, ok)
	}
	if e, ok := c.Get("fresh", 120); !ok || e.State != impl.EntryFresh {
		t.Fatalf("fresh entry = %+v/%v, want it kept as fresh", e, ok)
	}
	if got := c.BytesUsed(); got != 200 {
		t.Fatalf("BytesUsed() = %d, want 200", got)
	}
}

func TestEntryCapEnforced(t *testing.T) {
	cfg := testEtagConfig()
	cfg.MaxEntries = 2
	c := newTestCache(t, cfg)
	mustPut(t, c, "k1", "origin-a", "v1", 10, 1)
	mustPut(t, c, "k2", "origin-a", "v1", 10, 1)
	if _, err := c.Put("k3", "origin-a", "v1", 10, 1); !errors.Is(err, impl.ErrCacheFull) {
		t.Fatalf("put over cap error = %v, want ErrCacheFull", err)
	}
	if got := c.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want 2", got)
	}
	if err := c.EvictKey("k1"); err != nil {
		t.Fatalf("EvictKey failed: %v", err)
	}
	mustPut(t, c, "k3", "origin-a", "v1", 10, 1)
	if got := c.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want capacity to be reused", got)
	}
	if got := c.Stats().Evicted; got != 1 {
		t.Fatalf("Stats().Evicted = %d, want 1", got)
	}
}

func TestByteAndOriginQuotasEnforced(t *testing.T) {
	cfg := testEtagConfig()
	cfg.MaxBytes = 1000
	cfg.MaxOriginBytes = 600
	cfg.MaxEntryBytes = 500
	c := newTestCache(t, cfg)
	mustPut(t, c, "a1", "origin-a", "v1", 400, 1)
	if _, err := c.Put("a2", "origin-a", "v1", 300, 1); !errors.Is(err, impl.ErrOriginQuota) {
		t.Fatalf("origin quota error = %v, want ErrOriginQuota", err)
	}
	mustPut(t, c, "b1", "origin-b", "v1", 400, 1)
	if _, err := c.Put("b2", "origin-b", "v1", 300, 1); !errors.Is(err, impl.ErrByteQuota) {
		t.Fatalf("total quota error = %v, want ErrByteQuota", err)
	}
	if got := c.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want 2", got)
	}
	if got := c.BytesUsed(); got != 800 {
		t.Fatalf("BytesUsed() = %d, want 800", got)
	}
	if got := c.BytesByOrigin("origin-a"); got != 400 {
		t.Fatalf("BytesByOrigin(a) = %d, want 400", got)
	}
	if got := c.RemainingBytes(); got != 200 {
		t.Fatalf("RemainingBytes() = %d, want 200", got)
	}
}

func TestSnapshotRestoresEntriesAndBytes(t *testing.T) {
	c := newTestCache(t, testEtagConfig())
	mustPut(t, c, "a", "origin-a", "v1", 300, 1)
	mustPut(t, c, "b", "origin-b", "v1", 200, 2)
	if _, _, err := c.Revalidate("b", "v2", 250, 3); err != nil {
		t.Fatalf("Revalidate failed: %v", err)
	}
	if err := c.MarkStale("a"); err != nil {
		t.Fatalf("MarkStale failed: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewEtagCache(testEtagConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	a, ok := restored.Get("a", 10)
	if !ok || a.State != impl.EntryStale || a.Size != 300 || a.ETag != "v1" {
		t.Fatalf("restored entry = %+v/%v, want the stale 300-byte entry", a, ok)
	}
	b, ok := restored.Get("b", 10)
	if !ok || b.Generation != 2 || b.Size != 250 || b.ETag != "v2" {
		t.Fatalf("restored entry = %+v/%v, want the second-generation entry", b, ok)
	}
	if got := restored.BytesUsed(); got != 550 {
		t.Fatalf("BytesUsed() = %d, want 550", got)
	}
	if got := restored.BytesByOrigin("origin-b"); got != 250 {
		t.Fatalf("BytesByOrigin(b) = %d, want 250", got)
	}
	order := restored.Order()
	if len(order) != 2 || order[0] != "a" || order[1] != "b" {
		t.Fatalf("Order() = %v, want [a b]", order)
	}
}

func TestConcurrentPutDifferentKeys(t *testing.T) {
	cfg := testEtagConfig()
	cfg.MaxEntries = 16
	c := newTestCache(t, cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = c.Put(fmt.Sprintf("con-%02d", i), "origin-a", "v1", 10, 1)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Put %d failed: %v", i, err)
		}
	}
	if got := c.Usage(); got != workers {
		t.Fatalf("Usage() = %d, want %d", got, workers)
	}
	if got := c.BytesUsed(); got != int64(workers*10) {
		t.Fatalf("BytesUsed() = %d, want %d", got, workers*10)
	}
	for i := 0; i < workers; i++ {
		if _, ok := c.Get(fmt.Sprintf("con-%02d", i), 2); !ok {
			t.Fatalf("key %d missing after concurrent puts", i)
		}
	}
}
