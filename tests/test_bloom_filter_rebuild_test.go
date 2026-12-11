package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-bloom-filter-rebuild"
)

func testBloomConfig() impl.BloomConfig {
	return impl.BloomConfig{
		MaxFilters:            4,
		BitsPerKey:            10,
		MaxKeys:               6,
		FalsePositivePermille: 10,
	}
}

func newTestIndex(t *testing.T, cfg impl.BloomConfig) *impl.BloomIndex {
	t.Helper()
	return impl.NewBloomIndex(cfg)
}

func mustCreateFilter(t *testing.T, b *impl.BloomIndex, id string, expectedKeys int) impl.Filter {
	t.Helper()
	f, err := b.CreateFilter(id, expectedKeys)
	if err != nil {
		t.Fatalf("CreateFilter(%q, %d) failed: %v", id, expectedKeys, err)
	}
	return f
}

func mustAddKey(t *testing.T, b *impl.BloomIndex, id, key string) impl.Filter {
	t.Helper()
	f, err := b.AddKey(id, key)
	if err != nil {
		t.Fatalf("AddKey(%q, %q) failed: %v", id, key, err)
	}
	return f
}

func mustSealFilter(t *testing.T, b *impl.BloomIndex, id string) impl.Filter {
	t.Helper()
	f, err := b.SealFilter(id)
	if err != nil {
		t.Fatalf("SealFilter(%q) failed: %v", id, err)
	}
	return f
}

func TestNewIndexStartsEmpty(t *testing.T) {
	b := newTestIndex(t, testBloomConfig())
	if got := len(b.Filters()); got != 0 {
		t.Fatalf("Filters() = %d, want 0", got)
	}
	if got := b.GlobalGeneration(); got != 0 {
		t.Fatalf("GlobalGeneration() = %d, want 0", got)
	}
	if got := b.BitsPerKey(); got != 10 {
		t.Fatalf("BitsPerKey() = %d, want 10", got)
	}
	f := mustCreateFilter(t, b, "f1", 3)
	if f.ID != "f1" || f.State != impl.FilterBuilding || f.Generation != 1 || f.Keys != 0 || f.Bits != 30 {
		t.Fatalf("filter = %+v, want a building filter with 30 bits", f)
	}
	if got := b.Stats().Filters; got != 1 {
		t.Fatalf("Stats().Filters = %d, want 1", got)
	}
}

