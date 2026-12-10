package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-expire-dict-index"
)

func testDictConfig() impl.DictConfig {
	return impl.DictConfig{
		MaxKeys:       8,
		TickPrecision: 3,
		EvictBudget:   4,
	}
}

func newExpireDict(t *testing.T, cfg impl.DictConfig) *impl.ExpireDict {
	t.Helper()
	dict := impl.NewExpireDict(cfg)
	if dict == nil {
		t.Fatal("NewExpireDict returned nil")
	}
	return dict
}

func mustSetKey(t *testing.T, dict *impl.ExpireDict, key, value string, expireAt uint64) impl.SetReceipt {
	t.Helper()
	receipt, err := dict.Set(key, value, expireAt)
	if err != nil {
		t.Fatalf("Set(%s, %s, %d): %v", key, value, expireAt, err)
	}
	return receipt
}

func mustTickClock(t *testing.T, dict *impl.ExpireDict, tick uint64) {
	t.Helper()
	if err := dict.Tick(tick); err != nil {
		t.Fatalf("Tick(%d): %v", tick, err)
	}
}

func mustEvict(t *testing.T, dict *impl.ExpireDict) impl.EvictReport {
	t.Helper()
	report, err := dict.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	return report
}

func TestNewDictStartsEmpty(t *testing.T) {
	cfg := testDictConfig()
	dict := newExpireDict(t, cfg)
	if got := dict.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := dict.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := dict.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0", got)
	}
	if got := dict.CurrentTick(); got != 0 {
		t.Fatalf("CurrentTick() = %d, want 0", got)
	}
	if got := dict.EntryCount(); got != 0 {
		t.Fatalf("EntryCount() = %d, want 0", got)
	}
	if got := dict.LiveCount(); got != 0 {
		t.Fatalf("LiveCount() = %d, want 0", got)
	}
	if got := dict.BucketCount(); got != 0 {
		t.Fatalf("BucketCount() = %d, want 0", got)
	}
	if got := dict.Keys(); len(got) != 0 {
		t.Fatalf("Keys() = %+v, want no key", got)
	}
	if got := dict.DueBuckets(); len(got) != 0 {
		t.Fatalf("DueBuckets() = %+v, want no due bucket", got)
	}
	if got, ok := dict.BucketKeys(1); ok || len(got) != 0 {
		t.Fatalf("BucketKeys(1) = %+v/%v, want no bucket", got, ok)
	}
	if value, ok := dict.Get("k1"); ok || value != "" {
		t.Fatalf("Get(k1) = %q/%v, want no value", value, ok)
	}
	if dict.Exists("k1") {
		t.Fatal("Exists(k1) = true for an empty dictionary")
	}
	if expireAt, ok := dict.ExpireAt("k1"); ok || expireAt != 0 {
		t.Fatalf("ExpireAt(k1) = %d/%v, want no expiry", expireAt, ok)
	}
	stat := dict.DictStat()
	wantStat := impl.DictStat{Precision: 3, Generation: 1}
	if stat != wantStat {
		t.Fatalf("DictStat() = %+v, want %+v", stat, wantStat)
	}
	report := dict.Reconcile()
	wantReport := impl.DictReconcile{Consistent: true, Generation: 1}
	if report != wantReport {
		t.Fatalf("Reconcile() = %+v, want %+v", report, wantReport)
	}
	stats := dict.Stats()
	if stats != (impl.DictStats{Generation: 1}) {
		t.Fatalf("Stats() = %+v, want an empty dictionary at generation 1", stats)
	}
	if got := mustSetKey(t, dict, "k1", "v1", 6); got != (impl.SetReceipt{Key: "k1", ExpireAt: 6, Bucket: 2, Entries: 1, Revision: 1, Generation: 2}) {
		t.Fatalf("Set(k1, v1, 6) = %+v, want bucket 2 at revision 1", got)
	}
	if got := dict.EntryCount(); got != 1 {
		t.Fatalf("EntryCount() = %d, want 1", got)
	}
	if got := dict.LiveCount(); got != 1 {
		t.Fatalf("LiveCount() = %d, want 1", got)
	}
	if got := dict.BucketCount(); got != 1 {
		t.Fatalf("BucketCount() = %d, want 1", got)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testDictConfig()
	dict := newExpireDict(t, cfg)
	wider := cfg
	wider.MaxKeys = 16
	wider.TickPrecision = 6
	wider.EvictBudget = 8
	if err := dict.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := dict.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := dict.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	narrow := wider
	narrow.MaxKeys = 4
	narrow.EvictBudget = 2
	if err := dict.Configure(narrow); err != nil {
		t.Fatalf("Configure with a smaller key ceiling: %v", err)
	}
	if got := dict.Config(); got != narrow {
		t.Fatalf("Config() = %+v, want %+v", got, narrow)
	}
	if got := dict.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after two accepted configurations", got)
	}
	if got := dict.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 after configuration changes", got)
	}
	broken := narrow
	broken.MaxKeys = 0
	if err := dict.Configure(broken); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure with a zero key ceiling = %v, want ErrInvalidArgument", err)
	}
	if got := dict.Config(); got != narrow {
		t.Fatalf("Config() after the rejected configuration = %+v, want %+v", got, narrow)
	}
	if got := dict.Generation(); got != 3 {
		t.Fatalf("Generation() after the rejected configuration = %d, want 3", got)
	}
	if err := dict.Configure(cfg); err != nil {
		t.Fatalf("Configure back to the original bounds: %v", err)
	}
	if got := dict.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testDictConfig()
	dict := newExpireDict(t, cfg)
	cases := []struct {
		name string
		cfg  impl.DictConfig
	}{
		{"zero keys", impl.DictConfig{MaxKeys: 0, TickPrecision: 3, EvictBudget: 4}},
		{"negative keys", impl.DictConfig{MaxKeys: -2, TickPrecision: 3, EvictBudget: 4}},
		{"zero precision", impl.DictConfig{MaxKeys: 8, TickPrecision: 0, EvictBudget: 4}},
		{"zero budget", impl.DictConfig{MaxKeys: 8, TickPrecision: 3, EvictBudget: 0}},
		{"negative budget", impl.DictConfig{MaxKeys: 8, TickPrecision: 3, EvictBudget: -1}},
	}
	for _, testCase := range cases {
		if err := dict.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := dict.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := dict.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := dict.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := dict.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestSetAndReadKeys(t *testing.T) {
	cfg := testDictConfig()
	dict := newExpireDict(t, cfg)
	if got := mustSetKey(t, dict, "k1", "v1", 6); got != (impl.SetReceipt{Key: "k1", ExpireAt: 6, Bucket: 2, Entries: 1, Revision: 1, Generation: 2}) {
		t.Fatalf("Set(k1, v1, 6) = %+v, want bucket 2 at revision 1", got)
	}
	if got := mustSetKey(t, dict, "k2", "v2", 9); got != (impl.SetReceipt{Key: "k2", ExpireAt: 9, Bucket: 3, Entries: 2, Revision: 2, Generation: 3}) {
		t.Fatalf("Set(k2, v2, 9) = %+v, want bucket 3 at revision 2", got)
	}
	for _, testCase := range []struct{ key, value string }{{"k1", "v1"}, {"k2", "v2"}} {
		value, ok := dict.Get(testCase.key)
		if !ok || value != testCase.value {
			t.Fatalf("Get(%s) = %q/%v, want %q", testCase.key, value, ok, testCase.value)
		}
		if !dict.Exists(testCase.key) {
			t.Fatalf("Exists(%s) = false for a readable key", testCase.key)
		}
	}
	if value, ok := dict.Get("k9"); ok || value != "" {
		t.Fatalf("Get(k9) = %q/%v, want no value", value, ok)
	}
	keys := dict.Keys()
	if len(keys) != 2 || keys[0] != "k1" || keys[1] != "k2" {
		t.Fatalf("Keys() = %+v, want k1 and k2 in order", keys)
	}
	if got := dict.EntryCount(); got != 2 {
		t.Fatalf("EntryCount() = %d, want 2", got)
	}
	if got := dict.LiveCount(); got != 2 {
		t.Fatalf("LiveCount() = %d, want 2", got)
	}
	if got := dict.BucketCount(); got != 2 {
		t.Fatalf("BucketCount() = %d, want 2", got)
	}
	if expireAt, ok := dict.ExpireAt("k1"); !ok || expireAt != 6 {
		t.Fatalf("ExpireAt(k1) = %d/%v, want 6", expireAt, ok)
	}
	if expireAt, ok := dict.ExpireAt("k9"); ok || expireAt != 0 {
		t.Fatalf("ExpireAt(k9) = %d/%v, want no expiry", expireAt, ok)
	}
	if keys, ok := dict.BucketKeys(2); !ok || len(keys) != 1 || keys[0] != "k1" {
		t.Fatalf("BucketKeys(2) = %+v/%v, want k1", keys, ok)
	}
	if keys, ok := dict.BucketKeys(1); ok || len(keys) != 0 {
		t.Fatalf("BucketKeys(1) = %+v/%v, want no bucket", keys, ok)
	}
	if got := dict.DueBuckets(); len(got) != 0 {
		t.Fatalf("DueBuckets() = %+v, want no due bucket before the clock moves", got)
	}
	stat := dict.DictStat()
	wantStat := impl.DictStat{Entries: 2, Live: 2, Buckets: 2, Precision: 3, Revision: 2, Generation: 3}
	if stat != wantStat {
		t.Fatalf("DictStat() = %+v, want %+v", stat, wantStat)
	}
	report := dict.Reconcile()
	wantReport := impl.DictReconcile{Entries: 2, Indexed: 2, Buckets: 2, Live: 2, Consistent: true, Generation: 3}
	if report != wantReport {
		t.Fatalf("Reconcile() = %+v, want %+v", report, wantReport)
	}
	stats := dict.Stats()
	wantStats := impl.DictStats{Entries: 2, Sets: 2, Revision: 2, Generation: 3}
	if stats != wantStats {
		t.Fatalf("Stats() = %+v, want %+v", stats, wantStats)
	}
}

func TestSetReplacesLiveEntry(t *testing.T) {
	cfg := testDictConfig()
	dict := newExpireDict(t, cfg)
	mustSetKey(t, dict, "k1", "v1", 6)
	if got := mustSetKey(t, dict, "k1", "v1b", 9); got != (impl.SetReceipt{Key: "k1", ExpireAt: 9, Bucket: 3, Entries: 1, Revision: 2, Generation: 3}) {
		t.Fatalf("Set(k1, v1b, 9) = %+v, want bucket 3 at revision 2", got)
	}
	value, ok := dict.Get("k1")
	if !ok || value != "v1b" {
		t.Fatalf("Get(k1) = %q/%v, want v1b", value, ok)
	}
	if expireAt, ok := dict.ExpireAt("k1"); !ok || expireAt != 9 {
		t.Fatalf("ExpireAt(k1) = %d/%v, want 9", expireAt, ok)
	}
	if got := dict.EntryCount(); got != 1 {
		t.Fatalf("EntryCount() = %d, want 1", got)
	}
	if got := dict.BucketCount(); got != 1 {
		t.Fatalf("BucketCount() = %d, want 1", got)
	}
	if keys, ok := dict.BucketKeys(2); ok || len(keys) != 0 {
		t.Fatalf("BucketKeys(2) = %+v/%v, want the bucket to be empty", keys, ok)
	}
	if keys, ok := dict.BucketKeys(3); !ok || len(keys) != 1 || keys[0] != "k1" {
		t.Fatalf("BucketKeys(3) = %+v/%v, want k1", keys, ok)
	}
	stats := dict.Stats()
	if stats.Sets != 2 || stats.Revision != 2 || stats.Rejected != 0 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want two sets at revision 2", stats)
	}
}

