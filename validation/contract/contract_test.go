package contract_test

import (
	"bytes"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-13"
)

var (
	tNow     = time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)
	tRootKey = []byte("root-signing-key")
	tNatKey  = []byte("national-signing-key")
	tSubKey  = []byte("sub-national-signing-key")
)

func newTestH(t *testing.T, maxDepth int, ttl time.Duration) *impl.TrustedListHierarchy {
	t.Helper()
	h := impl.NewTrustedListHierarchy(impl.ListConfig{
		MaxDepth: maxDepth, MaxEntriesPerList: 64, MaxListBytes: 1 << 20, CacheTTL: ttl,
	}, "root-issuer", tRootKey)
	h.SetNow(tNow)
	return h
}

func tIssuer(id string, key []byte, status string, eff time.Time) impl.ServiceEntry {
	return impl.ServiceEntry{ServiceID: id, ServiceType: impl.EntryTypeIssuer, Status: status, EffectiveAt: eff, Key: key}
}

func tService(id, status string, eff time.Time) impl.ServiceEntry {
	return impl.ServiceEntry{ServiceID: id, ServiceType: impl.EntryTypeService, Status: status, EffectiveAt: eff}
}

func tRoot(version int, entries ...impl.ServiceEntry) impl.TrustedList {
	return impl.TrustedList{ListID: "root-1", Issuer: "root-issuer", Version: version, Level: 0,
		Location: "mem://root-1", IssuedAt: tNow.Add(-2 * time.Hour), Entries: entries}
}

func tNational(version int, entries ...impl.ServiceEntry) impl.TrustedList {
	return impl.TrustedList{ListID: "national-1", Issuer: "national-issuer", Version: version, Level: 1,
		Location: "mem://national-1", IssuedAt: tNow.Add(-time.Hour), Entries: entries}
}

func registerRoot(t *testing.T, h *impl.TrustedListHierarchy, list impl.TrustedList) {
	t.Helper()
	body := impl.MarshalList(list)
	if _, err := h.RegisterRoot(body, impl.SignList(tRootKey, body)); err != nil {
		t.Fatalf("RegisterRoot: %v", err)
	}
}

func resolveNat(t *testing.T, h *impl.TrustedListHierarchy, list impl.TrustedList) {
	t.Helper()
	body := impl.MarshalList(list)
	ptr := impl.ListPointer{ListID: list.ListID, Location: list.Location, Digest: impl.DigestList(body)}
	if _, err := h.Resolve(ptr, body, impl.SignList(tNatKey, body)); err != nil {
		t.Fatalf("Resolve national v%d: %v", list.Version, err)
	}
}

func TestContractEmptyAndMalformedInputsNeverPanic(t *testing.T) {
	h := newTestH(t, 2, time.Hour)

	if _, ok := h.LookupService(""); ok {
		t.Fatal("empty service id must not resolve")
	}
	if _, ok := h.LookupService("   "); ok {
		t.Fatal("blank service id must not resolve")
	}
	if _, err := h.RegisterRoot(nil, ""); !errors.Is(err, impl.ErrInvalidList) {
		t.Fatalf("nil root body err=%v want ErrInvalidList", err)
	}
	if _, err := h.RegisterRoot([]byte("not-a-codec-body"), impl.SignList(tRootKey, []byte("x"))); !errors.Is(err, impl.ErrInvalidList) {
		t.Fatalf("garbage root err=%v want ErrInvalidList", err)
	}

	registerRoot(t, h, tRoot(1, tIssuer("national-issuer", tNatKey, impl.EntryStatusGranted, tNow.Add(-time.Hour))))
	good := tNational(1, tService("svc", impl.EntryStatusGranted, tNow.Add(-time.Hour)))
	body := impl.MarshalList(good)
	ptr := impl.ListPointer{ListID: good.ListID, Location: good.Location, Digest: impl.DigestList(body)}

	for name, mutated := range map[string][]byte{
		"nil":            nil,
		"empty":          {},
		"magic-broken":   append([]byte("XXXX"), body[4:]...),
		"truncated-head": body[:len(body)-5],
		"truncated-tail": body[:10],
		"garbage-tail":   append(append([]byte(nil), body...), 0xff, 0xff),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := h.Resolve(ptr, mutated, impl.SignList(tNatKey, body))
			if err == nil {
				t.Fatalf("mutated body %s accepted", name)
			}
		})
	}

	// A valid body with a wrong-length signature must be a signature error.
	_, err := h.Resolve(ptr, body, "not-a-valid-signature!!!")
	if !errors.Is(err, impl.ErrSignatureMismatch) {
		t.Fatalf("bad signature err=%v want ErrSignatureMismatch", err)
	}
}

