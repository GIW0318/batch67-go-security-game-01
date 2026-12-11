package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-tenant-principal-namespace"
)

func testTenantConfig() impl.TenantConfig {
	return impl.TenantConfig{
		MaxTenants:     4,
		MaxPrincipals:  8,
		MaxComparisons: 4,
	}
}

func registerTestTenant(t *testing.T, d *impl.TenantPrincipalDirectory, id string) impl.Tenant {
	t.Helper()
	tenant, err := d.RegisterTenant(id)
	if err != nil {
		t.Fatalf("RegisterTenant(%q) failed: %v", id, err)
	}
	return tenant
}

func registerTestPrincipal(t *testing.T, d *impl.TenantPrincipalDirectory, tenantID, name string) impl.TenantPrincipal {
	t.Helper()
	principal, err := d.RegisterPrincipal(tenantID, name)
	if err != nil {
		t.Fatalf("RegisterPrincipal(%q, %q) failed: %v", tenantID, name, err)
	}
	return principal
}

func TestRegisterTenantRecordsActive(t *testing.T) {
	d := impl.NewTenantPrincipalDirectory(testTenantConfig())
	tenant := registerTestTenant(t, d, "tenant-a")
	if tenant.ID != "tenant-a" || tenant.State != impl.TenantActive {
		t.Fatalf("tenant = %+v, want an active tenant", tenant)
	}
	stored, ok := d.TenantView("tenant-a")
	if !ok || stored.State != impl.TenantActive {
		t.Fatalf("TenantView = %+v/%v, want the active tenant", stored, ok)
	}
	if stats := d.Stats(); stats.Tenants != 1 || stats.ActiveTenants != 1 {
		t.Fatalf("stats = %+v, want one active tenant", stats)
	}
}

func TestConfigureReplacesLimits(t *testing.T) {
	d := impl.NewTenantPrincipalDirectory(testTenantConfig())
	cfg := impl.TenantConfig{
		MaxTenants:     8,
		MaxPrincipals:  16,
		MaxComparisons: 8,
	}
	if err := d.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := d.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		registerTestTenant(t, d, fmt.Sprintf("tenant-%02d", i))
	}
	if stats := d.Stats(); stats.Tenants != 6 || stats.ActiveTenants != 6 {
		t.Fatalf("stats = %+v, want six active tenants under the new limits", stats)
	}
}

func TestRegisterPrincipalRecordsNamespace(t *testing.T) {
	d := impl.NewTenantPrincipalDirectory(testTenantConfig())
	registerTestTenant(t, d, "tenant-a")
	principal := registerTestPrincipal(t, d, "tenant-a", "alice")
	if principal.ID == "" || principal.Tenant != "tenant-a" || principal.Name != "alice" || principal.State != impl.PrincipalActive {
		t.Fatalf("principal = %+v, want an active alice in tenant-a", principal)
	}
	stored, ok := d.PrincipalView("tenant-a", "alice")
	if !ok || stored.Tenant != "tenant-a" || stored.State != impl.PrincipalActive {
		t.Fatalf("PrincipalView = %+v/%v, want the active principal", stored, ok)
	}
	if count, err := d.PrincipalCount("tenant-a"); err != nil || count != 1 {
		t.Fatalf("PrincipalCount = %d/%v, want 1", count, err)
	}
	if stats := d.Stats(); stats.Principals != 1 || stats.ActivePrincipals != 1 {
		t.Fatalf("stats = %+v, want one active principal", stats)
	}
}

func TestResolvePrincipalReturns(t *testing.T) {
	d := impl.NewTenantPrincipalDirectory(testTenantConfig())
	registerTestTenant(t, d, "tenant-a")
	registerTestPrincipal(t, d, "tenant-a", "alice")
	principal, err := d.ResolvePrincipal("tenant-a", "alice")
	if err != nil {
		t.Fatalf("ResolvePrincipal failed: %v", err)
	}
	if principal.Tenant != "tenant-a" || principal.Name != "alice" {
		t.Fatalf("resolved principal = %+v, want tenant-a/alice", principal)
	}
	if !d.HasPrincipal("tenant-a", "alice") {
		t.Fatalf("HasPrincipal(tenant-a, alice) = false, want true")
	}
}

