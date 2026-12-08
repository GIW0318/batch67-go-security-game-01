package task

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-net-14"
)

func runtimeGuard(t *testing.T, maxPrefixes int) *impl.RAGuardPrefixLease {
	t.Helper()
	g := impl.NewRAGuardPrefixLease(impl.RAConfig{
		MaxPrefixes: maxPrefixes,
		LeaseTTLSec: 30,
		MinHopLimit: 1,
		MaxHopLimit: 10,
		MinMTU:      1280,
		MaxMTU:      9000,
	})
	for _, port := range []string{"eth0", "eth1", "eth2", "eth3"} {
		if err := g.SetTrustedPort(port, true); err != nil {
			t.Fatalf("trust %s: %v", port, err)
		}
	}
	return g
}

func runtimeRA(port, prefix string, now int64) impl.RAAdvertisement {
	return impl.RAAdvertisement{
		Port:           port,
		Prefix:         prefix,
		PrefixLen:      64,
		HopLimit:       64,
		MTU:            1500,
		RetransTimer:   1000,
		RouterLifetime: 1800,
	}
}

func TestRuntimeRejectsUntrustedAndOutOfBoundsWithoutStateChange(t *testing.T) {
	g := runtimeGuard(t, 2048)
	now := int64(1000)

	var rejected int64
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ra := runtimeRA("rogue", fmt.Sprintf("2001:db8:%x::", i), now)
			if _, err := g.ProcessAdvertisement(ra, now); !errors.Is(err, impl.ErrUntrustedPort) {
				t.Errorf("untrusted sample accepted: %v", err)
				return
			}
			atomic.AddInt64(&rejected, 1)
		}(i)
	}
	wg.Wait()
	if rejected != 64 || len(g.ActivePrefixes()) != 0 {
		t.Fatalf("untrusted rejected=%d active=%d", rejected, len(g.ActivePrefixes()))
	}

	valid := runtimeRA("eth0", "2001:db8::", now)
	if _, err := g.ProcessAdvertisement(valid, now); err != nil {
		t.Fatalf("seed lease: %v", err)
	}
	bounds := []struct {
		name string
		edit func(*impl.RAAdvertisement)
		want error
	}{
		{"hop-low", func(ra *impl.RAAdvertisement) { ra.HopLimit = 0 }, impl.ErrHopLimit},
		{"hop-high", func(ra *impl.RAAdvertisement) { ra.HopLimit = 11 }, impl.ErrHopLimit},
		{"mtu-low", func(ra *impl.RAAdvertisement) { ra.MTU = 1279 }, impl.ErrMTU},
		{"mtu-high", func(ra *impl.RAAdvertisement) { ra.MTU = 9001 }, impl.ErrMTU},
		{"retrans-negative", func(ra *impl.RAAdvertisement) { ra.RetransTimer = -1 }, impl.ErrInvalidRequest},
		{"retrans-overflow", func(ra *impl.RAAdvertisement) { ra.RetransTimer = 1 << 40 }, impl.ErrInvalidRequest},
	}
	for _, sample := range bounds {
		ra := valid
		ra.Port = "eth1"
		sample.edit(&ra)
		if _, err := g.ProcessAdvertisement(ra, now); !errors.Is(err, sample.want) {
			t.Fatalf("%s error=%v want=%v", sample.name, err, sample.want)
		}
	}
	stored, ok := g.Lease("2001:db8::", 64)
	if !ok || stored.Port != "eth0" || stored.ExpiresAt != 1030 {
		t.Fatalf("invalid advertisements changed lease: %+v ok=%v", stored, ok)
	}
}