func TestDeleteRemovesEntry(t *testing.T) {
	cfg := testDictConfig()
	dict := newExpireDict(t, cfg)
	mustSetKey(t, dict, "k1", "v1", 6)
	mustSetKey(t, dict, "k2", "v2", 9)
	if err := dict.Delete("k1"); err != nil {
		t.Fatalf("Delete(k1): %v", err)
	}
	if got := dict.EntryCount(); got != 1 {
		t.Fatalf("EntryCount() = %d, want 1", got)
	}
	if got := dict.BucketCount(); got != 1 {
		t.Fatalf("BucketCount() = %d, want 1", got)
	}
	if keys, ok := dict.BucketKeys(2); ok || len(keys) != 0 {
		t.Fatalf("BucketKeys(2) = %+v/%v, want the bucket to be empty", keys, ok)
	}
	if value, ok := dict.Get("k2"); !ok || value != "v2" {
		t.Fatalf("Get(k2) = %q/%v, want v2", value, ok)
	}
	if err := dict.Delete("k1"); !errors.Is(err, impl.ErrKeyMissing) {
		t.Fatalf("second Delete(k1) = %v, want ErrKeyMissing", err)
	}
	if err := dict.Delete(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Delete with an empty key = %v, want ErrInvalidArgument", err)
	}
	if got := dict.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
	if got := dict.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4", got)
	}
	stats := dict.Stats()
	if stats.Sets != 2 || stats.Deletes != 1 || stats.Rejected != 2 || stats.Revision != 3 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want one delete and two rejections", stats)
	}
}

