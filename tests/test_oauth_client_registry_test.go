package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-oauth-client-registry"
)

func testOAuthConfig() impl.OAuthConfig {
	return impl.OAuthConfig{
		MaxClients:       8,
		SecretsPerClient: 3,
		RedirectCap:      4,
	}
}

func newOAuthRegistry(t *testing.T, cfg impl.OAuthConfig) *impl.OAuthClientRegistry {
	t.Helper()
	return impl.NewOAuthClientRegistry(cfg)
}

func registerOAuthClient(t *testing.T, registry *impl.OAuthClientRegistry, req impl.ClientRequest) impl.OAuthClient {
	t.Helper()
	client, err := registry.Register(req)
	if err != nil {
		t.Fatalf("Register(%s): %v", req.ClientID, err)
	}
	return client
}

func addOAuthRedirect(t *testing.T, registry *impl.OAuthClientRegistry, clientID, uri string) {
	t.Helper()
	if err := registry.AddRedirect(clientID, uri); err != nil {
		t.Fatalf("AddRedirect(%s, %s): %v", clientID, uri, err)
	}
}

func rotateOAuthSecret(t *testing.T, registry *impl.OAuthClientRegistry, clientID string) impl.ClientSecret {
	t.Helper()
	secret, err := registry.RotateSecret(clientID)
	if err != nil {
		t.Fatalf("RotateSecret(%s): %v", clientID, err)
	}
	return secret
}

func beginOAuthRotation(t *testing.T, registry *impl.OAuthClientRegistry, clientID string) impl.RotationPlan {
	t.Helper()
	plan, err := registry.BeginRotation(clientID)
	if err != nil {
		t.Fatalf("BeginRotation(%s): %v", clientID, err)
	}
	return plan
}

func commitOAuthRotation(t *testing.T, registry *impl.OAuthClientRegistry, planID string) impl.RotationReceipt {
	t.Helper()
	receipt, err := registry.CommitRotation(planID)
	if err != nil {
		t.Fatalf("CommitRotation(%s): %v", planID, err)
	}
	return receipt
}

func TestNewOAuthRegistryStartsEmpty(t *testing.T) {
	cfg := testOAuthConfig()
	registry := newOAuthRegistry(t, cfg)
	if got := registry.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := registry.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := registry.ClientCount(); got != 0 {
		t.Fatalf("ClientCount() = %d, want 0", got)
	}
	if got := registry.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount() = %d, want 0", got)
	}
	if got := registry.Clients(); len(got) != 0 {
		t.Fatalf("Clients() = %+v, want none", got)
	}
	if _, ok := registry.Client("cli-a"); ok {
		t.Fatal("Client(cli-a) succeeded for an unregistered client")
	}
	if _, ok := registry.Secret("cli-a", "secret-a"); ok {
		t.Fatal("Secret returned a secret of an unregistered client")
	}
	if got := registry.ClientsByRedirect("https://a.example/cb"); len(got) != 0 {
		t.Fatalf("ClientsByRedirect() = %+v, want none", got)
	}
	if got := registry.ClientsByState(impl.ClientActive); len(got) != 0 {
		t.Fatalf("ClientsByState(active) = %+v, want none", got)
	}
	if got := registry.SecretPending("cli-a"); got != 0 {
		t.Fatalf("SecretPending(cli-a) = %d, want 0", got)
	}
	if got := registry.PendingRotations(); got != 0 {
		t.Fatalf("PendingRotations() = %d, want 0", got)
	}
	stats := registry.Stats()
	if stats.Clients != 0 || stats.Secrets != 0 || stats.Registered != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty registry at generation 1", stats)
	}
	registerOAuthClient(t, registry, impl.ClientRequest{
		ClientID:     "cli-a",
		SecretID:     "secret-a",
		RedirectURIs: []string{"https://a.example/cb"},
	})
}

func TestConfigureOAuthBoundsAdvancesGeneration(t *testing.T) {
	cfg := testOAuthConfig()
	registry := newOAuthRegistry(t, cfg)
	wider := cfg
	wider.MaxClients = 12
	if err := registry.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := registry.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := registry.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	stats := registry.Stats()
	if stats.Generation != 2 || stats.Clients != 0 {
		t.Fatalf("Stats() = %+v, want generation 2 and no clients", stats)
	}
}