func TestContractDuplicateEntriesDeterministic(t *testing.T) {
	h := newTestH(t, 2, time.Hour)
	registerRoot(t, h, tRoot(1, tIssuer("national-issuer", tNatKey, impl.EntryStatusGranted, tNow.Add(-time.Hour))))

	// Duplicate service id with one revoked and one granted copy: the usable
	// granted occurrence is returned; the revoked copy never leaks.
	list := tNational(1,
		tService("dup", impl.EntryStatusRevoked, tNow.Add(-time.Hour)),
		tService("dup", impl.EntryStatusGranted, tNow.Add(-time.Hour)),
	)
	resolveNat(t, h, list)
	got, ok := h.LookupService("dup")
	if !ok || got.Status != impl.EntryStatusGranted {
		t.Fatalf("duplicate mixed entries lookup ok=%v status=%q", ok, got.Status)
	}

	// Duplicate issuer authorization: last occurrence in the signed body wins.
	h2 := newTestH(t, 2, time.Hour)
	rootRevokeLast := tRoot(1,
		tIssuer("national-issuer", tNatKey, impl.EntryStatusGranted, tNow.Add(-time.Hour)),
		tIssuer("national-issuer", tNatKey, impl.EntryStatusRevoked, tNow.Add(-time.Minute)),
	)
	registerRoot(t, h2, rootRevokeLast)
	n := tNational(1, tService("svc", impl.EntryStatusGranted, tNow.Add(-time.Hour)))
	nBody := impl.MarshalList(n)
	_, err := h2.Resolve(impl.ListPointer{ListID: n.ListID, Location: n.Location, Digest: impl.DigestList(nBody)},
		nBody, impl.SignList(tNatKey, nBody))
	if !errors.Is(err, impl.ErrIssuerUnauthorized) {
		t.Fatalf("last revoked issuer duplicate err=%v want ErrIssuerUnauthorized", err)
	}

	h3 := newTestH(t, 2, time.Hour)
	rootGrantLast := tRoot(1,
		tIssuer("national-issuer", tNatKey, impl.EntryStatusRevoked, tNow.Add(-time.Minute)),
		tIssuer("national-issuer", tNatKey, impl.EntryStatusGranted, tNow.Add(-time.Hour)),
	)
	registerRoot(t, h3, rootGrantLast)
	resolveNat(t, h3, n)
	if _, ok := h3.LookupService("svc"); !ok {
		t.Fatal("last granted issuer duplicate should authorize")
	}
}

