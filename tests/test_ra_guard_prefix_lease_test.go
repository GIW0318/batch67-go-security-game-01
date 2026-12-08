package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-net-14"
)

func newRAGuard(t *testing.T) *impl.RAGuardPrefixLease {
	t.Helper()
	g := impl.NewRAGuardPrefixLease(impl.RAConfig{
		MaxPrefixes: 4,
		LeaseTTLSec: 30,
		MinHopLimit: 1,
		MaxHopLimit: 10,
		MinMTU:      1280,
		MaxMTU:      9000,
	})
	if err := g.SetTrustedPort("eth0", true); err != nil {
		t.Fatalf("SetTrustedPort failed: %v", err)
	}
	return g
}

func validRA(port, prefix string, prefixLen int) impl.RAAdvertisement {
	return impl.RAAdvertisement{
		Port:           port,
		Prefix:         prefix,
		PrefixLen:      prefixLen,
		HopLimit:       64,
		MTU:            1500,
		RetransTimer:   1000,
		RouterLifetime: 1800,
	}
}

func TestConfigAndTrustedPort(t *testing.T) {
	cfg := impl.RAConfig{MaxPrefixes: 4, LeaseTTLSec: 30, MinHopLimit: 1, MaxHopLimit: 10, MinMTU: 1280, MaxMTU: 9000}
	g := impl.NewRAGuardPrefixLease(cfg)
	if got := g.Config(); got != cfg {
		t.Fatalf("Config = %+v, want %+v", got, cfg)
	}
	if err := g.SetTrustedPort("", true); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank port error = %v, want ErrInvalidRequest", err)
	}
	if err := g.SetTrustedPort("eth0", true); err != nil {
		t.Fatalf("SetTrustedPort failed: %v", err)
	}
	lease, err := g.ProcessAdvertisement(validRA("eth0", "2001:db8::", 64), 1000)
	if err != nil {
		t.Fatalf("ProcessAdvertisement failed: %v", err)
	}
	if lease.Prefix != "2001:db8::" || lease.PrefixLen != 64 || lease.Port != "eth0" {
		t.Fatalf("lease = %+v, want prefix bound to eth0", lease)
	}
}

func TestUntrustedPortRejected(t *testing.T) {
	g := newRAGuard(t)
	if _, err := g.ProcessAdvertisement(validRA("eth1", "2001:db8::", 64), 1000); !errors.Is(err, impl.ErrUntrustedPort) {
		t.Fatalf("untrusted port error = %v, want ErrUntrustedPort", err)
	}
	if _, ok := g.Lease("2001:db8::", 64); ok {
		t.Fatal("untrusted advertisement created a lease")
	}
	if stats := g.Stats(); stats.Rejected == 0 {
		t.Fatalf("rejected = %d, want at least one", stats.Rejected)
	}
}

func TestInvalidPrefixRejected(t *testing.T) {
	g := newRAGuard(t)
	for _, item := range []struct {
		prefix string
		length int
	}{
		{"", 64},
		{"2001:db8::", -1},
		{"2001:db8::", 129},
	} {
		if _, err := g.ProcessAdvertisement(validRA("eth0", item.prefix, item.length), 1000); !errors.Is(err, impl.ErrInvalidPrefix) {
			t.Fatalf("prefix %q/%d error = %v, want ErrInvalidPrefix", item.prefix, item.length, err)
		}
	}
}

func TestHopLimitBounds(t *testing.T) {
	g := newRAGuard(t)
	low := validRA("eth0", "2001:db8::", 64)
	low.HopLimit = 0
	if _, err := g.ProcessAdvertisement(low, 1000); !errors.Is(err, impl.ErrHopLimit) {
		t.Fatalf("low hop limit error = %v, want ErrHopLimit", err)
	}
	high := validRA("eth0", "2001:db8::", 64)
	high.HopLimit = 11
	if _, err := g.ProcessAdvertisement(high, 1000); !errors.Is(err, impl.ErrHopLimit) {
		t.Fatalf("high hop limit error = %v, want ErrHopLimit", err)
	}
}

func TestMTUBounds(t *testing.T) {
	g := newRAGuard(t)
	low := validRA("eth0", "2001:db8::", 64)
	low.MTU = 1279
	if _, err := g.ProcessAdvertisement(low, 1000); !errors.Is(err, impl.ErrMTU) {
		t.Fatalf("low mtu error = %v, want ErrMTU", err)
	}
	high := validRA("eth0", "2001:db8::", 64)
	high.MTU = 9001
	if _, err := g.ProcessAdvertisement(high, 1000); !errors.Is(err, impl.ErrMTU) {
		t.Fatalf("high mtu error = %v, want ErrMTU", err)
	}
}

