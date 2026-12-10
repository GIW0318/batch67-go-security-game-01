package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-arp-binding-guard"
)

func testBindingConfig() impl.BindingConfig {
	return impl.BindingConfig{
		MaxBindings: 16,
		ClaimRounds: 4,
		PortCap:     8,
	}
}

func newBindingGuard(t *testing.T, cfg impl.BindingConfig) *impl.BindingGuard {
	t.Helper()
	return impl.NewBindingGuard(cfg)
}

func claimBinding(t *testing.T, guard *impl.BindingGuard, ip, mac string) impl.BindingClaim {
	t.Helper()
	claim, err := guard.Claim(ip, mac)
	if err != nil {
		t.Fatalf("Claim(%s, %s): %v", ip, mac, err)
	}
	return claim
}

func claimBindingOnPort(t *testing.T, guard *impl.BindingGuard, ip, mac, port string) impl.BindingClaim {
	t.Helper()
	claim, err := guard.ClaimOnPort(ip, mac, port)
	if err != nil {
		t.Fatalf("ClaimOnPort(%s, %s, %s): %v", ip, mac, port, err)
	}
	return claim
}

func commitBinding(t *testing.T, guard *impl.BindingGuard, ip, mac string) impl.BindingCommitReport {
	t.Helper()
	report, err := guard.Commit(ip, mac)
	if err != nil {
		t.Fatalf("Commit(%s, %s): %v", ip, mac, err)
	}
	return report
}

func TestNewBindingGuardStartsEmpty(t *testing.T) {
	cfg := testBindingConfig()
	guard := newBindingGuard(t, cfg)
	if got := guard.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := guard.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh guard", got)
	}
	if got := guard.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh guard", got)
	}
	if got := guard.Round(); got != 0 {
		t.Fatalf("Round() = %d, want 0 for a fresh guard", got)
	}
	if got := guard.ClaimCount(); got != 0 {
		t.Fatalf("ClaimCount() = %d, want 0", got)
	}
	if got := guard.PendingClaimCount(); got != 0 {
		t.Fatalf("PendingClaimCount() = %d, want 0", got)
	}
	if got := guard.BindingCount(); got != 0 {
		t.Fatalf("BindingCount() = %d, want 0", got)
	}
	if got := guard.PortCount(); got != 0 {
		t.Fatalf("PortCount() = %d, want 0", got)
	}
	if got := guard.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want 0", got)
	}
	if _, ok := guard.ClaimFor("203.0.113.9", "mac-a"); ok {
		t.Fatal("ClaimFor reported a claim that was never staged")
	}
	if got := guard.Claims(); len(got) != 0 {
		t.Fatalf("Claims() = %+v, want none", got)
	}
	if got := guard.ClaimsFor("203.0.113.9"); len(got) != 0 {
		t.Fatalf("ClaimsFor(203.0.113.9) = %+v, want none", got)
	}
	if _, ok := guard.Binding("203.0.113.9"); ok {
		t.Fatal("Binding reported an address that was never bound")
	}
	if got := guard.Bindings(); len(got) != 0 {
		t.Fatalf("Bindings() = %+v, want none", got)
	}
	if got := guard.PortBindings("port-1"); len(got) != 0 {
		t.Fatalf("PortBindings(port-1) = %+v, want none", got)
	}
	if got := guard.Ports(); len(got) != 0 {
		t.Fatalf("Ports() = %+v, want none", got)
	}
	stats := guard.Stats()
	if stats.Claims != 0 || stats.Bindings != 0 || stats.Claimed != 0 || stats.Committed != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty guard at generation 1", stats)
	}
	claim := claimBinding(t, guard, "203.0.113.9", "mac-a")
	if claim.IP != "203.0.113.9" || claim.MAC != "mac-a" || claim.Port != "" {
		t.Fatalf("Claim = %+v, want a claim for the address without a port", claim)
	}
	if claim.State != impl.ClaimPending || claim.Round != 0 || claim.ExpiresRound != 4 {
		t.Fatalf("Claim = %+v, want a pending claim from round 0 expiring in round 4", claim)
	}
	if claim.Revision != 1 || claim.Generation != 1 {
		t.Fatalf("Claim = %+v, want revision 1 and generation 1", claim)
	}
	if got := guard.ClaimCount(); got != 1 {
		t.Fatalf("ClaimCount() = %d, want 1", got)
	}
}

