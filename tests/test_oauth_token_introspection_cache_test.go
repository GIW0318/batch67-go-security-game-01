package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-oauth-token-introspection-cache"
)

func testIntrospectionConfig() impl.IntrospectionConfig {
	return impl.IntrospectionConfig{
		MaxTokens:   64,
		MaxClients:  8,
		MaxScopes:   4,
		TokenTTL:    5,
		SweepBudget: 4,
	}
}

func newIntrospectionCache(t *testing.T) *impl.TokenIntrospectionCache {
	t.Helper()
	return impl.NewTokenIntrospectionCache(testIntrospectionConfig())
}

func registerClient(t *testing.T, cache *impl.TokenIntrospectionCache, clientID string, limit int) impl.Client {
	t.Helper()
	client, err := cache.RegisterClient(clientID, limit)
	if err != nil {
		t.Fatalf("RegisterClient(%s, %d): %v", clientID, limit, err)
	}
	return client
}

func introspectToken(t *testing.T, cache *impl.TokenIntrospectionCache, token, clientID string, scopes int) impl.Introspection {
	t.Helper()
	report, err := cache.Introspect(impl.IntrospectRequest{Token: token, ClientID: clientID, Scopes: scopes})
	if err != nil {
		t.Fatalf("Introspect(%s, %s, %d): %v", token, clientID, scopes, err)
	}
	return report
}

