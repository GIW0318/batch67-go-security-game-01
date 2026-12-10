package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-lsm-manifest-swap"
)

func testManifestConfig() impl.ManifestConfig {
	return impl.ManifestConfig{
		Levels:        3,
		MaxKeys:       4,
		MaxManifests:  4,
		MaxHandles:    2,
		CompactBudget: 4,
		MaxValueLen:   16,
	}
}

func newManifestStore(t *testing.T, cfg impl.ManifestConfig) *impl.LayeredManifestStore {
	t.Helper()
	store := impl.NewLayeredManifestStore(cfg)
	if store == nil {
		t.Fatal("NewLayeredManifestStore returned nil")
	}
	return store
}

func mustPutKey(t *testing.T, store *impl.LayeredManifestStore, key, value string) impl.PutReport {
	t.Helper()
	report, err := store.Put(key, value)
	if err != nil {
		t.Fatalf("Put(%q, %q): %v", key, value, err)
	}
	return report
}

func mustFlushStore(t *testing.T, store *impl.LayeredManifestStore) impl.FlushReport {
	t.Helper()
	report, err := store.Flush()
	if err != nil {
		t.Fatalf("Flush: %v", err)
	}
	return report
}

func TestNewManifestStoreStartsEmpty(t *testing.T) {
	cfg := testManifestConfig()
	store := newManifestStore(t, cfg)
	if got := store.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := store.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := store.ManifestNo(); got != 1 {
		t.Fatalf("ManifestNo() = %d, want 1", got)
	}
	if got := store.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0", got)
	}
	if got := store.Pending(); got != 0 {
		t.Fatalf("Pending() = %d, want 0", got)
	}
	if got := store.Keys(); len(got) != 0 {
		t.Fatalf("Keys() = %+v, want none", got)
	}
	if got := store.FileView(); len(got) != 0 {
		t.Fatalf("FileView() = %+v, want none", got)
	}
	for level := 0; level < cfg.Levels; level++ {
		if got := store.LevelFiles(level); len(got) != 0 {
			t.Fatalf("LevelFiles(%d) = %+v, want none", level, got)
		}
	}
	if _, ok := store.FileOf("key-a"); ok {
		t.Fatal("FileOf reported a file that was never written")
	}
	if _, ok := store.Get("key-a"); ok {
		t.Fatal("Get reported a value that was never written")
	}
	stats := store.Stats()
	if stats.Keys != 0 || stats.Memtable != 0 || stats.Files != 0 || stats.Levels != cfg.Levels || stats.Manifest != 1 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty store at manifest 1", stats)
	}
	history := store.ManifestView()
	if len(history) != 1 || history[0].Manifest != 1 || history[0].Generation != 1 {
		t.Fatalf("ManifestView() = %+v, want the initial manifest version", history)
	}
	first := mustPutKey(t, store, "key-a", "v1")
	if first.Key != "key-a" || first.Level != 0 || first.Bytes != 2 || first.Revision != 1 {
		t.Fatalf("Put = %+v, want two bytes at level 0 and revision 1", first)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testManifestConfig()
	store := newManifestStore(t, cfg)
	wider := impl.ManifestConfig{
		Levels:        4,
		MaxKeys:       8,
		MaxManifests:  6,
		MaxHandles:    4,
		CompactBudget: 8,
		MaxValueLen:   32,
	}
	if err := store.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := store.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := store.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := store.ManifestNo(); got != 1 {
		t.Fatalf("ManifestNo() = %d, want the manifest version untouched by Configure", got)
	}
	report := mustPutKey(t, store, "key-a", "abc")
	if report.Bytes != 3 || report.Revision != 1 || report.Generation != 2 {
		t.Fatalf("Put = %+v, want three bytes at revision 1 and generation 2", report)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testManifestConfig()
	store := newManifestStore(t, cfg)
	cases := []struct {
		name string
		cfg  impl.ManifestConfig
	}{
		{"zero levels", impl.ManifestConfig{Levels: 0, MaxKeys: 2, MaxManifests: 2, MaxHandles: 1, CompactBudget: 1, MaxValueLen: 8}},
		{"single level", impl.ManifestConfig{Levels: 1, MaxKeys: 2, MaxManifests: 2, MaxHandles: 1, CompactBudget: 1, MaxValueLen: 8}},
		{"zero keys", impl.ManifestConfig{Levels: 2, MaxKeys: 0, MaxManifests: 2, MaxHandles: 1, CompactBudget: 1, MaxValueLen: 8}},
		{"zero manifests", impl.ManifestConfig{Levels: 2, MaxKeys: 2, MaxManifests: 0, MaxHandles: 1, CompactBudget: 1, MaxValueLen: 8}},
		{"zero handles", impl.ManifestConfig{Levels: 2, MaxKeys: 2, MaxManifests: 2, MaxHandles: 0, CompactBudget: 1, MaxValueLen: 8}},
		{"zero budget", impl.ManifestConfig{Levels: 2, MaxKeys: 2, MaxManifests: 2, MaxHandles: 1, CompactBudget: 0, MaxValueLen: 8}},
		{"zero value limit", impl.ManifestConfig{Levels: 2, MaxKeys: 2, MaxManifests: 2, MaxHandles: 1, CompactBudget: 1, MaxValueLen: 0}},
	}
	for _, testCase := range cases {
		if err := store.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := store.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := store.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := store.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := store.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestPutAndGetAcrossMemtable(t *testing.T) {
	store := newManifestStore(t, testManifestConfig())
	first := mustPutKey(t, store, "key-a", "v1")
	if first.Key != "key-a" || first.Level != 0 || first.File != 0 || first.Bytes != 2 || first.Revision != 1 {
		t.Fatalf("first Put = %+v, want two bytes in the memtable at revision 1", first)
	}
	second := mustPutKey(t, store, "key-b", "v2")
	if second.Revision != 2 || second.Bytes != 2 {
		t.Fatalf("second Put = %+v, want revision 2", second)
	}
	third := mustPutKey(t, store, "key-a", "v1b")
	if third.Revision != 3 || third.Bytes != 3 {
		t.Fatalf("overwriting Put = %+v, want three bytes at revision 3", third)
	}
	if value, ok := store.Get("key-a"); !ok || value != "v1b" {
		t.Fatalf("Get(key-a) = %q/%v, want %q", value, ok, "v1b")
	}
	if value, ok := store.Get("key-b"); !ok || value != "v2" {
		t.Fatalf("Get(key-b) = %q/%v, want %q", value, ok, "v2")
	}
	if _, ok := store.Get("key-c"); ok {
		t.Fatal("Get(key-c) reported a value that was never written")
	}
	if got := store.Keys(); len(got) != 2 || got[0] != "key-a" || got[1] != "key-b" {
		t.Fatalf("Keys() = %+v, want [key-a key-b]", got)
	}
	stats := store.Stats()
	if stats.Keys != 2 || stats.Memtable != 2 || stats.Puts != 3 || stats.Revision != 3 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want three writes into two keys", stats)
	}
}

func TestFlushMovesMemtableToFile(t *testing.T) {
	store := newManifestStore(t, testManifestConfig())
	mustPutKey(t, store, "key-a", "v1")
	mustPutKey(t, store, "key-b", "v2")
	report := mustFlushStore(t, store)
	if report.File != 1 || report.Level != 0 || report.Keys != 2 || report.Bytes != 4 {
		t.Fatalf("Flush = %+v, want two keys in the first level zero file", report)
	}
	if report.Manifest != 2 || report.Generation != 2 {
		t.Fatalf("Flush = %+v, want manifest 2 at generation 2", report)
	}
	if got := store.Pending(); got != 0 {
		t.Fatalf("Pending() = %d, want an empty memtable", got)
	}
	if value, ok := store.Get("key-a"); !ok || value != "v1" {
		t.Fatalf("Get(key-a) after the flush = %q/%v, want %q", value, ok, "v1")
	}
	files := store.FileView()
	if len(files) != 1 || files[0].ID != 1 || files[0].Level != 0 || files[0].Keys != 2 || files[0].Bytes != 4 || files[0].Manifest != 2 {
		t.Fatalf("FileView() = %+v, want one level zero file with two keys", files)
	}
	stats := store.Stats()
	if stats.Files != 1 || stats.Flushes != 1 || stats.Memtable != 0 || stats.Manifest != 2 {
		t.Fatalf("Stats() = %+v, want one flush", stats)
	}
	empty := mustFlushStore(t, store)
	if empty.Keys != 0 || empty.File != 0 || empty.Manifest != 2 || empty.Generation != 2 {
		t.Fatalf("empty Flush = %+v, want no change", empty)
	}
	if got := store.Stats().Flushes; got != 1 {
		t.Fatalf("Stats().Flushes = %d, want 1", got)
	}
}

func TestCompactMergesLevelZeroFiles(t *testing.T) {
	store := newManifestStore(t, testManifestConfig())
	mustPutKey(t, store, "key-a", "v1")
	mustPutKey(t, store, "key-b", "v2")
	if report := mustFlushStore(t, store); report.Manifest != 2 {
		t.Fatalf("first Flush manifest = %d, want 2", report.Manifest)
	}
	mustPutKey(t, store, "key-c", "v3")
	mustPutKey(t, store, "key-d", "v4")
	if report := mustFlushStore(t, store); report.Manifest != 3 {
		t.Fatalf("second Flush manifest = %d, want 3", report.Manifest)
	}
	report, err := store.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.Level != 0 || report.Target != 1 || report.Moved != 2 || report.FilesBefore != 2 || report.FilesAfter != 1 {
		t.Fatalf("Compact = %+v, want two level zero files merged into one level one file", report)
	}
	if report.Keys != 4 || report.Manifest != 4 || report.BudgetLeft != 2 || report.Generation != 3 {
		t.Fatalf("Compact = %+v, want four keys at manifest 4 and generation 3", report)
	}
	if got := store.LevelFiles(0); len(got) != 0 {
		t.Fatalf("LevelFiles(0) = %+v, want none after the compaction", got)
	}
	merged := store.LevelFiles(1)
	if len(merged) != 1 || merged[0].Keys != 4 || merged[0].ID != 3 {
		t.Fatalf("LevelFiles(1) = %+v, want one merged file with four keys", merged)
	}
	for key, want := range map[string]string{"key-a": "v1", "key-b": "v2", "key-c": "v3", "key-d": "v4"} {
		if value, ok := store.Get(key); !ok || value != want {
			t.Fatalf("Get(%s) after the compaction = %q/%v, want %q", key, value, ok, want)
		}
	}
	parity, err := store.Verify()
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !parity.Consistent || parity.Manifest != 4 || parity.Files != 1 || parity.Keys != 4 {
		t.Fatalf("Verify() = %+v, want a consistent manifest 4 with four keys", parity)
	}
	if len(parity.Levels) != 3 || parity.Levels[0] != 0 || parity.Levels[1] != 1 || parity.Levels[2] != 0 {
		t.Fatalf("Verify().Levels = %+v, want [0 1 0]", parity.Levels)
	}
	if got := store.Stats().Compactions; got != 1 {
		t.Fatalf("Stats().Compactions = %d, want 1", got)
	}
}

func TestCaptureManifestAndWriteThrough(t *testing.T) {
	store := newManifestStore(t, testManifestConfig())
	mustPutKey(t, store, "key-a", "v1")
	handle, err := store.CaptureManifest()
	if err != nil {
		t.Fatalf("CaptureManifest: %v", err)
	}
	if handle.ID == "" || handle.Manifest != 1 || handle.Level != 0 || handle.Revision != 1 {
		t.Fatalf("CaptureManifest = %+v, want a handle on manifest 1", handle)
	}
	report, err := store.WriteThrough(handle, "key-b", "v2")
	if err != nil {
		t.Fatalf("WriteThrough: %v", err)
	}
	if report.Key != "key-b" || report.Level != 0 || report.Bytes != 2 || report.Revision != 2 || report.Generation != 1 {
		t.Fatalf("WriteThrough = %+v, want two bytes at revision 2", report)
	}
	if value, ok := store.Get("key-b"); !ok || value != "v2" {
		t.Fatalf("Get(key-b) = %q/%v, want %q", value, ok, "v2")
	}
	if err := store.ReleaseManifest(handle); !errors.Is(err, impl.ErrManifestMissing) {
		t.Fatalf("ReleaseManifest after a commit = %v, want ErrManifestMissing", err)
	}
	again, err := store.CaptureManifest()
	if err != nil {
		t.Fatalf("second CaptureManifest: %v", err)
	}
	if err := store.ReleaseManifest(again); err != nil {
		t.Fatalf("ReleaseManifest: %v", err)
	}
	if _, err := store.WriteThrough(again, "key-c", "v3"); !errors.Is(err, impl.ErrManifestMissing) {
		t.Fatalf("WriteThrough after a release = %v, want ErrManifestMissing", err)
	}
}

func TestPutRejectsBadInput(t *testing.T) {
	cfg := testManifestConfig()
	store := newManifestStore(t, cfg)
	if _, err := store.Put("", "v"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Put with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, err := store.Put("key-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Put with an empty value = %v, want ErrInvalidArgument", err)
	}
	if _, err := store.Put("key-a", "0123456789012345678"); !errors.Is(err, impl.ErrValueTooLarge) {
		t.Fatalf("Put above the value limit = %v, want ErrValueTooLarge", err)
	}
	for i := 0; i < cfg.MaxKeys; i++ {
		mustPutKey(t, store, fmt.Sprintf("fill-%d", i), "v")
	}
	if _, err := store.Put("overflow", "v"); !errors.Is(err, impl.ErrMemtableFull) {
		t.Fatalf("Put into a full memtable = %v, want ErrMemtableFull", err)
	}
	if got := store.Stats().Rejected; got != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", got)
	}
	if got := store.Revision(); got != uint64(cfg.MaxKeys) {
		t.Fatalf("Revision() = %d, want only the accepted writes", got)
	}
	if got := store.Keys(); len(got) != cfg.MaxKeys {
		t.Fatalf("Keys() = %+v, want %d keys", got, cfg.MaxKeys)
	}
}

func TestWriteThroughRejectsUnknownHandle(t *testing.T) {
	store := newManifestStore(t, testManifestConfig())
	if _, err := store.WriteThrough(impl.ManifestHandle{ID: "ghost"}, "key-a", "v"); !errors.Is(err, impl.ErrManifestMissing) {
		t.Fatalf("WriteThrough with an unknown handle = %v, want ErrManifestMissing", err)
	}
	if err := store.ReleaseManifest(impl.ManifestHandle{ID: "ghost"}); !errors.Is(err, impl.ErrManifestMissing) {
		t.Fatalf("ReleaseManifest with an unknown handle = %v, want ErrManifestMissing", err)
	}
	handle, err := store.CaptureManifest()
	if err != nil {
		t.Fatalf("CaptureManifest: %v", err)
	}
	if err := store.ReleaseManifest(handle); err != nil {
		t.Fatalf("ReleaseManifest: %v", err)
	}
	if _, err := store.WriteThrough(handle, "key-a", "v"); !errors.Is(err, impl.ErrManifestMissing) {
		t.Fatalf("WriteThrough after a release = %v, want ErrManifestMissing", err)
	}
	if got := store.Stats().Rejected; got != 3 {
		t.Fatalf("Stats().Rejected = %d, want 3", got)
	}
	if got := store.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want no accepted writes", got)
	}
}