func TestConfigureAppliesWiderBounds(t *testing.T) {
	cfg := testBindingConfig()
	cfg.MaxBindings = 4
	cfg.ClaimRounds = 2
	cfg.PortCap = 2
	guard := newBindingGuard(t, cfg)
	for index := 0; index < 2; index++ {
		claimBinding(t, guard, fmt.Sprintf("10.0.0.%d", index), fmt.Sprintf("mac-%d", index))
	}
	wider := cfg
	wider.MaxBindings = 8
	wider.ClaimRounds = 4
	wider.PortCap = 8
	if err := guard.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := guard.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := guard.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3 after one accepted configuration", got)
	}
	if got := guard.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	for index := 2; index < 8; index++ {
		claimBinding(t, guard, fmt.Sprintf("10.0.0.%d", index), fmt.Sprintf("mac-%d", index))
	}
	if got := guard.ClaimCount(); got != 8 {
		t.Fatalf("ClaimCount() = %d, want the eight entries the widened table allows", got)
	}
	if _, err := guard.Claim("10.0.0.9", "mac-9"); !errors.Is(err, impl.ErrBindingLimit) {
		t.Fatalf("Claim beyond the widened table = %v, want ErrBindingLimit", err)
	}
	report := commitBinding(t, guard, "10.0.0.0", "mac-0")
	if report.Bindings != 1 || report.Revision != 10 || report.Generation != 3 {
		t.Fatalf("Commit = %+v, want one binding at revision 10 and generation 3", report)
	}
	if got := guard.BindingCount(); got != 1 {
		t.Fatalf("BindingCount() = %d, want 1", got)
	}
	if got := guard.PendingClaimCount(); got != 7 {
		t.Fatalf("PendingClaimCount() = %d, want 7", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testBindingConfig()
	cfg.MaxBindings = 2
	cfg.ClaimRounds = 2
	cfg.PortCap = 1
	guard := newBindingGuard(t, cfg)
	claimBinding(t, guard, "10.0.0.1", "mac-1")
	commitBinding(t, guard, "10.0.0.1", "mac-1")
	claimBinding(t, guard, "10.0.0.2", "mac-2")
	cases := []struct {
		name string
		cfg  impl.BindingConfig
	}{
		{"zero table", impl.BindingConfig{MaxBindings: 0, ClaimRounds: 2, PortCap: 1}},
		{"zero claim rounds", impl.BindingConfig{MaxBindings: 2, ClaimRounds: 0, PortCap: 1}},
		{"negative port cap", impl.BindingConfig{MaxBindings: 2, ClaimRounds: 2, PortCap: -1}},
		{"table below the live entries", impl.BindingConfig{MaxBindings: 1, ClaimRounds: 2, PortCap: 1}},
	}
	for _, testCase := range cases {
		if err := guard.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := guard.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := guard.Revision(); got != 3 {
		t.Fatalf("Revision() after rejected configurations = %d, want 3", got)
	}
	if got := guard.Generation(); got != 2 {
		t.Fatalf("Generation() after rejected configurations = %d, want 2", got)
	}
}

func TestClaimAndCommitBinding(t *testing.T) {
	guard := newBindingGuard(t, testBindingConfig())
	staged := claimBinding(t, guard, "203.0.113.9", "mac-a")
	if staged.State != impl.ClaimPending || staged.Revision != 1 {
		t.Fatalf("Claim = %+v, want a pending claim at revision 1", staged)
	}
	stored, ok := guard.ClaimFor("203.0.113.9", "mac-a")
	if !ok || stored.State != impl.ClaimPending || stored.ExpiresRound != 4 {
		t.Fatalf("ClaimFor = %+v/%v, want the pending claim expiring in round 4", stored, ok)
	}
	if got := guard.ClaimsFor("203.0.113.9"); len(got) != 1 || got[0].MAC != "mac-a" {
		t.Fatalf("ClaimsFor = %+v, want mac-a", got)
	}
	report := commitBinding(t, guard, "203.0.113.9", "mac-a")
	if report.IP != "203.0.113.9" || report.MAC != "mac-a" || report.Port != "" || report.Bindings != 1 {
		t.Fatalf("Commit = %+v, want one binding for the address", report)
	}
	if report.Revision != 2 || report.Generation != 2 {
		t.Fatalf("Commit = %+v, want revision 2 and generation 2", report)
	}
	binding, ok := guard.Binding("203.0.113.9")
	if !ok || binding.MAC != "mac-a" || binding.Round != 0 || binding.Revision != 2 {
		t.Fatalf("Binding = %+v/%v, want the effective binding at revision 2", binding, ok)
	}
	if got := guard.ClaimCount(); got != 0 {
		t.Fatalf("ClaimCount() = %d, want the claim resolved by the commit", got)
	}
	if got := guard.PendingClaimCount(); got != 0 {
		t.Fatalf("PendingClaimCount() = %d, want 0", got)
	}
	if got := guard.BindingCount(); got != 1 {
		t.Fatalf("BindingCount() = %d, want 1", got)
	}
	if got := guard.Claims(); len(got) != 0 {
		t.Fatalf("Claims() = %+v, want none", got)
	}
	if got := guard.Bindings(); len(got) != 1 || got[0].IP != "203.0.113.9" {
		t.Fatalf("Bindings() = %+v, want the address", got)
	}
	stats := guard.Stats()
	if stats.Claimed != 1 || stats.Committed != 1 || stats.Bindings != 1 || stats.Pending != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one claim and one commit", stats)
	}
}

func TestClaimOnPortPublishesPortTable(t *testing.T) {
	guard := newBindingGuard(t, testBindingConfig())
	staged := claimBindingOnPort(t, guard, "203.0.113.9", "mac-a", "port-1")
	if staged.Port != "port-1" || staged.State != impl.ClaimPending {
		t.Fatalf("ClaimOnPort = %+v, want a pending claim recorded on port-1", staged)
	}
	report := commitBinding(t, guard, "203.0.113.9", "mac-a")
	if report.Port != "port-1" || report.Revision != 2 || report.Generation != 2 {
		t.Fatalf("Commit = %+v, want the binding published on port-1", report)
	}
	if got := guard.PortCount(); got != 1 {
		t.Fatalf("PortCount() = %d, want 1", got)
	}
	if got := guard.Ports(); len(got) != 1 || got[0] != "port-1" {
		t.Fatalf("Ports() = %+v, want port-1", got)
	}
	bound := guard.PortBindings("port-1")
	if len(bound) != 1 || bound[0].IP != "203.0.113.9" || bound[0].MAC != "mac-a" {
		t.Fatalf("PortBindings(port-1) = %+v, want the address", bound)
	}
	if got := guard.PortBindings("port-2"); len(got) != 0 {
		t.Fatalf("PortBindings(port-2) = %+v, want none", got)
	}
	released, err := guard.Unbind("203.0.113.9")
	if err != nil {
		t.Fatalf("Unbind: %v", err)
	}
	if released.Port != "port-1" || released.Revision != 3 || released.Generation != 3 {
		t.Fatalf("Unbind = %+v, want the released binding at revision 3 and generation 3", released)
	}
	if got := guard.PortCount(); got != 0 {
		t.Fatalf("PortCount() after the release = %d, want 0", got)
	}
	if got := guard.Ports(); len(got) != 0 {
		t.Fatalf("Ports() after the release = %+v, want none", got)
	}
	if got := guard.PortBindings("port-1"); len(got) != 0 {
		t.Fatalf("PortBindings(port-1) after the release = %+v, want none", got)
	}
	if got := guard.Stats().Released; got != 1 {
		t.Fatalf("Stats().Released = %d, want 1", got)
	}
}

func TestUnbindReleasesAddressAndSlot(t *testing.T) {
	guard := newBindingGuard(t, testBindingConfig())
	claimBinding(t, guard, "203.0.113.9", "mac-a")
	commitBinding(t, guard, "203.0.113.9", "mac-a")
	released, err := guard.Unbind("203.0.113.9")
	if err != nil {
		t.Fatalf("Unbind: %v", err)
	}
	if released.MAC != "mac-a" || released.Revision != 3 || released.Generation != 3 {
		t.Fatalf("Unbind = %+v, want mac-a released at revision 3 and generation 3", released)
	}
	if _, ok := guard.Binding("203.0.113.9"); ok {
		t.Fatal("Binding after the release succeeded, want the address unbound")
	}
	if got := guard.BindingCount(); got != 0 {
		t.Fatalf("BindingCount() = %d, want 0", got)
	}
	if _, err := guard.Unbind("203.0.113.9"); !errors.Is(err, impl.ErrBindingMissing) {
		t.Fatalf("second Unbind = %v, want ErrBindingMissing", err)
	}
	restaked := claimBinding(t, guard, "203.0.113.9", "mac-b")
	if restaked.Revision != 4 || restaked.State != impl.ClaimPending {
		t.Fatalf("Claim after the release = %+v, want a fresh claim at revision 4", restaked)
	}
	stats := guard.Stats()
	if stats.Committed != 1 || stats.Released != 1 || stats.Rejected != 1 || stats.Pending != 1 {
		t.Fatalf("Stats() = %+v, want one commit, one release, one rejection and one pending claim", stats)
	}
}

func TestClaimRejectsBoundAddressAndDuplicate(t *testing.T) {
	guard := newBindingGuard(t, testBindingConfig())
	claimBinding(t, guard, "203.0.113.9", "mac-a")
	commitBinding(t, guard, "203.0.113.9", "mac-a")
	if _, err := guard.Claim("203.0.113.9", "mac-b"); !errors.Is(err, impl.ErrBindingConflict) {
		t.Fatalf("Claim for a bound address with another hardware address = %v, want ErrBindingConflict", err)
	}
	if _, err := guard.Claim("203.0.113.9", "mac-a"); !errors.Is(err, impl.ErrBindingConflict) {
		t.Fatalf("Claim for a bound address with the same hardware address = %v, want ErrBindingConflict", err)
	}
	claimBinding(t, guard, "203.0.113.10", "mac-c")
	if _, err := guard.Claim("203.0.113.10", "mac-c"); !errors.Is(err, impl.ErrClaimExists) {
		t.Fatalf("duplicate Claim = %v, want ErrClaimExists", err)
	}
	competing := claimBinding(t, guard, "203.0.113.10", "mac-d")
	if competing.State != impl.ClaimPending || competing.Revision != 4 {
		t.Fatalf("competing Claim = %+v, want a second pending claim at revision 4", competing)
	}
	claims := guard.ClaimsFor("203.0.113.10")
	if len(claims) != 2 || claims[0].MAC != "mac-c" || claims[1].MAC != "mac-d" {
		t.Fatalf("ClaimsFor(203.0.113.10) = %+v, want mac-c then mac-d", claims)
	}
	if got := guard.Stats().Rejected; got != 3 {
		t.Fatalf("Stats().Rejected = %d, want 3", got)
	}
	if got := guard.ClaimCount(); got != 2 {
		t.Fatalf("ClaimCount() = %d, want 2", got)
	}
}

func TestClaimRejectsInvalidInput(t *testing.T) {
	guard := newBindingGuard(t, testBindingConfig())
	if _, err := guard.Claim("", "mac-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Claim with an empty address = %v, want ErrInvalidArgument", err)
	}
	if _, err := guard.Claim("203.0.113.9", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Claim with an empty hardware address = %v, want ErrInvalidArgument", err)
	}
	if _, err := guard.ClaimOnPort("203.0.113.9", "mac-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ClaimOnPort with an empty port = %v, want ErrInvalidArgument", err)
	}
	if _, err := guard.ClaimOnPort("", "mac-a", "port-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ClaimOnPort with an empty address = %v, want ErrInvalidArgument", err)
	}
	staged := claimBinding(t, guard, "203.0.113.9", "mac-a")
	if staged.Revision != 1 {
		t.Fatalf("Claim = %+v, want revision 1", staged)
	}
	stats := guard.Stats()
	if stats.Rejected != 4 || stats.Claimed != 1 || stats.Claims != 1 {
		t.Fatalf("Stats() = %+v, want one claim and four rejections", stats)
	}
}

