package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-domain-claim-sso"
)

func testDomainConfig() impl.DomainConfig {
	return impl.DomainConfig{
		MaxDomainsPerTenant: 4,
		MaxConnections:      4,
		ClaimRounds:         4,
		MaxComparisons:      4,
	}
}

func beginTestClaim(t *testing.T, r *impl.DomainClaimRegistry, tenant, domain string) (impl.DomainClaim, string) {
	t.Helper()
	claim, token, err := r.BeginClaim(tenant, domain)
	if err != nil {
		t.Fatalf("BeginClaim(%q, %q) failed: %v", tenant, domain, err)
	}
	return claim, token
}

func verifyTestClaim(t *testing.T, r *impl.DomainClaimRegistry, tenant, domain, token string, round uint64) impl.DomainClaim {
	t.Helper()
	claim, err := r.VerifyClaim(tenant, domain, token, round)
	if err != nil {
		t.Fatalf("VerifyClaim(%q, %q) failed: %v", tenant, domain, err)
	}
	return claim
}

func TestBeginClaimIsPending(t *testing.T) {
	r := impl.NewDomainClaimRegistry(testDomainConfig())
	claim, token := beginTestClaim(t, r, "tenant-a", "a.example")
	if claim.Domain != "a.example" || claim.Tenant != "tenant-a" || claim.State != impl.ClaimPending || token == "" {
		t.Fatalf("claim = %+v token = %q, want a pending claim with a token", claim, token)
	}
	view, ok := r.ClaimView("a.example")
	if !ok || view.Tenant != "tenant-a" || view.State != impl.ClaimPending {
		t.Fatalf("ClaimView = %+v/%v, want the pending claim", view, ok)
	}
	claims, err := r.TenantClaims("tenant-a")
	if err != nil {
		t.Fatalf("TenantClaims failed: %v", err)
	}
	if len(claims) != 1 || claims[0].Domain != "a.example" {
		t.Fatalf("tenant claims = %+v, want one claim", claims)
	}
	if stats := r.Stats(); stats.Claims != 1 || stats.Pending != 1 {
		t.Fatalf("stats = %+v, want one pending claim", stats)
	}
}

func TestConfigureReplacesDomainLimits(t *testing.T) {
	r := impl.NewDomainClaimRegistry(testDomainConfig())
	cfg := impl.DomainConfig{
		MaxDomainsPerTenant: 6,
		MaxConnections:      8,
		ClaimRounds:         6,
		MaxComparisons:      5,
	}
	if err := r.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := r.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		beginTestClaim(t, r, "tenant-a", fmt.Sprintf("domain-%02d.example", i))
	}
	if stats := r.Stats(); stats.Claims != 6 || stats.Pending != 6 {
		t.Fatalf("stats = %+v, want six pending claims under the new limits", stats)
	}
}

func TestVerifyClaimMarksDomain(t *testing.T) {
	r := impl.NewDomainClaimRegistry(testDomainConfig())
	_, token := beginTestClaim(t, r, "tenant-a", "a.example")
	claim := verifyTestClaim(t, r, "tenant-a", "a.example", token, 10)
	if claim.State != impl.ClaimVerified || claim.VerifiedRound != 10 {
		t.Fatalf("claim = %+v, want a verified claim at round ten", claim)
	}
	view, ok := r.ClaimView("a.example")
	if !ok || view.State != impl.ClaimVerified || view.VerifiedRound != 10 {
		t.Fatalf("ClaimView = %+v/%v, want the verified claim", view, ok)
	}
	if count := r.VerifiedCount(); count != 1 {
		t.Fatalf("verified count = %d, want 1", count)
	}
	if stats := r.Stats(); stats.Verified != 1 || stats.Pending != 0 {
		t.Fatalf("stats = %+v, want one verified claim", stats)
	}
}