func TestTickAndExpirePass(t *testing.T) {
	cfg := testDictConfig()
	cfg.EvictBudget = 1
	dict := newExpireDict(t, cfg)
	if got := mustSetKey(t, dict, "k1", "v1", 3); got.Bucket != 1 {
		t.Fatalf("Set(k1, v1, 3) filed under bucket %d, want 1", got.Bucket)
	}
	if got := mustSetKey(t, dict, "k2", "v2", 5); got.Bucket != 2 {
		t.Fatalf("Set(k2, v2, 5) filed under bucket %d, want 2", got.Bucket)
	}
	mustTickClock(t, dict, 3)
	if got := dict.CurrentTick(); got != 3 {
		t.Fatalf("CurrentTick() = %d, want 3", got)
	}
	if got := dict.DueBuckets(); len(got) != 1 || got[0] != 1 {
		t.Fatalf("DueBuckets() = %+v, want bucket 1", got)
	}
	if keys, ok := dict.BucketKeys(1); !ok || len(keys) != 1 || keys[0] != "k1" {
		t.Fatalf("BucketKeys(1) = %+v/%v, want k1", keys, ok)
	}
	stat := dict.DictStat()
	if stat.Entries != 2 || stat.Residue != 1 || stat.Buckets != 2 || stat.Tick != 3 || stat.Revision != 2 || stat.Generation != 4 {
		t.Fatalf("DictStat() = %+v, want two entries with one due for eviction", stat)
	}
	report := mustEvict(t, dict)
	want := impl.EvictReport{Evicted: 1, Buckets: 1, Residue: 0, BudgetLeft: 0, Generation: 5}
	if report != want {
		t.Fatalf("Expire() = %+v, want %+v", report, want)
	}
	if got := dict.EntryCount(); got != 1 {
		t.Fatalf("EntryCount() after the pass = %d, want 1", got)
	}
	if got := dict.BucketCount(); got != 1 {
		t.Fatalf("BucketCount() after the pass = %d, want 1", got)
	}
	if got := dict.DueBuckets(); len(got) != 0 {
		t.Fatalf("DueBuckets() after the pass = %+v, want none", got)
	}
	stats := dict.Stats()
	if stats.Evicted != 1 || stats.Evictions != 1 || stats.TickMoves != 1 || stats.Sets != 2 || stats.Revision != 2 || stats.Generation != 5 {
		t.Fatalf("Stats() = %+v, want one evicted entry over one pass", stats)
	}
}