func TestCommitRejectsMissingAndExpiredClaim(t *testing.T) {
	guard := newBindingGuard(t, testBindingConfig())
	if _, err := guard.Commit("203.0.113.9", "mac-a"); !errors.Is(err, impl.ErrClaimMissing) {
		t.Fatalf("Commit without a claim = %v, want ErrClaimMissing", err)
	}
	claimBinding(t, guard, "203.0.113.9", "mac-a")
	if _, err := guard.Commit("203.0.113.9", "mac-z"); !errors.Is(err, impl.ErrClaimMissing) {
		t.Fatalf("Commit with a different hardware address = %v, want ErrClaimMissing", err)
	}
	report, err := guard.AdvanceRound(4)
	if err != nil {
		t.Fatalf("AdvanceRound(4): %v", err)
	}
	if report.Current != 4 || report.Expired != 1 || report.Revision != 2 || report.Generation != 2 {
		t.Fatalf("AdvanceRound(4) = %+v, want the claim expired at round 4", report)
	}
	if _, err := guard.Commit("203.0.113.9", "mac-a"); !errors.Is(err, impl.ErrClaimMissing) {
		t.Fatalf("Commit after the expiry = %v, want ErrClaimMissing", err)
	}
	if got := guard.ClaimCount(); got != 0 {
		t.Fatalf("ClaimCount() = %d, want 0", got)
	}
	if got := guard.BindingCount(); got != 0 {
		t.Fatalf("BindingCount() = %d, want 0", got)
	}
	if got := guard.Stats().Rejected; got != 3 {
		t.Fatalf("Stats().Rejected = %d, want 3", got)
	}
	if got := guard.Stats().Expired; got != 1 {
		t.Fatalf("Stats().Expired = %d, want 1", got)
	}
}

