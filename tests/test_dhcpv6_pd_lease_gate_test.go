package task

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-net-21"
)

func maskedPrefix(s string) impl.Prefix {
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return impl.Prefix{}
	}
	p = p.Masked()
	return impl.Prefix{Addr: p.Addr().As16(), Bits: uint8(p.Bits())}
}

func rawPrefix(s string) impl.Prefix {
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return impl.Prefix{}
	}
	return impl.Prefix{Addr: p.Addr().As16(), Bits: uint8(p.Bits())}
}

func childPrefix(base string, childBits int, index uint64) impl.Prefix {
	p, err := netip.ParsePrefix(base)
	if err != nil {
		return impl.Prefix{}
	}
	a := p.Masked().Addr().As16()
	v := binary.BigEndian.Uint64(a[8:])
	binary.BigEndian.PutUint64(a[8:], v+index)
	return impl.Prefix{Addr: a, Bits: uint8(childBits)}
}

func testDUID(id byte) impl.DUID {
	var a [16]byte
	a[0], a[1], a[2], a[3], a[4], a[5] = 0x00, 0x03, 0x00, 0x01, 0x00, id
	return impl.DUID{
		Type:         impl.DUIDTypeLL,
		HardwareType: 1,
		Address:      a,
		AddressLen:   6,
	}
}

func binding(id byte, link string) impl.ClientBinding {
	return impl.ClientBinding{DUID: testDUID(id), IAID: 1, Link: link}
}

func bigConfig() impl.Config {
	return impl.Config{
		Pool:             maskedPrefix("2001:db8:6800::/52"),
		DelegatedBits:    64,
		MaxPrefixes:      4096,
		Quarantine:       30,
		DefaultPreferred: 60,
		DefaultValid:     100,
	}
}

func smallConfig() impl.Config {
	cfg := bigConfig()
	cfg.Pool = maskedPrefix("2001:db8:6800::/56")
	cfg.MaxPrefixes = 256
	return cfg
}

func newGate(t *testing.T, cfg impl.Config) *impl.Dhcpv6PdLeaseGate {
	t.Helper()
	g, err := impl.NewDhcpv6PdLeaseGate(cfg)
	if err != nil {
		t.Fatalf("new gate: %v", err)
	}
	if g == nil {
		t.Fatal("new gate returned nil")
	}
	return g
}

func mustAllocate(t *testing.T, g *impl.Dhcpv6PdLeaseGate, req impl.LeaseRequest) impl.Lease {
	t.Helper()
	lease, err := g.Allocate(req)
	if err != nil {
		t.Fatalf("allocate %+v: %v", req.Binding, err)
	}
	return lease
}

func mustSnapshot(t *testing.T, g *impl.Dhcpv6PdLeaseGate) impl.GateSnapshot {
	t.Helper()
	s, err := g.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	return s
}

func cloneSnapshot(s impl.GateSnapshot) impl.GateSnapshot {
	out := s
	out.Leases = append([]impl.Lease(nil), s.Leases...)
	out.Conflicts = append([]impl.ConflictRecord(nil), s.Conflicts...)
	return out
}

func leaseFingerprint(l impl.Lease) string {
	return fmt.Sprintf("%x/%d/%s", l.Binding.DUID.Address[:l.Binding.DUID.AddressLen], l.Binding.IAID, netip.AddrFrom16(l.Prefix.Addr).String())
}

func leaseSet(leases []impl.Lease) map[string]impl.Lease {
	out := make(map[string]impl.Lease, len(leases))
	for _, l := range leases {
		out[leaseFingerprint(l)] = l
	}
	return out
}

func runConcurrently(t *testing.T, n int, fn func(int)) {
	t.Helper()
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			fn(i)
		}(i)
	}
	close(start)
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("concurrent workload did not finish")
	}
}

