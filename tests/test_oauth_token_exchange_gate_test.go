package task

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-21"
)

// Test inventory (1-30):
//  1. TestConfigRejectsInvalidBounds
//  2. TestConfigDefaultsAndHardLimits
//  3. TestMintSubjectTokenBindsClaimsAndSignedChain
//  4. TestMintSubjectTokenRejectsInvalidSpecs
//  5. TestMintActorTokenBindsNestedChainAndRejectsInvalidSpecs
//  6. TestExchangeWithoutActorDecaysAndVerifies
//  7. TestExchangeAudienceSubsetAndAllowlistEnforced
//  8. TestExchangeResourceIndicatorPolicyEnforced
//  9. TestExchangeMultiResourceStrictestConstraint
// 10. TestExchangeScopeEscalationRejected
// 11. TestExchangeActorScopeAndHopCapsDelegation
// 12. TestExchangeTokenTypeValidation
// 13. TestExchangeExpiredSubjectTokenRejected
// 14. TestExchangeExpiredActorTokenAndHopRejected
// 15. TestExchangeNotBeforeAndClockSkewBoundary
// 16. TestExchangeActorChainOneToSixHops
// 17. TestExchangeActorChainSevenHopsRejected
// 18. TestExchangeActorChainMismatchAndSignatureRejected
// 19. TestExchangeActorChainCycleAndCrossTenantRejected
// 20. TestExchangeReplayIsSingleUse
// 21. TestReplayLedgerCapacityAndEviction16384
// 22. TestConcurrent256SameExchangeSucceedsOnce
// 23. TestClientExchangeBudgetEnforcedAndAtomic
// 24. TestConcurrentDistinctActorsSameSubjectSucceedsOnce
// 25. TestDualGoalLatencyVersusStrictChainAndAudienceValidation
// 26. TestRevokedTokenRejectedAndIdempotent
// 27. TestKeyGenerationRotationOverlapInFlightAndRollback
// 28. TestSnapshotRoundTripPreservesChainKeyGenerationAndBudget
// 29. TestSnapshotRestoreFailureIsAtomic
// 30. TestBoundaryInputsAndLimits

const (
	testIssuer            = "https://as.example"
	testTenant            = "tenant-a"
	testOtherTenant       = "tenant-b"
	testEndpointAudience  = "https://as.example/token"
	testAudienceOrders    = "api://orders"
	testAudienceBilling   = "api://billing"
	testAudienceInventory = "api://inventory"
	testAudienceReports   = "api://reports"
	testResourceOrders    = "https://api.example/orders"
	testResourceBilling   = "https://api.example/billing"
	testResourceInventory = "https://api.example/inventory"
	testResourceReports   = "https://api.example/reports"
)

var testNow = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

type operationResult struct {
	id      int
	err     error
	elapsed time.Duration
}

type exchangeJob struct {
	req  impl.ExchangeRequest
	want error
}

type jobResult struct {
	job     exchangeJob
	err     error
	elapsed time.Duration
}

func testPolicies() []impl.ResourcePolicy {
	return []impl.ResourcePolicy{
		{
			Resource:  testResourceOrders,
			Audiences: []string{testAudienceOrders},
			Scopes:    []string{"read", "write"},
		},
		{
			Resource:  testResourceBilling,
			Audiences: []string{testAudienceBilling},
			Scopes:    []string{"read", "write"},
		},
		{
			Resource:  testResourceInventory,
			Audiences: []string{testAudienceInventory},
			Scopes:    []string{"read"},
		},
		{
			Resource:  testResourceReports,
			Audiences: []string{testAudienceOrders, testAudienceReports},
			Scopes:    []string{"read"},
		},
	}
}

func testConfig() impl.GateConfig {
	return impl.GateConfig{
		Tenant:                  testTenant,
		Issuer:                  testIssuer,
		TokenEndpointAudience:   testEndpointAudience,
		AllowedAudiences:        []string{testAudienceOrders, testAudienceBilling, testAudienceInventory},
		AllowedResources:        []string{testResourceOrders, testResourceBilling, testResourceInventory, testResourceReports},
		ResourcePolicies:        testPolicies(),
		AllowedSubjectTypes:     []impl.TokenType{impl.TokenTypeAccessToken, impl.TokenTypeJWT},
		MaxActorDepth:           impl.ActorChainMaxHops,
		MaxReplayEntries:        impl.ReplayLedgerMaxEntries,
		PerClientExchangeBudget: 4096,
		MaxClockSkew:            30 * time.Second,
		MaxTokenLifetime:        10 * time.Minute,
		MinTokenLifetime:        time.Second,
		MaxScopes:               16,
		MaxScopeBytes:           64,
		MaxAudienceCount:        8,
		MaxResourceCount:        8,
		MaxSubjectTokenBytes:    4096,
		MaxActorTokenBytes:      4096,
		MaxIssuedTokens:         100000,
	}
}

func otherTenantConfig() impl.GateConfig {
	cfg := testConfig()
	cfg.Tenant = testOtherTenant
	return cfg
}

func mutatedConfig(mutate func(*impl.GateConfig)) impl.GateConfig {
	cfg := testConfig()
	mutate(&cfg)
	return cfg
}

func newGate(t *testing.T, cfg impl.GateConfig) *impl.OauthTokenExchangeGate {
	t.Helper()
	gate, err := impl.NewOauthTokenExchangeGate(cfg)
	if err != nil {
		t.Fatalf("NewOauthTokenExchangeGate() failed: %v", err)
	}
	if gate == nil {
		t.Fatal("NewOauthTokenExchangeGate() returned nil without an error")
	}
	if err := gate.SetNow(testNow); err != nil {
		t.Fatalf("SetNow() failed: %v", err)
	}
	return gate
}

func testSecret() []byte {
	return []byte("0123456789abcdef0123456789abcdef")
}

func testSecretTwo() []byte {
	return []byte("fedcba9876543210fedcba9876543210")
}

func testSecretThree() []byte {
	return []byte("00112233445566778899aabbccddeeff")
}

func newGateWithKey(t *testing.T, cfg impl.GateConfig) *impl.OauthTokenExchangeGate {
	t.Helper()
	gate := newGate(t, cfg)
	key := impl.SigningKey{
		KeyID:      "key-1",
		Generation: 1,
		Secret:     testSecret(),
		NotBefore:  testNow.Add(-time.Hour),
		NotAfter:   testNow.Add(24 * time.Hour),
	}
	if err := gate.InstallSigningKey(key); err != nil {
		t.Fatalf("InstallSigningKey() failed: %v", err)
	}
	return gate
}

func installKey(t *testing.T, gate *impl.OauthTokenExchangeGate, keyID string, generation uint64, secret []byte) {
	t.Helper()
	key := impl.SigningKey{
		KeyID:      keyID,
		Generation: generation,
		Secret:     secret,
		NotBefore:  testNow.Add(-time.Hour),
		NotAfter:   testNow.Add(24 * time.Hour),
	}
	if err := gate.InstallSigningKey(key); err != nil {
		t.Fatalf("InstallSigningKey(%s, %d) failed: %v", keyID, generation, err)
	}
}

func mustSetNow(t *testing.T, gate *impl.OauthTokenExchangeGate, now time.Time) {
	t.Helper()
	if err := gate.SetNow(now); err != nil {
		t.Fatalf("SetNow(%v) failed: %v", now, err)
	}
}

func subjectSpec(jti string, ttl time.Duration) impl.SubjectTokenSpec {
	return impl.SubjectTokenSpec{
		Subject:  "user-1",
		Tenant:   testTenant,
		Audience: []string{testEndpointAudience, testAudienceOrders, testAudienceBilling},
		Resource: []string{testResourceOrders, testResourceBilling},
		Scopes:   []string{"read", "write"},
		JTI:      jti,
		TTL:      ttl,
	}
}

func reportsSubjectSpec(jti string, ttl time.Duration) impl.SubjectTokenSpec {
	return impl.SubjectTokenSpec{
		Subject:  "user-1",
		Tenant:   testTenant,
		Audience: []string{testEndpointAudience, testAudienceOrders, testAudienceReports, testAudienceBilling},
		Resource: []string{testResourceOrders, testResourceReports},
		Scopes:   []string{"read"},
		JTI:      jti,
		TTL:      ttl,
	}
}

func badSubjectSpec(mutate func(*impl.SubjectTokenSpec)) impl.SubjectTokenSpec {
	spec := subjectSpec("bad-jti", time.Minute)
	mutate(&spec)
	return spec
}

func actorSpec(jti, subject string, chain []impl.ActorRef) impl.ActorTokenSpec {
	return impl.ActorTokenSpec{
		Subject:    subject,
		Issuer:     testIssuer,
		Tenant:     testTenant,
		Audience:   []string{testEndpointAudience},
		Scopes:     []string{"read", "write"},
		JTI:        jti,
		TTL:        5 * time.Minute,
		ActorChain: chain,
	}
}

func actorRef(subject string, expires time.Time) impl.ActorRef {
	return impl.ActorRef{
		Subject:       subject,
		Issuer:        testIssuer,
		Tenant:        testTenant,
		JTI:           "ref-" + subject,
		KeyID:         "key-1",
		KeyGeneration: 1,
		Audience:      []string{testEndpointAudience, testAudienceOrders, testAudienceBilling},
		Scopes:        []string{"read", "write"},
		ExpiresAt:     expires,
	}
}

func refs(count int) []impl.ActorRef {
	out := make([]impl.ActorRef, 0, count)
	for i := 0; i < count; i++ {
		out = append(out, actorRef(fmt.Sprintf("hop-%d", i), testNow.Add(10*time.Minute)))
	}
	return out
}

func copyRefs(in []impl.ActorRef) []impl.ActorRef {
	out := make([]impl.ActorRef, len(in))
	for i := range in {
		out[i] = in[i]
		out[i].Audience = append([]string(nil), in[i].Audience...)
		out[i].Scopes = append([]string(nil), in[i].Scopes...)
	}
	return out
}

func baseExchange(subjectRaw string) impl.ExchangeRequest {
	return impl.ExchangeRequest{
		SubjectToken:       subjectRaw,
		SubjectTokenType:   impl.TokenTypeAccessToken,
		RequestedTokenType: impl.TokenTypeAccessToken,
		Audience:           []string{testAudienceOrders},
		Resource:           []string{testResourceOrders},
		Scopes:             []string{"read"},
		ClientID:           "client-1",
	}
}

func exchangeWithActor(subjectRaw, actorRaw string) impl.ExchangeRequest {
	req := baseExchange(subjectRaw)
	req.ActorToken = actorRaw
	req.ActorTokenType = impl.TokenTypeJWT
	return req
}

func ordersCheck() impl.AccessCheck {
	return impl.AccessCheck{
		Audience:       testAudienceOrders,
		Resource:       testResourceOrders,
		RequiredScopes: []string{"read"},
	}
}

func mustMintSubject(t *testing.T, gate *impl.OauthTokenExchangeGate, spec impl.SubjectTokenSpec) impl.MintedToken {
	t.Helper()
	minted, err := gate.MintSubjectToken(spec)
	if err != nil {
		t.Fatalf("MintSubjectToken(subject=%q, jti=%q) failed: %v", spec.Subject, spec.JTI, err)
	}
	if minted.Raw == "" {
		t.Fatalf("MintSubjectToken(jti=%q) returned an empty raw token", spec.JTI)
	}
	return minted
}

func mustMintSubjectWithChain(t *testing.T, gate *impl.OauthTokenExchangeGate, jti string, chain []impl.ActorRef) impl.MintedToken {
	t.Helper()
	spec := subjectSpec(jti, 5*time.Minute)
	spec.ActorChain = chain
	return mustMintSubject(t, gate, spec)
}

func mustMintActor(t *testing.T, gate *impl.OauthTokenExchangeGate, spec impl.ActorTokenSpec) impl.MintedToken {
	t.Helper()
	minted, err := gate.MintActorToken(spec)
	if err != nil {
		t.Fatalf("MintActorToken(subject=%q, jti=%q) failed: %v", spec.Subject, spec.JTI, err)
	}
	if minted.Raw == "" {
		t.Fatalf("MintActorToken(jti=%q) returned an empty raw token", spec.JTI)
	}
	return minted
}

func mustExchange(t *testing.T, gate *impl.OauthTokenExchangeGate, req impl.ExchangeRequest) impl.IssuedToken {
	t.Helper()
	issued, err := gate.Exchange(req)
	if err != nil {
		t.Fatalf("Exchange(audience=%v, resource=%v, scopes=%v) failed: %v", req.Audience, req.Resource, req.Scopes, err)
	}
	if issued.AccessToken == "" {
		t.Fatal("Exchange() returned an empty access token without an error")
	}
	return issued
}

func mustVerify(t *testing.T, gate *impl.OauthTokenExchangeGate, raw string, check impl.AccessCheck) impl.TokenClaims {
	t.Helper()
	claims, err := gate.VerifyAccessToken(raw, check)
	if err != nil {
		t.Fatalf("VerifyAccessToken(%v) failed: %v", check, err)
	}
	return claims
}

func mustSnapshot(t *testing.T, gate *impl.OauthTokenExchangeGate) []byte {
	t.Helper()
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot() failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot() returned an empty payload without an error")
	}
	return data
}

func equalSets(a, b []string) bool {
	left := append([]string(nil), a...)
	right := append([]string(nil), b...)
	sort.Strings(left)
	sort.Strings(right)
	return reflect.DeepEqual(left, right)
}

func activeKeyID(infos []impl.KeyInfo) string {
	for _, info := range infos {
		if info.Active {
			return info.KeyID
		}
	}
	return ""
}

func p99(samples []time.Duration) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	ordered := append([]time.Duration(nil), samples...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	index := (len(ordered)*99+99)/100 - 1
	if index < 0 {
		index = 0
	}
	if index >= len(ordered) {
		index = len(ordered) - 1
	}
	return ordered[index]
}

func runConcurrent(t *testing.T, workers int, op func(int) error) []operationResult {
	t.Helper()
	start := make(chan struct{})
	results := make(chan operationResult, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(id int) {
			defer wg.Done()
			<-start
			begin := time.Now()
			var err error
			func() {
				defer func() {
					if recovered := recover(); recovered != nil {
						err = fmt.Errorf("panic: %v", recovered)
					}
				}()
				err = op(id)
			}()
			results <- operationResult{id: id, err: err, elapsed: time.Since(begin)}
		}(i)
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(results)
		close(done)
	}()
	close(start)
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("concurrent exchange operation timed out")
	}
	collected := make([]operationResult, 0, workers)
	for result := range results {
		collected = append(collected, result)
	}
	return collected
}