func TestUnbindAndRoundRejectInvalidTargets(t *testing.T) {
	guard := newBindingGuard(t, testBindingConfig())
	if _, err := guard.Unbind(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Unbind with an empty address = %v, want ErrInvalidArgument", err)
	}
	if _, err := guard.Unbind("203.0.113.9"); !errors.Is(err, impl.ErrBindingMissing) {
		t.Fatalf("Unbind of an unbound address = %v, want ErrBindingMissing", err)
	}
	claimBinding(t, guard, "203.0.113.9", "mac-a")
	commitBinding(t, guard, "203.0.113.9", "mac-a")
	if _, err := guard.Unbind("203.0.113.9"); err != nil {
		t.Fatalf("Unbind: %v", err)
	}
	if _, err := guard.Unbind("203.0.113.9"); !errors.Is(err, impl.ErrBindingMissing) {
		t.Fatalf("second Unbind = %v, want ErrBindingMissing", err)
	}
	if _, err := guard.AdvanceRound(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AdvanceRound(0) = %v, want ErrInvalidArgument", err)
	}
	if _, err := guard.AdvanceRound(-3); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AdvanceRound(-3) = %v, want ErrInvalidArgument", err)
	}
	if got := guard.Stats().Rejected; got != 5 {
		t.Fatalf("Stats().Rejected = %d, want 5", got)
	}
	if got := guard.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
}

