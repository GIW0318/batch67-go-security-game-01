package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-13"
)

var listNow = time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)

var (
	rootKey     = []byte("root-signing-key")
	nationalKey = []byte("national-signing-key")
	subKey      = []byte("sub-national-signing-key")
)

func newHierarchy(maxDepth int) *impl.TrustedListHierarchy {
	return newHierarchyWith(impl.ListConfig{
		MaxDepth:          maxDepth,
		MaxEntriesPerList: 10,
		MaxListBytes:      1 << 20,
		CacheTTL:          time.Hour,
	})
}

func newHierarchyWith(cfg impl.ListConfig) *impl.TrustedListHierarchy {
	h := impl.NewTrustedListHierarchy(cfg, "root-issuer", rootKey)
	h.SetNow(listNow)
	return h
}

func issuerEntry(serviceID string, key []byte) impl.ServiceEntry {
	return impl.ServiceEntry{
		ServiceID:   serviceID,
		ServiceType: impl.EntryTypeIssuer,
		Status:      impl.EntryStatusGranted,
		EffectiveAt: listNow.Add(-time.Hour),
		Key:         key,
	}
}

func serviceEntry(serviceID, status string, effective time.Time) impl.ServiceEntry {
	return impl.ServiceEntry{
		ServiceID:   serviceID,
		ServiceType: impl.EntryTypeService,
		Status:      status,
		EffectiveAt: effective,
	}
}

func rootList(entries ...impl.ServiceEntry) impl.TrustedList {
	return impl.TrustedList{
		ListID:   "root-1",
		Issuer:   "root-issuer",
		Version:  1,
		Level:    0,
		Location: "mem://root-1",
		Entries:  entries,
		IssuedAt: listNow.Add(-2 * time.Hour),
	}
}

func nationalList(version int, entries ...impl.ServiceEntry) impl.TrustedList {
	return impl.TrustedList{
		ListID:   "national-1",
		Issuer:   "national-issuer",
		Version:  version,
		Level:    1,
		Location: "mem://national-1",
		Entries:  entries,
		IssuedAt: listNow.Add(-time.Hour),
	}
}

func acceptRoot(t *testing.T, h *impl.TrustedListHierarchy, list impl.TrustedList) impl.TrustedList {
	t.Helper()
	body := impl.MarshalList(list)
	if len(body) == 0 {
		t.Fatal("MarshalList returned an empty root body")
	}
	accepted, err := h.RegisterRoot(body, impl.SignList(rootKey, body))
	if err != nil {
		t.Fatalf("RegisterRoot failed: %v", err)
	}
	return accepted
}

func resolveList(t *testing.T, h *impl.TrustedListHierarchy, list impl.TrustedList, key []byte) (impl.TrustedList, error) {
	t.Helper()
	body := impl.MarshalList(list)
	if len(body) == 0 {
		t.Fatalf("MarshalList returned an empty body for %q", list.ListID)
	}
	pointer := impl.ListPointer{
		ListID:   list.ListID,
		Location: list.Location,
		Digest:   impl.DigestList(body),
	}
	return h.Resolve(pointer, body, impl.SignList(key, body))
}

func mustResolve(t *testing.T, h *impl.TrustedListHierarchy, list impl.TrustedList, key []byte) impl.TrustedList {
	t.Helper()
	accepted, err := resolveList(t, h, list, key)
	if err != nil {
		t.Fatalf("Resolve(%q, version %d) failed: %v", list.ListID, list.Version, err)
	}
	return accepted
}

func TestRegisterRootValidatesSignatureAndBody(t *testing.T) {
	h := newHierarchy(2)
	root := rootList(issuerEntry("national-issuer", nationalKey))
	bad := root
	bad.ListID = ""
	badBody := impl.MarshalList(bad)
	if len(badBody) == 0 {
		t.Fatal("MarshalList returned an empty root body")
	}
	if _, err := h.RegisterRoot(badBody, impl.SignList(rootKey, badBody)); !errors.Is(err, impl.ErrInvalidList) {
		t.Fatalf("blank root id error = %v, want ErrInvalidList", err)
	}
	body := impl.MarshalList(root)
	if _, err := h.RegisterRoot(body, impl.SignList([]byte("wrong-key"), body)); !errors.Is(err, impl.ErrSignatureMismatch) {
		t.Fatalf("wrong root signature error = %v, want ErrSignatureMismatch", err)
	}
	accepted := acceptRoot(t, h, root)
	if accepted.ListID != "root-1" || accepted.Level != 0 {
		t.Fatalf("accepted root = %+v, want root-1 at level 0", accepted)
	}
	if accepted.Digest == "" {
		t.Fatal("accepted root digest is empty")
	}
	pointer, ok := h.ListPointerOf("root-1")
	if !ok {
		t.Fatal("ListPointerOf reported no root pointer")
	}
	if pointer.Digest != accepted.Digest || pointer.Location != root.Location {
		t.Fatalf("root pointer = %+v, want digest %q and location %q", pointer, accepted.Digest, root.Location)
	}
	if stats := h.Stats(); stats.Roots != 1 {
		t.Fatalf("stats = %+v, want one root", stats)
	}
}