func TestSetRejectsInvalidInput(t *testing.T) {
	cfg := testDictConfig()
	cfg.MaxKeys = 2
	dict := newExpireDict(t, cfg)
	if _, err := dict.Set("", "v", 6); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Set with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, err := dict.Set("k", "", 6); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Set with an empty value = %v, want ErrInvalidArgument", err)
	}
	if _, err := dict.Set("k", "v", 0); !errors.Is(err, impl.ErrExpireOrder) {
		t.Fatalf("Set with a zero expiry = %v, want ErrExpireOrder", err)
	}
	mustTickClock(t, dict, 3)
	if _, err := dict.Set("k", "v", 3); !errors.Is(err, impl.ErrExpireOrder) {
		t.Fatalf("Set with the expiry at the current tick = %v, want ErrExpireOrder", err)
	}
	mustSetKey(t, dict, "k1", "v1", 6)
	mustSetKey(t, dict, "k2", "v2", 9)
	if _, err := dict.Set("k3", "v3", 12); !errors.Is(err, impl.ErrKeyCapacity) {
		t.Fatalf("Set beyond the key ceiling = %v, want ErrKeyCapacity", err)
	}
	if got := dict.EntryCount(); got != 2 {
		t.Fatalf("EntryCount() = %d, want 2", got)
	}
	if got := dict.Revision(); got != 2 {
		t.Fatalf("Revision() = %d, want 2", got)
	}
	if got := dict.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4", got)
	}
	stats := dict.Stats()
	if stats.Sets != 2 || stats.Rejected != 5 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want two sets and five rejections", stats)
	}
}