func TestNewIntrospectionCacheReportsEmptyState(t *testing.T) {
	cache := newIntrospectionCache(t)
	if got := cache.Config(); got != testIntrospectionConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, testIntrospectionConfig())
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh cache", got)
	}
	if got := cache.Now(); got != 0 {
		t.Fatalf("Now() = %d, want 0", got)
	}
	if got := cache.ClientCount(); got != 0 {
		t.Fatalf("ClientCount() = %d, want 0", got)
	}
	if got := cache.Clients(3); len(got) != 0 {
		t.Fatalf("Clients(3) = %+v, want no client", got)
	}
	if _, ok := cache.Client("client-1"); ok {
		t.Fatal("Client(client-1) reported a client that was never registered")
	}
	if _, ok := cache.Token("token-1"); ok {
		t.Fatal("Token(token-1) reported a token that was never introspected")
	}
	if got := cache.ClientTokens("client-1", 5); len(got) != 0 {
		t.Fatalf("ClientTokens(client-1, 5) = %+v, want no token", got)
	}
	if got := cache.TokenCount("client-1"); got != 0 {
		t.Fatalf("TokenCount(client-1) = %d, want 0", got)
	}
	if got := cache.ActiveCount("client-1"); got != 0 {
		t.Fatalf("ActiveCount(client-1) = %d, want 0", got)
	}
	if got := cache.LastSweep(); got.Examined != 0 || got.Evicted != 0 {
		t.Fatalf("LastSweep() = %+v, want an empty sweep", got)
	}
	stats := cache.Stats()
	if stats.Clients != 0 || stats.Tokens != 0 || stats.Active != 0 {
		t.Fatalf("Stats() = %+v, want an empty cache", stats)
	}
	if stats.Introspections != 0 || stats.CacheHits != 0 || stats.Fills != 0 {
		t.Fatalf("Stats() = %+v, want zero counters", stats)
	}
	if stats.Revoked != 0 || stats.Expired != 0 || stats.Evicted != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want zero counters", stats)
	}
	if stats.Generation != 1 {
		t.Fatalf("Stats().Generation = %d, want 1", stats.Generation)
	}
	client := registerClient(t, cache, "client-1", 10)
	wantClient := impl.Client{ClientID: "client-1", Limit: 10, Tokens: 0, Active: 0, Sequence: 1, Generation: 1}
	if client != wantClient {
		t.Fatalf("RegisterClient(client-1, 10) = %+v, want %+v", client, wantClient)
	}
	first := introspectToken(t, cache, "token-1", "client-1", 2)
	wantIntrospection := impl.Introspection{Token: "token-1", ClientID: "client-1", Active: true, Scopes: 2, Hits: 0, CacheHit: false, Generation: 1}
	if first != wantIntrospection {
		t.Fatalf("Introspect(token-1, client-1, 2) = %+v, want %+v", first, wantIntrospection)
	}
	record, ok := cache.Token("token-1")
	wantRecord := impl.TokenRecord{Token: "token-1", ClientID: "client-1", Scopes: 2, State: impl.TokenActive, Hits: 0, CachedAt: 0, Expires: 5, Sequence: 2, Generation: 1}
	if !ok || record != wantRecord {
		t.Fatalf("Token(token-1) = %+v/%v, want %+v", record, ok, wantRecord)
	}
	client, ok = cache.Client("client-1")
	if !ok || client.Tokens != 1 || client.Active != 1 {
		t.Fatalf("Client(client-1) = %+v/%v, want one active token", client, ok)
	}
	stats = cache.Stats()
	if stats.Clients != 1 || stats.Tokens != 1 || stats.Active != 1 {
		t.Fatalf("Stats() = %+v, want one active token", stats)
	}
	if stats.Fills != 1 || stats.Introspections != 1 || stats.CacheHits != 0 {
		t.Fatalf("Stats() = %+v, want one cache fill", stats)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cache := newIntrospectionCache(t)
	tight := testIntrospectionConfig()
	tight.MaxTokens = 3
	tight.MaxClients = 2
	tight.MaxScopes = 2
	tight.TokenTTL = 1
	tight.SweepBudget = 2
	if err := cache.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := cache.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	registerClient(t, cache, "client-1", 1)
	registerClient(t, cache, "client-2", 2)
	if _, err := cache.RegisterClient("client-3", 1); !errors.Is(err, impl.ErrClientLimit) {
		t.Fatalf("RegisterClient past the configured clients = %v, want ErrClientLimit", err)
	}
	introspectToken(t, cache, "token-1", "client-1", 2)
	if _, err := cache.Introspect(impl.IntrospectRequest{Token: "token-2", ClientID: "client-1", Scopes: 1}); !errors.Is(err, impl.ErrClientQuota) {
		t.Fatalf("Introspect past the client quota = %v, want ErrClientQuota", err)
	}
	if _, err := cache.Introspect(impl.IntrospectRequest{Token: "token-3", ClientID: "client-2", Scopes: 3}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Introspect past the configured scopes = %v, want ErrInvalidArgument", err)
	}
	client, err := cache.SetClientLimit("client-1", 2)
	if err != nil {
		t.Fatalf("SetClientLimit: %v", err)
	}
	if client.Limit != 2 || client.Tokens != 1 {
		t.Fatalf("SetClientLimit(client-1, 2) = %+v, want the raised quota", client)
	}
	introspectToken(t, cache, "token-2", "client-1", 1)
	if _, err := cache.SetClientLimit("client-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SetClientLimit(client-1, 0) = %v, want ErrInvalidArgument", err)
	}
	stats := cache.Stats()
	if stats.Clients != 2 || stats.Tokens != 2 || stats.Fills != 2 {
		t.Fatalf("Stats() = %+v, want two clients with two cached tokens", stats)
	}
	if stats.Rejected != 4 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want four rejections at generation 2", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cache := newIntrospectionCache(t)
	base := cache.Config()
	invalid := []impl.IntrospectionConfig{
		{MaxTokens: 0, MaxClients: 8, MaxScopes: 4, TokenTTL: 5, SweepBudget: 4},
		{MaxTokens: 64, MaxClients: 0, MaxScopes: 4, TokenTTL: 5, SweepBudget: 4},
		{MaxTokens: 64, MaxClients: 8, MaxScopes: 0, TokenTTL: 5, SweepBudget: 4},
		{MaxTokens: 64, MaxClients: 8, MaxScopes: 4, TokenTTL: 0, SweepBudget: 4},
		{MaxTokens: 64, MaxClients: 8, MaxScopes: 4, TokenTTL: 5, SweepBudget: 0},
	}
	for i, cfg := range invalid {
		if err := cache.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := cache.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
	if got := cache.Stats().Generation; got != 1 {
		t.Fatalf("Stats().Generation after rejected bounds = %d, want 1", got)
	}
}