func TestResolveNationalListUnderRoot(t *testing.T) {
	h := newHierarchy(2)
	acceptRoot(t, h, rootList(issuerEntry("national-issuer", nationalKey)))
	accepted := mustResolve(t, h, nationalList(1, serviceEntry("service-a", impl.EntryStatusGranted, listNow.Add(-time.Hour))), nationalKey)
	if accepted.Level != 1 {
		t.Fatalf("national level = %d, want 1", accepted.Level)
	}
	entry, ok := h.LookupService("service-a")
	if !ok {
		t.Fatal("LookupService reported no service-a")
	}
	if entry.Status != impl.EntryStatusGranted {
		t.Fatalf("service-a status = %q, want granted", entry.Status)
	}
	if _, ok := h.LookupService("national-issuer"); ok {
		t.Fatal("issuer entry was returned as a service")
	}
	if stats := h.Stats(); stats.Services != 1 {
		t.Fatalf("stats = %+v, want one service", stats)
	}
}

func TestResolveRejectsDigestMismatch(t *testing.T) {
	h := newHierarchy(2)
	acceptRoot(t, h, rootList(issuerEntry("national-issuer", nationalKey)))
	body := impl.MarshalList(nationalList(1, serviceEntry("service-a", impl.EntryStatusGranted, listNow.Add(-time.Hour))))
	pointer := impl.ListPointer{
		ListID:   "national-1",
		Location: "mem://national-1",
		Digest:   "deadbeef",
	}
	if _, err := h.Resolve(pointer, body, impl.SignList(nationalKey, body)); !errors.Is(err, impl.ErrDigestMismatch) {
		t.Fatalf("digest mismatch error = %v, want ErrDigestMismatch", err)
	}
	if _, ok := h.List("national-1"); ok {
		t.Fatal("list accepted despite digest mismatch")
	}
	if _, ok := h.LookupService("service-a"); ok {
		t.Fatal("service visible despite digest mismatch")
	}
}

func TestResolveRejectsUnauthorizedIssuer(t *testing.T) {
	h := newHierarchy(2)
	acceptRoot(t, h, rootList(issuerEntry("national-issuer", nationalKey)))
	rogue := nationalList(1, serviceEntry("service-a", impl.EntryStatusGranted, listNow.Add(-time.Hour)))
	rogue.Issuer = "rogue-issuer"
	if _, err := resolveList(t, h, rogue, nationalKey); !errors.Is(err, impl.ErrIssuerUnauthorized) {
		t.Fatalf("unauthorized issuer error = %v, want ErrIssuerUnauthorized", err)
	}
	if _, ok := h.LookupService("service-a"); ok {
		t.Fatal("service visible despite unauthorized issuer")
	}
}

func TestResolveRejectsBadSignature(t *testing.T) {
	h := newHierarchy(2)
	acceptRoot(t, h, rootList(issuerEntry("national-issuer", nationalKey)))
	list := nationalList(1, serviceEntry("service-a", impl.EntryStatusGranted, listNow.Add(-time.Hour)))
	if _, err := resolveList(t, h, list, []byte("wrong-key")); !errors.Is(err, impl.ErrSignatureMismatch) {
		t.Fatalf("bad list signature error = %v, want ErrSignatureMismatch", err)
	}
	if _, ok := h.List("national-1"); ok {
		t.Fatal("list accepted despite bad signature")
	}
}

