package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-cas-build-cache-01"
)

func testCacheConfig() impl.CacheConfig {
	return impl.CacheConfig{
		MaxBytes: 1024,
		MaxBlobs: 8,
	}
}

func putBlob(t *testing.T, c *impl.CASBuildCache, digest string, size int64) impl.Blob {
	t.Helper()
	blob, err := c.Put(impl.Blob{Digest: digest, MediaType: "application/octet-stream", Size: size})
	if err != nil {
		t.Fatalf("Put(%q, %d): %v", digest, size, err)
	}
	return blob
}

func pinHolder(t *testing.T, c *impl.CASBuildCache, digest, holder string) impl.Blob {
	t.Helper()
	blob, err := c.Pin(digest, holder)
	if err != nil {
		t.Fatalf("Pin(%q, %q): %v", digest, holder, err)
	}
	return blob
}

func marshalCacheSnapshot(t *testing.T, snap impl.CacheSnapshot) []byte {
	t.Helper()
	data, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	return data
}

func TestPutValidatesBlob(t *testing.T) {
	c := impl.NewCASBuildCache(testCacheConfig())
	cases := []impl.Blob{
		{Digest: "", Size: 10},
		{Digest: "blob-a", Size: 0},
		{Digest: "blob-b", Size: -5},
	}
	for _, blob := range cases {
		if _, err := c.Put(blob); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Put(%+v) error = %v, want ErrInvalidArgument", blob, err)
		}
	}
	if _, err := c.Put(impl.Blob{Digest: "blob-big", Size: 2048}); !errors.Is(err, impl.ErrCacheByteCeiling) {
		t.Fatalf("oversized Put error = %v, want ErrCacheByteCeiling", err)
	}
	stats := c.Stats()
	if stats.Blobs != 0 || stats.BytesUsed != 0 {
		t.Fatalf("stats after rejected puts = %+v, want an empty cache", stats)
	}
}

func TestPutDedupesDigestAndBytes(t *testing.T) {
	c := impl.NewCASBuildCache(testCacheConfig())
	first := putBlob(t, c, "blob-a", 100)
	second := putBlob(t, c, "blob-a", 100)
	if first.Digest != second.Digest || first.Size != second.Size {
		t.Fatalf("first = %+v second = %+v, want the same artifact", first, second)
	}
	stats := c.Stats()
	if stats.Blobs != 1 || stats.BytesUsed != 100 {
		t.Fatalf("stats after duplicate put = %+v, want one blob billed once", stats)
	}
	if _, err := c.Put(impl.Blob{Digest: "blob-a", Size: 200}); !errors.Is(err, impl.ErrArtifactSizeConflict) {
		t.Fatalf("conflicting put error = %v, want ErrArtifactSizeConflict", err)
	}
	if stats := c.Stats(); stats.BytesUsed != 100 || stats.Blobs != 1 {
		t.Fatalf("stats after conflicting put = %+v, want the original billing", stats)
	}
	stored, ok := c.Lookup("blob-a")
	if !ok || stored.Size != 100 {
		t.Fatalf("lookup = %+v/%v, want the original 100 byte artifact", stored, ok)
	}
	report, err := c.Verify()
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if report.Blobs != 1 || report.BytesUsed != 100 || !report.Consistent {
		t.Fatalf("verify = %+v, want one consistent 100 byte blob", report)
	}
}

func TestPutCountsResidentBytes(t *testing.T) {
	c := impl.NewCASBuildCache(testCacheConfig())
	putBlob(t, c, "blob-a", 60)
	putBlob(t, c, "blob-b", 40)
	stats := c.Stats()
	if stats.BytesUsed != 100 || stats.Blobs != 2 {
		t.Fatalf("stats after two puts = %+v, want 100 resident bytes across two blobs", stats)
	}
}

func TestSetBudgetStoresValue(t *testing.T) {
	c := impl.NewCASBuildCache(testCacheConfig())
	putBlob(t, c, "blob-a", 100)
	if err := c.SetBudget(200); err != nil {
		t.Fatalf("SetBudget(200): %v", err)
	}
	if c.Config().MaxBytes != 200 {
		t.Fatalf("config budget = %d, want 200", c.Config().MaxBytes)
	}
	if stats := c.Stats(); stats.Budget != 200 {
		t.Fatalf("stats budget = %d, want 200", stats.Budget)
	}
	if err := c.SetBudget(512); err != nil {
		t.Fatalf("SetBudget(512): %v", err)
	}
	if c.Config().MaxBytes != 512 || c.Stats().Budget != 512 {
		t.Fatalf("config budget = %d stats budget = %d, want 512", c.Config().MaxBytes, c.Stats().Budget)
	}
}

