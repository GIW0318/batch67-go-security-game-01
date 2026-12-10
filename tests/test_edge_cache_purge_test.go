package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-edge-cache-purge"
)

func testCacheConfig() impl.CacheConfig {
	return impl.CacheConfig{
		TagCapacity:   64,
		EntryCapacity: 32,
		ByteBudget:    4 << 20,
		TagOverhead:   16,
		MaxEntryBytes: 4096,
		CompactBudget: 8,
	}
}

func newTaggedCache(t *testing.T, cfg impl.CacheConfig) *impl.TaggedCache {
	t.Helper()
	cache := impl.NewTaggedCache(cfg)
	if cache == nil {
		t.Fatal("NewTaggedCache returned nil")
	}
	return cache
}

func mustStore(t *testing.T, cache *impl.TaggedCache, key, tag, body string) impl.CacheEntry {
	t.Helper()
	entry, err := cache.Store(key, tag, []byte(body))
	if err != nil {
		t.Fatalf("Store(%s, %s): %v", key, tag, err)
	}
	return entry
}

func TestNewCacheStartsEmpty(t *testing.T) {
	cfg := testCacheConfig()
	cache := newTaggedCache(t, cfg)
	if got := cache.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := cache.State(); got != impl.CacheOpen {
		t.Fatalf("State() = %q, want %q", got, impl.CacheOpen)
	}
	if got := cache.EntryCount(); got != 0 {
		t.Fatalf("EntryCount() = %d, want 0", got)
	}
	if got := cache.TagCount(); got != 0 {
		t.Fatalf("TagCount() = %d, want 0", got)
	}
	if got := cache.Bytes(); got != 0 {
		t.Fatalf("Bytes() = %d, want 0", got)
	}
	if got := cache.Budget(); got != 4<<20 {
		t.Fatalf("Budget() = %d, want the configured four mebibytes", got)
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := cache.Keys(); len(got) != 0 {
		t.Fatalf("Keys() = %+v, want none", got)
	}
	if got := cache.Tags(); len(got) != 0 {
		t.Fatalf("Tags() = %+v, want none", got)
	}
	if _, ok := cache.Lookup("a"); ok {
		t.Fatal("Lookup(a) reported an entry that was never stored")
	}
	if _, ok := cache.FetchIfPresent("a"); ok {
		t.Fatal("FetchIfPresent(a) reported a response that was never stored")
	}
	stats := cache.Stats()
	if stats.Entries != 0 || stats.Tags != 0 || stats.Bytes != 0 || stats.Fetches != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty cache at generation 1", stats)
	}
	report, err := cache.Integrity()
	if err != nil {
		t.Fatalf("Integrity: %v", err)
	}
	if !report.Consistent || report.Entries != 0 || report.Tags != 0 || report.Bytes != 0 {
		t.Fatalf("Integrity() = %+v, want a consistent empty cache", report)
	}
}

