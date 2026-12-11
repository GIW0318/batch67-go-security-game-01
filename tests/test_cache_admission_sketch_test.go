package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-cache-admission-sketch"
)

func testAdmissionConfig() impl.AdmissionConfig {
	return impl.AdmissionConfig{
		Capacity:       2,
		MaxKeyBytes:    16,
		AdmitThreshold: 2,
	}
}

func mustPutEntry(t *testing.T, c *impl.AdmissionCache, key, value string) impl.Admission {
	t.Helper()
	result, err := c.Put(key, value)
	if err != nil {
		t.Fatalf("Put(%q) failed: %v", key, err)
	}
	if !result.Admitted {
		t.Fatalf("Put(%q) = %+v, want admitted", key, result)
	}
	return result
}

func TestNewCacheStartsEmpty(t *testing.T) {
	c := impl.NewAdmissionCache(testAdmissionConfig())
	mustPutEntry(t, c, "alpha", "one")
	if got := c.Len(); got != 1 {
		t.Fatalf("Len = %d, want 1", got)
	}
	if stats := c.Stats(); stats.Entries != 1 || stats.Admissions != 1 {
		t.Fatalf("stats = %+v, want one admitted entry", stats)
	}
}

func TestConfigureReplacesAdmissionLimits(t *testing.T) {
	c := impl.NewAdmissionCache(testAdmissionConfig())
	cfg := impl.AdmissionConfig{Capacity: 4, MaxKeyBytes: 32, AdmitThreshold: 1}
	if err := c.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := c.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	mustPutEntry(t, c, "beta", "two")
	if got := c.Len(); got != 1 {
		t.Fatalf("Len = %d, want 1", got)
	}
}

func TestConfigureRejectsInvalidLimits(t *testing.T) {
	c := impl.NewAdmissionCache(testAdmissionConfig())
	cases := []impl.AdmissionConfig{
		{Capacity: 0, MaxKeyBytes: 16, AdmitThreshold: 1},
		{Capacity: 2, MaxKeyBytes: 0, AdmitThreshold: 1},
		{Capacity: 2, MaxKeyBytes: 16, AdmitThreshold: -1},
	}
	for i, cfg := range cases {
		if err := c.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d error = %v, want ErrInvalidArgument", i, err)
		}
	}
}

func TestPutAdmitsUnderCapacity(t *testing.T) {
	c := impl.NewAdmissionCache(testAdmissionConfig())
	first := mustPutEntry(t, c, "alpha", "one")
	if first.Key != "alpha" || first.Evicted != "" {
		t.Fatalf("admission = %+v, want alpha admitted with no eviction", first)
	}
	second := mustPutEntry(t, c, "beta", "two")
	if second.Key != "beta" {
		t.Fatalf("admission = %+v, want beta admitted", second)
	}
	stored, ok := c.Peek("alpha")
	if !ok || stored.Value != "one" {
		t.Fatalf("peek alpha = %+v/%v, want one", stored, ok)
	}
	if entries := c.Entries(); len(entries) != 2 {
		t.Fatalf("Entries = %+v, want two resident entries", entries)
	}
}

func TestGetRecordsHitsAndMisses(t *testing.T) {
	c := impl.NewAdmissionCache(testAdmissionConfig())
	mustPutEntry(t, c, "alpha", "one")
	if _, ok := c.Get("alpha"); !ok {
		t.Fatalf("Get(alpha) = false, want true")
	}
	if _, ok := c.Get("alpha"); !ok {
		t.Fatalf("Get(alpha) = false, want true")
	}
	if _, ok := c.Get("missing"); ok {
		t.Fatalf("Get(missing) = true, want false")
	}
	if got := c.Frequency("alpha"); got < 2 {
		t.Fatalf("Frequency = %d, want at least 2", got)
	}
	if stats := c.Stats(); stats.Hits != 2 || stats.Misses != 1 {
		t.Fatalf("stats = %+v, want two hits and one miss", stats)
	}
}

func TestPutEvictsLeastFrequentVictim(t *testing.T) {
	c := impl.NewAdmissionCache(testAdmissionConfig())
	mustPutEntry(t, c, "hot", "one")
	for i := 0; i < 3; i++ {
		if _, ok := c.Get("hot"); !ok {
			t.Fatalf("Get(hot) = false, want true")
		}
	}
	mustPutEntry(t, c, "cold", "two")
	c.Touch("fresh")
	c.Touch("fresh")
	result := mustPutEntry(t, c, "fresh", "three")
	if result.Evicted != "cold" {
		t.Fatalf("admission = %+v, want cold evicted", result)
	}
	if _, ok := c.Peek("cold"); ok {
		t.Fatalf("Peek(cold) = true, want it evicted")
	}
	if entry, ok := c.Peek("fresh"); !ok || entry.Value != "three" {
		t.Fatalf("Peek(fresh) = %+v/%v, want the admitted entry", entry, ok)
	}
	if got := c.Len(); got != 2 {
		t.Fatalf("Len = %d, want 2", got)
	}
	if stats := c.Stats(); stats.Evictions != 1 {
		t.Fatalf("stats = %+v, want one eviction", stats)
	}
}