func TestConfigureReplacesIndexLimits(t *testing.T) {
	b := newTestIndex(t, testBloomConfig())
	cfg := impl.BloomConfig{
		MaxFilters:            6,
		BitsPerKey:            12,
		MaxKeys:               8,
		FalsePositivePermille: 5,
	}
	if err := b.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := b.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		mustCreateFilter(t, b, fmt.Sprintf("f-%d", i), 2)
	}
	if got := len(b.Filters()); got != 6 {
		t.Fatalf("Filters() = %d, want 6", got)
	}
	if got := b.BitsPerKey(); got != 12 {
		t.Fatalf("BitsPerKey() = %d, want 12", got)
	}
	if got := b.FalsePositivePermille(); got != 5 {
		t.Fatalf("FalsePositivePermille() = %d, want 5", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	b := newTestIndex(t, testBloomConfig())
	cases := []impl.BloomConfig{
		{MaxFilters: 0, BitsPerKey: 10, MaxKeys: 6, FalsePositivePermille: 10},
		{MaxFilters: 4, BitsPerKey: 0, MaxKeys: 6, FalsePositivePermille: 10},
		{MaxFilters: 4, BitsPerKey: 10, MaxKeys: 0, FalsePositivePermille: 10},
		{MaxFilters: 4, BitsPerKey: 10, MaxKeys: 6, FalsePositivePermille: 0},
	}
	for i, cfg := range cases {
		if err := b.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := b.Config(); got != testBloomConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestCreateFilterSizesBitsFromExpectation(t *testing.T) {
	b := newTestIndex(t, testBloomConfig())
	f := mustCreateFilter(t, b, "f1", 4)
	if f.Bits != 40 || f.Generation != 1 || f.State != impl.FilterBuilding {
		t.Fatalf("filter = %+v, want 40 bits in the first generation", f)
	}
	stored, ok := b.Filter("f1")
	if !ok || stored.Bits != 40 || stored.Keys != 0 {
		t.Fatalf("stored filter = %+v/%v, want the building filter", stored, ok)
	}
	if got := b.Bits("f1"); got != 40 {
		t.Fatalf("Bits() = %d, want 40", got)
	}
	if got := b.Stats().Keys; got != 0 {
		t.Fatalf("Stats().Keys = %d, want 0", got)
	}
}

func TestAddKeyIncrementsKeyCount(t *testing.T) {
	b := newTestIndex(t, testBloomConfig())
	mustCreateFilter(t, b, "f1", 4)
	mustAddKey(t, b, "f1", "alpha")
	f := mustAddKey(t, b, "f1", "beta")
	if f.Keys != 2 || f.State != impl.FilterBuilding {
		t.Fatalf("filter = %+v, want two keys while building", f)
	}
	if got := b.KeyCount("f1"); got != 2 {
		t.Fatalf("KeyCount() = %d, want 2", got)
	}
	if got := b.Stats().Keys; got != 2 {
		t.Fatalf("Stats().Keys = %d, want 2", got)
	}
}

func TestSealFilterActivatesLookup(t *testing.T) {
	b := newTestIndex(t, testBloomConfig())
	mustCreateFilter(t, b, "f1", 4)
	mustAddKey(t, b, "f1", "alpha")
	f := mustSealFilter(t, b, "f1")
	if f.State != impl.FilterActive || f.Keys != 1 {
		t.Fatalf("filter = %+v, want an active filter with one key", f)
	}
	present, err := b.Lookup("f1", "alpha")
	if err != nil {
		t.Fatalf("Lookup failed: %v", err)
	}
	if !present {
		t.Fatalf("Lookup(alpha) = false, want true")
	}
	absent, err := b.Lookup("f1", "gamma")
	if err != nil {
		t.Fatalf("Lookup failed: %v", err)
	}
	if absent {
		t.Fatalf("Lookup(gamma) = true, want false")
	}
	if got := b.Stats().Lookups; got != 2 {
		t.Fatalf("Stats().Lookups = %d, want 2", got)
	}
	if got := b.Stats().Active; got != 1 {
		t.Fatalf("Stats().Active = %d, want 1", got)
	}
}

func TestRebuildAdvancesGeneration(t *testing.T) {
	b := newTestIndex(t, testBloomConfig())
	mustCreateFilter(t, b, "f1", 4)
	mustAddKey(t, b, "f1", "alpha")
	mustSealFilter(t, b, "f1")
	rebuilt, err := b.Rebuild("f1")
	if err != nil {
		t.Fatalf("Rebuild failed: %v", err)
	}
	if rebuilt.Generation != 2 || rebuilt.State != impl.FilterActive || rebuilt.Keys != 1 || rebuilt.Bits != 40 {
		t.Fatalf("filter = %+v, want the second active generation with one key", rebuilt)
	}
	if got := b.Generation("f1"); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
	if got := b.GlobalGeneration(); got != 2 {
		t.Fatalf("GlobalGeneration() = %d, want 2", got)
	}
	if got := b.Stats().Rebuilds; got != 1 {
		t.Fatalf("Stats().Rebuilds = %d, want 1", got)
	}
	present, err := b.Lookup("f1", "alpha")
	if err != nil || !present {
		t.Fatalf("Lookup after rebuild = %v/%v, want true", present, err)
	}
}

func TestCreateRejectsDuplicateFilterID(t *testing.T) {
	b := newTestIndex(t, testBloomConfig())
	mustCreateFilter(t, b, "f1", 3)
	if _, err := b.CreateFilter("f1", 3); !errors.Is(err, impl.ErrDuplicateFilter) {
		t.Fatalf("duplicate filter error = %v, want ErrDuplicateFilter", err)
	}
	if got := len(b.Filters()); got != 1 {
		t.Fatalf("Filters() = %d, want the original filter only", got)
	}
	if got := b.Rejections(); got != 1 {
		t.Fatalf("Rejections() = %d, want 1", got)
	}
}

func TestAddKeyRejectsNonBuildingFilter(t *testing.T) {
	b := newTestIndex(t, testBloomConfig())
	mustCreateFilter(t, b, "f1", 4)
	mustAddKey(t, b, "f1", "alpha")
	mustSealFilter(t, b, "f1")
	if _, err := b.AddKey("f1", "beta"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddKey on active filter error = %v, want ErrInvalidArgument", err)
	}
	if got := b.KeyCount("f1"); got != 1 {
		t.Fatalf("KeyCount() = %d, want the sealed key only", got)
	}
	if _, err := b.Rebuild("f1"); err != nil {
		t.Fatalf("Rebuild failed: %v", err)
	}
	if _, err := b.Retire("f1"); err != nil {
		t.Fatalf("Retire failed: %v", err)
	}
	if _, err := b.AddKey("f1", "beta"); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("AddKey on retired filter error = %v, want ErrStaleGeneration", err)
	}
}

func TestLookupRejectsUnusableFilter(t *testing.T) {
	b := newTestIndex(t, testBloomConfig())
	mustCreateFilter(t, b, "f1", 4)
	if _, err := b.Lookup("f1", "alpha"); !errors.Is(err, impl.ErrFilterNotReady) {
		t.Fatalf("Lookup on building filter error = %v, want ErrFilterNotReady", err)
	}
	mustSealFilter(t, b, "f1")
	if _, err := b.Retire("f1"); err != nil {
		t.Fatalf("Retire failed: %v", err)
	}
	if _, err := b.Lookup("f1", "alpha"); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("Lookup on retired filter error = %v, want ErrStaleGeneration", err)
	}
	if _, err := b.Lookup("missing", "alpha"); !errors.Is(err, impl.ErrFilterNotFound) {
		t.Fatalf("Lookup on unknown filter error = %v, want ErrFilterNotFound", err)
	}
}

func TestDeleteRejectsUnknownFilter(t *testing.T) {
	b := newTestIndex(t, testBloomConfig())
	if err := b.Delete("missing"); !errors.Is(err, impl.ErrFilterNotFound) {
		t.Fatalf("Delete unknown error = %v, want ErrFilterNotFound", err)
	}
	mustCreateFilter(t, b, "f1", 3)
	if err := b.Delete("f1"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, ok := b.Filter("f1"); ok {
		t.Fatalf("filter f1 still present after Delete")
	}
	if got := len(b.Audit()); got != 0 {
		t.Fatalf("Audit() = %d, want 0", got)
	}
}

func TestFilterCapEnforced(t *testing.T) {
	cfg := testBloomConfig()
	cfg.MaxFilters = 2
	b := newTestIndex(t, cfg)
	mustCreateFilter(t, b, "f1", 3)
	mustCreateFilter(t, b, "f2", 3)
	if _, err := b.CreateFilter("f3", 3); !errors.Is(err, impl.ErrFilterCap) {
		t.Fatalf("create over cap error = %v, want ErrFilterCap", err)
	}
	if got := len(b.Filters()); got != 2 {
		t.Fatalf("Filters() = %d, want 2", got)
	}
	if err := b.Delete("f1"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	mustCreateFilter(t, b, "f3", 3)
	if got := len(b.Filters()); got != 2 {
		t.Fatalf("Filters() = %d, want capacity to be reused", got)
	}
}

func TestKeyCapEnforced(t *testing.T) {
	cfg := testBloomConfig()
	cfg.MaxKeys = 2
	b := newTestIndex(t, cfg)
	mustCreateFilter(t, b, "f1", 2)
	mustAddKey(t, b, "f1", "alpha")
	mustAddKey(t, b, "f1", "beta")
	if _, err := b.AddKey("f1", "gamma"); !errors.Is(err, impl.ErrKeyCap) {
		t.Fatalf("add over key cap error = %v, want ErrKeyCap", err)
	}
	if got := b.KeyCount("f1"); got != 2 {
		t.Fatalf("KeyCount() = %d, want 2", got)
	}
	if got := b.Stats().Keys; got != 2 {
		t.Fatalf("Stats().Keys = %d, want 2", got)
	}
}

func TestSnapshotRestoresGenerations(t *testing.T) {
	b := newTestIndex(t, testBloomConfig())
	mustCreateFilter(t, b, "f1", 4)
	mustAddKey(t, b, "f1", "alpha")
	mustSealFilter(t, b, "f1")
	if _, err := b.Rebuild("f1"); err != nil {
		t.Fatalf("Rebuild failed: %v", err)
	}
	mustCreateFilter(t, b, "f2", 3)
	mustAddKey(t, b, "f2", "beta")
	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewBloomIndex(testBloomConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	f1, ok := restored.Filter("f1")
	if !ok || f1.Generation != 2 || f1.State != impl.FilterActive || f1.Keys != 1 {
		t.Fatalf("restored filter = %+v/%v, want the second active generation", f1, ok)
	}
	if got := restored.Generation("f1"); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
	if present, err := restored.Lookup("f1", "alpha"); err != nil || !present {
		t.Fatalf("Lookup after restore = %v/%v, want true", present, err)
	}
	f2, ok := restored.Filter("f2")
	if !ok || f2.State != impl.FilterBuilding || f2.Keys != 1 {
		t.Fatalf("restored filter = %+v/%v, want the building filter with one key", f2, ok)
	}
	if got := restored.GlobalGeneration(); got != 2 {
		t.Fatalf("GlobalGeneration() = %d, want 2", got)
	}
}

func TestConcurrentAddKeysDifferentFilters(t *testing.T) {
	cfg := testBloomConfig()
	cfg.MaxFilters = 16
	b := newTestIndex(t, cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		mustCreateFilter(t, b, fmt.Sprintf("con-%02d", i), 4)
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("con-%02d", i)
			if _, err := b.AddKey(id, fmt.Sprintf("key-%d-a", i)); err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = b.AddKey(id, fmt.Sprintf("key-%d-b", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("filter %d add failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		if got := b.KeyCount(fmt.Sprintf("con-%02d", i)); got != 2 {
			t.Fatalf("filter %d keys = %d, want 2", i, got)
		}
	}
	if got := b.Stats().Keys; got != workers*2 {
		t.Fatalf("Stats().Keys = %d, want %d", got, workers*2)
	}
}