func TestSameNameDifferentTenantsAreDistinct(t *testing.T) {
	d := impl.NewTenantPrincipalDirectory(testTenantConfig())
	registerTestTenant(t, d, "tenant-a")
	registerTestTenant(t, d, "tenant-b")
	first := registerTestPrincipal(t, d, "tenant-a", "alice")
	second := registerTestPrincipal(t, d, "tenant-b", "alice")
	if first.ID == second.ID {
		t.Fatalf("principal IDs = %q and %q, want distinct namespace-qualified IDs", first.ID, second.ID)
	}
	resolvedFirst, err := d.ResolvePrincipal("tenant-a", "alice")
	if err != nil || resolvedFirst.ID != first.ID {
		t.Fatalf("ResolvePrincipal(tenant-a) = %+v/%v, want the first principal", resolvedFirst, err)
	}
	resolvedSecond, err := d.ResolvePrincipal("tenant-b", "alice")
	if err != nil || resolvedSecond.ID != second.ID {
		t.Fatalf("ResolvePrincipal(tenant-b) = %+v/%v, want the second principal", resolvedSecond, err)
	}
}

func TestSuspendTenantBlocksResolution(t *testing.T) {
	d := impl.NewTenantPrincipalDirectory(testTenantConfig())
	registerTestTenant(t, d, "tenant-a")
	registerTestPrincipal(t, d, "tenant-a", "alice")
	if err := d.SuspendTenant("tenant-a"); err != nil {
		t.Fatalf("SuspendTenant failed: %v", err)
	}
	if _, err := d.ResolvePrincipal("tenant-a", "alice"); !errors.Is(err, impl.ErrTenantSuspended) {
		t.Fatalf("resolve in suspended tenant error = %v, want ErrTenantSuspended", err)
	}
	if principal, ok := d.PrincipalView("tenant-a", "alice"); !ok || principal.State != impl.PrincipalActive {
		t.Fatalf("PrincipalView = %+v/%v, want the principal record to survive", principal, ok)
	}
}

func TestPurgeTenantRemovesPrincipals(t *testing.T) {
	d := impl.NewTenantPrincipalDirectory(testTenantConfig())
	registerTestTenant(t, d, "tenant-a")
	registerTestPrincipal(t, d, "tenant-a", "alice")
	registerTestPrincipal(t, d, "tenant-a", "bob")
	removed, err := d.PurgeTenant("tenant-a")
	if err != nil {
		t.Fatalf("PurgeTenant failed: %v", err)
	}
	if removed != 2 {
		t.Fatalf("removed principals = %d, want 2", removed)
	}
	if _, ok := d.TenantView("tenant-a"); ok {
		t.Fatalf("TenantView(tenant-a) = true, want the tenant removed")
	}
	if count := d.TotalPrincipalCount(); count != 0 {
		t.Fatalf("active principals = %d, want 0", count)
	}
}

func TestRegisterPrincipalRejectsDuplicate(t *testing.T) {
	d := impl.NewTenantPrincipalDirectory(testTenantConfig())
	registerTestTenant(t, d, "tenant-a")
	registerTestPrincipal(t, d, "tenant-a", "alice")
	if _, err := d.RegisterPrincipal("tenant-a", "alice"); !errors.Is(err, impl.ErrPrincipalExists) {
		t.Fatalf("duplicate principal error = %v, want ErrPrincipalExists", err)
	}
	if count, _ := d.PrincipalCount("tenant-a"); count != 1 {
		t.Fatalf("PrincipalCount = %d, want 1", count)
	}
}

func TestResolvePrincipalRejectsSuspendedPrincipal(t *testing.T) {
	d := impl.NewTenantPrincipalDirectory(testTenantConfig())
	registerTestTenant(t, d, "tenant-a")
	registerTestPrincipal(t, d, "tenant-a", "alice")
	if err := d.SuspendPrincipal("tenant-a", "alice"); err != nil {
		t.Fatalf("SuspendPrincipal failed: %v", err)
	}
	if _, err := d.ResolvePrincipal("tenant-a", "alice"); !errors.Is(err, impl.ErrPrincipalSuspended) {
		t.Fatalf("resolve of suspended principal error = %v, want ErrPrincipalSuspended", err)
	}
	if stats := d.Stats(); stats.ActivePrincipals != 0 {
		t.Fatalf("stats = %+v, want no active principal", stats)
	}
}