func TestRuntimeTakeoverAndRevokeLeaveNoResidualState(t *testing.T) {
	g := runtimeGuard(t, 2048)
	if _, err := g.ProcessAdvertisement(runtimeRA("eth0", "2001:db8::", 1000), 1000); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := g.ProcessAdvertisement(runtimeRA("eth1", "2001:db8::", 1029), 1029); !errors.Is(err, impl.ErrLeaseConflict) {
		t.Fatalf("early takeover error=%v", err)
	}
	lease, err := g.ProcessAdvertisement(runtimeRA("eth1", "2001:db8::", 1030), 1030)
	if err != nil || lease.Port != "eth1" || lease.ExpiresAt != 1060 {
		t.Fatalf("expired takeover lease=%+v err=%v", lease, err)
	}
	if err := g.RevokePrefix("2001:db8::", 64); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if active := g.ActivePrefixes(); len(active) != 0 {
		t.Fatalf("revocation left active leases: %+v", active)
	}
	if _, ok := g.Lease("2001:db8::", 64); ok {
		t.Fatal("revocation left a queryable lease")
	}
	if _, err := g.ProcessAdvertisement(runtimeRA("eth2", "2001:db8::", 1031), 1031); err != nil {
		t.Fatalf("post-revoke claim: %v", err)
	}
}

func TestRuntimeConcurrentRenewRevokeIsLinearizable(t *testing.T) {
	g := runtimeGuard(t, 2048)
	const prefix = "2001:db8::"
	if _, err := g.ProcessAdvertisement(runtimeRA("eth0", prefix, 1000), 1000); err != nil {
		t.Fatalf("seed: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			_, err := g.ProcessAdvertisement(runtimeRA("eth0", prefix, int64(1001+i)), int64(1001+i))
			if err != nil && !errors.Is(err, impl.ErrLeaseNotFound) && !errors.Is(err, impl.ErrLeaseConflict) {
				t.Errorf("renew error: %v", err)
			}
		}(i)
		go func() {
			defer wg.Done()
			if err := g.RevokePrefix(prefix, 64); err != nil && !errors.Is(err, impl.ErrLeaseNotFound) {
				t.Errorf("revoke error: %v", err)
			}
		}()
	}
	wg.Wait()

	active := g.ActivePrefixes()
	if len(active) > 1 {
		t.Fatalf("active=%d after interleaved renew/revoke", len(active))
	}
	if len(active) == 1 {
		if active[0].Port != "eth0" || active[0].Prefix != prefix {
			t.Fatalf("inconsistent active lease: %+v", active[0])
		}
	}
}

func TestRuntimeLeaseTableNeverExceedsHardLimit(t *testing.T) {
	g := runtimeGuard(t, 4096)
	const limit = 2048
	for i := 0; i < limit; i++ {
		prefix := fmt.Sprintf("2001:db8:%x::", i)
		if _, err := g.ProcessAdvertisement(runtimeRA("eth0", prefix, 1000), 1000); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}
	if got := len(g.ActivePrefixes()); got != limit {
		t.Fatalf("active=%d want=%d", got, limit)
	}
	if _, err := g.ProcessAdvertisement(runtimeRA("eth0", "2001:db9::", 1000), 1000); !errors.Is(err, impl.ErrLeaseTableFull) {
		t.Fatalf("over-limit error=%v", err)
	}
	if err := g.RevokePrefix("2001:db8:0::", 64); err != nil {
		t.Fatalf("revoke at capacity: %v", err)
	}
	if _, err := g.ProcessAdvertisement(runtimeRA("eth0", "2001:db9::", 1000), 1000); err != nil {
		t.Fatalf("claim after free slot: %v", err)
	}
}

func TestRuntimeConvergenceAndSnapshotUnderLoad(t *testing.T) {
	g := runtimeGuard(t, 2048)
	start := time.Now()
	lease, err := g.ProcessAdvertisement(runtimeRA("eth0", "2001:db8::", 1000), 1000)
	if err != nil {
		t.Fatalf("new prefix: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("new prefix convergence took %s", elapsed)
	}
	if !lease.Active || lease.ExpiresAt != 1030 {
		t.Fatalf("new lease not immediately active: %+v", lease)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 256)
	for i := 0; i < 256; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			prefix := fmt.Sprintf("2001:db8:%x::", i+1)
			if i%2 == 0 {
				_, err := g.ProcessAdvertisement(runtimeRA("eth1", prefix, 1000), 1000)
				errCh <- err
				return
			}
			if _, err := g.Snapshot(); err != nil {
				errCh <- err
				return
			}
			errCh <- g.RevokePrefix(prefix, 64)
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil && !errors.Is(err, impl.ErrLeaseNotFound) {
			t.Fatalf("snapshot/load error: %v", err)
		}
	}
	data, err := g.Snapshot()
	if err != nil || len(data) == 0 {
		t.Fatalf("final snapshot len=%d err=%v", len(data), err)
	}
	restored := runtimeGuard(t, 2048)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got := len(restored.ActivePrefixes()); got != len(g.ActivePrefixes()) {
		t.Fatalf("restored active=%d want=%d", got, len(g.ActivePrefixes()))
	}
}

