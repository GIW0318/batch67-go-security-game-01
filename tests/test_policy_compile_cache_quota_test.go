package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-policy-compile-cache-quota"
)

func testCacheConfig() impl.CacheConfig {
	return impl.CacheConfig{
		MaxShards:       8,
		EntriesPerShard: 16,
		MaxEntries:      64,
	}
}

func newCompileCache(t *testing.T, cfg impl.CacheConfig) *impl.PolicyCompileCache {
	t.Helper()
	return impl.NewPolicyCompileCache(cfg)
}

func compileRule(t *testing.T, cache *impl.PolicyCompileCache, ruleID, bundleID string, revision uint64) impl.CompiledEntry {
	t.Helper()
	entry, err := cache.Compile(ruleID, bundleID, revision)
	if err != nil {
		t.Fatalf("Compile(%s, %s, %d): %v", ruleID, bundleID, revision, err)
	}
	return entry
}

func TestNewCompileCacheStartsEmpty(t *testing.T) {
	cfg := testCacheConfig()
	cache := newCompileCache(t, cfg)
	if got := cache.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := cache.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0", got)
	}
	if got := cache.EntryCount(); got != 0 {
		t.Fatalf("EntryCount() = %d, want 0", got)
	}
	if got := cache.RuleCount(); got != 0 {
		t.Fatalf("RuleCount() = %d, want 0", got)
	}
	if got := cache.ShardCount(); got != 0 {
		t.Fatalf("ShardCount() = %d, want 0", got)
	}
	if got := cache.PendingTickets(); got != 0 {
		t.Fatalf("PendingTickets() = %d, want 0", got)
	}
	if got := cache.StaleEntries(); got != 0 {
		t.Fatalf("StaleEntries() = %d, want 0", got)
	}
	if _, ok := cache.Entry("rule-1"); ok {
		t.Fatal("Entry(rule-1) reported an entry that was never compiled")
	}
	if got := cache.Entries(); len(got) != 0 {
		t.Fatalf("Entries() = %+v, want none", got)
	}
	if got := cache.EntriesInShard(0); len(got) != 0 {
		t.Fatalf("EntriesInShard(0) = %+v, want none", got)
	}
	if got := cache.Shards(); len(got) != 0 {
		t.Fatalf("Shards() = %+v, want none", got)
	}
	if _, ok := cache.Rule("rule-1"); ok {
		t.Fatal("Rule(rule-1) reported a rule that was never compiled")
	}
	if got := cache.Rules(); len(got) != 0 {
		t.Fatalf("Rules() = %+v, want none", got)
	}
	if _, ok := cache.Ticket("ticket-1"); ok {
		t.Fatal("Ticket(ticket-1) reported a ticket that was never opened")
	}
	stats := cache.Stats()
	if stats.Rules != 0 || stats.Entries != 0 || stats.Compiles != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty cache at generation 1", stats)
	}
	compileRule(t, cache, "rule-1", "bundle-1", 1)
}

func TestConfigureCacheBoundsAdvancesGeneration(t *testing.T) {
	cfg := testCacheConfig()
	cache := newCompileCache(t, cfg)
	wider := cfg
	wider.MaxShards = 16
	wider.EntriesPerShard = 32
	wider.MaxEntries = 128
	if err := cache.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := cache.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := cache.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want the unchanged 0", got)
	}
	stats := cache.Stats()
	if stats.Generation != 2 || stats.Entries != 0 {
		t.Fatalf("Stats() = %+v, want generation 2 without entries", stats)
	}
	compileRule(t, cache, "rule-1", "bundle-1", 1)
}