func TestResolveAcceptsNewerVersion(t *testing.T) {
	h := newHierarchy(2)
	acceptRoot(t, h, rootList(issuerEntry("national-issuer", nationalKey)))
	older := listNow.Add(-time.Hour)
	mustResolve(t, h, nationalList(1, serviceEntry("service-a", impl.EntryStatusGranted, older)), nationalKey)
	newer := listNow.Add(-30 * time.Minute)
	accepted := mustResolve(t, h, nationalList(2, serviceEntry("service-a", impl.EntryStatusGranted, newer)), nationalKey)
	if accepted.Version != 2 {
		t.Fatalf("accepted version = %d, want 2", accepted.Version)
	}
	entry, ok := h.LookupService("service-a")
	if !ok {
		t.Fatal("LookupService reported no service-a after newer version")
	}
	if !entry.EffectiveAt.Equal(newer) {
		t.Fatalf("service effective at = %v, want %v", entry.EffectiveAt, newer)
	}
	stored, ok := h.List("national-1")
	if !ok || stored.Version != 2 {
		t.Fatalf("stored national list = %+v/%v, want version 2", stored, ok)
	}
}

func TestLookupServiceRejectsNotYetEffective(t *testing.T) {
	h := newHierarchy(2)
	acceptRoot(t, h, rootList(issuerEntry("national-issuer", nationalKey)))
	mustResolve(t, h, nationalList(1, serviceEntry("service-a", impl.EntryStatusGranted, listNow.Add(time.Hour))), nationalKey)
	if _, ok := h.LookupService("service-a"); ok {
		t.Fatal("service returned before its effective time")
	}
	if _, ok := h.LookupService("service-unknown"); ok {
		t.Fatal("unknown service reported as usable")
	}
}

func TestServiceResolutionPrefersSpecificLevelAndNewestVersion(t *testing.T) {
	h := newHierarchy(2)
	acceptRoot(t, h, rootList(
		issuerEntry("national-issuer", nationalKey),
		serviceEntry("service-x", impl.EntryStatusGranted, listNow.Add(-2*time.Hour)),
	))
	mustResolve(t, h, nationalList(1, serviceEntry("service-x", impl.EntryStatusGranted, listNow.Add(-time.Hour))), nationalKey)
	entry, ok := h.LookupService("service-x")
	if !ok {
		t.Fatal("LookupService reported no service-x")
	}
	if !entry.EffectiveAt.Equal(listNow.Add(-time.Hour)) {
		t.Fatalf("service-x effective at = %v, want the national level entry", entry.EffectiveAt)
	}
	mustResolve(t, h, nationalList(2, serviceEntry("service-x", impl.EntryStatusGranted, listNow.Add(-30*time.Minute))), nationalKey)
	entry, ok = h.LookupService("service-x")
	if !ok {
		t.Fatal("LookupService reported no service-x after version 2")
	}
	if !entry.EffectiveAt.Equal(listNow.Add(-30 * time.Minute)) {
		t.Fatalf("service-x effective at = %v, want the newest national version entry", entry.EffectiveAt)
	}
}

func TestListEntryLimitRejectsWholeList(t *testing.T) {
	h := newHierarchyWith(impl.ListConfig{
		MaxDepth:          2,
		MaxEntriesPerList: 2,
		MaxListBytes:      1 << 20,
		CacheTTL:          time.Hour,
	})
	acceptRoot(t, h, rootList(issuerEntry("national-issuer", nationalKey)))
	tooMany := nationalList(1,
		serviceEntry("service-a", impl.EntryStatusGranted, listNow.Add(-time.Hour)),
		serviceEntry("service-b", impl.EntryStatusGranted, listNow.Add(-time.Hour)),
		serviceEntry("service-c", impl.EntryStatusGranted, listNow.Add(-time.Hour)),
	)
	if _, err := resolveList(t, h, tooMany, nationalKey); !errors.Is(err, impl.ErrListTooManyEntries) {
		t.Fatalf("entry limit error = %v, want ErrListTooManyEntries", err)
	}
	if _, ok := h.LookupService("service-a"); ok {
		t.Fatal("service from oversized list is visible")
	}
}

func TestListByteLimitRejectsWholeList(t *testing.T) {
	h := newHierarchyWith(impl.ListConfig{
		MaxDepth:          2,
		MaxEntriesPerList: 10,
		MaxListBytes:      48,
		CacheTTL:          time.Hour,
	})
	root := rootList(issuerEntry("national-issuer", nationalKey))
	if _, err := h.RegisterRoot(impl.MarshalList(root), impl.SignList(rootKey, impl.MarshalList(root))); !errors.Is(err, impl.ErrListTooLarge) {
		t.Fatalf("root byte limit error = %v, want ErrListTooLarge", err)
	}
	if stats := h.Stats(); stats.Roots != 0 {
		t.Fatalf("roots after oversized root = %d, want 0", stats.Roots)
	}
}