func TestBindConnectionRequiresVerified(t *testing.T) {
	r := impl.NewDomainClaimRegistry(testDomainConfig())
	_, token := beginTestClaim(t, r, "tenant-a", "a.example")
	verifyTestClaim(t, r, "tenant-a", "a.example", token, 10)
	connection, err := r.BindConnection("conn-1", "tenant-a", "a.example")
	if err != nil {
		t.Fatalf("BindConnection failed: %v", err)
	}
	if connection.ID != "conn-1" || connection.Tenant != "tenant-a" || connection.Domain != "a.example" || connection.State != impl.ConnectionActive {
		t.Fatalf("connection = %+v, want an active connection for tenant-a", connection)
	}
	view, ok := r.ConnectionView("conn-1")
	if !ok || view.Domain != "a.example" {
		t.Fatalf("ConnectionView = %+v/%v, want the bound connection", view, ok)
	}
	resolved, err := r.ResolveDomain("a.example")
	if err != nil {
		t.Fatalf("ResolveDomain failed: %v", err)
	}
	if resolved.ID != "conn-1" {
		t.Fatalf("resolved connection = %+v, want conn-1", resolved)
	}
	if stats := r.Stats(); stats.Connections != 1 {
		t.Fatalf("stats = %+v, want one connection", stats)
	}
}

func TestReverifyExtendsVerification(t *testing.T) {
	r := impl.NewDomainClaimRegistry(testDomainConfig())
	_, token := beginTestClaim(t, r, "tenant-a", "a.example")
	verifyTestClaim(t, r, "tenant-a", "a.example", token, 10)
	claim, err := r.Reverify("tenant-a", "a.example", token, 20)
	if err != nil {
		t.Fatalf("Reverify failed: %v", err)
	}
	if claim.State != impl.ClaimVerified || claim.VerifiedRound != 20 {
		t.Fatalf("claim = %+v, want the verification round advanced to twenty", claim)
	}
	if _, err := r.SweepExpired(22); err != nil {
		t.Fatalf("SweepExpired failed: %v", err)
	}
	view, ok := r.ClaimView("a.example")
	if !ok || view.State != impl.ClaimVerified {
		t.Fatalf("claim after sweep = %+v/%v, want it still verified", view, ok)
	}
}

func TestSweepExpiredExpiresClaim(t *testing.T) {
	r := impl.NewDomainClaimRegistry(testDomainConfig())
	_, token := beginTestClaim(t, r, "tenant-a", "a.example")
	verifyTestClaim(t, r, "tenant-a", "a.example", token, 10)
	expired, err := r.SweepExpired(14)
	if err != nil {
		t.Fatalf("SweepExpired failed: %v", err)
	}
	if expired != 1 {
		t.Fatalf("expired claims = %d, want 1", expired)
	}
	view, ok := r.ClaimView("a.example")
	if !ok || view.State != impl.ClaimExpired {
		t.Fatalf("claim = %+v/%v, want the expired state", view, ok)
	}
	if count := r.VerifiedCount(); count != 0 {
		t.Fatalf("verified count = %d, want 0", count)
	}
	if _, err := r.ResolveDomain("a.example"); !errors.Is(err, impl.ErrClaimExpired) {
		t.Fatalf("resolve of expired domain error = %v, want ErrClaimExpired", err)
	}
}

func TestRevokeClaimStopsResolution(t *testing.T) {
	r := impl.NewDomainClaimRegistry(testDomainConfig())
	_, token := beginTestClaim(t, r, "tenant-a", "a.example")
	verifyTestClaim(t, r, "tenant-a", "a.example", token, 10)
	if _, err := r.BindConnection("conn-1", "tenant-a", "a.example"); err != nil {
		t.Fatalf("BindConnection failed: %v", err)
	}
	if err := r.RevokeClaim("a.example"); err != nil {
		t.Fatalf("RevokeClaim failed: %v", err)
	}
	view, ok := r.ClaimView("a.example")
	if !ok || view.State != impl.ClaimRevoked {
		t.Fatalf("claim = %+v/%v, want the revoked state", view, ok)
	}
	if _, err := r.ResolveDomain("a.example"); !errors.Is(err, impl.ErrClaimNotVerified) {
		t.Fatalf("resolve of revoked domain error = %v, want ErrClaimNotVerified", err)
	}
}

