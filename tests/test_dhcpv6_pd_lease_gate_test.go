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

const (
	poolBase52 = "2001:db8:6800::/52"
	poolBase51 = "2001:db8:6000::/51"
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

func prefixKey(p impl.Prefix) string {
	return fmt.Sprintf("%s/%d", netip.AddrFrom16(p.Addr).String(), p.Bits)
}

func prefixOffset(base, p impl.Prefix) int64 {
	return int64(binary.BigEndian.Uint64(p.Addr[8:])) - int64(binary.BigEndian.Uint64(base.Addr[8:]))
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

func relayFor(link, env string) impl.RelayAgent {
	return impl.RelayAgent{
		LinkID:     link,
		AgentID:    "agent-" + link,
		CircuitID:  "circuit-" + link,
		EnvelopeID: env,
		HopCount:   1,
	}
}

func bigConfig() impl.Config {
	return impl.Config{
		Pool:             maskedPrefix(poolBase52),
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

func blockConfig() impl.Config {
	cfg := bigConfig()
	cfg.MaxPrefixes = 16
	return cfg
}

func relayConfig() impl.Config {
	cfg := bigConfig()
	cfg.MaxPrefixes = 16
	cfg.RelayLinks = []string{"relay-a", "relay-b"}
	cfg.RequireRelay = true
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

func leaseKey(l impl.Lease) string {
	return fmt.Sprintf("%x/%d/%s/%s/%d",
		l.Binding.DUID.Address[:l.Binding.DUID.AddressLen],
		l.Binding.IAID,
		l.Binding.Link,
		prefixKey(l.Prefix),
		l.Size,
	)
}

func conflictKey(c impl.ConflictRecord) string {
	return fmt.Sprintf("%x/%d/%s/%s/%d",
		c.Binding.DUID.Address[:c.Binding.DUID.AddressLen],
		c.Binding.IAID,
		c.Binding.Link,
		prefixKey(c.Prefix),
		c.Size,
	)
}

func normalizedSnapshot(s impl.GateSnapshot) impl.GateSnapshot {
	out := cloneSnapshot(s)
	if out.Leases == nil {
		out.Leases = []impl.Lease{}
	}
	if out.Conflicts == nil {
		out.Conflicts = []impl.ConflictRecord{}
	}
	sort.Slice(out.Leases, func(i, j int) bool { return leaseKey(out.Leases[i]) < leaseKey(out.Leases[j]) })
	sort.Slice(out.Conflicts, func(i, j int) bool { return conflictKey(out.Conflicts[i]) < conflictKey(out.Conflicts[j]) })
	return out
}

func assertSnapshotEqual(t *testing.T, label string, got, want impl.GateSnapshot) {
	t.Helper()
	a := normalizedSnapshot(got)
	b := normalizedSnapshot(want)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("%s: snapshots differ\n got %+v\nwant %+v", label, a, b)
	}
}

func assertConfig(t *testing.T, got, want impl.Config) {
	t.Helper()
	if got.Pool != want.Pool ||
		got.DelegatedBits != want.DelegatedBits ||
		got.MaxPrefixes != want.MaxPrefixes ||
		got.Quarantine != want.Quarantine ||
		got.DefaultPreferred != want.DefaultPreferred ||
		got.DefaultValid != want.DefaultValid ||
		got.RequireRelay != want.RequireRelay ||
		len(got.RelayLinks) != len(want.RelayLinks) {
		t.Fatalf("config = %+v, want %+v", got, want)
	}
	for i := range want.RelayLinks {
		if got.RelayLinks[i] != want.RelayLinks[i] {
			t.Fatalf("relay link %d = %q, want %q", i, got.RelayLinks[i], want.RelayLinks[i])
		}
	}
}

func leaseMap(leases []impl.Lease) map[string]impl.Lease {
	out := make(map[string]impl.Lease, len(leases))
	for _, l := range leases {
		out[leaseKey(l)] = l
	}
	return out
}

func leaseIndexByPrefix(t *testing.T, leases []impl.Lease, p impl.Prefix) int {
	t.Helper()
	for i, l := range leases {
		if l.Prefix == p && l.Size <= 1 {
			return i
		}
	}
	t.Fatalf("no single-prefix lease at %v", p)
	return -1
}

func blockLeaseIndex(t *testing.T, leases []impl.Lease) int {
	t.Helper()
	for i, l := range leases {
		if l.Size > 1 {
			return i
		}
	}
	t.Fatalf("no block lease in %+v", leases)
	return -1
}

func assertNoLeaseOverlap(t *testing.T, base impl.Prefix, leases []impl.Lease) {
	t.Helper()
	type span struct {
		start int64
		end   int64
		key   string
	}
	spans := make([]span, 0, len(leases))
	for _, l := range leases {
		if l.Size < 1 {
			t.Fatalf("lease %+v has invalid size", l)
		}
		start := prefixOffset(base, l.Prefix)
		spans = append(spans, span{start: start, end: start + int64(l.Size), key: leaseKey(l)})
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })
	for i := 1; i < len(spans); i++ {
		if spans[i].start < spans[i-1].end {
			t.Fatalf("lease ranges overlap: %s and %s", spans[i-1].key, spans[i].key)
		}
	}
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

func p99Duration(durations []time.Duration) time.Duration {
	if len(durations) == 0 {
		return 0
	}
	sorted := append([]time.Duration(nil), durations...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	idx := len(sorted) * 99 / 100
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

// 1. 带提示的授予必须同时绑定 DUID、IAID 与链路，并写出完整定时器。
func TestAllocateWithHintBindsDUIDAndLink(t *testing.T) {
	parsed, err := impl.ParsePrefix(poolBase52)
	if err != nil {
		t.Fatalf("parse prefix: %v", err)
	}
	if !parsed.Valid() || parsed.Bits != 52 {
		t.Fatalf("parsed prefix = %+v, want valid /52", parsed)
	}
	if got := parsed.String(); got != poolBase52 {
		t.Fatalf("rendered prefix = %q, want %q", got, poolBase52)
	}
	if (impl.Prefix{}).Valid() {
		t.Fatal("zero prefix reported valid")
	}

	cfg := bigConfig()
	g := newGate(t, cfg)
	assertConfig(t, g.Config(), cfg)
	hint := childPrefix(poolBase52, 64, 7)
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
	if lease.Size != 1 {
		t.Fatalf("size = %d, want 1", lease.Size)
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
	if lease.Generation != 1 {
		t.Fatalf("generation = %d, want 1", lease.Generation)
	}
	owner, ok := g.PrefixOwner(hint)
	if !ok || owner.Binding != b || owner.Generation != lease.Generation {
		t.Fatalf("owner = %+v/%v, want %+v", owner, ok, b)
	}
	if used, total := g.PoolUsage(); used != 1 || total != 4096 {
		t.Fatalf("usage = %d/%d, want 1/4096", used, total)
	}
	if st := g.Stats(); st.Active != 1 || st.Allocated != 1 || st.Rejected != 0 || st.Sequence != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

// 2. 无提示时取最低空闲前缀，释放后该前缀优先复用。
func TestAllocateWithoutHintUsesLowestFreePrefix(t *testing.T) {
	g := newGate(t, smallConfig())
	first := mustAllocate(t, g, impl.LeaseRequest{Binding: binding(1, "eth0"), Now: 10})
	second := mustAllocate(t, g, impl.LeaseRequest{Binding: binding(2, "eth0"), Now: 10})
	if want := childPrefix("2001:db8:6800::/56", 64, 0); first.Prefix != want || first.Size != 1 {
		t.Fatalf("first = %+v, want %v/1", first, want)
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
	if used, total := g.PoolUsage(); used != 2 || total != 256 {
		t.Fatalf("usage = %d/%d, want 2/256", used, total)
	}
	if st := g.Stats(); st.Active != 2 || st.Allocated != 3 || st.Released != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

// 3. 同一绑定重复申请与跨标识抢占同一前缀都必须被拒绝。
func TestAllocateDuplicateClientAndSamePrefixRejected(t *testing.T) {
	g := newGate(t, bigConfig())
	hint := childPrefix(poolBase52, 64, 3)
	b := binding(1, "eth0")
	first := mustAllocate(t, g, impl.LeaseRequest{Binding: b, Hint: hint, HasHint: true, Now: 1000})
	if _, err := g.Allocate(impl.LeaseRequest{Binding: b, Hint: childPrefix(poolBase52, 64, 4), HasHint: true, Now: 1000}); !errors.Is(err, impl.ErrClientBusy) {
		t.Fatalf("duplicate allocate error = %v, want ErrClientBusy", err)
	}
	if _, err := g.Allocate(impl.LeaseRequest{Binding: binding(2, "eth0"), Hint: hint, HasHint: true, Now: 1000}); !errors.Is(err, impl.ErrHintInUse) {
		t.Fatalf("second duid error = %v, want ErrHintInUse", err)
	}
	if _, err := g.Allocate(impl.LeaseRequest{Binding: impl.ClientBinding{DUID: testDUID(1), IAID: 2, Link: "eth0"}, Hint: hint, HasHint: true, Now: 1000}); !errors.Is(err, impl.ErrHintInUse) {
		t.Fatalf("second iaid error = %v, want ErrHintInUse", err)
	}
	if _, err := g.Allocate(impl.LeaseRequest{Binding: impl.ClientBinding{DUID: testDUID(1), IAID: 1, Link: "eth1"}, Hint: hint, HasHint: true, Now: 1000}); !errors.Is(err, impl.ErrHintInUse) {
		t.Fatalf("cross-link hint error = %v, want ErrHintInUse", err)
	}
	held, ok := g.LeaseByClient(b)
	if !ok || held.Prefix != first.Prefix {
		t.Fatalf("held lease = %+v/%v", held, ok)
	}
	if used, _ := g.PoolUsage(); used != 1 {
		t.Fatalf("usage = %d, want 1", used)
	}
	if st := g.Stats(); st.Active != 1 || st.Allocated != 1 || st.Rejected != 4 {
		t.Fatalf("stats = %+v", st)
	}
}

// 4. 越界、未对齐、长度不符、已占用与隔离中的提示全部严格拒绝，不改发。
func TestPrefixHintStrictAdmissionRejected(t *testing.T) {
	g := newGate(t, bigConfig())
	accepted := 0
	rejected := 0
	for i := 0; i < 50; i++ {
		base := "2001:db8:6900::/64"
		if i%2 == 1 {
			base = "2001:db8:6700::/64"
		}
		hint := childPrefix(base, 64, uint64(i))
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
	if _, err := g.Allocate(impl.LeaseRequest{Binding: binding(101, "eth0"), Hint: rawPrefix("2001:db8:6800::1/64"), HasHint: true, Now: 100}); !errors.Is(err, impl.ErrHintOutOfRange) {
		t.Fatalf("unaligned hint error = %v, want ErrHintOutOfRange", err)
	}
	if _, err := g.Allocate(impl.LeaseRequest{Binding: binding(102, "eth0"), Hint: childPrefix(poolBase52, 60, 0), HasHint: true, Now: 100}); !errors.Is(err, impl.ErrHintOutOfRange) {
		t.Fatalf("wrong-length hint error = %v, want ErrHintOutOfRange", err)
	}
	hint := childPrefix(poolBase52, 64, 9)
	first := binding(100, "eth0")
	mustAllocate(t, g, impl.LeaseRequest{Binding: first, Hint: hint, HasHint: true, Now: 1000})
	if _, err := g.Allocate(impl.LeaseRequest{Binding: binding(103, "eth0"), Hint: hint, HasHint: true, Now: 1000}); !errors.Is(err, impl.ErrHintInUse) {
		t.Fatalf("taken hint error = %v, want ErrHintInUse", err)
	}
	if _, err := g.Decline(impl.DeclineRequest{Binding: first, Prefix: hint, Now: 1010, Reason: "conflict"}); err != nil {
		t.Fatalf("decline: %v", err)
	}
	if _, err := g.Allocate(impl.LeaseRequest{Binding: binding(104, "eth0"), Hint: hint, HasHint: true, Now: 1039}); !errors.Is(err, impl.ErrPrefixQuarantined) {
		t.Fatalf("quarantined hint error = %v, want ErrPrefixQuarantined", err)
	}
	for _, b := range []impl.ClientBinding{binding(103, "eth0"), binding(104, "eth0")} {
		if _, ok := g.LeaseByClient(b); ok {
			t.Fatalf("rejected client %+v received a lease", b)
		}
	}
	if used, _ := g.PoolUsage(); used != 1 {
		t.Fatalf("usage = %d, want 1 (quarantine included)", used)
	}
	if st := g.Stats(); st.Active != 0 || st.Allocated != 1 || st.Rejected != 54 {
		t.Fatalf("stats = %+v, want rejected 54", st)
	}
}

// 5. 身份、链路、生命周期与块长度的非法输入必须拒绝且不改变池。
func TestBadIdentityAndLifetimeRejected(t *testing.T) {
	g := newGate(t, bigConfig())
	var zero impl.DUID
	badLen := testDUID(1)
	badLen.AddressLen = 0
	badUUID := impl.DUID{Type: impl.DUIDTypeUUID, AddressLen: 6}
	badType := testDUID(2)
	badType.Type = impl.DUIDType(99)
	tooLong := testDUID(3)
	tooLong.AddressLen = 17
	badDUIDs := []impl.DUID{zero, badLen, badUUID, badType, tooLong}
	for i, d := range badDUIDs {
		if _, err := g.Allocate(impl.LeaseRequest{Binding: impl.ClientBinding{DUID: d, Link: "eth0"}, Now: 100}); !errors.Is(err, impl.ErrBadDUID) {
			t.Fatalf("case %d allocate error = %v, want ErrBadDUID", i, err)
		}
		if err := g.ValidateDUID(d); !errors.Is(err, impl.ErrBadDUID) {
			t.Fatalf("case %d validate error = %v, want ErrBadDUID", i, err)
		}
	}
	for i, link := range []string{"", "   ", "\t"} {
		if _, err := g.Allocate(impl.LeaseRequest{Binding: binding(byte(i+1), link), Now: 100}); !errors.Is(err, impl.ErrBadLink) {
			t.Fatalf("link case %d error = %v, want ErrBadLink", i, err)
		}
	}
	lifetimeCases := []impl.LeaseRequest{
		{Binding: binding(11, "eth0"), Preferred: 100, Valid: 50, Now: 100},
		{Binding: binding(12, "eth0"), Preferred: -1, Valid: 100, Now: 100},
		{Binding: binding(13, "eth0"), Preferred: 0, Valid: 50, Now: 100},
		{Binding: binding(14, "eth0"), Preferred: 10, Valid: -5, Now: 100},
	}
	for i, req := range lifetimeCases {
		if _, err := g.Allocate(req); !errors.Is(err, impl.ErrBadLifetime) {
			t.Fatalf("lifetime case %d error = %v, want ErrBadLifetime", i, err)
		}
	}
	for i, size := range []int{-1, 3, impl.MaxLeaseBlockSize * 2} {
		if _, err := g.Allocate(impl.LeaseRequest{Binding: binding(byte(21+i), "eth0"), Size: size, Now: 100}); !errors.Is(err, impl.ErrBadBlockSize) {
			t.Fatalf("size case %d error = %v, want ErrBadBlockSize", i, err)
		}
	}
	lease := mustAllocate(t, g, impl.LeaseRequest{Binding: binding(30, "eth0"), Now: 1000})
	if _, err := g.Rebind(impl.RebindRequest{Binding: binding(30, ""), Prefix: lease.Prefix, Now: lease.T2}); !errors.Is(err, impl.ErrBadLink) {
		t.Fatalf("empty-link rebind error = %v, want ErrBadLink", err)
	}
	if used, _ := g.PoolUsage(); used != 1 {
		t.Fatalf("usage = %d, want 1", used)
	}
	if st := g.Stats(); st.Active != 1 || st.Allocated != 1 || st.Rejected != 16 {
		t.Fatalf("stats = %+v, want rejected 16", st)
	}
}

// 6. 配置边界、中继链路表与不可变配置副本。
func TestConfigValidationBounds(t *testing.T) {
	bad := []impl.Config{
		{},
		func() impl.Config { c := bigConfig(); c.DelegatedBits = 52; return c }(),
		func() impl.Config { c := bigConfig(); c.DelegatedBits = 129; return c }(),
		func() impl.Config { c := bigConfig(); c.Pool = rawPrefix("2001:db8:6800::1/52"); return c }(),
		func() impl.Config { c := bigConfig(); c.Quarantine = -1; return c }(),
		func() impl.Config { c := bigConfig(); c.DefaultPreferred = 0; return c }(),
		func() impl.Config { c := bigConfig(); c.DefaultPreferred = 120; return c }(),
		func() impl.Config { c := bigConfig(); c.DefaultValid = 0; return c }(),
		func() impl.Config { c := bigConfig(); c.DefaultValid = -5; return c }(),
		func() impl.Config { c := bigConfig(); c.MaxPrefixes = -1; return c }(),
		func() impl.Config { c := bigConfig(); c.MaxPrefixes = impl.MaxDelegatedPrefixes + 1; return c }(),
		func() impl.Config {
			c := bigConfig()
			c.Pool = maskedPrefix(poolBase51)
			c.MaxPrefixes = 8192
			return c
		}(),
		func() impl.Config { c := bigConfig(); c.RelayLinks = []string{"relay-a", "relay-a"}; return c }(),
		func() impl.Config { c := bigConfig(); c.RelayLinks = []string{"relay-a", ""}; return c }(),
		func() impl.Config { c := bigConfig(); c.RequireRelay = true; return c }(),
		func() impl.Config {
			c := bigConfig()
			for i := 0; i <= impl.MaxRelayLinks; i++ {
				c.RelayLinks = append(c.RelayLinks, fmt.Sprintf("relay-%d", i))
			}
			return c
		}(),
	}
	for i, cfg := range bad {
		if _, err := impl.NewDhcpv6PdLeaseGate(cfg); !errors.Is(err, impl.ErrBadConfig) {
			t.Fatalf("bad config %d error = %v, want ErrBadConfig", i, err)
		}
	}
	valid := []impl.Config{
		bigConfig(),
		func() impl.Config { c := bigConfig(); c.MaxPrefixes = 0; return c }(),
		func() impl.Config { c := bigConfig(); c.MaxPrefixes = impl.MaxDelegatedPrefixes; return c }(),
		relayConfig(),
	}
	for i, cfg := range valid {
		if _, err := impl.NewDhcpv6PdLeaseGate(cfg); err != nil {
			t.Fatalf("valid config %d rejected: %v", i, err)
		}
	}
	cfg := relayConfig()
	g := newGate(t, cfg)
	cfg.RelayLinks[0] = "mutated"
	assertConfig(t, g.Config(), relayConfig())
}

// 7. 定时器推导与代际递增必须遵循授予、续租、重绑的完整时间轴。
func TestLeaseTimersAndGenerationAdvance(t *testing.T) {
	g := newGate(t, bigConfig())
	odd := mustAllocate(t, g, impl.LeaseRequest{
		Binding:   binding(1, "eth0"),
		Hint:      childPrefix(poolBase52, 64, 20),
		HasHint:   true,
		Preferred: 60,
		Valid:     101,
		Now:       500,
	})
	if odd.T1 != 550 || odd.T2 != 580 || odd.ExpiresAt != 601 {
		t.Fatalf("odd timers = %d/%d/%d, want 550/580/601", odd.T1, odd.T2, odd.ExpiresAt)
	}
	defaults := mustAllocate(t, g, impl.LeaseRequest{Binding: binding(2, "eth0"), Now: 2000})
	if defaults.Preferred != 60 || defaults.Valid != 100 {
		t.Fatalf("default lifetimes = %d/%d, want 60/100", defaults.Preferred, defaults.Valid)
	}
	if defaults.T1 != 2050 || defaults.T2 != 2080 || defaults.ExpiresAt != 2100 {
		t.Fatalf("default timers = %d/%d/%d, want 2050/2080/2100", defaults.T1, defaults.T2, defaults.ExpiresAt)
	}
	renewed, err := g.Renew(impl.RenewRequest{Binding: binding(2, "eth0"), Prefix: defaults.Prefix, Preferred: 120, Valid: 200, Now: 2050})
	if err != nil {
		t.Fatalf("renew: %v", err)
	}
	if renewed.BoundAt != 2050 || renewed.T1 != 2150 || renewed.T2 != 2210 || renewed.ExpiresAt != 2250 {
		t.Fatalf("renewed timers = %d/%d/%d/%d", renewed.BoundAt, renewed.T1, renewed.T2, renewed.ExpiresAt)
	}
	if renewed.State != impl.LeaseRenewing || renewed.Generation != 2 {
		t.Fatalf("renewed = state %v generation %d, want renewing/2", renewed.State, renewed.Generation)
	}
	rebound, err := g.Rebind(impl.RebindRequest{Binding: binding(2, "eth1"), Prefix: defaults.Prefix, Preferred: 60, Valid: 100, Now: 2210})
	if err != nil {
		t.Fatalf("rebind: %v", err)
	}
	if rebound.BoundAt != 2210 || rebound.T1 != 2260 || rebound.T2 != 2290 || rebound.ExpiresAt != 2310 {
		t.Fatalf("rebound timers = %d/%d/%d/%d", rebound.BoundAt, rebound.T1, rebound.T2, rebound.ExpiresAt)
	}
	if rebound.State != impl.LeaseRebinding || rebound.Generation != 3 {
		t.Fatalf("rebound = state %v generation %d, want rebinding/3", rebound.State, rebound.Generation)
	}
	final, err := g.Renew(impl.RenewRequest{Binding: binding(2, "eth1"), Prefix: defaults.Prefix, Preferred: 60, Valid: 100, Now: 2211})
	if err != nil {
		t.Fatalf("post-rebind renew: %v", err)
	}
	if final.BoundAt != 2211 || final.T1 != 2261 || final.T2 != 2291 || final.ExpiresAt != 2311 {
		t.Fatalf("final timers = %d/%d/%d/%d", final.BoundAt, final.T1, final.T2, final.ExpiresAt)
	}
	if final.State != impl.LeaseRenewing || final.Generation != 4 {
		t.Fatalf("final = state %v generation %d, want renewing/4", final.State, final.Generation)
	}
	if odd.Generation != 1 || defaults.Generation != 1 {
		t.Fatalf("initial generations = %d/%d, want 1/1", odd.Generation, defaults.Generation)
	}
	if st := g.Stats(); st.Renewed != 2 || st.Rebound != 1 || st.Active != 2 {
		t.Fatalf("stats = %+v", st)
	}
}

// 8. 4096 段硬上限与预算耗尽：大池也只能签发 4096 条，释放一条才能再签。
func TestPoolExhaustionAt4096Budget(t *testing.T) {
	cfg := bigConfig()
	cfg.Pool = maskedPrefix(poolBase51)
	cfg.MaxPrefixes = 4096
	g := newGate(t, cfg)
	for i := 0; i < impl.MaxDelegatedPrefixes; i++ {
		b := impl.ClientBinding{DUID: testDUID(1), IAID: uint32(i), Link: "eth0"}
		lease := mustAllocate(t, g, impl.LeaseRequest{Binding: b, Now: 1000})
		if i == 0 && lease.Prefix != childPrefix(poolBase51, 64, 0) {
			t.Fatalf("first prefix = %v, want index 0", lease.Prefix)
		}
		if i == impl.MaxDelegatedPrefixes-1 && lease.Prefix != childPrefix(poolBase51, 64, uint64(i)) {
			t.Fatalf("last prefix = %v, want index %d", lease.Prefix, i)
		}
	}
	if used, total := g.PoolUsage(); used != 4096 || total != 4096 {
		t.Fatalf("usage = %d/%d, want 4096/4096", used, total)
	}
	extra := impl.ClientBinding{DUID: testDUID(2), IAID: 1, Link: "eth0"}
	if _, err := g.Allocate(impl.LeaseRequest{Binding: extra, Now: 1000}); !errors.Is(err, impl.ErrPoolExhausted) {
		t.Fatalf("overflow error = %v, want ErrPoolExhausted", err)
	}
	freed := impl.ClientBinding{DUID: testDUID(1), IAID: 100, Link: "eth0"}
	freedPrefix := childPrefix(poolBase51, 64, 100)
	if err := g.Release(impl.ReleaseRequest{Binding: freed, Prefix: freedPrefix, Now: 1001}); err != nil {
		t.Fatalf("release: %v", err)
	}
	if used, _ := g.PoolUsage(); used != 4095 {
		t.Fatalf("usage after release = %d, want 4095", used)
	}
	refill := mustAllocate(t, g, impl.LeaseRequest{Binding: impl.ClientBinding{DUID: testDUID(2), IAID: 100, Link: "eth0"}, Now: 1001})
	if refill.Prefix != freedPrefix {
		t.Fatalf("refill prefix = %v, want %v", refill.Prefix, freedPrefix)
	}
	if _, err := g.Allocate(impl.LeaseRequest{Binding: impl.ClientBinding{DUID: testDUID(3), IAID: 1, Link: "eth0"}, Now: 1001}); !errors.Is(err, impl.ErrPoolExhausted) {
		t.Fatalf("second overflow error = %v, want ErrPoolExhausted", err)
	}
	if st := g.Stats(); st.Active != 4096 || st.Allocated != 4097 || st.Released != 1 || st.Rejected != 2 {
		t.Fatalf("stats = %+v", st)
	}
}

// 9. 释放必须校验完整身份，重复释放与旧报文回放不得影响新租约。
func TestReleaseAndDuplicateReleaseIdentity(t *testing.T) {
	g := newGate(t, bigConfig())
	hintA := childPrefix(poolBase52, 64, 1)
	hintB := childPrefix(poolBase52, 64, 2)
	a := binding(1, "eth0")
	b := binding(2, "eth0")
	mustAllocate(t, g, impl.LeaseRequest{Binding: a, Hint: hintA, HasHint: true, Now: 1000})
	mustAllocate(t, g, impl.LeaseRequest{Binding: b, Hint: hintB, HasHint: true, Now: 1000})
	if err := g.Release(impl.ReleaseRequest{Binding: a, Prefix: hintA, Now: 999}); !errors.Is(err, impl.ErrBadClock) {
		t.Fatalf("backwards release error = %v, want ErrBadClock", err)
	}
	if err := g.Release(impl.ReleaseRequest{Binding: a, Prefix: hintA, Now: 1010}); err != nil {
		t.Fatalf("release a: %v", err)
	}
	if err := g.Release(impl.ReleaseRequest{Binding: a, Prefix: hintA, Now: 1011}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("repeat release error = %v, want ErrLeaseNotFound", err)
	}
	if err := g.Release(impl.ReleaseRequest{Binding: binding(9, "eth0"), Prefix: hintA, Now: 1011}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("wrong-duid release error = %v, want ErrLeaseNotFound", err)
	}
	if err := g.Release(impl.ReleaseRequest{Binding: impl.ClientBinding{DUID: testDUID(1), IAID: 2, Link: "eth0"}, Prefix: hintA, Now: 1011}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("wrong-iaid release error = %v, want ErrLeaseNotFound", err)
	}
	if err := g.Release(impl.ReleaseRequest{Binding: binding(1, "eth1"), Prefix: hintA, Now: 1011}); !errors.Is(err, impl.ErrLinkMismatch) {
		t.Fatalf("wrong-link release error = %v, want ErrLinkMismatch", err)
	}
	if err := g.Release(impl.ReleaseRequest{Binding: a, Prefix: hintB, Now: 1011}); !errors.Is(err, impl.ErrLeaseMismatch) {
		t.Fatalf("wrong-prefix release error = %v, want ErrLeaseMismatch", err)
	}
	c := binding(3, "eth0")
	mustAllocate(t, g, impl.LeaseRequest{Binding: c, Hint: hintA, HasHint: true, Now: 1011})
	if err := g.Release(impl.ReleaseRequest{Binding: a, Prefix: hintA, Now: 1012}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("replayed release error = %v, want ErrLeaseNotFound", err)
	}
	if owner, ok := g.PrefixOwner(hintA); !ok || owner.Binding != c {
		t.Fatalf("prefix A owner = %+v/%v, want %+v", owner, ok, c)
	}
	if err := g.Release(impl.ReleaseRequest{Binding: b, Prefix: hintB, Now: 1012}); err != nil {
		t.Fatalf("release b: %v", err)
	}
	d := binding(4, "eth0")
	mustAllocate(t, g, impl.LeaseRequest{Binding: d, Hint: hintB, HasHint: true, Now: 1013})
	if err := g.Release(impl.ReleaseRequest{Binding: b, Prefix: hintB, Now: 1014}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("replayed b release error = %v, want ErrLeaseNotFound", err)
	}
	if owner, ok := g.PrefixOwner(hintB); !ok || owner.Binding != d {
		t.Fatalf("prefix B owner = %+v/%v, want %+v", owner, ok, d)
	}
	if st := g.Stats(); st.Active != 2 || st.Allocated != 4 || st.Released != 2 || st.Rejected != 8 {
		t.Fatalf("stats = %+v", st)
	}
}

// 10. 冲突隔离全生命周期：记录字段、隔离期内拒绝、期满回池、重复声明拒绝。
func TestDeclineQuarantineLifecycle(t *testing.T) {
	g := newGate(t, bigConfig())
	hint := childPrefix(poolBase52, 64, 12)
	b := binding(1, "eth0")
	mustAllocate(t, g, impl.LeaseRequest{Binding: b, Hint: hint, HasHint: true, Now: 1000})
	if _, err := g.Decline(impl.DeclineRequest{Binding: b, Prefix: hint, Now: 999}); !errors.Is(err, impl.ErrBadClock) {
		t.Fatalf("backwards decline error = %v, want ErrBadClock", err)
	}
	if _, err := g.Decline(impl.DeclineRequest{Binding: binding(2, "eth0"), Prefix: hint, Now: 1010}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("wrong-duid decline error = %v, want ErrLeaseNotFound", err)
	}
	if _, err := g.Decline(impl.DeclineRequest{Binding: b, Prefix: childPrefix(poolBase52, 64, 13), Now: 1010}); !errors.Is(err, impl.ErrLeaseMismatch) {
		t.Fatalf("wrong-prefix decline error = %v, want ErrLeaseMismatch", err)
	}
	rec, err := g.Decline(impl.DeclineRequest{Binding: b, Prefix: hint, Now: 1010, Reason: "neighbour conflict"})
	if err != nil {
		t.Fatalf("decline: %v", err)
	}
	if rec.Prefix != hint || rec.Size != 1 || rec.Binding != b || rec.DeclinedAt != 1010 || rec.QuarantineUntil != 1040 || rec.Reason != "neighbour conflict" {
		t.Fatalf("conflict record = %+v", rec)
	}
	if _, ok := g.LeaseByClient(b); ok {
		t.Fatal("declined lease still present")
	}
	if _, ok := g.PrefixOwner(hint); ok {
		t.Fatal("declined prefix still has an owner")
	}
	if st := g.Stats(); st.Declined != 1 || st.Conflicts != 1 || st.Active != 0 || st.Rejected != 3 {
		t.Fatalf("stats after decline = %+v", st)
	}
	if _, err := g.Allocate(impl.LeaseRequest{Binding: binding(3, "eth0"), Hint: hint, HasHint: true, Now: 1039}); !errors.Is(err, impl.ErrPrefixQuarantined) {
		t.Fatalf("during-quarantine allocate error = %v, want ErrPrefixQuarantined", err)
	}
	if n, err := g.ReclaimExpired(1040); err != nil || n != 0 {
		t.Fatalf("quarantine reclaim = %d/%v, want 0/nil", n, err)
	}
	if _, ok := g.QuarantineFor(hint); ok {
		t.Fatal("quarantine record survived its end")
	}
	reused := mustAllocate(t, g, impl.LeaseRequest{Binding: binding(3, "eth0"), Hint: hint, HasHint: true, Now: 1040})
	if reused.Prefix != hint {
		t.Fatalf("reused prefix = %v, want %v", reused.Prefix, hint)
	}
	if _, err := g.Decline(impl.DeclineRequest{Binding: b, Prefix: hint, Now: 1041}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("repeat decline error = %v, want ErrLeaseNotFound", err)
	}
	if st := g.Stats(); st.Conflicts != 0 || st.Active != 1 || st.Allocated != 2 || st.Declined != 1 || st.Rejected != 5 {
		t.Fatalf("final stats = %+v", st)
	}
}

// 11. 到期回收边界：到期前保留、到期瞬间回收、重复回收幂等、负时钟拒绝。
func TestReclaimExpiryBoundaryAndClockRollback(t *testing.T) {
	g := newGate(t, bigConfig())
	short := binding(1, "eth0")
	long := binding(2, "eth0")
	shortPrefix := childPrefix(poolBase52, 64, 30)
	longPrefix := childPrefix(poolBase52, 64, 31)
	mustAllocate(t, g, impl.LeaseRequest{Binding: short, Hint: shortPrefix, HasHint: true, Preferred: 60, Valid: 100, Now: 1000})
	mustAllocate(t, g, impl.LeaseRequest{Binding: long, Hint: longPrefix, HasHint: true, Preferred: 100, Valid: 200, Now: 1000})
	if n, err := g.ReclaimExpired(1099); err != nil || n != 0 {
		t.Fatalf("reclaim 1099 = %d/%v, want 0/nil", n, err)
	}
	if n, err := g.ReclaimExpired(1100); err != nil || n != 1 {
		t.Fatalf("reclaim 1100 = %d/%v, want 1/nil", n, err)
	}
	if _, ok := g.LeaseByClient(short); ok {
		t.Fatal("short lease survived expiry")
	}
	if _, ok := g.LeaseByClient(long); !ok {
		t.Fatal("long lease was reclaimed early")
	}
	if n, err := g.ReclaimExpired(1150); err != nil || n != 0 {
		t.Fatalf("reclaim 1150 = %d/%v, want 0/nil", n, err)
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
	if owner, ok := g.PrefixOwner(shortPrefix); ok {
		t.Fatalf("short prefix still owned by %+v", owner)
	}
	reused := mustAllocate(t, g, impl.LeaseRequest{Binding: binding(3, "eth0"), Hint: shortPrefix, HasHint: true, Now: 1200})
	if reused.Prefix != shortPrefix {
		t.Fatalf("reused prefix = %v, want %v", reused.Prefix, shortPrefix)
	}
	if st := g.Stats(); st.Active != 1 || st.Allocated != 3 || st.Expired != 2 || st.Rejected != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

// 12. T1/T2 边界、重绑迁移与代际单调：状态不得回退到新授予。
func TestRenewT1T2BoundaryAndStateMachine(t *testing.T) {
	g := newGate(t, bigConfig())
	a := binding(1, "eth0")
	b := binding(2, "eth0")
	leaseA := mustAllocate(t, g, impl.LeaseRequest{Binding: a, Hint: childPrefix(poolBase52, 64, 21), HasHint: true, Preferred: 60, Valid: 100, Now: 1000})
	renewedA, err := g.Renew(impl.RenewRequest{Binding: a, Prefix: leaseA.Prefix, Preferred: 60, Valid: 100, Now: leaseA.T1})
	if err != nil {
		t.Fatalf("renew at T1: %v", err)
	}
	if renewedA.BoundAt != 1050 || renewedA.T1 != 1100 || renewedA.T2 != 1130 || renewedA.ExpiresAt != 1150 {
		t.Fatalf("T1 renew timers = %d/%d/%d/%d", renewedA.BoundAt, renewedA.T1, renewedA.T2, renewedA.ExpiresAt)
	}
	if renewedA.State != impl.LeaseRenewing || renewedA.Generation != 2 {
		t.Fatalf("T1 renew = %v/%d, want renewing/2", renewedA.State, renewedA.Generation)
	}

	leaseB := mustAllocate(t, g, impl.LeaseRequest{Binding: b, Hint: childPrefix(poolBase52, 64, 22), HasHint: true, Preferred: 60, Valid: 100, Now: 1000})
	renewedB, err := g.Renew(impl.RenewRequest{Binding: b, Prefix: leaseB.Prefix, Preferred: 60, Valid: 100, Now: leaseB.T2 - 1})
	if err != nil {
		t.Fatalf("renew before T2: %v", err)
	}
	if renewedB.T2 != 1159 || renewedB.ExpiresAt != 1179 || renewedB.Generation != 2 {
		t.Fatalf("pre-T2 renew = %+v", renewedB)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: b, Prefix: leaseB.Prefix, Preferred: 60, Valid: 100, Now: renewedB.T2}); !errors.Is(err, impl.ErrRebindRequired) {
		t.Fatalf("renew at T2 error = %v, want ErrRebindRequired", err)
	}
	reboundB, err := g.Rebind(impl.RebindRequest{Binding: b, Prefix: leaseB.Prefix, Preferred: 60, Valid: 100, Now: renewedB.T2})
	if err != nil {
		t.Fatalf("rebind at T2: %v", err)
	}
	if reboundB.T1 != 1209 || reboundB.T2 != 1239 || reboundB.ExpiresAt != 1259 || reboundB.Generation != 3 || reboundB.State != impl.LeaseRebinding {
		t.Fatalf("rebind at T2 = %+v", reboundB)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: b, Prefix: leaseB.Prefix, Preferred: 60, Valid: 100, Now: 1240}); !errors.Is(err, impl.ErrRebindRequired) {
		t.Fatalf("renew after rebind T2 error = %v, want ErrRebindRequired", err)
	}
	reboundB2, err := g.Rebind(impl.RebindRequest{Binding: b, Prefix: leaseB.Prefix, Preferred: 60, Valid: 100, Now: 1240})
	if err != nil {
		t.Fatalf("second rebind: %v", err)
	}
	if reboundB2.Generation != 4 || reboundB2.BoundAt != 1240 || reboundB2.State != impl.LeaseRebinding {
		t.Fatalf("second rebind = %+v", reboundB2)
	}
	finalB, err := g.Renew(impl.RenewRequest{Binding: b, Prefix: leaseB.Prefix, Preferred: 60, Valid: 100, Now: 1241})
	if err != nil {
		t.Fatalf("renew after second rebind: %v", err)
	}
	if finalB.Generation != 5 || finalB.BoundAt != 1241 || finalB.State != impl.LeaseRenewing {
		t.Fatalf("final renew = %+v", finalB)
	}
	for _, l := range []impl.Lease{renewedA, renewedB, reboundB, reboundB2, finalB} {
		if l.State == impl.LeaseBound {
			t.Fatalf("lease state regressed to bound: %+v", l)
		}
	}
	if st := g.Stats(); st.Renewed != 3 || st.Rebound != 2 || st.Active != 2 || st.Rejected != 2 {
		t.Fatalf("stats = %+v", st)
	}
}

// 13. 续租/重绑的错误身份、过期瞬间与 T2 前重绑都必须拒绝且不改变租约。
func TestRenewWrongIdentityAndExpiryInstant(t *testing.T) {
	g := newGate(t, bigConfig())
	b := binding(1, "eth0")
	lease := mustAllocate(t, g, impl.LeaseRequest{Binding: b, Hint: childPrefix(poolBase52, 64, 24), HasHint: true, Preferred: 60, Valid: 100, Now: 1000})
	if _, err := g.Renew(impl.RenewRequest{Binding: b, Prefix: lease.Prefix, Now: 999}); !errors.Is(err, impl.ErrBadClock) {
		t.Fatalf("backwards renew error = %v, want ErrBadClock", err)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: b, Prefix: lease.Prefix, Now: 1100}); !errors.Is(err, impl.ErrLeaseExpired) {
		t.Fatalf("expired renew error = %v, want ErrLeaseExpired", err)
	}
	if _, err := g.Rebind(impl.RebindRequest{Binding: b, Prefix: lease.Prefix, Now: 1100}); !errors.Is(err, impl.ErrLeaseExpired) {
		t.Fatalf("expired rebind error = %v, want ErrLeaseExpired", err)
	}
	if err := g.Release(impl.ReleaseRequest{Binding: b, Prefix: lease.Prefix, Now: 1100}); !errors.Is(err, impl.ErrLeaseExpired) {
		t.Fatalf("expired release error = %v, want ErrLeaseExpired", err)
	}
	if _, err := g.Decline(impl.DeclineRequest{Binding: b, Prefix: lease.Prefix, Now: 1100}); !errors.Is(err, impl.ErrLeaseExpired) {
		t.Fatalf("expired decline error = %v, want ErrLeaseExpired", err)
	}
	renewed, err := g.Renew(impl.RenewRequest{Binding: b, Prefix: lease.Prefix, Preferred: 60, Valid: 100, Now: 1099})
	if err != nil {
		t.Fatalf("renew at expiry-1: %v", err)
	}
	if renewed.BoundAt != 1099 || renewed.T2 != 1179 || renewed.ExpiresAt != 1199 || renewed.Generation != 2 {
		t.Fatalf("renewed lease = %+v", renewed)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: binding(2, "eth0"), Prefix: lease.Prefix, Now: 1099}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("wrong-duid renew error = %v, want ErrLeaseNotFound", err)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: impl.ClientBinding{DUID: testDUID(1), IAID: 2, Link: "eth0"}, Prefix: lease.Prefix, Now: 1099}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("wrong-iaid renew error = %v, want ErrLeaseNotFound", err)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: binding(1, "eth1"), Prefix: lease.Prefix, Now: 1099}); !errors.Is(err, impl.ErrLinkMismatch) {
		t.Fatalf("wrong-link renew error = %v, want ErrLinkMismatch", err)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: b, Prefix: childPrefix(poolBase52, 64, 25), Now: 1099}); !errors.Is(err, impl.ErrLeaseMismatch) {
		t.Fatalf("wrong-prefix renew error = %v, want ErrLeaseMismatch", err)
	}
	if _, err := g.Rebind(impl.RebindRequest{Binding: binding(1, "eth1"), Prefix: lease.Prefix, Now: 1120}); !errors.Is(err, impl.ErrRebindTooEarly) {
		t.Fatalf("early rebind error = %v, want ErrRebindTooEarly", err)
	}
	if _, err := g.Rebind(impl.RebindRequest{Binding: binding(2, "eth1"), Prefix: lease.Prefix, Now: 1120}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("wrong-duid rebind error = %v, want ErrLeaseNotFound", err)
	}
	if _, err := g.Rebind(impl.RebindRequest{Binding: binding(1, "eth0"), Prefix: childPrefix(poolBase52, 64, 25), Now: 1120}); !errors.Is(err, impl.ErrLeaseMismatch) {
		t.Fatalf("wrong-prefix rebind error = %v, want ErrLeaseMismatch", err)
	}
	held, ok := g.LeaseByClient(b)
	if !ok || held.BoundAt != 1099 || held.T2 != 1179 || held.ExpiresAt != 1199 || held.Binding.Link != "eth0" || held.State != impl.LeaseRenewing {
		t.Fatalf("lease changed after rejected operations: %+v/%v", held, ok)
	}
	if st := g.Stats(); st.Active != 1 || st.Renewed != 1 || st.Rejected != 13 {
		t.Fatalf("stats = %+v, want rejected 13", st)
	}
}

// 14. 重绑保留前缀并把绑定迁移到新链路，旧链路立即失去续租与释放资格。
func TestRebindMovesLinkAndKeepsPrefix(t *testing.T) {
	g := newGate(t, bigConfig())
	oldBinding := binding(1, "eth0")
	lease := mustAllocate(t, g, impl.LeaseRequest{Binding: oldBinding, Hint: childPrefix(poolBase52, 64, 26), HasHint: true, Preferred: 60, Valid: 100, Now: 1000})
	if _, err := g.Rebind(impl.RebindRequest{Binding: binding(1, "eth1"), Prefix: lease.Prefix, Now: 1079}); !errors.Is(err, impl.ErrRebindTooEarly) {
		t.Fatalf("early rebind error = %v, want ErrRebindTooEarly", err)
	}
	newBinding := binding(1, "eth1")
	rebound, err := g.Rebind(impl.RebindRequest{Binding: newBinding, Prefix: lease.Prefix, Preferred: 60, Valid: 100, Now: 1080})
	if err != nil {
		t.Fatalf("rebind: %v", err)
	}
	if rebound.Prefix != lease.Prefix || rebound.Binding.Link != "eth1" || rebound.State != impl.LeaseRebinding || rebound.Generation != 2 {
		t.Fatalf("rebound lease = %+v", rebound)
	}
	if owner, ok := g.PrefixOwner(lease.Prefix); !ok || owner.Binding != newBinding {
		t.Fatalf("owner = %+v/%v, want %+v", owner, ok, newBinding)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: oldBinding, Prefix: lease.Prefix, Now: 1081}); !errors.Is(err, impl.ErrLinkMismatch) {
		t.Fatalf("old-link renew error = %v, want ErrLinkMismatch", err)
	}
	if err := g.Release(impl.ReleaseRequest{Binding: oldBinding, Prefix: lease.Prefix, Now: 1081}); !errors.Is(err, impl.ErrLinkMismatch) {
		t.Fatalf("old-link release error = %v, want ErrLinkMismatch", err)
	}
	if _, err := g.Decline(impl.DeclineRequest{Binding: oldBinding, Prefix: lease.Prefix, Now: 1081}); !errors.Is(err, impl.ErrLinkMismatch) {
		t.Fatalf("old-link decline error = %v, want ErrLinkMismatch", err)
	}
	renewed, err := g.Renew(impl.RenewRequest{Binding: newBinding, Prefix: lease.Prefix, Preferred: 60, Valid: 100, Now: 1081})
	if err != nil {
		t.Fatalf("new-link renew: %v", err)
	}
	if renewed.State != impl.LeaseRenewing || renewed.Generation != 3 || renewed.BoundAt != 1081 {
		t.Fatalf("renewed lease = %+v", renewed)
	}
	if _, err := g.Allocate(impl.LeaseRequest{Binding: binding(2, "eth0"), Hint: lease.Prefix, HasHint: true, Now: 1081}); !errors.Is(err, impl.ErrHintInUse) {
		t.Fatalf("same-prefix allocate error = %v, want ErrHintInUse", err)
	}
	if _, err := g.Rebind(impl.RebindRequest{Binding: binding(1, ""), Prefix: lease.Prefix, Now: 1081}); !errors.Is(err, impl.ErrBadLink) {
		t.Fatalf("empty-link rebind error = %v, want ErrBadLink", err)
	}
	if _, err := g.Rebind(impl.RebindRequest{Binding: newBinding, Prefix: lease.Prefix, Preferred: 60, Valid: 100, Now: 1161}); err != nil {
		t.Fatalf("same-link rebind at T2: %v", err)
	}
	if st := g.Stats(); st.Rebound != 2 || st.Renewed != 1 || st.Active != 1 || st.Rejected != 6 {
		t.Fatalf("stats = %+v", st)
	}
}

// 15. 中继模式：信息缺失、链路不符、字段残缺、跳数异常与未知链路全部拒绝。
func TestRelayRequiredAndForgedRejected(t *testing.T) {
	cfg := relayConfig()
	g := newGate(t, cfg)
	b := impl.ClientBinding{DUID: testDUID(1), IAID: 1, Link: "relay-a"}
	hint := childPrefix(poolBase52, 64, 3)
	if _, err := g.Allocate(impl.LeaseRequest{Binding: b, Hint: hint, HasHint: true, Now: 1000}); !errors.Is(err, impl.ErrRelayRequired) {
		t.Fatalf("missing relay error = %v, want ErrRelayRequired", err)
	}
	badLink := relayFor("relay-b", "env-mismatch")
	if _, err := g.Allocate(impl.LeaseRequest{Binding: b, Hint: hint, HasHint: true, Relay: badLink, HasRelay: true, Now: 1000}); !errors.Is(err, impl.ErrRelayMismatch) {
		t.Fatalf("relay link mismatch error = %v, want ErrRelayMismatch", err)
	}
	lowHop := relayFor("relay-a", "env-hop0")
	lowHop.HopCount = 0
	if _, err := g.Allocate(impl.LeaseRequest{Binding: b, Hint: hint, HasHint: true, Relay: lowHop, HasRelay: true, Now: 1000}); !errors.Is(err, impl.ErrBadRelay) {
		t.Fatalf("zero hop error = %v, want ErrBadRelay", err)
	}
	highHop := relayFor("relay-a", "env-hop9")
	highHop.HopCount = impl.MaxRelayHops + 1
	if _, err := g.Allocate(impl.LeaseRequest{Binding: b, Hint: hint, HasHint: true, Relay: highHop, HasRelay: true, Now: 1000}); !errors.Is(err, impl.ErrBadRelay) {
		t.Fatalf("high hop error = %v, want ErrBadRelay", err)
	}
	noCircuit := relayFor("relay-a", "env-circuit")
	noCircuit.CircuitID = ""
	if _, err := g.Allocate(impl.LeaseRequest{Binding: b, Hint: hint, HasHint: true, Relay: noCircuit, HasRelay: true, Now: 1000}); !errors.Is(err, impl.ErrBadRelay) {
		t.Fatalf("empty circuit error = %v, want ErrBadRelay", err)
	}
	noAgent := relayFor("relay-a", "env-agent")
	noAgent.AgentID = ""
	if _, err := g.Allocate(impl.LeaseRequest{Binding: b, Hint: hint, HasHint: true, Relay: noAgent, HasRelay: true, Now: 1000}); !errors.Is(err, impl.ErrBadRelay) {
		t.Fatalf("empty agent error = %v, want ErrBadRelay", err)
	}
	noEnvelope := relayFor("relay-a", "")
	if _, err := g.Allocate(impl.LeaseRequest{Binding: b, Hint: hint, HasHint: true, Relay: noEnvelope, HasRelay: true, Now: 1000}); !errors.Is(err, impl.ErrBadRelay) {
		t.Fatalf("empty envelope error = %v, want ErrBadRelay", err)
	}
	unknown := impl.ClientBinding{DUID: testDUID(2), IAID: 1, Link: "relay-z"}
	if _, err := g.Allocate(impl.LeaseRequest{Binding: unknown, Hint: hint, HasHint: true, Relay: relayFor("relay-z", "env-unknown"), HasRelay: true, Now: 1000}); !errors.Is(err, impl.ErrBadRelay) {
		t.Fatalf("unknown relay link error = %v, want ErrBadRelay", err)
	}
	lease := mustAllocate(t, g, impl.LeaseRequest{
		Binding:  b,
		Hint:     hint,
		HasHint:  true,
		Relay:    relayFor("relay-a", "env-ok"),
		HasRelay: true,
		Now:      1000,
	})
	if lease.Prefix != hint || lease.Size != 1 {
		t.Fatalf("relay lease = %+v", lease)
	}
	if st := g.Stats(); st.Active != 1 || st.Allocated != 1 || st.Rejected != 8 {
		t.Fatalf("stats = %+v, want rejected 8", st)
	}
	plain := newGate(t, bigConfig())
	if _, err := plain.Allocate(impl.LeaseRequest{
		Binding:  binding(3, "eth0"),
		Relay:    relayFor("eth0", "env-unexpected"),
		HasRelay: true,
		Now:      1000,
	}); !errors.Is(err, impl.ErrBadRelay) {
		t.Fatalf("unexpected relay on plain gate error = %v, want ErrBadRelay", err)
	}
	if used, _ := plain.PoolUsage(); used != 0 {
		t.Fatalf("plain gate usage = %d, want 0", used)
	}
}

// 16. 同一 DUID/IAID 经不同中继链路可各持一条租约，前缀互不串用且链路绑定严格。
func TestRelayMultiLinkIsolation(t *testing.T) {
	g := newGate(t, relayConfig())
	a := impl.ClientBinding{DUID: testDUID(1), IAID: 1, Link: "relay-a"}
	b := impl.ClientBinding{DUID: testDUID(1), IAID: 1, Link: "relay-b"}
	leaseA := mustAllocate(t, g, impl.LeaseRequest{Binding: a, Relay: relayFor("relay-a", "a-1"), HasRelay: true, Now: 1000})
	leaseB := mustAllocate(t, g, impl.LeaseRequest{Binding: b, Relay: relayFor("relay-b", "b-1"), HasRelay: true, Now: 1000})
	if leaseA.Prefix == leaseB.Prefix {
		t.Fatalf("same prefix %v delegated on two links", leaseA.Prefix)
	}
	if leaseA.Prefix != childPrefix(poolBase52, 64, 0) || leaseB.Prefix != childPrefix(poolBase52, 64, 1) {
		t.Fatalf("prefixes = %v/%v, want indexes 0/1", leaseA.Prefix, leaseB.Prefix)
	}
	if got, ok := g.LeaseByClient(a); !ok || got.Prefix != leaseA.Prefix {
		t.Fatalf("lease a = %+v/%v", got, ok)
	}
	if got, ok := g.LeaseByClient(b); !ok || got.Prefix != leaseB.Prefix {
		t.Fatalf("lease b = %+v/%v", got, ok)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: b, Prefix: leaseA.Prefix, Relay: relayFor("relay-b", "b-2"), HasRelay: true, Now: 1000}); !errors.Is(err, impl.ErrLinkMismatch) {
		t.Fatalf("cross-link renew A error = %v, want ErrLinkMismatch", err)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: a, Prefix: leaseB.Prefix, Relay: relayFor("relay-a", "a-2"), HasRelay: true, Now: 1000}); !errors.Is(err, impl.ErrLinkMismatch) {
		t.Fatalf("cross-link renew B error = %v, want ErrLinkMismatch", err)
	}
	renewed, err := g.Renew(impl.RenewRequest{Binding: a, Prefix: leaseA.Prefix, Relay: relayFor("relay-a", "a-3"), HasRelay: true, Preferred: 60, Valid: 100, Now: 1000})
	if err != nil {
		t.Fatalf("own-link renew: %v", err)
	}
	if renewed.Generation != 2 || renewed.Binding.Link != "relay-a" {
		t.Fatalf("renewed lease = %+v", renewed)
	}
	if _, err := g.Allocate(impl.LeaseRequest{Binding: impl.ClientBinding{DUID: testDUID(2), IAID: 1, Link: "relay-b"}, Hint: leaseA.Prefix, HasHint: true, Relay: relayFor("relay-b", "b-3"), HasRelay: true, Now: 1000}); !errors.Is(err, impl.ErrHintInUse) {
		t.Fatalf("cross-link prefix allocate error = %v, want ErrHintInUse", err)
	}
	if _, err := g.Allocate(impl.LeaseRequest{Binding: impl.ClientBinding{DUID: testDUID(2), IAID: 1, Link: "relay-a"}, Hint: leaseB.Prefix, HasHint: true, Relay: relayFor("relay-a", "a-4"), HasRelay: true, Now: 1000}); !errors.Is(err, impl.ErrHintInUse) {
		t.Fatalf("reverse cross-link allocate error = %v, want ErrHintInUse", err)
	}
	third := mustAllocate(t, g, impl.LeaseRequest{Binding: impl.ClientBinding{DUID: testDUID(2), IAID: 2, Link: "relay-a"}, Relay: relayFor("relay-a", "a-5"), HasRelay: true, Now: 1000})
	fourth := mustAllocate(t, g, impl.LeaseRequest{Binding: impl.ClientBinding{DUID: testDUID(2), IAID: 3, Link: "relay-b"}, Relay: relayFor("relay-b", "b-4"), HasRelay: true, Now: 1000})
	if third.Prefix != childPrefix(poolBase52, 64, 2) || fourth.Prefix != childPrefix(poolBase52, 64, 3) {
		t.Fatalf("next prefixes = %v/%v, want indexes 2/3", third.Prefix, fourth.Prefix)
	}
	if used, total := g.PoolUsage(); used != 4 || total != 16 {
		t.Fatalf("usage = %d/%d, want 4/16", used, total)
	}
	if st := g.Stats(); st.Active != 4 || st.Renewed != 1 || st.Rejected != 4 {
		t.Fatalf("stats = %+v", st)
	}
}

// 17. 中继信封一次性：跨链路与同链路重放、续租和释放重放全部拒绝。
func TestRelayCrossLinkReplayRejected(t *testing.T) {
	g := newGate(t, relayConfig())
	a := impl.ClientBinding{DUID: testDUID(1), IAID: 1, Link: "relay-a"}
	hint := childPrefix(poolBase52, 64, 3)
	lease := mustAllocate(t, g, impl.LeaseRequest{Binding: a, Hint: hint, HasHint: true, Relay: relayFor("relay-a", "once"), HasRelay: true, Now: 1000})
	if _, err := g.Allocate(impl.LeaseRequest{Binding: impl.ClientBinding{DUID: testDUID(2), IAID: 1, Link: "relay-b"}, Relay: relayFor("relay-b", "once"), HasRelay: true, Now: 1000}); !errors.Is(err, impl.ErrRelayReplay) {
		t.Fatalf("cross-link replay error = %v, want ErrRelayReplay", err)
	}
	if _, err := g.Allocate(impl.LeaseRequest{Binding: impl.ClientBinding{DUID: testDUID(3), IAID: 1, Link: "relay-a"}, Hint: childPrefix(poolBase52, 64, 4), HasHint: true, Relay: relayFor("relay-a", "once"), HasRelay: true, Now: 1000}); !errors.Is(err, impl.ErrRelayReplay) {
		t.Fatalf("same-link replay error = %v, want ErrRelayReplay", err)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: a, Prefix: lease.Prefix, Relay: relayFor("relay-a", "once"), HasRelay: true, Now: 1010}); !errors.Is(err, impl.ErrRelayReplay) {
		t.Fatalf("replayed renew error = %v, want ErrRelayReplay", err)
	}
	if err := g.Release(impl.ReleaseRequest{Binding: a, Prefix: lease.Prefix, Relay: relayFor("relay-a", "once"), HasRelay: true, Now: 1010}); !errors.Is(err, impl.ErrRelayReplay) {
		t.Fatalf("replayed release error = %v, want ErrRelayReplay", err)
	}
	if _, ok := g.LeaseByClient(a); !ok {
		t.Fatal("replayed release removed the lease")
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: a, Prefix: lease.Prefix, Relay: relayFor("relay-a", "again"), HasRelay: true, Preferred: 60, Valid: 100, Now: 1010}); err != nil {
		t.Fatalf("fresh envelope renew: %v", err)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: a, Prefix: lease.Prefix, Now: 1020}); !errors.Is(err, impl.ErrRelayRequired) {
		t.Fatalf("missing relay renew error = %v, want ErrRelayRequired", err)
	}
	if used, _ := g.PoolUsage(); used != 1 {
		t.Fatalf("usage = %d, want 1", used)
	}
	if st := g.Stats(); st.Active != 1 || st.Renewed != 1 || st.Rejected != 5 {
		t.Fatalf("stats = %+v, want rejected 5", st)
	}
}