func TestTickRejectsBackwardMoves(t *testing.T) {
	cfg := testDictConfig()
	dict := newExpireDict(t, cfg)
	if err := dict.Tick(0); !errors.Is(err, impl.ErrTickOrder) {
		t.Fatalf("Tick(0) at tick zero = %v, want ErrTickOrder", err)
	}
	if err := dict.Tick(2); err != nil {
		t.Fatalf("Tick(2): %v", err)
	}
	if err := dict.Tick(2); !errors.Is(err, impl.ErrTickOrder) {
		t.Fatalf("Tick(2) again = %v, want ErrTickOrder", err)
	}
	if err := dict.Tick(1); !errors.Is(err, impl.ErrTickOrder) {
		t.Fatalf("Tick(1) = %v, want ErrTickOrder", err)
	}
	if got := dict.CurrentTick(); got != 2 {
		t.Fatalf("CurrentTick() = %d, want 2", got)
	}
	if got := dict.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted move", got)
	}
	if got := dict.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 after a clock move", got)
	}
	stats := dict.Stats()
	if stats.TickMoves != 1 || stats.Rejected != 3 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one move and three rejections", stats)
	}
}

func TestLookupAndDeleteRejectMissing(t *testing.T) {
	cfg := testDictConfig()
	dict := newExpireDict(t, cfg)
	if value, ok := dict.Get(""); ok || value != "" {
		t.Fatalf("Get with an empty key = %q/%v, want no value", value, ok)
	}
	if value, ok := dict.Get("nope"); ok || value != "" {
		t.Fatalf("Get(nope) = %q/%v, want no value", value, ok)
	}
	if err := dict.Delete(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Delete with an empty key = %v, want ErrInvalidArgument", err)
	}
	if err := dict.Delete("nope"); !errors.Is(err, impl.ErrKeyMissing) {
		t.Fatalf("Delete(nope) = %v, want ErrKeyMissing", err)
	}
	if expireAt, ok := dict.ExpireAt("nope"); ok || expireAt != 0 {
		t.Fatalf("ExpireAt(nope) = %d/%v, want no expiry", expireAt, ok)
	}
	if keys, ok := dict.BucketKeys(7); ok || len(keys) != 0 {
		t.Fatalf("BucketKeys(7) = %+v/%v, want no bucket", keys, ok)
	}
	if got := dict.Keys(); len(got) != 0 {
		t.Fatalf("Keys() = %+v, want no key", got)
	}
	if got := dict.DueBuckets(); len(got) != 0 {
		t.Fatalf("DueBuckets() = %+v, want none", got)
	}
	report := dict.Reconcile()
	if !report.Consistent || report.Entries != 0 || report.Indexed != 0 || report.Generation != 1 {
		t.Fatalf("Reconcile() = %+v, want a consistent empty dictionary", report)
	}
	stats := dict.Stats()
	if stats.Rejected != 2 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want two rejections", stats)
	}
}