func TestRegisterClientCreatesClient(t *testing.T) {
	cache := newIntrospectionCache(t)
	first := registerClient(t, cache, "client-1", 3)
	want := impl.Client{ClientID: "client-1", Limit: 3, Tokens: 0, Active: 0, Sequence: 1, Generation: 1}
	if first != want {
		t.Fatalf("RegisterClient(client-1, 3) = %+v, want %+v", first, want)
	}
	second := registerClient(t, cache, "client-2", 5)
	if second.Sequence != 2 || second.Limit != 5 {
		t.Fatalf("RegisterClient(client-2, 5) = %+v, want sequence 2 with quota 5", second)
	}
	stored, ok := cache.Client("client-2")
	if !ok || stored != second {
		t.Fatalf("Client(client-2) = %+v/%v, want the registered client", stored, ok)
	}
	if _, ok := cache.Client("client-9"); ok {
		t.Fatal("Client(client-9) reported a client that was never registered")
	}
	if got := cache.ClientCount(); got != 2 {
		t.Fatalf("ClientCount() = %d, want 2", got)
	}
	limited := cache.Clients(1)
	if len(limited) != 1 || limited[0].ClientID != "client-1" {
		t.Fatalf("Clients(1) = %+v, want only client-1", limited)
	}
	if got := cache.Clients(0); len(got) != 0 {
		t.Fatalf("Clients(0) = %+v, want no client", got)
	}
	if _, err := cache.RegisterClient("client-1", 10); !errors.Is(err, impl.ErrClientExists) {
		t.Fatalf("duplicate RegisterClient = %v, want ErrClientExists", err)
	}
	if _, err := cache.RegisterClient("", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterClient with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.RegisterClient("client-3", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterClient with zero quota = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.RegisterClient("client-3", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterClient with negative quota = %v, want ErrInvalidArgument", err)
	}
	stats := cache.Stats()
	if stats.Clients != 2 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want two clients and four rejections", stats)
	}
}

func TestIntrospectCachesToken(t *testing.T) {
	cache := newIntrospectionCache(t)
	registerClient(t, cache, "client-1", 10)
	first := introspectToken(t, cache, "token-1", "client-1", 2)
	if first.Active != true || first.CacheHit || first.Hits != 0 || first.Scopes != 2 {
		t.Fatalf("first Introspect = %+v, want a cache fill", first)
	}
	second := introspectToken(t, cache, "token-1", "client-1", 2)
	if !second.Active || !second.CacheHit || second.Hits != 1 || second.Scopes != 2 {
		t.Fatalf("second Introspect = %+v, want the first cache hit", second)
	}
	third := introspectToken(t, cache, "token-1", "client-1", 2)
	if !third.CacheHit || third.Hits != 2 {
		t.Fatalf("third Introspect = %+v, want the second cache hit", third)
	}
	record, ok := cache.Token("token-1")
	if !ok || record.Hits != 2 || record.State != impl.TokenActive || record.Expires != 5 {
		t.Fatalf("Token(token-1) = %+v/%v, want the cached record with two hits", record, ok)
	}
	tokens := cache.ClientTokens("client-1", 10)
	if len(tokens) != 1 || tokens[0].Token != "token-1" {
		t.Fatalf("ClientTokens(client-1, 10) = %+v, want only token-1", tokens)
	}
	if got := cache.TokenCount("client-1"); got != 1 {
		t.Fatalf("TokenCount(client-1) = %d, want 1", got)
	}
	if got := cache.ActiveCount("client-1"); got != 1 {
		t.Fatalf("ActiveCount(client-1) = %d, want 1", got)
	}
	stats := cache.Stats()
	if stats.Introspections != 3 || stats.CacheHits != 2 || stats.Fills != 1 {
		t.Fatalf("Stats() = %+v, want three introspections with two hits", stats)
	}
}

func TestIntrospectKeepsClientIndexes(t *testing.T) {
	cache := newIntrospectionCache(t)
	registerClient(t, cache, "client-a", 5)
	registerClient(t, cache, "client-b", 5)
	introspectToken(t, cache, "token-1", "client-a", 1)
	introspectToken(t, cache, "token-2", "client-b", 2)
	introspectToken(t, cache, "token-3", "client-a", 3)
	tokensA := cache.ClientTokens("client-a", 10)
	if len(tokensA) != 2 || tokensA[0].Token != "token-1" || tokensA[1].Token != "token-3" {
		t.Fatalf("ClientTokens(client-a, 10) = %+v, want token-1 then token-3", tokensA)
	}
	tokensB := cache.ClientTokens("client-b", 10)
	if len(tokensB) != 1 || tokensB[0].Token != "token-2" {
		t.Fatalf("ClientTokens(client-b, 10) = %+v, want only token-2", tokensB)
	}
	if _, err := cache.Introspect(impl.IntrospectRequest{Token: "token-1", ClientID: "client-b", Scopes: 1}); !errors.Is(err, impl.ErrClientMismatch) {
		t.Fatalf("Introspect with the wrong client = %v, want ErrClientMismatch", err)
	}
	if got := cache.TokenCount("client-a"); got != 2 {
		t.Fatalf("TokenCount(client-a) = %d, want 2", got)
	}
	if got := cache.TokenCount("client-b"); got != 1 {
		t.Fatalf("TokenCount(client-b) = %d, want 1", got)
	}
	if got := cache.ActiveCount("client-a"); got != 2 {
		t.Fatalf("ActiveCount(client-a) = %d, want 2", got)
	}
	hit := introspectToken(t, cache, "token-1", "client-a", 1)
	if !hit.CacheHit || hit.Hits != 1 {
		t.Fatalf("Introspect(token-1, client-a) = %+v, want a cache hit", hit)
	}
	stats := cache.Stats()
	if stats.Tokens != 3 || stats.Fills != 3 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want three fills and one rejection", stats)
	}
}