func TestDepthLimitRejectsDeeperList(t *testing.T) {
	h := newHierarchy(1)
	acceptRoot(t, h, rootList(issuerEntry("national-issuer", nationalKey)))
	mustResolve(t, h, nationalList(1,
		issuerEntry("sub-issuer", subKey),
		serviceEntry("service-a", impl.EntryStatusGranted, listNow.Add(-time.Hour)),
	), nationalKey)
	sub := impl.TrustedList{
		ListID:   "sub-1",
		Issuer:   "sub-issuer",
		Version:  1,
		Level:    2,
		Location: "mem://sub-1",
		Entries:  []impl.ServiceEntry{serviceEntry("service-b", impl.EntryStatusGranted, listNow.Add(-time.Hour))},
		IssuedAt: listNow.Add(-time.Hour),
	}
	if _, err := resolveList(t, h, sub, subKey); !errors.Is(err, impl.ErrDepthExceeded) {
		t.Fatalf("depth limit error = %v, want ErrDepthExceeded", err)
	}
	if _, ok := h.LookupService("service-b"); ok {
		t.Fatal("service from too deep list is visible")
	}
}

func TestCacheExpiryStopsServiceTrust(t *testing.T) {
	h := newHierarchyWith(impl.ListConfig{
		MaxDepth:          2,
		MaxEntriesPerList: 10,
		MaxListBytes:      1 << 20,
		CacheTTL:          time.Minute,
	})
	acceptRoot(t, h, rootList(issuerEntry("national-issuer", nationalKey)))
	mustResolve(t, h, nationalList(1, serviceEntry("service-a", impl.EntryStatusGranted, listNow.Add(-time.Hour))), nationalKey)
	if _, ok := h.LookupService("service-a"); !ok {
		t.Fatal("service-a not visible before cache expiry")
	}
	h.SetNow(listNow.Add(2 * time.Minute))
	if _, ok := h.LookupService("service-a"); ok {
		t.Fatal("service-a still visible after cache expiry")
	}
	mustResolve(t, h, nationalList(2, serviceEntry("service-a", impl.EntryStatusGranted, listNow.Add(-time.Hour))), nationalKey)
	if _, ok := h.LookupService("service-a"); !ok {
		t.Fatal("service-a not visible after refreshing the list")
	}
}

func TestSnapshotRestorePreservesHierarchy(t *testing.T) {
	h := newHierarchy(2)
	acceptRoot(t, h, rootList(issuerEntry("national-issuer", nationalKey)))
	mustResolve(t, h, nationalList(1, serviceEntry("service-a", impl.EntryStatusGranted, listNow.Add(-time.Hour))), nationalKey)
	data, err := h.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newHierarchy(2)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if _, ok := restored.LookupService("service-a"); !ok {
		t.Fatal("service-a not visible after restore")
	}
	if _, ok := restored.List("root-1"); !ok {
		t.Fatal("root list not visible after restore")
	}
	accepted := mustResolve(t, restored, nationalList(2, serviceEntry("service-a", impl.EntryStatusGranted, listNow.Add(-time.Hour))), nationalKey)
	if accepted.Version != 2 {
		t.Fatalf("version after restore = %d, want 2", accepted.Version)
	}
	if stats := restored.Stats(); stats.Services != 1 {
		t.Fatalf("restored service counter = %d, want 1", stats.Services)
	}
}

func TestResolveRejectsLevelJump(t *testing.T) {
	h := newHierarchy(2)
	acceptRoot(t, h, rootList(issuerEntry("national-issuer", nationalKey)))
	jumped := nationalList(1, serviceEntry("service-a", impl.EntryStatusGranted, listNow.Add(-time.Hour)))
	jumped.Level = 2
	if _, err := resolveList(t, h, jumped, nationalKey); !errors.Is(err, impl.ErrInvalidList) {
		t.Fatalf("level jump error = %v, want ErrInvalidList", err)
	}
	if _, ok := h.List("national-1"); ok {
		t.Fatal("list accepted despite a level jump")
	}
	if _, ok := h.LookupService("service-a"); ok {
		t.Fatal("service from level-jumped list is visible")
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	h := newHierarchy(2)
	acceptRoot(t, h, rootList(issuerEntry("national-issuer", nationalKey)))
	if err := h.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := h.List("root-1"); !ok {
		t.Fatal("root list lost after malformed restore")
	}
	if stats := h.Stats(); stats.Roots != 1 {
		t.Fatalf("root counter after malformed restore = %d, want 1", stats.Roots)
	}
}
