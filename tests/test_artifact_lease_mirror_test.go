package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-artifact-lease-mirror-01"
)

func testMirrorConfig() impl.LeaseConfig {
	return impl.LeaseConfig{
		DefaultRepoQuota: 1000,
		MaxLeases:        8,
		DefaultTTL:       30 * time.Second,
		MaxTTL:           5 * time.Minute,
	}
}

func mirrorTime(seconds int64) time.Time {
	return time.Unix(seconds, 0)
}

func newMirror(t *testing.T) *impl.ArtifactLeaseMirror {
	t.Helper()
	m := impl.NewArtifactLeaseMirror(testMirrorConfig())
	if err := m.SetClock(mirrorTime(1000)); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	return m
}

func acquireLease(t *testing.T, m *impl.ArtifactLeaseMirror, req impl.LeaseRequest) impl.Lease {
	t.Helper()
	lease, err := m.Acquire(req)
	if err != nil {
		t.Fatalf("Acquire(%+v): %v", req, err)
	}
	return lease
}

func TestAcquireBindsLeaseFields(t *testing.T) {
	m := newMirror(t)
	lease := acquireLease(t, m, impl.LeaseRequest{
		ID:     "lease-1",
		Repo:   "build",
		Holder: "runner-a",
		Bytes:  120,
	})
	if lease.ID != "lease-1" || lease.Repo != "build" || lease.Holder != "runner-a" || lease.Bytes != 120 {
		t.Fatalf("lease = %+v, want the requested identity and size", lease)
	}
	if lease.Generation != 1 {
		t.Fatalf("lease generation = %d, want 1", lease.Generation)
	}
	if !lease.Expires.Equal(mirrorTime(1030)) {
		t.Fatalf("lease deadline = %v, want %v", lease.Expires, mirrorTime(1030))
	}
	quota := m.Quota("build")
	if quota.Repo != "build" || quota.Limit != 1000 || quota.Used != 120 || quota.Available != 880 || quota.ActiveLeases != 1 {
		t.Fatalf("quota = %+v, want limit 1000 used 120 available 880 with one lease", quota)
	}
	stored, ok := m.Lookup("lease-1")
	if !ok || stored.Holder != "runner-a" || stored.Bytes != 120 || stored.Generation != 1 {
		t.Fatalf("lookup = %+v/%v, want the stored lease", stored, ok)
	}
	if _, ok := m.Lookup("lease-missing"); ok {
		t.Fatal("lookup returned a lease for an identifier that was never acquired")
	}
}

func TestAcquireRejectsInvalidRequest(t *testing.T) {
	m := newMirror(t)
	cases := []impl.LeaseRequest{
		{ID: "", Repo: "build", Holder: "runner", Bytes: 1},
		{ID: "lease-2", Repo: "", Holder: "runner", Bytes: 1},
		{ID: "lease-3", Repo: "build", Holder: "", Bytes: 1},
		{ID: "lease-4", Repo: "build", Holder: "runner", Bytes: 0},
		{ID: "lease-5", Repo: "build", Holder: "runner", Bytes: -7},
	}
	for _, req := range cases {
		if _, err := m.Acquire(req); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Acquire(%+v) error = %v, want ErrInvalidArgument", req, err)
		}
	}
	quota := m.Quota("build")
	if quota.Used != 0 || quota.ActiveLeases != 0 {
		t.Fatalf("quota after rejected requests = %+v, want no usage and no lease", quota)
	}
}