func TestContractVersionLevelAndLimitBoundaries(t *testing.T) {
	h := newTestH(t, 2, time.Hour)
	registerRoot(t, h, tRoot(1, tIssuer("national-issuer", tNatKey, impl.EntryStatusGranted, tNow.Add(-time.Hour))))

	for _, version := range []int{0, -1} {
		bad := tNational(version, tService("svc", impl.EntryStatusGranted, tNow.Add(-time.Hour)))
		body := impl.MarshalList(bad)
		_, err := h.Resolve(impl.ListPointer{ListID: bad.ListID, Location: bad.Location, Digest: impl.DigestList(body)},
			body, impl.SignList(tNatKey, body))
		if !errors.Is(err, impl.ErrInvalidList) {
			t.Fatalf("version %d err=%v want ErrInvalidList", version, err)
		}
	}

	zeroLevel := tNational(1, tService("svc", impl.EntryStatusGranted, tNow.Add(-time.Hour)))
	zeroLevel.Level = 0
	body := impl.MarshalList(zeroLevel)
	_, err := h.Resolve(impl.ListPointer{ListID: zeroLevel.ListID, Location: zeroLevel.Location, Digest: impl.DigestList(body)},
		body, impl.SignList(tNatKey, body))
	if !errors.Is(err, impl.ErrInvalidList) {
		t.Fatalf("level-0 Resolve err=%v want ErrInvalidList", err)
	}

	tooDeep := tNational(1, tService("svc", impl.EntryStatusGranted, tNow.Add(-time.Hour)))
	tooDeep.Level = 99
	body = impl.MarshalList(tooDeep)
	_, err = h.Resolve(impl.ListPointer{ListID: tooDeep.ListID, Location: tooDeep.Location, Digest: impl.DigestList(body)},
		body, impl.SignList(tNatKey, body))
	if !errors.Is(err, impl.ErrDepthExceeded) {
		t.Fatalf("level 99 err=%v want ErrDepthExceeded", err)
	}

	jump := tNational(1, tService("svc", impl.EntryStatusGranted, tNow.Add(-time.Hour)))
	jump.Level = 2
	body = impl.MarshalList(jump)
	_, err = h.Resolve(impl.ListPointer{ListID: jump.ListID, Location: jump.Location, Digest: impl.DigestList(body)},
		body, impl.SignList(tNatKey, body))
	if !errors.Is(err, impl.ErrInvalidList) {
		t.Fatalf("level jump err=%v want ErrInvalidList", err)
	}

	first := tNational(1, tService("svc", impl.EntryStatusGranted, tNow.Add(-time.Hour)))
	resolveNat(t, h, first)
	_, err = resolveRaw(h, first)
	if !errors.Is(err, impl.ErrVersionRollback) {
		t.Fatalf("same version replay err=%v want ErrVersionRollback", err)
	}

	// Same ListID must not change level across versions.
	changedLevel := tNational(2, tService("svc", impl.EntryStatusGranted, tNow.Add(-time.Hour)))
	changedLevel.Level = 2
	_, err = resolveRaw(h, changedLevel)
	if !errors.Is(err, impl.ErrInvalidList) {
		t.Fatalf("level change for same ListID err=%v want ErrInvalidList", err)
	}

	// Root version downgrade is rejected.
	oldRoot := tRoot(1, tIssuer("national-issuer", tNatKey, impl.EntryStatusGranted, tNow.Add(-time.Hour)))
	rootBody := impl.MarshalList(oldRoot)
	if _, err := h.RegisterRoot(rootBody, impl.SignList(tRootKey, rootBody)); !errors.Is(err, impl.ErrVersionRollback) {
		t.Fatalf("root downgrade err=%v want ErrVersionRollback", err)
	}
}

func resolveRaw(h *impl.TrustedListHierarchy, list impl.TrustedList) (impl.TrustedList, error) {
	body := impl.MarshalList(list)
	ptr := impl.ListPointer{ListID: list.ListID, Location: list.Location, Digest: impl.DigestList(body)}
	return h.Resolve(ptr, body, impl.SignList(tNatKey, body))
}

func TestContractByteAndEntryLimitExactBoundary(t *testing.T) {
	list := tRoot(1, tIssuer("national-issuer", tNatKey, impl.EntryStatusGranted, tNow.Add(-time.Hour)))
	body := impl.MarshalList(list)

	accepted := impl.NewTrustedListHierarchy(impl.ListConfig{
		MaxDepth: 2, MaxEntriesPerList: 10, MaxListBytes: len(body), CacheTTL: time.Hour,
	}, "root-issuer", tRootKey)
	accepted.SetNow(tNow)
	if _, err := accepted.RegisterRoot(body, impl.SignList(tRootKey, body)); err != nil {
		t.Fatalf("body exactly at byte budget must pass: %v", err)
	}

	rejected := impl.NewTrustedListHierarchy(impl.ListConfig{
		MaxDepth: 2, MaxEntriesPerList: 10, MaxListBytes: len(body) - 1, CacheTTL: time.Hour,
	}, "root-issuer", tRootKey)
	rejected.SetNow(tNow)
	if _, err := rejected.RegisterRoot(body, impl.SignList(tRootKey, body)); !errors.Is(err, impl.ErrListTooLarge) {
		t.Fatalf("body one byte over budget err=%v want ErrListTooLarge", err)
	}

	entries := []impl.ServiceEntry{
		tIssuer("a", tNatKey, impl.EntryStatusGranted, tNow.Add(-time.Hour)),
		tIssuer("b", tNatKey, impl.EntryStatusGranted, tNow.Add(-time.Hour)),
	}
	exact := impl.NewTrustedListHierarchy(impl.ListConfig{
		MaxDepth: 2, MaxEntriesPerList: 2, MaxListBytes: 1 << 20, CacheTTL: time.Hour,
	}, "root-issuer", tRootKey)
	exact.SetNow(tNow)
	exactRoot := tRoot(1, entries...)
	exactBody := impl.MarshalList(exactRoot)
	if _, err := exact.RegisterRoot(exactBody, impl.SignList(tRootKey, exactBody)); err != nil {
		t.Fatalf("exact entry count must pass: %v", err)
	}
}