func runExchangeJobs(t *testing.T, gate *impl.OauthTokenExchangeGate, workers int, jobs []exchangeJob) []jobResult {
	t.Helper()
	jobsCh := make(chan exchangeJob)
	resultsCh := make(chan jobResult, len(jobs))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for job := range jobsCh {
				begin := time.Now()
				_, err := gate.Exchange(job.req)
				resultsCh <- jobResult{job: job, err: err, elapsed: time.Since(begin)}
			}
		}()
	}
	close(start)
	go func() {
		for _, job := range jobs {
			jobsCh <- job
		}
		close(jobsCh)
	}()
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(resultsCh)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("concurrent exchange jobs timed out")
	}
	collected := make([]jobResult, 0, len(jobs))
	for result := range resultsCh {
		collected = append(collected, result)
	}
	return collected
}

func flipped(data []byte, at int) []byte {
	out := append([]byte(nil), data...)
	out[at] ^= 0xff
	return out
}

// Test 1
func TestConfigRejectsInvalidBounds(t *testing.T) {
	cases := []impl.GateConfig{
		{},
		mutatedConfig(func(c *impl.GateConfig) { c.Tenant = "" }),
		mutatedConfig(func(c *impl.GateConfig) { c.Issuer = "" }),
		mutatedConfig(func(c *impl.GateConfig) { c.TokenEndpointAudience = "" }),
		mutatedConfig(func(c *impl.GateConfig) { c.AllowedAudiences = nil }),
		mutatedConfig(func(c *impl.GateConfig) { c.AllowedAudiences = []string{testAudienceOrders, testAudienceOrders} }),
		mutatedConfig(func(c *impl.GateConfig) { c.AllowedResources = nil }),
		mutatedConfig(func(c *impl.GateConfig) { c.AllowedResources = []string{testResourceOrders, testResourceOrders} }),
		mutatedConfig(func(c *impl.GateConfig) { c.ResourcePolicies = nil }),
		mutatedConfig(func(c *impl.GateConfig) {
			c.ResourcePolicies = append(c.ResourcePolicies, impl.ResourcePolicy{
				Resource:  "https://api.example/unknown",
				Audiences: []string{testAudienceOrders},
				Scopes:    []string{"read"},
			})
		}),
		mutatedConfig(func(c *impl.GateConfig) {
			c.ResourcePolicies = append(c.ResourcePolicies, impl.ResourcePolicy{
				Resource:  testResourceOrders,
				Audiences: []string{testAudienceOrders},
				Scopes:    []string{"read"},
			})
		}),
		mutatedConfig(func(c *impl.GateConfig) {
			c.ResourcePolicies[0].Audiences = nil
		}),
		mutatedConfig(func(c *impl.GateConfig) {
			c.ResourcePolicies[0].Scopes = nil
		}),
		mutatedConfig(func(c *impl.GateConfig) {
			c.ResourcePolicies[0].Audiences = []string{testAudienceOrders, testAudienceOrders}
		}),
		mutatedConfig(func(c *impl.GateConfig) {
			c.ResourcePolicies = c.ResourcePolicies[:len(c.ResourcePolicies)-1]
		}),
		mutatedConfig(func(c *impl.GateConfig) { c.AllowedSubjectTypes = nil }),
		mutatedConfig(func(c *impl.GateConfig) { c.MaxActorDepth = impl.ActorChainMaxHops + 1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.MaxActorDepth = -1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.MaxReplayEntries = impl.ReplayLedgerMaxEntries + 1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.MaxReplayEntries = -1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.PerClientExchangeBudget = -1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.PerClientExchangeBudget = impl.ClientExchangeBudgetCeiling + 1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.MaxClockSkew = -time.Second }),
		mutatedConfig(func(c *impl.GateConfig) { c.MaxTokenLifetime = -time.Second }),
		mutatedConfig(func(c *impl.GateConfig) { c.MinTokenLifetime = -time.Second }),
		mutatedConfig(func(c *impl.GateConfig) {
			c.MinTokenLifetime = c.MaxTokenLifetime + time.Second
		}),
		mutatedConfig(func(c *impl.GateConfig) { c.MaxScopes = -1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.MaxScopeBytes = -1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.MaxAudienceCount = -1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.MaxResourceCount = -1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.MaxSubjectTokenBytes = -1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.MaxActorTokenBytes = -1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.MaxIssuedTokens = -1 }),
	}
	for i, cfg := range cases {
		gate, err := impl.NewOauthTokenExchangeGate(cfg)
		if err == nil {
			t.Fatalf("case %d: expected the invalid configuration to be rejected, got a gate", i)
		}
		if !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("case %d: expected ErrInvalidConfig, got %v", i, err)
		}
		if gate != nil {
			t.Fatalf("case %d: gate must be nil when construction fails", i)
		}
	}
}

// Test 2
func TestConfigDefaultsAndHardLimits(t *testing.T) {
	if impl.ActorChainMaxHops != 6 {
		t.Fatalf("ActorChainMaxHops = %d, want 6", impl.ActorChainMaxHops)
	}
	if impl.ReplayLedgerMaxEntries != 16384 {
		t.Fatalf("ReplayLedgerMaxEntries = %d, want 16384", impl.ReplayLedgerMaxEntries)
	}
	if impl.ClientExchangeBudgetCeiling != 65536 {
		t.Fatalf("ClientExchangeBudgetCeiling = %d, want 65536", impl.ClientExchangeBudgetCeiling)
	}
	if impl.ExchangeP99Budget != 5*time.Millisecond {
		t.Fatalf("ExchangeP99Budget = %v, want 5ms", impl.ExchangeP99Budget)
	}
	cfg := testConfig()
	cfg.MaxActorDepth = 0
	cfg.MaxReplayEntries = 0
	cfg.PerClientExchangeBudget = 0
	cfg.MaxClockSkew = 0
	cfg.MaxTokenLifetime = 0
	cfg.MinTokenLifetime = 0
	cfg.MaxScopes = 0
	cfg.MaxScopeBytes = 0
	cfg.MaxAudienceCount = 0
	cfg.MaxResourceCount = 0
	cfg.MaxSubjectTokenBytes = 0
	cfg.MaxActorTokenBytes = 0
	cfg.MaxIssuedTokens = 0
	gate := newGate(t, cfg)
	got := gate.Config()
	if got.Tenant != testTenant || got.Issuer != testIssuer {
		t.Fatalf("identity = (%q, %q), want (%q, %q)", got.Tenant, got.Issuer, testTenant, testIssuer)
	}
	if got.MaxActorDepth != impl.ActorChainMaxHops {
		t.Fatalf("MaxActorDepth = %d, want %d", got.MaxActorDepth, impl.ActorChainMaxHops)
	}
	if got.MaxReplayEntries != impl.ReplayLedgerMaxEntries {
		t.Fatalf("MaxReplayEntries = %d, want %d", got.MaxReplayEntries, impl.ReplayLedgerMaxEntries)
	}
	if got.PerClientExchangeBudget != impl.DefaultClientExchangeBudget {
		t.Fatalf("PerClientExchangeBudget = %d, want %d", got.PerClientExchangeBudget, impl.DefaultClientExchangeBudget)
	}
	if got.MaxClockSkew != 30*time.Second {
		t.Fatalf("MaxClockSkew = %v, want 30s", got.MaxClockSkew)
	}
	if got.MaxTokenLifetime != 5*time.Minute {
		t.Fatalf("MaxTokenLifetime = %v, want 5m", got.MaxTokenLifetime)
	}
	if got.MinTokenLifetime != time.Second {
		t.Fatalf("MinTokenLifetime = %v, want 1s", got.MinTokenLifetime)
	}
	if got.MaxScopes != 16 || got.MaxScopeBytes != 64 {
		t.Fatalf("scope limits = (%d, %d), want (16, 64)", got.MaxScopes, got.MaxScopeBytes)
	}
	if got.MaxAudienceCount != 8 || got.MaxResourceCount != 8 {
		t.Fatalf("audience/resource limits = (%d, %d), want (8, 8)", got.MaxAudienceCount, got.MaxResourceCount)
	}
	if got.MaxSubjectTokenBytes != 4096 || got.MaxActorTokenBytes != 4096 {
		t.Fatalf("token size limits = (%d, %d), want (4096, 4096)", got.MaxSubjectTokenBytes, got.MaxActorTokenBytes)
	}
	if got.MaxIssuedTokens != 1000000 {
		t.Fatalf("MaxIssuedTokens = %d, want 1000000", got.MaxIssuedTokens)
	}
	if len(got.ResourcePolicies) != len(testPolicies()) {
		t.Fatalf("ResourcePolicies length = %d, want %d", len(got.ResourcePolicies), len(testPolicies()))
	}
	if gate.ActorDepthLimit() != impl.ActorChainMaxHops {
		t.Fatalf("ActorDepthLimit() = %d, want %d", gate.ActorDepthLimit(), impl.ActorChainMaxHops)
	}
	if gate.ReplayLimit() != impl.ReplayLedgerMaxEntries {
		t.Fatalf("ReplayLimit() = %d, want %d", gate.ReplayLimit(), impl.ReplayLedgerMaxEntries)
	}
	if infos := gate.KeyInfo(); len(infos) != 0 {
		t.Fatalf("KeyInfo() = %+v, want empty", infos)
	}
	if remaining, used, ok := gate.ClientBudget("nobody"); ok || used != 0 || remaining != impl.DefaultClientExchangeBudget {
		t.Fatalf("ClientBudget(nobody) = (%d, %d, %v), want (%d, 0, false)", remaining, used, ok, impl.DefaultClientExchangeBudget)
	}
	if gate.SnapshotGeneration() != 0 {
		t.Fatalf("SnapshotGeneration() = %d, want 0", gate.SnapshotGeneration())
	}
	if stats := gate.Stats(); stats != (impl.GateStats{}) {
		t.Fatalf("Stats() = %+v, want zero value", stats)
	}
}

// Test 3
func TestMintSubjectTokenBindsClaimsAndSignedChain(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	inputChain := refs(2)
	spec := subjectSpec("subject-3", 2*time.Minute)
	spec.ActorChain = inputChain
	minted := mustMintSubject(t, gate, spec)
	claims := minted.Claims
	if claims.Issuer != testIssuer {
		t.Fatalf("Issuer = %q, want %q", claims.Issuer, testIssuer)
	}
	if claims.Tenant != testTenant {
		t.Fatalf("Tenant = %q, want %q", claims.Tenant, testTenant)
	}
	if claims.Subject != "user-1" {
		t.Fatalf("Subject = %q, want user-1", claims.Subject)
	}
	if claims.TokenType != impl.TokenTypeAccessToken {
		t.Fatalf("TokenType = %q, want %q", claims.TokenType, impl.TokenTypeAccessToken)
	}
	if claims.JTI != "subject-3" {
		t.Fatalf("JTI = %q, want subject-3", claims.JTI)
	}
	if claims.KeyID != "key-1" || claims.KeyGeneration != 1 {
		t.Fatalf("key = (%q, %d), want (key-1, 1)", claims.KeyID, claims.KeyGeneration)
	}
	if !equalSets(claims.Audience, []string{testEndpointAudience, testAudienceOrders, testAudienceBilling}) {
		t.Fatalf("Audience = %v, want the configured subject audience", claims.Audience)
	}
	if !equalSets(claims.Resource, []string{testResourceOrders, testResourceBilling}) {
		t.Fatalf("Resource = %v, want the configured subject resources", claims.Resource)
	}
	if !equalSets(claims.Scopes, []string{"read", "write"}) {
		t.Fatalf("Scopes = %v, want read and write", claims.Scopes)
	}
	lifetime := claims.ExpiresAt.Sub(claims.IssuedAt)
	if lifetime < 119*time.Second || lifetime > 121*time.Second {
		t.Fatalf("lifetime = %v, want about 2m", lifetime)
	}
	if claims.NotBefore.After(claims.IssuedAt) {
		t.Fatalf("NotBefore %v is after IssuedAt %v", claims.NotBefore, claims.IssuedAt)
	}
	if len(claims.ActorChain) != 2 {
		t.Fatalf("ActorChain length = %d, want 2", len(claims.ActorChain))
	}
	for i, hop := range claims.ActorChain {
		if hop.Subject != inputChain[i].Subject {
			t.Fatalf("hop %d subject = %q, want %q", i, hop.Subject, inputChain[i].Subject)
		}
		if hop.Issuer != testIssuer || hop.Tenant != testTenant {
			t.Fatalf("hop %d identity = (%q, %q), want (%q, %q)", i, hop.Issuer, hop.Tenant, testIssuer, testTenant)
		}
		if hop.KeyID != "key-1" || hop.KeyGeneration != 1 {
			t.Fatalf("hop %d key = (%q, %d), want (key-1, 1)", i, hop.KeyID, hop.KeyGeneration)
		}
		if hop.Signature == "" {
			t.Fatalf("hop %d has an empty signature", i)
		}
		if !equalSets(hop.Audience, inputChain[i].Audience) {
			t.Fatalf("hop %d audience = %v, want %v", i, hop.Audience, inputChain[i].Audience)
		}
		if !equalSets(hop.Scopes, inputChain[i].Scopes) {
			t.Fatalf("hop %d scopes = %v, want %v", i, hop.Scopes, inputChain[i].Scopes)
		}
		if !hop.ExpiresAt.Equal(inputChain[i].ExpiresAt) {
			t.Fatalf("hop %d expiry = %v, want %v", i, hop.ExpiresAt, inputChain[i].ExpiresAt)
		}
	}
	autoOne := mustMintSubject(t, gate, subjectSpec("", time.Minute))
	autoTwo := mustMintSubject(t, gate, subjectSpec("", time.Minute))
	if autoOne.Claims.JTI == "" || autoTwo.Claims.JTI == "" {
		t.Fatal("an omitted jti must be generated, not left empty")
	}
	if autoOne.Claims.JTI == autoTwo.Claims.JTI {
		t.Fatalf("generated jti repeated: %q", autoOne.Claims.JTI)
	}
}