func TestAllocateWithHintBindsDUIDAndLink(t *testing.T) {
	g := newGate(t, bigConfig())
	hint := childPrefix("2001:db8:6800::/52", 64, 7)
	b := binding(1, "eth0")
	lease, err := g.Allocate(impl.LeaseRequest{
		Binding:   b,
		Hint:      hint,
		HasHint:   true,
		Preferred: 40,
		Valid:     100,
		Now:       1000,
	})
	if err != nil {
		t.Fatalf("allocate: %v", err)
	}
	if lease.Prefix != hint {
		t.Fatalf("prefix = %v, want %v", lease.Prefix, hint)
	}
	if lease.Binding != b {
		t.Fatalf("binding = %+v, want %+v", lease.Binding, b)
	}
	if lease.State != impl.LeaseBound {
		t.Fatalf("state = %v, want bound", lease.State)
	}
	if lease.Preferred != 40 || lease.Valid != 100 {
		t.Fatalf("lifetimes = %d/%d, want 40/100", lease.Preferred, lease.Valid)
	}
	if lease.BoundAt != 1000 || lease.T1 != 1050 || lease.T2 != 1080 || lease.ExpiresAt != 1100 {
		t.Fatalf("timers = bound %d t1 %d t2 %d exp %d", lease.BoundAt, lease.T1, lease.T2, lease.ExpiresAt)
	}
	owner, ok := g.PrefixOwner(hint)
	if !ok || owner.Binding != b {
		t.Fatalf("owner = %+v/%v, want %+v", owner, ok, b)
	}
	if used, total := g.PoolUsage(); used != 1 || total != 4096 {
		t.Fatalf("usage = %d/%d, want 1/4096", used, total)
	}
	if st := g.Stats(); st.Active != 1 || st.Allocated != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestAllocateWithoutHintUsesLowestFreePrefix(t *testing.T) {
	g := newGate(t, smallConfig())
	first := mustAllocate(t, g, impl.LeaseRequest{Binding: binding(1, "eth0"), Now: 10})
	second := mustAllocate(t, g, impl.LeaseRequest{Binding: binding(2, "eth0"), Now: 10})
	if want := childPrefix("2001:db8:6800::/56", 64, 0); first.Prefix != want {
		t.Fatalf("first prefix = %v, want %v", first.Prefix, want)
	}
	if want := childPrefix("2001:db8:6800::/56", 64, 1); second.Prefix != want {
		t.Fatalf("second prefix = %v, want %v", second.Prefix, want)
	}
	if err := g.Release(impl.ReleaseRequest{Binding: binding(1, "eth0"), Prefix: first.Prefix, Now: 11}); err != nil {
		t.Fatalf("release: %v", err)
	}
	third := mustAllocate(t, g, impl.LeaseRequest{Binding: binding(3, "eth0"), Now: 12})
	if third.Prefix != first.Prefix {
		t.Fatalf("third prefix = %v, want freed %v", third.Prefix, first.Prefix)
	}
}

func TestAllocateDuplicateClientRejected(t *testing.T) {
	g := newGate(t, bigConfig())
	req := impl.LeaseRequest{Binding: binding(1, "eth0"), Hint: childPrefix("2001:db8:6800::/52", 64, 3), HasHint: true, Now: 1000}
	first := mustAllocate(t, g, req)
	req.Hint = childPrefix("2001:db8:6800::/52", 64, 4)
	if _, err := g.Allocate(req); !errors.Is(err, impl.ErrClientBusy) {
		t.Fatalf("duplicate allocate error = %v, want ErrClientBusy", err)
	}
	got, ok := g.LeaseByClient(req.Binding)
	if !ok || got.Prefix != first.Prefix {
		t.Fatalf("lease after duplicate = %+v/%v", got, ok)
	}
	if used, _ := g.PoolUsage(); used != 1 {
		t.Fatalf("usage = %d, want 1", used)
	}
	if st := g.Stats(); st.Allocated != 1 || st.Rejected != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestAllocateSamePrefixToTwoDUIDsRejected(t *testing.T) {
	g := newGate(t, bigConfig())
	hint := childPrefix("2001:db8:6800::/52", 64, 9)
	firstBinding := binding(1, "eth0")
	mustAllocate(t, g, impl.LeaseRequest{Binding: firstBinding, Hint: hint, HasHint: true, Now: 1000})
	if _, err := g.Allocate(impl.LeaseRequest{Binding: binding(2, "eth0"), Hint: hint, HasHint: true, Now: 1001}); !errors.Is(err, impl.ErrHintInUse) {
		t.Fatalf("second allocate error = %v, want ErrHintInUse", err)
	}
	owner, ok := g.PrefixOwner(hint)
	if !ok || owner.Binding != firstBinding {
		t.Fatalf("owner changed to %+v/%v", owner, ok)
	}
	if st := g.Stats(); st.Active != 1 || st.Allocated != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestAllocateSamePrefixDifferentIAIDRejected(t *testing.T) {
	g := newGate(t, bigConfig())
	hint := childPrefix("2001:db8:6800::/52", 64, 11)
	firstBinding := impl.ClientBinding{DUID: testDUID(5), IAID: 1, Link: "eth0"}
	secondBinding := impl.ClientBinding{DUID: testDUID(5), IAID: 2, Link: "eth0"}
	mustAllocate(t, g, impl.LeaseRequest{Binding: firstBinding, Hint: hint, HasHint: true, Now: 1000})
	if _, err := g.Allocate(impl.LeaseRequest{Binding: secondBinding, Hint: hint, HasHint: true, Now: 1000}); !errors.Is(err, impl.ErrHintInUse) {
		t.Fatalf("second IAID allocate error = %v, want ErrHintInUse", err)
	}
	if _, ok := g.LeaseByClient(secondBinding); ok {
		t.Fatal("second IAID unexpectedly holds a lease")
	}
	if _, ok := g.LeaseByClient(firstBinding); !ok {
		t.Fatal("first IAID lost its lease")
	}
}

func TestPrefixHintOutOfPoolRejectedAt100Percent(t *testing.T) {
	g := newGate(t, bigConfig())
	bases := []string{"2001:db8:6900::/64", "2001:db8:6700::/64"}
	accepted := 0
	rejected := 0
	for i := 0; i < 50; i++ {
		hint := childPrefix(bases[i%len(bases)], 64, uint64(i))
		b := impl.ClientBinding{DUID: testDUID(byte(i + 1)), IAID: uint32(i), Link: "eth0"}
		_, err := g.Allocate(impl.LeaseRequest{Binding: b, Hint: hint, HasHint: true, Now: 100})
		if err == nil {
			accepted++
			continue
		}
		if !errors.Is(err, impl.ErrHintOutOfRange) {
			t.Fatalf("case %d error = %v, want ErrHintOutOfRange", i, err)
		}
		rejected++
	}
	if accepted != 0 || rejected != 50 {
		t.Fatalf("accepted=%d rejected=%d, want 0/50", accepted, rejected)
	}
	if used, _ := g.PoolUsage(); used != 0 {
		t.Fatalf("usage = %d, want 0", used)
	}
	if st := g.Stats(); st.Active != 0 || st.Rejected != 50 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestPrefixHintUnalignedRejected(t *testing.T) {
	g := newGate(t, bigConfig())
	unaligned := rawPrefix("2001:db8:6800::1/64")
	if _, err := g.Allocate(impl.LeaseRequest{Binding: binding(1, "eth0"), Hint: unaligned, HasHint: true, Now: 100}); !errors.Is(err, impl.ErrHintOutOfRange) {
		t.Fatalf("unaligned hint error = %v, want ErrHintOutOfRange", err)
	}
	wrongLength := childPrefix("2001:db8:6800::/52", 60, 0)
	if _, err := g.Allocate(impl.LeaseRequest{Binding: binding(2, "eth0"), Hint: wrongLength, HasHint: true, Now: 100}); !errors.Is(err, impl.ErrHintOutOfRange) {
		t.Fatalf("wrong-length hint error = %v, want ErrHintOutOfRange", err)
	}
	if used, _ := g.PoolUsage(); used != 0 {
		t.Fatalf("usage = %d, want 0", used)
	}
}

func TestPrefixHintQuarantinedRejected(t *testing.T) {
	g := newGate(t, bigConfig())
	hint := childPrefix("2001:db8:6800::/52", 64, 12)
	first := binding(1, "eth0")
	mustAllocate(t, g, impl.LeaseRequest{Binding: first, Hint: hint, HasHint: true, Now: 1000})
	rec, err := g.Decline(impl.DeclineRequest{Binding: first, Prefix: hint, Now: 1010, Reason: "duplicate prefix detected"})
	if err != nil {
		t.Fatalf("decline: %v", err)
	}
	if rec.Prefix != hint || rec.Binding != first || rec.DeclinedAt != 1010 || rec.QuarantineUntil != 1040 {
		t.Fatalf("conflict record = %+v", rec)
	}
	if _, ok := g.PrefixOwner(hint); ok {
		t.Fatal("declined prefix still has an owner")
	}
	if _, err := g.Allocate(impl.LeaseRequest{Binding: binding(2, "eth0"), Hint: hint, HasHint: true, Now: 1039}); !errors.Is(err, impl.ErrPrefixQuarantined) {
		t.Fatalf("quarantined hint error = %v, want ErrPrefixQuarantined", err)
	}
	n, err := g.ReclaimExpired(1040)
	if err != nil {
		t.Fatalf("reclaim: %v", err)
	}
	if n != 0 {
		t.Fatalf("reclaimed leases = %d, want 0", n)
	}
	if _, ok := g.QuarantineFor(hint); ok {
		t.Fatal("quarantine record survived its end time")
	}
	lease := mustAllocate(t, g, impl.LeaseRequest{Binding: binding(2, "eth0"), Hint: hint, HasHint: true, Now: 1040})
	if lease.Prefix != hint {
		t.Fatalf("post-quarantine prefix = %v, want %v", lease.Prefix, hint)
	}
	if st := g.Stats(); st.Declined != 1 || st.Conflicts != 0 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestInvalidDUIDRejected(t *testing.T) {
	g := newGate(t, bigConfig())
	var zero impl.DUID
	if _, err := g.Allocate(impl.LeaseRequest{Binding: impl.ClientBinding{DUID: zero, Link: "eth0"}, Now: 100}); !errors.Is(err, impl.ErrBadDUID) {
		t.Fatalf("zero duid allocate error = %v, want ErrBadDUID", err)
	}
	if err := g.ValidateDUID(zero); !errors.Is(err, impl.ErrBadDUID) {
		t.Fatalf("zero duid validate error = %v, want ErrBadDUID", err)
	}
	badLen := testDUID(1)
	badLen.AddressLen = 0
	if err := g.ValidateDUID(badLen); !errors.Is(err, impl.ErrBadDUID) {
		t.Fatalf("empty address duid error = %v, want ErrBadDUID", err)
	}
	uuid := impl.DUID{Type: impl.DUIDTypeUUID, AddressLen: 6}
	if err := g.ValidateDUID(uuid); !errors.Is(err, impl.ErrBadDUID) {
		t.Fatalf("short uuid duid error = %v, want ErrBadDUID", err)
	}
	if used, _ := g.PoolUsage(); used != 0 {
		t.Fatalf("usage = %d, want 0", used)
	}
}

func TestEmptyLinkRejected(t *testing.T) {
	g := newGate(t, bigConfig())
	if _, err := g.Allocate(impl.LeaseRequest{Binding: binding(1, "   "), Now: 100}); !errors.Is(err, impl.ErrBadLink) {
		t.Fatalf("empty link allocate error = %v, want ErrBadLink", err)
	}
	lease := mustAllocate(t, g, impl.LeaseRequest{Binding: binding(1, "eth0"), Now: 1000})
	if _, err := g.Rebind(impl.RebindRequest{Binding: binding(1, ""), Prefix: lease.Prefix, Now: lease.T2}); !errors.Is(err, impl.ErrBadLink) {
		t.Fatalf("empty link rebind error = %v, want ErrBadLink", err)
	}
	got, ok := g.LeaseByClient(lease.Binding)
	if !ok || got.Binding.Link != "eth0" {
		t.Fatalf("lease changed after bad rebind: %+v/%v", got, ok)
	}
}

func TestBadLifetimeRejected(t *testing.T) {
	g := newGate(t, bigConfig())
	cases := []impl.LeaseRequest{
		{Binding: binding(1, "eth0"), Preferred: 100, Valid: 50, Now: 100},
		{Binding: binding(2, "eth0"), Preferred: -1, Valid: 100, Now: 100},
		{Binding: binding(3, "eth0"), Preferred: 0, Valid: 50, Now: 100},
		{Binding: binding(4, "eth0"), Preferred: 10, Valid: -5, Now: 100},
	}
	for i, req := range cases {
		if _, err := g.Allocate(req); !errors.Is(err, impl.ErrBadLifetime) {
			t.Fatalf("case %d error = %v, want ErrBadLifetime", i, err)
		}
	}
	if used, _ := g.PoolUsage(); used != 0 {
		t.Fatalf("usage = %d, want 0", used)
	}
	if st := g.Stats(); st.Active != 0 || st.Rejected != 4 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestPoolExhaustionAt256(t *testing.T) {
	g := newGate(t, smallConfig())
	for i := 0; i < 256; i++ {
		b := impl.ClientBinding{DUID: testDUID(1), IAID: uint32(i), Link: "eth0"}
		mustAllocate(t, g, impl.LeaseRequest{Binding: b, Now: 1000})
	}
	if used, total := g.PoolUsage(); used != 256 || total != 256 {
		t.Fatalf("usage = %d/%d, want 256/256", used, total)
	}
	extra := impl.ClientBinding{DUID: testDUID(2), IAID: 900, Link: "eth0"}
	if _, err := g.Allocate(impl.LeaseRequest{Binding: extra, Now: 1000}); !errors.Is(err, impl.ErrPoolExhausted) {
		t.Fatalf("overflow error = %v, want ErrPoolExhausted", err)
	}
	if st := g.Stats(); st.Active != 256 || st.Allocated != 256 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestConfigRejectsPoolCapOver4096(t *testing.T) {
	tooLarge := bigConfig()
	tooLarge.Pool = maskedPrefix("2001:db8:6000::/51")
	tooLarge.MaxPrefixes = 8192
	if _, err := impl.NewDhcpv6PdLeaseGate(tooLarge); !errors.Is(err, impl.ErrBadConfig) {
		t.Fatalf("8192-prefix pool error = %v, want ErrBadConfig", err)
	}
	overCap := bigConfig()
	overCap.MaxPrefixes = impl.MaxDelegatedPrefixes + 1
	if _, err := impl.NewDhcpv6PdLeaseGate(overCap); !errors.Is(err, impl.ErrBadConfig) {
		t.Fatalf("4097-prefix cap error = %v, want ErrBadConfig", err)
	}
	exact := bigConfig()
	exact.MaxPrefixes = 4096
	if _, err := impl.NewDhcpv6PdLeaseGate(exact); err != nil {
		t.Fatalf("4096-prefix gate rejected: %v", err)
	}
	implicit := bigConfig()
	implicit.MaxPrefixes = 0
	if _, err := impl.NewDhcpv6PdLeaseGate(implicit); err != nil {
		t.Fatalf("implicit-capacity gate rejected: %v", err)
	}
}

func TestConfigRejectsInvalidPool(t *testing.T) {
	bad := []impl.Config{
		{},
		func() impl.Config { c := bigConfig(); c.DelegatedBits = 52; return c }(),
		func() impl.Config { c := bigConfig(); c.DelegatedBits = 129; return c }(),
		func() impl.Config { c := bigConfig(); c.Pool = rawPrefix("2001:db8:6800::1/52"); return c }(),
		func() impl.Config { c := bigConfig(); c.Quarantine = -1; return c }(),
		func() impl.Config { c := bigConfig(); c.DefaultPreferred = 0; return c }(),
		func() impl.Config { c := bigConfig(); c.DefaultValid = 50; return c }(),
	}
	for i, cfg := range bad {
		if _, err := impl.NewDhcpv6PdLeaseGate(cfg); !errors.Is(err, impl.ErrBadConfig) {
			t.Fatalf("case %d error = %v, want ErrBadConfig", i, err)
		}
	}
	if _, err := impl.NewDhcpv6PdLeaseGate(bigConfig()); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

func TestLeaseTimersMatchLifetime(t *testing.T) {
	g := newGate(t, bigConfig())
	odd := childPrefix("2001:db8:6800::/52", 64, 20)
	lease := mustAllocate(t, g, impl.LeaseRequest{Binding: binding(1, "eth0"), Hint: odd, HasHint: true, Preferred: 60, Valid: 101, Now: 500})
	if lease.T1 != 550 || lease.T2 != 580 || lease.ExpiresAt != 601 {
		t.Fatalf("odd timers = %d/%d/%d, want 550/580/601", lease.T1, lease.T2, lease.ExpiresAt)
	}
	defaults := mustAllocate(t, g, impl.LeaseRequest{Binding: binding(2, "eth0"), Now: 2000})
	if defaults.T1 != 2050 || defaults.T2 != 2080 || defaults.ExpiresAt != 2100 {
		t.Fatalf("default timers = %d/%d/%d, want 2050/2080/2100", defaults.T1, defaults.T2, defaults.ExpiresAt)
	}
	if defaults.Preferred != 60 || defaults.Valid != 100 {
		t.Fatalf("default lifetimes = %d/%d, want 60/100", defaults.Preferred, defaults.Valid)
	}
}

func TestRenewAtT1BoundarySucceeds(t *testing.T) {
	g := newGate(t, bigConfig())
	b := binding(1, "eth0")
	lease := mustAllocate(t, g, impl.LeaseRequest{Binding: b, Hint: childPrefix("2001:db8:6800::/52", 64, 21), HasHint: true, Preferred: 60, Valid: 100, Now: 1000})
	renewed, err := g.Renew(impl.RenewRequest{Binding: b, Prefix: lease.Prefix, Preferred: 120, Valid: 200, Now: lease.T1})
	if err != nil {
		t.Fatalf("renew at T1: %v", err)
	}
	if renewed.BoundAt != 1050 || renewed.T1 != 1150 || renewed.T2 != 1210 || renewed.ExpiresAt != 1250 {
		t.Fatalf("renewed timers = %d/%d/%d/%d", renewed.BoundAt, renewed.T1, renewed.T2, renewed.ExpiresAt)
	}
	if renewed.State != impl.LeaseRenewing {
		t.Fatalf("state = %v, want renewing", renewed.State)
	}
	if renewed.Generation <= lease.Generation {
		t.Fatalf("generation = %d, want > %d", renewed.Generation, lease.Generation)
	}
	if st := g.Stats(); st.Renewed != 1 || st.Active != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestRenewAfterT2RejectedButRebindAllowed(t *testing.T) {
	g := newGate(t, bigConfig())
	b := binding(1, "eth0")
	lease := mustAllocate(t, g, impl.LeaseRequest{Binding: b, Hint: childPrefix("2001:db8:6800::/52", 64, 22), HasHint: true, Preferred: 60, Valid: 100, Now: 1000})
	if _, err := g.Renew(impl.RenewRequest{Binding: b, Prefix: lease.Prefix, Preferred: 60, Valid: 100, Now: lease.T2}); !errors.Is(err, impl.ErrRebindRequired) {
		t.Fatalf("renew at T2 error = %v, want ErrRebindRequired", err)
	}
	held, ok := g.LeaseByClient(b)
	if !ok || held.BoundAt != 1000 || held.ExpiresAt != 1100 || held.State != impl.LeaseBound {
		t.Fatalf("lease changed after rejected renew: %+v/%v", held, ok)
	}
	rebound, err := g.Rebind(impl.RebindRequest{Binding: b, Prefix: lease.Prefix, Preferred: 60, Valid: 100, Now: lease.T2})
	if err != nil {
		t.Fatalf("rebind at T2: %v", err)
	}
	if rebound.State != impl.LeaseRebinding || rebound.BoundAt != 1080 || rebound.ExpiresAt != 1180 {
		t.Fatalf("rebound lease = %+v", rebound)
	}
	renewed, err := g.Renew(impl.RenewRequest{Binding: b, Prefix: lease.Prefix, Preferred: 60, Valid: 100, Now: 1081})
	if err != nil {
		t.Fatalf("renew after rebind: %v", err)
	}
	if renewed.ExpiresAt != 1181 || renewed.State != impl.LeaseRenewing {
		t.Fatalf("renewed lease = %+v", renewed)
	}
	if st := g.Stats(); st.Rebound != 1 || st.Renewed != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestRenewAfterExpiryRejectedAndReclaimed(t *testing.T) {
	g := newGate(t, bigConfig())
	b := binding(1, "eth0")
	hint := childPrefix("2001:db8:6800::/52", 64, 23)
	lease := mustAllocate(t, g, impl.LeaseRequest{Binding: b, Hint: hint, HasHint: true, Preferred: 60, Valid: 100, Now: 1000})
	if _, err := g.Renew(impl.RenewRequest{Binding: b, Prefix: lease.Prefix, Now: 999}); !errors.Is(err, impl.ErrBadClock) {
		t.Fatalf("backwards renew error = %v, want ErrBadClock", err)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: b, Prefix: lease.Prefix, Now: 1100}); !errors.Is(err, impl.ErrLeaseExpired) {
		t.Fatalf("expired renew error = %v, want ErrLeaseExpired", err)
	}
	n, err := g.ReclaimExpired(1099)
	if err != nil {
		t.Fatalf("early reclaim: %v", err)
	}
	if n != 0 {
		t.Fatalf("early reclaim removed %d leases", n)
	}
	n, err = g.ReclaimExpired(1100)
	if err != nil {
		t.Fatalf("expiry reclaim: %v", err)
	}
	if n != 1 {
		t.Fatalf("expiry reclaim removed %d leases, want 1", n)
	}
	if _, ok := g.LeaseByClient(b); ok {
		t.Fatal("expired lease still present")
	}
	if _, ok := g.PrefixOwner(hint); ok {
		t.Fatal("expired prefix still has an owner")
	}
	if st := g.Stats(); st.Active != 0 || st.Expired != 1 {
		t.Fatalf("stats = %+v", st)
	}
	reused := mustAllocate(t, g, impl.LeaseRequest{Binding: binding(2, "eth0"), Hint: hint, HasHint: true, Now: 1100})
	if reused.Prefix != hint {
		t.Fatalf("reused prefix = %v, want %v", reused.Prefix, hint)
	}
}

func TestRenewFromWrongLinkRejected(t *testing.T) {
	g := newGate(t, bigConfig())
	b := binding(1, "eth0")
	lease := mustAllocate(t, g, impl.LeaseRequest{Binding: b, Hint: childPrefix("2001:db8:6800::/52", 64, 24), HasHint: true, Preferred: 60, Valid: 100, Now: 1000})
	if _, err := g.Renew(impl.RenewRequest{Binding: binding(1, "eth1"), Prefix: lease.Prefix, Now: 1050}); !errors.Is(err, impl.ErrLinkMismatch) {
		t.Fatalf("wrong-link renew error = %v, want ErrLinkMismatch", err)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: impl.ClientBinding{DUID: testDUID(2), IAID: 1, Link: "eth0"}, Prefix: lease.Prefix, Now: 1050}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("wrong-duid renew error = %v, want ErrLeaseNotFound", err)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: impl.ClientBinding{DUID: testDUID(1), IAID: 2, Link: "eth0"}, Prefix: lease.Prefix, Now: 1050}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("wrong-iaid renew error = %v, want ErrLeaseNotFound", err)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: b, Prefix: childPrefix("2001:db8:6800::/52", 64, 25), Now: 1050}); !errors.Is(err, impl.ErrLeaseMismatch) {
		t.Fatalf("wrong-prefix renew error = %v, want ErrLeaseMismatch", err)
	}
	held, ok := g.LeaseByClient(b)
	if !ok || held.BoundAt != 1000 || held.ExpiresAt != 1100 || held.Binding.Link != "eth0" {
		t.Fatalf("lease changed after rejected renews: %+v/%v", held, ok)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: b, Prefix: lease.Prefix, Preferred: 60, Valid: 100, Now: 1050}); err != nil {
		t.Fatalf("valid renew: %v", err)
	}
}

func TestRebindMovesLinkBinding(t *testing.T) {
	g := newGate(t, bigConfig())
	oldBinding := binding(1, "eth0")
	lease := mustAllocate(t, g, impl.LeaseRequest{Binding: oldBinding, Hint: childPrefix("2001:db8:6800::/52", 64, 26), HasHint: true, Preferred: 60, Valid: 100, Now: 1000})
	if _, err := g.Rebind(impl.RebindRequest{Binding: binding(1, "eth1"), Prefix: lease.Prefix, Now: 1079}); !errors.Is(err, impl.ErrRebindTooEarly) {
		t.Fatalf("early rebind error = %v, want ErrRebindTooEarly", err)
	}
	newBinding := binding(1, "eth1")
	rebound, err := g.Rebind(impl.RebindRequest{Binding: newBinding, Prefix: lease.Prefix, Preferred: 60, Valid: 100, Now: 1080})
	if err != nil {
		t.Fatalf("rebind: %v", err)
	}
	if rebound.Prefix != lease.Prefix || rebound.Binding.Link != "eth1" {
		t.Fatalf("rebound lease = %+v", rebound)
	}
	if _, err := g.Rebind(impl.RebindRequest{Binding: impl.ClientBinding{DUID: testDUID(2), IAID: 1, Link: "eth2"}, Prefix: lease.Prefix, Now: 1080}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("wrong-duid rebind error = %v, want ErrLeaseNotFound", err)
	}
	if _, err := g.Rebind(impl.RebindRequest{Binding: newBinding, Prefix: childPrefix("2001:db8:6800::/52", 64, 27), Now: 1080}); !errors.Is(err, impl.ErrLeaseMismatch) {
		t.Fatalf("wrong-prefix rebind error = %v, want ErrLeaseMismatch", err)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: oldBinding, Prefix: lease.Prefix, Now: 1081}); !errors.Is(err, impl.ErrLinkMismatch) {
		t.Fatalf("old-link renew error = %v, want ErrLinkMismatch", err)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: newBinding, Prefix: lease.Prefix, Preferred: 60, Valid: 100, Now: 1081}); err != nil {
		t.Fatalf("new-link renew: %v", err)
	}
	if st := g.Stats(); st.Rebound != 1 || st.Renewed != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestReclaimExpiryBoundary(t *testing.T) {
	g := newGate(t, bigConfig())
	short := binding(1, "eth0")
	long := binding(2, "eth0")
	shortLease := mustAllocate(t, g, impl.LeaseRequest{Binding: short, Hint: childPrefix("2001:db8:6800::/52", 64, 30), HasHint: true, Preferred: 60, Valid: 100, Now: 1000})
	longLease := mustAllocate(t, g, impl.LeaseRequest{Binding: long, Hint: childPrefix("2001:db8:6800::/52", 64, 31), HasHint: true, Preferred: 100, Valid: 200, Now: 1000})
	n, err := g.ReclaimExpired(1099)
	if err != nil {
		t.Fatalf("reclaim 1099: %v", err)
	}
	if n != 0 {
		t.Fatalf("reclaim 1099 removed %d leases", n)
	}
	n, err = g.ReclaimExpired(1100)
	if err != nil {
		t.Fatalf("reclaim 1100: %v", err)
	}
	if n != 1 {
		t.Fatalf("reclaim 1100 removed %d leases, want 1", n)
	}
	if _, ok := g.LeaseByClient(short); ok {
		t.Fatal("short lease survived expiry")
	}
	if _, ok := g.LeaseByClient(long); !ok {
		t.Fatal("long lease was reclaimed early")
	}
	if _, ok := g.PrefixOwner(shortLease.Prefix); ok {
		t.Fatal("short prefix still owned")
	}
	if owner, ok := g.PrefixOwner(longLease.Prefix); !ok || owner.Binding != long {
		t.Fatalf("long prefix owner = %+v/%v", owner, ok)
	}
	if st := g.Stats(); st.Active != 1 || st.Expired != 1 {
		t.Fatalf("stats = %+v", st)
	}
	if n, err := g.ReclaimExpired(1200); err != nil || n != 1 {
		t.Fatalf("reclaim 1200 = %d/%v, want 1/nil", n, err)
	}
	if n, err := g.ReclaimExpired(1200); err != nil || n != 0 {
		t.Fatalf("repeat reclaim = %d/%v, want 0/nil", n, err)
	}
	if _, err := g.ReclaimExpired(-1); !errors.Is(err, impl.ErrBadClock) {
		t.Fatalf("negative reclaim error = %v, want ErrBadClock", err)
	}
}

func TestReleaseFreesPrefixImmediately(t *testing.T) {
	g := newGate(t, bigConfig())
	hint := childPrefix("2001:db8:6800::/52", 64, 32)
	b := binding(1, "eth0")
	mustAllocate(t, g, impl.LeaseRequest{Binding: b, Hint: hint, HasHint: true, Now: 1000})
	if err := g.Release(impl.ReleaseRequest{Binding: b, Prefix: hint, Now: 1001}); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, ok := g.LeaseByClient(b); ok {
		t.Fatal("released lease still present")
	}
	if _, ok := g.PrefixOwner(hint); ok {
		t.Fatal("released prefix still owned")
	}
	if used, _ := g.PoolUsage(); used != 0 {
		t.Fatalf("usage = %d, want 0", used)
	}
	if err := g.Release(impl.ReleaseRequest{Binding: b, Prefix: hint, Now: 1002}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("repeat release error = %v, want ErrLeaseNotFound", err)
	}
	reused := mustAllocate(t, g, impl.LeaseRequest{Binding: binding(2, "eth0"), Hint: hint, HasHint: true, Now: 1002})
	if reused.Prefix != hint {
		t.Fatalf("reused prefix = %v, want %v", reused.Prefix, hint)
	}
	if st := g.Stats(); st.Released != 1 || st.Active != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestReleaseWrongIdentityRejected(t *testing.T) {
	g := newGate(t, bigConfig())
	b := binding(1, "eth0")
	lease := mustAllocate(t, g, impl.LeaseRequest{Binding: b, Hint: childPrefix("2001:db8:6800::/52", 64, 33), HasHint: true, Preferred: 60, Valid: 100, Now: 1000})
	if err := g.Release(impl.ReleaseRequest{Binding: impl.ClientBinding{DUID: testDUID(2), IAID: 1, Link: "eth0"}, Prefix: lease.Prefix, Now: 1050}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("wrong-duid release error = %v, want ErrLeaseNotFound", err)
	}
	if err := g.Release(impl.ReleaseRequest{Binding: impl.ClientBinding{DUID: testDUID(1), IAID: 2, Link: "eth0"}, Prefix: lease.Prefix, Now: 1050}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("wrong-iaid release error = %v, want ErrLeaseNotFound", err)
	}
	if err := g.Release(impl.ReleaseRequest{Binding: binding(1, "eth1"), Prefix: lease.Prefix, Now: 1050}); !errors.Is(err, impl.ErrLinkMismatch) {
		t.Fatalf("wrong-link release error = %v, want ErrLinkMismatch", err)
	}
	if err := g.Release(impl.ReleaseRequest{Binding: b, Prefix: childPrefix("2001:db8:6800::/52", 64, 34), Now: 1050}); !errors.Is(err, impl.ErrLeaseMismatch) {
		t.Fatalf("wrong-prefix release error = %v, want ErrLeaseMismatch", err)
	}
	if _, ok := g.LeaseByClient(b); !ok {
		t.Fatal("lease disappeared after rejected releases")
	}
	if err := g.Release(impl.ReleaseRequest{Binding: b, Prefix: lease.Prefix, Now: 1100}); !errors.Is(err, impl.ErrLeaseExpired) {
		t.Fatalf("expired release error = %v, want ErrLeaseExpired", err)
	}
	if err := g.Release(impl.ReleaseRequest{Binding: b, Prefix: lease.Prefix, Now: 1099}); err != nil {
		t.Fatalf("valid release: %v", err)
	}
	if st := g.Stats(); st.Released != 1 || st.Active != 0 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestDeclineQuarantinesPrefix(t *testing.T) {
	g := newGate(t, bigConfig())
	hint := childPrefix("2001:db8:6800::/52", 64, 35)
	b := binding(1, "eth0")
	mustAllocate(t, g, impl.LeaseRequest{Binding: b, Hint: hint, HasHint: true, Preferred: 60, Valid: 100, Now: 1000})
	if _, err := g.Decline(impl.DeclineRequest{Binding: impl.ClientBinding{DUID: testDUID(2), IAID: 1, Link: "eth0"}, Prefix: hint, Now: 1010}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("wrong-duid decline error = %v, want ErrLeaseNotFound", err)
	}
	rec, err := g.Decline(impl.DeclineRequest{Binding: b, Prefix: hint, Now: 1010, Reason: "neighbour conflict"})
	if err != nil {
		t.Fatalf("decline: %v", err)
	}
	if rec.Prefix != hint || rec.Binding != b || rec.DeclinedAt != 1010 || rec.QuarantineUntil != 1040 || rec.Reason != "neighbour conflict" {
		t.Fatalf("conflict record = %+v", rec)
	}
	if _, ok := g.LeaseByClient(b); ok {
		t.Fatal("declined lease still present")
	}
	if st := g.Stats(); st.Declined != 1 || st.Conflicts != 1 || st.Active != 0 {
		t.Fatalf("stats = %+v", st)
	}
	if _, err := g.Allocate(impl.LeaseRequest{Binding: binding(2, "eth0"), Hint: hint, HasHint: true, Now: 1039}); !errors.Is(err, impl.ErrPrefixQuarantined) {
		t.Fatalf("during-quarantine allocate error = %v, want ErrPrefixQuarantined", err)
	}
	if _, err := g.ReclaimExpired(1040); err != nil {
		t.Fatalf("reclaim quarantine: %v", err)
	}
	if _, ok := g.QuarantineFor(hint); ok {
		t.Fatal("quarantine survived its end")
	}
	mustAllocate(t, g, impl.LeaseRequest{Binding: binding(2, "eth0"), Hint: hint, HasHint: true, Now: 1040})
	if _, err := g.Decline(impl.DeclineRequest{Binding: b, Prefix: hint, Now: 1041}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("repeat decline error = %v, want ErrLeaseNotFound", err)
	}
	if st := g.Stats(); st.Conflicts != 0 {
		t.Fatalf("stats after quarantine expiry = %+v", st)
	}
}

func TestDeclineUnknownLeaseRejected(t *testing.T) {
	g := newGate(t, bigConfig())
	orphan := childPrefix("2001:db8:6800::/52", 64, 36)
	if _, err := g.Decline(impl.DeclineRequest{Binding: binding(1, "eth0"), Prefix: orphan, Now: 1000}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("unknown decline error = %v, want ErrLeaseNotFound", err)
	}
	if _, ok := g.QuarantineFor(orphan); ok {
		t.Fatal("unknown decline created a quarantine record")
	}
	b := binding(2, "eth0")
	lease := mustAllocate(t, g, impl.LeaseRequest{Binding: b, Hint: childPrefix("2001:db8:6800::/52", 64, 37), HasHint: true, Preferred: 60, Valid: 100, Now: 1000})
	if _, err := g.Decline(impl.DeclineRequest{Binding: b, Prefix: childPrefix("2001:db8:6800::/52", 64, 38), Now: 1010}); !errors.Is(err, impl.ErrLeaseMismatch) {
		t.Fatalf("wrong-prefix decline error = %v, want ErrLeaseMismatch", err)
	}
	if _, ok := g.LeaseByClient(b); !ok {
		t.Fatal("lease disappeared after mismatched decline")
	}
	if _, err := g.Decline(impl.DeclineRequest{Binding: b, Prefix: lease.Prefix, Now: 1100}); !errors.Is(err, impl.ErrLeaseExpired) {
		t.Fatalf("expired decline error = %v, want ErrLeaseExpired", err)
	}
	if _, err := g.ReclaimExpired(1100); err != nil {
		t.Fatalf("reclaim: %v", err)
	}
	if _, err := g.Decline(impl.DeclineRequest{Binding: b, Prefix: lease.Prefix, Now: 1101}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("post-reclaim decline error = %v, want ErrLeaseNotFound", err)
	}
	if st := g.Stats(); st.Declined != 0 || st.Conflicts != 0 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestConcurrent128SameHintOnlyOneWinner(t *testing.T) {
	g := newGate(t, bigConfig())
	hint := childPrefix("2001:db8:6800::/52", 64, 42)
	const n = 128
	errs := make([]error, n)
	runConcurrently(t, n, func(i int) {
		_, errs[i] = g.Allocate(impl.LeaseRequest{
			Binding:   binding(byte(i+1), "eth0"),
			Hint:      hint,
			HasHint:   true,
			Preferred: 60,
			Valid:     100,
			Now:       1000,
		})
	})
	winners := 0
	for i, err := range errs {
		if err == nil {
			winners++
			continue
		}
		if !errors.Is(err, impl.ErrHintInUse) {
			t.Fatalf("request %d error = %v, want ErrHintInUse", i, err)
		}
	}
	if winners != 1 {
		t.Fatalf("winners = %d, want 1", winners)
	}
	if used, _ := g.PoolUsage(); used != 1 {
		t.Fatalf("usage = %d, want 1", used)
	}
	if leases := g.Leases(); len(leases) != 1 || leases[0].Prefix != hint {
		t.Fatalf("leases = %+v", leases)
	}
	if st := g.Stats(); st.Active != 1 || st.Allocated != 1 || st.Rejected != n-1 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestConcurrentMixedWorkloadInvariants(t *testing.T) {
	cfg := smallConfig()
	g := newGate(t, cfg)
	base := "2001:db8:6800::/56"
	const clients = 64
	allocErrs := make([]error, clients)
	runConcurrently(t, clients, func(i int) {
		_, allocErrs[i] = g.Allocate(impl.LeaseRequest{
			Binding:   impl.ClientBinding{DUID: testDUID(byte(i + 1)), IAID: 1, Link: "eth0"},
			Hint:      childPrefix(base, 64, uint64(i)),
			HasHint:   true,
			Preferred: 60,
			Valid:     100,
			Now:       1000,
		})
	})
	for i, err := range allocErrs {
		if err != nil {
			t.Fatalf("allocate %d: %v", i, err)
		}
	}
	opErrs := make([]error, 64)
	runConcurrently(t, 64, func(i int) {
		b := impl.ClientBinding{DUID: testDUID(byte(i + 1)), IAID: 1, Link: "eth0"}
		prefix := childPrefix(base, 64, uint64(i))
		switch {
		case i < 32:
			_, opErrs[i] = g.Renew(impl.RenewRequest{Binding: b, Prefix: prefix, Preferred: 60, Valid: 100, Now: 1060})
		case i < 48:
			opErrs[i] = g.Release(impl.ReleaseRequest{Binding: b, Prefix: prefix, Now: 1051})
		default:
			_, opErrs[i] = g.Decline(impl.DeclineRequest{Binding: b, Prefix: prefix, Now: 1051, Reason: "conflict"})
		}
	})
	for i, err := range opErrs {
		if err != nil {
			t.Fatalf("operation %d: %v", i, err)
		}
	}
	st := g.Stats()
	if st.Active != 32 || st.Allocated != 64 || st.Renewed != 32 || st.Released != 16 || st.Declined != 16 || st.Conflicts != 16 {
		t.Fatalf("stats = %+v", st)
	}
	if used, total := g.PoolUsage(); used != 48 || total != 256 {
		t.Fatalf("usage = %d/%d, want 48/256", used, total)
	}
	leases := g.Leases()
	if len(leases) != 32 {
		t.Fatalf("leases = %d, want 32", len(leases))
	}
	seen := make(map[impl.Prefix]bool, len(leases))
	for _, l := range leases {
		if seen[l.Prefix] {
			t.Fatalf("prefix %v leased twice", l.Prefix)
		}
		seen[l.Prefix] = true
		owner, ok := g.PrefixOwner(l.Prefix)
		if !ok || owner.Binding != l.Binding {
			t.Fatalf("owner mismatch for %v: %+v/%v", l.Prefix, owner, ok)
		}
		if l.State != impl.LeaseRenewing || l.BoundAt != 1060 {
			t.Fatalf("renewed lease = %+v", l)
		}
	}
	for i := 48; i < 64; i++ {
		prefix := childPrefix(base, 64, uint64(i))
		if _, ok := g.QuarantineFor(prefix); !ok {
			t.Fatalf("prefix %v missing from quarantine", prefix)
		}
	}
	if n, err := g.ReclaimExpired(1081); err != nil || n != 0 {
		t.Fatalf("quarantine reclaim = %d/%v, want 0/nil", n, err)
	}
	if used, _ := g.PoolUsage(); used != 32 {
		t.Fatalf("usage after quarantine = %d, want 32", used)
	}
	if n, err := g.ReclaimExpired(1160); err != nil || n != 32 {
		t.Fatalf("lease reclaim = %d/%v, want 32/nil", n, err)
	}
	if st := g.Stats(); st.Active != 0 || st.Expired != 32 || st.Conflicts != 0 {
		t.Fatalf("final stats = %+v", st)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	g := newGate(t, bigConfig())
	a := binding(1, "eth0")
	b := binding(2, "eth1")
	c := binding(3, "eth2")
	base := "2001:db8:6800::/52"
	mustAllocate(t, g, impl.LeaseRequest{Binding: a, Hint: childPrefix(base, 64, 50), HasHint: true, Now: 1000})
	mustAllocate(t, g, impl.LeaseRequest{Binding: b, Hint: childPrefix(base, 64, 51), HasHint: true, Now: 1000})
	cLease := mustAllocate(t, g, impl.LeaseRequest{Binding: c, Hint: childPrefix(base, 64, 52), HasHint: true, Now: 1000})
	if _, err := g.Decline(impl.DeclineRequest{Binding: c, Prefix: cLease.Prefix, Now: 1010, Reason: "conflict"}); err != nil {
		t.Fatalf("decline: %v", err)
	}
	saved := mustSnapshot(t, g)
	if saved.Version != impl.SnapshotVersion || saved.Pool != bigConfig().Pool || saved.DelegatedBits != 64 {
		t.Fatalf("snapshot header = %+v", saved)
	}
	if len(saved.Leases) != 2 || len(saved.Conflicts) != 1 {
		t.Fatalf("snapshot sizes = %d/%d", len(saved.Leases), len(saved.Conflicts))
	}
	if saved.Stats.Active != 2 || saved.Stats.Allocated != 3 || saved.Stats.Declined != 1 || saved.Stats.Conflicts != 1 {
		t.Fatalf("snapshot stats = %+v", saved.Stats)
	}
	if err := g.Release(impl.ReleaseRequest{Binding: a, Prefix: childPrefix(base, 64, 50), Now: 1020}); err != nil {
		t.Fatalf("mutating release: %v", err)
	}
	mustAllocate(t, g, impl.LeaseRequest{Binding: binding(4, "eth3"), Hint: childPrefix(base, 64, 53), HasHint: true, Now: 1020})
	if _, err := g.ReclaimExpired(1100); err != nil {
		t.Fatalf("mutating reclaim: %v", err)
	}
	if err := g.RestoreSnapshot(saved); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got := mustSnapshot(t, g); !reflect.DeepEqual(got.Stats, saved.Stats) {
		t.Fatalf("restored stats = %+v, want %+v", got.Stats, saved.Stats)
	}
	if got, want := leaseSet(g.Leases()), leaseSet(saved.Leases); !reflect.DeepEqual(got, want) {
		t.Fatalf("restored leases = %+v, want %+v", got, want)
	}
	if _, ok := g.LeaseByClient(a); !ok {
		t.Fatal("restored lease for A missing")
	}
	if _, ok := g.LeaseByClient(b); !ok {
		t.Fatal("restored lease for B missing")
	}
	if _, ok := g.LeaseByClient(impl.ClientBinding{DUID: testDUID(4), IAID: 1, Link: "eth3"}); ok {
		t.Fatal("post-snapshot lease survived restore")
	}
	if _, ok := g.QuarantineFor(cLease.Prefix); !ok {
		t.Fatal("restored quarantine missing")
	}
	if used, _ := g.PoolUsage(); used != 3 {
		t.Fatalf("restored usage = %d, want 3", used)
	}
	saved.Leases[0].Binding.Link = "tampered"
	for _, l := range mustSnapshot(t, g).Leases {
		if l.Binding.Link == "tampered" {
			t.Fatal("snapshot aliases live lease state")
		}
	}
}

func TestSnapshotFailureIsAtomic(t *testing.T) {
	g := newGate(t, bigConfig())
	base := "2001:db8:6800::/52"
	a := binding(1, "eth0")
	b := binding(2, "eth0")
	c := binding(3, "eth0")
	mustAllocate(t, g, impl.LeaseRequest{Binding: a, Hint: childPrefix(base, 64, 60), HasHint: true, Now: 1000})
	mustAllocate(t, g, impl.LeaseRequest{Binding: b, Hint: childPrefix(base, 64, 61), HasHint: true, Now: 1000})
	cLease := mustAllocate(t, g, impl.LeaseRequest{Binding: c, Hint: childPrefix(base, 64, 62), HasHint: true, Now: 1000})
	if _, err := g.Decline(impl.DeclineRequest{Binding: c, Prefix: cLease.Prefix, Now: 1010, Reason: "conflict"}); err != nil {
		t.Fatalf("decline: %v", err)
	}
	d := binding(4, "eth0")
	mustAllocate(t, g, impl.LeaseRequest{Binding: d, Hint: childPrefix(base, 64, 63), HasHint: true, Now: 1020})
	if err := g.Release(impl.ReleaseRequest{Binding: a, Prefix: childPrefix(base, 64, 60), Now: 1021}); err != nil {
		t.Fatalf("release: %v", err)
	}
	after := mustSnapshot(t, g)

	versionBad := cloneSnapshot(after)
	versionBad.Version = 99
	duplicate := cloneSnapshot(after)
	dupLease := duplicate.Leases[0]
	dupLease.Binding.DUID = testDUID(90)
	dupLease.Binding.IAID = 90
	duplicate.Leases = append(duplicate.Leases, dupLease)
	outside := cloneSnapshot(after)
	outside.Leases[0].Prefix = childPrefix("2001:db8:6900::/64", 64, 1)
	overlap := cloneSnapshot(after)
	overlap.Conflicts = append(overlap.Conflicts, impl.ConflictRecord{
		Prefix:          overlap.Leases[0].Prefix,
		Binding:         binding(91, "eth9"),
		Reason:          "invalid overlap",
		DeclinedAt:      1020,
		QuarantineUntil: 1200,
	})
	wrongPool := cloneSnapshot(after)
	wrongPool.Pool = maskedPrefix("2001:db8:9900::/52")
	cases := []struct {
		name string
		snap impl.GateSnapshot
	}{
		{"version", versionBad},
		{"duplicate-prefix", duplicate},
		{"prefix-outside-pool", outside},
		{"conflict-overlaps-lease", overlap},
		{"wrong-pool", wrongPool},
	}
	for _, tc := range cases {
		err := g.RestoreSnapshot(tc.snap)
		if err == nil {
			t.Fatalf("%s: restore unexpectedly succeeded", tc.name)
		}
		if !errors.Is(err, impl.ErrBadSnapshot) && !errors.Is(err, impl.ErrSnapshotVersion) {
			t.Fatalf("%s: error = %v, want snapshot rejection", tc.name, err)
		}
		if current := mustSnapshot(t, g); !reflect.DeepEqual(current, after) {
			t.Fatalf("%s: failed restore changed state\n got %+v\nwant %+v", tc.name, current, after)
		}
	}
	if _, ok := g.LeaseByClient(d); !ok {
		t.Fatal("post-mutation lease lost after failed restores")
	}
	if _, ok := g.LeaseByClient(a); ok {
		t.Fatal("released lease came back after failed restores")
	}
}

func TestAllocationP99UnderFiveMilliseconds(t *testing.T) {
	g := newGate(t, bigConfig())
	const n = 2048
	base := "2001:db8:6800::/52"
	durations := make([]time.Duration, 0, n)
	for i := 0; i < n; i++ {
		req := impl.LeaseRequest{
			Binding:   impl.ClientBinding{DUID: testDUID(byte(i%200 + 1)), IAID: uint32(i), Link: "eth0"},
			Hint:      childPrefix(base, 64, uint64(i)),
			HasHint:   true,
			Preferred: 60,
			Valid:     3600,
			Now:       1000,
		}
		start := time.Now()
		lease, err := g.Allocate(req)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("allocate %d: %v", i, err)
		}
		if lease.Prefix != req.Hint {
			t.Fatalf("allocate %d prefix = %v, want %v", i, lease.Prefix, req.Hint)
		}
		durations = append(durations, elapsed)
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	idx := n*99/100 - 1
	if idx < 0 {
		idx = 0
	}
	p99 := durations[idx]
	if p99 > 5*time.Millisecond {
		t.Fatalf("p99 = %v, want <= 5ms", p99)
	}
	if st := g.Stats(); st.Active != n || st.Allocated != n {
		t.Fatalf("stats = %+v", st)
	}
	if used, total := g.PoolUsage(); used != n || total != 4096 {
		t.Fatalf("usage = %d/%d, want %d/4096", used, total, n)
	}
}