func TestBindingCapacityIsEnforced(t *testing.T) {
	cfg := testBindingConfig()
	cfg.MaxBindings = 3
	guard := newBindingGuard(t, cfg)
	for index := 0; index < 3; index++ {
		claimBinding(t, guard, fmt.Sprintf("10.0.0.%d", index), fmt.Sprintf("mac-%d", index))
	}
	if got := guard.ClaimCount(); got != 3 {
		t.Fatalf("ClaimCount() = %d, want 3", got)
	}
	if _, err := guard.Claim("10.0.0.3", "mac-3"); !errors.Is(err, impl.ErrBindingLimit) {
		t.Fatalf("Claim beyond the table = %v, want ErrBindingLimit", err)
	}
	commitBinding(t, guard, "10.0.0.0", "mac-0")
	if got := guard.BindingCount(); got != 1 {
		t.Fatalf("BindingCount() = %d, want 1", got)
	}
	if got := guard.PendingClaimCount(); got != 2 {
		t.Fatalf("PendingClaimCount() = %d, want 2", got)
	}
	if _, err := guard.Claim("10.0.0.3", "mac-3"); !errors.Is(err, impl.ErrBindingLimit) {
		t.Fatalf("Claim beyond the table after a commit = %v, want ErrBindingLimit", err)
	}
	stats := guard.Stats()
	if stats.Bindings != 1 || stats.Pending != 2 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one binding, two pending claims and two rejections", stats)
	}
}