// Test 4
func TestMintSubjectTokenRejectsInvalidSpecs(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	mustMintSubject(t, gate, subjectSpec("dup-jti", time.Minute))
	tooManyScopes := make([]string, 17)
	for i := range tooManyScopes {
		tooManyScopes[i] = fmt.Sprintf("scope-%d", i)
	}
	tooManyAudiences := make([]string, 9)
	for i := range tooManyAudiences {
		tooManyAudiences[i] = fmt.Sprintf("api://audience-%d", i)
	}
	tooManyResources := make([]string, 9)
	for i := range tooManyResources {
		tooManyResources[i] = fmt.Sprintf("https://api.example/resource-%d", i)
	}
	emptySubjectHop := refs(1)
	emptySubjectHop[0].Subject = ""
	emptyTenantHop := refs(1)
	emptyTenantHop[0].Tenant = ""
	zeroExpiryHop := refs(1)
	zeroExpiryHop[0].ExpiresAt = time.Time{}
	specs := []impl.SubjectTokenSpec{
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.Subject = "" }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.Tenant = "" }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.TTL = -time.Second }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.TTL = 11 * time.Minute }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.Scopes = tooManyScopes }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.Scopes = []string{fmt.Sprintf("%065d", 0)} }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.Scopes = []string{"read", ""} }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.Scopes = []string{"read", "read"} }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.Audience = []string{testEndpointAudience, testEndpointAudience} }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.Audience = tooManyAudiences }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.Resource = []string{testResourceOrders, testResourceOrders} }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.Resource = tooManyResources }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.Resource = []string{"https://api.example/unknown"} }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.ActorChain = refs(7) }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.ActorChain = emptySubjectHop }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.ActorChain = emptyTenantHop }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.ActorChain = zeroExpiryHop }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.JTI = "dup-jti" }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.JTI = "bad jti" }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.JTI = fmt.Sprintf("%0129d", 0) }),
	}
	for i, spec := range specs {
		minted, err := gate.MintSubjectToken(spec)
		if err == nil {
			t.Fatalf("case %d: expected the subject token specification to be rejected", i)
		}
		if minted.Raw != "" {
			t.Fatalf("case %d: rejected mint returned a raw token", i)
		}
	}
	tooDeep := subjectSpec("subject-4-too-deep", 5*time.Minute)
	tooDeep.ActorChain = refs(7)
	if _, err := gate.MintSubjectToken(tooDeep); !errors.Is(err, impl.ErrActorChainTooDeep) {
		t.Fatalf("too-deep chain error = %v, want ErrActorChainTooDeep", err)
	}
}

// Test 5
func TestMintActorTokenBindsNestedChainAndRejectsInvalidSpecs(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	chain := refs(2)
	spec := actorSpec("actor-jti-1", "svc-a", chain)
	minted := mustMintActor(t, gate, spec)
	claims := minted.Claims
	if claims.TokenType != impl.TokenTypeJWT {
		t.Fatalf("TokenType = %q, want %q", claims.TokenType, impl.TokenTypeJWT)
	}
	if claims.Subject != "svc-a" || claims.Issuer != testIssuer || claims.Tenant != testTenant {
		t.Fatalf("actor identity = (%q, %q, %q), want (svc-a, %q, %q)", claims.Subject, claims.Issuer, claims.Tenant, testIssuer, testTenant)
	}
	if !equalSets(claims.Audience, []string{testEndpointAudience}) {
		t.Fatalf("Audience = %v, want the token endpoint audience", claims.Audience)
	}
	if !equalSets(claims.Scopes, []string{"read", "write"}) {
		t.Fatalf("Scopes = %v, want read and write", claims.Scopes)
	}
	if claims.JTI != "actor-jti-1" || claims.KeyGeneration != 1 {
		t.Fatalf("jti/generation = (%q, %d), want (actor-jti-1, 1)", claims.JTI, claims.KeyGeneration)
	}
	if len(claims.ActorChain) != 2 {
		t.Fatalf("ActorChain length = %d, want 2", len(claims.ActorChain))
	}
	for i, hop := range claims.ActorChain {
		if hop.Subject != chain[i].Subject || hop.Signature == "" {
			t.Fatalf("hop %d = %+v, want subject %q and a signature", i, hop, chain[i].Subject)
		}
	}
	if _, err := gate.MintActorToken(spec); !errors.Is(err, impl.ErrDuplicateJTI) {
		t.Fatalf("duplicate actor jti error = %v, want ErrDuplicateJTI", err)
	}
	if _, err := gate.MintActorToken(actorSpec("actor-jti-empty-subject", "", nil)); err == nil {
		t.Fatal("empty actor subject must be rejected")
	}
	emptyTenantActor := actorSpec("actor-jti-empty-tenant", "svc-b", nil)
	emptyTenantActor.Tenant = ""
	if _, err := gate.MintActorToken(emptyTenantActor); err == nil {
		t.Fatal("empty actor tenant must be rejected")
	}
	badIssuer := actorSpec("actor-jti-3", "svc-b", nil)
	badIssuer.Issuer = "https://evil.example"
	if _, err := gate.MintActorToken(badIssuer); !errors.Is(err, impl.ErrIssuerMismatch) {
		t.Fatalf("actor issuer mismatch error = %v, want ErrIssuerMismatch", err)
	}
	badAudience := actorSpec("actor-jti-4", "svc-c", nil)
	badAudience.Audience = []string{testAudienceOrders}
	if _, err := gate.MintActorToken(badAudience); !errors.Is(err, impl.ErrAudienceMismatch) {
		t.Fatalf("actor audience error = %v, want ErrAudienceMismatch", err)
	}
	badChain := actorSpec("actor-jti-5", "svc-d", refs(7))
	if _, err := gate.MintActorToken(badChain); !errors.Is(err, impl.ErrActorChainTooDeep) {
		t.Fatalf("actor chain error = %v, want ErrActorChainTooDeep", err)
	}
	badHop := actorSpec("actor-jti-6", "svc-e", refs(1))
	badHop.ActorChain[0].Tenant = ""
	if _, err := gate.MintActorToken(badHop); err == nil {
		t.Fatal("an actor chain hop without a tenant must be rejected")
	}
}

// Test 6
func TestExchangeWithoutActorDecaysAndVerifies(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subject := mustMintSubject(t, gate, subjectSpec("subject-6", 5*time.Minute))
	issued := mustExchange(t, gate, baseExchange(subject.Raw))
	if issued.Subject != "user-1" || issued.Tenant != testTenant {
		t.Fatalf("subject/tenant = (%q, %q), want (user-1, %q)", issued.Subject, issued.Tenant, testTenant)
	}
	if !equalSets(issued.Audience, []string{testAudienceOrders}) {
		t.Fatalf("Audience = %v, want only orders", issued.Audience)
	}
	if !equalSets(issued.Resource, []string{testResourceOrders}) {
		t.Fatalf("Resource = %v, want only the orders resource", issued.Resource)
	}
	if issued.Scope != "read" {
		t.Fatalf("Scope = %q, want read", issued.Scope)
	}
	if len(issued.ActorChain) != 0 {
		t.Fatalf("ActorChain = %v, want empty", issued.ActorChain)
	}
	if issued.KeyID != "key-1" || issued.KeyGeneration != 1 {
		t.Fatalf("key = (%q, %d), want (key-1, 1)", issued.KeyID, issued.KeyGeneration)
	}
	if issued.ExpiresAt.After(subject.Claims.ExpiresAt) {
		t.Fatalf("issued expiry %v exceeds subject expiry %v", issued.ExpiresAt, subject.Claims.ExpiresAt)
	}
	if issued.ExpiresIn <= 0 || issued.JTI == "" || issued.JTI == subject.Claims.JTI {
		t.Fatalf("issued token identity = (expiresIn=%d, jti=%q, subjectJTI=%q)", issued.ExpiresIn, issued.JTI, subject.Claims.JTI)
	}
	if issued.TokenType != impl.TokenTypeAccessToken || issued.IssuedTokenType != impl.TokenTypeAccessToken {
		t.Fatalf("token types = (%q, %q), want access tokens", issued.TokenType, issued.IssuedTokenType)
	}
	claims := mustVerify(t, gate, issued.AccessToken, ordersCheck())
	if claims.Subject != "user-1" || claims.JTI != issued.JTI || claims.Tenant != testTenant {
		t.Fatalf("verified claims = (subject=%q, jti=%q, tenant=%q)", claims.Subject, claims.JTI, claims.Tenant)
	}
	record, ok := gate.TokenRecord(issued.JTI)
	if !ok || record.Revoked || record.Subject != "user-1" || record.Tenant != testTenant {
		t.Fatalf("TokenRecord(%q) = (%+v, %v)", issued.JTI, record, ok)
	}
	replay, ok := gate.ReplayRecord(subject.Claims.JTI)
	if !ok || replay.IssuedJTI != issued.JTI || replay.ClientID != "client-1" {
		t.Fatalf("ReplayRecord(%q) = (%+v, %v)", subject.Claims.JTI, replay, ok)
	}
	if _, err := gate.VerifyAccessToken(issued.AccessToken, impl.AccessCheck{Audience: testAudienceBilling, Resource: testResourceOrders, RequiredScopes: []string{"read"}}); !errors.Is(err, impl.ErrAudienceMismatch) {
		t.Fatalf("wrong audience verification error = %v, want ErrAudienceMismatch", err)
	}
	if _, err := gate.VerifyAccessToken(issued.AccessToken, impl.AccessCheck{Audience: testAudienceOrders, Resource: testResourceBilling, RequiredScopes: []string{"read"}}); !errors.Is(err, impl.ErrResourceMismatch) {
		t.Fatalf("wrong resource verification error = %v, want ErrResourceMismatch", err)
	}
	if _, err := gate.VerifyAccessToken(issued.AccessToken, impl.AccessCheck{Audience: testAudienceOrders, Resource: testResourceOrders, RequiredScopes: []string{"read", "write"}}); !errors.Is(err, impl.ErrScopeEscalation) {
		t.Fatalf("extra scope verification error = %v, want ErrScopeEscalation", err)
	}
	stats := gate.Stats()
	if stats.Accepted != 1 || stats.ReplayEntries != 1 || stats.IssuedTokens != 1 || stats.ClientsTracked != 1 {
		t.Fatalf("stats = %+v, want one accepted exchange and one tracked client", stats)
	}
	if remaining, used, ok := gate.ClientBudget("client-1"); !ok || used != 1 || remaining != 4095 {
		t.Fatalf("ClientBudget(client-1) = (%d, %d, %v), want (4095, 1, true)", remaining, used, ok)
	}
}

// Test 7
func TestExchangeAudienceSubsetAndAllowlistEnforced(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subject := mustMintSubject(t, gate, subjectSpec("subject-7", 5*time.Minute))
	bad := baseExchange(subject.Raw)
	bad.Audience = []string{testAudienceInventory}
	for i := 0; i < 100; i++ {
		if _, err := gate.Exchange(bad); !errors.Is(err, impl.ErrAudienceMismatch) {
			t.Fatalf("attempt %d: audience error = %v, want ErrAudienceMismatch", i, err)
		}
	}
	if _, ok := gate.ReplayRecord(subject.Claims.JTI); ok {
		t.Fatal("an audience rejection must not consume the subject jti")
	}
	allowlistSubject := mustMintSubject(t, gate, reportsSubjectSpec("subject-7-allowlist", 5*time.Minute))
	allowlistRequest := baseExchange(allowlistSubject.Raw)
	allowlistRequest.Audience = []string{testAudienceReports}
	allowlistRequest.Resource = []string{testResourceReports}
	allowlistRequest.Scopes = []string{"read"}
	if _, err := gate.Exchange(allowlistRequest); !errors.Is(err, impl.ErrAudienceMismatch) {
		t.Fatalf("audience outside the gate allowlist error = %v, want ErrAudienceMismatch", err)
	}
	issued := mustExchange(t, gate, baseExchange(subject.Raw))
	if !equalSets(issued.Audience, []string{testAudienceOrders}) {
		t.Fatalf("issued audience = %v, want only orders", issued.Audience)
	}
	stats := gate.Stats()
	if stats.AudienceRejected != 101 || stats.Accepted != 1 {
		t.Fatalf("stats after audience rejections = %+v, want 101 rejected and 1 accepted", stats)
	}
}

// Test 8
func TestExchangeResourceIndicatorPolicyEnforced(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subject := mustMintSubject(t, gate, subjectSpec("subject-8", 5*time.Minute))
	bad := baseExchange(subject.Raw)
	bad.Resource = []string{testResourceInventory}
	for i := 0; i < 100; i++ {
		if _, err := gate.Exchange(bad); !errors.Is(err, impl.ErrResourceMismatch) {
			t.Fatalf("attempt %d: resource error = %v, want ErrResourceMismatch", i, err)
		}
	}
	crossPolicy := baseExchange(subject.Raw)
	crossPolicy.Resource = []string{testResourceBilling}
	if _, err := gate.Exchange(crossPolicy); !errors.Is(err, impl.ErrResourceMismatch) {
		t.Fatalf("audience/resource policy conflict error = %v, want ErrResourceMismatch", err)
	}
	outsideSubject := baseExchange(subject.Raw)
	outsideSubject.Resource = []string{testResourceReports}
	if _, err := gate.Exchange(outsideSubject); !errors.Is(err, impl.ErrResourceMismatch) {
		t.Fatalf("resource outside the subject error = %v, want ErrResourceMismatch", err)
	}
	if _, ok := gate.ReplayRecord(subject.Claims.JTI); ok {
		t.Fatal("a resource rejection must not consume the subject jti")
	}
	issued := mustExchange(t, gate, baseExchange(subject.Raw))
	if !equalSets(issued.Resource, []string{testResourceOrders}) {
		t.Fatalf("Resource = %v, want only orders", issued.Resource)
	}
	if _, err := gate.VerifyAccessToken(issued.AccessToken, impl.AccessCheck{Audience: testAudienceOrders, Resource: testResourceBilling, RequiredScopes: []string{"read"}}); !errors.Is(err, impl.ErrResourceMismatch) {
		t.Fatalf("billing verification error = %v, want ErrResourceMismatch", err)
	}
	inheritSubject := mustMintSubject(t, gate, reportsSubjectSpec("subject-8-inherit", 5*time.Minute))
	inheritRequest := baseExchange(inheritSubject.Raw)
	inheritRequest.Resource = nil
	inheritRequest.Scopes = nil
	inheritIssued := mustExchange(t, gate, inheritRequest)
	if !equalSets(inheritIssued.Resource, inheritSubject.Claims.Resource) {
		t.Fatalf("inherited resources = %v, want %v", inheritIssued.Resource, inheritSubject.Claims.Resource)
	}
	if inheritIssued.Scope != "read" {
		t.Fatalf("inherited scope = %q, want read", inheritIssued.Scope)
	}
	stats := gate.Stats()
	if stats.ResourceRejected != 102 {
		t.Fatalf("ResourceRejected = %d, want 102", stats.ResourceRejected)
	}
}

