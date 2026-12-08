package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-auth-03"
)

func newCrlStore(t *testing.T) *impl.DeltaCrlScope {
	t.Helper()
	s := impl.NewDeltaCrlScope(impl.CrlConfig{MaxEntries: 8, MaxDeltaChain: 2, MaxIssuers: 4})
	s.SetNow(1000)
	return s
}

func completeList() impl.CrlList {
	return impl.CrlList{
		Issuer:     "issuer-a",
		Number:     10,
		Entries:    []impl.CrlEntry{{Serial: "100", Reason: "keyCompromise"}, {Serial: "200", Reason: "cessationOfOperation"}},
		ThisUpdate: 1000,
		NextUpdate: 2000,
	}
}

func deltaList(number, base int, entries ...impl.CrlEntry) impl.CrlList {
	return impl.CrlList{
		Issuer:     "issuer-a",
		Number:     number,
		BaseNumber: base,
		Delta:      true,
		Entries:    entries,
		ThisUpdate: 1100,
		NextUpdate: 2000,
	}
}

func loadComplete(t *testing.T, s *impl.DeltaCrlScope) impl.RevocationView {
	t.Helper()
	view, err := s.LoadComplete(completeList())
	if err != nil {
		t.Fatalf("LoadComplete failed: %v", err)
	}
	return view
}

func TestLoadCompleteRejectsDeltaList(t *testing.T) {
	s := newCrlStore(t)
	bad := completeList()
	bad.Delta = true
	if _, err := s.LoadComplete(bad); !errors.Is(err, impl.ErrInvalidList) {
		t.Fatalf("delta as complete error = %v, want ErrInvalidList", err)
	}
	blank := completeList()
	blank.Issuer = ""
	if _, err := s.LoadComplete(blank); !errors.Is(err, impl.ErrInvalidList) {
		t.Fatalf("blank issuer error = %v, want ErrInvalidList", err)
	}
	if _, err := s.MergeDelta(deltaList(11, 10)); !errors.Is(err, impl.ErrNoBaseline) {
		t.Fatalf("delta without baseline error = %v, want ErrNoBaseline", err)
	}
}

func TestLoadCompleteBuildsView(t *testing.T) {
	s := newCrlStore(t)
	view := loadComplete(t, s)
	if view.CompleteNumber != 10 || view.Generation != 1 || len(view.Entries) != 2 {
		t.Fatalf("view = %+v, want complete number 10 and two entries", view)
	}
	stored, ok := s.View("issuer-a")
	if !ok || stored.CompleteNumber != 10 {
		t.Fatalf("stored view = %+v/%v", stored, ok)
	}
	if revoked, err := s.Revoked("issuer-a", "issuer-a", "100"); err != nil || !revoked {
		t.Fatalf("serial 100 revoked = %v/%v, want true", revoked, err)
	}
	if revoked, err := s.Revoked("issuer-a", "issuer-a", "999"); err != nil || revoked {
		t.Fatalf("serial 999 revoked = %v/%v, want false", revoked, err)
	}
	if _, ok := s.Entry("issuer-a", "issuer-a", "200"); !ok {
		t.Fatal("entry for serial 200 is missing")
	}
	if scopes, ok := s.Scopes("issuer-a"); !ok || len(scopes) != 1 || scopes[0] != "issuer-a" {
		t.Fatalf("scopes = %v/%v, want issuer-a", scopes, ok)
	}
}

func TestUnknownCriticalExtensionRejected(t *testing.T) {
	s := newCrlStore(t)
	list := completeList()
	list.CriticalExtensions = []string{"1.3.6.1.5.5.7.1.99"}
	if _, err := s.LoadComplete(list); !errors.Is(err, impl.ErrUnknownCriticalExt) {
		t.Fatalf("unknown critical extension error = %v, want ErrUnknownCriticalExt", err)
	}
	if _, ok := s.View("issuer-a"); ok {
		t.Fatal("rejected list installed a view")
	}
}