func TestConfigureRejectsInvalidOAuthBounds(t *testing.T) {
	cfg := testOAuthConfig()
	registry := newOAuthRegistry(t, cfg)
	cases := []struct {
		name string
		cfg  impl.OAuthConfig
	}{
		{"zero clients", impl.OAuthConfig{MaxClients: 0, SecretsPerClient: 2, RedirectCap: 2}},
		{"negative secrets", impl.OAuthConfig{MaxClients: 2, SecretsPerClient: -1, RedirectCap: 2}},
		{"zero redirects", impl.OAuthConfig{MaxClients: 2, SecretsPerClient: 2, RedirectCap: 0}},
		{"negative clients", impl.OAuthConfig{MaxClients: -3, SecretsPerClient: 2, RedirectCap: 2}},
	}
	for _, testCase := range cases {
		if err := registry.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := registry.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := registry.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.RedirectCap = 6
	if err := registry.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := registry.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after the accepted configuration", got)
	}
}

func TestRegisterOAuthClientBuildsIndexes(t *testing.T) {
	registry := newOAuthRegistry(t, testOAuthConfig())
	client := registerOAuthClient(t, registry, impl.ClientRequest{
		ClientID:     "cli-1",
		SecretID:     "secret-1",
		RedirectURIs: []string{"https://a.example/cb", "https://b.example/cb"},
	})
	if client.ClientID != "cli-1" || client.State != impl.ClientActive {
		t.Fatalf("Register = %+v, want an active cli-1", client)
	}
	if client.Secrets != 1 || client.Redirects != 2 || client.Rotation != 0 || client.Revision != 1 {
		t.Fatalf("Register = %+v, want one secret, two redirects and revision 1", client)
	}
	stored, ok := registry.Client("cli-1")
	if !ok || stored.State != impl.ClientActive || stored.Secrets != 1 {
		t.Fatalf("Client(cli-1) = %+v/%v, want the registered client", stored, ok)
	}
	secret, ok := registry.Secret("cli-1", "secret-1")
	if !ok || secret.State != impl.SecretActive || secret.Rotation != 0 {
		t.Fatalf("Secret(cli-1, secret-1) = %+v/%v, want the active secret", secret, ok)
	}
	if got := registry.ClientsByRedirect("https://a.example/cb"); len(got) != 1 || got[0] != "cli-1" {
		t.Fatalf("ClientsByRedirect(a) = %+v, want cli-1", got)
	}
	if got := registry.ClientsByRedirect("https://b.example/cb"); len(got) != 1 || got[0] != "cli-1" {
		t.Fatalf("ClientsByRedirect(b) = %+v, want cli-1", got)
	}
	if got := registry.ClientsByState(impl.ClientActive); len(got) != 1 || got[0] != "cli-1" {
		t.Fatalf("ClientsByState(active) = %+v, want cli-1", got)
	}
	stats := registry.Stats()
	if stats.Clients != 1 || stats.Active != 1 || stats.Secrets != 1 || stats.Redirects != 2 || stats.Registered != 1 {
		t.Fatalf("Stats() = %+v, want one client with one secret and two redirects", stats)
	}
}

func TestAddAndRemoveOAuthRedirects(t *testing.T) {
	cfg := testOAuthConfig()
	cfg.RedirectCap = 4
	registry := newOAuthRegistry(t, cfg)
	registerOAuthClient(t, registry, impl.ClientRequest{
		ClientID:     "cli-1",
		SecretID:     "secret-1",
		RedirectURIs: []string{"https://a.example/cb"},
	})
	addOAuthRedirect(t, registry, "cli-1", "https://b.example/cb")
	addOAuthRedirect(t, registry, "cli-1", "https://c.example/cb")
	stored, ok := registry.Client("cli-1")
	if !ok || stored.Redirects != 3 || stored.Revision != 3 {
		t.Fatalf("Client(cli-1) = %+v/%v, want three redirects at revision 3", stored, ok)
	}
	if got := registry.ClientsByRedirect("https://c.example/cb"); len(got) != 1 || got[0] != "cli-1" {
		t.Fatalf("ClientsByRedirect(c) = %+v, want cli-1", got)
	}
	if err := registry.RemoveRedirect("cli-1", "https://b.example/cb"); err != nil {
		t.Fatalf("RemoveRedirect: %v", err)
	}
	stored, ok = registry.Client("cli-1")
	if !ok || stored.Redirects != 2 || stored.Revision != 4 {
		t.Fatalf("Client(cli-1) after removal = %+v/%v, want two redirects at revision 4", stored, ok)
	}
	if got := registry.ClientsByRedirect("https://b.example/cb"); len(got) != 0 {
		t.Fatalf("ClientsByRedirect(b) after removal = %+v, want none", got)
	}
	if got := registry.ClientsByRedirect("https://a.example/cb"); len(got) != 1 || got[0] != "cli-1" {
		t.Fatalf("ClientsByRedirect(a) after removal = %+v, want cli-1", got)
	}
}