func TestRuntimeCanonicalPrefixOwnership(t *testing.T) {
	g := runtimeGuard(t, 2048)
	if _, err := g.ProcessAdvertisement(runtimeRA("eth0", "2001:db8::1", 1000), 1000); err != nil {
		t.Fatalf("host-bit prefix: %v", err)
	}
	for _, alias := range []string{"2001:db8::", "2001:0db8:0:0:0:0:0:0", "2001:DB8::"} {
		lease, ok := g.Lease(alias, 64)
		if !ok || lease.Prefix != "2001:db8::" || lease.Port != "eth0" {
			t.Fatalf("alias %q lookup=%+v ok=%v", alias, lease, ok)
		}
	}
	if _, err := g.ProcessAdvertisement(runtimeRA("eth1", "2001:db8::2", 1000), 1000); !errors.Is(err, impl.ErrLeaseConflict) {
		t.Fatalf("alias takeover error=%v", err)
	}
	if got := len(g.ActivePrefixes()); got != 1 {
		t.Fatalf("aliases created %d leases", got)
	}
}

func TestRuntimeUntrustingPortRevokesOwnedLeases(t *testing.T) {
	g := runtimeGuard(t, 2048)
	if _, err := g.ProcessAdvertisement(runtimeRA("eth0", "2001:db8::", 1000), 1000); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := g.SetTrustedPort("eth0", false); err != nil {
		t.Fatalf("untrust: %v", err)
	}
	if active := g.ActivePrefixes(); len(active) != 0 {
		t.Fatalf("untrusted port retains leases: %+v", active)
	}
	if _, err := g.ProcessAdvertisement(runtimeRA("eth0", "2001:db8::", 1000), 1000); !errors.Is(err, impl.ErrUntrustedPort) {
		t.Fatalf("untrusted re-advertisement error=%v", err)
	}
}

func TestRuntimeExactExpiryAndOverflow(t *testing.T) {
	g := runtimeGuard(t, 2048)
	if _, err := g.ProcessAdvertisement(runtimeRA("eth0", "2001:db8::", 1000), 1000); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := g.ProcessAdvertisement(runtimeRA("eth1", "2001:db8::", 1029), 1029); !errors.Is(err, impl.ErrLeaseConflict) {
		t.Fatalf("pre-expiry conflict error=%v", err)
	}
	if lease, err := g.ProcessAdvertisement(runtimeRA("eth1", "2001:db8::", 1030), 1030); err != nil || lease.Port != "eth1" {
		t.Fatalf("exact-expiry takeover lease=%+v err=%v", lease, err)
	}

	overflow := runtimeGuard(t, 2048)
	if lease, err := overflow.ProcessAdvertisement(runtimeRA("eth2", "2001:db9::", int64(1<<63-1)), int64(1<<63-1)); err != nil || lease.ExpiresAt != int64(1<<63-1) {
		t.Fatalf("overflow lease=%+v err=%v", lease, err)
	}
}

func TestRuntimeMalformedRestoreKeepsState(t *testing.T) {
	g := runtimeGuard(t, 4)
	if _, err := g.ProcessAdvertisement(runtimeRA("eth0", "2001:db8::", 1000), 1000); err != nil {
		t.Fatalf("seed: %v", err)
	}
	for _, bad := range [][]byte{
		nil,
		[]byte(""),
		[]byte("{"),
		[]byte("null"),
		[]byte(`{"version":1,"trusted_ports":[],"leases":[{"Prefix":"2001:db8::","PrefixLen":64,"Port":"eth0","ExpiresAt":1030,"Active":true}],"stats":{}}`),
		[]byte(`{"version":1,"trusted_ports":["eth0","eth0"],"leases":[],"stats":{}}`),
	} {
		if err := g.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("restore %.80q error=%v", bad, err)
		}
		if lease, ok := g.Lease("2001:db8::", 64); !ok || lease.Port != "eth0" {
			t.Fatalf("failed restore changed state: %+v ok=%v", lease, ok)
		}
	}
}