func TestFlushWithoutPendingChanges(t *testing.T) {
	store := newManifestStore(t, testManifestConfig())
	empty := mustFlushStore(t, store)
	if empty.Keys != 0 || empty.File != 0 || empty.Manifest != 1 || empty.Generation != 1 {
		t.Fatalf("empty Flush = %+v, want no change", empty)
	}
	mustPutKey(t, store, "key-a", "v1")
	report := mustFlushStore(t, store)
	if report.Keys != 1 || report.Manifest != 2 || report.Generation != 2 {
		t.Fatalf("Flush = %+v, want one key at manifest 2", report)
	}
	again := mustFlushStore(t, store)
	if again.Keys != 0 || again.Manifest != 2 || again.Generation != 2 {
		t.Fatalf("second empty Flush = %+v, want no change at manifest 2", again)
	}
	if got := store.Stats().Flushes; got != 1 {
		t.Fatalf("Stats().Flushes = %d, want 1", got)
	}
	if got := store.FileView(); len(got) != 1 || got[0].Keys != 1 {
		t.Fatalf("FileView() = %+v, want one file with one key", got)
	}
}

func TestMemtableQuota(t *testing.T) {
	cfg := testManifestConfig()
	cfg.MaxKeys = 2
	store := newManifestStore(t, cfg)
	mustPutKey(t, store, "key-a", "v1")
	mustPutKey(t, store, "key-b", "v2")
	if _, err := store.Put("key-c", "v3"); !errors.Is(err, impl.ErrMemtableFull) {
		t.Fatalf("Put beyond the memtable quota = %v, want ErrMemtableFull", err)
	}
	overwritten := mustPutKey(t, store, "key-a", "v1b")
	if overwritten.Revision != 3 || overwritten.Bytes != 3 {
		t.Fatalf("overwriting Put = %+v, want revision 3", overwritten)
	}
	if report := mustFlushStore(t, store); report.Keys != 2 {
		t.Fatalf("Flush = %+v, want two keys", report)
	}
	reopened := mustPutKey(t, store, "key-c", "v3")
	if reopened.Revision != 4 || reopened.Level != 0 {
		t.Fatalf("Put after the flush = %+v, want a fresh memtable entry at revision 4", reopened)
	}
	stats := store.Stats()
	if stats.Rejected != 1 || stats.Puts != 4 || stats.Memtable != 1 {
		t.Fatalf("Stats() = %+v, want four accepted writes and one rejection", stats)
	}
}