func TestEntriesCapRejectsCompleteList(t *testing.T) {
	s := impl.NewDeltaCrlScope(impl.CrlConfig{MaxEntries: 1, MaxDeltaChain: 2, MaxIssuers: 4})
	s.SetNow(1000)
	if _, err := s.LoadComplete(completeList()); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("entries over limit error = %v, want ErrLimitExceeded", err)
	}
	if _, ok := s.View("issuer-a"); ok {
		t.Fatal("rejected list installed a view")
	}
}

func TestMergeDeltaRequiresContinuousNumbers(t *testing.T) {
	s := newCrlStore(t)
	loadComplete(t, s)
	if _, err := s.MergeDelta(deltaList(12, 10, impl.CrlEntry{Serial: "300", Reason: "keyCompromise"})); !errors.Is(err, impl.ErrNumberMismatch) {
		t.Fatalf("gap in numbers error = %v, want ErrNumberMismatch", err)
	}
	if _, err := s.MergeDelta(deltaList(12, 11, impl.CrlEntry{Serial: "300", Reason: "keyCompromise"})); !errors.Is(err, impl.ErrNumberMismatch) {
		t.Fatalf("wrong base number error = %v, want ErrNumberMismatch", err)
	}
	view, err := s.MergeDelta(deltaList(11, 10, impl.CrlEntry{Serial: "300", Reason: "keyCompromise"}))
	if err != nil {
		t.Fatalf("continuous delta failed: %v", err)
	}
	if view.Generation != 2 || len(view.DeltaNumbers) != 1 || view.DeltaNumbers[0] != 11 {
		t.Fatalf("view after merge = %+v, want generation 2 with delta 11", view)
	}
}

func TestMergeDeltaAppliesEntriesAndStats(t *testing.T) {
	s := newCrlStore(t)
	loadComplete(t, s)
	view, err := s.MergeDelta(deltaList(11, 10,
		impl.CrlEntry{Serial: "300", Reason: "keyCompromise"},
		impl.CrlEntry{Serial: "200", Reason: "removeFromCRL"},
	))
	if err != nil {
		t.Fatalf("MergeDelta failed: %v", err)
	}
	if view.ExpiresAt != 2000 || view.UpdatedAt != 1100 {
		t.Fatalf("view freshness = %d/%d, want 1100/2000", view.UpdatedAt, view.ExpiresAt)
	}
	if revoked, err := s.Revoked("issuer-a", "issuer-a", "300"); err != nil || !revoked {
		t.Fatalf("added serial revoked = %v/%v, want true", revoked, err)
	}
	if revoked, err := s.Revoked("issuer-a", "issuer-a", "200"); err != nil || revoked {
		t.Fatalf("removed serial revoked = %v/%v, want false", revoked, err)
	}
	stats := s.Stats()
	if stats.Lists != 1 || stats.Deltas != 1 || stats.Merges != 1 {
		t.Fatalf("stats = %+v, want one list, one delta and one merge", stats)
	}
}

func TestRemoveFromCrlRequiresBaselineEntry(t *testing.T) {
	s := newCrlStore(t)
	loadComplete(t, s)
	if _, err := s.MergeDelta(deltaList(11, 10, impl.CrlEntry{Serial: "999", Reason: "removeFromCRL"})); !errors.Is(err, impl.ErrRemoveWithoutBase) {
		t.Fatalf("remove without baseline entry error = %v, want ErrRemoveWithoutBase", err)
	}
	view, ok := s.View("issuer-a")
	if !ok || view.Generation != 1 || len(view.DeltaNumbers) != 0 {
		t.Fatalf("view after rejected delta = %+v/%v, want unchanged", view, ok)
	}
	merged, err := s.MergeDelta(deltaList(11, 10, impl.CrlEntry{Serial: "100", Reason: "removeFromCRL"}))
	if err != nil {
		t.Fatalf("valid remove failed: %v", err)
	}
	if merged.Generation != 2 {
		t.Fatalf("generation = %d, want 2", merged.Generation)
	}
	if revoked, err := s.Revoked("issuer-a", "issuer-a", "100"); err != nil || revoked {
		t.Fatalf("removed serial revoked = %v/%v, want false", revoked, err)
	}
}