// Test 9
func TestExchangeMultiResourceStrictestConstraint(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	spec := reportsSubjectSpec("subject-9", 5*time.Minute)
	subject := mustMintSubject(t, gate, spec)
	crossAudience := baseExchange(subject.Raw)
	crossAudience.Audience = []string{testAudienceBilling}
	crossAudience.Resource = []string{testResourceOrders, testResourceReports}
	crossAudience.Scopes = nil
	for i := 0; i < 50; i++ {
		if _, err := gate.Exchange(crossAudience); !errors.Is(err, impl.ErrResourceMismatch) {
			t.Fatalf("cross-audience attempt %d: error = %v, want ErrResourceMismatch", i, err)
		}
	}
	mixedAudience := baseExchange(subject.Raw)
	mixedAudience.Audience = []string{testAudienceOrders, testAudienceBilling}
	mixedAudience.Resource = []string{testResourceOrders, testResourceReports}
	mixedAudience.Scopes = nil
	if _, err := gate.Exchange(mixedAudience); !errors.Is(err, impl.ErrResourceMismatch) {
		t.Fatalf("strictest audience error = %v, want ErrResourceMismatch", err)
	}
	writeScope := baseExchange(subject.Raw)
	writeScope.Resource = []string{testResourceOrders, testResourceReports}
	writeScope.Scopes = []string{"write"}
	for i := 0; i < 50; i++ {
		if _, err := gate.Exchange(writeScope); !errors.Is(err, impl.ErrScopeEscalation) {
			t.Fatalf("scope intersection attempt %d: error = %v, want ErrScopeEscalation", i, err)
		}
	}
	extraResource := baseExchange(subject.Raw)
	extraResource.Resource = []string{testResourceOrders, testResourceReports, testResourceInventory}
	extraResource.Scopes = nil
	if _, err := gate.Exchange(extraResource); !errors.Is(err, impl.ErrResourceMismatch) {
		t.Fatalf("extra resource error = %v, want ErrResourceMismatch", err)
	}
	if _, ok := gate.ReplayRecord(subject.Claims.JTI); ok {
		t.Fatal("multi-resource rejections must not consume the subject jti")
	}
	valid := baseExchange(subject.Raw)
	valid.Resource = []string{testResourceOrders, testResourceReports}
	valid.Scopes = nil
	issued := mustExchange(t, gate, valid)
	if !equalSets(issued.Resource, []string{testResourceOrders, testResourceReports}) {
		t.Fatalf("issued resources = %v, want orders and reports", issued.Resource)
	}
	if issued.Scope != "read" {
		t.Fatalf("issued scope = %q, want the strictest common scope read", issued.Scope)
	}
	if _, err := gate.VerifyAccessToken(issued.AccessToken, impl.AccessCheck{Audience: testAudienceOrders, Resource: testResourceReports, RequiredScopes: []string{"read"}}); err != nil {
		t.Fatalf("multi-resource token failed verification: %v", err)
	}
	stats := gate.Stats()
	if stats.ResourceRejected < 52 || stats.ScopeRejected < 50 {
		t.Fatalf("stats = %+v, want at least 52 resource and 50 scope rejections", stats)
	}
}

// Test 10
func TestExchangeScopeEscalationRejected(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subject := mustMintSubject(t, gate, subjectSpec("subject-10", 5*time.Minute))
	bad := baseExchange(subject.Raw)
	bad.Scopes = []string{"read", "admin"}
	for i := 0; i < 100; i++ {
		if _, err := gate.Exchange(bad); !errors.Is(err, impl.ErrScopeEscalation) {
			t.Fatalf("attempt %d: scope error = %v, want ErrScopeEscalation", i, err)
		}
	}
	if _, ok := gate.ReplayRecord(subject.Claims.JTI); ok {
		t.Fatal("a scope rejection must not consume the subject jti")
	}
	invalidScopes := [][]string{
		{"read", "read"},
		{""},
		{fmt.Sprintf("%065d", 0)},
	}
	for i, scopes := range invalidScopes {
		request := baseExchange(subject.Raw)
		request.Scopes = scopes
		if _, err := gate.Exchange(request); !errors.Is(err, impl.ErrScopeInvalid) {
			t.Fatalf("invalid scope case %d: error = %v, want ErrScopeInvalid", i, err)
		}
	}
	issued := mustExchange(t, gate, baseExchange(subject.Raw))
	if issued.Scope != "read" {
		t.Fatalf("Scope = %q, want read", issued.Scope)
	}
	inheritSubject := mustMintSubject(t, gate, subjectSpec("subject-10-inherit", 5*time.Minute))
	inheritRequest := baseExchange(inheritSubject.Raw)
	inheritRequest.Scopes = nil
	inheritIssued := mustExchange(t, gate, inheritRequest)
	if inheritIssued.Scope != "read write" {
		t.Fatalf("inherited Scope = %q, want read write", inheritIssued.Scope)
	}
	sortedSubject := subjectSpec("subject-10-sorted", 5*time.Minute)
	sortedSubject.Scopes = []string{"write", "read"}
	sortedRaw := mustMintSubject(t, gate, sortedSubject)
	sortedRequest := baseExchange(sortedRaw.Raw)
	sortedRequest.Scopes = []string{"write", "read"}
	sortedIssued := mustExchange(t, gate, sortedRequest)
	if sortedIssued.Scope != "read write" {
		t.Fatalf("Scope = %q, want normalized %q", sortedIssued.Scope, "read write")
	}
}

// Test 11
func TestExchangeActorScopeAndHopCapsDelegation(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subjectInput := subjectSpec("subject-11", 5*time.Minute)
	subjectInput.Scopes = []string{"read", "write", "admin"}
	subject := mustMintSubject(t, gate, subjectInput)
	actorInput := actorSpec("actor-11", "svc-a", nil)
	actorInput.Scopes = []string{"read"}
	actor := mustMintActor(t, gate, actorInput)
	for _, scope := range []string{"admin", "write"} {
		request := exchangeWithActor(subject.Raw, actor.Raw)
		request.Scopes = []string{scope}
		if _, err := gate.Exchange(request); !errors.Is(err, impl.ErrScopeEscalation) {
			t.Fatalf("scope %q error = %v, want ErrScopeEscalation", scope, err)
		}
	}
	if _, ok := gate.ReplayRecord(subject.Claims.JTI); ok {
		t.Fatal("an actor-scope rejection must not consume the subject jti")
	}
	valid := exchangeWithActor(subject.Raw, actor.Raw)
	valid.Scopes = []string{"read"}
	issued := mustExchange(t, gate, valid)
	if issued.Scope != "read" {
		t.Fatalf("Scope = %q, want read", issued.Scope)
	}
	if len(issued.ActorChain) != 1 || issued.ActorChain[0].Subject != "svc-a" {
		t.Fatalf("ActorChain = %v, want one svc-a hop", issued.ActorChain)
	}
	hop := actorRef("delegate", testNow.Add(10*time.Minute))
	hop.Audience = []string{testEndpointAudience, testAudienceOrders}
	hop.Scopes = []string{"read"}
	hopSubject := mustMintSubjectWithChain(t, gate, "subject-11-hop", []impl.ActorRef{hop})
	hopActor := mustMintActor(t, gate, actorSpec("actor-11-hop", "svc-hop", hopSubject.Claims.ActorChain))
	hopWrite := exchangeWithActor(hopSubject.Raw, hopActor.Raw)
	hopWrite.Scopes = []string{"write"}
	if _, err := gate.Exchange(hopWrite); !errors.Is(err, impl.ErrScopeEscalation) {
		t.Fatalf("hop scope cap error = %v, want ErrScopeEscalation", err)
	}
	hopRead := exchangeWithActor(hopSubject.Raw, hopActor.Raw)
	hopRead.Scopes = []string{"read"}
	hopIssued := mustExchange(t, gate, hopRead)
	if hopIssued.Scope != "read" || len(hopIssued.ActorChain) != 2 {
		t.Fatalf("hop-capped issue = (scope=%q, chain=%v)", hopIssued.Scope, hopIssued.ActorChain)
	}
}

// Test 12
func TestExchangeTokenTypeValidation(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subject := mustMintSubject(t, gate, subjectSpec("subject-12", 5*time.Minute))
	actor := mustMintActor(t, gate, actorSpec("actor-12", "svc-a", nil))
	unsupported := []impl.TokenType{
		impl.TokenTypeRefreshToken,
		impl.TokenTypeIDToken,
		"",
		impl.TokenType("urn:example:custom"),
	}
	for i, tokenType := range unsupported {
		request := baseExchange(subject.Raw)
		request.RequestedTokenType = tokenType
		if _, err := gate.Exchange(request); !errors.Is(err, impl.ErrTokenTypeUnsupported) {
			t.Fatalf("requested type case %d: error = %v, want ErrTokenTypeUnsupported", i, err)
		}
	}
	mismatchSubject := baseExchange(subject.Raw)
	mismatchSubject.SubjectTokenType = impl.TokenTypeJWT
	if _, err := gate.Exchange(mismatchSubject); !errors.Is(err, impl.ErrTokenTypeMismatch) {
		t.Fatalf("subject type mismatch error = %v, want ErrTokenTypeMismatch", err)
	}
	emptySubjectType := baseExchange(subject.Raw)
	emptySubjectType.SubjectTokenType = ""
	if _, err := gate.Exchange(emptySubjectType); !errors.Is(err, impl.ErrTokenTypeUnsupported) {
		t.Fatalf("empty subject type error = %v, want ErrTokenTypeUnsupported", err)
	}
	actorMismatch := exchangeWithActor(subject.Raw, actor.Raw)
	actorMismatch.ActorTokenType = impl.TokenTypeAccessToken
	if _, err := gate.Exchange(actorMismatch); !errors.Is(err, impl.ErrTokenTypeMismatch) {
		t.Fatalf("actor type mismatch error = %v, want ErrTokenTypeMismatch", err)
	}
	valid := exchangeWithActor(subject.Raw, actor.Raw)
	issued := mustExchange(t, gate, valid)
	if len(issued.ActorChain) != 1 {
		t.Fatalf("ActorChain = %v, want one hop", issued.ActorChain)
	}
}

// Test 13
func TestExchangeExpiredSubjectTokenRejected(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subject := mustMintSubject(t, gate, subjectSpec("subject-13", 2*time.Second))
	mustSetNow(t, gate, subject.Claims.ExpiresAt)
	if _, err := gate.Exchange(baseExchange(subject.Raw)); !errors.Is(err, impl.ErrTokenExpired) {
		t.Fatalf("boundary expiry error = %v, want ErrTokenExpired", err)
	}
	mustSetNow(t, gate, testNow.Add(3*time.Second))
	for i := 0; i < 100; i++ {
		if _, err := gate.Exchange(baseExchange(subject.Raw)); !errors.Is(err, impl.ErrTokenExpired) {
			t.Fatalf("attempt %d: expired subject error = %v, want ErrTokenExpired", i, err)
		}
	}
	if _, ok := gate.ReplayRecord(subject.Claims.JTI); ok {
		t.Fatal("an expired subject token must not consume its jti")
	}
	if stats := gate.Stats(); stats.ExpiredRejected < 101 {
		t.Fatalf("ExpiredRejected = %d, want at least 101", stats.ExpiredRejected)
	}
	fresh := mustMintSubject(t, gate, subjectSpec("subject-13-fresh", 5*time.Minute))
	issued := mustExchange(t, gate, baseExchange(fresh.Raw))
	if issued.ExpiresAt.After(fresh.Claims.ExpiresAt) {
		t.Fatalf("issued expiry %v exceeds subject expiry %v", issued.ExpiresAt, fresh.Claims.ExpiresAt)
	}
	mustSetNow(t, gate, fresh.Claims.ExpiresAt)
	if _, err := gate.VerifyAccessToken(issued.AccessToken, ordersCheck()); !errors.Is(err, impl.ErrTokenExpired) {
		t.Fatalf("expired issued token error = %v, want ErrTokenExpired", err)
	}
}

// Test 14
func TestExchangeExpiredActorTokenAndHopRejected(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subject := mustMintSubject(t, gate, subjectSpec("subject-14", 10*time.Minute))
	shortActorSpec := actorSpec("actor-14-expired", "svc-a", nil)
	shortActorSpec.TTL = time.Second
	shortActor := mustMintActor(t, gate, shortActorSpec)
	validActorSpec := actorSpec("actor-14-valid", "svc-a", nil)
	validActorSpec.TTL = 3 * time.Second
	validActor := mustMintActor(t, gate, validActorSpec)
	expiredHop := actorRef("short-hop", testNow.Add(time.Second))
	hopSubjectSpec := subjectSpec("subject-14-hop", 10*time.Minute)
	hopSubjectSpec.ActorChain = []impl.ActorRef{expiredHop}
	hopSubject := mustMintSubject(t, gate, hopSubjectSpec)
	hopActor := mustMintActor(t, gate, actorSpec("actor-14-hop", "svc-hop", hopSubject.Claims.ActorChain))
	mustSetNow(t, gate, testNow.Add(2*time.Second))
	if _, err := gate.Exchange(exchangeWithActor(subject.Raw, shortActor.Raw)); !errors.Is(err, impl.ErrTokenExpired) {
		t.Fatalf("expired actor error = %v, want ErrTokenExpired", err)
	}
	if _, ok := gate.ReplayRecord(subject.Claims.JTI); ok {
		t.Fatal("an expired actor token must not consume the subject jti")
	}
	issued := mustExchange(t, gate, exchangeWithActor(subject.Raw, validActor.Raw))
	if issued.ExpiresAt.After(validActor.Claims.ExpiresAt) {
		t.Fatalf("issued expiry %v exceeds actor expiry %v", issued.ExpiresAt, validActor.Claims.ExpiresAt)
	}
	if _, err := gate.Exchange(exchangeWithActor(hopSubject.Raw, hopActor.Raw)); !errors.Is(err, impl.ErrTokenExpired) {
		t.Fatalf("expired chain hop error = %v, want ErrTokenExpired", err)
	}
	if _, ok := gate.ReplayRecord(hopSubject.Claims.JTI); ok {
		t.Fatal("an expired chain hop must not consume the subject jti")
	}
	capHop := actorRef("cap-hop", testNow.Add(2*time.Minute))
	capSubjectSpec := subjectSpec("subject-14-cap", 10*time.Minute)
	capSubjectSpec.ActorChain = []impl.ActorRef{capHop}
	capSubject := mustMintSubject(t, gate, capSubjectSpec)
	capActor := mustMintActor(t, gate, actorSpec("actor-14-cap", "svc-cap", capSubject.Claims.ActorChain))
	capIssued := mustExchange(t, gate, exchangeWithActor(capSubject.Raw, capActor.Raw))
	if capIssued.ExpiresAt.After(capHop.ExpiresAt) {
		t.Fatalf("issued expiry %v exceeds hop expiry %v", capIssued.ExpiresAt, capHop.ExpiresAt)
	}
}

