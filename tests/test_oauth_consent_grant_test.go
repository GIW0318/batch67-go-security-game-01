package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-oauth-consent-grant"
)

func testConsentConfig() impl.ConsentConfig {
	return impl.ConsentConfig{
		MaxClients:     4,
		MaxGrants:      8,
		MaxComparisons: 4,
	}
}

func registerTestConsentClient(t *testing.T, r *impl.ConsentGrantRegistry, id string) impl.ConsentClient {
	t.Helper()
	client, err := r.RegisterClient(id)
	if err != nil {
		t.Fatalf("RegisterClient(%q) failed: %v", id, err)
	}
	return client
}

func grantTestConsent(t *testing.T, r *impl.ConsentGrantRegistry, account, clientID, scope string) impl.ConsentGrant {
	t.Helper()
	grant, err := r.Grant(account, clientID, scope)
	if err != nil {
		t.Fatalf("Grant(%q, %q, %q) failed: %v", account, clientID, scope, err)
	}
	return grant
}

func TestRegisterClientRecordsActive(t *testing.T) {
	r := impl.NewConsentGrantRegistry(testConsentConfig())
	client := registerTestConsentClient(t, r, "app")
	if client.ID != "app" || client.State != impl.ClientActive {
		t.Fatalf("client = %+v, want an active client", client)
	}
	stored, ok := r.ClientView("app")
	if !ok || stored.State != impl.ClientActive {
		t.Fatalf("ClientView = %+v/%v, want the active client", stored, ok)
	}
	if stats := r.Stats(); stats.Clients != 1 || stats.ActiveClients != 1 {
		t.Fatalf("stats = %+v, want one active client", stats)
	}
}

func TestConfigureReplacesLimits(t *testing.T) {
	r := impl.NewConsentGrantRegistry(testConsentConfig())
	cfg := impl.ConsentConfig{
		MaxClients:     8,
		MaxGrants:      16,
		MaxComparisons: 8,
	}
	if err := r.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := r.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 5; i++ {
		registerTestConsentClient(t, r, fmt.Sprintf("app-%02d", i))
	}
	if stats := r.Stats(); stats.Clients != 5 {
		t.Fatalf("stats = %+v, want five clients under the new limits", stats)
	}
}

func TestGrantRecordsActive(t *testing.T) {
	r := impl.NewConsentGrantRegistry(testConsentConfig())
	registerTestConsentClient(t, r, "app")
	grant := grantTestConsent(t, r, "alice", "app", "read")
	if grant.ID == "" || grant.Account != "alice" || grant.Client != "app" || grant.Scope != "read" || grant.State != impl.GrantActive {
		t.Fatalf("grant = %+v, want an active read grant for alice", grant)
	}
	stored, ok := r.GrantView("alice", "app", "read")
	if !ok || stored.State != impl.GrantActive {
		t.Fatalf("GrantView = %+v/%v, want the active grant", stored, ok)
	}
	if count, err := r.GrantCount("alice"); err != nil || count != 1 {
		t.Fatalf("GrantCount = %d/%v, want 1", count, err)
	}
	if stats := r.Stats(); stats.Grants != 1 || stats.ActiveGrants != 1 {
		t.Fatalf("stats = %+v, want one active grant", stats)
	}
}

func TestAuthorizeAllowsGrantedScope(t *testing.T) {
	r := impl.NewConsentGrantRegistry(testConsentConfig())
	registerTestConsentClient(t, r, "app")
	grantTestConsent(t, r, "alice", "app", "read")
	decision, err := r.Authorize("alice", "app", "read")
	if err != nil {
		t.Fatalf("Authorize failed: %v", err)
	}
	if !decision.Allowed || decision.Account != "alice" || decision.Client != "app" || decision.Scope != "read" {
		t.Fatalf("decision = %+v, want an allowed read decision", decision)
	}
	if !r.HasGrant("alice", "app", "read") {
		t.Fatalf("HasGrant(alice, app, read) = false, want true")
	}
}