func TestAcquireRejectsDuplicateAndLimit(t *testing.T) {
	cfg := testMirrorConfig()
	cfg.MaxLeases = 2
	m := impl.NewArtifactLeaseMirror(cfg)
	if err := m.SetClock(mirrorTime(1000)); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	acquireLease(t, m, impl.LeaseRequest{ID: "lease-1", Repo: "build", Holder: "runner", Bytes: 10})
	acquireLease(t, m, impl.LeaseRequest{ID: "lease-2", Repo: "build", Holder: "runner", Bytes: 20})
	if _, err := m.Acquire(impl.LeaseRequest{ID: "lease-1", Repo: "build", Holder: "runner", Bytes: 10}); !errors.Is(err, impl.ErrMirrorLeaseActive) {
		t.Fatalf("duplicate acquire error = %v, want ErrMirrorLeaseActive", err)
	}
	if _, err := m.Acquire(impl.LeaseRequest{ID: "lease-3", Repo: "build", Holder: "runner", Bytes: 10}); !errors.Is(err, impl.ErrMirrorLeaseTableFull) {
		t.Fatalf("over-capacity acquire error = %v, want ErrMirrorLeaseTableFull", err)
	}
	quota := m.Quota("build")
	if quota.Used != 30 || quota.ActiveLeases != 2 {
		t.Fatalf("quota = %+v, want 30 used by two leases", quota)
	}
}

func TestAcquireEnforcesRepoQuota(t *testing.T) {
	m := newMirror(t)
	if err := m.SetQuota("images", 150); err != nil {
		t.Fatalf("SetQuota: %v", err)
	}
	acquireLease(t, m, impl.LeaseRequest{ID: "image-1", Repo: "images", Holder: "runner", Bytes: 100})
	acquireLease(t, m, impl.LeaseRequest{ID: "image-2", Repo: "images", Holder: "runner", Bytes: 50})
	if _, err := m.Acquire(impl.LeaseRequest{ID: "image-3", Repo: "images", Holder: "runner", Bytes: 1}); !errors.Is(err, impl.ErrRepoQuotaFull) {
		t.Fatalf("over-quota acquire error = %v, want ErrRepoQuotaFull", err)
	}
	quota := m.Quota("images")
	if quota.Limit != 150 || quota.Used != 150 || quota.Available != 0 || quota.ActiveLeases != 2 {
		t.Fatalf("quota = %+v, want a fully reserved 150 byte quota", quota)
	}
	acquireLease(t, m, impl.LeaseRequest{ID: "cache-1", Repo: "cache", Holder: "runner", Bytes: 100})
	if other := m.Quota("cache"); other.Limit != 1000 || other.Used != 100 || other.Available != 900 {
		t.Fatalf("other repo quota = %+v, want its own default quota", other)
	}
}

func TestReleaseRemovesLease(t *testing.T) {
	m := newMirror(t)
	lease := acquireLease(t, m, impl.LeaseRequest{ID: "lease-1", Repo: "build", Holder: "runner", Bytes: 40})
	if err := m.Release(lease); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if _, ok := m.Lookup("lease-1"); ok {
		t.Fatal("released lease is still visible")
	}
	if err := m.Release(lease); !errors.Is(err, impl.ErrMirrorLeaseAbsent) {
		t.Fatalf("second release error = %v, want ErrMirrorLeaseAbsent", err)
	}
	if stats := m.Stats(); stats.Released != 1 {
		t.Fatalf("release count = %d, want 1", stats.Released)
	}
}

func TestRenewExtendsDeadline(t *testing.T) {
	m := newMirror(t)
	lease := acquireLease(t, m, impl.LeaseRequest{ID: "lease-1", Repo: "build", Holder: "runner", Bytes: 40})
	if err := m.SetClock(mirrorTime(1010)); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	renewed, err := m.Renew(lease, 20*time.Second)
	if err != nil {
		t.Fatalf("Renew: %v", err)
	}
	if !renewed.Expires.Equal(mirrorTime(1050)) {
		t.Fatalf("renewed deadline = %v, want %v", renewed.Expires, mirrorTime(1050))
	}
	if renewed.Generation != lease.Generation || renewed.Bytes != 40 || renewed.Holder != "runner" {
		t.Fatalf("renewed lease = %+v, want the same generation, size and holder", renewed)
	}
	stored, ok := m.Lookup("lease-1")
	if !ok || !stored.Expires.Equal(mirrorTime(1050)) {
		t.Fatalf("stored lease = %+v/%v, want the extended deadline", stored, ok)
	}
	if quota := m.Quota("build"); quota.Used != 40 || quota.ActiveLeases != 1 {
		t.Fatalf("quota = %+v, want one 40 byte lease", quota)
	}
	if stats := m.Stats(); stats.Renewed != 1 {
		t.Fatalf("renew count = %d, want 1", stats.Renewed)
	}
}