func TestRegisterPrincipalRejectsSuspendedTenant(t *testing.T) {
	d := impl.NewTenantPrincipalDirectory(testTenantConfig())
	registerTestTenant(t, d, "tenant-a")
	if err := d.SuspendTenant("tenant-a"); err != nil {
		t.Fatalf("SuspendTenant failed: %v", err)
	}
	if _, err := d.RegisterPrincipal("tenant-a", "alice"); !errors.Is(err, impl.ErrTenantSuspended) {
		t.Fatalf("register in suspended tenant error = %v, want ErrTenantSuspended", err)
	}
	if count := d.TotalPrincipalCount(); count != 0 {
		t.Fatalf("active principals = %d, want 0", count)
	}
}

func TestRegisterPrincipalRejectsUnknownTenant(t *testing.T) {
	d := impl.NewTenantPrincipalDirectory(testTenantConfig())
	if _, err := d.RegisterPrincipal("ghost", "alice"); !errors.Is(err, impl.ErrTenantNotFound) {
		t.Fatalf("unknown tenant error = %v, want ErrTenantNotFound", err)
	}
	if stats := d.Stats(); stats.Principals != 0 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want no principal and one rejection", stats)
	}
}

func TestRegisterPrincipalEnforcesCap(t *testing.T) {
	cfg := testTenantConfig()
	cfg.MaxPrincipals = 2
	d := impl.NewTenantPrincipalDirectory(cfg)
	registerTestTenant(t, d, "tenant-a")
	registerTestTenant(t, d, "tenant-b")
	registerTestPrincipal(t, d, "tenant-a", "alice")
	registerTestPrincipal(t, d, "tenant-b", "bob")
	if _, err := d.RegisterPrincipal("tenant-a", "carol"); !errors.Is(err, impl.ErrPrincipalCap) {
		t.Fatalf("principal over capacity error = %v, want ErrPrincipalCap", err)
	}
	if count := d.TotalPrincipalCount(); count != 2 {
		t.Fatalf("active principals = %d, want 2", count)
	}
}

func TestResolvePrincipalHonorsComparisonBudget(t *testing.T) {
	cfg := testTenantConfig()
	cfg.MaxPrincipals = 32
	cfg.MaxComparisons = 4
	d := impl.NewTenantPrincipalDirectory(cfg)
	registerTestTenant(t, d, "tenant-a")
	for i := 0; i < 32; i++ {
		registerTestPrincipal(t, d, "tenant-a", fmt.Sprintf("user-%02d", i))
	}
	if _, err := d.ResolvePrincipal("tenant-a", "user-31"); err != nil {
		t.Fatalf("ResolvePrincipal failed: %v", err)
	}
	stats := d.Stats()
	if stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestSnapshotRestoresPrincipals(t *testing.T) {
	d := impl.NewTenantPrincipalDirectory(testTenantConfig())
	registerTestTenant(t, d, "tenant-a")
	registerTestTenant(t, d, "tenant-b")
	registerTestPrincipal(t, d, "tenant-a", "alice")
	registerTestPrincipal(t, d, "tenant-b", "alice")
	data, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewTenantPrincipalDirectory(testTenantConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	first, err := restored.ResolvePrincipal("tenant-a", "alice")
	if err != nil || first.Tenant != "tenant-a" {
		t.Fatalf("ResolvePrincipal(tenant-a) = %+v/%v, want tenant-a", first, err)
	}
	second, err := restored.ResolvePrincipal("tenant-b", "alice")
	if err != nil || second.Tenant != "tenant-b" {
		t.Fatalf("ResolvePrincipal(tenant-b) = %+v/%v, want tenant-b", second, err)
	}
	if stats := restored.Stats(); stats.Tenants != 2 || stats.Principals != 2 {
		t.Fatalf("stats = %+v, want two tenants and two principals", stats)
	}
}

func TestConcurrentResolvesOnDistinctPrincipals(t *testing.T) {
	cfg := testTenantConfig()
	cfg.MaxPrincipals = 16
	d := impl.NewTenantPrincipalDirectory(cfg)
	registerTestTenant(t, d, "tenant-a")
	const workers = 8
	for i := 0; i < workers; i++ {
		registerTestPrincipal(t, d, "tenant-a", fmt.Sprintf("user-%02d", i))
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = d.ResolvePrincipal("tenant-a", fmt.Sprintf("user-%02d", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("resolve %d failed: %v", i, err)
		}
	}
	if stats := d.Stats(); stats.ActivePrincipals != workers {
		t.Fatalf("stats = %+v, want %d active principals", stats, workers)
	}
}