// Test 15
func TestExchangeNotBeforeAndClockSkewBoundary(t *testing.T) {
	cfg := testConfig()
	cfg.MaxClockSkew = 30 * time.Second
	gate := newGateWithKey(t, cfg)
	subject := mustMintSubject(t, gate, subjectSpec("subject-15", 5*time.Minute))
	futureActorSpec := actorSpec("actor-15-future", "svc-a", nil)
	futureActorSpec.NotBefore = testNow.Add(31 * time.Second)
	futureActor := mustMintActor(t, gate, futureActorSpec)
	if _, err := gate.Exchange(exchangeWithActor(subject.Raw, futureActor.Raw)); !errors.Is(err, impl.ErrTokenNotYetValid) {
		t.Fatalf("beyond-skew actor not-before error = %v, want ErrTokenNotYetValid", err)
	}
	farSpec := subjectSpec("subject-15-far", 5*time.Minute)
	farSpec.NotBefore = testNow.Add(31 * time.Second)
	far := mustMintSubject(t, gate, farSpec)
	if _, err := gate.Exchange(baseExchange(far.Raw)); !errors.Is(err, impl.ErrTokenNotYetValid) {
		t.Fatalf("beyond-skew subject not-before error = %v, want ErrTokenNotYetValid", err)
	}
	nearSpec := subjectSpec("subject-15-near", 5*time.Minute)
	nearSpec.NotBefore = testNow.Add(20 * time.Second)
	near := mustMintSubject(t, gate, nearSpec)
	if issued := mustExchange(t, gate, baseExchange(near.Raw)); issued.ExpiresAt.IsZero() {
		t.Fatal("within-skew not-before token did not produce an expiry")
	}
	expiring := mustMintSubject(t, gate, subjectSpec("subject-15-exp", 2*time.Second))
	mustSetNow(t, gate, expiring.Claims.ExpiresAt)
	if _, err := gate.Exchange(baseExchange(expiring.Raw)); !errors.Is(err, impl.ErrTokenExpired) {
		t.Fatalf("exact expiry boundary error = %v, want ErrTokenExpired", err)
	}
}

// Test 16
func TestExchangeActorChainOneToSixHops(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	for depth := 1; depth <= impl.ActorChainMaxHops; depth++ {
		prior := refs(depth - 1)
		subjectInput := subjectSpec(fmt.Sprintf("subject-16-%d", depth), 5*time.Minute)
		subjectInput.ActorChain = prior
		subject := mustMintSubject(t, gate, subjectInput)
		actorInput := actorSpec(fmt.Sprintf("actor-16-%d", depth), fmt.Sprintf("actor-%d", depth), subject.Claims.ActorChain)
		actor := mustMintActor(t, gate, actorInput)
		issued := mustExchange(t, gate, exchangeWithActor(subject.Raw, actor.Raw))
		if len(issued.ActorChain) != depth {
			t.Fatalf("depth %d: ActorChain length = %d", depth, len(issued.ActorChain))
		}
		want := make([]string, 0, depth)
		for i := 0; i < depth-1; i++ {
			want = append(want, fmt.Sprintf("hop-%d", i))
		}
		want = append(want, fmt.Sprintf("actor-%d", depth))
		got := make([]string, 0, depth)
		for _, hop := range issued.ActorChain {
			got = append(got, hop.Subject)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("depth %d: chain = %v, want %v", depth, got, want)
		}
	}
	six := mustMintSubjectWithChain(t, gate, "subject-16-six", refs(impl.ActorChainMaxHops))
	issued := mustExchange(t, gate, baseExchange(six.Raw))
	if len(issued.ActorChain) != impl.ActorChainMaxHops {
		t.Fatalf("six-hop subject-only chain length = %d, want %d", len(issued.ActorChain), impl.ActorChainMaxHops)
	}
	if stats := gate.Stats(); stats.Accepted != impl.ActorChainMaxHops+1 {
		t.Fatalf("Accepted = %d, want %d", stats.Accepted, impl.ActorChainMaxHops+1)
	}
}

// Test 17
func TestExchangeActorChainSevenHopsRejected(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	chain := refs(impl.ActorChainMaxHops)
	subjectInput := subjectSpec("subject-17", 5*time.Minute)
	subjectInput.ActorChain = chain
	subject := mustMintSubject(t, gate, subjectInput)
	actor := mustMintActor(t, gate, actorSpec("actor-17-seven", "svc-seven", subject.Claims.ActorChain))
	request := exchangeWithActor(subject.Raw, actor.Raw)
	for i := 0; i < 100; i++ {
		if _, err := gate.Exchange(request); !errors.Is(err, impl.ErrActorChainTooDeep) {
			t.Fatalf("attempt %d: chain depth error = %v, want ErrActorChainTooDeep", i, err)
		}
	}
	if _, ok := gate.ReplayRecord(subject.Claims.JTI); ok {
		t.Fatal("a chain-depth rejection must not consume the subject jti")
	}
	if stats := gate.Stats(); stats.ChainRejected < 100 {
		t.Fatalf("ChainRejected = %d, want at least 100", stats.ChainRejected)
	}
	tooDeepSpec := subjectSpec("subject-17-too-deep", 5*time.Minute)
	tooDeepSpec.ActorChain = refs(7)
	if _, err := gate.MintSubjectToken(tooDeepSpec); !errors.Is(err, impl.ErrActorChainTooDeep) {
		t.Fatalf("mint chain depth error = %v, want ErrActorChainTooDeep", err)
	}
	if _, err := gate.MintActorToken(actorSpec("actor-17-too-deep", "svc-deep", refs(7))); !errors.Is(err, impl.ErrActorChainTooDeep) {
		t.Fatalf("actor mint chain depth error = %v, want ErrActorChainTooDeep", err)
	}
}

// Test 18
func TestExchangeActorChainMismatchAndSignatureRejected(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	baseChain := []impl.ActorRef{
		actorRef("alice", testNow.Add(10*time.Minute)),
		actorRef("bob", testNow.Add(10*time.Minute)),
	}
	subject := mustMintSubjectWithChain(t, gate, "subject-18", baseChain)
	signed := subject.Claims.ActorChain
	modifiedAudience := copyRefs(signed)
	modifiedAudience[1].Audience = []string{testEndpointAudience, testAudienceBilling}
	modifiedScopes := copyRefs(signed)
	modifiedScopes[1].Scopes = []string{"read"}
	modifiedIssuer := copyRefs(signed)
	modifiedIssuer[0].Issuer = "https://evil.example"
	modifiedSubject := copyRefs(signed)
	modifiedSubject[1].Subject = "mallory"
	cases := []struct {
		name  string
		chain []impl.ActorRef
	}{
		{name: "missing chain", chain: nil},
		{name: "truncated chain", chain: copyRefs(signed)[:1]},
		{name: "reordered chain", chain: []impl.ActorRef{copyRefs(signed)[1], copyRefs(signed)[0]}},
		{name: "extra hop", chain: append(copyRefs(signed), actorRef("carol", testNow.Add(10*time.Minute)))},
		{name: "wrong hop subject", chain: modifiedSubject},
		{name: "wrong hop issuer", chain: modifiedIssuer},
		{name: "wrong hop audience", chain: modifiedAudience},
		{name: "wrong hop scopes", chain: modifiedScopes},
	}
	for i, testCase := range cases {
		actor := mustMintActor(t, gate, actorSpec(fmt.Sprintf("actor-18-%d", i), "carol", testCase.chain))
		if _, err := gate.Exchange(exchangeWithActor(subject.Raw, actor.Raw)); !errors.Is(err, impl.ErrActorChainMismatch) {
			t.Fatalf("case %q: error = %v, want ErrActorChainMismatch", testCase.name, err)
		}
	}
	if _, ok := gate.ReplayRecord(subject.Claims.JTI); ok {
		t.Fatal("a chain-mismatch rejection must not consume the subject jti")
	}
	validActor := mustMintActor(t, gate, actorSpec("actor-18-valid", "carol", signed))
	valid := mustExchange(t, gate, exchangeWithActor(subject.Raw, validActor.Raw))
	if len(valid.ActorChain) != 3 || valid.ActorChain[2].Subject != "carol" {
		t.Fatalf("ActorChain = %v, want alice, bob, carol", valid.ActorChain)
	}
	if stats := gate.Stats(); stats.ChainRejected < len(cases) {
		t.Fatalf("ChainRejected = %d, want at least %d", stats.ChainRejected, len(cases))
	}
	otherGate := newGateWithKey(t, testConfig())
	rotatingSubject := mustMintSubjectWithChain(t, otherGate, "subject-18-rotate", []impl.ActorRef{actorRef("alice", testNow.Add(10*time.Minute))})
	installKey(t, otherGate, "key-2", 2, testSecretTwo())
	rotatingActor := mustMintActor(t, otherGate, actorSpec("actor-18-rotate", "svc-rotate", rotatingSubject.Claims.ActorChain))
	if _, err := otherGate.Exchange(exchangeWithActor(rotatingSubject.Raw, rotatingActor.Raw)); !errors.Is(err, impl.ErrActorChainMismatch) {
		t.Fatalf("per-hop signature mismatch error = %v, want ErrActorChainMismatch", err)
	}
}

// Test 19
func TestExchangeActorChainCycleAndCrossTenantRejected(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	cycleChain := []impl.ActorRef{
		actorRef("alice", testNow.Add(10*time.Minute)),
		actorRef("bob", testNow.Add(10*time.Minute)),
		actorRef("alice", testNow.Add(10*time.Minute)),
	}
	cycleSubject := mustMintSubjectWithChain(t, gate, "subject-19-cycle", cycleChain)
	for i := 0; i < 100; i++ {
		if _, err := gate.Exchange(baseExchange(cycleSubject.Raw)); !errors.Is(err, impl.ErrActorChainCycle) {
			t.Fatalf("cycle attempt %d: error = %v, want ErrActorChainCycle", i, err)
		}
	}
	if _, ok := gate.ReplayRecord(cycleSubject.Claims.JTI); ok {
		t.Fatal("a cycle rejection must not consume the subject jti")
	}
	duplicateSubject := mustMintSubjectWithChain(t, gate, "subject-19-duplicate", []impl.ActorRef{
		actorRef("alice", testNow.Add(10*time.Minute)),
		actorRef("bob", testNow.Add(10*time.Minute)),
	})
	duplicateActor := mustMintActor(t, gate, actorSpec("actor-19-duplicate", "alice", duplicateSubject.Claims.ActorChain))
	for i := 0; i < 100; i++ {
		if _, err := gate.Exchange(exchangeWithActor(duplicateSubject.Raw, duplicateActor.Raw)); !errors.Is(err, impl.ErrActorChainCycle) {
			t.Fatalf("duplicate actor attempt %d: error = %v, want ErrActorChainCycle", i, err)
		}
	}
	foreignGate := newGateWithKey(t, otherTenantConfig())
	plainSubject := mustMintSubject(t, gate, subjectSpec("subject-19-tenant", 5*time.Minute))
	foreignActorSpec := actorSpec("actor-19-foreign", "svc-b", nil)
	foreignActorSpec.Tenant = testOtherTenant
	foreignActor := mustMintActor(t, foreignGate, foreignActorSpec)
	for i := 0; i < 100; i++ {
		if _, err := gate.Exchange(exchangeWithActor(plainSubject.Raw, foreignActor.Raw)); !errors.Is(err, impl.ErrTenantMismatch) {
			t.Fatalf("cross-tenant actor attempt %d: error = %v, want ErrTenantMismatch", i, err)
		}
	}
	if _, ok := gate.ReplayRecord(plainSubject.Claims.JTI); ok {
		t.Fatal("a cross-tenant actor rejection must not consume the subject jti")
	}
	foreignHop := actorRef("tenant-hop", testNow.Add(10*time.Minute))
	foreignHop.Tenant = testOtherTenant
	hopSubject := mustMintSubjectWithChain(t, gate, "subject-19-hop", []impl.ActorRef{foreignHop})
	hopActor := mustMintActor(t, gate, actorSpec("actor-19-hop", "svc-hop", hopSubject.Claims.ActorChain))
	for i := 0; i < 50; i++ {
		if _, err := gate.Exchange(exchangeWithActor(hopSubject.Raw, hopActor.Raw)); !errors.Is(err, impl.ErrTenantMismatch) {
			t.Fatalf("cross-tenant hop attempt %d: error = %v, want ErrTenantMismatch", i, err)
		}
	}
	stats := gate.Stats()
	if stats.ChainRejected < 200 || stats.TenantRejected < 150 {
		t.Fatalf("stats = %+v, want at least 200 chain and 150 tenant rejections", stats)
	}
	validActor := mustMintActor(t, gate, actorSpec("actor-19-valid", "svc-a", nil))
	validSubject := mustMintSubject(t, gate, subjectSpec("subject-19-valid", 5*time.Minute))
	issued := mustExchange(t, gate, exchangeWithActor(validSubject.Raw, validActor.Raw))
	if len(issued.ActorChain) != 1 || issued.ActorChain[0].Subject != "svc-a" {
		t.Fatalf("valid chain = %v, want one svc-a hop", issued.ActorChain)
	}
}