func TestRenewRejectsBadExtend(t *testing.T) {
	m := newMirror(t)
	lease := acquireLease(t, m, impl.LeaseRequest{ID: "lease-1", Repo: "build", Holder: "runner", Bytes: 40})
	if _, err := m.Renew(lease, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero extension error = %v, want ErrInvalidArgument", err)
	}
	if _, err := m.Renew(lease, -time.Second); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("negative extension error = %v, want ErrInvalidArgument", err)
	}
	stored, ok := m.Lookup("lease-1")
	if !ok || !stored.Expires.Equal(mirrorTime(1030)) {
		t.Fatalf("lease after rejected extensions = %+v/%v, want the original deadline", stored, ok)
	}
}

func TestExpireRemovesDueLeases(t *testing.T) {
	m := newMirror(t)
	acquireLease(t, m, impl.LeaseRequest{ID: "lease-a", Repo: "build", Holder: "runner", Bytes: 10, TTL: 10 * time.Second})
	acquireLease(t, m, impl.LeaseRequest{ID: "lease-b", Repo: "build", Holder: "runner", Bytes: 20, TTL: 60 * time.Second})
	if err := m.SetClock(mirrorTime(1020)); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	count, err := m.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if count != 1 {
		t.Fatalf("expired count = %d, want 1", count)
	}
	if _, ok := m.Lookup("lease-a"); ok {
		t.Fatal("expired lease is still visible")
	}
	if _, ok := m.Lookup("lease-b"); !ok {
		t.Fatal("lease that is not due disappeared")
	}
	count, err = m.Expire()
	if err != nil {
		t.Fatalf("second Expire: %v", err)
	}
	if count != 0 {
		t.Fatalf("second expired count = %d, want 0", count)
	}
	if stats := m.Stats(); stats.Expired != 1 || stats.Active != 1 {
		t.Fatalf("stats = %+v, want one expiry and one live lease", stats)
	}
}

func TestExpireSkipsLeasesBeforeDeadline(t *testing.T) {
	m := newMirror(t)
	lease := acquireLease(t, m, impl.LeaseRequest{ID: "lease-1", Repo: "build", Holder: "runner", Bytes: 10, TTL: 30 * time.Second})
	if err := m.SetClock(mirrorTime(1029)); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	count, err := m.Expire()
	if err != nil {
		t.Fatalf("Expire before deadline: %v", err)
	}
	if count != 0 {
		t.Fatalf("expired count = %d, want 0 one second before the deadline", count)
	}
	if quota := m.Quota("build"); quota.Used != 10 || quota.ActiveLeases != 1 {
		t.Fatalf("quota = %+v, want the lease still reserved", quota)
	}
	if err := m.SetClock(mirrorTime(1030)); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	if _, err := m.Renew(lease, 10*time.Second); !errors.Is(err, impl.ErrMirrorLeaseDue) {
		t.Fatalf("renew at the deadline error = %v, want ErrMirrorLeaseDue", err)
	}
	if err := m.Commit(lease); !errors.Is(err, impl.ErrMirrorLeaseDue) {
		t.Fatalf("commit at the deadline error = %v, want ErrMirrorLeaseDue", err)
	}
	if err := m.Release(lease); !errors.Is(err, impl.ErrMirrorLeaseDue) {
		t.Fatalf("release at the deadline error = %v, want ErrMirrorLeaseDue", err)
	}
	count, err = m.Expire()
	if err != nil {
		t.Fatalf("Expire at the deadline: %v", err)
	}
	if count != 1 {
		t.Fatalf("expired count = %d, want 1 at the deadline", count)
	}
	if quota := m.Quota("build"); quota.Used != 0 || quota.ActiveLeases != 0 {
		t.Fatalf("quota after expiry = %+v, want the reservation reclaimed", quota)
	}
}

