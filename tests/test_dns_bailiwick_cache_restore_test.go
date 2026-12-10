package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-dns-bailiwick-cache-restore"
)

func testResolverConfig() impl.ResolverConfig {
	return impl.ResolverConfig{
		MaxRecords:  8,
		MaxDepth:    8,
		ZoneCap:     4,
		EvictBudget: 4,
	}
}

func newTestResolver(t *testing.T, cfg impl.ResolverConfig) *impl.Resolver {
	t.Helper()
	return impl.NewResolver(cfg)
}

func learnZone(t *testing.T, resolver *impl.Resolver, zone, nameServer string) impl.Delegation {
	t.Helper()
	delegation, err := resolver.LearnDelegation(zone, nameServer)
	if err != nil {
		t.Fatalf("LearnDelegation(%s, %s): %v", zone, nameServer, err)
	}
	return delegation
}

func cacheRecord(t *testing.T, resolver *impl.Resolver, zone, name, recordType, value string) impl.Record {
	t.Helper()
	record, err := resolver.Cache(zone, name, recordType, value)
	if err != nil {
		t.Fatalf("Cache(%s, %s, %s): %v", zone, name, recordType, err)
	}
	return record
}

func resolveRecord(t *testing.T, resolver *impl.Resolver, zone, name, recordType string) (impl.Record, bool) {
	t.Helper()
	record, hit := resolver.Resolve(zone, name, recordType)
	return record, hit
}

func TestNewResolverStartsEmpty(t *testing.T) {
	cfg := testResolverConfig()
	resolver := newTestResolver(t, cfg)
	if got := resolver.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := resolver.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh resolver", got)
	}
	if got := resolver.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh resolver", got)
	}
	if got := resolver.RecordCount(); got != 0 {
		t.Fatalf("RecordCount() = %d, want no records", got)
	}
	if got := resolver.ZoneCount(); got != 0 {
		t.Fatalf("ZoneCount() = %d, want no zones", got)
	}
	if got := resolver.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want 0", got)
	}
	if _, ok := resolver.Delegation("example"); ok {
		t.Fatal("Delegation reported a zone that was never learned")
	}
	if got := resolver.Delegations(); len(got) != 0 {
		t.Fatalf("Delegations() = %+v, want none", got)
	}
	if got := resolver.DelegationEpoch("example"); got != 0 {
		t.Fatalf("DelegationEpoch(example) = %d, want 0", got)
	}
	if _, ok := resolver.Record("example", "www.example", "A"); ok {
		t.Fatal("Record reported a record that was never cached")
	}
	if got := resolver.Records(); len(got) != 0 {
		t.Fatalf("Records() = %+v, want none", got)
	}
	if got := resolver.RecordsByZone("example"); len(got) != 0 {
		t.Fatalf("RecordsByZone(example) = %+v, want none", got)
	}
	if _, hit := resolveRecord(t, resolver, "example", "www.example", "A"); hit {
		t.Fatal("Resolve hit a zone that was never learned")
	}
	stats := resolver.Stats()
	if stats.Records != 0 || stats.Zones != 0 || stats.Hits != 0 || stats.Misses != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want a fresh resolver", stats)
	}
	audit, err := resolver.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Records != 0 || audit.Zones != 0 || audit.Stale != 0 || audit.Mismatched != 0 {
		t.Fatalf("Audit() = %+v, want an empty resolver", audit)
	}
	delegation := learnZone(t, resolver, "example", "ns-1")
	if delegation.Zone != "example" || delegation.NameServer != "ns-1" || delegation.Epoch != 1 || delegation.Revision != 1 {
		t.Fatalf("LearnDelegation = %+v, want epoch 1 at revision 1", delegation)
	}
	if got := resolver.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
	record := cacheRecord(t, resolver, "example", "www.example", "A", "192.0.2.44")
	if record.Zone != "example" || record.Name != "www.example" || record.Type != "A" || record.Value != "192.0.2.44" {
		t.Fatalf("Cache = %+v, want the stored record", record)
	}
	if record.Epoch != 1 || record.Revision != 2 {
		t.Fatalf("Cache = %+v, want epoch 1 at revision 2", record)
	}
	stored, hit := resolveRecord(t, resolver, "example", "www.example", "A")
	if !hit || stored.Value != "192.0.2.44" {
		t.Fatalf("Resolve = %+v/%v, want the cached record", stored, hit)
	}
	stats = resolver.Stats()
	if stats.Records != 1 || stats.Zones != 1 || stats.Cached != 1 || stats.Hits != 1 {
		t.Fatalf("Stats() = %+v, want one cached record and one hit", stats)
	}
}