func TestGetReportsHitMissAndNotFound(t *testing.T) {
	c := impl.NewCASBuildCache(testCacheConfig())
	putBlob(t, c, "blob-a", 100)
	got, err := c.Get("blob-a")
	if err != nil {
		t.Fatalf("Get(blob-a): %v", err)
	}
	if got.Digest != "blob-a" || got.Size != 100 || got.Refs != 0 || got.Pinned {
		t.Fatalf("blob = %+v, want an unpinned 100 byte artifact", got)
	}
	if _, err := c.Get("blob-missing"); !errors.Is(err, impl.ErrNotFound) {
		t.Fatalf("Get(missing) error = %v, want ErrNotFound", err)
	}
	if _, err := c.Get("blob-a"); err != nil {
		t.Fatalf("second Get(blob-a): %v", err)
	}
	stats := c.Stats()
	if stats.Gets != 3 || stats.Hits != 2 || stats.Misses != 1 {
		t.Fatalf("stats = %+v, want three gets with two hits and one miss", stats)
	}
	if _, ok := c.Lookup("blob-missing"); ok {
		t.Fatal("lookup returned a blob that was never stored")
	}
}

func TestPinAddsHolderAndProtectsBlob(t *testing.T) {
	c := impl.NewCASBuildCache(testCacheConfig())
	putBlob(t, c, "blob-a", 100)
	first := pinHolder(t, c, "blob-a", "job-1")
	if first.Refs != 1 || !first.Pinned {
		t.Fatalf("first pin = %+v, want one reference and the pin flag", first)
	}
	second := pinHolder(t, c, "blob-a", "job-2")
	if second.Refs != 2 || !second.Pinned {
		t.Fatalf("second pin = %+v, want two references and the pin flag", second)
	}
	if _, err := c.Pin("blob-a", "job-1"); !errors.Is(err, impl.ErrHolderAlreadyPinned) {
		t.Fatalf("duplicate pin error = %v, want ErrHolderAlreadyPinned", err)
	}
	if _, err := c.Pin("blob-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty holder error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.Pin("blob-missing", "job-3"); !errors.Is(err, impl.ErrNotFound) {
		t.Fatalf("pin of missing blob error = %v, want ErrNotFound", err)
	}
	stored, ok := c.Lookup("blob-a")
	if !ok || stored.Refs != 2 || !stored.Pinned {
		t.Fatalf("lookup = %+v/%v, want the two holder leases", stored, ok)
	}
	if stats := c.Stats(); stats.Pins != 2 {
		t.Fatalf("pin count = %d, want 2", stats.Pins)
	}
}

func TestUnpinRemovesHolder(t *testing.T) {
	c := impl.NewCASBuildCache(testCacheConfig())
	putBlob(t, c, "blob-a", 20)
	pinHolder(t, c, "blob-a", "job-1")
	pinHolder(t, c, "blob-a", "job-2")
	if _, err := c.Unpin("blob-a", "job-1"); err != nil {
		t.Fatalf("Unpin(job-1): %v", err)
	}
	if _, err := c.Unpin("blob-a", "job-1"); !errors.Is(err, impl.ErrHolderNotPinned) {
		t.Fatalf("second Unpin(job-1) error = %v, want ErrHolderNotPinned", err)
	}
	if _, err := c.Unpin("blob-a", "job-2"); err != nil {
		t.Fatalf("Unpin(job-2): %v", err)
	}
	if _, err := c.Unpin("blob-a", "job-2"); !errors.Is(err, impl.ErrHolderNotPinned) {
		t.Fatalf("second Unpin(job-2) error = %v, want ErrHolderNotPinned", err)
	}
	if stats := c.Stats(); stats.Unpins != 2 {
		t.Fatalf("unpin count = %d, want 2", stats.Unpins)
	}
}

func TestGCOnlyRunsOnUnpinnedInput(t *testing.T) {
	c := impl.NewCASBuildCache(testCacheConfig())
	putBlob(t, c, "blob-a", 40)
	putBlob(t, c, "blob-b", 60)
	result, err := c.GC()
	if err != nil {
		t.Fatalf("GC: %v", err)
	}
	if len(result.Evicted) != 2 {
		t.Fatalf("evicted = %v, want both unpinned blobs", result.Evicted)
	}
	if result.FreedBytes != 100 || result.Remaining != 0 || result.Generation != 1 {
		t.Fatalf("gc result = %+v, want 100 freed bytes, none remaining and generation 1", result)
	}
	stats := c.Stats()
	if stats.Blobs != 0 || stats.BytesUsed != 0 {
		t.Fatalf("stats = %+v, want an empty cache after the sweep", stats)
	}
}