func TestIndirectEntriesSwitchScope(t *testing.T) {
	s := newCrlStore(t)
	list := completeList()
	list.Indirect = true
	list.Entries = []impl.CrlEntry{
		{Serial: "10", CertificateIssuer: "scope-a"},
		{Serial: "20", CertificateIssuer: "scope-b"},
	}
	if _, err := s.LoadComplete(list); err != nil {
		t.Fatalf("LoadComplete failed: %v", err)
	}
	if revoked, err := s.Revoked("issuer-a", "scope-a", "10"); err != nil || !revoked {
		t.Fatalf("scope-a serial 10 revoked = %v/%v, want true", revoked, err)
	}
	if revoked, err := s.Revoked("issuer-a", "scope-b", "20"); err != nil || !revoked {
		t.Fatalf("scope-b serial 20 revoked = %v/%v, want true", revoked, err)
	}
	if revoked, err := s.Revoked("issuer-a", "issuer-a", "10"); err != nil || revoked {
		t.Fatalf("list issuer serial 10 revoked = %v/%v, want false", revoked, err)
	}
	scopes, ok := s.Scopes("issuer-a")
	if !ok || len(scopes) != 2 || scopes[0] != "scope-a" || scopes[1] != "scope-b" {
		t.Fatalf("scopes = %v/%v, want scope-a and scope-b", scopes, ok)
	}
}

func TestDeltaChainLengthBudget(t *testing.T) {
	s := newCrlStore(t)
	loadComplete(t, s)
	if _, err := s.MergeDelta(deltaList(11, 10)); err != nil {
		t.Fatalf("first delta failed: %v", err)
	}
	if _, err := s.MergeDelta(deltaList(12, 11)); err != nil {
		t.Fatalf("second delta failed: %v", err)
	}
	if _, err := s.MergeDelta(deltaList(13, 12)); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("delta chain over limit error = %v, want ErrLimitExceeded", err)
	}
}

func TestIndirectIssuerBudget(t *testing.T) {
	s := impl.NewDeltaCrlScope(impl.CrlConfig{MaxEntries: 8, MaxDeltaChain: 2, MaxIssuers: 1})
	s.SetNow(1000)
	loadComplete(t, s)
	delta := deltaList(11, 10, impl.CrlEntry{Serial: "300", CertificateIssuer: "scope-x"})
	delta.Indirect = true
	if _, err := s.MergeDelta(delta); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("indirect issuer over limit error = %v, want ErrLimitExceeded", err)
	}
}

func TestExpiredViewRejectsReads(t *testing.T) {
	s := newCrlStore(t)
	loadComplete(t, s)
	s.SetNow(3000)
	if _, err := s.Revoked("issuer-a", "issuer-a", "100"); !errors.Is(err, impl.ErrViewExpired) {
		t.Fatalf("expired read error = %v, want ErrViewExpired", err)
	}
	if _, err := s.Revoked("issuer-ghost", "issuer-ghost", "100"); !errors.Is(err, impl.ErrNoBaseline) {
		t.Fatalf("unknown issuer read error = %v, want ErrNoBaseline", err)
	}
}

func TestConcurrentViewsAreComplete(t *testing.T) {
	s := newCrlStore(t)
	loadComplete(t, s)
	delta := deltaList(11, 10,
		impl.CrlEntry{Serial: "300", Reason: "keyCompromise"},
		impl.CrlEntry{Serial: "400", Reason: "keyCompromise"},
	)
	var wg sync.WaitGroup
	stop := make(chan struct{})
	bad := make(chan int, 1)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				view, ok := s.View("issuer-a")
				if !ok {
					continue
				}
				if len(view.Entries) != 1 && len(view.Entries) != 3 {
					select {
					case bad <- len(view.Entries):
					default:
					}
				}
			}
		}()
	}
	if _, err := s.MergeDelta(delta); err != nil {
		close(stop)
		wg.Wait()
		t.Fatalf("MergeDelta failed: %v", err)
	}
	close(stop)
	wg.Wait()
	select {
	case count := <-bad:
		t.Fatalf("reader saw half-merged view with %d entries", count)
	default:
	}
	if view, _ := s.View("issuer-a"); len(view.Entries) != 3 {
		t.Fatalf("final view entries = %d, want 3", len(view.Entries))
	}
}