func TestCreateLease(t *testing.T) {
	g := newRAGuard(t)
	lease, err := g.ProcessAdvertisement(validRA("eth0", "2001:db8::", 64), 1000)
	if err != nil {
		t.Fatalf("ProcessAdvertisement failed: %v", err)
	}
	if !lease.Active || lease.ExpiresAt != 1030 {
		t.Fatalf("lease = %+v, want active until 1030", lease)
	}
	stored, ok := g.Lease("2001:db8::", 64)
	if !ok || stored.Port != "eth0" || !stored.Active {
		t.Fatalf("stored lease = %+v/%v, want active eth0 lease", stored, ok)
	}
	if active := g.ActivePrefixes(); len(active) != 1 || active[0].Prefix != "2001:db8::" {
		t.Fatalf("active prefixes = %+v, want one prefix", active)
	}
}

func TestRenewSamePort(t *testing.T) {
	g := newRAGuard(t)
	if _, err := g.ProcessAdvertisement(validRA("eth0", "2001:db8::", 64), 1000); err != nil {
		t.Fatalf("initial advertisement failed: %v", err)
	}
	renewed, err := g.ProcessAdvertisement(validRA("eth0", "2001:db8::", 64), 1010)
	if err != nil {
		t.Fatalf("renewal failed: %v", err)
	}
	if renewed.ExpiresAt != 1040 {
		t.Fatalf("renewed expiry = %d, want 1040", renewed.ExpiresAt)
	}
	if active := g.ActivePrefixes(); len(active) != 1 {
		t.Fatalf("active prefixes = %d, want 1 after renewal", len(active))
	}
}

func TestOtherPortCannotTakeOver(t *testing.T) {
	g := newRAGuard(t)
	if err := g.SetTrustedPort("eth1", true); err != nil {
		t.Fatalf("SetTrustedPort failed: %v", err)
	}
	if _, err := g.ProcessAdvertisement(validRA("eth0", "2001:db8::", 64), 1000); err != nil {
		t.Fatalf("initial advertisement failed: %v", err)
	}
	if _, err := g.ProcessAdvertisement(validRA("eth1", "2001:db8::", 64), 1010); !errors.Is(err, impl.ErrLeaseConflict) {
		t.Fatalf("takeover error = %v, want ErrLeaseConflict", err)
	}
	stored, ok := g.Lease("2001:db8::", 64)
	if !ok || stored.Port != "eth0" {
		t.Fatalf("stored lease = %+v/%v, want eth0 to keep the prefix", stored, ok)
	}
}

func TestExpiredLeaseCanBeTakenOver(t *testing.T) {
	g := newRAGuard(t)
	if err := g.SetTrustedPort("eth1", true); err != nil {
		t.Fatalf("SetTrustedPort failed: %v", err)
	}
	if _, err := g.ProcessAdvertisement(validRA("eth0", "2001:db8::", 64), 1000); err != nil {
		t.Fatalf("initial advertisement failed: %v", err)
	}
	lease, err := g.ProcessAdvertisement(validRA("eth1", "2001:db8::", 64), 1031)
	if err != nil {
		t.Fatalf("expired lease takeover failed: %v", err)
	}
	if lease.Port != "eth1" || lease.ExpiresAt != 1061 {
		t.Fatalf("lease = %+v, want eth1 until 1061", lease)
	}
}

func TestRevokePrefix(t *testing.T) {
	g := newRAGuard(t)
	if err := g.RevokePrefix("2001:db8::", 64); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("missing revoke error = %v, want ErrLeaseNotFound", err)
	}
	if _, err := g.ProcessAdvertisement(validRA("eth0", "2001:db8::", 64), 1000); err != nil {
		t.Fatalf("advertisement failed: %v", err)
	}
	if err := g.RevokePrefix("2001:db8::", 64); err != nil {
		t.Fatalf("RevokePrefix failed: %v", err)
	}
	if stored, ok := g.Lease("2001:db8::", 64); ok && stored.Active {
		t.Fatalf("revoked lease = %+v, want inactive", stored)
	}
	if active := g.ActivePrefixes(); len(active) != 0 {
		t.Fatalf("active prefixes = %+v, want none after revocation", active)
	}
}