func TestCommitRemovesLease(t *testing.T) {
	m := newMirror(t)
	lease := acquireLease(t, m, impl.LeaseRequest{ID: "lease-1", Repo: "build", Holder: "runner", Bytes: 40})
	if err := m.Commit(lease); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if _, ok := m.Lookup("lease-1"); ok {
		t.Fatal("committed lease is still visible")
	}
	if err := m.Commit(lease); !errors.Is(err, impl.ErrMirrorLeaseAbsent) {
		t.Fatalf("second commit error = %v, want ErrMirrorLeaseAbsent", err)
	}
	if err := m.Release(lease); !errors.Is(err, impl.ErrMirrorLeaseAbsent) {
		t.Fatalf("release after commit error = %v, want ErrMirrorLeaseAbsent", err)
	}
	if stats := m.Stats(); stats.Committed != 1 {
		t.Fatalf("commit count = %d, want 1", stats.Committed)
	}
}

func TestQuotaReportsPerRepoUsage(t *testing.T) {
	m := newMirror(t)
	if err := m.SetQuota("alpha", 300); err != nil {
		t.Fatalf("SetQuota: %v", err)
	}
	alpha := acquireLease(t, m, impl.LeaseRequest{ID: "alpha-1", Repo: "alpha", Holder: "runner", Bytes: 200})
	acquireLease(t, m, impl.LeaseRequest{ID: "beta-1", Repo: "beta", Holder: "runner", Bytes: 100})
	alphaQuota := m.Quota("alpha")
	if alphaQuota.Limit != 300 || alphaQuota.Used != 200 || alphaQuota.Available != 100 || alphaQuota.ActiveLeases != 1 {
		t.Fatalf("alpha quota = %+v, want limit 300 used 200", alphaQuota)
	}
	betaQuota := m.Quota("beta")
	if betaQuota.Limit != 1000 || betaQuota.Used != 100 || betaQuota.Available != 900 || betaQuota.ActiveLeases != 1 {
		t.Fatalf("beta quota = %+v, want its own default quota", betaQuota)
	}
	gammaQuota := m.Quota("gamma")
	if gammaQuota.Limit != 1000 || gammaQuota.Used != 0 || gammaQuota.Available != 1000 || gammaQuota.ActiveLeases != 0 {
		t.Fatalf("gamma quota = %+v, want an untouched default quota", gammaQuota)
	}
	if err := m.Release(alpha); err != nil {
		t.Fatalf("Release: %v", err)
	}
	alphaQuota = m.Quota("alpha")
	if alphaQuota.Used != 0 || alphaQuota.Available != 300 || alphaQuota.ActiveLeases != 0 {
		t.Fatalf("alpha quota after release = %+v, want all 300 bytes back", alphaQuota)
	}
	if betaQuota = m.Quota("beta"); betaQuota.Used != 100 || betaQuota.ActiveLeases != 1 {
		t.Fatalf("beta quota changed with an unrelated release: %+v", betaQuota)
	}
}

func TestConcurrentReleaseAndExpireDoNotPanic(t *testing.T) {
	m := newMirror(t)
	leases := make([]impl.Lease, 8)
	for i := range leases {
		leases[i] = acquireLease(t, m, impl.LeaseRequest{
			ID:     fmt.Sprintf("lease-%d", i),
			Repo:   "shared",
			Holder: "runner",
			Bytes:  10,
		})
	}
	var wg sync.WaitGroup
	releaseErrs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			if err := m.Release(leases[index]); err != nil {
				releaseErrs <- err
			}
		}(i)
	}
	wg.Wait()
	close(releaseErrs)
	for err := range releaseErrs {
		t.Fatalf("concurrent Release: %v", err)
	}
	if err := m.SetClock(mirrorTime(1040)); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	expireErrs := make(chan error, 4)
	expiredCounts := make(chan int, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			count, err := m.Expire()
			if err != nil {
				expireErrs <- err
				return
			}
			expiredCounts <- count
		}()
	}
	wg.Wait()
	close(expireErrs)
	close(expiredCounts)
	for err := range expireErrs {
		t.Fatalf("concurrent Expire: %v", err)
	}
	totalExpired := 0
	for count := range expiredCounts {
		totalExpired += count
	}
	if totalExpired != 4 {
		t.Fatalf("expired total = %d, want exactly 4", totalExpired)
	}
	stats := m.Stats()
	if stats.Acquired != 8 || stats.Released != 4 || stats.Expired != 4 {
		t.Fatalf("stats = %+v, want eight acquisitions split evenly between release and expiry", stats)
	}
}