func TestContractEffectiveAndTTLBoundary(t *testing.T) {
	h := newTestH(t, 2, time.Minute)
	registerRoot(t, h, tRoot(1, tIssuer("national-issuer", tNatKey, impl.EntryStatusGranted, tNow.Add(-time.Hour))))
	list := tNational(1, tService("edge", impl.EntryStatusGranted, tNow))
	resolveNat(t, h, list)

	h.SetNow(tNow) // exactly EffectiveAt -> effective
	if _, ok := h.LookupService("edge"); !ok {
		t.Fatal("entry at exactly EffectiveAt should be usable")
	}
	h.SetNow(tNow.Add(-time.Nanosecond))
	if _, ok := h.LookupService("edge"); ok {
		t.Fatal("entry one nanosecond before EffectiveAt must be hidden")
	}

	h.SetNow(tNow.Add(time.Minute)) // exactly CacheTTL after acceptance at tNow
	if _, ok := h.LookupService("edge"); ok {
		t.Fatal("record at exactly CacheTTL must be expired")
	}
	h.SetNow(tNow.Add(time.Minute - time.Nanosecond))
	if _, ok := h.LookupService("edge"); !ok {
		t.Fatal("record one nanosecond inside TTL must be fresh")
	}
}

func TestContractSnapshotRoundTripAndTamper(t *testing.T) {
	h := newTestH(t, 2, time.Hour)
	registerRoot(t, h, tRoot(1, tIssuer("national-issuer", tNatKey, impl.EntryStatusGranted, tNow.Add(-time.Hour))))
	resolveNat(t, h, tNational(1, tService("svc", impl.EntryStatusGranted, tNow.Add(-time.Hour))))

	data, err := h.Snapshot()
	if err != nil || len(data) == 0 {
		t.Fatalf("Snapshot: len=%d err=%v", len(data), err)
	}

	restored := newTestH(t, 2, time.Hour)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if _, ok := restored.LookupService("svc"); !ok {
		t.Fatal("service missing after restore")
	}
	if _, ok := restored.List("root-1"); !ok {
		t.Fatal("root missing after restore")
	}
	v2 := tNational(2, tService("svc", impl.EntryStatusGranted, tNow.Add(-time.Hour)))
	resolveNat(t, restored, v2)
	if stats := restored.Stats(); stats.Services != 1 || stats.Roots != 1 {
		t.Fatalf("stats after restore+upgrade = %+v", stats)
	}

	tampered := [][]byte{
		[]byte("not-json"),
		{},
		[]byte(`{"magic":"nope","version":1}`),
		bytes.Replace(data, []byte(`"magic"`), []byte(`"magix"`), 1),
		append([]byte(nil), data[:len(data)/2]...),
	}
	for i, bad := range tampered {
		if err := h.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("tampered snapshot %d err=%v want ErrBadSnapshot", i, err)
		}
	}
	if _, ok := h.LookupService("svc"); !ok {
		t.Fatal("live hierarchy changed after failed restores")
	}
	if stats := h.Stats(); stats.Roots != 1 || stats.Services != 1 {
		t.Fatalf("stats changed after failed restores: %+v", stats)
	}
}

func TestContractReturnedCopiesAreIndependent(t *testing.T) {
	h := newTestH(t, 2, time.Hour)
	key := append([]byte(nil), tNatKey...)
	registerRoot(t, h, tRoot(1, tIssuer("national-issuer", key, impl.EntryStatusGranted, tNow.Add(-time.Hour))))
	list := tNational(1, tService("svc", impl.EntryStatusGranted, tNow.Add(-time.Hour)))
	resolveNat(t, h, list)

	stored, ok := h.List("national-1")
	if !ok {
		t.Fatal("List missing")
	}
	stored.ListID = "mutated"
	stored.Entries[0].ServiceID = "mutated"
	entry, ok := h.LookupService("svc")
	if !ok {
		t.Fatal("lookup missing after caller mutation")
	}
	if entry.ServiceID != "svc" {
		t.Fatalf("lookup entry aliased caller mutation: %q", entry.ServiceID)
	}
	again, ok := h.List("national-1")
	if !ok || again.ListID != "national-1" || again.Entries[0].ServiceID != "svc" {
		t.Fatalf("stored list mutated through returned copy: %+v", again)
	}
}