func TestRotateSecretKeepsOAuthRingOrdered(t *testing.T) {
	cfg := testOAuthConfig()
	cfg.SecretsPerClient = 3
	registry := newOAuthRegistry(t, cfg)
	registerOAuthClient(t, registry, impl.ClientRequest{ClientID: "cli-1", SecretID: "secret-0"})
	first := rotateOAuthSecret(t, registry, "cli-1")
	second := rotateOAuthSecret(t, registry, "cli-1")
	if first.Rotation != 1 || second.Rotation != 2 {
		t.Fatalf("rotations = %d and %d, want 1 and 2", first.Rotation, second.Rotation)
	}
	ring := registry.Secrets("cli-1")
	if len(ring) != 3 {
		t.Fatalf("Secrets(cli-1) has %d entries, want the three-entry ring", len(ring))
	}
	if ring[0].SecretID != "secret-0" || ring[0].State != impl.SecretSuperseded {
		t.Fatalf("ring[0] = %+v, want the superseded initial secret", ring[0])
	}
	if ring[1].SecretID != first.SecretID || ring[1].State != impl.SecretSuperseded {
		t.Fatalf("ring[1] = %+v, want the first superseded rotation", ring[1])
	}
	if ring[2].SecretID != second.SecretID || ring[2].State != impl.SecretActive {
		t.Fatalf("ring[2] = %+v, want the active second rotation", ring[2])
	}
	if got := registry.SecretPending("cli-1"); got != 2 {
		t.Fatalf("SecretPending(cli-1) = %d, want 2", got)
	}
	client, ok := registry.Client("cli-1")
	if !ok || client.Secrets != 3 || client.Rotation != 2 || client.Revision != 3 {
		t.Fatalf("Client(cli-1) = %+v/%v, want three secrets at rotation 2 and revision 3", client, ok)
	}
	stats := registry.Stats()
	if stats.Rotations != 2 || stats.Superseded != 2 || stats.Secrets != 3 {
		t.Fatalf("Stats() = %+v, want two rotations and two superseded secrets", stats)
	}
}

func TestTwoPhaseOAuthRotationCommitsOnce(t *testing.T) {
	registry := newOAuthRegistry(t, testOAuthConfig())
	registerOAuthClient(t, registry, impl.ClientRequest{ClientID: "cli-1", SecretID: "secret-0"})
	plan := beginOAuthRotation(t, registry, "cli-1")
	if plan.ClientID != "cli-1" || plan.SecretID == "" || plan.SecretID == "secret-0" {
		t.Fatalf("BeginRotation = %+v, want a fresh candidate secret for cli-1", plan)
	}
	if plan.Rotation != 0 || plan.Revision != 1 {
		t.Fatalf("BeginRotation = %+v, want rotation 0 at revision 1", plan)
	}
	if got := registry.PendingRotations(); got != 1 {
		t.Fatalf("PendingRotations() = %d, want 1", got)
	}
	receipt := commitOAuthRotation(t, registry, plan.PlanID)
	if receipt.ClientID != "cli-1" || receipt.SecretID != plan.SecretID || receipt.Previous != "secret-0" {
		t.Fatalf("CommitRotation = %+v, want the planned secret replacing secret-0", receipt)
	}
	if receipt.Rotation != 1 || receipt.Revision != 2 {
		t.Fatalf("CommitRotation = %+v, want rotation 1 at revision 2", receipt)
	}
	if got := registry.PendingRotations(); got != 0 {
		t.Fatalf("PendingRotations() after commit = %d, want 0", got)
	}
	active, ok := registry.Secret("cli-1", plan.SecretID)
	if !ok || active.State != impl.SecretActive {
		t.Fatalf("Secret(planned) = %+v/%v, want the active secret", active, ok)
	}
	previous, ok := registry.Secret("cli-1", "secret-0")
	if !ok || previous.State != impl.SecretSuperseded {
		t.Fatalf("Secret(secret-0) = %+v/%v, want the superseded previous secret", previous, ok)
	}
	if ok, err := registry.VerifySecret("cli-1", plan.SecretID); err != nil || !ok {
		t.Fatalf("VerifySecret(planned) = %v/%v, want the new active secret accepted", ok, err)
	}
}