func TestGCRemovesUnreferenced(t *testing.T) {
	c := impl.NewCASBuildCache(testCacheConfig())
	putBlob(t, c, "blob-a", 100)
	if stored, ok := c.Lookup("blob-a"); !ok || stored.Size != 100 {
		t.Fatalf("lookup before GC = %+v/%v, want the stored blob", stored, ok)
	}
	first, err := c.GC()
	if err != nil {
		t.Fatalf("first GC: %v", err)
	}
	if len(first.Evicted) != 1 || first.Evicted[0] != "blob-a" || first.FreedBytes != 100 || first.Remaining != 0 {
		t.Fatalf("first gc = %+v, want the only blob evicted", first)
	}
	if first.Generation != 1 {
		t.Fatalf("first generation = %d, want 1", first.Generation)
	}
	if _, ok := c.Lookup("blob-a"); ok {
		t.Fatal("evicted blob is still visible")
	}
	stats := c.Stats()
	if stats.Blobs != 0 || stats.BytesUsed != 0 || stats.Evicted != 1 {
		t.Fatalf("stats after GC = %+v, want an empty cache", stats)
	}
	second, err := c.GC()
	if err != nil {
		t.Fatalf("second GC: %v", err)
	}
	if len(second.Evicted) != 0 || second.FreedBytes != 0 || second.Remaining != 0 || second.Generation != 2 {
		t.Fatalf("second gc = %+v, want an empty pass at generation 2", second)
	}
	if stats := c.Stats(); stats.GCs != 2 {
		t.Fatalf("gc count = %d, want 2", stats.GCs)
	}
}

func TestVerifyReportsAccounting(t *testing.T) {
	c := impl.NewCASBuildCache(testCacheConfig())
	putBlob(t, c, "blob-a", 100)
	putBlob(t, c, "blob-b", 60)
	pinHolder(t, c, "blob-a", "job-1")
	pinHolder(t, c, "blob-a", "job-2")
	report, err := c.Verify()
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if report.Blobs != 2 || report.BytesUsed != 160 || report.Pinned != 1 || report.Refs != 2 {
		t.Fatalf("verify = %+v, want two blobs, 160 bytes and two references", report)
	}
	if report.Budget != 1024 || report.Generation != 0 || !report.Consistent {
		t.Fatalf("verify = %+v, want a consistent cache at generation 0", report)
	}
}

func TestStatsCountsActivity(t *testing.T) {
	c := impl.NewCASBuildCache(testCacheConfig())
	putBlob(t, c, "blob-a", 10)
	putBlob(t, c, "blob-b", 20)
	if _, err := c.Get("blob-a"); err != nil {
		t.Fatalf("Get(blob-a): %v", err)
	}
	if _, err := c.Get("blob-missing"); !errors.Is(err, impl.ErrNotFound) {
		t.Fatalf("Get(missing) error = %v, want ErrNotFound", err)
	}
	pinHolder(t, c, "blob-a", "job-1")
	if _, err := c.Unpin("blob-a", "job-1"); err != nil {
		t.Fatalf("Unpin: %v", err)
	}
	if _, err := c.GC(); err != nil {
		t.Fatalf("GC: %v", err)
	}
	stats := c.Stats()
	if stats.Puts != 2 || stats.Gets != 2 || stats.Hits != 1 || stats.Misses != 1 {
		t.Fatalf("stats = %+v, want two puts, two gets, one hit and one miss", stats)
	}
	if stats.Pins != 1 || stats.Unpins != 1 || stats.GCs != 1 || stats.Evicted != 2 {
		t.Fatalf("stats = %+v, want one pin, one unpin, one GC and two evictions", stats)
	}
	if stats.Blobs != 0 || stats.Pinned != 0 || stats.BytesUsed != 0 || stats.Budget != 1024 {
		t.Fatalf("stats = %+v, want an empty 1024 byte cache", stats)
	}
}

func TestConcurrentPutAndGCDoNotPanic(t *testing.T) {
	c := impl.NewCASBuildCache(impl.CacheConfig{MaxBytes: 4096, MaxBlobs: 64})
	const writers = 8
	var wg sync.WaitGroup
	putErrs := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.Put(impl.Blob{Digest: "shared", Size: 10}); err != nil {
				putErrs <- err
			}
		}()
	}
	wg.Wait()
	close(putErrs)
	for err := range putErrs {
		t.Fatalf("concurrent Put(shared): %v", err)
	}
	andErrs := make(chan error, writers*2)
	for i := 0; i < writers; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := c.GC(); err != nil {
				andErrs <- err
			}
		}()
		go func(index int) {
			defer wg.Done()
			if _, err := c.Put(impl.Blob{Digest: fmt.Sprintf("tmp-%d", index), Size: 1}); err != nil {
				andErrs <- err
			}
		}(i)
	}
	wg.Wait()
	close(andErrs)
	for err := range andErrs {
		t.Fatalf("concurrent Put/GC: %v", err)
	}
	if _, err := c.GC(); err != nil {
		t.Fatalf("final GC: %v", err)
	}
	if _, err := c.Verify(); err != nil {
		t.Fatalf("Verify after concurrent sweep: %v", err)
	}
}