func TestDeleteRemovesEntry(t *testing.T) {
	c := impl.NewAdmissionCache(testAdmissionConfig())
	mustPutEntry(t, c, "alpha", "one")
	if err := c.Delete("alpha"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, ok := c.Peek("alpha"); ok {
		t.Fatalf("Peek(alpha) = true, want false")
	}
	if err := c.Delete("alpha"); !errors.Is(err, impl.ErrEntryNotFound) {
		t.Fatalf("second delete error = %v, want ErrEntryNotFound", err)
	}
}

func TestPutRejectsOversizedKey(t *testing.T) {
	c := impl.NewAdmissionCache(testAdmissionConfig())
	if _, err := c.Put("this-key-is-far-too-long", "value"); !errors.Is(err, impl.ErrKeyTooLarge) {
		t.Fatalf("oversized key error = %v, want ErrKeyTooLarge", err)
	}
	if got := c.Len(); got != 0 {
		t.Fatalf("Len = %d, want 0", got)
	}
}

func TestPutRejectsInfrequentNewKey(t *testing.T) {
	cfg := testAdmissionConfig()
	cfg.Capacity = 1
	c := impl.NewAdmissionCache(cfg)
	mustPutEntry(t, c, "hot", "one")
	for i := 0; i < 3; i++ {
		if _, ok := c.Get("hot"); !ok {
			t.Fatalf("Get(hot) = false, want true")
		}
	}
	c.Touch("fresh")
	if _, err := c.Put("fresh", "two"); !errors.Is(err, impl.ErrAdmissionRejected) {
		t.Fatalf("infrequent key error = %v, want ErrAdmissionRejected", err)
	}
	if _, ok := c.Peek("hot"); !ok {
		t.Fatalf("Peek(hot) = false, want the incumbent retained")
	}
	if stats := c.Stats(); stats.Rejections != 1 || stats.Evictions != 0 {
		t.Fatalf("stats = %+v, want one rejection and no eviction", stats)
	}
}

func TestGetUnknownKeyReportsMiss(t *testing.T) {
	c := impl.NewAdmissionCache(testAdmissionConfig())
	if entry, ok := c.Peek("missing"); ok || entry.Key != "" {
		t.Fatalf("Peek(missing) = %+v/%v, want no entry", entry, ok)
	}
	if _, ok := c.Get("missing"); ok {
		t.Fatalf("Get(missing) = true, want false")
	}
	if stats := c.Stats(); stats.Misses != 1 || stats.Hits != 0 {
		t.Fatalf("stats = %+v, want one miss", stats)
	}
}

func TestCapacityShrinkEvictsEntries(t *testing.T) {
	cfg := testAdmissionConfig()
	cfg.Capacity = 3
	c := impl.NewAdmissionCache(cfg)
	mustPutEntry(t, c, "alpha", "one")
	c.Touch("alpha")
	mustPutEntry(t, c, "beta", "two")
	mustPutEntry(t, c, "gamma", "three")
	if err := c.SetCapacity(2); err != nil {
		t.Fatalf("SetCapacity failed: %v", err)
	}
	if got := c.Len(); got != 2 {
		t.Fatalf("Len = %d, want 2 after shrink", got)
	}
	if _, ok := c.Peek("alpha"); !ok {
		t.Fatalf("Peek(alpha) = false, want the frequent entry retained")
	}
	if err := c.SetCapacity(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero capacity error = %v, want ErrInvalidArgument", err)
	}
}

func TestSetThresholdReplacesAdmissionFloor(t *testing.T) {
	c := impl.NewAdmissionCache(testAdmissionConfig())
	if err := c.SetAdmitThreshold(5); err != nil {
		t.Fatalf("SetAdmitThreshold failed: %v", err)
	}
	if got := c.Config().AdmitThreshold; got != 5 {
		t.Fatalf("threshold = %d, want 5", got)
	}
	if err := c.SetAdmitThreshold(-1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("negative threshold error = %v, want ErrInvalidArgument", err)
	}
}

func TestSnapshotRestoresFrequencies(t *testing.T) {
	c := impl.NewAdmissionCache(testAdmissionConfig())
	mustPutEntry(t, c, "alpha", "one")
	mustPutEntry(t, c, "beta", "two")
	if _, ok := c.Get("alpha"); !ok {
		t.Fatalf("Get(alpha) = false, want true")
	}
	c.Touch("alpha")
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewAdmissionCache(testAdmissionConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if entry, ok := restored.Peek("alpha"); !ok || entry.Value != "one" {
		t.Fatalf("restored alpha = %+v/%v, want one", entry, ok)
	}
	if got := restored.Frequency("alpha"); got < 2 {
		t.Fatalf("restored frequency = %d, want at least 2", got)
	}
	if got := restored.Len(); got != 2 {
		t.Fatalf("Len = %d, want 2", got)
	}
	if _, ok := restored.Get("alpha"); !ok {
		t.Fatalf("Get after restore = false, want true")
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	c := impl.NewAdmissionCache(testAdmissionConfig())
	mustPutEntry(t, c, "alpha", "one")
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := c.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := c.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := c.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if got := c.Len(); got != 1 {
		t.Fatalf("Len after rejected restore = %d, want 1", got)
	}
}

func TestConcurrentPutsOnDifferentKeys(t *testing.T) {
	cfg := testAdmissionConfig()
	cfg.Capacity = 16
	c := impl.NewAdmissionCache(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = c.Put(fmt.Sprintf("key-%02d", i), fmt.Sprintf("value-%d", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("put %d failed: %v", i, err)
		}
	}
	if got := c.Len(); got != workers {
		t.Fatalf("Len = %d, want %d", got, workers)
	}
	if stats := c.Stats(); stats.Admissions != workers || stats.Evictions != 0 {
		t.Fatalf("stats = %+v, want %d admissions", stats, workers)
	}
}