func TestRegisterRejectsInvalidAndDuplicate(t *testing.T) {
	registry := newOAuthRegistry(t, testOAuthConfig())
	if _, err := registry.Register(impl.ClientRequest{ClientID: "", SecretID: "secret-x"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Register with an empty client = %v, want ErrInvalidArgument", err)
	}
	if _, err := registry.Register(impl.ClientRequest{ClientID: "cli-x", SecretID: ""}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Register with an empty secret = %v, want ErrInvalidArgument", err)
	}
	if _, err := registry.Register(impl.ClientRequest{ClientID: "cli-x", SecretID: "secret-x", RedirectURIs: []string{""}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Register with an empty redirect = %v, want ErrInvalidArgument", err)
	}
	registerOAuthClient(t, registry, impl.ClientRequest{ClientID: "cli-1", SecretID: "secret-1"})
	if _, err := registry.Register(impl.ClientRequest{ClientID: "cli-1", SecretID: "secret-2"}); !errors.Is(err, impl.ErrClientExists) {
		t.Fatalf("duplicate Register = %v, want ErrClientExists", err)
	}
	if got := registry.ClientCount(); got != 1 {
		t.Fatalf("ClientCount() = %d, want the one accepted client", got)
	}
	if got := registry.Stats().Rejected; got != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", got)
	}
}

func TestAddRedirectRejectsDuplicateAndCap(t *testing.T) {
	cfg := testOAuthConfig()
	cfg.RedirectCap = 2
	registry := newOAuthRegistry(t, cfg)
	registerOAuthClient(t, registry, impl.ClientRequest{
		ClientID:     "cli-1",
		SecretID:     "secret-1",
		RedirectURIs: []string{"https://a.example/cb"},
	})
	addOAuthRedirect(t, registry, "cli-1", "https://b.example/cb")
	if err := registry.AddRedirect("cli-1", "https://b.example/cb"); !errors.Is(err, impl.ErrRedirectExists) {
		t.Fatalf("duplicate AddRedirect = %v, want ErrRedirectExists", err)
	}
	if err := registry.AddRedirect("cli-1", "https://c.example/cb"); !errors.Is(err, impl.ErrRedirectLimit) {
		t.Fatalf("AddRedirect beyond the cap = %v, want ErrRedirectLimit", err)
	}
	if err := registry.AddRedirect("cli-9", "https://d.example/cb"); !errors.Is(err, impl.ErrClientUnknown) {
		t.Fatalf("AddRedirect for an unknown client = %v, want ErrClientUnknown", err)
	}
	client, ok := registry.Client("cli-1")
	if !ok || client.Redirects != 2 {
		t.Fatalf("Client(cli-1) = %+v/%v, want the two accepted redirects", client, ok)
	}
	stats := registry.Stats()
	if stats.Rejected != 3 || stats.Redirects != 2 {
		t.Fatalf("Stats() = %+v, want three rejections and two redirects", stats)
	}
}

func TestVerifySecretRejectsUnknownAndRevoked(t *testing.T) {
	registry := newOAuthRegistry(t, testOAuthConfig())
	registerOAuthClient(t, registry, impl.ClientRequest{ClientID: "cli-1", SecretID: "secret-1"})
	rotated := rotateOAuthSecret(t, registry, "cli-1")
	if ok, err := registry.VerifySecret("cli-1", "secret-1"); err != nil || !ok {
		t.Fatalf("VerifySecret(previous) = %v/%v, want the superseded secret accepted", ok, err)
	}
	if ok, err := registry.VerifySecret("cli-1", rotated.SecretID); err != nil || !ok {
		t.Fatalf("VerifySecret(active) = %v/%v, want the active secret accepted", ok, err)
	}
	if ok, err := registry.VerifySecret("cli-1", "secret-x"); ok || !errors.Is(err, impl.ErrSecretUnknown) {
		t.Fatalf("VerifySecret(unknown) = %v/%v, want ErrSecretUnknown", ok, err)
	}
	if err := registry.RevokeSecret("cli-1", "secret-1"); err != nil {
		t.Fatalf("RevokeSecret: %v", err)
	}
	if ok, err := registry.VerifySecret("cli-1", "secret-1"); ok || !errors.Is(err, impl.ErrSecretRevoked) {
		t.Fatalf("VerifySecret(revoked) = %v/%v, want ErrSecretRevoked", ok, err)
	}
	secret, ok := registry.Secret("cli-1", "secret-1")
	if !ok || secret.State != impl.SecretRevoked {
		t.Fatalf("Secret(secret-1) = %+v/%v, want the revoked state", secret, ok)
	}
}

func TestClientCapacityRejectsExtraRegistrations(t *testing.T) {
	cfg := testOAuthConfig()
	cfg.MaxClients = 4
	registry := newOAuthRegistry(t, cfg)
	for i := 0; i < 4; i++ {
		registerOAuthClient(t, registry, impl.ClientRequest{
			ClientID: fmt.Sprintf("cli-%d", i),
			SecretID: fmt.Sprintf("secret-%d", i),
		})
	}
	if _, err := registry.Register(impl.ClientRequest{ClientID: "cli-4", SecretID: "secret-4"}); !errors.Is(err, impl.ErrClientCapacity) {
		t.Fatalf("Register beyond MaxClients = %v, want ErrClientCapacity", err)
	}
	if got := registry.ClientCount(); got != 4 {
		t.Fatalf("ClientCount() = %d, want 4", got)
	}
	stats := registry.Stats()
	if stats.Clients != 4 || stats.Active != 4 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want four clients and one rejection", stats)
	}
}