func TestRoundSweepCountsExpiredClaims(t *testing.T) {
	cfg := testBindingConfig()
	cfg.MaxBindings = 64
	cfg.ClaimRounds = 3
	guard := newBindingGuard(t, cfg)
	for index := 0; index < 10; index++ {
		claimBinding(t, guard, fmt.Sprintf("10.0.0.%d", index), fmt.Sprintf("mac-%d", index))
	}
	if got := guard.Revision(); got != 10 {
		t.Fatalf("Revision() = %d, want 10 after ten claims", got)
	}
	first, err := guard.AdvanceRound(2)
	if err != nil {
		t.Fatalf("AdvanceRound(2): %v", err)
	}
	if first.Current != 2 || first.Expired != 0 || first.Revision != 11 || first.Generation != 1 {
		t.Fatalf("AdvanceRound(2) = %+v, want no expiry at round 2 and an unchanged generation", first)
	}
	second, err := guard.AdvanceRound(1)
	if err != nil {
		t.Fatalf("AdvanceRound(1): %v", err)
	}
	if second.Current != 3 || second.Expired != 10 || second.Revision != 12 || second.Generation != 2 {
		t.Fatalf("AdvanceRound(1) = %+v, want ten expiries at round 3 and generation 2", second)
	}
	if got := guard.ClaimCount(); got != 0 {
		t.Fatalf("ClaimCount() = %d, want 0", got)
	}
	stats := guard.Stats()
	if stats.Expired != 10 || stats.Pending != 0 || stats.Bindings != 0 {
		t.Fatalf("Stats() = %+v, want ten expiries and an empty table", stats)
	}
}

func TestSnapshotRoundTripKeepsBindingsAndClaims(t *testing.T) {
	cfg := testBindingConfig()
	guard := newBindingGuard(t, cfg)
	claimBinding(t, guard, "203.0.113.9", "mac-a")
	commitBinding(t, guard, "203.0.113.9", "mac-a")
	claimBindingOnPort(t, guard, "203.0.113.10", "mac-b", "port-1")
	claimBinding(t, guard, "203.0.113.11", "mac-c")
	data, err := guard.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewBindingGuard(impl.BindingConfig{MaxBindings: 1, ClaimRounds: 1, PortCap: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Revision(); got != 4 {
		t.Fatalf("Revision() after restore = %d, want 4", got)
	}
	if got := fresh.Generation(); got != 2 {
		t.Fatalf("Generation() after restore = %d, want 2", got)
	}
	if got := fresh.BindingCount(); got != 1 {
		t.Fatalf("BindingCount() after restore = %d, want 1", got)
	}
	if got := fresh.ClaimCount(); got != 2 {
		t.Fatalf("ClaimCount() after restore = %d, want 2", got)
	}
	if got := fresh.PendingClaimCount(); got != 2 {
		t.Fatalf("PendingClaimCount() after restore = %d, want 2", got)
	}
	binding, ok := fresh.Binding("203.0.113.9")
	if !ok || binding.MAC != "mac-a" || binding.Port != "" {
		t.Fatalf("Binding after restore = %+v/%v, want the saved binding", binding, ok)
	}
	claims := fresh.ClaimsFor("203.0.113.10")
	if len(claims) != 1 || claims[0].Port != "port-1" || claims[0].MAC != "mac-b" {
		t.Fatalf("ClaimsFor(203.0.113.10) after restore = %+v, want the port-1 claim", claims)
	}
	stats := fresh.Stats()
	if stats.Claimed != 3 || stats.Committed != 1 || stats.Bindings != 1 || stats.Pending != 2 {
		t.Fatalf("Stats() after restore = %+v, want the saved counters", stats)
	}
	published := commitBinding(t, fresh, "203.0.113.10", "mac-b")
	if published.Port != "port-1" || published.Revision != 5 || published.Generation != 3 {
		t.Fatalf("Commit after restore = %+v, want the port-1 binding at revision 5", published)
	}
	if got := fresh.PortBindings("port-1"); len(got) != 1 || got[0].IP != "203.0.113.10" {
		t.Fatalf("PortBindings(port-1) after restore = %+v, want the new binding", got)
	}
	if _, err := fresh.Unbind("203.0.113.9"); err != nil {
		t.Fatalf("Unbind after restore: %v", err)
	}
	if got := fresh.Revision(); got != 6 {
		t.Fatalf("Revision() after the release = %d, want 6", got)
	}
	if got := fresh.Generation(); got != 4 {
		t.Fatalf("Generation() after the release = %d, want 4", got)
	}
	restaked := claimBinding(t, fresh, "203.0.113.12", "mac-d")
	if restaked.Revision != 7 {
		t.Fatalf("Claim after restore = %+v, want revision 7", restaked)
	}
	if got := fresh.BindingCount(); got != 1 {
		t.Fatalf("BindingCount() after restore = %d, want 1", got)
	}
	if got := fresh.ClaimCount(); got != 2 {
		t.Fatalf("ClaimCount() after restore = %d, want 2", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	guard := newBindingGuard(t, testBindingConfig())
	claimBinding(t, guard, "203.0.113.9", "mac-a")
	commitBinding(t, guard, "203.0.113.9", "mac-a")
	claimBinding(t, guard, "203.0.113.10", "mac-b")
	good, err := guard.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-an-arp-binding-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for index, payload := range payloads {
		if err := guard.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(payload), err)
		}
		if got := guard.Revision(); got != 3 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 3", index, got)
		}
		if got := guard.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", index, got)
		}
		if got := guard.BindingCount(); got != 1 {
			t.Fatalf("BindingCount() after rejected payload %d = %d, want 1", index, got)
		}
		if got := guard.ClaimCount(); got != 1 {
			t.Fatalf("ClaimCount() after rejected payload %d = %d, want 1", index, got)
		}
		if _, ok := guard.Binding("203.0.113.9"); !ok {
			t.Fatalf("Binding after rejected payload %d is missing, want the live binding", index)
		}
	}
	if got := guard.Stats().Rejected; got != 0 {
		t.Fatalf("Stats().Rejected = %d, want unreadable payloads to stay out of the business counters", got)
	}
	released, err := guard.Unbind("203.0.113.9")
	if err != nil {
		t.Fatalf("Unbind after rejected payloads: %v", err)
	}
	if released.Revision != 4 || released.Generation != 3 {
		t.Fatalf("Unbind after rejected payloads = %+v, want revision 4 and generation 3", released)
	}
}