func TestExpireBudgetIsEnforced(t *testing.T) {
	cfg := testDictConfig()
	cfg.MaxKeys = 8
	cfg.EvictBudget = 2
	dict := newExpireDict(t, cfg)
	for i := 0; i < 5; i++ {
		mustSetKey(t, dict, fmt.Sprintf("k%d", i), "v", 3)
	}
	mustTickClock(t, dict, 3)
	if got := dict.Revision(); got != 5 {
		t.Fatalf("Revision() = %d, want 5", got)
	}
	if got := dict.DictStat(); got.Residue != 5 || got.Entries != 5 {
		t.Fatalf("DictStat() = %+v, want five held entries all due", got)
	}
	first := mustEvict(t, dict)
	if first != (impl.EvictReport{Evicted: 2, Buckets: 1, Residue: 3, BudgetLeft: 0, Generation: 8}) {
		t.Fatalf("first Expire() = %+v, want two evicted with three left", first)
	}
	if got := dict.EntryCount(); got != 3 {
		t.Fatalf("EntryCount() after the first pass = %d, want 3", got)
	}
	second := mustEvict(t, dict)
	if second != (impl.EvictReport{Evicted: 2, Buckets: 1, Residue: 1, BudgetLeft: 0, Generation: 9}) {
		t.Fatalf("second Expire() = %+v, want two evicted with one left", second)
	}
	third := mustEvict(t, dict)
	if third != (impl.EvictReport{Evicted: 1, Buckets: 1, Residue: 0, BudgetLeft: 1, Generation: 10}) {
		t.Fatalf("third Expire() = %+v, want the last entry evicted", third)
	}
	fourth := mustEvict(t, dict)
	if fourth != (impl.EvictReport{Evicted: 0, Buckets: 0, Residue: 0, BudgetLeft: 2, Generation: 10}) {
		t.Fatalf("fourth Expire() = %+v, want no change", fourth)
	}
	if got := dict.EntryCount(); got != 0 {
		t.Fatalf("EntryCount() = %d, want 0", got)
	}
	if got := dict.BucketCount(); got != 0 {
		t.Fatalf("BucketCount() = %d, want 0", got)
	}
	stats := dict.Stats()
	if stats.Evicted != 5 || stats.Evictions != 3 || stats.Sets != 5 || stats.Revision != 5 || stats.Generation != 10 {
		t.Fatalf("Stats() = %+v, want five entries over three passes", stats)
	}
}