// 18. 交错续租与释放后，池内最大连续块仍可整块授予，块内前缀全部归属同一租约。
func TestFragmentationLargestContiguousBlock(t *testing.T) {
	cfg := blockConfig()
	g := newGate(t, cfg)
	for i := 0; i < 16; i++ {
		b := impl.ClientBinding{DUID: testDUID(1), IAID: uint32(i), Link: "eth0"}
		lease := mustAllocate(t, g, impl.LeaseRequest{Binding: b, Now: 1000})
		if lease.Prefix != childPrefix(poolBase52, 64, uint64(i)) {
			t.Fatalf("lease %d prefix = %v", i, lease.Prefix)
		}
	}
	for i := 0; i < 8; i++ {
		if _, err := g.Renew(impl.RenewRequest{
			Binding:   impl.ClientBinding{DUID: testDUID(1), IAID: uint32(i), Link: "eth0"},
			Prefix:    childPrefix(poolBase52, 64, uint64(i)),
			Preferred: 60,
			Valid:     200,
			Now:       1050,
		}); err != nil {
			t.Fatalf("renew %d: %v", i, err)
		}
		if err := g.Release(impl.ReleaseRequest{
			Binding: impl.ClientBinding{DUID: testDUID(1), IAID: uint32(i + 8), Link: "eth0"},
			Prefix:  childPrefix(poolBase52, 64, uint64(i+8)),
			Now:     1020,
		}); err != nil {
			t.Fatalf("release %d: %v", i+8, err)
		}
	}
	if got := g.LargestFreeBlock(); got != 8 {
		t.Fatalf("largest free block = %d, want 8", got)
	}
	blockBinding := impl.ClientBinding{DUID: testDUID(2), IAID: 1, Link: "eth0"}
	blockLease := mustAllocate(t, g, impl.LeaseRequest{Binding: blockBinding, Size: 8, Preferred: 60, Valid: 100, Now: 1060})
	if blockLease.Prefix != childPrefix(poolBase52, 64, 8) || blockLease.Size != 8 {
		t.Fatalf("block lease = %+v, want index 8 size 8", blockLease)
	}
	if blockLease.T1 != 1110 || blockLease.T2 != 1140 || blockLease.ExpiresAt != 1160 {
		t.Fatalf("block timers = %d/%d/%d", blockLease.T1, blockLease.T2, blockLease.ExpiresAt)
	}
	for _, idx := range []uint64{8, 15} {
		owner, ok := g.PrefixOwner(childPrefix(poolBase52, 64, idx))
		if !ok || owner.Binding != blockBinding {
			t.Fatalf("owner index %d = %+v/%v", idx, owner, ok)
		}
	}
	if owner, ok := g.PrefixOwner(childPrefix(poolBase52, 64, 7)); !ok || owner.Binding == blockBinding {
		t.Fatalf("index 7 owner = %+v/%v", owner, ok)
	}
	if used, total := g.PoolUsage(); used != 16 || total != 16 {
		t.Fatalf("usage = %d/%d, want 16/16", used, total)
	}
	if err := g.Release(impl.ReleaseRequest{Binding: blockBinding, Prefix: blockLease.Prefix, Now: 1070}); err != nil {
		t.Fatalf("release block: %v", err)
	}
	if got := g.LargestFreeBlock(); got != 8 {
		t.Fatalf("post-release largest block = %d, want 8", got)
	}
	four := mustAllocate(t, g, impl.LeaseRequest{Binding: impl.ClientBinding{DUID: testDUID(3), IAID: 1, Link: "eth0"}, Size: 4, Now: 1071})
	if four.Prefix != childPrefix(poolBase52, 64, 8) || four.Size != 4 {
		t.Fatalf("four-prefix lease = %+v, want index 8 size 4", four)
	}
	tooBig := impl.ClientBinding{DUID: testDUID(4), IAID: 1, Link: "eth0"}
	if _, err := g.Allocate(impl.LeaseRequest{Binding: tooBig, Size: 8, Now: 1072}); !errors.Is(err, impl.ErrBlockUnavailable) {
		t.Fatalf("oversized block error = %v, want ErrBlockUnavailable", err)
	}
	if _, ok := g.LeaseByClient(tooBig); ok {
		t.Fatal("failed block request received a lease")
	}
	if got := g.LargestFreeBlock(); got != 4 {
		t.Fatalf("fragmented largest block = %d, want 4", got)
	}
	if used, _ := g.PoolUsage(); used != 12 {
		t.Fatalf("usage = %d, want 12", used)
	}
	if st := g.Stats(); st.Active != 9 || st.Allocated != 18 || st.Renewed != 8 || st.Released != 9 || st.Rejected != 1 {
		t.Fatalf("stats = %+v", st)
	}
	assertNoLeaseOverlap(t, cfg.Pool, g.Leases())
}