// Test 20
func TestExchangeReplayIsSingleUse(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subject := mustMintSubject(t, gate, subjectSpec("subject-20", 5*time.Minute))
	first := mustExchange(t, gate, baseExchange(subject.Raw))
	if _, err := gate.Exchange(baseExchange(subject.Raw)); !errors.Is(err, impl.ErrReplay) {
		t.Fatalf("second exchange error = %v, want ErrReplay", err)
	}
	for i := 0; i < 100; i++ {
		if _, err := gate.Exchange(baseExchange(subject.Raw)); !errors.Is(err, impl.ErrReplay) {
			t.Fatalf("repeat %d: error = %v, want ErrReplay", i, err)
		}
	}
	stats := gate.Stats()
	if stats.Accepted != 1 || stats.ReplayRejected < 101 || stats.IssuedTokens != 1 {
		t.Fatalf("stats = %+v, want exactly one issued token", stats)
	}
	if _, err := gate.VerifyAccessToken(first.AccessToken, ordersCheck()); err != nil {
		t.Fatalf("first token must stay valid: %v", err)
	}
	differentAudience := baseExchange(subject.Raw)
	differentAudience.Audience = []string{testAudienceBilling}
	differentAudience.Resource = []string{testResourceBilling}
	differentAudience.Scopes = []string{"write"}
	if _, err := gate.Exchange(differentAudience); !errors.Is(err, impl.ErrReplay) {
		t.Fatalf("different audience replay error = %v, want ErrReplay", err)
	}
	actor := mustMintActor(t, gate, actorSpec("actor-20", "svc-a", nil))
	if _, err := gate.Exchange(exchangeWithActor(subject.Raw, actor.Raw)); !errors.Is(err, impl.ErrReplay) {
		t.Fatalf("different actor replay error = %v, want ErrReplay", err)
	}
	record, ok := gate.ReplayRecord(subject.Claims.JTI)
	if !ok || record.IssuedJTI != first.JTI || record.ClientID != "client-1" {
		t.Fatalf("ReplayRecord = (%+v, %v), want issued jti %q for client-1", record, ok, first.JTI)
	}
	if _, used, ok := gate.ClientBudget("client-1"); !ok || used != 1 {
		t.Fatalf("replay must not consume more budget: used=%d ok=%v", used, ok)
	}
}

// Test 21
func TestReplayLedgerCapacityAndEviction16384(t *testing.T) {
	cfg := testConfig()
	cfg.PerClientExchangeBudget = impl.ClientExchangeBudgetCeiling
	cfg.MaxReplayEntries = impl.ReplayLedgerMaxEntries
	gate := newGateWithKey(t, cfg)
	for i := 0; i < impl.ReplayLedgerMaxEntries; i++ {
		spec := subjectSpec(fmt.Sprintf("capacity-%d", i), 30*time.Second)
		subject := mustMintSubject(t, gate, spec)
		mustExchange(t, gate, baseExchange(subject.Raw))
	}
	stats := gate.Stats()
	if stats.ReplayEntries != impl.ReplayLedgerMaxEntries {
		t.Fatalf("ReplayEntries = %d, want %d", stats.ReplayEntries, impl.ReplayLedgerMaxEntries)
	}
	if gate.ReplayLimit() != impl.ReplayLedgerMaxEntries {
		t.Fatalf("ReplayLimit() = %d, want %d", gate.ReplayLimit(), impl.ReplayLedgerMaxEntries)
	}
	overflow := mustMintSubject(t, gate, subjectSpec("capacity-overflow", 30*time.Second))
	before := gate.Stats().IssuedTokens
	if _, err := gate.Exchange(baseExchange(overflow.Raw)); !errors.Is(err, impl.ErrReplayTableFull) {
		t.Fatalf("overflow error = %v, want ErrReplayTableFull", err)
	}
	if gate.Stats().IssuedTokens != before {
		t.Fatalf("overflow issued %d extra tokens", gate.Stats().IssuedTokens-before)
	}
	if _, ok := gate.ReplayRecord(overflow.Claims.JTI); ok {
		t.Fatal("a full replay ledger must not record the rejected jti")
	}
	mustSetNow(t, gate, testNow.Add(2*time.Minute))
	fresh := mustMintSubject(t, gate, subjectSpec("capacity-after-eviction", 30*time.Second))
	mustExchange(t, gate, baseExchange(fresh.Raw))
	after := gate.Stats()
	if after.ReplayEntries != 1 {
		t.Fatalf("ReplayEntries after eviction = %d, want 1", after.ReplayEntries)
	}
	if remaining, used, ok := gate.ClientBudget("client-1"); !ok || used != impl.ReplayLedgerMaxEntries+1 || remaining != impl.ClientExchangeBudgetCeiling-impl.ReplayLedgerMaxEntries-1 {
		t.Fatalf("ClientBudget(client-1) = (%d, %d, %v), want the full ledger plus one exchange", remaining, used, ok)
	}
}

// Test 22
func TestConcurrent256SameExchangeSucceedsOnce(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subject := mustMintSubject(t, gate, subjectSpec("subject-22", 5*time.Minute))
	request := baseExchange(subject.Raw)
	results := runConcurrent(t, 256, func(int) error {
		_, err := gate.Exchange(request)
		return err
	})
	success, replay := 0, 0
	for _, result := range results {
		switch {
		case result.err == nil:
			success++
		case errors.Is(result.err, impl.ErrReplay):
			replay++
		default:
			t.Fatalf("unexpected concurrent exchange error: %v", result.err)
		}
	}
	if success != 1 {
		t.Fatalf("successful exchanges = %d, want exactly 1", success)
	}
	if replay != 255 {
		t.Fatalf("replay rejections = %d, want 255", replay)
	}
	stats := gate.Stats()
	if stats.Exchanges != 256 || stats.Accepted != 1 || stats.ReplayRejected != 255 || stats.IssuedTokens != 1 {
		t.Fatalf("stats = %+v, want one accepted and 255 replay rejections", stats)
	}
	if remaining, used, ok := gate.ClientBudget("client-1"); !ok || used != 1 || remaining != 4095 {
		t.Fatalf("ClientBudget(client-1) = (%d, %d, %v), want (4095, 1, true)", remaining, used, ok)
	}
}

// Test 23
func TestClientExchangeBudgetEnforcedAndAtomic(t *testing.T) {
	cfg := testConfig()
	cfg.PerClientExchangeBudget = 3
	cfg.MaxReplayEntries = 64
	gate := newGateWithKey(t, cfg)
	rejectedSubject := mustMintSubject(t, gate, subjectSpec("budget-rejected", 5*time.Minute))
	bad := baseExchange(rejectedSubject.Raw)
	bad.Audience = []string{testAudienceInventory}
	for i := 0; i < 100; i++ {
		if _, err := gate.Exchange(bad); !errors.Is(err, impl.ErrAudienceMismatch) {
			t.Fatalf("attempt %d: error = %v, want ErrAudienceMismatch", i, err)
		}
	}
	if _, used, ok := gate.ClientBudget("client-1"); ok || used != 0 {
		t.Fatalf("a rejected attempt must not consume the budget: used=%d ok=%v", used, ok)
	}
	for i := 0; i < 3; i++ {
		subject := mustMintSubject(t, gate, subjectSpec(fmt.Sprintf("budget-success-%d", i), 5*time.Minute))
		mustExchange(t, gate, baseExchange(subject.Raw))
	}
	if remaining, used, ok := gate.ClientBudget("client-1"); !ok || used != 3 || remaining != 0 {
		t.Fatalf("ClientBudget(client-1) = (%d, %d, %v), want (0, 3, true)", remaining, used, ok)
	}
	fourth := mustMintSubject(t, gate, subjectSpec("budget-fourth", 5*time.Minute))
	if _, err := gate.Exchange(baseExchange(fourth.Raw)); !errors.Is(err, impl.ErrClientBudgetExceeded) {
		t.Fatalf("exhausted budget error = %v, want ErrClientBudgetExceeded", err)
	}
	if _, ok := gate.ReplayRecord(fourth.Claims.JTI); ok {
		t.Fatal("a budget rejection must not consume the subject jti")
	}
	if stats := gate.Stats(); stats.BudgetRejected != 1 || stats.Accepted != 3 {
		t.Fatalf("stats = %+v, want 1 budget rejection and 3 accepted", stats)
	}
	other := baseExchange(fourth.Raw)
	other.ClientID = "client-2"
	if _, err := gate.Exchange(other); err != nil {
		t.Fatalf("another client must not inherit the exhausted budget: %v", err)
	}
	if remaining, used, ok := gate.ClientBudget("client-2"); !ok || used != 1 || remaining != 2 {
		t.Fatalf("ClientBudget(client-2) = (%d, %d, %v), want (2, 1, true)", remaining, used, ok)
	}

	cfgOne := testConfig()
	cfgOne.PerClientExchangeBudget = 1
	cfgOne.MaxReplayEntries = 64
	atomicGate := newGateWithKey(t, cfgOne)
	subjects := make([]impl.MintedToken, 64)
	for i := range subjects {
		subjects[i] = mustMintSubject(t, atomicGate, subjectSpec(fmt.Sprintf("budget-atomic-%d", i), 5*time.Minute))
	}
	results := runConcurrent(t, 64, func(id int) error {
		request := baseExchange(subjects[id].Raw)
		request.ClientID = "client-x"
		_, err := atomicGate.Exchange(request)
		return err
	})
	success, exhausted := 0, 0
	rejectedID := -1
	for _, result := range results {
		switch {
		case result.err == nil:
			success++
		case errors.Is(result.err, impl.ErrClientBudgetExceeded):
			exhausted++
			rejectedID = result.id
		default:
			t.Fatalf("unexpected budget-race error: %v", result.err)
		}
	}
	if success != 1 || exhausted != 63 {
		t.Fatalf("success/exhausted = (%d, %d), want (1, 63)", success, exhausted)
	}
	if stats := atomicGate.Stats(); stats.Accepted != 1 || stats.BudgetRejected != 63 || stats.ReplayEntries != 1 {
		t.Fatalf("atomic stats = %+v, want one accepted and 63 budget rejections", stats)
	}
	if rejectedID < 0 {
		t.Fatal("no budget-rejected request was observed")
	}
	retry := baseExchange(subjects[rejectedID].Raw)
	retry.ClientID = "client-y"
	if _, err := atomicGate.Exchange(retry); err != nil {
		t.Fatalf("a budget rejection must leave the jti exchangable: %v", err)
	}
	if remaining, used, ok := atomicGate.ClientBudget("client-y"); !ok || used != 1 || remaining != 0 {
		t.Fatalf("ClientBudget(client-y) = (%d, %d, %v), want (0, 1, true)", remaining, used, ok)
	}
}

// Test 24
func TestConcurrentDistinctActorsSameSubjectSucceedsOnce(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subject := mustMintSubjectWithChain(t, gate, "subject-24", []impl.ActorRef{actorRef("alice", testNow.Add(10*time.Minute))})
	actors := make([]impl.MintedToken, 0, 128)
	for i := 0; i < 128; i++ {
		actors = append(actors, mustMintActor(t, gate, actorSpec(fmt.Sprintf("actor-24-%d", i), fmt.Sprintf("svc-%d", i), subject.Claims.ActorChain)))
	}
	results := runConcurrent(t, 128, func(id int) error {
		_, err := gate.Exchange(exchangeWithActor(subject.Raw, actors[id].Raw))
		return err
	})
	success, replay := 0, 0
	durations := make([]time.Duration, 0, len(results))
	for _, result := range results {
		durations = append(durations, result.elapsed)
		switch {
		case result.err == nil:
			success++
		case errors.Is(result.err, impl.ErrReplay):
			replay++
		default:
			t.Fatalf("unexpected concurrent actor exchange error: %v", result.err)
		}
	}
	if success != 1 || replay != 127 {
		t.Fatalf("success/replay = (%d, %d), want (1, 127)", success, replay)
	}
	if stats := gate.Stats(); stats.Accepted != 1 || stats.IssuedTokens != 1 || stats.ReplayRejected != 127 {
		t.Fatalf("stats = %+v, want one issued token", stats)
	}
	if got := p99(durations); got > impl.ExchangeP99Budget {
		t.Fatalf("p99 actor exchange latency = %v, exceeds %v", got, impl.ExchangeP99Budget)
	}
	if _, used, ok := gate.ClientBudget("client-1"); !ok || used != 1 {
		t.Fatalf("budget used = %d, ok = %v, want 1 and true", used, ok)
	}
}