func TestRevokeTokenDropsActiveState(t *testing.T) {
	cache := newIntrospectionCache(t)
	registerClient(t, cache, "client-1", 10)
	introspectToken(t, cache, "token-1", "client-1", 1)
	introspectToken(t, cache, "token-2", "client-1", 1)
	if err := cache.Revoke("token-1"); err != nil {
		t.Fatalf("Revoke(token-1): %v", err)
	}
	record, ok := cache.Token("token-1")
	if !ok || record.State != impl.TokenRevoked {
		t.Fatalf("Token(token-1) = %+v/%v, want the revoked record", record, ok)
	}
	if got := cache.TokenCount("client-1"); got != 2 {
		t.Fatalf("TokenCount(client-1) = %d, want the revoked record retained", got)
	}
	if got := cache.ActiveCount("client-1"); got != 1 {
		t.Fatalf("ActiveCount(client-1) = %d, want 1", got)
	}
	if _, err := cache.Introspect(impl.IntrospectRequest{Token: "token-1", ClientID: "client-1", Scopes: 1}); !errors.Is(err, impl.ErrTokenState) {
		t.Fatalf("Introspect after revocation = %v, want ErrTokenState", err)
	}
	if err := cache.Revoke("token-1"); !errors.Is(err, impl.ErrTokenState) {
		t.Fatalf("repeated Revoke(token-1) = %v, want ErrTokenState", err)
	}
	if err := cache.Revoke("token-9"); !errors.Is(err, impl.ErrTokenMissing) {
		t.Fatalf("Revoke of an unknown token = %v, want ErrTokenMissing", err)
	}
	report, err := cache.RevokeClient("client-1")
	if err != nil {
		t.Fatalf("RevokeClient: %v", err)
	}
	if report.ClientID != "client-1" || report.Revoked != 1 {
		t.Fatalf("RevokeClient(client-1) = %+v, want one revoked token", report)
	}
	if got := cache.ActiveCount("client-1"); got != 0 {
		t.Fatalf("ActiveCount(client-1) = %d, want 0", got)
	}
	if _, err := cache.RevokeClient("client-9"); !errors.Is(err, impl.ErrClientMissing) {
		t.Fatalf("RevokeClient of an unknown client = %v, want ErrClientMissing", err)
	}
	if _, err := cache.RevokeClient(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RevokeClient with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	stats := cache.Stats()
	if stats.Revoked != 2 || stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want two revocations and five rejections", stats)
	}
}

