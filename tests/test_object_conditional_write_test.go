package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-object-conditional-write"
)

func testConditionalConfig() impl.ConditionalConfig {
	return impl.ConditionalConfig{MaxObjects: 4, MaxVersions: 4, MaxBytes: 1024}
}

func mustCreateObject(t *testing.T, s *impl.ConditionalStore, key, payload, etag string) impl.WriteResult {
	t.Helper()
	result, err := s.Create(key, payload, etag)
	if err != nil {
		t.Fatalf("Create(%q) failed: %v", key, err)
	}
	return result
}

func mustPutObject(t *testing.T, s *impl.ConditionalStore, key string, expected int, payload, etag string) impl.WriteResult {
	t.Helper()
	result, err := s.Put(key, expected, payload, etag)
	if err != nil {
		t.Fatalf("Put(%q, %d) failed: %v", key, expected, err)
	}
	return result
}

func TestNewStoreStartsEmpty(t *testing.T) {
	s := impl.NewConditionalStore(testConditionalConfig())
	result := mustCreateObject(t, s, "doc-1", "hello", "etag-1")
	if result.Key != "doc-1" || result.Version != 1 || !result.Created || result.Deleted {
		t.Fatalf("result = %+v, want the first version", result)
	}
	if stats := s.Stats(); stats.Objects != 1 || stats.Active != 1 || stats.Writes != 1 {
		t.Fatalf("stats = %+v, want one active object", stats)
	}
}

func TestConfigureReplacesConditionalLimits(t *testing.T) {
	s := impl.NewConditionalStore(testConditionalConfig())
	cfg := impl.ConditionalConfig{MaxObjects: 8, MaxVersions: 6, MaxBytes: 2048}
	if err := s.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := s.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	mustCreateObject(t, s, "doc-cfg", "value", "etag")
}

func TestConfigureRejectsInvalidLimits(t *testing.T) {
	s := impl.NewConditionalStore(testConditionalConfig())
	cases := []impl.ConditionalConfig{
		{MaxObjects: 0, MaxVersions: 2, MaxBytes: 8},
		{MaxObjects: 2, MaxVersions: 0, MaxBytes: 8},
		{MaxObjects: 2, MaxVersions: 2, MaxBytes: 0},
	}
	for i, cfg := range cases {
		if err := s.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d error = %v, want ErrInvalidArgument", i, err)
		}
	}
}

func TestCreateStoresFirstVersion(t *testing.T) {
	s := impl.NewConditionalStore(testConditionalConfig())
	mustCreateObject(t, s, "doc-2", "alpha", "etag-a")
	object, ok := s.Get("doc-2")
	if !ok || object.Version != 1 || object.Bytes != 5 || object.ETag != "etag-a" || object.State != impl.ObjectActive {
		t.Fatalf("object = %+v/%v, want the first active version", object, ok)
	}
	if got := s.Head("doc-2"); got != 1 {
		t.Fatalf("Head = %d, want 1", got)
	}
	if got := s.ETag("doc-2"); got != "etag-a" {
		t.Fatalf("ETag = %q, want etag-a", got)
	}
}

func TestPutComparesVersionAndAdvances(t *testing.T) {
	s := impl.NewConditionalStore(testConditionalConfig())
	mustCreateObject(t, s, "doc-3", "one", "etag-1")
	result := mustPutObject(t, s, "doc-3", 1, "second", "etag-2")
	if result.Version != 2 || result.Previous != 1 || result.Created || result.Deleted {
		t.Fatalf("result = %+v, want version 2 after version 1", result)
	}
	object, ok := s.Get("doc-3")
	if !ok || object.Version != 2 || object.Bytes != 6 || object.ETag != "etag-2" {
		t.Fatalf("object = %+v/%v, want the second version", object, ok)
	}
	if versions := s.Versions("doc-3"); len(versions) != 2 || versions[1].Version != 2 {
		t.Fatalf("Versions = %+v, want both versions", versions)
	}
	if version, ok := s.VersionAt("doc-3", 1); !ok || version.ETag != "etag-1" {
		t.Fatalf("version 1 = %+v/%v, want the retained first version", version, ok)
	}
}

func TestDeleteUsesVersionPrecondition(t *testing.T) {
	s := impl.NewConditionalStore(testConditionalConfig())
	mustCreateObject(t, s, "doc-4", "value", "etag")
	result, err := s.Delete("doc-4", 1)
	if err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if result.Version != 2 || !result.Deleted || result.Previous != 1 {
		t.Fatalf("result = %+v, want version 2 deleted", result)
	}
	if _, ok := s.Get("doc-4"); ok {
		t.Fatalf("Get after delete = true, want false")
	}
	if got := s.Stats().Deleted; got != 1 {
		t.Fatalf("Deleted = %d, want 1", got)
	}
}

func TestPutRejectsStaleVersion(t *testing.T) {
	s := impl.NewConditionalStore(testConditionalConfig())
	mustCreateObject(t, s, "doc-5", "one", "etag-1")
	mustPutObject(t, s, "doc-5", 1, "two", "etag-2")
	if _, err := s.Put("doc-5", 1, "stale", "etag-3"); !errors.Is(err, impl.ErrVersionMismatch) {
		t.Fatalf("stale put error = %v, want ErrVersionMismatch", err)
	}
	if got := s.Head("doc-5"); got != 2 {
		t.Fatalf("Head = %d, want 2", got)
	}
	if got := s.ETag("doc-5"); got != "etag-2" {
		t.Fatalf("ETag = %q, want the original second version", got)
	}
}