func TestConfigureAppliesBounds(t *testing.T) {
	cfg := testResolverConfig()
	resolver := newTestResolver(t, cfg)
	wider := cfg
	wider.MaxRecords = 12
	wider.ZoneCap = 6
	wider.EvictBudget = 8
	if err := resolver.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := resolver.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := resolver.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := resolver.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted configuration", got)
	}
	learnZone(t, resolver, "example", "ns-1")
	learnZone(t, resolver, "other.test", "ns-2")
	cacheRecord(t, resolver, "example", "www.example", "A", "192.0.2.44")
	cacheRecord(t, resolver, "other.test", "www.other.test", "A", "198.51.100.7")
	tight := wider
	tight.MaxRecords = 1
	if err := resolver.Configure(tight); !errors.Is(err, impl.ErrRecordLimit) {
		t.Fatalf("Configure below the record count = %v, want ErrRecordLimit", err)
	}
	tight = wider
	tight.ZoneCap = 1
	if err := resolver.Configure(tight); !errors.Is(err, impl.ErrZoneLimit) {
		t.Fatalf("Configure below the zone count = %v, want ErrZoneLimit", err)
	}
	tight = wider
	tight.MaxDepth = 1
	if err := resolver.Configure(tight); !errors.Is(err, impl.ErrDepthLimit) {
		t.Fatalf("Configure below the cached name depth = %v, want ErrDepthLimit", err)
	}
	if got := resolver.Config(); got != wider {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, wider)
	}
	if got := resolver.Generation(); got != 4 {
		t.Fatalf("Generation() after rejected configurations = %d, want 4", got)
	}
	if got := resolver.Revision(); got != 5 {
		t.Fatalf("Revision() after rejected configurations = %d, want 5", got)
	}
	accepted := wider
	accepted.MaxRecords = 16
	if err := resolver.Configure(accepted); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := resolver.Generation(); got != 5 {
		t.Fatalf("Generation() = %d, want 5 after two accepted configurations", got)
	}
	if got := resolver.Revision(); got != 6 {
		t.Fatalf("Revision() = %d, want 6 after two accepted configurations", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testResolverConfig()
	resolver := newTestResolver(t, cfg)
	cases := []struct {
		name string
		cfg  impl.ResolverConfig
	}{
		{"zero records", impl.ResolverConfig{MaxRecords: 0, MaxDepth: 8, ZoneCap: 4, EvictBudget: 4}},
		{"negative records", impl.ResolverConfig{MaxRecords: -2, MaxDepth: 8, ZoneCap: 4, EvictBudget: 4}},
		{"zero depth", impl.ResolverConfig{MaxRecords: 8, MaxDepth: 0, ZoneCap: 4, EvictBudget: 4}},
		{"negative depth", impl.ResolverConfig{MaxRecords: 8, MaxDepth: -1, ZoneCap: 4, EvictBudget: 4}},
		{"zero zones", impl.ResolverConfig{MaxRecords: 8, MaxDepth: 8, ZoneCap: 0, EvictBudget: 4}},
		{"negative zones", impl.ResolverConfig{MaxRecords: 8, MaxDepth: 8, ZoneCap: -3, EvictBudget: 4}},
		{"zero budget", impl.ResolverConfig{MaxRecords: 8, MaxDepth: 8, ZoneCap: 4, EvictBudget: 0}},
		{"negative budget", impl.ResolverConfig{MaxRecords: 8, MaxDepth: 8, ZoneCap: 4, EvictBudget: -2}},
	}
	for _, testCase := range cases {
		if err := resolver.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := resolver.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := resolver.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if got := resolver.Revision(); got != 0 {
		t.Fatalf("Revision() after rejected configurations = %d, want 0", got)
	}
	wider := cfg
	wider.MaxRecords = 10
	if err := resolver.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := resolver.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestLearnDelegationLifecycle(t *testing.T) {
	resolver := newTestResolver(t, testResolverConfig())
	first := learnZone(t, resolver, "example", "ns-1")
	if first.Epoch != 1 || first.Revision != 1 {
		t.Fatalf("LearnDelegation = %+v, want epoch 1 at revision 1", first)
	}
	refreshed := learnZone(t, resolver, "example", "ns-2")
	if refreshed.Epoch != 2 || refreshed.NameServer != "ns-2" || refreshed.Revision != 2 {
		t.Fatalf("refreshed LearnDelegation = %+v, want epoch 2 with ns-2 at revision 2", refreshed)
	}
	second := learnZone(t, resolver, "other.test", "ns-3")
	if second.Epoch != 1 || second.Revision != 3 {
		t.Fatalf("LearnDelegation(other.test) = %+v, want epoch 1 at revision 3", second)
	}
	if got := resolver.ZoneCount(); got != 2 {
		t.Fatalf("ZoneCount() = %d, want 2", got)
	}
	delegations := resolver.Delegations()
	if len(delegations) != 2 || delegations[0].Zone != "example" || delegations[1].Zone != "other.test" {
		t.Fatalf("Delegations() = %+v, want example and other.test in ascending order", delegations)
	}
	if got := resolver.DelegationEpoch("example"); got != 2 {
		t.Fatalf("DelegationEpoch(example) = %d, want 2", got)
	}
	if got := resolver.DelegationEpoch("missing"); got != 0 {
		t.Fatalf("DelegationEpoch(missing) = %d, want 0", got)
	}
	evicted, err := resolver.RemoveDelegation("other.test")
	if err != nil {
		t.Fatalf("RemoveDelegation(other.test): %v", err)
	}
	if evicted != 0 {
		t.Fatalf("RemoveDelegation(other.test) evicted %d records, want 0", evicted)
	}
	if got := resolver.ZoneCount(); got != 1 {
		t.Fatalf("ZoneCount() = %d, want 1", got)
	}
	if _, err := resolver.RemoveDelegation("missing"); !errors.Is(err, impl.ErrZoneUnknown) {
		t.Fatalf("RemoveDelegation(missing) = %v, want ErrZoneUnknown", err)
	}
	evicted, err = resolver.RemoveDelegation("example")
	if err != nil {
		t.Fatalf("RemoveDelegation(example): %v", err)
	}
	if evicted != 0 {
		t.Fatalf("RemoveDelegation(example) evicted %d records, want 0", evicted)
	}
	if got := resolver.Delegations(); len(got) != 0 {
		t.Fatalf("Delegations() = %+v, want none", got)
	}
	if got := resolver.Revision(); got != 5 {
		t.Fatalf("Revision() = %d, want 5", got)
	}
	if got := resolver.Generation(); got != 6 {
		t.Fatalf("Generation() = %d, want 6", got)
	}
	if got := resolver.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
}

func TestCacheAndResolveWithinBailiwick(t *testing.T) {
	resolver := newTestResolver(t, testResolverConfig())
	learnZone(t, resolver, "example", "ns-1")
	first := cacheRecord(t, resolver, "example", "www.example", "A", "192.0.2.44")
	if first.Epoch != 1 || first.Revision != 2 {
		t.Fatalf("Cache = %+v, want epoch 1 at revision 2", first)
	}
	cacheRecord(t, resolver, "example", "www.example", "AAAA", "2001:db8::1")
	cacheRecord(t, resolver, "example", "sub.api.example", "A", "192.0.2.45")
	updated := cacheRecord(t, resolver, "example", "www.example", "A", "192.0.2.99")
	if updated.Value != "192.0.2.99" {
		t.Fatalf("Cache update = %+v, want the new value", updated)
	}
	if got := resolver.RecordCount(); got != 3 {
		t.Fatalf("RecordCount() = %d, want 3", got)
	}
	records := resolver.Records()
	if len(records) != 3 || records[0].Name != "sub.api.example" || records[1].Name != "www.example" || records[2].Type != "AAAA" {
		t.Fatalf("Records() = %+v, want ascending name and type order", records)
	}
	stored, ok := resolver.Record("example", "www.example", "A")
	if !ok || stored.Value != "192.0.2.99" || stored.Epoch != 1 {
		t.Fatalf("Record(www.example, A) = %+v/%v, want the updated record", stored, ok)
	}
	for _, query := range []struct{ name, recordType string }{
		{"www.example", "A"},
		{"www.example", "AAAA"},
		{"sub.api.example", "A"},
	} {
		record, hit := resolveRecord(t, resolver, "example", query.name, query.recordType)
		if !hit || record.Name != query.name || record.Type != query.recordType {
			t.Fatalf("Resolve(%s, %s) = %+v/%v, want a hit", query.name, query.recordType, record, hit)
		}
	}
	if _, hit := resolveRecord(t, resolver, "example", "www.example", "MX"); hit {
		t.Fatal("Resolve hit a type that was never cached")
	}
	if got := resolver.RecordsByZone("example"); len(got) != 3 {
		t.Fatalf("RecordsByZone(example) = %+v, want three records", got)
	}
	stats := resolver.Stats()
	if stats.Records != 3 || stats.Zones != 1 || stats.Cached != 4 || stats.Hits != 3 || stats.Misses != 1 {
		t.Fatalf("Stats() = %+v, want four writes, three hits and one miss", stats)
	}
	audit, err := resolver.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Records != 3 || audit.Zones != 1 || audit.Stale != 0 || audit.Mismatched != 0 {
		t.Fatalf("Audit() = %+v, want three current records", audit)
	}
	if audit.Bytes <= 0 {
		t.Fatalf("Audit() resident bytes = %d, want a positive size", audit.Bytes)
	}
	if got := resolver.Revision(); got != 5 {
		t.Fatalf("Revision() = %d, want 5", got)
	}
}

func TestPurgeZoneAndRemoveDelegation(t *testing.T) {
	resolver := newTestResolver(t, testResolverConfig())
	learnZone(t, resolver, "example", "ns-1")
	cacheRecord(t, resolver, "example", "a.example", "A", "192.0.2.1")
	cacheRecord(t, resolver, "example", "b.example", "A", "192.0.2.2")
	cacheRecord(t, resolver, "example", "c.example", "A", "192.0.2.3")
	purged, err := resolver.PurgeZone("example")
	if err != nil {
		t.Fatalf("PurgeZone: %v", err)
	}
	if purged != 3 {
		t.Fatalf("PurgeZone returned %d, want 3", purged)
	}
	if got := resolver.RecordCount(); got != 0 {
		t.Fatalf("RecordCount() after purge = %d, want 0", got)
	}
	if got := resolver.ZoneCount(); got != 1 {
		t.Fatalf("ZoneCount() after purge = %d, want the delegation kept", got)
	}
	if got := resolver.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after a purge", got)
	}
	cacheRecord(t, resolver, "example", "a.example", "A", "192.0.2.1")
	cacheRecord(t, resolver, "example", "b.example", "A", "192.0.2.2")
	evicted, err := resolver.RemoveDelegation("example")
	if err != nil {
		t.Fatalf("RemoveDelegation: %v", err)
	}
	if evicted != 2 {
		t.Fatalf("RemoveDelegation evicted %d records, want 2", evicted)
	}
	if got := resolver.RecordCount(); got != 0 {
		t.Fatalf("RecordCount() after removal = %d, want 0", got)
	}
	if got := resolver.ZoneCount(); got != 0 {
		t.Fatalf("ZoneCount() after removal = %d, want 0", got)
	}
	if _, hit := resolveRecord(t, resolver, "example", "a.example", "A"); hit {
		t.Fatal("Resolve hit a record whose delegation was removed")
	}
	if got := resolver.Revision(); got != 8 {
		t.Fatalf("Revision() = %d, want 8", got)
	}
	if got := resolver.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4", got)
	}
	if got := resolver.Stats().Evicted; got != 5 {
		t.Fatalf("Stats().Evicted = %d, want 5", got)
	}
	if _, err := resolver.PurgeZone("missing"); !errors.Is(err, impl.ErrZoneUnknown) {
		t.Fatalf("PurgeZone(missing) = %v, want ErrZoneUnknown", err)
	}
}

func TestCacheUpdatesAndSubdomains(t *testing.T) {
	resolver := newTestResolver(t, testResolverConfig())
	learnZone(t, resolver, "example", "ns-1")
	cacheRecord(t, resolver, "example", "example", "A", "192.0.2.10")
	updated := cacheRecord(t, resolver, "example", "example", "A", "192.0.2.11")
	if updated.Value != "192.0.2.11" || updated.Revision != 3 {
		t.Fatalf("Cache update = %+v, want the new value at revision 3", updated)
	}
	cacheRecord(t, resolver, "example", "a.b.c.example", "A", "192.0.2.12")
	cacheRecord(t, resolver, "example", "www.example", "A", "192.0.2.13")
	if got := resolver.RecordCount(); got != 3 {
		t.Fatalf("RecordCount() = %d, want 3", got)
	}
	deep, hit := resolveRecord(t, resolver, "example", "a.b.c.example", "A")
	if !hit || deep.Value != "192.0.2.12" {
		t.Fatalf("Resolve(a.b.c.example) = %+v/%v, want a hit", deep, hit)
	}
	apex, hit := resolveRecord(t, resolver, "example", "example", "A")
	if !hit || apex.Value != "192.0.2.11" {
		t.Fatalf("Resolve(example) = %+v/%v, want the updated apex record", apex, hit)
	}
	if got := resolver.Stats().Cached; got != 4 {
		t.Fatalf("Stats().Cached = %d, want 4", got)
	}
	if got := resolver.Revision(); got != 5 {
		t.Fatalf("Revision() = %d, want 5", got)
	}
}

func TestRejectMalformedNames(t *testing.T) {
	resolver := newTestResolver(t, testResolverConfig())
	learnCases := []struct {
		name       string
		zone       string
		nameServer string
		want       error
	}{
		{"empty zone", "", "ns-1", impl.ErrInvalidArgument},
		{"leading dot", ".example", "ns-1", impl.ErrInvalidArgument},
		{"trailing dot", "example.", "ns-1", impl.ErrInvalidArgument},
		{"double dot", "a..b", "ns-1", impl.ErrInvalidArgument},
		{"deep zone", "a.b.c.d.e.f.g.h.i", "ns-1", impl.ErrDepthLimit},
		{"empty name server", "example", "", impl.ErrInvalidArgument},
	}
	for _, testCase := range learnCases {
		if _, err := resolver.LearnDelegation(testCase.zone, testCase.nameServer); !errors.Is(err, testCase.want) {
			t.Fatalf("LearnDelegation(%s) = %v, want %v", testCase.name, err, testCase.want)
		}
	}
	learnZone(t, resolver, "example", "ns-1")
	cacheCases := []struct {
		name       string
		zone       string
		recordName string
		recordType string
		value      string
		want       error
	}{
		{"empty name", "example", "", "A", "192.0.2.1", impl.ErrInvalidArgument},
		{"empty type", "example", "www.example", "", "192.0.2.1", impl.ErrInvalidArgument},
		{"empty value", "example", "www.example", "A", "", impl.ErrInvalidArgument},
		{"deep name", "example", "a.b.c.d.e.f.g.h.i.example", "A", "192.0.2.1", impl.ErrDepthLimit},
	}
	for _, testCase := range cacheCases {
		if _, err := resolver.Cache(testCase.zone, testCase.recordName, testCase.recordType, testCase.value); !errors.Is(err, testCase.want) {
			t.Fatalf("Cache(%s) = %v, want %v", testCase.name, err, testCase.want)
		}
	}
	if got := resolver.RecordCount(); got != 0 {
		t.Fatalf("RecordCount() after rejected writes = %d, want 0", got)
	}
	if got := resolver.Revision(); got != 1 {
		t.Fatalf("Revision() after rejected writes = %d, want 1", got)
	}
	if got := resolver.Stats().Rejected; got != int64(len(learnCases)+len(cacheCases)) {
		t.Fatalf("Stats().Rejected = %d, want %d", got, len(learnCases)+len(cacheCases))
	}
}

func TestUnknownZonesAndResolveMisses(t *testing.T) {
	resolver := newTestResolver(t, testResolverConfig())
	if _, hit := resolveRecord(t, resolver, "example", "www.example", "A"); hit {
		t.Fatal("Resolve hit an untracked zone")
	}
	if _, err := resolver.RemoveDelegation("example"); !errors.Is(err, impl.ErrZoneUnknown) {
		t.Fatalf("RemoveDelegation(example) = %v, want ErrZoneUnknown", err)
	}
	if _, err := resolver.PurgeZone("example"); !errors.Is(err, impl.ErrZoneUnknown) {
		t.Fatalf("PurgeZone(example) = %v, want ErrZoneUnknown", err)
	}
	first := learnZone(t, resolver, "example", "ns-1")
	if first.Epoch != 1 {
		t.Fatalf("LearnDelegation = %+v, want epoch 1", first)
	}
	refreshed := learnZone(t, resolver, "example", "ns-2")
	if refreshed.Epoch != 2 {
		t.Fatalf("refreshed LearnDelegation = %+v, want epoch 2", refreshed)
	}
	record := cacheRecord(t, resolver, "example", "www.example", "A", "192.0.2.1")
	updated := cacheRecord(t, resolver, "example", "www.example", "A", "192.0.2.2")
	if record.Revision != updated.Revision-1 {
		t.Fatalf("Cache revisions = %d then %d, want consecutive revisions", record.Revision, updated.Revision)
	}
	if _, ok := resolver.Delegation("missing"); ok {
		t.Fatal("Delegation reported an untracked zone")
	}
	if got := resolver.DelegationEpoch("missing"); got != 0 {
		t.Fatalf("DelegationEpoch(missing) = %d, want 0", got)
	}
	if got := resolver.Stats().Rejected; got != 2 {
		t.Fatalf("Stats().Rejected = %d, want 2", got)
	}
	if got := resolver.Revision(); got != 4 {
		t.Fatalf("Revision() = %d, want 4", got)
	}
}

func TestRecordCapacityAndReuse(t *testing.T) {
	cfg := testResolverConfig()
	cfg.MaxRecords = 2
	resolver := newTestResolver(t, cfg)
	learnZone(t, resolver, "example", "ns-1")
	cacheRecord(t, resolver, "example", "a.example", "A", "192.0.2.1")
	cacheRecord(t, resolver, "example", "b.example", "A", "192.0.2.2")
	if _, err := resolver.Cache("example", "c.example", "A", "192.0.2.3"); !errors.Is(err, impl.ErrRecordLimit) {
		t.Fatalf("Cache at the record capacity = %v, want ErrRecordLimit", err)
	}
	updated := cacheRecord(t, resolver, "example", "a.example", "A", "192.0.2.9")
	if updated.Revision != 4 {
		t.Fatalf("Cache update at the capacity = %+v, want revision 4", updated)
	}
	if got := resolver.RecordCount(); got != 2 {
		t.Fatalf("RecordCount() = %d, want 2", got)
	}
	purged, err := resolver.PurgeZone("example")
	if err != nil {
		t.Fatalf("PurgeZone: %v", err)
	}
	if purged != 2 {
		t.Fatalf("PurgeZone returned %d, want 2", purged)
	}
	cacheRecord(t, resolver, "example", "c.example", "A", "192.0.2.3")
	if got := resolver.RecordCount(); got != 1 {
		t.Fatalf("RecordCount() after reuse = %d, want 1", got)
	}
	tighter := cfg
	tighter.MaxRecords = 0
	if err := resolver.Configure(tighter); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure with a zero record bound = %v, want ErrInvalidArgument", err)
	}
	if got := resolver.Stats().Rejected; got != 2 {
		t.Fatalf("Stats().Rejected = %d, want 2", got)
	}
}