func TestConfigureBoundsAccepted(t *testing.T) {
	cfg := testCacheConfig()
	cache := newTaggedCache(t, cfg)
	wider := cfg
	wider.TagCapacity = 128
	wider.EntryCapacity = 64
	wider.ByteBudget = 8 << 20
	wider.TagOverhead = 32
	wider.MaxEntryBytes = 8192
	wider.CompactBudget = 16
	if err := cache.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := cache.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	entry := mustStore(t, cache, "a", "release-7", "alpha")
	if entry.Key != "a" || entry.Tag != "release-7" || entry.Version != 1 || entry.Bytes != 5 {
		t.Fatalf("Store = %+v, want the first version of a five byte response", entry)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testCacheConfig()
	cache := newTaggedCache(t, cfg)
	cases := []struct {
		name string
		cfg  impl.CacheConfig
	}{
		{"zero tags", impl.CacheConfig{TagCapacity: 0, EntryCapacity: 4, ByteBudget: 1 << 20, TagOverhead: 8, MaxEntryBytes: 1024, CompactBudget: 2}},
		{"zero entries", impl.CacheConfig{TagCapacity: 4, EntryCapacity: 0, ByteBudget: 1 << 20, TagOverhead: 8, MaxEntryBytes: 1024, CompactBudget: 2}},
		{"zero budget", impl.CacheConfig{TagCapacity: 4, EntryCapacity: 4, ByteBudget: 0, TagOverhead: 8, MaxEntryBytes: 1024, CompactBudget: 2}},
		{"zero overhead", impl.CacheConfig{TagCapacity: 4, EntryCapacity: 4, ByteBudget: 1 << 20, TagOverhead: 0, MaxEntryBytes: 1024, CompactBudget: 2}},
		{"zero entry bytes", impl.CacheConfig{TagCapacity: 4, EntryCapacity: 4, ByteBudget: 1 << 20, TagOverhead: 8, MaxEntryBytes: 0, CompactBudget: 2}},
		{"negative compact budget", impl.CacheConfig{TagCapacity: 4, EntryCapacity: 4, ByteBudget: 1 << 20, TagOverhead: 8, MaxEntryBytes: 1024, CompactBudget: -1}},
	}
	for _, testCase := range cases {
		if err := cache.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := cache.Config(); got != cfg {
		t.Fatalf("Config() after rejected bounds = %+v, want %+v", got, cfg)
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
	if err := cache.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestFetchMissThenHit(t *testing.T) {
	cache := newTaggedCache(t, testCacheConfig())
	body, first, err := cache.Fetch("a", "release-7")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if string(body) != "origin:a" {
		t.Fatalf("Fetch body = %q, want the canonical origin response", body)
	}
	if first.Hit || !first.Filled || first.Bytes != 8 || first.Version != 1 || first.Generation != 2 {
		t.Fatalf("first Fetch = %+v, want a filled miss at generation 2", first)
	}
	again, second, err := cache.Fetch("a", "release-7")
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if string(again) != "origin:a" {
		t.Fatalf("second Fetch body = %q, want the cached response", again)
	}
	if !second.Hit || second.Filled || second.Version != 1 {
		t.Fatalf("second Fetch = %+v, want a hit", second)
	}
	stored, ok := cache.FetchIfPresent("a")
	if !ok || string(stored) != "origin:a" {
		t.Fatalf("FetchIfPresent(a) = %q/%v, want the cached response", stored, ok)
	}
	entry, ok := cache.Lookup("a")
	if !ok || entry.Key != "a" || entry.Tag != "release-7" || entry.Version != 1 || entry.Bytes != 8 {
		t.Fatalf("Lookup(a) = %+v/%v, want the cached entry", entry, ok)
	}
	if got := cache.EntryCount(); got != 1 {
		t.Fatalf("EntryCount() = %d, want 1", got)
	}
	if got := cache.TagCount(); got != 1 {
		t.Fatalf("TagCount() = %d, want 1", got)
	}
	if got := cache.Keys(); len(got) != 1 || got[0] != "a" {
		t.Fatalf("Keys() = %+v, want [a]", got)
	}
	if got := cache.Tags(); len(got) != 1 || got[0] != "release-7" {
		t.Fatalf("Tags() = %+v, want [release-7]", got)
	}
	stats := cache.Stats()
	if stats.Fetches != 2 || stats.Hits != 1 || stats.Misses != 1 || stats.Entries != 1 {
		t.Fatalf("Stats() = %+v, want one hit and one miss", stats)
	}
}

func TestStoreAndOverwriteVersion(t *testing.T) {
	cache := newTaggedCache(t, testCacheConfig())
	first := mustStore(t, cache, "a", "release-7", "alpha")
	if first.Version != 1 || first.Bytes != 5 {
		t.Fatalf("first Store = %+v, want version 1 of a five byte response", first)
	}
	second := mustStore(t, cache, "a", "release-7", "beta")
	if second.Version != 2 || second.Bytes != 4 {
		t.Fatalf("overwrite = %+v, want version 2 of a four byte response", second)
	}
	body, ok := cache.FetchIfPresent("a")
	if !ok || string(body) != "beta" {
		t.Fatalf("FetchIfPresent(a) = %q/%v, want the second version", body, ok)
	}
	entry, ok := cache.Lookup("a")
	if !ok || entry.Version != 2 || entry.Bytes != 4 {
		t.Fatalf("Lookup(a) = %+v/%v, want version 2", entry, ok)
	}
	mustStore(t, cache, "b", "release-7", "gamma")
	if got := cache.Keys(); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("Keys() = %+v, want a and b", got)
	}
	tag, ok := cache.TagStat("release-7")
	if !ok || tag.Entries != 2 {
		t.Fatalf("TagStat(release-7) = %+v/%v, want two entries", tag, ok)
	}
	if got := cache.TagKeys("release-7"); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("TagKeys(release-7) = %+v, want a and b", got)
	}
	if got := cache.Stats().Stores; got != 3 {
		t.Fatalf("Stats().Stores = %d, want 3", got)
	}
}

func TestPurgeTagRemovesEntries(t *testing.T) {
	cache := newTaggedCache(t, testCacheConfig())
	mustStore(t, cache, "a", "release-7", "alpha")
	mustStore(t, cache, "b", "release-7", "bravo")
	mustStore(t, cache, "c", "release-8", "charlie")
	before := cache.Bytes()
	report, err := cache.PurgeTag("release-7")
	if err != nil {
		t.Fatalf("PurgeTag: %v", err)
	}
	if report.Tag != "release-7" || report.Purged != 2 || report.Bytes <= 0 {
		t.Fatalf("PurgeTag = %+v, want two released responses", report)
	}
	if _, ok := cache.FetchIfPresent("a"); ok {
		t.Fatal("FetchIfPresent(a) hit a key that was purged")
	}
	if _, ok := cache.FetchIfPresent("b"); ok {
		t.Fatal("FetchIfPresent(b) hit a key that was purged")
	}
	if body, ok := cache.FetchIfPresent("c"); !ok || string(body) != "charlie" {
		t.Fatalf("FetchIfPresent(c) = %q/%v, want the untouched response", body, ok)
	}
	if got := cache.Keys(); len(got) != 1 || got[0] != "c" {
		t.Fatalf("Keys() = %+v, want [c]", got)
	}
	if got := cache.Bytes(); got >= before {
		t.Fatalf("Bytes() = %d, want fewer than the %d charged before the purge", got, before)
	}
	stats := cache.Stats()
	if stats.Purges != 1 || stats.PurgedEntries != 2 || stats.Entries != 1 {
		t.Fatalf("Stats() = %+v, want one purge of two entries", stats)
	}
}

func TestBeginAndCompleteFetch(t *testing.T) {
	cache := newTaggedCache(t, testCacheConfig())
	ticket, err := cache.BeginFetch("a", "release-7")
	if err != nil {
		t.Fatalf("BeginFetch: %v", err)
	}
	if ticket.ID == "" || ticket.Key != "a" || ticket.Tag != "release-7" {
		t.Fatalf("BeginFetch = %+v, want a ticket for a under release-7", ticket)
	}
	entry, err := cache.CompleteFetch(ticket, []byte("alpha"))
	if err != nil {
		t.Fatalf("CompleteFetch: %v", err)
	}
	if entry.Key != "a" || entry.Tag != "release-7" || entry.Version != 1 || entry.Bytes != 5 {
		t.Fatalf("CompleteFetch = %+v, want the first version", entry)
	}
	body, ok := cache.FetchIfPresent("a")
	if !ok || string(body) != "alpha" {
		t.Fatalf("FetchIfPresent(a) = %q/%v, want alpha", body, ok)
	}
	second, err := cache.BeginFetch("b", "release-7")
	if err != nil {
		t.Fatalf("second BeginFetch: %v", err)
	}
	if _, err := cache.CompleteFetch(second, []byte("bravo")); err != nil {
		t.Fatalf("second CompleteFetch: %v", err)
	}
	if _, err := cache.CompleteFetch(ticket, []byte("alpha")); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("repeated CompleteFetch = %v, want ErrTicketMissing", err)
	}
	if _, err := cache.CompleteFetch(impl.FetchTicket{ID: "ghost"}, []byte("x")); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("CompleteFetch with an unknown ticket = %v, want ErrTicketMissing", err)
	}
	if got := cache.EntryCount(); got != 2 {
		t.Fatalf("EntryCount() = %d, want 2", got)
	}
	if got := cache.Stats().Stores; got != 2 {
		t.Fatalf("Stats().Stores = %d, want 2", got)
	}
}