func TestKeyCapacityAndBuckets(t *testing.T) {
	cfg := testDictConfig()
	cfg.MaxKeys = 3
	cfg.EvictBudget = 4
	dict := newExpireDict(t, cfg)
	mustSetKey(t, dict, "k1", "v1", 6)
	mustSetKey(t, dict, "k2", "v2", 9)
	mustSetKey(t, dict, "k3", "v3", 6)
	if _, err := dict.Set("k4", "v4", 12); !errors.Is(err, impl.ErrKeyCapacity) {
		t.Fatalf("Set beyond the key ceiling = %v, want ErrKeyCapacity", err)
	}
	if got := dict.BucketCount(); got != 2 {
		t.Fatalf("BucketCount() = %d, want 2", got)
	}
	if keys, ok := dict.BucketKeys(2); !ok || len(keys) != 2 || keys[0] != "k1" || keys[1] != "k3" {
		t.Fatalf("BucketKeys(2) = %+v/%v, want k1 and k3 in order", keys, ok)
	}
	mustTickClock(t, dict, 6)
	if got := dict.DueBuckets(); len(got) != 1 || got[0] != 2 {
		t.Fatalf("DueBuckets() = %+v, want bucket 2", got)
	}
	report := mustEvict(t, dict)
	if report != (impl.EvictReport{Evicted: 2, Buckets: 1, Residue: 0, BudgetLeft: 2, Generation: 6}) {
		t.Fatalf("Expire() = %+v, want the two due entries evicted", report)
	}
	if got := dict.EntryCount(); got != 1 {
		t.Fatalf("EntryCount() after the pass = %d, want 1", got)
	}
	if got := mustSetKey(t, dict, "k4", "v4", 12); got != (impl.SetReceipt{Key: "k4", ExpireAt: 12, Bucket: 4, Entries: 2, Revision: 4, Generation: 7}) {
		t.Fatalf("Set(k4, v4, 12) = %+v, want bucket 4 at revision 4", got)
	}
	if got := dict.EntryCount(); got != 2 {
		t.Fatalf("EntryCount() = %d, want 2", got)
	}
	if got := dict.BucketCount(); got != 2 {
		t.Fatalf("BucketCount() = %d, want 2", got)
	}
	stats := dict.Stats()
	if stats.Sets != 4 || stats.Evicted != 2 || stats.Evictions != 1 || stats.TickMoves != 1 || stats.Revision != 4 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want four sets and one eviction pass", stats)
	}
}