func TestManifestRetentionQuota(t *testing.T) {
	cfg := testManifestConfig()
	cfg.MaxManifests = 2
	store := newManifestStore(t, cfg)
	for i := 0; i < 4; i++ {
		mustPutKey(t, store, fmt.Sprintf("key-%d", i), "v")
		mustFlushStore(t, store)
	}
	if got := store.ManifestNo(); got != 5 {
		t.Fatalf("ManifestNo() = %d, want 5 after four flushes", got)
	}
	history := store.ManifestView()
	if len(history) != 2 {
		t.Fatalf("ManifestView() = %+v, want the two newest versions", history)
	}
	if history[0].Manifest != 4 || history[0].Files != 3 || history[1].Manifest != 5 || history[1].Files != 4 {
		t.Fatalf("ManifestView() = %+v, want manifestations 4 and 5 with 3 and 4 files", history)
	}
	if got := store.Stats().Manifest; got != 5 {
		t.Fatalf("Stats().Manifest = %d, want 5", got)
	}
	if got := store.FileView(); len(got) != 4 {
		t.Fatalf("FileView() = %+v, want four files", got)
	}
}

func TestSnapshotRoundTripKeepsManifest(t *testing.T) {
	cfg := testManifestConfig()
	store := newManifestStore(t, cfg)
	mustPutKey(t, store, "key-a", "v1")
	mustPutKey(t, store, "key-b", "v2")
	mustFlushStore(t, store)
	mustPutKey(t, store, "key-c", "v3")
	if _, err := store.Compact(); err != nil {
		t.Fatalf("Compact: %v", err)
	}
	data, err := store.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewLayeredManifestStore(impl.ManifestConfig{
		Levels:        2,
		MaxKeys:       1,
		MaxManifests:  1,
		MaxHandles:    1,
		CompactBudget: 1,
		MaxValueLen:   4,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.ManifestNo(); got != 3 {
		t.Fatalf("ManifestNo() after restore = %d, want 3", got)
	}
	if got := fresh.Generation(); got != 3 {
		t.Fatalf("Generation() after restore = %d, want 3", got)
	}
	if got := fresh.Pending(); got != 1 {
		t.Fatalf("Pending() after restore = %d, want the unflushed key", got)
	}
	if got := fresh.Keys(); len(got) != 3 || got[0] != "key-a" || got[1] != "key-b" || got[2] != "key-c" {
		t.Fatalf("Keys() after restore = %+v, want three keys", got)
	}
	for key, want := range map[string]string{"key-a": "v1", "key-b": "v2", "key-c": "v3"} {
		if value, ok := fresh.Get(key); !ok || value != want {
			t.Fatalf("Get(%s) after restore = %q/%v, want %q", key, value, ok, want)
		}
	}
	if got := fresh.FileView(); len(got) != 1 || got[0].Level != 1 || got[0].Keys != 2 {
		t.Fatalf("FileView() after restore = %+v, want the compacted level one file", got)
	}
	if got := fresh.ManifestView(); len(got) != 3 {
		t.Fatalf("ManifestView() after restore = %+v, want three versions", got)
	}
	continued := mustPutKey(t, fresh, "key-d", "v4")
	if continued.Revision != 4 || continued.Level != 0 {
		t.Fatalf("Put after restore = %+v, want revision 4", continued)
	}
	flushed := mustFlushStore(t, fresh)
	if flushed.Manifest != 4 || flushed.Generation != 4 || flushed.Keys != 2 {
		t.Fatalf("Flush after restore = %+v, want manifest 4 at generation 4", flushed)
	}
	if value, ok := fresh.Get("key-d"); !ok || value != "v4" {
		t.Fatalf("Get(key-d) after restore = %q/%v, want %q", value, ok, "v4")
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	store := newManifestStore(t, testManifestConfig())
	mustPutKey(t, store, "key-a", "v1")
	mustFlushStore(t, store)
	good, err := store.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-manifest-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := store.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if value, ok := store.Get("key-a"); !ok || value != "v1" {
			t.Fatalf("Get(key-a) after rejected payload %d = %q/%v, want v1", i, value, ok)
		}
		if got := store.ManifestNo(); got != 2 {
			t.Fatalf("ManifestNo() after rejected payload %d = %d, want 2", i, got)
		}
		if got := store.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
	}
	report := mustPutKey(t, store, "key-b", "v2")
	if report.Revision != 2 {
		t.Fatalf("Put after rejected payloads = %+v, want revision 2", report)
	}
	if flushed := mustFlushStore(t, store); flushed.Manifest != 3 {
		t.Fatalf("Flush after rejected payloads = %+v, want manifest 3", flushed)
	}
}

func TestParallelPutsToSeparateKeys(t *testing.T) {
	cfg := testManifestConfig()
	cfg.MaxKeys = 8
	store := newManifestStore(t, cfg)
	const writers = 6
	var wg sync.WaitGroup
	failures := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			key := fmt.Sprintf("key-%d", index)
			value := fmt.Sprintf("value-%d", index)
			if _, err := store.Put(key, value); err != nil {
				failures <- fmt.Errorf("Put(%s): %w", key, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel put: %v", err)
	}
	for i := 0; i < writers; i++ {
		key := fmt.Sprintf("key-%d", i)
		want := fmt.Sprintf("value-%d", i)
		if value, ok := store.Get(key); !ok || value != want {
			t.Fatalf("Get(%s) = %q/%v, want %q", key, value, ok, want)
		}
	}
	report := mustFlushStore(t, store)
	if report.Keys != writers || report.Manifest != 2 {
		t.Fatalf("Flush = %+v, want %d keys at manifest 2", report, writers)
	}
	if got := store.Keys(); len(got) != writers {
		t.Fatalf("Keys() = %+v, want %d keys", got, writers)
	}
	stats := store.Stats()
	if stats.Puts != int64(writers) || stats.Keys != writers || stats.Revision != uint64(writers) {
		t.Fatalf("Stats() = %+v, want %d independent writes", stats, writers)
	}
}