func TestLookupTagsAndKeysSorted(t *testing.T) {
	cache := newTaggedCache(t, testCacheConfig())
	mustStore(t, cache, "c", "tag-two", "charlie")
	mustStore(t, cache, "a", "tag-one", "alpha")
	mustStore(t, cache, "b", "tag-one", "bravo")
	if got := cache.Keys(); len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "c" {
		t.Fatalf("Keys() = %+v, want ascending keys", got)
	}
	if got := cache.Tags(); len(got) != 2 || got[0] != "tag-one" || got[1] != "tag-two" {
		t.Fatalf("Tags() = %+v, want ascending tags", got)
	}
	if got := cache.TagKeys("tag-one"); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("TagKeys(tag-one) = %+v, want a and b", got)
	}
	entry, ok := cache.Lookup("b")
	if !ok || entry.Tag != "tag-one" || entry.Version != 1 || entry.Bytes != 5 {
		t.Fatalf("Lookup(b) = %+v/%v, want the stored tag-one entry", entry, ok)
	}
	if _, ok := cache.Lookup("z"); ok {
		t.Fatal("Lookup(z) reported an entry that was never stored")
	}
	if got := cache.EntryCount(); got != 3 {
		t.Fatalf("EntryCount() = %d, want 3", got)
	}
	if got := cache.TagCount(); got != 2 {
		t.Fatalf("TagCount() = %d, want 2", got)
	}
}