func TestBeginRejectsBadArgument(t *testing.T) {
	r := impl.NewDomainClaimRegistry(testDomainConfig())
	if _, _, err := r.BeginClaim("", "a.example"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty tenant error = %v, want ErrInvalidArgument", err)
	}
	if _, _, err := r.BeginClaim("tenant-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty domain error = %v, want ErrInvalidArgument", err)
	}
	beginTestClaim(t, r, "tenant-a", "a.example")
	if _, _, err := r.BeginClaim("tenant-a", "a.example"); !errors.Is(err, impl.ErrClaimExists) {
		t.Fatalf("duplicate claim error = %v, want ErrClaimExists", err)
	}
	if _, _, err := r.BeginClaim("tenant-b", "a.example"); !errors.Is(err, impl.ErrDomainTaken) {
		t.Fatalf("cross-tenant claim error = %v, want ErrDomainTaken", err)
	}
}

func TestVerifyRejectsWrongToken(t *testing.T) {
	r := impl.NewDomainClaimRegistry(testDomainConfig())
	beginTestClaim(t, r, "tenant-a", "a.example")
	if _, err := r.VerifyClaim("tenant-a", "a.example", "wrong-token", 10); !errors.Is(err, impl.ErrTokenMismatch) {
		t.Fatalf("wrong token error = %v, want ErrTokenMismatch", err)
	}
	view, ok := r.ClaimView("a.example")
	if !ok || view.State != impl.ClaimPending {
		t.Fatalf("claim = %+v/%v, want it still pending", view, ok)
	}
}

func TestResolveRejectsUnverified(t *testing.T) {
	r := impl.NewDomainClaimRegistry(testDomainConfig())
	beginTestClaim(t, r, "tenant-a", "a.example")
	if _, err := r.BindConnection("conn-1", "tenant-a", "a.example"); !errors.Is(err, impl.ErrClaimNotVerified) {
		t.Fatalf("bind unverified domain error = %v, want ErrClaimNotVerified", err)
	}
	if _, err := r.ResolveDomain("a.example"); !errors.Is(err, impl.ErrClaimNotVerified) {
		t.Fatalf("resolve unverified domain error = %v, want ErrClaimNotVerified", err)
	}
}

func TestUnbindRejectsUnknown(t *testing.T) {
	r := impl.NewDomainClaimRegistry(testDomainConfig())
	if err := r.UnbindConnection("ghost"); !errors.Is(err, impl.ErrConnectionNotFound) {
		t.Fatalf("unknown connection error = %v, want ErrConnectionNotFound", err)
	}
	_, token := beginTestClaim(t, r, "tenant-a", "a.example")
	verifyTestClaim(t, r, "tenant-a", "a.example", token, 10)
	if _, err := r.BindConnection("conn-1", "tenant-a", "a.example"); err != nil {
		t.Fatalf("BindConnection failed: %v", err)
	}
	if err := r.UnbindConnection("conn-1"); err != nil {
		t.Fatalf("UnbindConnection failed: %v", err)
	}
	if _, err := r.ResolveDomain("a.example"); !errors.Is(err, impl.ErrConnectionNotFound) {
		t.Fatalf("resolve after unbind error = %v, want ErrConnectionNotFound", err)
	}
}

func TestDomainCapacityIsEnforced(t *testing.T) {
	cfg := testDomainConfig()
	cfg.MaxDomainsPerTenant = 1
	r := impl.NewDomainClaimRegistry(cfg)
	beginTestClaim(t, r, "tenant-a", "a.example")
	if _, _, err := r.BeginClaim("tenant-a", "b.example"); !errors.Is(err, impl.ErrDomainCap) {
		t.Fatalf("domain over capacity error = %v, want ErrDomainCap", err)
	}
	if err := r.RevokeClaim("a.example"); err != nil {
		t.Fatalf("RevokeClaim failed: %v", err)
	}
	beginTestClaim(t, r, "tenant-a", "b.example")
	if stats := r.Stats(); stats.Claims != 2 || stats.Pending != 1 {
		t.Fatalf("stats = %+v, want two claims with one pending", stats)
	}
}