func TestAccountGrantsListsScopes(t *testing.T) {
	r := impl.NewConsentGrantRegistry(testConsentConfig())
	registerTestConsentClient(t, r, "app")
	grantTestConsent(t, r, "alice", "app", "read")
	grantTestConsent(t, r, "alice", "app", "write")
	grants, err := r.AccountGrants("alice")
	if err != nil {
		t.Fatalf("AccountGrants failed: %v", err)
	}
	if len(grants) != 2 {
		t.Fatalf("grants = %v, want two", grants)
	}
	scopes := map[string]bool{}
	for _, grant := range grants {
		scopes[grant.Scope] = true
	}
	if !scopes["read"] || !scopes["write"] {
		t.Fatalf("scopes = %v, want read and write", scopes)
	}
	if clientGrants, err := r.ClientGrants("app"); err != nil || len(clientGrants) != 2 {
		t.Fatalf("ClientGrants = %v/%v, want two", clientGrants, err)
	}
}

func TestRevokeStopsAuthorization(t *testing.T) {
	r := impl.NewConsentGrantRegistry(testConsentConfig())
	registerTestConsentClient(t, r, "app")
	grantTestConsent(t, r, "alice", "app", "read")
	if err := r.Revoke("alice", "app", "read"); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	if _, err := r.Authorize("alice", "app", "read"); !errors.Is(err, impl.ErrScopeNotGranted) {
		t.Fatalf("authorization after revoke error = %v, want ErrScopeNotGranted", err)
	}
	if view, ok := r.GrantView("alice", "app", "read"); !ok || view.State != impl.GrantRevoked {
		t.Fatalf("GrantView = %+v/%v, want the revoked state", view, ok)
	}
	if stats := r.Stats(); stats.Revoked != 1 || stats.ActiveGrants != 0 {
		t.Fatalf("stats = %+v, want one revoked and no active grant", stats)
	}
}

func TestPurgeAccountRemovesGrants(t *testing.T) {
	r := impl.NewConsentGrantRegistry(testConsentConfig())
	registerTestConsentClient(t, r, "app")
	grantTestConsent(t, r, "alice", "app", "read")
	grantTestConsent(t, r, "alice", "app", "write")
	removed, err := r.PurgeAccount("alice")
	if err != nil {
		t.Fatalf("PurgeAccount failed: %v", err)
	}
	if removed != 2 {
		t.Fatalf("removed grants = %d, want 2", removed)
	}
	if count := r.TotalGrantCount(); count != 0 {
		t.Fatalf("active grants = %d, want 0", count)
	}
	if r.HasGrant("alice", "app", "read") {
		t.Fatalf("HasGrant(alice, app, read) = true, want false after purge")
	}
}

func TestGrantRejectsDuplicate(t *testing.T) {
	r := impl.NewConsentGrantRegistry(testConsentConfig())
	registerTestConsentClient(t, r, "app")
	grantTestConsent(t, r, "alice", "app", "read")
	if _, err := r.Grant("alice", "app", "read"); !errors.Is(err, impl.ErrGrantExists) {
		t.Fatalf("duplicate grant error = %v, want ErrGrantExists", err)
	}
	if count := r.TotalGrantCount(); count != 1 {
		t.Fatalf("active grants = %d, want 1", count)
	}
}

func TestAuthorizeRejectsUngrantedScope(t *testing.T) {
	r := impl.NewConsentGrantRegistry(testConsentConfig())
	registerTestConsentClient(t, r, "app")
	grantTestConsent(t, r, "alice", "app", "read")
	if _, err := r.Authorize("alice", "app", "write"); !errors.Is(err, impl.ErrScopeNotGranted) {
		t.Fatalf("ungranted scope error = %v, want ErrScopeNotGranted", err)
	}
	if stats := r.Stats(); stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want one rejection", stats)
	}
}