func TestPurgeRejectsUnknownTagAndKey(t *testing.T) {
	cache := newTaggedCache(t, testCacheConfig())
	if _, err := cache.PurgeTag("ghost"); !errors.Is(err, impl.ErrTagMissing) {
		t.Fatalf("PurgeTag(ghost) = %v, want ErrTagMissing", err)
	}
	if _, err := cache.PurgeKey("ghost"); !errors.Is(err, impl.ErrEntryMissing) {
		t.Fatalf("PurgeKey(ghost) = %v, want ErrEntryMissing", err)
	}
	if _, ok := cache.TagStat("ghost"); ok {
		t.Fatal("TagStat(ghost) reported a tag that was never used")
	}
	if got := cache.TagKeys("ghost"); len(got) != 0 {
		t.Fatalf("TagKeys(ghost) = %+v, want none", got)
	}
	mustStore(t, cache, "a", "release-7", "alpha")
	report, err := cache.PurgeKey("a")
	if err != nil {
		t.Fatalf("PurgeKey: %v", err)
	}
	if report.Key != "a" || report.Purged != 1 || report.Bytes != 5 {
		t.Fatalf("PurgeKey = %+v, want one released five byte response", report)
	}
	if _, ok := cache.FetchIfPresent("a"); ok {
		t.Fatal("FetchIfPresent(a) hit a purged key")
	}
	if _, err := cache.PurgeKey("a"); !errors.Is(err, impl.ErrEntryMissing) {
		t.Fatalf("repeated PurgeKey = %v, want ErrEntryMissing", err)
	}
	if got := cache.Stats().Rejected; got != 3 {
		t.Fatalf("Stats().Rejected = %d, want 3", got)
	}
}