func TestEvictStaleStaysWithinBudget(t *testing.T) {
	cfg := testResolverConfig()
	cfg.EvictBudget = 2
	cfg.MaxRecords = 16
	resolver := newTestResolver(t, cfg)
	learnZone(t, resolver, "example", "ns-1")
	for i := 1; i <= 4; i++ {
		cacheRecord(t, resolver, "example", fmt.Sprintf("host%d.example", i), "A", fmt.Sprintf("192.0.2.%d", i))
	}
	learnZone(t, resolver, "example", "ns-2")
	first, err := resolver.EvictStale()
	if err != nil {
		t.Fatalf("EvictStale: %v", err)
	}
	if first.Examined != 2 || first.Evicted != 2 || first.Kept != 0 || first.BudgetLeft != 0 {
		t.Fatalf("EvictStale = %+v, want two of four stale records dropped", first)
	}
	if first.Generation != 4 {
		t.Fatalf("EvictStale generation = %d, want 4", first.Generation)
	}
	if got := resolver.RecordCount(); got != 2 {
		t.Fatalf("RecordCount() = %d, want 2", got)
	}
	second, err := resolver.EvictStale()
	if err != nil {
		t.Fatalf("second EvictStale: %v", err)
	}
	if second.Examined != 2 || second.Evicted != 2 || second.BudgetLeft != 0 || second.Generation != 5 {
		t.Fatalf("second EvictStale = %+v, want the remaining two dropped at generation 5", second)
	}
	if got := resolver.RecordCount(); got != 0 {
		t.Fatalf("RecordCount() after the second pass = %d, want 0", got)
	}
	empty, err := resolver.EvictStale()
	if err != nil {
		t.Fatalf("empty EvictStale: %v", err)
	}
	if empty.Examined != 0 || empty.Evicted != 0 || empty.BudgetLeft != cfg.EvictBudget || empty.Generation != 5 {
		t.Fatalf("empty EvictStale = %+v, want no change at generation 5", empty)
	}
	if got := resolver.Revision(); got != 8 {
		t.Fatalf("Revision() = %d, want 8 after two changing passes", got)
	}
	stats := resolver.Stats()
	if stats.Evicted != 4 || stats.Stale != 4 {
		t.Fatalf("Stats() = %+v, want four stale records evicted", stats)
	}
}