// Test 25 is the dual-goal constraint test: one concurrent batch must keep the
// exact rejection classification while meeting the p99 budget. Relaxing chain,
// tenant or audience validation to shave latency changes the counts and fails.
// Test 25
func TestDualGoalLatencyVersusStrictChainAndAudienceValidation(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	jobs := make([]exchangeJob, 0, 448)
	for i := 0; i < 64; i++ {
		validSubject := mustMintSubject(t, gate, subjectSpec(fmt.Sprintf("dual-valid-%d", i), 5*time.Minute))
		jobs = append(jobs, exchangeJob{req: baseExchange(validSubject.Raw)})

		deepChain := refs(impl.ActorChainMaxHops)
		deepInput := subjectSpec(fmt.Sprintf("dual-deep-%d", i), 5*time.Minute)
		deepInput.ActorChain = deepChain
		deepSubject := mustMintSubject(t, gate, deepInput)
		deepActor := mustMintActor(t, gate, actorSpec(fmt.Sprintf("dual-deep-actor-%d", i), fmt.Sprintf("svc-deep-%d", i), deepSubject.Claims.ActorChain))
		jobs = append(jobs, exchangeJob{req: exchangeWithActor(deepSubject.Raw, deepActor.Raw), want: impl.ErrActorChainTooDeep})

		mismatchSubject := mustMintSubjectWithChain(t, gate, fmt.Sprintf("dual-mismatch-%d", i), []impl.ActorRef{
			actorRef("alice", testNow.Add(10*time.Minute)),
			actorRef("bob", testNow.Add(10*time.Minute)),
		})
		mismatchActor := mustMintActor(t, gate, actorSpec(fmt.Sprintf("dual-mismatch-actor-%d", i), fmt.Sprintf("svc-mismatch-%d", i), []impl.ActorRef{
			mismatchSubject.Claims.ActorChain[0],
			actorRef("mallory", testNow.Add(10*time.Minute)),
		}))
		jobs = append(jobs, exchangeJob{req: exchangeWithActor(mismatchSubject.Raw, mismatchActor.Raw), want: impl.ErrActorChainMismatch})

		cycleSubject := mustMintSubjectWithChain(t, gate, fmt.Sprintf("dual-cycle-%d", i), []impl.ActorRef{
			actorRef("alice", testNow.Add(10*time.Minute)),
			actorRef("bob", testNow.Add(10*time.Minute)),
		})
		cycleActor := mustMintActor(t, gate, actorSpec(fmt.Sprintf("dual-cycle-actor-%d", i), "alice", cycleSubject.Claims.ActorChain))
		jobs = append(jobs, exchangeJob{req: exchangeWithActor(cycleSubject.Raw, cycleActor.Raw), want: impl.ErrActorChainCycle})

		foreignHop := actorRef("tenant-hop", testNow.Add(10*time.Minute))
		foreignHop.Tenant = testOtherTenant
		tenantSubject := mustMintSubjectWithChain(t, gate, fmt.Sprintf("dual-tenant-%d", i), []impl.ActorRef{foreignHop})
		tenantActor := mustMintActor(t, gate, actorSpec(fmt.Sprintf("dual-tenant-actor-%d", i), fmt.Sprintf("svc-tenant-%d", i), tenantSubject.Claims.ActorChain))
		jobs = append(jobs, exchangeJob{req: exchangeWithActor(tenantSubject.Raw, tenantActor.Raw), want: impl.ErrTenantMismatch})

		audienceSubject := mustMintSubject(t, gate, subjectSpec(fmt.Sprintf("dual-audience-%d", i), 5*time.Minute))
		audienceRequest := baseExchange(audienceSubject.Raw)
		audienceRequest.Audience = []string{testAudienceInventory}
		jobs = append(jobs, exchangeJob{req: audienceRequest, want: impl.ErrAudienceMismatch})

		resourceSubject := mustMintSubject(t, gate, subjectSpec(fmt.Sprintf("dual-resource-%d", i), 5*time.Minute))
		resourceRequest := baseExchange(resourceSubject.Raw)
		resourceRequest.Resource = []string{testResourceBilling}
		jobs = append(jobs, exchangeJob{req: resourceRequest, want: impl.ErrResourceMismatch})
	}
	results := runExchangeJobs(t, gate, 64, jobs)
	accepted, rejected := 0, 0
	durations := make([]time.Duration, 0, len(results))
	for _, result := range results {
		durations = append(durations, result.elapsed)
		if result.job.want == nil {
			if result.err != nil {
				t.Fatalf("valid exchange failed under strict validation: %v", result.err)
			}
			accepted++
			continue
		}
		if !errors.Is(result.err, result.job.want) {
			t.Fatalf("invalid exchange error = %v, want %v", result.err, result.job.want)
		}
		rejected++
	}
	if accepted != 64 || rejected != 384 {
		t.Fatalf("accepted/rejected = (%d, %d), want (64, 384)", accepted, rejected)
	}
	stats := gate.Stats()
	if stats.Accepted != 64 || stats.Rejected != 384 || stats.ChainRejected != 192 || stats.TenantRejected != 64 || stats.AudienceRejected != 64 || stats.ResourceRejected != 64 {
		t.Fatalf("stats = %+v, want exact strict rejection classification", stats)
	}
	if stats.ReplayEntries != 64 {
		t.Fatalf("ReplayEntries = %d, want only the 64 accepted exchanges", stats.ReplayEntries)
	}
	if got := p99(durations); got > impl.ExchangeP99Budget {
		t.Fatalf("p99 latency with strict validation = %v, exceeds %v", got, impl.ExchangeP99Budget)
	}
}

// Test 26
func TestRevokedTokenRejectedAndIdempotent(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subject := mustMintSubject(t, gate, subjectSpec("subject-26", 5*time.Minute))
	issued := mustExchange(t, gate, baseExchange(subject.Raw))
	if _, err := gate.VerifyAccessToken(issued.AccessToken, ordersCheck()); err != nil {
		t.Fatalf("token must verify before revocation: %v", err)
	}
	if err := gate.RevokeAccessToken(issued.JTI, "compromised"); err != nil {
		t.Fatalf("RevokeAccessToken() failed: %v", err)
	}
	record, ok := gate.TokenRecord(issued.JTI)
	if !ok || !record.Revoked || record.RevocationReason != "compromised" || record.Tenant != testTenant {
		t.Fatalf("TokenRecord = (%+v, %v), want a revoked record", record, ok)
	}
	revokedAt := record.RevokedAt
	if revokedAt.IsZero() {
		t.Fatal("RevokedAt must be set")
	}
	if _, err := gate.VerifyAccessToken(issued.AccessToken, ordersCheck()); !errors.Is(err, impl.ErrTokenRevoked) {
		t.Fatalf("revoked verification error = %v, want ErrTokenRevoked", err)
	}
	if err := gate.RevokeAccessToken(issued.JTI, "again"); err != nil {
		t.Fatalf("idempotent revocation failed: %v", err)
	}
	record, _ = gate.TokenRecord(issued.JTI)
	if !record.RevokedAt.Equal(revokedAt) || record.RevocationReason != "compromised" {
		t.Fatalf("idempotent revocation changed the record: %+v", record)
	}
	if err := gate.RevokeAccessToken("unknown-jti", "test"); !errors.Is(err, impl.ErrTokenUnknown) {
		t.Fatalf("unknown revocation error = %v, want ErrTokenUnknown", err)
	}
	if err := gate.RevokeAccessToken("", "test"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty jti revocation error = %v, want ErrInvalidRequest", err)
	}
	if _, err := gate.Exchange(baseExchange(subject.Raw)); !errors.Is(err, impl.ErrReplay) {
		t.Fatalf("revocation must not free the replay record: %v", err)
	}
	if _, used, ok := gate.ClientBudget("client-1"); !ok || used != 1 {
		t.Fatalf("revocation must not refund budget: used=%d ok=%v", used, ok)
	}
	if stats := gate.Stats(); stats.RevokedRejected == 0 {
		t.Fatalf("RevokedRejected = 0, want a counter bump")
	}
}

// Test 27
func TestKeyGenerationRotationOverlapInFlightAndRollback(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	prior := refs(1)
	firstSpec := subjectSpec("subject-27-first", 10*time.Minute)
	firstSpec.ActorChain = prior
	firstSubject := mustMintSubject(t, gate, firstSpec)
	firstActor := mustMintActor(t, gate, actorSpec("actor-27-first", "svc-first", firstSubject.Claims.ActorChain))
	oldToken := mustExchange(t, gate, exchangeWithActor(firstSubject.Raw, firstActor.Raw))
	if oldToken.KeyID != "key-1" || oldToken.KeyGeneration != 1 {
		t.Fatalf("first token key = (%q, %d), want (key-1, 1)", oldToken.KeyID, oldToken.KeyGeneration)
	}
	secondSpec := subjectSpec("subject-27-second", 10*time.Minute)
	secondSpec.ActorChain = prior
	secondSubject := mustMintSubject(t, gate, secondSpec)
	secondActor := mustMintActor(t, gate, actorSpec("actor-27-second", "svc-second", secondSubject.Claims.ActorChain))
	installKey(t, gate, "key-2", 2, testSecretTwo())
	if _, err := gate.VerifyAccessToken(oldToken.AccessToken, ordersCheck()); err != nil {
		t.Fatalf("overlap must keep the old generation usable: %v", err)
	}
	newToken := mustExchange(t, gate, exchangeWithActor(secondSubject.Raw, secondActor.Raw))
	if newToken.KeyID != "key-2" || newToken.KeyGeneration != 2 {
		t.Fatalf("post-rotation token key = (%q, %d), want (key-2, 2)", newToken.KeyID, newToken.KeyGeneration)
	}
	if _, err := gate.Exchange(exchangeWithActor(secondSubject.Raw, secondActor.Raw)); !errors.Is(err, impl.ErrReplay) {
		t.Fatalf("rotation must not clear the replay ledger: %v", err)
	}
	if _, err := gate.Exchange(baseExchange(firstSubject.Raw)); !errors.Is(err, impl.ErrReplay) {
		t.Fatalf("pre-rotation subject replay error = %v, want ErrReplay", err)
	}
	thirdSubject := mustMintSubject(t, gate, subjectSpec("subject-27-third", 5*time.Minute))
	thirdToken := mustExchange(t, gate, baseExchange(thirdSubject.Raw))
	if thirdToken.KeyID != "key-2" {
		t.Fatalf("new subjects must be signed by the active generation, got %q", thirdToken.KeyID)
	}
	if err := gate.RetireSigningKey("key-1"); !errors.Is(err, impl.ErrKeyInUse) {
		t.Fatalf("retiring an in-use key error = %v, want ErrKeyInUse", err)
	}
	rollbackKey := impl.SigningKey{
		KeyID:      "key-rollback",
		Generation: 1,
		Secret:     testSecretThree(),
		NotBefore:  testNow.Add(-time.Hour),
		NotAfter:   testNow.Add(24 * time.Hour),
	}
	if err := gate.InstallSigningKey(rollbackKey); !errors.Is(err, impl.ErrKeyGenerationRollback) {
		t.Fatalf("generation rollback error = %v, want ErrKeyGenerationRollback", err)
	}
	skippedKey := impl.SigningKey{
		KeyID:      "key-4",
		Generation: 4,
		Secret:     testSecretThree(),
		NotBefore:  testNow.Add(-time.Hour),
		NotAfter:   testNow.Add(24 * time.Hour),
	}
	if err := gate.InstallSigningKey(skippedKey); !errors.Is(err, impl.ErrKeyGeneration) {
		t.Fatalf("skipped generation error = %v, want ErrKeyGeneration", err)
	}
	if infos := gate.KeyInfo(); len(infos) != 2 || activeKeyID(infos) != "key-2" {
		t.Fatalf("keys = %+v, want key-1 and active key-2", infos)
	}
	mustSetNow(t, gate, testNow.Add(6*time.Minute))
	if err := gate.RetireSigningKey("key-1"); err != nil {
		t.Fatalf("retiring the expired key failed: %v", err)
	}
	if _, err := gate.VerifyAccessToken(oldToken.AccessToken, ordersCheck()); err == nil {
		t.Fatal("a token from the retired key must not verify")
	}
	if err := gate.RetireSigningKey("key-2"); !errors.Is(err, impl.ErrKeyInUse) {
		t.Fatalf("retiring the active key error = %v, want ErrKeyInUse", err)
	}
	if err := gate.RetireSigningKey("missing-key"); !errors.Is(err, impl.ErrKeyUnknown) {
		t.Fatalf("retiring an unknown key error = %v, want ErrKeyUnknown", err)
	}
	if infos := gate.KeyInfo(); len(infos) != 1 || activeKeyID(infos) != "key-2" {
		t.Fatalf("keys after retirement = %+v, want only key-2", infos)
	}
	postSubject := mustMintSubject(t, gate, subjectSpec("subject-27-post", 5*time.Minute))
	postToken := mustExchange(t, gate, baseExchange(postSubject.Raw))
	if postToken.KeyID != "key-2" {
		t.Fatalf("post-retirement token key = %q, want key-2", postToken.KeyID)
	}
	if _, err := gate.VerifyAccessToken(postToken.AccessToken, ordersCheck()); err != nil {
		t.Fatalf("post-retirement token failed verification: %v", err)
	}
}

// Test 28
func TestSnapshotRoundTripPreservesChainKeyGenerationAndBudget(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subjectA := mustMintSubjectWithChain(t, gate, "subject-28-a", []impl.ActorRef{
		actorRef("alice", testNow.Add(10*time.Minute)),
		actorRef("bob", testNow.Add(10*time.Minute)),
	})
	actorA := mustMintActor(t, gate, actorSpec("actor-28-a", "svc-a", subjectA.Claims.ActorChain))
	tokenA := mustExchange(t, gate, exchangeWithActor(subjectA.Raw, actorA.Raw))
	subjectB := mustMintSubject(t, gate, subjectSpec("subject-28-b", 5*time.Minute))
	requestB := baseExchange(subjectB.Raw)
	requestB.ClientID = "client-2"
	tokenB := mustExchange(t, gate, requestB)
	if err := gate.RevokeAccessToken(tokenB.JTI, "incident"); err != nil {
		t.Fatalf("RevokeAccessToken() failed: %v", err)
	}
	installKey(t, gate, "key-2", 2, testSecretTwo())
	subjectC := mustMintSubject(t, gate, subjectSpec("subject-28-c", 5*time.Minute))
	tokenC := mustExchange(t, gate, baseExchange(subjectC.Raw))
	snapshot := mustSnapshot(t, gate)
	generation := gate.SnapshotGeneration()
	statsBefore := gate.Stats()
	keysBefore := gate.KeyInfo()
	remainingOne, usedOne, okOne := gate.ClientBudget("client-1")
	remainingTwo, usedTwo, okTwo := gate.ClientBudget("client-2")
	if !okOne || !okTwo {
		t.Fatalf("expected both clients to have a budget before the snapshot")
	}
	fresh := newGate(t, testConfig())
	if err := fresh.Restore(snapshot); err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}
	if fresh.SnapshotGeneration() != generation {
		t.Fatalf("SnapshotGeneration() = %d, want %d", fresh.SnapshotGeneration(), generation)
	}
	if infos := fresh.KeyInfo(); !reflect.DeepEqual(infos, keysBefore) {
		t.Fatalf("restored keys = %+v, want %+v", infos, keysBefore)
	}
	if _, err := fresh.VerifyAccessToken(tokenA.AccessToken, ordersCheck()); err != nil {
		t.Fatalf("restored token A failed verification: %v", err)
	}
	if _, err := fresh.VerifyAccessToken(tokenB.AccessToken, ordersCheck()); !errors.Is(err, impl.ErrTokenRevoked) {
		t.Fatalf("restored revoked token error = %v, want ErrTokenRevoked", err)
	}
	if _, err := fresh.VerifyAccessToken(tokenC.AccessToken, ordersCheck()); err != nil {
		t.Fatalf("restored token C failed verification: %v", err)
	}
	if _, ok := fresh.ReplayRecord(subjectA.Claims.JTI); !ok {
		t.Fatal("restored replay record for subject A is missing")
	}
	if _, ok := fresh.ReplayRecord(subjectC.Claims.JTI); !ok {
		t.Fatal("restored replay record for subject C is missing")
	}
	if _, err := fresh.Exchange(baseExchange(subjectA.Raw)); !errors.Is(err, impl.ErrReplay) {
		t.Fatalf("restored replay A error = %v, want ErrReplay", err)
	}
	recordA, ok := fresh.TokenRecord(tokenA.JTI)
	if !ok || !reflect.DeepEqual(recordA.ActorChain, tokenA.ActorChain) {
		t.Fatalf("restored actor chain = %+v, want %+v", recordA.ActorChain, tokenA.ActorChain)
	}
	if recordA.KeyGeneration != 1 {
		t.Fatalf("restored record A key generation = %d, want 1", recordA.KeyGeneration)
	}
	recordC, ok := fresh.TokenRecord(tokenC.JTI)
	if !ok || recordC.KeyGeneration != 2 {
		t.Fatalf("restored record C = (%+v, %v), want key generation 2", recordC, ok)
	}
	if remaining, used, ok := fresh.ClientBudget("client-1"); !ok || used != usedOne || remaining != remainingOne {
		t.Fatalf("restored client-1 budget = (%d, %d, %v), want (%d, %d, %v)", remaining, used, ok, remainingOne, usedOne, okOne)
	}
	if remaining, used, ok := fresh.ClientBudget("client-2"); !ok || used != usedTwo || remaining != remainingTwo {
		t.Fatalf("restored client-2 budget = (%d, %d, %v), want (%d, %d, %v)", remaining, used, ok, remainingTwo, usedTwo, okTwo)
	}
	statsAfter := fresh.Stats()
	if statsAfter.Accepted != statsBefore.Accepted || statsAfter.ReplayEntries != statsBefore.ReplayEntries || statsAfter.IssuedTokens != statsBefore.IssuedTokens || statsAfter.ClientsTracked != statsBefore.ClientsTracked {
		t.Fatalf("restored stats = %+v, want accepted=%d replay=%d issued=%d clients=%d", statsAfter, statsBefore.Accepted, statsBefore.ReplayEntries, statsBefore.IssuedTokens, statsBefore.ClientsTracked)
	}
	newSubject := mustMintSubject(t, fresh, subjectSpec("subject-28-new", 5*time.Minute))
	newToken := mustExchange(t, fresh, baseExchange(newSubject.Raw))
	if newToken.KeyGeneration != 2 {
		t.Fatalf("restored gate signed with generation %d, want 2", newToken.KeyGeneration)
	}
	if remaining, used, ok := fresh.ClientBudget("client-1"); !ok || used != usedOne+1 || remaining != remainingOne-1 {
		t.Fatalf("post-restore budget = (%d, %d, %v), want one more exchange", remaining, used, ok)
	}
	again := mustSnapshot(t, fresh)
	if len(again) == 0 {
		t.Fatal("post-restore snapshot is empty")
	}
	if fresh.SnapshotGeneration() <= generation {
		t.Fatalf("snapshot generation did not advance: %d", fresh.SnapshotGeneration())
	}
}