func TestWriteRejectsInvalidInput(t *testing.T) {
	cache := newTaggedCache(t, testCacheConfig())
	if _, err := cache.Store("", "release-7", []byte("alpha")); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Store with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.Store("a", "", []byte("alpha")); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Store with an empty tag = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.Store("a", "release-7", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Store with an empty response = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.Store("a", "release-7", make([]byte, 4097)); !errors.Is(err, impl.ErrEntryBytes) {
		t.Fatalf("Store above the entry size limit = %v, want ErrEntryBytes", err)
	}
	if _, _, err := cache.Fetch("", "release-7"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Fetch with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, _, err := cache.Fetch("a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Fetch with an empty tag = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.BeginFetch("", "release-7"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginFetch with an empty key = %v, want ErrInvalidArgument", err)
	}
	ticket, err := cache.BeginFetch("a", "release-7")
	if err != nil {
		t.Fatalf("BeginFetch: %v", err)
	}
	if _, err := cache.CompleteFetch(ticket, nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CompleteFetch with an empty response = %v, want ErrInvalidArgument", err)
	}
	if got := cache.EntryCount(); got != 0 {
		t.Fatalf("EntryCount() = %d, want 0", got)
	}
	if got := cache.Stats().Rejected; got != 8 {
		t.Fatalf("Stats().Rejected = %d, want 8", got)
	}
	entry := mustStore(t, cache, "a", "release-7", "alpha")
	if entry.Version != 1 {
		t.Fatalf("Store after the rejections = %+v, want version 1", entry)
	}
}

func TestEntryAndTagCapacity(t *testing.T) {
	cfg := testCacheConfig()
	cfg.TagCapacity = 2
	cfg.EntryCapacity = 2
	cache := newTaggedCache(t, cfg)
	mustStore(t, cache, "a", "tag-one", "alpha")
	mustStore(t, cache, "b", "tag-one", "bravo")
	if _, err := cache.Store("c", "tag-one", []byte("charlie")); !errors.Is(err, impl.ErrEntryLimit) {
		t.Fatalf("Store at the entry capacity = %v, want ErrEntryLimit", err)
	}
	mustStore(t, cache, "d", "tag-two", "delta")
	if _, err := cache.Store("e", "tag-three", []byte("echo")); !errors.Is(err, impl.ErrTagLimit) {
		t.Fatalf("Store at the tag capacity = %v, want ErrTagLimit", err)
	}
	if _, err := cache.PurgeKey("a"); err != nil {
		t.Fatalf("PurgeKey: %v", err)
	}
	if _, err := cache.Store("e", "tag-three", []byte("echo")); !errors.Is(err, impl.ErrTagLimit) {
		t.Fatalf("Store with a free entry slot but no tag slot = %v, want ErrTagLimit", err)
	}
	if got := cache.EntryCount(); got != 2 {
		t.Fatalf("EntryCount() = %d, want 2", got)
	}
	if got := cache.TagCount(); got != 2 {
		t.Fatalf("TagCount() = %d, want 2", got)
	}
	if got := cache.Stats().Rejected; got != 3 {
		t.Fatalf("Stats().Rejected = %d, want 3", got)
	}
}

func TestCompactBudgetBounds(t *testing.T) {
	cfg := testCacheConfig()
	cfg.CompactBudget = 1
	cache := newTaggedCache(t, cfg)
	mustStore(t, cache, "a", "tag-one", "alpha")
	mustStore(t, cache, "b", "tag-two", "bravo")
	if _, err := cache.PurgeKey("a"); err != nil {
		t.Fatalf("PurgeKey(a): %v", err)
	}
	if _, err := cache.PurgeKey("b"); err != nil {
		t.Fatalf("PurgeKey(b): %v", err)
	}
	if got := cache.TagCount(); got != 2 {
		t.Fatalf("TagCount() = %d, want the two empty tags left by the purges", got)
	}
	first, err := cache.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if first.Examined != 1 || first.Removed != 1 || first.BudgetLeft != 0 || first.TagsBefore != 2 || first.TagsAfter != 1 {
		t.Fatalf("first Compact = %+v, want one of two tags reclaimed", first)
	}
	second, err := cache.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if second.Examined != 1 || second.Removed != 1 || second.BudgetLeft != 0 || second.TagsAfter != 0 {
		t.Fatalf("second Compact = %+v, want the last tag reclaimed", second)
	}
	empty, err := cache.Compact()
	if err != nil {
		t.Fatalf("empty Compact: %v", err)
	}
	if empty.Examined != 0 || empty.Removed != 0 || empty.BudgetLeft != 1 || empty.TagsAfter != 0 {
		t.Fatalf("empty Compact = %+v, want an empty pass with the whole budget left", empty)
	}
	if got := cache.EntryCount(); got != 0 {
		t.Fatalf("EntryCount() = %d, want 0", got)
	}
}

func TestSnapshotRoundTripKeepsTags(t *testing.T) {
	cfg := testCacheConfig()
	cache := newTaggedCache(t, cfg)
	mustStore(t, cache, "a", "tag-one", "alpha")
	mustStore(t, cache, "b", "tag-two", "bravo")
	if _, err := cache.PurgeKey("b"); err != nil {
		t.Fatalf("PurgeKey(b): %v", err)
	}
	data, err := cache.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewTaggedCache(impl.CacheConfig{
		TagCapacity:   2,
		EntryCapacity: 2,
		ByteBudget:    1 << 20,
		TagOverhead:   1,
		MaxEntryBytes: 16,
		CompactBudget: 1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.EntryCount(); got != 1 {
		t.Fatalf("EntryCount() after restore = %d, want 1", got)
	}
	if got := fresh.TagCount(); got != 2 {
		t.Fatalf("TagCount() after restore = %d, want the empty tag to survive", got)
	}
	if got, want := fresh.Bytes(), cache.Bytes(); got != want {
		t.Fatalf("Bytes() after restore = %d, want %d", got, want)
	}
	entry, ok := fresh.Lookup("a")
	if !ok || entry.Tag != "tag-one" || entry.Version != 1 {
		t.Fatalf("Lookup(a) after restore = %+v/%v, want the stored entry", entry, ok)
	}
	if body, ok := fresh.FetchIfPresent("a"); !ok || string(body) != "alpha" {
		t.Fatalf("FetchIfPresent(a) after restore = %q/%v, want alpha", body, ok)
	}
	if _, ok := fresh.FetchIfPresent("b"); ok {
		t.Fatal("FetchIfPresent(b) hit a key that was purged before the snapshot")
	}
	mustStore(t, fresh, "c", "tag-two", "charlie")
	if body, ok := fresh.FetchIfPresent("c"); !ok || string(body) != "charlie" {
		t.Fatalf("FetchIfPresent(c) = %q/%v, want charlie", body, ok)
	}
	if got := fresh.EntryCount(); got != 2 {
		t.Fatalf("EntryCount() = %d, want 2", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	cache := newTaggedCache(t, testCacheConfig())
	mustStore(t, cache, "a", "release-7", "alpha")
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
		if got := cache.EntryCount(); got != 1 {
			t.Fatalf("EntryCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := cache.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
		body, ok := cache.FetchIfPresent("a")
		if !ok || string(body) != "alpha" {
			t.Fatalf("FetchIfPresent(a) after rejected payload %d = %q/%v, want alpha", i, body, ok)
		}
	}
	mustStore(t, cache, "b", "release-7", "bravo")
	if got := cache.EntryCount(); got != 2 {
		t.Fatalf("EntryCount() = %d, want 2", got)
	}
}

func TestParallelStoresToSeparateKeys(t *testing.T) {
	cfg := testCacheConfig()
	cfg.EntryCapacity = 8
	cfg.TagCapacity = 8
	cache := newTaggedCache(t, cfg)
	const writers = 6
	var wg sync.WaitGroup
	failures := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			key := fmt.Sprintf("key-%d", index)
			tag := fmt.Sprintf("tag-%d", index)
			body := fmt.Sprintf("body-%d", index)
			if _, err := cache.Store(key, tag, []byte(body)); err != nil {
				failures <- fmt.Errorf("Store(%s): %w", key, err)
				return
			}
			stored, ok := cache.FetchIfPresent(key)
			if !ok || string(stored) != body {
				failures <- fmt.Errorf("FetchIfPresent(%s) = %q/%v, want %q", key, stored, ok, body)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel store: %v", err)
	}
	if got := cache.EntryCount(); got != writers {
		t.Fatalf("EntryCount() = %d, want %d", got, writers)
	}
	if got := cache.TagCount(); got != writers {
		t.Fatalf("TagCount() = %d, want %d", got, writers)
	}
	if got := cache.Generation(); got != 1+writers {
		t.Fatalf("Generation() = %d, want %d", got, 1+writers)
	}
	for i := 0; i < writers; i++ {
		key := fmt.Sprintf("key-%d", i)
		want := fmt.Sprintf("body-%d", i)
		body, ok := cache.FetchIfPresent(key)
		if !ok || string(body) != want {
			t.Fatalf("FetchIfPresent(%s) = %q/%v, want %q", key, body, ok, want)
		}
	}
}