func TestPurgeExpired(t *testing.T) {
	g := newRAGuard(t)
	if _, err := g.ProcessAdvertisement(validRA("eth0", "2001:db8::", 64), 1000); err != nil {
		t.Fatalf("advertisement failed: %v", err)
	}
	if removed := g.PurgeExpired(1000); removed != 0 {
		t.Fatalf("early purge removed %d, want 0", removed)
	}
	if removed := g.PurgeExpired(1031); removed == 0 {
		t.Fatal("purge removed no expired lease")
	}
	if _, ok := g.Lease("2001:db8::", 64); ok {
		t.Fatal("expired lease is still stored after purge")
	}
}

func TestLeaseTableLimit(t *testing.T) {
	g := impl.NewRAGuardPrefixLease(impl.RAConfig{MaxPrefixes: 1, LeaseTTLSec: 30, MinHopLimit: 1, MaxHopLimit: 10, MinMTU: 1280, MaxMTU: 9000})
	if err := g.SetTrustedPort("eth0", true); err != nil {
		t.Fatalf("SetTrustedPort failed: %v", err)
	}
	if _, err := g.ProcessAdvertisement(validRA("eth0", "2001:db8::", 64), 1000); err != nil {
		t.Fatalf("first advertisement failed: %v", err)
	}
	if _, err := g.ProcessAdvertisement(validRA("eth0", "2001:db8:1::", 64), 1000); !errors.Is(err, impl.ErrLeaseTableFull) {
		t.Fatalf("table full error = %v, want ErrLeaseTableFull", err)
	}
	if err := g.RevokePrefix("2001:db8::", 64); err != nil {
		t.Fatalf("RevokePrefix failed: %v", err)
	}
	if _, err := g.ProcessAdvertisement(validRA("eth0", "2001:db8:1::", 64), 1000); err != nil {
		t.Fatalf("advertisement after revocation failed: %v", err)
	}
}

func TestSnapshotRestore(t *testing.T) {
	g := newRAGuard(t)
	if _, err := g.ProcessAdvertisement(validRA("eth0", "2001:db8::", 64), 1000); err != nil {
		t.Fatalf("advertisement failed: %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no data")
	}
	restored := impl.NewRAGuardPrefixLease(impl.RAConfig{MaxPrefixes: 4, LeaseTTLSec: 30, MinHopLimit: 1, MaxHopLimit: 10, MinMTU: 1280, MaxMTU: 9000})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if lease, ok := restored.Lease("2001:db8::", 64); !ok || !lease.Active || lease.Port != "eth0" {
		t.Fatalf("restored lease = %+v/%v, want active eth0 lease", lease, ok)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := restored.Lease("2001:db8::", 64); !ok {
		t.Fatal("failed restore dropped the existing state")
	}
}

func TestStatsAndActivePrefixes(t *testing.T) {
	g := newRAGuard(t)
	if _, err := g.ProcessAdvertisement(validRA("eth0", "2001:db8::", 64), 1000); err != nil {
		t.Fatalf("first advertisement failed: %v", err)
	}
	if _, err := g.ProcessAdvertisement(validRA("eth1", "2001:db8:1::", 64), 1000); !errors.Is(err, impl.ErrUntrustedPort) {
		t.Fatalf("expected untrusted port error, got %v", err)
	}
	if err := g.RevokePrefix("2001:db8::", 64); err != nil {
		t.Fatalf("RevokePrefix failed: %v", err)
	}
	stats := g.Stats()
	if stats.Advertisements != 2 || stats.Accepted != 1 || stats.Rejected != 1 || stats.Revoked != 1 {
		t.Fatalf("stats = %+v, want 2 advertisements, 1 accepted, 1 rejected, 1 revoked", stats)
	}
	if active := g.ActivePrefixes(); len(active) != 0 {
		t.Fatalf("active prefixes = %+v, want none", active)
	}
}

func TestConcurrentClaimsOnlyOneWins(t *testing.T) {
	g := newRAGuard(t)
	const workers = 16
	for i := 0; i < workers; i += 1 {
		if err := g.SetTrustedPort(fmt.Sprintf("eth%d", i), true); err != nil {
			t.Fatalf("SetTrustedPort failed: %v", err)
		}
	}
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i += 1 {
		port := fmt.Sprintf("eth%d", i)
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := g.ProcessAdvertisement(validRA(port, "2001:db8::", 64), 1000)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	success := 0
	for err := range errs {
		if err == nil {
			success += 1
			continue
		}
		if !errors.Is(err, impl.ErrLeaseConflict) {
			t.Fatalf("unexpected concurrent error = %v", err)
		}
	}
	if success != 1 {
		t.Fatalf("success = %d, want exactly 1", success)
	}
	if active := g.ActivePrefixes(); len(active) != 1 {
		t.Fatalf("active prefixes = %d, want 1", len(active))
	}
}