func TestParallelBindingsDistinctAddresses(t *testing.T) {
	cfg := testBindingConfig()
	cfg.MaxBindings = 16
	guard := newBindingGuard(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(bindingIndex int) {
			defer wg.Done()
			ip := fmt.Sprintf("198.51.100.%d", bindingIndex+1)
			mac := fmt.Sprintf("mac-%d", bindingIndex)
			port := fmt.Sprintf("port-%d", bindingIndex)
			if _, err := guard.ClaimOnPort(ip, mac, port); err != nil {
				failures <- fmt.Errorf("ClaimOnPort(%s): %w", ip, err)
				return
			}
			if _, err := guard.Commit(ip, mac); err != nil {
				failures <- fmt.Errorf("Commit(%s): %w", ip, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel binding: %v", err)
	}
	if got := guard.BindingCount(); got != 6 {
		t.Fatalf("BindingCount() = %d, want 6", got)
	}
	if got := guard.PortCount(); got != 6 {
		t.Fatalf("PortCount() = %d, want 6", got)
	}
	if got := guard.ClaimCount(); got != 0 {
		t.Fatalf("ClaimCount() = %d, want no claim left", got)
	}
	if got := guard.Revision(); got != 12 {
		t.Fatalf("Revision() = %d, want 12", got)
	}
	if got := guard.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7", got)
	}
	audit, err := guard.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if audit.Bindings != 6 || audit.Ports != 6 || audit.Indexed != 6 || audit.Pending != 0 || audit.Mismatched != 0 {
		t.Fatalf("Reconcile = %+v, want six indexed bindings and no mismatch", audit)
	}
	if audit.Bytes <= 0 || audit.Bytes != guard.ResidentBytes() {
		t.Fatalf("Reconcile bytes = %d, want a positive size equal to ResidentBytes() %d", audit.Bytes, guard.ResidentBytes())
	}
	if audit.Revision != 12 || audit.Generation != 7 {
		t.Fatalf("Reconcile = %+v, want the live counters", audit)
	}
}