func TestSweepEvictsTerminalRecords(t *testing.T) {
	cfg := testIntrospectionConfig()
	cfg.TokenTTL = 2
	cache := impl.NewTokenIntrospectionCache(cfg)
	registerClient(t, cache, "client-1", 10)
	introspectToken(t, cache, "token-1", "client-1", 1)
	introspectToken(t, cache, "token-2", "client-1", 1)
	if err := cache.Revoke("token-2"); err != nil {
		t.Fatalf("Revoke(token-2): %v", err)
	}
	if err := cache.AdvanceTo(2); err != nil {
		t.Fatalf("AdvanceTo(2): %v", err)
	}
	if _, err := cache.Introspect(impl.IntrospectRequest{Token: "token-1", ClientID: "client-1", Scopes: 1}); !errors.Is(err, impl.ErrTokenState) {
		t.Fatalf("Introspect after expiry = %v, want ErrTokenState", err)
	}
	record, ok := cache.Token("token-1")
	if !ok || record.State != impl.TokenExpired {
		t.Fatalf("Token(token-1) = %+v/%v, want the expired record", record, ok)
	}
	if got := cache.ActiveCount("client-1"); got != 0 {
		t.Fatalf("ActiveCount(client-1) = %d, want 0", got)
	}
	report, err := cache.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if report.Examined != 2 || report.Evicted != 2 || report.Expired != 1 || report.Retained != 0 || report.BudgetLeft != 2 {
		t.Fatalf("Sweep() = %+v, want two terminal records removed", report)
	}
	if got := cache.LastSweep(); got != report {
		t.Fatalf("LastSweep() = %+v, want the latest sweep", got)
	}
	if _, ok := cache.Token("token-1"); ok {
		t.Fatal("Token(token-1) still reports a swept record")
	}
	if got := cache.TokenCount("client-1"); got != 0 {
		t.Fatalf("TokenCount(client-1) = %d, want 0 after the sweep", got)
	}
	fresh := introspectToken(t, cache, "token-3", "client-1", 2)
	if fresh.CacheHit || !fresh.Active {
		t.Fatalf("Introspect after the sweep = %+v, want a fresh cache fill", fresh)
	}
	stats := cache.Stats()
	if stats.Tokens != 1 || stats.Active != 1 || stats.Evicted != 2 || stats.Expired != 1 || stats.Revoked != 1 {
		t.Fatalf("Stats() = %+v, want two evictions and one cached token", stats)
	}
}

func TestIntrospectRejectsInvalidRequest(t *testing.T) {
	cache := newIntrospectionCache(t)
	registerClient(t, cache, "client-a", 2)
	registerClient(t, cache, "client-b", 2)
	introspectToken(t, cache, "token-1", "client-a", 1)
	invalid := []impl.IntrospectRequest{
		{Token: "", ClientID: "client-a", Scopes: 1},
		{Token: "token-2", ClientID: "", Scopes: 1},
		{Token: "token-2", ClientID: "client-a", Scopes: -1},
		{Token: "token-2", ClientID: "client-a", Scopes: 5},
	}
	for i, req := range invalid {
		if _, err := cache.Introspect(req); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Introspect(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	if _, err := cache.Introspect(impl.IntrospectRequest{Token: "token-2", ClientID: "client-9", Scopes: 1}); !errors.Is(err, impl.ErrClientMissing) {
		t.Fatalf("Introspect for an unknown client = %v, want ErrClientMissing", err)
	}
	if _, err := cache.Introspect(impl.IntrospectRequest{Token: "token-1", ClientID: "client-b", Scopes: 1}); !errors.Is(err, impl.ErrClientMismatch) {
		t.Fatalf("Introspect with the wrong client = %v, want ErrClientMismatch", err)
	}
	stats := cache.Stats()
	if stats.Tokens != 1 || stats.Fills != 1 || stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want one fill and six rejections", stats)
	}
}

func TestIntrospectRejectsRevokedAndExpired(t *testing.T) {
	cfg := testIntrospectionConfig()
	cfg.TokenTTL = 2
	cache := impl.NewTokenIntrospectionCache(cfg)
	registerClient(t, cache, "client-1", 5)
	introspectToken(t, cache, "token-1", "client-1", 1)
	introspectToken(t, cache, "token-2", "client-1", 1)
	if err := cache.Revoke("token-1"); err != nil {
		t.Fatalf("Revoke(token-1): %v", err)
	}
	if _, err := cache.Introspect(impl.IntrospectRequest{Token: "token-1", ClientID: "client-1", Scopes: 1}); !errors.Is(err, impl.ErrTokenState) {
		t.Fatalf("Introspect after revocation = %v, want ErrTokenState", err)
	}
	if err := cache.AdvanceTo(2); err != nil {
		t.Fatalf("AdvanceTo(2): %v", err)
	}
	if _, err := cache.Introspect(impl.IntrospectRequest{Token: "token-2", ClientID: "client-1", Scopes: 1}); !errors.Is(err, impl.ErrTokenState) {
		t.Fatalf("Introspect after expiry = %v, want ErrTokenState", err)
	}
	expired, ok := cache.Token("token-2")
	if !ok || expired.State != impl.TokenExpired {
		t.Fatalf("Token(token-2) = %+v/%v, want the expired record", expired, ok)
	}
	report, err := cache.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if report.Examined != 2 || report.Evicted != 2 || report.Expired != 1 || report.Retained != 0 {
		t.Fatalf("Sweep() = %+v, want both terminal records removed", report)
	}
	if _, ok := cache.Token("token-1"); ok {
		t.Fatal("Token(token-1) still reports a swept record")
	}
	if _, ok := cache.Token("token-2"); ok {
		t.Fatal("Token(token-2) still reports a swept record")
	}
	stats := cache.Stats()
	if stats.Revoked != 1 || stats.Expired != 1 || stats.Evicted != 2 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one revocation and one expiry", stats)
	}
}