func TestContractReplayRevocationHeadline(t *testing.T) {
	h := newTestH(t, 2, time.Hour)
	registerRoot(t, h, tRoot(1, tIssuer("national-issuer", tNatKey, impl.EntryStatusGranted, tNow.Add(-time.Hour))))
	resolveNat(t, h, tNational(1,
		tService("keep", impl.EntryStatusGranted, tNow.Add(-time.Hour)),
		tService("kill-me", impl.EntryStatusRevoked, tNow.Add(-time.Hour)),
	))
	if _, ok := h.LookupService("keep"); !ok {
		t.Fatal("baseline keep missing")
	}
	if _, ok := h.LookupService("kill-me"); ok {
		t.Fatal("revoked service visible")
	}

	rootV2 := tRoot(2, tIssuer("national-issuer", tNatKey, impl.EntryStatusRevoked, tNow.Add(-time.Minute)))
	registerRoot(t, h, rootV2)
	if _, ok := h.LookupService("keep"); ok {
		t.Fatal("service still visible after issuer revocation chain replay")
	}
	v3 := tNational(3, tService("keep", impl.EntryStatusGranted, tNow.Add(-time.Minute)))
	_, err := resolveRaw(h, v3)
	if !errors.Is(err, impl.ErrIssuerUnauthorized) {
		t.Fatalf("resolve under revoked issuer err=%v want ErrIssuerUnauthorized", err)
	}
}

func TestContractConcurrentMixedTraffic(t *testing.T) {
	h := newTestH(t, 2, time.Hour)
	registerRoot(t, h, tRoot(1, tIssuer("national-issuer", tNatKey, impl.EntryStatusGranted, tNow.Add(-time.Hour))))

	var snapshot atomic.Value
	// Seed one list per worker so every goroutine has a private ListID stream.
	const workers = 32
	var wg sync.WaitGroup
	var unexpected atomic.Int64
	stop := make(chan struct{})
	var panics atomic.Int64

	for w := 0; w < workers; w++ {
		listID := fmt.Sprintf("w%d-national", w)
		seed := impl.TrustedList{ListID: listID, Issuer: "national-issuer", Version: 1, Level: 1,
			Location: "mem://" + listID, IssuedAt: tNow.Add(-time.Hour),
			Entries: []impl.ServiceEntry{tService(fmt.Sprintf("w%d-svc", w), impl.EntryStatusGranted, tNow.Add(-time.Hour))}}
		body := impl.MarshalList(seed)
		ptr := impl.ListPointer{ListID: seed.ListID, Location: seed.Location, Digest: impl.DigestList(body)}
		if _, err := h.Resolve(ptr, body, impl.SignList(tNatKey, body)); err != nil {
			t.Fatalf("seed worker %d: %v", w, err)
		}
	}

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					panics.Add(1)
					t.Errorf("worker %d panic: %v", worker, r)
				}
			}()
			version := 1
			listID := fmt.Sprintf("w%d-national", worker)
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				switch i % 10 {
				case 0, 1, 2, 3, 4, 5:
					h.LookupService(fmt.Sprintf("w%d-svc", worker))
					h.LookupService("missing")
				case 6, 7:
					version++
					list := impl.TrustedList{ListID: listID, Issuer: "national-issuer", Version: version, Level: 1,
						Location: "mem://" + listID, IssuedAt: tNow.Add(-time.Hour),
						Entries: []impl.ServiceEntry{tService(fmt.Sprintf("w%d-svc", worker), impl.EntryStatusGranted, tNow.Add(-time.Hour))}}
					body := impl.MarshalList(list)
					ptr := impl.ListPointer{ListID: listID, Location: list.Location, Digest: impl.DigestList(body)}
					_, err := h.Resolve(ptr, body, impl.SignList(tNatKey, body))
					if err != nil && !errors.Is(err, impl.ErrVersionRollback) {
						unexpected.Add(1)
						t.Errorf("worker %d resolve: %v", worker, err)
						return
					}
				case 8:
					data, err := h.Snapshot()
					if err != nil {
						unexpected.Add(1)
						return
					}
					snapshot.Store(data)
				case 9:
					if data, ok := snapshot.Load().([]byte); ok {
						if err := h.Restore(data); err != nil {
							unexpected.Add(1)
							t.Errorf("restore: %v", err)
							return
						}
					}
				}
			}
		}(w)
	}

	time.Sleep(1200 * time.Millisecond)
	close(stop)
	wg.Wait()
	if panics.Load() != 0 || unexpected.Load() != 0 {
		t.Fatalf("concurrent traffic panics=%d unexpected=%d", panics.Load(), unexpected.Load())
	}
}