// Test 29
func TestSnapshotRestoreFailureIsAtomic(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subjectA := mustMintSubjectWithChain(t, gate, "subject-29-a", []impl.ActorRef{
		actorRef("alice", testNow.Add(10*time.Minute)),
		actorRef("bob", testNow.Add(10*time.Minute)),
	})
	actorA := mustMintActor(t, gate, actorSpec("actor-29-a", "svc-a", subjectA.Claims.ActorChain))
	tokenA := mustExchange(t, gate, exchangeWithActor(subjectA.Raw, actorA.Raw))
	subjectB := mustMintSubject(t, gate, subjectSpec("subject-29-b", 5*time.Minute))
	requestB := baseExchange(subjectB.Raw)
	requestB.ClientID = "client-2"
	tokenB := mustExchange(t, gate, requestB)
	if err := gate.RevokeAccessToken(tokenB.JTI, "incident"); err != nil {
		t.Fatalf("RevokeAccessToken() failed: %v", err)
	}
	installKey(t, gate, "key-2", 2, testSecretTwo())
	subjectC := mustMintSubject(t, gate, subjectSpec("subject-29-c", 5*time.Minute))
	tokenC := mustExchange(t, gate, baseExchange(subjectC.Raw))
	snapshot := mustSnapshot(t, gate)
	generation := gate.SnapshotGeneration()
	statsBefore := gate.Stats()
	keysBefore := gate.KeyInfo()
	remainingOne, usedOne, okOne := gate.ClientBudget("client-1")
	remainingTwo, usedTwo, okTwo := gate.ClientBudget("client-2")
	if !okOne || !okTwo {
		t.Fatalf("expected both clients to have a budget before the snapshot")
	}
	corruptions := [][]byte{
		nil,
		{},
		[]byte("not a snapshot"),
		snapshot[:len(snapshot)/2],
		flipped(snapshot, 0),
		flipped(snapshot, len(snapshot)/4),
		flipped(snapshot, len(snapshot)/2),
		flipped(snapshot, len(snapshot)-1),
		append(append([]byte(nil), snapshot...), []byte("trailing-garbage")...),
	}
	for i, corrupt := range corruptions {
		if err := gate.Restore(corrupt); err == nil {
			t.Fatalf("corruption %d: Restore() accepted a damaged snapshot", i)
		}
		if gate.SnapshotGeneration() != generation {
			t.Fatalf("corruption %d: snapshot generation changed", i)
		}
		if _, err := gate.VerifyAccessToken(tokenA.AccessToken, ordersCheck()); err != nil {
			t.Fatalf("corruption %d: existing token was damaged: %v", i, err)
		}
		if _, err := gate.VerifyAccessToken(tokenB.AccessToken, ordersCheck()); !errors.Is(err, impl.ErrTokenRevoked) {
			t.Fatalf("corruption %d: revocation state was damaged: %v", i, err)
		}
		if _, err := gate.VerifyAccessToken(tokenC.AccessToken, ordersCheck()); err != nil {
			t.Fatalf("corruption %d: newer token was damaged: %v", i, err)
		}
		if _, err := gate.Exchange(baseExchange(subjectA.Raw)); !errors.Is(err, impl.ErrReplay) {
			t.Fatalf("corruption %d: replay record was damaged: %v", i, err)
		}
		recordA, ok := gate.TokenRecord(tokenA.JTI)
		if !ok || !reflect.DeepEqual(recordA.ActorChain, tokenA.ActorChain) {
			t.Fatalf("corruption %d: actor chain was damaged: %+v", i, recordA.ActorChain)
		}
		if infos := gate.KeyInfo(); !reflect.DeepEqual(infos, keysBefore) {
			t.Fatalf("corruption %d: key set changed to %+v", i, infos)
		}
		if remaining, used, ok := gate.ClientBudget("client-1"); !ok || used != usedOne || remaining != remainingOne {
			t.Fatalf("corruption %d: client-1 budget changed to (%d, %d, %v)", i, remaining, used, ok)
		}
		if remaining, used, ok := gate.ClientBudget("client-2"); !ok || used != usedTwo || remaining != remainingTwo {
			t.Fatalf("corruption %d: client-2 budget changed to (%d, %d, %v)", i, remaining, used, ok)
		}
		stats := gate.Stats()
		if stats.Accepted != statsBefore.Accepted || stats.ReplayEntries != statsBefore.ReplayEntries || stats.IssuedTokens != statsBefore.IssuedTokens || stats.ClientsTracked != statsBefore.ClientsTracked {
			t.Fatalf("corruption %d: exchange state changed: %+v", i, stats)
		}
	}
	if stats := gate.Stats(); stats.SnapshotFailures != len(corruptions) {
		t.Fatalf("SnapshotFailures = %d, want %d", stats.SnapshotFailures, len(corruptions))
	}
	newSubject := mustMintSubject(t, gate, subjectSpec("subject-29-new", 5*time.Minute))
	newToken := mustExchange(t, gate, baseExchange(newSubject.Raw))
	if newToken.KeyGeneration != 2 {
		t.Fatalf("gate signed with generation %d after failed restores, want 2", newToken.KeyGeneration)
	}
	staleSnapshot := snapshot
	currentSnapshot := mustSnapshot(t, gate)
	if gate.SnapshotGeneration() <= generation {
		t.Fatalf("snapshot generation did not advance: %d", gate.SnapshotGeneration())
	}
	if err := gate.Restore(staleSnapshot); !errors.Is(err, impl.ErrSnapshotStale) {
		t.Fatalf("stale restore error = %v, want ErrSnapshotStale", err)
	}
	if _, err := gate.VerifyAccessToken(tokenA.AccessToken, ordersCheck()); err != nil {
		t.Fatalf("stale restore damaged token A: %v", err)
	}
	if _, err := gate.VerifyAccessToken(newToken.AccessToken, ordersCheck()); err != nil {
		t.Fatalf("stale restore damaged the newest token: %v", err)
	}
	if remaining, used, ok := gate.ClientBudget("client-1"); !ok || used != usedOne+1 || remaining != remainingOne-1 {
		t.Fatalf("stale restore changed client-1 budget to (%d, %d, %v)", remaining, used, ok)
	}
	if err := gate.Restore(currentSnapshot); err != nil {
		t.Fatalf("current snapshot restore failed: %v", err)
	}
	otherConfig := testConfig()
	otherConfig.Issuer = "https://other.example"
	otherConfig.TokenEndpointAudience = "https://other.example/token"
	other := newGate(t, otherConfig)
	if err := other.Restore(currentSnapshot); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("foreign snapshot error = %v, want ErrInvalidConfig", err)
	}
	if infos := other.KeyInfo(); len(infos) != 0 {
		t.Fatalf("foreign snapshot partially populated keys: %+v", infos)
	}
	if _, _, ok := other.ClientBudget("client-1"); ok {
		t.Fatal("foreign snapshot partially populated the budget")
	}
	if other.SnapshotGeneration() != 0 {
		t.Fatalf("foreign snapshot changed the generation to %d", other.SnapshotGeneration())
	}
	rollbackGate := newGateWithKey(t, testConfig())
	installKey(t, rollbackGate, "key-2", 2, testSecretTwo())
	installKey(t, rollbackGate, "key-3", 3, testSecretThree())
	if err := rollbackGate.Restore(currentSnapshot); !errors.Is(err, impl.ErrKeyGenerationRollback) {
		t.Fatalf("key generation rollback snapshot error = %v, want ErrKeyGenerationRollback", err)
	}
	if infos := rollbackGate.KeyInfo(); len(infos) != 3 || activeKeyID(infos) != "key-3" {
		t.Fatalf("key generation rollback damaged the key set: %+v", infos)
	}
	if _, _, ok := rollbackGate.ClientBudget("client-1"); ok {
		t.Fatal("key generation rollback partially populated the budget")
	}
	if stats := rollbackGate.Stats(); stats.Accepted != 0 {
		t.Fatalf("key generation rollback accepted exchanges: %+v", stats)
	}
	if rollbackGate.SnapshotGeneration() != 0 {
		t.Fatalf("key generation rollback changed the generation to %d", rollbackGate.SnapshotGeneration())
	}
}

// Test 30
func TestBoundaryInputsAndLimits(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	emptySubject := baseExchange("")
	if _, err := gate.Exchange(emptySubject); !errors.Is(err, impl.ErrInvalidToken) {
		t.Fatalf("empty subject token error = %v, want ErrInvalidToken", err)
	}
	subject := mustMintSubject(t, gate, subjectSpec("subject-30", 5*time.Minute))
	missingAudience := baseExchange(subject.Raw)
	missingAudience.Audience = nil
	if _, err := gate.Exchange(missingAudience); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("missing audience error = %v, want ErrInvalidRequest", err)
	}
	duplicateAudience := baseExchange(subject.Raw)
	duplicateAudience.Audience = []string{testAudienceOrders, testAudienceOrders}
	if _, err := gate.Exchange(duplicateAudience); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("duplicate audience error = %v, want ErrInvalidRequest", err)
	}
	duplicateScopes := baseExchange(subject.Raw)
	duplicateScopes.Scopes = []string{"read", "read"}
	if _, err := gate.Exchange(duplicateScopes); !errors.Is(err, impl.ErrScopeInvalid) {
		t.Fatalf("duplicate scopes error = %v, want ErrScopeInvalid", err)
	}
	oversizedScope := baseExchange(subject.Raw)
	oversizedScope.Scopes = []string{fmt.Sprintf("%065d", 0)}
	if _, err := gate.Exchange(oversizedScope); !errors.Is(err, impl.ErrScopeInvalid) {
		t.Fatalf("oversized scope error = %v, want ErrScopeInvalid", err)
	}
	autoJTI := mustMintSubject(t, gate, subjectSpec("", time.Minute))
	if autoJTI.Claims.JTI == "" {
		t.Fatal("empty jti must be generated")
	}
	whitespaceToken := baseExchange("  " + subject.Raw)
	if _, err := gate.Exchange(whitespaceToken); !errors.Is(err, impl.ErrInvalidToken) {
		t.Fatalf("whitespace-prefixed token error = %v, want ErrInvalidToken", err)
	}
	bigRaw := make([]byte, 4097)
	for i := range bigRaw {
		bigRaw[i] = 'a'
	}
	bigRequest := baseExchange(string(bigRaw))
	if _, err := gate.Exchange(bigRequest); !errors.Is(err, impl.ErrInvalidToken) && !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("oversized token error = %v, want ErrInvalidToken or ErrLimitExceeded", err)
	}
	actor := mustMintActor(t, gate, actorSpec("actor-30", "svc-a", nil))
	missingActorType := exchangeWithActor(subject.Raw, actor.Raw)
	missingActorType.ActorTokenType = ""
	if _, err := gate.Exchange(missingActorType); !errors.Is(err, impl.ErrTokenTypeUnsupported) {
		t.Fatalf("missing actor type error = %v, want ErrTokenTypeUnsupported", err)
	}
	if _, ok := gate.ReplayRecord(subject.Claims.JTI); ok {
		t.Fatal("boundary rejections must not consume the subject jti")
	}
	scopes := make([]string, 16)
	policyScopes := make([]string, 16)
	for i := range scopes {
		scopes[i] = fmt.Sprintf("scope-%d", i)
		policyScopes[i] = scopes[i]
	}
	maxConfig := testConfig()
	maxConfig.ResourcePolicies = append([]impl.ResourcePolicy(nil), testPolicies()...)
	maxConfig.ResourcePolicies[0].Scopes = policyScopes
	maxGate := newGateWithKey(t, maxConfig)
	maxSpec := subjectSpec("subject-30-max", 5*time.Minute)
	maxSpec.Scopes = scopes
	maxSubject := mustMintSubject(t, maxGate, maxSpec)
	maxRequest := baseExchange(maxSubject.Raw)
	maxRequest.Scopes = append([]string(nil), scopes...)
	maxIssued := mustExchange(t, maxGate, maxRequest)
	if fields := strings.Fields(maxIssued.Scope); len(fields) != 16 {
		t.Fatalf("exact-limit scope count = %d, want 16", len(fields))
	}
}