func TestRebuildFromCompleteDiscardsDeltas(t *testing.T) {
	s := newCrlStore(t)
	loadComplete(t, s)
	if _, err := s.MergeDelta(deltaList(11, 10, impl.CrlEntry{Serial: "300", Reason: "keyCompromise"})); err != nil {
		t.Fatalf("MergeDelta failed: %v", err)
	}
	view, err := s.Rebuild("issuer-a")
	if err != nil {
		t.Fatalf("Rebuild failed: %v", err)
	}
	if view.Generation != 3 || len(view.DeltaNumbers) != 0 {
		t.Fatalf("rebuilt view = %+v, want generation 3 without deltas", view)
	}
	if revoked, err := s.Revoked("issuer-a", "issuer-a", "300"); err != nil || revoked {
		t.Fatalf("delta entry after rebuild = %v/%v, want false", revoked, err)
	}
	if revoked, err := s.Revoked("issuer-a", "issuer-a", "100"); err != nil || !revoked {
		t.Fatalf("complete entry after rebuild = %v/%v, want true", revoked, err)
	}
	if _, err := s.Rebuild("issuer-ghost"); !errors.Is(err, impl.ErrIssuerNotFound) {
		t.Fatalf("rebuild unknown issuer error = %v, want ErrIssuerNotFound", err)
	}
}

func TestSnapshotRestoreAndMalformed(t *testing.T) {
	s := newCrlStore(t)
	loadComplete(t, s)
	if _, err := s.MergeDelta(deltaList(11, 10, impl.CrlEntry{Serial: "300", Reason: "keyCompromise"})); err != nil {
		t.Fatalf("MergeDelta failed: %v", err)
	}
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewDeltaCrlScope(impl.CrlConfig{MaxEntries: 8, MaxDeltaChain: 2, MaxIssuers: 4})
	restored.SetNow(1200)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	view, ok := restored.View("issuer-a")
	if !ok || view.Generation != 2 || len(view.DeltaNumbers) != 1 {
		t.Fatalf("restored view = %+v/%v, want generation 2 with delta 11", view, ok)
	}
	if revoked, err := restored.Revoked("issuer-a", "issuer-a", "300"); err != nil || !revoked {
		t.Fatalf("restored revoked = %v/%v, want true", revoked, err)
	}
	if _, err := restored.MergeDelta(deltaList(12, 11)); err != nil {
		t.Fatalf("delta after restore failed: %v", err)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if after, ok := restored.View("issuer-a"); !ok || after.Generation != 3 {
		t.Fatalf("view after failed restore = %+v/%v, want generation 3", after, ok)
	}
}

func TestStatsAndDrop(t *testing.T) {
	s := newCrlStore(t)
	loadComplete(t, s)
	if _, err := s.MergeDelta(deltaList(11, 10, impl.CrlEntry{Serial: "300", Reason: "keyCompromise"})); err != nil {
		t.Fatalf("MergeDelta failed: %v", err)
	}
	stats := s.Stats()
	if stats.Lists != 1 || stats.Deltas != 1 || stats.Merges != 1 {
		t.Fatalf("stats = %+v, want one complete list, one delta and one merge", stats)
	}
	if err := s.Drop("issuer-a"); err != nil {
		t.Fatalf("Drop failed: %v", err)
	}
	if _, ok := s.View("issuer-a"); ok {
		t.Fatal("dropped issuer still has a view")
	}
	if err := s.Drop("issuer-a"); !errors.Is(err, impl.ErrIssuerNotFound) {
		t.Fatalf("repeated Drop error = %v, want ErrIssuerNotFound", err)
	}
}