func TestSnapshotRoundTripKeepsEntries(t *testing.T) {
	cfg := testDictConfig()
	dict := newExpireDict(t, cfg)
	mustSetKey(t, dict, "k1", "v1", 6)
	mustSetKey(t, dict, "k2", "v2", 9)
	data, err := dict.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewExpireDict(cfg)
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 3 {
		t.Fatalf("Generation() after restore = %d, want 3", got)
	}
	if got := fresh.Revision(); got != 2 {
		t.Fatalf("Revision() after restore = %d, want 2", got)
	}
	if got := fresh.CurrentTick(); got != 0 {
		t.Fatalf("CurrentTick() after restore = %d, want 0", got)
	}
	if got := fresh.EntryCount(); got != 2 {
		t.Fatalf("EntryCount() after restore = %d, want 2", got)
	}
	if got := fresh.BucketCount(); got != 2 {
		t.Fatalf("BucketCount() after restore = %d, want 2", got)
	}
	keys := fresh.Keys()
	if len(keys) != 2 || keys[0] != "k1" || keys[1] != "k2" {
		t.Fatalf("Keys() after restore = %+v, want k1 and k2", keys)
	}
	for _, testCase := range []struct{ key, value string }{{"k1", "v1"}, {"k2", "v2"}} {
		value, ok := fresh.Get(testCase.key)
		if !ok || value != testCase.value {
			t.Fatalf("Get(%s) after restore = %q/%v, want %q", testCase.key, value, ok, testCase.value)
		}
	}
	if expireAt, ok := fresh.ExpireAt("k2"); !ok || expireAt != 9 {
		t.Fatalf("ExpireAt(k2) after restore = %d/%v, want 9", expireAt, ok)
	}
	stat := fresh.DictStat()
	wantStat := impl.DictStat{Entries: 2, Live: 2, Buckets: 2, Precision: 3, Revision: 2, Generation: 3}
	if stat != wantStat {
		t.Fatalf("DictStat() after restore = %+v, want %+v", stat, wantStat)
	}
	receipt := mustSetKey(t, fresh, "k3", "v3", 12)
	if receipt != (impl.SetReceipt{Key: "k3", ExpireAt: 12, Bucket: 4, Entries: 3, Revision: 3, Generation: 4}) {
		t.Fatalf("Set(k3, v3, 12) after restore = %+v, want bucket 4 at revision 3", receipt)
	}
	if err := fresh.Delete("k2"); err != nil {
		t.Fatalf("Delete(k2) after restore: %v", err)
	}
	mustTickClock(t, fresh, 6)
	report := mustEvict(t, fresh)
	if report != (impl.EvictReport{Evicted: 1, Buckets: 1, Residue: 0, BudgetLeft: 3, Generation: 7}) {
		t.Fatalf("Expire() after restore = %+v, want one evicted entry", report)
	}
	if got := fresh.EntryCount(); got != 1 {
		t.Fatalf("EntryCount() after the pass = %d, want 1", got)
	}
	if got := fresh.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7", got)
	}
	if got := fresh.Revision(); got != 4 {
		t.Fatalf("Revision() = %d, want 4", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	cfg := testDictConfig()
	dict := newExpireDict(t, cfg)
	mustSetKey(t, dict, "a", "a1", 6)
	mustSetKey(t, dict, "b", "b1", 9)
	good, err := dict.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-an-expire-dict-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := dict.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := dict.EntryCount(); got != 2 {
			t.Fatalf("EntryCount() after rejected payload %d = %d, want 2", i, got)
		}
		if got := dict.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", i, got)
		}
		if got := dict.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", i, got)
		}
	}
	receipt := mustSetKey(t, dict, "c", "c1", 12)
	if receipt != (impl.SetReceipt{Key: "c", ExpireAt: 12, Bucket: 4, Entries: 3, Revision: 3, Generation: 4}) {
		t.Fatalf("Set after rejected payloads = %+v, want the third entry at revision 3", receipt)
	}
	stats := dict.Stats()
	if stats.Rejected != 4 || stats.Sets != 3 || stats.Revision != 3 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want three sets and four rejections", stats)
	}
}

func TestParallelDistinctSets(t *testing.T) {
	cfg := testDictConfig()
	cfg.MaxKeys = 16
	dict := newExpireDict(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			key := fmt.Sprintf("k%d", worker)
			if _, err := dict.Set(key, "v", 12); err != nil {
				failures <- fmt.Errorf("Set(%s): %w", key, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel set: %v", err)
	}
	if got := dict.EntryCount(); got != workers {
		t.Fatalf("EntryCount() = %d, want %d", got, workers)
	}
	if got := dict.LiveCount(); got != workers {
		t.Fatalf("LiveCount() = %d, want %d", got, workers)
	}
	if got := dict.Revision(); got != workers {
		t.Fatalf("Revision() = %d, want %d", got, workers)
	}
	if got := dict.Generation(); got != workers+1 {
		t.Fatalf("Generation() = %d, want %d", got, workers+1)
	}
	if got := dict.BucketCount(); got != 1 {
		t.Fatalf("BucketCount() = %d, want 1", got)
	}
	keys := dict.Keys()
	if len(keys) != workers {
		t.Fatalf("Keys() = %+v, want %d keys", keys, workers)
	}
	for i := 0; i < workers; i++ {
		want := fmt.Sprintf("k%d", i)
		if keys[i] != want {
			t.Fatalf("Keys()[%d] = %q, want %q", i, keys[i], want)
		}
	}
	stats := dict.Stats()
	if stats.Sets != workers || stats.Rejected != 0 || stats.Entries != workers {
		t.Fatalf("Stats() = %+v, want %d accepted sets", stats, workers)
	}
}