func TestCompactDropsRevokedSecretsWithinBudget(t *testing.T) {
	cfg := testOAuthConfig()
	cfg.MaxClients = 8
	cfg.SecretsPerClient = 4
	registry := newOAuthRegistry(t, cfg)
	registerOAuthClient(t, registry, impl.ClientRequest{ClientID: "cli-1", SecretID: "secret-0"})
	rotateOAuthSecret(t, registry, "cli-1")
	rotateOAuthSecret(t, registry, "cli-1")
	rotateOAuthSecret(t, registry, "cli-1")
	if err := registry.RevokeSecret("cli-1", "secret-0"); err != nil {
		t.Fatalf("RevokeSecret(secret-0): %v", err)
	}
	if err := registry.RevokeSecret("cli-1", "secret-1"); err != nil {
		t.Fatalf("RevokeSecret(secret-1): %v", err)
	}
	report, err := registry.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.Examined < 1 || report.Examined > cfg.SecretsPerClient {
		t.Fatalf("Compact examined %d secrets, want between 1 and %d", report.Examined, cfg.SecretsPerClient)
	}
	if report.Dropped != 2 || report.BudgetLeft != cfg.SecretsPerClient-report.Examined {
		t.Fatalf("Compact = %+v, want two dropped secrets and the exact budget left", report)
	}
	if report.Generation != 2 {
		t.Fatalf("Compact generation = %d, want 2", report.Generation)
	}
	if _, ok := registry.Secret("cli-1", "secret-0"); ok {
		t.Fatal("Secret(secret-0) survived the compaction")
	}
	if _, ok := registry.Secret("cli-1", "secret-1"); ok {
		t.Fatal("Secret(secret-1) survived the compaction")
	}
	if _, ok := registry.Secret("cli-1", "secret-2"); !ok {
		t.Fatal("Compact removed a superseded secret that was not revoked")
	}
	if got := registry.SecretPending("cli-1"); got != 1 {
		t.Fatalf("SecretPending(cli-1) = %d, want the remaining superseded secret", got)
	}
	empty, err := registry.Compact()
	if err != nil {
		t.Fatalf("empty Compact: %v", err)
	}
	if empty.Dropped != 0 || empty.Generation != 2 {
		t.Fatalf("empty Compact = %+v, want no change at generation 2", empty)
	}
}