func TestRevokeRejectsInvalidToken(t *testing.T) {
	cfg := testIntrospectionConfig()
	cfg.TokenTTL = 2
	cache := impl.NewTokenIntrospectionCache(cfg)
	registerClient(t, cache, "client-1", 5)
	if err := cache.Revoke(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Revoke with an empty token = %v, want ErrInvalidArgument", err)
	}
	if err := cache.Revoke("token-9"); !errors.Is(err, impl.ErrTokenMissing) {
		t.Fatalf("Revoke of an unknown token = %v, want ErrTokenMissing", err)
	}
	introspectToken(t, cache, "token-1", "client-1", 1)
	introspectToken(t, cache, "token-2", "client-1", 1)
	if err := cache.Revoke("token-1"); err != nil {
		t.Fatalf("Revoke(token-1): %v", err)
	}
	if err := cache.Revoke("token-1"); !errors.Is(err, impl.ErrTokenState) {
		t.Fatalf("repeated Revoke(token-1) = %v, want ErrTokenState", err)
	}
	if err := cache.AdvanceTo(2); err != nil {
		t.Fatalf("AdvanceTo(2): %v", err)
	}
	if err := cache.Revoke("token-2"); !errors.Is(err, impl.ErrTokenState) {
		t.Fatalf("Revoke after expiry = %v, want ErrTokenState", err)
	}
	if _, err := cache.RevokeClient(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RevokeClient with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.RevokeClient("client-9"); !errors.Is(err, impl.ErrClientMissing) {
		t.Fatalf("RevokeClient of an unknown client = %v, want ErrClientMissing", err)
	}
	stats := cache.Stats()
	if stats.Revoked != 1 || stats.Expired != 1 || stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want one revocation and six rejections", stats)
	}
}

func TestTokenQuotaIsSharedPerClient(t *testing.T) {
	cfg := testIntrospectionConfig()
	cfg.MaxTokens = 3
	cfg.MaxClients = 3
	cfg.SweepBudget = 4
	cache := impl.NewTokenIntrospectionCache(cfg)
	registerClient(t, cache, "client-a", 2)
	registerClient(t, cache, "client-b", 1)
	registerClient(t, cache, "client-c", 1)
	introspectToken(t, cache, "token-1", "client-a", 1)
	introspectToken(t, cache, "token-2", "client-a", 1)
	if _, err := cache.Introspect(impl.IntrospectRequest{Token: "token-3", ClientID: "client-a", Scopes: 1}); !errors.Is(err, impl.ErrClientQuota) {
		t.Fatalf("Introspect past the client quota = %v, want ErrClientQuota", err)
	}
	introspectToken(t, cache, "token-4", "client-b", 2)
	if _, err := cache.Introspect(impl.IntrospectRequest{Token: "token-5", ClientID: "client-c", Scopes: 2}); !errors.Is(err, impl.ErrTokenLimit) {
		t.Fatalf("Introspect past the cache capacity = %v, want ErrTokenLimit", err)
	}
	if err := cache.Revoke("token-4"); err != nil {
		t.Fatalf("Revoke(token-4): %v", err)
	}
	if _, err := cache.Introspect(impl.IntrospectRequest{Token: "token-5", ClientID: "client-c", Scopes: 2}); !errors.Is(err, impl.ErrTokenLimit) {
		t.Fatalf("Introspect before the sweep = %v, want the revoked record to still occupy capacity", err)
	}
	report, err := cache.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if report.Examined != 3 || report.Evicted != 1 || report.Retained != 2 || report.BudgetLeft != 1 {
		t.Fatalf("Sweep() = %+v, want the revoked record removed", report)
	}
	introspectToken(t, cache, "token-5", "client-c", 2)
	if got := cache.TokenCount("client-a"); got != 2 {
		t.Fatalf("TokenCount(client-a) = %d, want 2", got)
	}
	if got := cache.TokenCount("client-b"); got != 0 {
		t.Fatalf("TokenCount(client-b) = %d, want 0 after the sweep", got)
	}
	if got := cache.TokenCount("client-c"); got != 1 {
		t.Fatalf("TokenCount(client-c) = %d, want 1", got)
	}
	stats := cache.Stats()
	if stats.Tokens != 3 || stats.Active != 3 || stats.Fills != 4 {
		t.Fatalf("Stats() = %+v, want three cached tokens and four fills", stats)
	}
	if stats.Rejected != 3 || stats.Evicted != 1 {
		t.Fatalf("Stats() = %+v, want three rejections and one eviction", stats)
	}
}