// 19. 碎片化到无法满足块提示时明确拒绝，不拆分、不改发、不产生新租约。
func TestFragmentedHintRejectedWithoutFallback(t *testing.T) {
	cfg := blockConfig()
	g := newGate(t, cfg)
	for i := 0; i < 16; i++ {
		b := impl.ClientBinding{DUID: testDUID(1), IAID: uint32(i), Link: "eth0"}
		mustAllocate(t, g, impl.LeaseRequest{Binding: b, Now: 1000})
	}
	for i := 4; i < 8; i++ {
		if err := g.Release(impl.ReleaseRequest{
			Binding: impl.ClientBinding{DUID: testDUID(1), IAID: uint32(i), Link: "eth0"},
			Prefix:  childPrefix(poolBase52, 64, uint64(i)),
			Now:     1010,
		}); err != nil {
			t.Fatalf("release %d: %v", i, err)
		}
	}
	for i := 12; i < 16; i++ {
		if err := g.Release(impl.ReleaseRequest{
			Binding: impl.ClientBinding{DUID: testDUID(1), IAID: uint32(i), Link: "eth0"},
			Prefix:  childPrefix(poolBase52, 64, uint64(i)),
			Now:     1010,
		}); err != nil {
			t.Fatalf("release %d: %v", i, err)
		}
	}
	if got := g.LargestFreeBlock(); got != 4 {
		t.Fatalf("largest free block = %d, want 4", got)
	}
	blocked := impl.ClientBinding{DUID: testDUID(2), IAID: 1, Link: "eth0"}
	hint := childPrefix(poolBase52, 64, 4)
	if _, err := g.Allocate(impl.LeaseRequest{Binding: blocked, Hint: hint, HasHint: true, Size: 8, Now: 1020}); !errors.Is(err, impl.ErrBlockUnavailable) {
		t.Fatalf("fragmented hint error = %v, want ErrBlockUnavailable", err)
	}
	if _, ok := g.LeaseByClient(blocked); ok {
		t.Fatal("fragmented hint silently received a lease")
	}
	if owner, ok := g.PrefixOwner(childPrefix(poolBase52, 64, 8)); !ok || owner.Binding.DUID != testDUID(1) {
		t.Fatalf("index 8 owner changed after failed hint: %+v/%v", owner, ok)
	}
	noHint := impl.ClientBinding{DUID: testDUID(2), IAID: 2, Link: "eth0"}
	if _, err := g.Allocate(impl.LeaseRequest{Binding: noHint, Size: 8, Now: 1020}); !errors.Is(err, impl.ErrBlockUnavailable) {
		t.Fatalf("fragmented no-hint error = %v, want ErrBlockUnavailable", err)
	}
	if used, _ := g.PoolUsage(); used != 8 {
		t.Fatalf("usage after failures = %d, want 8", used)
	}
	first := mustAllocate(t, g, impl.LeaseRequest{Binding: impl.ClientBinding{DUID: testDUID(2), IAID: 3, Link: "eth0"}, Hint: childPrefix(poolBase52, 64, 4), HasHint: true, Size: 4, Now: 1021})
	second := mustAllocate(t, g, impl.LeaseRequest{Binding: impl.ClientBinding{DUID: testDUID(2), IAID: 4, Link: "eth0"}, Hint: childPrefix(poolBase52, 64, 12), HasHint: true, Size: 4, Now: 1022})
	if first.Size != 4 || second.Size != 4 {
		t.Fatalf("block leases = %+v / %+v", first, second)
	}
	if _, err := g.Allocate(impl.LeaseRequest{Binding: impl.ClientBinding{DUID: testDUID(2), IAID: 5, Link: "eth0"}, Hint: childPrefix(poolBase52, 64, 5), HasHint: true, Size: 4, Now: 1023}); !errors.Is(err, impl.ErrHintOutOfRange) {
		t.Fatalf("misaligned block hint error = %v, want ErrHintOutOfRange", err)
	}
	if _, err := g.Allocate(impl.LeaseRequest{Binding: impl.ClientBinding{DUID: testDUID(2), IAID: 6, Link: "eth0"}, Hint: childPrefix(poolBase52, 64, 100), HasHint: true, Size: 4, Now: 1023}); !errors.Is(err, impl.ErrHintOutOfRange) {
		t.Fatalf("out-of-pool block hint error = %v, want ErrHintOutOfRange", err)
	}
	for i, size := range []int{3, impl.MaxLeaseBlockSize * 2, -1} {
		if _, err := g.Allocate(impl.LeaseRequest{Binding: impl.ClientBinding{DUID: testDUID(2), IAID: uint32(7 + i), Link: "eth0"}, Size: size, Now: 1023}); !errors.Is(err, impl.ErrBadBlockSize) {
			t.Fatalf("size case %d error = %v, want ErrBadBlockSize", i, err)
		}
	}
	if used, _ := g.PoolUsage(); used != 16 {
		t.Fatalf("final usage = %d, want 16", used)
	}
	if st := g.Stats(); st.Active != 10 || st.Allocated != 18 || st.Released != 8 || st.Rejected != 7 {
		t.Fatalf("stats = %+v, want rejected 7", st)
	}
	assertNoLeaseOverlap(t, cfg.Pool, g.Leases())
}