func TestSnapshotRoundTripKeepsOAuthIndexes(t *testing.T) {
	cfg := testOAuthConfig()
	registry := newOAuthRegistry(t, cfg)
	registerOAuthClient(t, registry, impl.ClientRequest{
		ClientID:     "cli-1",
		SecretID:     "secret-a",
		RedirectURIs: []string{"https://a.example/cb"},
	})
	registerOAuthClient(t, registry, impl.ClientRequest{
		ClientID:     "cli-2",
		SecretID:     "secret-b",
		RedirectURIs: []string{"https://b.example/cb"},
	})
	rotateOAuthSecret(t, registry, "cli-1")
	data, err := registry.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewOAuthClientRegistry(impl.OAuthConfig{MaxClients: 2, SecretsPerClient: 2, RedirectCap: 2})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.ClientCount(); got != 2 {
		t.Fatalf("ClientCount() after restore = %d, want 2", got)
	}
	if got := fresh.ClientsByRedirect("https://a.example/cb"); len(got) != 1 || got[0] != "cli-1" {
		t.Fatalf("ClientsByRedirect(a) after restore = %+v, want cli-1", got)
	}
	ring := fresh.Secrets("cli-1")
	if len(ring) != 2 {
		t.Fatalf("Secrets(cli-1) after restore has %d entries, want 2", len(ring))
	}
	if ok, err := fresh.VerifySecret("cli-1", "secret-a"); err != nil || !ok {
		t.Fatalf("VerifySecret(secret-a) after restore = %v/%v, want accepted", ok, err)
	}
	registerOAuthClient(t, fresh, impl.ClientRequest{ClientID: "cli-3", SecretID: "secret-c"})
	if got := fresh.ClientCount(); got != 3 {
		t.Fatalf("ClientCount() after a post-restore registration = %d, want 3", got)
	}
	plan := beginOAuthRotation(t, fresh, "cli-3")
	receipt := commitOAuthRotation(t, fresh, plan.PlanID)
	if receipt.SecretID != plan.SecretID || receipt.Rotation != 1 {
		t.Fatalf("CommitRotation after restore = %+v, want the planned rotation", receipt)
	}
}

func TestRestoreRejectsUnreadableOAuthPayload(t *testing.T) {
	registry := newOAuthRegistry(t, testOAuthConfig())
	registerOAuthClient(t, registry, impl.ClientRequest{
		ClientID:     "cli-1",
		SecretID:     "secret-a",
		RedirectURIs: []string{"https://a.example/cb"},
	})
	good, err := registry.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	payloads := [][]byte{
		nil,
		[]byte("not-an-oauth-registry"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := registry.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d) = %v, want ErrBadSnapshot", i, err)
		}
		if got := registry.ClientCount(); got != 1 {
			t.Fatalf("ClientCount() after payload %d = %d, want 1", i, got)
		}
		if got := registry.Generation(); got != 1 {
			t.Fatalf("Generation() after payload %d = %d, want 1", i, got)
		}
		if ok, err := registry.VerifySecret("cli-1", "secret-a"); err != nil || !ok {
			t.Fatalf("VerifySecret after payload %d = %v/%v, want the live secret", i, ok, err)
		}
	}
	registerOAuthClient(t, registry, impl.ClientRequest{ClientID: "cli-2", SecretID: "secret-b"})
	if got := registry.ClientCount(); got != 2 {
		t.Fatalf("ClientCount() after the rejected payloads = %d, want 2", got)
	}
}

func TestParallelOAuthRegistrationsUseDistinctClients(t *testing.T) {
	cfg := testOAuthConfig()
	cfg.MaxClients = 16
	cfg.SecretsPerClient = 3
	cfg.RedirectCap = 2
	registry := newOAuthRegistry(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			clientID := fmt.Sprintf("cli-%d", index)
			if _, err := registry.Register(impl.ClientRequest{
				ClientID:     clientID,
				SecretID:     fmt.Sprintf("secret-%d", index),
				RedirectURIs: []string{fmt.Sprintf("https://client-%d.example/cb", index)},
			}); err != nil {
				failures <- fmt.Errorf("Register(%s): %w", clientID, err)
				return
			}
			if _, err := registry.RotateSecret(clientID); err != nil {
				failures <- fmt.Errorf("RotateSecret(%s): %w", clientID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel registration: %v", err)
	}
	if got := registry.ClientCount(); got != 6 {
		t.Fatalf("ClientCount() = %d, want 6", got)
	}
	if got := registry.ActiveCount(); got != 6 {
		t.Fatalf("ActiveCount() = %d, want 6", got)
	}
	for i := 0; i < 6; i++ {
		clientID := fmt.Sprintf("cli-%d", i)
		ring := registry.Secrets(clientID)
		if len(ring) != 2 || ring[1].State != impl.SecretActive {
			t.Fatalf("Secrets(%s) = %+v, want two secrets with an active head", clientID, ring)
		}
	}
	stats := registry.Stats()
	if stats.Clients != 6 || stats.Rotations != 6 || stats.Superseded != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six clients with one rotation each", stats)
	}
}