func TestSweepStaysWithinBudget(t *testing.T) {
	cfg := testIntrospectionConfig()
	cfg.MaxTokens = 100
	cfg.MaxClients = 1
	cfg.TokenTTL = 2
	cfg.SweepBudget = 16
	cache := impl.NewTokenIntrospectionCache(cfg)
	registerClient(t, cache, "client-1", 100)
	for i := 0; i < 40; i++ {
		introspectToken(t, cache, fmt.Sprintf("token-%02d", i), "client-1", 1)
	}
	if err := cache.AdvanceTo(2); err != nil {
		t.Fatalf("AdvanceTo(2): %v", err)
	}
	evicted := 0
	rounds := 0
	for evicted < 40 && rounds < 8 {
		report, err := cache.Sweep()
		if err != nil {
			t.Fatalf("Sweep round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.SweepBudget {
			t.Fatalf("Sweep round %d examined %d tokens, want at most %d", rounds, report.Examined, cfg.SweepBudget)
		}
		if report.Retained != report.Examined-report.Evicted {
			t.Fatalf("Sweep round %d = %+v, want consistent counts", rounds, report)
		}
		if report.Expired != report.Evicted {
			t.Fatalf("Sweep round %d = %+v, want every evicted token to be expired", rounds, report)
		}
		if report.BudgetLeft != cfg.SweepBudget-report.Examined {
			t.Fatalf("Sweep round %d left %d records of budget, want %d", rounds, report.BudgetLeft, cfg.SweepBudget-report.Examined)
		}
		evicted += report.Evicted
		rounds++
	}
	if evicted != 40 {
		t.Fatalf("evicted %d tokens over %d passes, want 40", evicted, rounds)
	}
	if rounds < 3 {
		t.Fatalf("40 tokens were swept in %d passes, want at least 3 bounded passes", rounds)
	}
	if got := cache.TokenCount("client-1"); got != 0 {
		t.Fatalf("TokenCount(client-1) = %d, want 0", got)
	}
	if got := cache.ActiveCount("client-1"); got != 0 {
		t.Fatalf("ActiveCount(client-1) = %d, want 0", got)
	}
	fresh := introspectToken(t, cache, "token-new", "client-1", 1)
	if fresh.CacheHit {
		t.Fatalf("Introspect after the sweep = %+v, want a fresh cache fill", fresh)
	}
	stats := cache.Stats()
	if stats.Tokens != 1 || stats.Active != 1 || stats.Evicted != 40 || stats.Expired != 40 {
		t.Fatalf("Stats() = %+v, want forty evicted tokens", stats)
	}
	if stats.Fills != 41 || stats.Introspections != 41 {
		t.Fatalf("Stats() = %+v, want forty-one cache fills", stats)
	}
}

func TestSnapshotRestoresCache(t *testing.T) {
	cache := newIntrospectionCache(t)
	registerClient(t, cache, "client-a", 5)
	registerClient(t, cache, "client-b", 5)
	introspectToken(t, cache, "token-1", "client-a", 1)
	introspectToken(t, cache, "token-2", "client-a", 2)
	introspectToken(t, cache, "token-3", "client-b", 3)
	if err := cache.Revoke("token-2"); err != nil {
		t.Fatalf("Revoke(token-2): %v", err)
	}
	data, err := cache.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewTokenIntrospectionCache(impl.IntrospectionConfig{
		MaxTokens:   1,
		MaxClients:  1,
		MaxScopes:   1,
		TokenTTL:    1,
		SweepBudget: 1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != testIntrospectionConfig() {
		t.Fatalf("Config() after restore = %+v, want the checkpointed bounds", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.Now(); got != 0 {
		t.Fatalf("Now() after restore = %d, want 0", got)
	}
	if got := fresh.ClientCount(); got != 2 {
		t.Fatalf("ClientCount() after restore = %d, want 2", got)
	}
	clientA, ok := fresh.Client("client-a")
	if !ok || clientA.Tokens != 2 || clientA.Active != 1 || clientA.Limit != 5 {
		t.Fatalf("Client(client-a) after restore = %+v/%v, want one active token", clientA, ok)
	}
	tokens := fresh.ClientTokens("client-a", 10)
	if len(tokens) != 2 || tokens[0].Token != "token-1" || tokens[1].Token != "token-2" {
		t.Fatalf("ClientTokens(client-a, 10) after restore = %+v, want token-1 then token-2", tokens)
	}
	revoked, ok := fresh.Token("token-2")
	if !ok || revoked.State != impl.TokenRevoked || revoked.Scopes != 2 {
		t.Fatalf("Token(token-2) after restore = %+v/%v, want the revoked record", revoked, ok)
	}
	active, ok := fresh.Token("token-3")
	if !ok || active.State != impl.TokenActive || active.ClientID != "client-b" {
		t.Fatalf("Token(token-3) after restore = %+v/%v, want the active record", active, ok)
	}
	if got := fresh.TokenCount("client-b"); got != 1 {
		t.Fatalf("TokenCount(client-b) after restore = %d, want 1", got)
	}
	if got := fresh.ActiveCount("client-b"); got != 1 {
		t.Fatalf("ActiveCount(client-b) after restore = %d, want 1", got)
	}
	stats := fresh.Stats()
	if stats.Clients != 2 || stats.Tokens != 3 || stats.Active != 2 {
		t.Fatalf("Stats() after restore = %+v, want three cached tokens", stats)
	}
	if stats.Fills != 3 || stats.Revoked != 1 || stats.Generation != 1 {
		t.Fatalf("Stats() after restore = %+v, want three fills and one revocation", stats)
	}
	hit := introspectToken(t, fresh, "token-1", "client-a", 1)
	if !hit.CacheHit || hit.Hits != 1 {
		t.Fatalf("Introspect after restore = %+v, want a cache hit", hit)
	}
	if err := fresh.AdvanceTo(5); err != nil {
		t.Fatalf("AdvanceTo after restore: %v", err)
	}
	continued := introspectToken(t, fresh, "token-4", "client-a", 2)
	if continued.CacheHit || continued.Hits != 0 {
		t.Fatalf("Introspect after restore = %+v, want the cache to continue", continued)
	}
}

func TestParallelIntrospectionsForSeparateTokens(t *testing.T) {
	cache := newIntrospectionCache(t)
	registerClient(t, cache, "client-1", 10)
	const tokens = 6
	var wg sync.WaitGroup
	results := make(chan impl.Introspection, tokens)
	failures := make(chan error, tokens)
	for i := 0; i < tokens; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			report, err := cache.Introspect(impl.IntrospectRequest{
				Token:    fmt.Sprintf("token-%d", index),
				ClientID: "client-1",
				Scopes:   1,
			})
			if err != nil {
				failures <- err
				return
			}
			results <- report
		}(i)
	}
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Fatalf("Introspect: %v", err)
	}
	seen := make(map[string]bool)
	for report := range results {
		if !report.Active || report.CacheHit || report.Hits != 0 {
			t.Fatalf("parallel introspection = %+v, want a fresh cache fill", report)
		}
		if seen[report.Token] {
			t.Fatalf("duplicate introspection for token %s", report.Token)
		}
		seen[report.Token] = true
	}
	if len(seen) != tokens {
		t.Fatalf("collected %d introspections, want %d", len(seen), tokens)
	}
	if got := cache.TokenCount("client-1"); got != tokens {
		t.Fatalf("TokenCount(client-1) = %d, want %d", got, tokens)
	}
	if got := cache.ActiveCount("client-1"); got != tokens {
		t.Fatalf("ActiveCount(client-1) = %d, want %d", got, tokens)
	}
	stats := cache.Stats()
	if stats.Fills != tokens || stats.Introspections != tokens || stats.CacheHits != 0 {
		t.Fatalf("Stats() = %+v, want %d cache fills", stats, tokens)
	}
	if stats.Rejected != 0 {
		t.Fatalf("Stats().Rejected = %d, want 0", stats.Rejected)
	}
}