func TestConnectionCapacityAndComparisonBudget(t *testing.T) {
	cfg := testDomainConfig()
	cfg.MaxConnections = 2
	r := impl.NewDomainClaimRegistry(cfg)
	for i, name := range []string{"a.example", "b.example", "c.example"} {
		_, token := beginTestClaim(t, r, "tenant-a", name)
		verifyTestClaim(t, r, "tenant-a", name, token, 10)
		if i < 2 {
			if _, err := r.BindConnection(fmt.Sprintf("conn-%d", i+1), "tenant-a", name); err != nil {
				t.Fatalf("BindConnection(%q) failed: %v", name, err)
			}
		}
	}
	if _, err := r.BindConnection("conn-3", "tenant-a", "c.example"); !errors.Is(err, impl.ErrConnectionCap) {
		t.Fatalf("connection over capacity error = %v, want ErrConnectionCap", err)
	}
	if err := r.UnbindConnection("conn-1"); err != nil {
		t.Fatalf("UnbindConnection failed: %v", err)
	}
	if _, err := r.BindConnection("conn-3", "tenant-a", "c.example"); err != nil {
		t.Fatalf("BindConnection after unbind failed: %v", err)
	}
	if _, err := r.ResolveDomain("c.example"); err != nil {
		t.Fatalf("ResolveDomain failed: %v", err)
	}
	if stats := r.Stats(); stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestSnapshotRestoresClaimsAndConnections(t *testing.T) {
	r := impl.NewDomainClaimRegistry(testDomainConfig())
	_, token := beginTestClaim(t, r, "tenant-a", "a.example")
	verifyTestClaim(t, r, "tenant-a", "a.example", token, 10)
	if _, err := r.BindConnection("conn-1", "tenant-a", "a.example"); err != nil {
		t.Fatalf("BindConnection failed: %v", err)
	}
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewDomainClaimRegistry(testDomainConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	claim, ok := restored.ClaimView("a.example")
	if !ok || claim.State != impl.ClaimVerified || claim.VerifiedRound != 10 {
		t.Fatalf("restored claim = %+v/%v, want verified at round ten", claim, ok)
	}
	resolved, err := restored.ResolveDomain("a.example")
	if err != nil {
		t.Fatalf("ResolveDomain after restore failed: %v", err)
	}
	if resolved.ID != "conn-1" {
		t.Fatalf("resolved connection = %+v, want conn-1", resolved)
	}
	if _, err := restored.SweepExpired(14); err != nil {
		t.Fatalf("SweepExpired failed: %v", err)
	}
	if count := restored.VerifiedCount(); count != 0 {
		t.Fatalf("verified count = %d, want 0 after the sweep", count)
	}
}

func TestConcurrentClaimsOnDistinctDomains(t *testing.T) {
	cfg := testDomainConfig()
	cfg.MaxDomainsPerTenant = 4
	cfg.MaxConnections = 8
	r := impl.NewDomainClaimRegistry(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			tenant := fmt.Sprintf("tenant-%02d", i)
			domain := fmt.Sprintf("domain-%02d.example", i)
			_, token, err := r.BeginClaim(tenant, domain)
			if err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = r.VerifyClaim(tenant, domain, token, 10)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("claim %d failed: %v", i, err)
		}
	}
	if count := r.VerifiedCount(); count != workers {
		t.Fatalf("verified count = %d, want %d", count, workers)
	}
	if stats := r.Stats(); stats.Claims != workers || stats.Verified != workers {
		t.Fatalf("stats = %+v, want %d verified claims", stats, workers)
	}
}