func TestSnapshotRoundTripKeepsRecords(t *testing.T) {
	cfg := testResolverConfig()
	resolver := newTestResolver(t, cfg)
	learnZone(t, resolver, "example", "ns-1")
	cacheRecord(t, resolver, "example", "www.example", "A", "192.0.2.44")
	cacheRecord(t, resolver, "example", "www.example", "AAAA", "2001:db8::1")
	data, err := resolver.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewResolver(impl.ResolverConfig{MaxRecords: 1, MaxDepth: 1, ZoneCap: 1, EvictBudget: 1})
	learnZone(t, fresh, "example", "ns-1")
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 2 {
		t.Fatalf("Generation() after restore = %d, want 2", got)
	}
	if got := fresh.Revision(); got != 3 {
		t.Fatalf("Revision() after restore = %d, want 3", got)
	}
	if got := fresh.RecordCount(); got != 2 {
		t.Fatalf("RecordCount() after restore = %d, want 2", got)
	}
	if got := fresh.ZoneCount(); got != 1 {
		t.Fatalf("ZoneCount() after restore = %d, want 1", got)
	}
	record, hit := resolveRecord(t, fresh, "example", "www.example", "A")
	if !hit || record.Value != "192.0.2.44" || record.Epoch != 1 {
		t.Fatalf("Resolve after restore = %+v/%v, want the restored record", record, hit)
	}
	added := cacheRecord(t, fresh, "example", "api.example", "A", "192.0.2.45")
	if added.Revision != 4 {
		t.Fatalf("Cache after restore = %+v, want revision 4", added)
	}
	audit, err := fresh.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Records != 3 || audit.Zones != 1 || audit.Stale != 0 || audit.Mismatched != 0 {
		t.Fatalf("Audit() after restore = %+v, want three current records", audit)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	resolver := newTestResolver(t, testResolverConfig())
	learnZone(t, resolver, "example", "ns-1")
	cacheRecord(t, resolver, "example", "www.example", "A", "192.0.2.44")
	cacheRecord(t, resolver, "example", "api.example", "A", "192.0.2.45")
	good, err := resolver.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-resolver-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := resolver.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := resolver.RecordCount(); got != 2 {
			t.Fatalf("RecordCount() after payload %d = %d, want 2", i, got)
		}
		if got := resolver.Generation(); got != 2 {
			t.Fatalf("Generation() after payload %d = %d, want 2", i, got)
		}
		if got := resolver.Revision(); got != 3 {
			t.Fatalf("Revision() after payload %d = %d, want 3", i, got)
		}
		if _, hit := resolveRecord(t, resolver, "example", "www.example", "A"); !hit {
			t.Fatalf("Resolve after payload %d missed the live record", i)
		}
	}
	if err := resolver.Restore(good); err != nil {
		t.Fatalf("Restore of a complete payload: %v", err)
	}
	cacheRecord(t, resolver, "example", "mail.example", "A", "192.0.2.46")
	if got := resolver.RecordCount(); got != 3 {
		t.Fatalf("RecordCount() after a new record = %d, want 3", got)
	}
}