func TestCacheSnapshotRestoreRebuildsRefs(t *testing.T) {
	c := impl.NewCASBuildCache(testCacheConfig())
	putBlob(t, c, "blob-a", 100)
	putBlob(t, c, "blob-b", 50)
	pinHolder(t, c, "blob-a", "job-9")
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	restored := impl.NewCASBuildCache(impl.CacheConfig{MaxBytes: 2048, MaxBlobs: 16})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	pinned, ok := restored.Lookup("blob-a")
	if !ok || pinned.Refs != 1 || !pinned.Pinned || pinned.Size != 100 {
		t.Fatalf("restored blob-a = %+v/%v, want the 100 byte pinned artifact", pinned, ok)
	}
	unpinned, ok := restored.Lookup("blob-b")
	if !ok || unpinned.Refs != 0 || unpinned.Pinned || unpinned.Size != 50 {
		t.Fatalf("restored blob-b = %+v/%v, want the 50 byte unpinned artifact", unpinned, ok)
	}
	stats := restored.Stats()
	if stats.Blobs != 2 || stats.BytesUsed != 150 || stats.Budget != 1024 || stats.Pinned != 1 {
		t.Fatalf("restored stats = %+v, want the snapshotted budget and usage", stats)
	}
	if restored.Generation() <= c.Generation() {
		t.Fatalf("restored generation = %d, want it beyond the previous %d", restored.Generation(), c.Generation())
	}
	if _, err := restored.Get("blob-a"); err != nil {
		t.Fatalf("Get(blob-a) after restore: %v", err)
	}
	result, err := restored.GC()
	if err != nil {
		t.Fatalf("GC after restore: %v", err)
	}
	if len(result.Evicted) != 1 || result.Evicted[0] != "blob-b" {
		t.Fatalf("evicted = %v, want only the unpinned artifact", result.Evicted)
	}
	if _, err := restored.Get("blob-a"); err != nil {
		t.Fatalf("pinned artifact after GC: %v", err)
	}
	if _, err := restored.Get("blob-b"); !errors.Is(err, impl.ErrNotFound) {
		t.Fatalf("Get(blob-b) after GC error = %v, want ErrNotFound", err)
	}
	report, err := restored.Verify()
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !report.Consistent || report.BytesUsed != 100 || report.Refs != 1 || report.Pinned != 1 {
		t.Fatalf("verify = %+v, want only the pinned 100 byte blob", report)
	}
}

func TestCacheRestoreRejectsUnreadableSnapshot(t *testing.T) {
	c := impl.NewCASBuildCache(testCacheConfig())
	putBlob(t, c, "blob-a", 10)
	if err := c.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := c.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt snapshot error = %v, want ErrBadSnapshot", err)
	}
	unknownVersion := marshalCacheSnapshot(t, impl.CacheSnapshot{Version: 2, Budget: 1024})
	if err := c.Restore(unknownVersion); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("unknown version error = %v, want ErrBadSnapshot", err)
	}
	emptyBudget := marshalCacheSnapshot(t, impl.CacheSnapshot{Version: 1, Generation: 1, Budget: 0})
	if err := c.Restore(emptyBudget); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("empty budget error = %v, want ErrBadSnapshot", err)
	}
	if _, err := c.Get("blob-a"); err != nil {
		t.Fatalf("Get after rejected restores: %v", err)
	}
	if stats := c.Stats(); stats.BytesUsed != 10 || stats.Blobs != 1 {
		t.Fatalf("stats after rejected restores = %+v, want the original blob", stats)
	}
}

func TestRestoreRejectsTruncatedSnapshot(t *testing.T) {
	base := impl.CacheSnapshot{
		Version:    1,
		Generation: 1,
		Budget:     1024,
		ByteUsed:   20,
		Blobs: []impl.BlobSnapshotEntry{{
			Digest:    "blob-a",
			MediaType: "application/octet-stream",
			Size:      20,
		}},
	}
	data := marshalCacheSnapshot(t, base)
	c := impl.NewCASBuildCache(testCacheConfig())
	if err := c.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("half snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := c.Restore(data[:len(data)-1]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("snapshot missing its last byte error = %v, want ErrBadSnapshot", err)
	}
	if err := c.Restore([]byte(`{"version":1,"blobs":[`)); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("unterminated snapshot error = %v, want ErrBadSnapshot", err)
	}
}