func TestAuthorizeRejectsRevokedGrant(t *testing.T) {
	r := impl.NewConsentGrantRegistry(testConsentConfig())
	registerTestConsentClient(t, r, "app")
	grantTestConsent(t, r, "alice", "app", "read")
	if err := r.Revoke("alice", "app", "read"); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	if _, err := r.Authorize("alice", "app", "read"); !errors.Is(err, impl.ErrScopeNotGranted) {
		t.Fatalf("revoked grant error = %v, want ErrScopeNotGranted", err)
	}
}

func TestGrantRejectsSuspendedClient(t *testing.T) {
	r := impl.NewConsentGrantRegistry(testConsentConfig())
	registerTestConsentClient(t, r, "app")
	if err := r.SuspendClient("app"); err != nil {
		t.Fatalf("SuspendClient failed: %v", err)
	}
	if _, err := r.Grant("alice", "app", "read"); !errors.Is(err, impl.ErrClientSuspended) {
		t.Fatalf("grant for suspended client error = %v, want ErrClientSuspended", err)
	}
	if count := r.TotalGrantCount(); count != 0 {
		t.Fatalf("active grants = %d, want 0", count)
	}
}

func TestGrantEnforcesCap(t *testing.T) {
	cfg := testConsentConfig()
	cfg.MaxGrants = 2
	r := impl.NewConsentGrantRegistry(cfg)
	registerTestConsentClient(t, r, "app")
	grantTestConsent(t, r, "alice", "app", "read")
	grantTestConsent(t, r, "bob", "app", "read")
	if _, err := r.Grant("carol", "app", "read"); !errors.Is(err, impl.ErrGrantCap) {
		t.Fatalf("grant over capacity error = %v, want ErrGrantCap", err)
	}
	if count := r.TotalGrantCount(); count != 2 {
		t.Fatalf("active grants = %d, want 2", count)
	}
}

func TestAuthorizeHonorsComparisonBudget(t *testing.T) {
	cfg := testConsentConfig()
	cfg.MaxGrants = 32
	cfg.MaxComparisons = 4
	r := impl.NewConsentGrantRegistry(cfg)
	registerTestConsentClient(t, r, "app")
	for i := 0; i < 32; i++ {
		grantTestConsent(t, r, fmt.Sprintf("user-%02d", i), "app", "read")
	}
	if _, err := r.Authorize("user-31", "app", "read"); err != nil {
		t.Fatalf("Authorize failed: %v", err)
	}
	stats := r.Stats()
	if stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestSnapshotRestoresGrants(t *testing.T) {
	r := impl.NewConsentGrantRegistry(testConsentConfig())
	registerTestConsentClient(t, r, "app")
	grantTestConsent(t, r, "alice", "app", "read")
	grantTestConsent(t, r, "alice", "app", "write")
	if err := r.Revoke("alice", "app", "write"); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewConsentGrantRegistry(testConsentConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if _, err := restored.Authorize("alice", "app", "read"); err != nil {
		t.Fatalf("read authorization after restore failed: %v", err)
	}
	if _, err := restored.Authorize("alice", "app", "write"); !errors.Is(err, impl.ErrScopeNotGranted) {
		t.Fatalf("write authorization after restore error = %v, want ErrScopeNotGranted", err)
	}
	if stats := restored.Stats(); stats.Grants != 2 || stats.ActiveGrants != 1 {
		t.Fatalf("stats = %+v, want two grants with one active", stats)
	}
}

func TestConcurrentAuthorizesOnDistinctScopes(t *testing.T) {
	cfg := testConsentConfig()
	cfg.MaxGrants = 16
	r := impl.NewConsentGrantRegistry(cfg)
	registerTestConsentClient(t, r, "app")
	const workers = 8
	scopes := make([]string, workers)
	for i := 0; i < workers; i++ {
		scopes[i] = fmt.Sprintf("scope-%02d", i)
		grantTestConsent(t, r, "alice", "app", scopes[i])
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = r.Authorize("alice", "app", scopes[i])
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("authorization %d failed: %v", i, err)
		}
	}
	if stats := r.Stats(); stats.ActiveGrants != workers {
		t.Fatalf("stats = %+v, want %d active grants", stats, workers)
	}
}