func TestRejectsOutOfBailiwickNames(t *testing.T) {
	resolver := newTestResolver(t, testResolverConfig())
	learnZone(t, resolver, "example", "ns-1")
	cases := []struct {
		name string
		zone string
		rec  string
	}{
		{"other domain", "example", "outside.test"},
		{"sibling domain", "example", "example.net"},
		{"deeper foreign domain", "example", "www.example.evil"},
	}
	for _, testCase := range cases {
		if _, err := resolver.Cache(testCase.zone, testCase.rec, "A", "192.0.2.1"); !errors.Is(err, impl.ErrOutOfBailiwick) {
			t.Fatalf("Cache(%s) = %v, want ErrOutOfBailiwick", testCase.name, err)
		}
		if _, hit := resolveRecord(t, resolver, testCase.zone, testCase.rec, "A"); hit {
			t.Fatalf("Resolve(%s) hit an out-of-bailiwick name", testCase.name)
		}
	}
	if got := resolver.RecordCount(); got != 0 {
		t.Fatalf("RecordCount() = %d, want 0", got)
	}
	if got := resolver.ZoneCount(); got != 1 {
		t.Fatalf("ZoneCount() = %d, want the delegation kept", got)
	}
	if got := resolver.Stats().Rejected; got != int64(len(cases)) {
		t.Fatalf("Stats().Rejected = %d, want %d", got, len(cases))
	}
	audit, err := resolver.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Records != 0 || audit.Mismatched != 0 || audit.Zones != 1 {
		t.Fatalf("Audit() = %+v, want no records and no mismatch", audit)
	}
}