func TestMirrorSnapshotRestoreRebindsHandles(t *testing.T) {
	m := newMirror(t)
	lease := acquireLease(t, m, impl.LeaseRequest{ID: "lease-1", Repo: "build", Holder: "runner-a", Bytes: 40})
	data, err := m.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	restored := impl.NewArtifactLeaseMirror(impl.LeaseConfig{
		DefaultRepoQuota: 5000,
		MaxLeases:        32,
		DefaultTTL:       time.Minute,
		MaxTTL:           10 * time.Minute,
	})
	if err := restored.SetClock(mirrorTime(2000)); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	stored, ok := restored.Lookup("lease-1")
	if !ok {
		t.Fatal("restored mirror lost the lease")
	}
	if stored.Generation <= lease.Generation || stored.Generation != restored.Generation() {
		t.Fatalf("restored generation = %d, mirror generation = %d, previous = %d", stored.Generation, restored.Generation(), lease.Generation)
	}
	if !stored.Expires.Equal(mirrorTime(1030)) || stored.Bytes != 40 || stored.Holder != "runner-a" {
		t.Fatalf("restored lease = %+v, want the original deadline and size", stored)
	}
	quota := restored.Quota("build")
	if quota.Limit != 1000 || quota.Used != 40 || quota.Available != 960 || quota.ActiveLeases != 1 {
		t.Fatalf("restored quota = %+v, want the snapshotted quota", quota)
	}
	if _, err := restored.Renew(lease, 10*time.Second); !errors.Is(err, impl.ErrMirrorHandleStale) {
		t.Fatalf("renew with a pre-restore handle error = %v, want ErrMirrorHandleStale", err)
	}
	renewed, err := restored.Renew(stored, 10*time.Second)
	if err != nil {
		t.Fatalf("renew with the restored handle: %v", err)
	}
	if !renewed.Expires.Equal(mirrorTime(1040)) {
		t.Fatalf("renewed deadline = %v, want %v", renewed.Expires, mirrorTime(1040))
	}
	stats := restored.Stats()
	if stats.Active != 1 || stats.BytesHeld != 40 {
		t.Fatalf("restored stats = %+v, want one live lease and 40 held bytes", stats)
	}
}

func TestMirrorRestoreRejectsUnreadableSnapshot(t *testing.T) {
	m := newMirror(t)
	acquireLease(t, m, impl.LeaseRequest{ID: "lease-1", Repo: "build", Holder: "runner", Bytes: 40})
	if err := m.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := m.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := m.Restore([]byte("{}")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("empty object error = %v, want ErrBadSnapshot", err)
	}
	data, err := json.Marshal(impl.MirrorSnapshot{Version: 7})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := m.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("unknown version error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := m.Lookup("lease-1"); !ok {
		t.Fatal("rejected restore changed the live lease table")
	}
	if quota := m.Quota("build"); quota.Used != 40 || quota.ActiveLeases != 1 {
		t.Fatalf("quota after rejected restores = %+v, want the original reservation", quota)
	}
}

func TestRestoreRejectsTruncatedSnapshot(t *testing.T) {
	m := newMirror(t)
	base := impl.MirrorSnapshot{
		Version:    1,
		Generation: 3,
		NowNano:    1000,
		Limits:     map[string]int64{"build": 100},
		Used:       map[string]int64{"build": 10},
		Leases: []impl.LeaseSnapshotEntry{{
			ID:          "lease-a",
			Repo:        "build",
			Holder:      "runner",
			Bytes:       10,
			Generation:  3,
			ExpiresNano: 2000,
		}},
	}
	data, err := json.Marshal(base)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := m.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("half snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := m.Restore(data[:len(data)-1]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("snapshot missing its last byte error = %v, want ErrBadSnapshot", err)
	}
	if err := m.Restore([]byte(`{"version":1,"leases":[`)); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("unterminated snapshot error = %v, want ErrBadSnapshot", err)
	}
}