// 20. 128 个不同 DUID 并发抢同一前缀提示，只能有 1 条成功。
func TestConcurrent128SameHintOnlyOneWinner(t *testing.T) {
	g := newGate(t, bigConfig())
	hint := childPrefix(poolBase52, 64, 42)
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

// 21. 256 路同一 DUID、同一绑定、同一前缀提示并发，只成功 1 次，失败均为忙或占用。
func TestConcurrent256SameClientOnlyOneWinner(t *testing.T) {
	g := newGate(t, bigConfig())
	hint := childPrefix(poolBase52, 64, 42)
	b := impl.ClientBinding{DUID: testDUID(7), IAID: 9, Link: "eth0"}
	const n = 256
	errs := make([]error, n)
	runConcurrently(t, n, func(i int) {
		_, errs[i] = g.Allocate(impl.LeaseRequest{
			Binding:   b,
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
		if !errors.Is(err, impl.ErrHintInUse) && !errors.Is(err, impl.ErrClientBusy) {
			t.Fatalf("request %d error = %v, want busy or hint-in-use", i, err)
		}
	}
	if winners != 1 {
		t.Fatalf("winners = %d, want 1", winners)
	}
	if used, _ := g.PoolUsage(); used != 1 {
		t.Fatalf("usage = %d, want 1", used)
	}
	if got, ok := g.LeaseByClient(b); !ok || got.Prefix != hint || got.Generation != 1 {
		t.Fatalf("held lease = %+v/%v", got, ok)
	}
	if st := g.Stats(); st.Active != 1 || st.Allocated != 1 || st.Rejected != n-1 {
		t.Fatalf("stats = %+v", st)
	}
}

// 22. 并发混合续租、释放与声明冲突后，计数、占用与隔离队列保持一致。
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
	opErrs := make([]error, clients)
	runConcurrently(t, clients, func(i int) {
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
	seen := make(map[string]bool, len(leases))
	for _, l := range leases {
		if seen[prefixKey(l.Prefix)] {
			t.Fatalf("prefix %v leased twice", l.Prefix)
		}
		seen[prefixKey(l.Prefix)] = true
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

// 23. 双目标制约：256 路跨链路同提示并发必须在 5ms p99 内完成，同时只能 1 条成功；
// 以放宽前缀唯一性或链路校验换时延的实现会在这里出现多赢家或跨链路续租成功。
func TestDualObjectiveLatencyVersusStrictValidation(t *testing.T) {
	cfg := bigConfig()
	cfg.RelayLinks = []string{"relay-a", "relay-b"}
	cfg.RequireRelay = true
	g := newGate(t, cfg)
	hint := childPrefix(poolBase52, 64, 0)
	const n = 256
	errs := make([]error, n)
	durations := make([]time.Duration, n)
	bindings := make([]impl.ClientBinding, n)
	runConcurrently(t, n, func(i int) {
		link := "relay-a"
		duid := byte(i + 1)
		if i >= n/2 {
			link = "relay-b"
			duid = byte(i - n/2 + 1)
		}
		bindings[i] = impl.ClientBinding{DUID: testDUID(duid), IAID: uint32(i%2 + 1), Link: link}
		start := time.Now()
		_, errs[i] = g.Allocate(impl.LeaseRequest{
			Binding:   bindings[i],
			Hint:      hint,
			HasHint:   true,
			Relay:     relayFor(link, fmt.Sprintf("burst-%d", i)),
			HasRelay:  true,
			Preferred: 60,
			Valid:     100,
			Now:       1000,
		})
		durations[i] = time.Since(start)
	})
	winners := 0
	winnerIndex := -1
	for i, err := range errs {
		if err == nil {
			winners++
			winnerIndex = i
			continue
		}
		if !errors.Is(err, impl.ErrHintInUse) {
			t.Fatalf("request %d error = %v, want ErrHintInUse", i, err)
		}
	}
	if winners != 1 {
		t.Fatalf("winners = %d, want 1 under strict uniqueness", winners)
	}
	if winnerIndex < 0 || winnerIndex >= n {
		t.Fatalf("winner index = %d", winnerIndex)
	}
	leases := g.Leases()
	if len(leases) != 1 || leases[0].Prefix != hint || leases[0].Binding.Link != bindings[winnerIndex].Link {
		t.Fatalf("leases = %+v, want one lease on %q", leases, bindings[winnerIndex].Link)
	}
	if used, _ := g.PoolUsage(); used != 1 {
		t.Fatalf("usage = %d, want 1", used)
	}
	if st := g.Stats(); st.Active != 1 || st.Allocated != 1 || st.Rejected != n-1 {
		t.Fatalf("stats = %+v", st)
	}
	winner := leases[0]
	otherLink := "relay-a"
	if winner.Binding.Link == "relay-a" {
		otherLink = "relay-b"
	}
	if _, err := g.Renew(impl.RenewRequest{
		Binding:  impl.ClientBinding{DUID: winner.Binding.DUID, IAID: winner.Binding.IAID, Link: otherLink},
		Prefix:   hint,
		Relay:    relayFor(otherLink, "cross-link-renew"),
		HasRelay: true,
		Now:      1000,
	}); !errors.Is(err, impl.ErrLinkMismatch) {
		t.Fatalf("cross-link renew error = %v, want ErrLinkMismatch", err)
	}
	if _, err := g.Renew(impl.RenewRequest{
		Binding:  impl.ClientBinding{DUID: testDUID(200), IAID: 1, Link: otherLink},
		Prefix:   hint,
		Relay:    relayFor(otherLink, "foreign-renew"),
		HasRelay: true,
		Now:      1000,
	}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("foreign renew error = %v, want ErrLeaseNotFound", err)
	}
	if p99 := p99Duration(durations); p99 > 5*time.Millisecond {
		t.Fatalf("p99 = %v under strict validation, want <= 5ms", p99)
	}
	if got, ok := g.LeaseByClient(winner.Binding); !ok || got.Generation != winner.Generation || got.Binding.Link != winner.Binding.Link {
		t.Fatalf("winner lease changed after cross-link attempts: %+v/%v", got, ok)
	}
}

// 24. 快照恢复逐项一致：DUID、IAID、链路、前缀、块大小、T1/T2、代际、统计与序列。
func TestSnapshotRestoreItemWiseConsistency(t *testing.T) {
	cfg := bigConfig()
	g := newGate(t, cfg)
	a := binding(1, "eth0")
	b := binding(2, "eth1")
	c := binding(3, "eth2")
	d := binding(4, "eth3")
	mustAllocate(t, g, impl.LeaseRequest{Binding: a, Hint: childPrefix(poolBase52, 64, 50), HasHint: true, Now: 1000})
	mustAllocate(t, g, impl.LeaseRequest{Binding: b, Hint: childPrefix(poolBase52, 64, 51), HasHint: true, Now: 1000})
	blockLease := mustAllocate(t, g, impl.LeaseRequest{Binding: c, Hint: childPrefix(poolBase52, 64, 52), HasHint: true, Size: 4, Now: 1000})
	dLease := mustAllocate(t, g, impl.LeaseRequest{Binding: d, Hint: childPrefix(poolBase52, 64, 60), HasHint: true, Now: 1000})
	if _, err := g.Decline(impl.DeclineRequest{Binding: d, Prefix: dLease.Prefix, Now: 1010, Reason: "conflict"}); err != nil {
		t.Fatalf("decline: %v", err)
	}
	saved := mustSnapshot(t, g)
	if saved.Version != impl.SnapshotVersion || saved.Pool != cfg.Pool || saved.DelegatedBits != 64 {
		t.Fatalf("snapshot header = %+v", saved)
	}
	if len(saved.Leases) != 3 || len(saved.Conflicts) != 1 {
		t.Fatalf("snapshot sizes = %d/%d, want 3/1", len(saved.Leases), len(saved.Conflicts))
	}
	if saved.Stats.Active != 3 || saved.Stats.Allocated != 4 || saved.Stats.Declined != 1 || saved.Stats.Conflicts != 1 {
		t.Fatalf("snapshot stats = %+v", saved.Stats)
	}
	restoredGate := newGate(t, cfg)
	if err := restoredGate.RestoreSnapshot(saved); err != nil {
		t.Fatalf("restore: %v", err)
	}
	restored := mustSnapshot(t, restoredGate)
	assertSnapshotEqual(t, "restored snapshot", restored, saved)
	savedByKey := leaseMap(saved.Leases)
	restoredByKey := leaseMap(restored.Leases)
	if len(restoredByKey) != len(savedByKey) {
		t.Fatalf("restored lease count = %d, want %d", len(restoredByKey), len(savedByKey))
	}
	for key, want := range savedByKey {
		got, ok := restoredByKey[key]
		if !ok {
			t.Fatalf("restored lease %s missing", key)
		}
		if got != want {
			t.Fatalf("lease %s differs\n got %+v\nwant %+v", key, got, want)
		}
		if got.Binding.DUID != want.Binding.DUID || got.Binding.IAID != want.Binding.IAID || got.Binding.Link != want.Binding.Link {
			t.Fatalf("identity differs for %s", key)
		}
		if got.Prefix != want.Prefix || got.Size != want.Size {
			t.Fatalf("prefix differs for %s", key)
		}
		if got.T1 != want.T1 || got.T2 != want.T2 || got.ExpiresAt != want.ExpiresAt {
			t.Fatalf("timers differ for %s", key)
		}
		if got.Generation != want.Generation {
			t.Fatalf("generation differs for %s", key)
		}
	}
	if gotBlock := leaseMap(restored.Leases)[leaseKey(blockLease)]; gotBlock.Size != 4 {
		t.Fatalf("restored block size = %d, want 4", gotBlock.Size)
	}
	if used, total := restoredGate.PoolUsage(); used != 7 || total != 4096 {
		t.Fatalf("restored usage = %d/%d, want 7/4096", used, total)
	}
	if _, ok := restoredGate.QuarantineFor(dLease.Prefix); !ok {
		t.Fatal("restored quarantine missing")
	}
	saved.Leases[0].Binding.Link = "tampered"
	saved.Leases[0].T1 = 1
	for _, l := range mustSnapshot(t, restoredGate).Leases {
		if l.Binding.Link == "tampered" || l.T1 == 1 {
			t.Fatalf("snapshot aliases live lease state: %+v", l)
		}
	}
}

// 25. 坏快照的每一种校验失败都必须原子回滚，租约、隔离、统计与序列完全不变。
func TestSnapshotFailureAtomicRollback(t *testing.T) {
	cfg := bigConfig()
	g := newGate(t, cfg)
	a := binding(1, "eth0")
	b := binding(2, "eth0")
	c := binding(3, "eth0")
	d := binding(4, "eth0")
	e := binding(5, "eth0")
	mustAllocate(t, g, impl.LeaseRequest{Binding: a, Hint: childPrefix(poolBase52, 64, 60), HasHint: true, Now: 1000})
	mustAllocate(t, g, impl.LeaseRequest{Binding: b, Hint: childPrefix(poolBase52, 64, 61), HasHint: true, Now: 1000})
	blockLease := mustAllocate(t, g, impl.LeaseRequest{Binding: c, Hint: childPrefix(poolBase52, 64, 64), HasHint: true, Size: 4, Now: 1000})
	dLease := mustAllocate(t, g, impl.LeaseRequest{Binding: d, Hint: childPrefix(poolBase52, 64, 70), HasHint: true, Now: 1000})
	if _, err := g.Decline(impl.DeclineRequest{Binding: d, Prefix: dLease.Prefix, Now: 1010, Reason: "conflict"}); err != nil {
		t.Fatalf("decline: %v", err)
	}
	mustAllocate(t, g, impl.LeaseRequest{Binding: e, Hint: childPrefix(poolBase52, 64, 71), HasHint: true, Now: 1020})
	after := mustSnapshot(t, g)

	makeCase := func(mutate func(*impl.GateSnapshot)) impl.GateSnapshot {
		s := cloneSnapshot(after)
		mutate(&s)
		return s
	}
	aIndex := leaseIndexByPrefix(t, after.Leases, childPrefix(poolBase52, 64, 60))
	blockIndex := blockLeaseIndex(t, after.Leases)
	cases := []struct {
		name string
		snap impl.GateSnapshot
	}{
		{"version", makeCase(func(s *impl.GateSnapshot) { s.Version = 99 })},
		{"duplicate-prefix", makeCase(func(s *impl.GateSnapshot) {
			dup := s.Leases[aIndex]
			dup.Binding.DUID = testDUID(93)
			dup.Binding.IAID = 93
			dup.Binding.Link = "eth9"
			s.Leases = append(s.Leases, dup)
		})},
		{"overlapping-block", makeCase(func(s *impl.GateSnapshot) {
			overlap := s.Leases[blockIndex]
			overlap.Binding.DUID = testDUID(92)
			overlap.Binding.IAID = 92
			overlap.Binding.Link = "eth9"
			overlap.Prefix = childPrefix(poolBase52, 64, 65)
			overlap.Size = 2
			s.Leases = append(s.Leases, overlap)
		})},
		{"prefix-outside-pool", makeCase(func(s *impl.GateSnapshot) {
			s.Leases[aIndex].Prefix = childPrefix("2001:db8:6900::/64", 64, 1)
		})},
		{"block-misaligned", makeCase(func(s *impl.GateSnapshot) {
			s.Leases[blockIndex].Prefix = childPrefix(poolBase52, 64, 65)
		})},
		{"block-too-large", makeCase(func(s *impl.GateSnapshot) {
			s.Leases[blockIndex].Size = impl.MaxLeaseBlockSize + 1
		})},
		{"conflict-overlaps-lease", makeCase(func(s *impl.GateSnapshot) {
			s.Conflicts = append(s.Conflicts, impl.ConflictRecord{
				Prefix:          blockLease.Prefix,
				Size:            1,
				Binding:         binding(91, "eth9"),
				Reason:          "invalid overlap",
				DeclinedAt:      1020,
				QuarantineUntil: 1200,
			})
		})},
		{"wrong-pool", makeCase(func(s *impl.GateSnapshot) {
			s.Pool = maskedPrefix("2001:db8:9900::/52")
		})},
		{"wrong-delegated-bits", makeCase(func(s *impl.GateSnapshot) {
			s.DelegatedBits = 60
		})},
		{"duplicate-client", makeCase(func(s *impl.GateSnapshot) {
			dup := s.Leases[aIndex]
			dup.Prefix = childPrefix(poolBase52, 64, 80)
			s.Leases = append(s.Leases, dup)
		})},
		{"zero-generation", makeCase(func(s *impl.GateSnapshot) {
			s.Leases[aIndex].Generation = 0
		})},
		{"bad-t1", makeCase(func(s *impl.GateSnapshot) {
			s.Leases[aIndex].T1++
		})},
		{"released-state", makeCase(func(s *impl.GateSnapshot) {
			s.Leases[aIndex].State = impl.LeaseReleased
		})},
		{"empty-link", makeCase(func(s *impl.GateSnapshot) {
			s.Leases[aIndex].Binding.Link = ""
		})},
		{"stats-active-mismatch", makeCase(func(s *impl.GateSnapshot) {
			s.Stats.Active++
		})},
		{"sequence-too-small", makeCase(func(s *impl.GateSnapshot) {
			s.Sequence = 0
		})},
	}
	for _, tc := range cases {
		err := g.RestoreSnapshot(tc.snap)
		if err == nil {
			t.Fatalf("%s: restore unexpectedly succeeded", tc.name)
		}
		if !errors.Is(err, impl.ErrBadSnapshot) && !errors.Is(err, impl.ErrSnapshotVersion) {
			t.Fatalf("%s: error = %v, want snapshot rejection", tc.name, err)
		}
		assertSnapshotEqual(t, tc.name+" rollback", mustSnapshot(t, g), after)
	}
	if _, ok := g.LeaseByClient(e); !ok {
		t.Fatal("post-snapshot lease lost after failed restores")
	}
	if _, ok := g.LeaseByClient(d); ok {
		t.Fatal("declined lease came back after failed restores")
	}
	if _, ok := g.QuarantineFor(dLease.Prefix); !ok {
		t.Fatal("quarantine lost after failed restores")
	}
	if used, _ := g.PoolUsage(); used != 8 {
		t.Fatalf("usage = %d, want 8", used)
	}
}

// 26. 快照内部一致性：定时器推导、块范围、隔离窗口、统计与存活状态逐项校验。
func TestSnapshotRejectsInconsistentLeaseGraph(t *testing.T) {
	cfg := bigConfig()
	g := newGate(t, cfg)
	a := binding(1, "eth0")
	b := binding(2, "eth0")
	c := binding(3, "eth0")
	mustAllocate(t, g, impl.LeaseRequest{Binding: a, Hint: childPrefix(poolBase52, 64, 80), HasHint: true, Now: 1000})
	mustAllocate(t, g, impl.LeaseRequest{Binding: b, Hint: childPrefix(poolBase52, 64, 84), HasHint: true, Size: 4, Now: 1000})
	cLease := mustAllocate(t, g, impl.LeaseRequest{Binding: c, Hint: childPrefix(poolBase52, 64, 90), HasHint: true, Now: 1000})
	if _, err := g.Decline(impl.DeclineRequest{Binding: c, Prefix: cLease.Prefix, Now: 1010, Reason: "conflict"}); err != nil {
		t.Fatalf("decline: %v", err)
	}
	saved := mustSnapshot(t, g)
	aIndex := leaseIndexByPrefix(t, saved.Leases, childPrefix(poolBase52, 64, 80))
	blockIndex := blockLeaseIndex(t, saved.Leases)
	makeCase := func(mutate func(*impl.GateSnapshot)) impl.GateSnapshot {
		s := cloneSnapshot(saved)
		mutate(&s)
		return s
	}
	cases := []struct {
		name string
		snap impl.GateSnapshot
	}{
		{"t1-mismatch", makeCase(func(s *impl.GateSnapshot) { s.Leases[aIndex].T1 += 3 })},
		{"t2-mismatch", makeCase(func(s *impl.GateSnapshot) { s.Leases[aIndex].T2 += 3 })},
		{"expiry-mismatch", makeCase(func(s *impl.GateSnapshot) { s.Leases[aIndex].ExpiresAt += 3 })},
		{"preferred-gt-valid", makeCase(func(s *impl.GateSnapshot) {
			s.Leases[aIndex].Preferred = s.Leases[aIndex].Valid + 1
		})},
		{"zero-valid", makeCase(func(s *impl.GateSnapshot) { s.Leases[aIndex].Valid = 0 })},
		{"zero-generation", makeCase(func(s *impl.GateSnapshot) { s.Leases[aIndex].Generation = 0 })},
		{"block-past-pool", makeCase(func(s *impl.GateSnapshot) {
			s.Leases[blockIndex].Prefix = childPrefix(poolBase52, 64, 4094)
			s.Leases[blockIndex].Size = 4
		})},
		{"block-zero-size", makeCase(func(s *impl.GateSnapshot) { s.Leases[blockIndex].Size = 0 })},
		{"conflict-zero-size", makeCase(func(s *impl.GateSnapshot) { s.Conflicts[0].Size = 0 })},
		{"conflict-window", makeCase(func(s *impl.GateSnapshot) {
			s.Conflicts[0].QuarantineUntil = s.Conflicts[0].DeclinedAt - 1
		})},
		{"conflict-duplicate", makeCase(func(s *impl.GateSnapshot) {
			s.Conflicts = append(s.Conflicts, s.Conflicts[0])
		})},
		{"conflict-overlap-lease", makeCase(func(s *impl.GateSnapshot) {
			s.Conflicts[0].Prefix = s.Leases[aIndex].Prefix
		})},
		{"conflict-count-mismatch", makeCase(func(s *impl.GateSnapshot) { s.Stats.Conflicts++ })},
		{"prefix-bits-mismatch", makeCase(func(s *impl.GateSnapshot) { s.Leases[aIndex].Prefix.Bits = 60 })},
		{"negative-bound", makeCase(func(s *impl.GateSnapshot) { s.Leases[aIndex].BoundAt = -1 })},
		{"unknown-state", makeCase(func(s *impl.GateSnapshot) { s.Leases[aIndex].State = impl.LeaseUnknown })},
	}
	for _, tc := range cases {
		err := g.RestoreSnapshot(tc.snap)
		if err == nil {
			t.Fatalf("%s: restore unexpectedly succeeded", tc.name)
		}
		if !errors.Is(err, impl.ErrBadSnapshot) && !errors.Is(err, impl.ErrSnapshotVersion) {
			t.Fatalf("%s: error = %v, want snapshot rejection", tc.name, err)
		}
		assertSnapshotEqual(t, tc.name+" rollback", mustSnapshot(t, g), saved)
	}
	if used, _ := g.PoolUsage(); used != 6 {
		t.Fatalf("usage = %d, want 6", used)
	}
	if st := g.Stats(); st.Active != 2 || st.Conflicts != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

// 27. 恢复后代际与 T1/T2 精确保留，后续操作从快照代际继续递增，不回退为新授予。
func TestSnapshotRestorePreservesGenerationAndTimers(t *testing.T) {
	cfg := bigConfig()
	g := newGate(t, cfg)
	b := binding(1, "eth0")
	lease := mustAllocate(t, g, impl.LeaseRequest{Binding: b, Hint: childPrefix(poolBase52, 64, 100), HasHint: true, Preferred: 60, Valid: 100, Now: 1000})
	if _, err := g.Renew(impl.RenewRequest{Binding: b, Prefix: lease.Prefix, Preferred: 60, Valid: 100, Now: 1050}); err != nil {
		t.Fatalf("renew: %v", err)
	}
	rebound, err := g.Rebind(impl.RebindRequest{Binding: binding(1, "eth1"), Prefix: lease.Prefix, Preferred: 60, Valid: 100, Now: 1080})
	if err != nil {
		t.Fatalf("rebind: %v", err)
	}
	if rebound.Generation != 3 || rebound.BoundAt != 1080 || rebound.T1 != 1130 || rebound.T2 != 1160 || rebound.ExpiresAt != 1180 {
		t.Fatalf("pre-snapshot lease = %+v", rebound)
	}
	saved := mustSnapshot(t, g)
	if saved.Stats.Renewed != 1 || saved.Stats.Rebound != 1 || saved.Sequence < 3 {
		t.Fatalf("pre-snapshot stats = %+v sequence %d", saved.Stats, saved.Sequence)
	}
	restoredGate := newGate(t, cfg)
	if err := restoredGate.RestoreSnapshot(saved); err != nil {
		t.Fatalf("restore: %v", err)
	}
	restored, ok := restoredGate.LeaseByClient(binding(1, "eth1"))
	if !ok {
		t.Fatal("restored lease missing")
	}
	if restored.Generation != 3 || restored.BoundAt != 1080 || restored.T1 != 1130 || restored.T2 != 1160 || restored.ExpiresAt != 1180 || restored.State != impl.LeaseRebinding {
		t.Fatalf("restored lease = %+v", restored)
	}
	next, err := restoredGate.Renew(impl.RenewRequest{Binding: binding(1, "eth1"), Prefix: lease.Prefix, Preferred: 60, Valid: 100, Now: 1100})
	if err != nil {
		t.Fatalf("post-restore renew: %v", err)
	}
	if next.Generation != 4 || next.BoundAt != 1100 || next.T1 != 1150 || next.T2 != 1180 || next.ExpiresAt != 1200 {
		t.Fatalf("post-restore renew = %+v", next)
	}
	if st := restoredGate.Stats(); st.Renewed != 2 || st.Rebound != 1 || st.Active != 1 {
		t.Fatalf("post-restore stats = %+v", st)
	}
	if err := restoredGate.RestoreSnapshot(saved); err != nil {
		t.Fatalf("second restore: %v", err)
	}
	again, ok := restoredGate.LeaseByClient(binding(1, "eth1"))
	if !ok || again.Generation != 3 || again.BoundAt != 1080 || again.T2 != 1160 || again.ExpiresAt != 1180 {
		t.Fatalf("re-restored lease = %+v/%v", again, ok)
	}
	if st := restoredGate.Stats(); st.Renewed != 1 || st.Sequence != saved.Sequence {
		t.Fatalf("re-restored stats = %+v sequence %d, want %+v sequence %d", st, st.Sequence, saved.Stats, saved.Sequence)
	}
}

// 28. 单次分配 p99 不超过 5 毫秒，且在 4096 段池上完成 2048 条租约。
func TestAllocationP99UnderFiveMilliseconds(t *testing.T) {
	g := newGate(t, bigConfig())
	const n = 2048
	durations := make([]time.Duration, 0, n)
	for i := 0; i < n; i++ {
		req := impl.LeaseRequest{
			Binding:   impl.ClientBinding{DUID: testDUID(byte(i%200 + 1)), IAID: uint32(i), Link: "eth0"},
			Hint:      childPrefix(poolBase52, 64, uint64(i)),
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
		if lease.Prefix != req.Hint || lease.Size != 1 {
			t.Fatalf("allocate %d lease = %+v", i, lease)
		}
		durations = append(durations, elapsed)
	}
	if p99 := p99Duration(durations); p99 > 5*time.Millisecond {
		t.Fatalf("p99 = %v, want <= 5ms", p99)
	}
	if st := g.Stats(); st.Active != n || st.Allocated != n {
		t.Fatalf("stats = %+v", st)
	}
	if used, total := g.PoolUsage(); used != n || total != 4096 {
		t.Fatalf("usage = %d/%d, want %d/4096", used, total, n)
	}
}

// 29. 中继模式下重绑迁移链路：前缀不变、旧链路失效、新链路可续租、旧信封不能复用。
func TestRelayRebindMigrationAndReplayRejected(t *testing.T) {
	g := newGate(t, relayConfig())
	oldBinding := impl.ClientBinding{DUID: testDUID(1), IAID: 1, Link: "relay-a"}
	lease := mustAllocate(t, g, impl.LeaseRequest{
		Binding:   oldBinding,
		Hint:      childPrefix(poolBase52, 64, 3),
		HasHint:   true,
		Relay:     relayFor("relay-a", "r1"),
		HasRelay:  true,
		Preferred: 60,
		Valid:     100,
		Now:       1000,
	})
	if _, err := g.Rebind(impl.RebindRequest{
		Binding:  impl.ClientBinding{DUID: testDUID(1), IAID: 1, Link: "relay-b"},
		Prefix:   lease.Prefix,
		Relay:    relayFor("relay-b", "r2"),
		HasRelay: true,
		Now:      1079,
	}); !errors.Is(err, impl.ErrRebindTooEarly) {
		t.Fatalf("early relay rebind error = %v, want ErrRebindTooEarly", err)
	}
	newBinding := impl.ClientBinding{DUID: testDUID(1), IAID: 1, Link: "relay-b"}
	rebound, err := g.Rebind(impl.RebindRequest{
		Binding:   newBinding,
		Prefix:    lease.Prefix,
		Relay:     relayFor("relay-b", "r2"),
		HasRelay:  true,
		Preferred: 60,
		Valid:     100,
		Now:       1080,
	})
	if err != nil {
		t.Fatalf("relay rebind: %v", err)
	}
	if rebound.Prefix != lease.Prefix || rebound.Binding.Link != "relay-b" || rebound.Generation != 2 {
		t.Fatalf("rebound lease = %+v", rebound)
	}
	if _, err := g.Renew(impl.RenewRequest{
		Binding:  oldBinding,
		Prefix:   lease.Prefix,
		Relay:    relayFor("relay-a", "r3"),
		HasRelay: true,
		Now:      1081,
	}); !errors.Is(err, impl.ErrLinkMismatch) {
		t.Fatalf("old-link relay renew error = %v, want ErrLinkMismatch", err)
	}
	if _, err := g.Renew(impl.RenewRequest{
		Binding:  newBinding,
		Prefix:   lease.Prefix,
		Relay:    relayFor("relay-b", "r4"),
		HasRelay: true,
		Now:      1081,
	}); err != nil {
		t.Fatalf("new-link relay renew: %v", err)
	}
	if err := g.Release(impl.ReleaseRequest{
		Binding:  newBinding,
		Prefix:   lease.Prefix,
		Relay:    relayFor("relay-b", "r2"),
		HasRelay: true,
		Now:      1082,
	}); !errors.Is(err, impl.ErrRelayReplay) {
		t.Fatalf("replayed rebind envelope error = %v, want ErrRelayReplay", err)
	}
	if _, err := g.Allocate(impl.LeaseRequest{
		Binding:  impl.ClientBinding{DUID: testDUID(2), IAID: 1, Link: "relay-a"},
		Hint:     lease.Prefix,
		HasHint:  true,
		Relay:    relayFor("relay-a", "r5"),
		HasRelay: true,
		Now:      1082,
	}); !errors.Is(err, impl.ErrHintInUse) {
		t.Fatalf("migrated prefix allocate error = %v, want ErrHintInUse", err)
	}
	third := mustAllocate(t, g, impl.LeaseRequest{
		Binding:  impl.ClientBinding{DUID: testDUID(2), IAID: 2, Link: "relay-a"},
		Relay:    relayFor("relay-a", "r6"),
		HasRelay: true,
		Now:      1082,
	})
	fourth := mustAllocate(t, g, impl.LeaseRequest{
		Binding:  impl.ClientBinding{DUID: testDUID(2), IAID: 3, Link: "relay-b"},
		Relay:    relayFor("relay-b", "r7"),
		HasRelay: true,
		Now:      1082,
	})
	if third.Prefix != childPrefix(poolBase52, 64, 0) || fourth.Prefix != childPrefix(poolBase52, 64, 1) {
		t.Fatalf("post-migration prefix allocation = %v/%v, want 0/1", third.Prefix, fourth.Prefix)
	}
	if used, _ := g.PoolUsage(); used != 3 {
		t.Fatalf("usage = %d, want 3", used)
	}
	if st := g.Stats(); st.Active != 3 || st.Rebound != 1 || st.Renewed != 1 || st.Rejected != 4 {
		t.Fatalf("stats = %+v, want rejected 4", st)
	}
}

// 30. 释放与过期的旧身份被复用后，旧报文不得影响新租约，代际不得继承。
func TestStateMachineNeverRegressesAcrossReplay(t *testing.T) {
	g := newGate(t, bigConfig())
	prefix70 := childPrefix(poolBase52, 64, 70)
	prefix72 := childPrefix(poolBase52, 64, 72)
	a := binding(1, "eth0")
	mustAllocate(t, g, impl.LeaseRequest{Binding: a, Hint: prefix70, HasHint: true, Preferred: 60, Valid: 100, Now: 1000})
	if err := g.Release(impl.ReleaseRequest{Binding: a, Prefix: prefix70, Now: 1050}); err != nil {
		t.Fatalf("release a: %v", err)
	}
	b := binding(2, "eth0")
	reused := mustAllocate(t, g, impl.LeaseRequest{Binding: b, Hint: prefix70, HasHint: true, Preferred: 60, Valid: 100, Now: 1051})
	if reused.Generation != 1 {
		t.Fatalf("reused lease generation = %d, want 1", reused.Generation)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: a, Prefix: prefix70, Now: 1052}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("released renew error = %v, want ErrLeaseNotFound", err)
	}
	if _, err := g.Rebind(impl.RebindRequest{Binding: a, Prefix: prefix70, Now: 1052}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("released rebind error = %v, want ErrLeaseNotFound", err)
	}
	if err := g.Release(impl.ReleaseRequest{Binding: a, Prefix: prefix70, Now: 1052}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("released release error = %v, want ErrLeaseNotFound", err)
	}
	if _, err := g.Decline(impl.DeclineRequest{Binding: a, Prefix: prefix70, Now: 1052}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("released decline error = %v, want ErrLeaseNotFound", err)
	}
	if owner, ok := g.PrefixOwner(prefix70); !ok || owner.Binding != b {
		t.Fatalf("prefix 70 owner = %+v/%v, want %+v", owner, ok, b)
	}
	c := binding(3, "eth0")
	mustAllocate(t, g, impl.LeaseRequest{Binding: c, Hint: childPrefix(poolBase52, 64, 71), HasHint: true, Preferred: 60, Valid: 100, Now: 1050})
	d := binding(4, "eth0")
	mustAllocate(t, g, impl.LeaseRequest{Binding: d, Hint: prefix72, HasHint: true, Preferred: 60, Valid: 100, Now: 1000})
	if n, err := g.ReclaimExpired(1100); err != nil || n != 1 {
		t.Fatalf("reclaim = %d/%v, want 1/nil", n, err)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: d, Prefix: prefix72, Now: 1100}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("expired renew error = %v, want ErrLeaseNotFound", err)
	}
	if _, err := g.Rebind(impl.RebindRequest{Binding: d, Prefix: prefix72, Now: 1100}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("expired rebind error = %v, want ErrLeaseNotFound", err)
	}
	if err := g.Release(impl.ReleaseRequest{Binding: d, Prefix: prefix72, Now: 1100}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("expired release error = %v, want ErrLeaseNotFound", err)
	}
	if _, err := g.Decline(impl.DeclineRequest{Binding: d, Prefix: prefix72, Now: 1100}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("expired decline error = %v, want ErrLeaseNotFound", err)
	}
	e := binding(5, "eth0")
	reused72 := mustAllocate(t, g, impl.LeaseRequest{Binding: e, Hint: prefix72, HasHint: true, Preferred: 60, Valid: 100, Now: 1100})
	if reused72.Generation != 1 {
		t.Fatalf("reused expired prefix generation = %d, want 1", reused72.Generation)
	}
	if _, err := g.Renew(impl.RenewRequest{Binding: d, Prefix: prefix72, Now: 1101}); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("replayed expired renew error = %v, want ErrLeaseNotFound", err)
	}
	if owner, ok := g.PrefixOwner(prefix72); !ok || owner.Binding != e {
		t.Fatalf("prefix 72 owner = %+v/%v, want %+v", owner, ok, e)
	}
	leases := g.Leases()
	if len(leases) != 3 {
		t.Fatalf("active leases = %d, want 3", len(leases))
	}
	for _, l := range leases {
		if l.Generation != 1 {
			t.Fatalf("active lease inherited generation: %+v", l)
		}
		if l.State != impl.LeaseBound {
			t.Fatalf("active lease state = %v, want bound", l.State)
		}
	}
	if st := g.Stats(); st.Active != 3 || st.Allocated != 5 || st.Released != 1 || st.Expired != 1 || st.Rejected != 8 {
		t.Fatalf("stats = %+v", st)
	}
}