func TestParallelZonesCacheIndependently(t *testing.T) {
	cfg := testResolverConfig()
	cfg.MaxRecords = 64
	cfg.ZoneCap = 16
	resolver := newTestResolver(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			zone := fmt.Sprintf("zone-%d.test", n)
			if _, err := resolver.LearnDelegation(zone, fmt.Sprintf("ns-%d", n)); err != nil {
				failures <- fmt.Errorf("LearnDelegation(%s): %w", zone, err)
				return
			}
			for _, host := range []string{"www", "api"} {
				name := fmt.Sprintf("%s.%s", host, zone)
				if _, err := resolver.Cache(zone, name, "A", "192.0.2.1"); err != nil {
					failures <- fmt.Errorf("Cache(%s): %w", name, err)
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel cache: %v", err)
	}
	if got := resolver.ZoneCount(); got != 6 {
		t.Fatalf("ZoneCount() = %d, want 6", got)
	}
	if got := resolver.RecordCount(); got != 12 {
		t.Fatalf("RecordCount() = %d, want 12", got)
	}
	for i := 0; i < 6; i++ {
		zone := fmt.Sprintf("zone-%d.test", i)
		if got := resolver.DelegationEpoch(zone); got != 1 {
			t.Fatalf("DelegationEpoch(%s) = %d, want 1", zone, got)
		}
		records := resolver.RecordsByZone(zone)
		if len(records) != 2 {
			t.Fatalf("RecordsByZone(%s) = %+v, want two records", zone, records)
		}
		for _, host := range []string{"www", "api"} {
			name := fmt.Sprintf("%s.%s", host, zone)
			if _, hit := resolveRecord(t, resolver, zone, name, "A"); !hit {
				t.Fatalf("Resolve(%s) missed the cached record", name)
			}
		}
	}
	if got := resolver.Revision(); got != 18 {
		t.Fatalf("Revision() = %d, want 18 after six delegations and twelve writes", got)
	}
	if got := resolver.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7", got)
	}
	if got := resolver.Stats().Rejected; got != 0 {
		t.Fatalf("Stats().Rejected = %d, want 0", got)
	}
}