func TestConfigureRejectsInvalidCacheBounds(t *testing.T) {
	cfg := testCacheConfig()
	cache := newCompileCache(t, cfg)
	cases := []struct {
		name string
		cfg  impl.CacheConfig
	}{
		{"zero shards", impl.CacheConfig{MaxShards: 0, EntriesPerShard: 2, MaxEntries: 2}},
		{"negative per shard", impl.CacheConfig{MaxShards: 2, EntriesPerShard: -1, MaxEntries: 2}},
		{"zero entries", impl.CacheConfig{MaxShards: 2, EntriesPerShard: 2, MaxEntries: 0}},
		{"negative shards", impl.CacheConfig{MaxShards: -3, EntriesPerShard: 2, MaxEntries: 2}},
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
	wider := cfg
	wider.MaxEntries = 96
	if err := cache.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestCompileStoresEntryInShard(t *testing.T) {
	cfg := testCacheConfig()
	cfg.MaxShards = 4
	cfg.EntriesPerShard = 4
	cfg.MaxEntries = 16
	cache := newCompileCache(t, cfg)
	entry := compileRule(t, cache, "rule-1", "bundle-1", 1)
	if entry.RuleID != "rule-1" || entry.BundleID != "bundle-1" || entry.Revision != 1 || entry.Hits != 0 || entry.Generation != 2 {
		t.Fatalf("Compile = %+v, want rule-1 at revision 1 and generation 2", entry)
	}
	if entry.Shard < 0 || entry.Shard >= cfg.MaxShards {
		t.Fatalf("Compile shard = %d, want a value below %d", entry.Shard, cfg.MaxShards)
	}
	if got := cache.EntryCount(); got != 1 {
		t.Fatalf("EntryCount() = %d, want 1", got)
	}
	if got := cache.RuleCount(); got != 1 {
		t.Fatalf("RuleCount() = %d, want 1", got)
	}
	if got := cache.ShardCount(); got != 1 {
		t.Fatalf("ShardCount() = %d, want 1", got)
	}
	stored, ok := cache.Entry("rule-1")
	if !ok || stored.Shard != entry.Shard || stored.Revision != 1 {
		t.Fatalf("Entry(rule-1) = %+v/%v, want the compiled entry", stored, ok)
	}
	rule, ok := cache.Rule("rule-1")
	if !ok || rule.Source != "bundle-1" || rule.Revision != 1 || rule.Generation != 2 {
		t.Fatalf("Rule(rule-1) = %+v/%v, want bundle-1 at revision 1", rule, ok)
	}
	if got := cache.EntriesInShard(entry.Shard); len(got) != 1 || got[0].RuleID != "rule-1" {
		t.Fatalf("EntriesInShard(%d) = %+v, want rule-1", entry.Shard, got)
	}
	shards := cache.Shards()
	if len(shards) != 1 || shards[0].Shard != entry.Shard || shards[0].Entries != 1 || shards[0].Capacity != cfg.EntriesPerShard || shards[0].Hits != 0 {
		t.Fatalf("Shards() = %+v, want the one occupied shard", shards)
	}
	stats := cache.Stats()
	if stats.Rules != 1 || stats.Entries != 1 || stats.Shards != 1 || stats.Compiles != 1 {
		t.Fatalf("Stats() = %+v, want one compiled rule", stats)
	}
}

func TestLookupReturnsCompiledEntryAndCountsHits(t *testing.T) {
	cache := newCompileCache(t, testCacheConfig())
	compileRule(t, cache, "rule-1", "bundle-1", 1)
	first, err := cache.Lookup("rule-1")
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if first.RuleID != "rule-1" || first.Hits != 1 || first.Revision != 1 {
		t.Fatalf("Lookup = %+v, want rule-1 with one hit", first)
	}
	second, err := cache.Lookup("rule-1")
	if err != nil {
		t.Fatalf("second Lookup: %v", err)
	}
	if second.Hits != 2 {
		t.Fatalf("second Lookup = %+v, want two hits", second)
	}
	observed, err := cache.LookupAt("rule-1", cache.Generation())
	if err != nil {
		t.Fatalf("LookupAt: %v", err)
	}
	if observed.Hits != 3 {
		t.Fatalf("LookupAt = %+v, want three hits", observed)
	}
	if _, err := cache.Lookup("rule-x"); !errors.Is(err, impl.ErrEntryMissing) {
		t.Fatalf("Lookup(rule-x) = %v, want ErrEntryMissing", err)
	}
	stats := cache.Stats()
	if stats.Hits != 3 || stats.Misses != 1 || stats.Compiles != 1 {
		t.Fatalf("Stats() = %+v, want three hits and one miss", stats)
	}
}

func TestTwoPhaseCompileCommitAndAbort(t *testing.T) {
	cache := newCompileCache(t, testCacheConfig())
	ticket, err := cache.BeginCompile("rule-1", "bundle-1", 1)
	if err != nil {
		t.Fatalf("BeginCompile: %v", err)
	}
	if ticket.RuleID != "rule-1" || ticket.BundleID != "bundle-1" || ticket.Revision != 1 || ticket.Generation != 1 {
		t.Fatalf("BeginCompile = %+v, want rule-1 at generation 1", ticket)
	}
	if got := cache.PendingTickets(); got != 1 {
		t.Fatalf("PendingTickets() = %d, want 1", got)
	}
	if got := cache.EntryCount(); got != 0 {
		t.Fatalf("EntryCount() after BeginCompile = %d, want 0", got)
	}
	if stored, ok := cache.Ticket(ticket.TicketID); !ok || stored.RuleID != "rule-1" {
		t.Fatalf("Ticket(%s) = %+v/%v, want the open ticket", ticket.TicketID, stored, ok)
	}
	entry, err := cache.CommitCompile(ticket.TicketID)
	if err != nil {
		t.Fatalf("CommitCompile: %v", err)
	}
	if entry.RuleID != "rule-1" || entry.Revision != 1 || entry.Generation != 2 {
		t.Fatalf("CommitCompile = %+v, want rule-1 at revision 1", entry)
	}
	if got := cache.PendingTickets(); got != 0 {
		t.Fatalf("PendingTickets() after commit = %d, want 0", got)
	}
	if _, ok := cache.Ticket(ticket.TicketID); ok {
		t.Fatal("Ticket reported a ticket that was already committed")
	}
	second, err := cache.BeginCompile("rule-2", "bundle-1", 1)
	if err != nil {
		t.Fatalf("BeginCompile(rule-2): %v", err)
	}
	if err := cache.AbortCompile(second.TicketID); err != nil {
		t.Fatalf("AbortCompile: %v", err)
	}
	if got := cache.EntryCount(); got != 1 {
		t.Fatalf("EntryCount() after abort = %d, want the one committed entry", got)
	}
	if _, ok := cache.Ticket(second.TicketID); ok {
		t.Fatal("Ticket reported an aborted ticket")
	}
	if _, err := cache.CommitCompile("ticket-unknown"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitCompile(unknown) = %v, want ErrTicketUnknown", err)
	}
	if err := cache.AbortCompile("ticket-unknown"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("AbortCompile(unknown) = %v, want ErrTicketUnknown", err)
	}
	stats := cache.Stats()
	if stats.Compiles != 1 || stats.Rejected != 2 || stats.Entries != 1 {
		t.Fatalf("Stats() = %+v, want one compile and two rejections", stats)
	}
}

func TestCompileBundleFillsEntriesAndShards(t *testing.T) {
	cache := newCompileCache(t, testCacheConfig())
	report, err := cache.CompileBundle("bundle-1", []impl.RuleSource{
		{RuleID: "rule-1", Revision: 1},
		{RuleID: "rule-2", Revision: 1},
		{RuleID: "rule-3", Revision: 1},
		{RuleID: "rule-4", Revision: 1},
	})
	if err != nil {
		t.Fatalf("CompileBundle: %v", err)
	}
	if report.BundleID != "bundle-1" || report.Compiled != 4 || report.Shards < 1 || report.Shards > 4 {
		t.Fatalf("CompileBundle = %+v, want four entries over one to four shards", report)
	}
	if report.Revision != 4 || report.Generation != 2 {
		t.Fatalf("CompileBundle = %+v, want revision 4 at generation 2", report)
	}
	if got := cache.EntryCount(); got != 4 {
		t.Fatalf("EntryCount() = %d, want 4", got)
	}
	if got := cache.RuleCount(); got != 4 {
		t.Fatalf("RuleCount() = %d, want 4", got)
	}
	rules := cache.Rules()
	if len(rules) != 4 || rules[0].RuleID != "rule-1" || rules[3].RuleID != "rule-4" {
		t.Fatalf("Rules() = %+v, want the four rules in order", rules)
	}
	for _, rule := range rules {
		if rule.Source != "bundle-1" || rule.Revision != 1 || rule.Generation != 2 {
			t.Fatalf("Rule(%s) = %+v, want bundle-1 at revision 1", rule.RuleID, rule)
		}
	}
	stats := cache.Stats()
	if stats.Compiles != 4 || stats.Edits != 0 || stats.Entries != 4 {
		t.Fatalf("Stats() = %+v, want four compiles and four entries", stats)
	}
}

func TestCompileRejectsInvalidDuplicateAndStale(t *testing.T) {
	cache := newCompileCache(t, testCacheConfig())
	if _, err := cache.Compile("", "bundle-1", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Compile with an empty rule = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.Compile("rule-1", "", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Compile with an empty bundle = %v, want ErrInvalidArgument", err)
	}
	compileRule(t, cache, "rule-1", "bundle-1", 1)
	if _, err := cache.Compile("rule-1", "bundle-1", 1); !errors.Is(err, impl.ErrEntryExists) {
		t.Fatalf("duplicate Compile = %v, want ErrEntryExists", err)
	}
	if _, err := cache.Compile("rule-1", "bundle-1", 2); !errors.Is(err, impl.ErrRevisionMismatch) {
		t.Fatalf("Compile with a different revision = %v, want ErrRevisionMismatch", err)
	}
	if got := cache.EntryCount(); got != 1 {
		t.Fatalf("EntryCount() = %d, want 1", got)
	}
	stats := cache.Stats()
	if stats.Rejected != 4 || stats.Compiles != 1 || stats.Entries != 1 {
		t.Fatalf("Stats() = %+v, want four rejections and one compile", stats)
	}
}

func TestLookupAndShardViewRejectUnknown(t *testing.T) {
	cache := newCompileCache(t, testCacheConfig())
	if _, err := cache.Lookup(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Lookup with an empty rule = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.Lookup("rule-x"); !errors.Is(err, impl.ErrEntryMissing) {
		t.Fatalf("Lookup(rule-x) = %v, want ErrEntryMissing", err)
	}
	if _, err := cache.ShardView(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ShardView with an empty rule = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.ShardView("rule-x"); !errors.Is(err, impl.ErrEntryMissing) {
		t.Fatalf("ShardView(rule-x) = %v, want ErrEntryMissing", err)
	}
	stats := cache.Stats()
	if stats.Rejected != 2 || stats.Misses != 2 || stats.Entries != 0 {
		t.Fatalf("Stats() = %+v, want two rejections and two misses", stats)
	}
}

func TestEditRuleRejectsUnknownAndBackward(t *testing.T) {
	cache := newCompileCache(t, testCacheConfig())
	if _, err := cache.EditRule("rule-x", "source-2", 2); !errors.Is(err, impl.ErrRuleUnknown) {
		t.Fatalf("EditRule(rule-x) = %v, want ErrRuleUnknown", err)
	}
	compileRule(t, cache, "rule-1", "bundle-1", 2)
	if _, err := cache.EditRule("rule-1", "source-3", 2); !errors.Is(err, impl.ErrStaleRevision) {
		t.Fatalf("EditRule to the same revision = %v, want ErrStaleRevision", err)
	}
	if _, err := cache.EditRule("rule-1", "", 3); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("EditRule with an empty source = %v, want ErrInvalidArgument", err)
	}
	rule, ok := cache.Rule("rule-1")
	if !ok || rule.Revision != 2 || rule.Source != "bundle-1" {
		t.Fatalf("Rule(rule-1) = %+v/%v, want the untouched revision 2", rule, ok)
	}
	stats := cache.Stats()
	if stats.Rejected != 3 || stats.Edits != 0 || stats.Entries != 1 {
		t.Fatalf("Stats() = %+v, want three rejections and no edits", stats)
	}
}

func TestEntryCapRejectsExtraCompiles(t *testing.T) {
	cfg := testCacheConfig()
	cfg.MaxShards = 16
	cfg.EntriesPerShard = 16
	cfg.MaxEntries = 8
	cache := newCompileCache(t, cfg)
	for i := 0; i < 8; i++ {
		compileRule(t, cache, fmt.Sprintf("rule-%02d", i), fmt.Sprintf("bundle-%02d", i), 1)
	}
	if _, err := cache.Compile("rule-08", "bundle-08", 1); !errors.Is(err, impl.ErrEntryLimit) {
		t.Fatalf("Compile beyond the entry cap = %v, want ErrEntryLimit", err)
	}
	if got := cache.EntryCount(); got != 8 {
		t.Fatalf("EntryCount() = %d, want 8", got)
	}
	stats := cache.Stats()
	if stats.Compiles != 8 || stats.Rejected != 1 || stats.Entries != 8 {
		t.Fatalf("Stats() = %+v, want eight compiles and one rejection", stats)
	}
}

func TestShardCapacityEnforced(t *testing.T) {
	cfg := testCacheConfig()
	cfg.MaxShards = 4
	cfg.EntriesPerShard = 2
	cfg.MaxEntries = 16
	cache := newCompileCache(t, cfg)
	for _, ruleID := range []string{"rule-1", "rule-2"} {
		if _, err := cache.CompileInto(ruleID, "bundle-1", 1, 0); err != nil {
			t.Fatalf("CompileInto(%s): %v", ruleID, err)
		}
	}
	if _, err := cache.CompileInto("rule-3", "bundle-1", 1, 0); !errors.Is(err, impl.ErrShardLimit) {
		t.Fatalf("CompileInto beyond the shard cap = %v, want ErrShardLimit", err)
	}
	if _, err := cache.CompileInto("rule-3", "bundle-1", 1, 1); err != nil {
		t.Fatalf("CompileInto(rule-3, shard 1): %v", err)
	}
	if _, err := cache.CompileInto("rule-4", "bundle-1", 1, 9); !errors.Is(err, impl.ErrShardUnknown) {
		t.Fatalf("CompileInto with an out-of-range shard = %v, want ErrShardUnknown", err)
	}
	if got := cache.EntryCount(); got != 3 {
		t.Fatalf("EntryCount() = %d, want 3", got)
	}
	stored, ok := cache.Entry("rule-3")
	if !ok || stored.Shard != 1 {
		t.Fatalf("Entry(rule-3) = %+v/%v, want it in shard 1", stored, ok)
	}
	if got := cache.Shards(); len(got) != 2 || got[0].Shard != 0 || got[1].Shard != 1 {
		t.Fatalf("Shards() = %+v, want the two occupied shards", got)
	}
	stats := cache.Stats()
	if stats.Rejected != 2 || stats.Compiles != 3 || stats.Entries != 3 {
		t.Fatalf("Stats() = %+v, want three compiles and two rejections", stats)
	}
}

func TestSnapshotRoundTripKeepsEntries(t *testing.T) {
	cfg := testCacheConfig()
	cfg.MaxShards = 8
	cfg.EntriesPerShard = 16
	cfg.MaxEntries = 64
	cache := newCompileCache(t, cfg)
	compileRule(t, cache, "rule-1", "bundle-1", 1)
	compileRule(t, cache, "rule-2", "bundle-1", 1)
	compileRule(t, cache, "rule-3", "bundle-2", 1)
	if _, err := cache.Lookup("rule-1"); err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	data, err := cache.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewPolicyCompileCache(impl.CacheConfig{
		MaxShards:       4,
		EntriesPerShard: 4,
		MaxEntries:      4,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 4 {
		t.Fatalf("Generation() after restore = %d, want 4", got)
	}
	if got := fresh.Revision(); got != 3 {
		t.Fatalf("Revision() after restore = %d, want 3", got)
	}
	if got := fresh.EntryCount(); got != 3 {
		t.Fatalf("EntryCount() after restore = %d, want 3", got)
	}
	if got := fresh.RuleCount(); got != 3 {
		t.Fatalf("RuleCount() after restore = %d, want 3", got)
	}
	first, ok := fresh.Entry("rule-1")
	if !ok || first.BundleID != "bundle-1" || first.Revision != 1 || first.Hits != 1 {
		t.Fatalf("Entry(rule-1) after restore = %+v/%v, want the compiled entry with one hit", first, ok)
	}
	second, ok := fresh.Entry("rule-3")
	if !ok || second.BundleID != "bundle-2" || second.Revision != 1 {
		t.Fatalf("Entry(rule-3) after restore = %+v/%v, want the second bundle entry", second, ok)
	}
	if got := fresh.EntriesInShard(first.Shard); len(got) < 1 {
		t.Fatalf("EntriesInShard(%d) after restore = %+v, want rule-1 indexed", first.Shard, got)
	}
	hit, err := fresh.Lookup("rule-1")
	if err != nil {
		t.Fatalf("Lookup after restore: %v", err)
	}
	if hit.Hits != 2 || hit.Revision != 1 {
		t.Fatalf("Lookup after restore = %+v, want a second hit", hit)
	}
	next := compileRule(t, fresh, "rule-4", "bundle-3", 1)
	if next.Revision != 1 || next.Generation != 5 {
		t.Fatalf("Compile after restore = %+v, want revision 1 at generation 5", next)
	}
	if got := fresh.EntryCount(); got != 4 {
		t.Fatalf("EntryCount() after the new compile = %d, want 4", got)
	}
	stats := fresh.Stats()
	if stats.Compiles != 4 || stats.Entries != 4 || stats.Rules != 4 || stats.Hits != 2 {
		t.Fatalf("Stats() after restore = %+v, want four compiles and two hits", stats)
	}
}

func TestRestoreRejectsUnreadableCachePayload(t *testing.T) {
	cache := newCompileCache(t, testCacheConfig())
	compileRule(t, cache, "rule-1", "bundle-1", 1)
	good, err := cache.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-policy-compile-snapshot"),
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
		if got := cache.RuleCount(); got != 1 {
			t.Fatalf("RuleCount() after rejected payload %d = %d, want 1", i, got)
		}
		stored, ok := cache.Entry("rule-1")
		if !ok || stored.BundleID != "bundle-1" || stored.Revision != 1 {
			t.Fatalf("Entry(rule-1) after rejected payload %d = %+v/%v, want the live entry", i, stored, ok)
		}
		if got := cache.Revision(); got != 1 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 1", i, got)
		}
		if got := cache.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
	}
	compileRule(t, cache, "rule-2", "bundle-2", 1)
	if got := cache.EntryCount(); got != 2 {
		t.Fatalf("EntryCount() after the rejected payloads = %d, want 2", got)
	}
	stats := cache.Stats()
	if stats.Compiles != 2 || stats.Rejected != 0 || stats.Entries != 2 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live cache untouched", stats)
	}
}

func TestParallelCompilesUseDistinctRules(t *testing.T) {
	cfg := testCacheConfig()
	cfg.MaxShards = 4
	cfg.EntriesPerShard = 8
	cfg.MaxEntries = 16
	cache := newCompileCache(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			ruleID := fmt.Sprintf("rule-%d", index)
			bundleID := fmt.Sprintf("bundle-%d", index)
			if _, err := cache.Compile(ruleID, bundleID, 1); err != nil {
				failures <- fmt.Errorf("Compile(%s): %w", ruleID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel compile: %v", err)
	}
	for i := 0; i < 6; i++ {
		ruleID := fmt.Sprintf("rule-%d", i)
		stored, ok := cache.Entry(ruleID)
		if !ok || stored.BundleID != fmt.Sprintf("bundle-%d", i) || stored.Revision != 1 {
			t.Fatalf("Entry(%s) = %+v/%v, want its own bundle", ruleID, stored, ok)
		}
	}
	if got := cache.EntryCount(); got != 6 {
		t.Fatalf("EntryCount() = %d, want 6", got)
	}
	if got := cache.RuleCount(); got != 6 {
		t.Fatalf("RuleCount() = %d, want 6", got)
	}
	if got := cache.Revision(); got != 6 {
		t.Fatalf("Revision() = %d, want 6", got)
	}
	stats := cache.Stats()
	if stats.Compiles != 6 || stats.Rejected != 0 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want six independent compiles", stats)
	}
}