func TestPutRejectsDeletedObject(t *testing.T) {
	s := impl.NewConditionalStore(testConditionalConfig())
	mustCreateObject(t, s, "doc-6", "value", "etag")
	if _, err := s.Delete("doc-6", 1); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, err := s.Put("doc-6", 2, "revive", "etag-2"); !errors.Is(err, impl.ErrObjectDeleted) {
		t.Fatalf("deleted put error = %v, want ErrObjectDeleted", err)
	}
	if _, err := s.Delete("doc-6", 2); !errors.Is(err, impl.ErrObjectDeleted) {
		t.Fatalf("second delete error = %v, want ErrObjectDeleted", err)
	}
}

func TestCreateRejectsDuplicateKey(t *testing.T) {
	s := impl.NewConditionalStore(testConditionalConfig())
	mustCreateObject(t, s, "doc-7", "one", "etag-1")
	if _, err := s.Create("doc-7", "two", "etag-2"); !errors.Is(err, impl.ErrObjectExists) {
		t.Fatalf("duplicate create error = %v, want ErrObjectExists", err)
	}
	if got := s.Stats().Objects; got != 1 {
		t.Fatalf("Objects = %d, want 1", got)
	}
}

func TestUnknownObjectRejected(t *testing.T) {
	s := impl.NewConditionalStore(testConditionalConfig())
	if _, err := s.Put("missing", 1, "value", "etag"); !errors.Is(err, impl.ErrObjectNotFound) {
		t.Fatalf("unknown put error = %v, want ErrObjectNotFound", err)
	}
	if _, err := s.Delete("missing", 1); !errors.Is(err, impl.ErrObjectNotFound) {
		t.Fatalf("unknown delete error = %v, want ErrObjectNotFound", err)
	}
	if _, ok := s.Get("missing"); ok {
		t.Fatalf("Get(missing) = true, want false")
	}
}

func TestObjectCapEnforced(t *testing.T) {
	cfg := testConditionalConfig()
	cfg.MaxObjects = 2
	s := impl.NewConditionalStore(cfg)
	mustCreateObject(t, s, "cap-1", "a", "e1")
	mustCreateObject(t, s, "cap-2", "b", "e2")
	if _, err := s.Create("cap-3", "c", "e3"); !errors.Is(err, impl.ErrObjectCap) {
		t.Fatalf("object cap error = %v, want ErrObjectCap", err)
	}
	if got := s.ObjectCount(); got != 2 {
		t.Fatalf("ObjectCount = %d, want 2", got)
	}
}

func TestVersionAndByteCapsEnforced(t *testing.T) {
	cfg := testConditionalConfig()
	cfg.MaxVersions = 2
	s := impl.NewConditionalStore(cfg)
	mustCreateObject(t, s, "v-1", "one", "e1")
	mustPutObject(t, s, "v-1", 1, "two", "e2")
	if _, err := s.Put("v-1", 2, "three", "e3"); !errors.Is(err, impl.ErrVersionCap) {
		t.Fatalf("version cap error = %v, want ErrVersionCap", err)
	}
	bytesCfg := testConditionalConfig()
	bytesCfg.MaxBytes = 10
	other := impl.NewConditionalStore(bytesCfg)
	mustCreateObject(t, other, "b-1", "12345678", "e1")
	if _, err := other.Create("b-2", "1234", "e2"); !errors.Is(err, impl.ErrByteCap) {
		t.Fatalf("byte cap error = %v, want ErrByteCap", err)
	}
}

func TestSnapshotRestoresVersionChains(t *testing.T) {
	s := impl.NewConditionalStore(testConditionalConfig())
	mustCreateObject(t, s, "snap-1", "one", "e1")
	mustPutObject(t, s, "snap-1", 1, "two", "e2")
	mustCreateObject(t, s, "snap-2", "gone", "e3")
	if _, err := s.Delete("snap-2", 1); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewConditionalStore(testConditionalConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	object, ok := restored.Get("snap-1")
	if !ok || object.Version != 2 || object.ETag != "e2" {
		t.Fatalf("restored object = %+v/%v, want version 2", object, ok)
	}
	if version, ok := restored.VersionAt("snap-1", 1); !ok || version.ETag != "e1" {
		t.Fatalf("restored version = %+v/%v, want the first version", version, ok)
	}
	if _, ok := restored.Get("snap-2"); ok {
		t.Fatalf("restored deleted object = true, want false")
	}
	mustPutObject(t, restored, "snap-1", 2, "three", "e3")
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
}

func TestSealRejectsNewWrites(t *testing.T) {
	s := impl.NewConditionalStore(testConditionalConfig())
	mustCreateObject(t, s, "sealed-1", "value", "etag")
	if err := s.Seal(); err != nil {
		t.Fatalf("Seal failed: %v", err)
	}
	if !s.Sealed() {
		t.Fatalf("Sealed = false, want true")
	}
	if _, err := s.Create("sealed-2", "value", "etag"); !errors.Is(err, impl.ErrSealed) {
		t.Fatalf("sealed create error = %v, want ErrSealed", err)
	}
	if _, err := s.Put("sealed-1", 1, "next", "etag-2"); !errors.Is(err, impl.ErrSealed) {
		t.Fatalf("sealed put error = %v, want ErrSealed", err)
	}
	if got := s.Head("sealed-1"); got != 1 {
		t.Fatalf("Head = %d, want the untouched version", got)
	}
}

func TestConcurrentCreatesOnDifferentKeys(t *testing.T) {
	cfg := testConditionalConfig()
	cfg.MaxObjects = 16
	s := impl.NewConditionalStore(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = s.Create(fmt.Sprintf("obj-%02d", i), "value", fmt.Sprintf("etag-%d", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("create %d failed: %v", i, err)
		}
	}
	if got := s.ActiveCount(); got != workers {
		t.Fatalf("ActiveCount = %d, want %d", got, workers)
	}
}