func TestRuntimeFullTableConcurrentClaims(t *testing.T) {
	g := runtimeGuard(t, 1)
	if _, err := g.ProcessAdvertisement(runtimeRA("eth0", "2001:db8::", 1000), 1000); err != nil {
		t.Fatalf("seed: %v", err)
	}
	var wg sync.WaitGroup
	errCh := make(chan error, 64)
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := g.ProcessAdvertisement(runtimeRA("eth1", fmt.Sprintf("2001:db9:%x::", i+1), 1000), 1000)
			errCh <- err
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if !errors.Is(err, impl.ErrLeaseTableFull) {
			t.Fatalf("full-table error=%v", err)
		}
	}
	if got := len(g.ActivePrefixes()); got != 1 {
		t.Fatalf("full table active=%d", got)
	}
}

func TestRuntimePacketSampleTrace(t *testing.T) {
	g := runtimeGuard(t, 2048)
	const prefix = "2001:db8::"

	samples := []struct {
		name  string
		edit  func(*impl.RAAdvertisement)
		now   int64
		want  error
		owner string
	}{
		{"untrusted", func(ra *impl.RAAdvertisement) { ra.Port = "rogue" }, 1000, impl.ErrUntrustedPort, ""},
		{"hop-low", func(ra *impl.RAAdvertisement) { ra.HopLimit = 0 }, 1000, impl.ErrHopLimit, ""},
		{"mtu-high", func(ra *impl.RAAdvertisement) { ra.MTU = 9001 }, 1000, impl.ErrMTU, ""},
		{"retrans-overflow", func(ra *impl.RAAdvertisement) { ra.RetransTimer = 1 << 40 }, 1000, impl.ErrInvalidRequest, ""},
		{"trusted-create", func(ra *impl.RAAdvertisement) { ra.Port = "eth0" }, 1000, nil, "eth0"},
		{"other-port-early", func(ra *impl.RAAdvertisement) { ra.Port = "eth1" }, 1029, impl.ErrLeaseConflict, "eth0"},
		{"expired-takeover", func(ra *impl.RAAdvertisement) { ra.Port = "eth1" }, 1030, nil, "eth1"},
		{"revoke", func(*impl.RAAdvertisement) {}, 1031, nil, ""},
	}

	for _, sample := range samples {
		ra := runtimeRA("eth0", prefix, sample.now)
		sample.edit(&ra)
		var lease impl.RAPrefixLease
		var err error
		if sample.name == "revoke" {
			err = g.RevokePrefix(prefix, 64)
		} else {
			lease, err = g.ProcessAdvertisement(ra, sample.now)
		}
		if !errors.Is(err, sample.want) {
			t.Fatalf("%s error=%v want=%v", sample.name, err, sample.want)
		}
		active := g.ActivePrefixes()
		owner := ""
		expiry := int64(0)
		if len(active) == 1 {
			owner = active[0].Port
			expiry = active[0].ExpiresAt
		}
		if owner != sample.owner {
			t.Fatalf("%s owner=%q want=%q", sample.name, owner, sample.owner)
		}
		errText := ""
		if err != nil {
			errText = err.Error()
		}
		t.Logf(`{"sample":%q,"port":%q,"prefix":%q,"now":%d,"accepted":%t,"error":%q,"active":%d,"owner":%q,"expiry":%d,"lease":%+v}`,
			sample.name, ra.Port, prefix, sample.now, err == nil, errText, len(active), owner, expiry, lease)
	}
	if stats := g.Stats(); stats.Accepted != 2 || stats.Rejected != 5 || stats.Revoked != 1 {
		t.Fatalf("sampled stats=%+v", stats)
	}
}
