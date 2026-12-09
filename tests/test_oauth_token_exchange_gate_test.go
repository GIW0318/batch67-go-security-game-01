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

const (
	testIssuer            = "https://as.example"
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

func testConfig() impl.GateConfig {
	return impl.GateConfig{
		Issuer:                testIssuer,
		TokenEndpointAudience: testEndpointAudience,
		AllowedAudiences:      []string{testAudienceOrders, testAudienceBilling, testAudienceInventory},
		AllowedResources:      []string{testResourceOrders, testResourceBilling, testResourceInventory},
		AllowedSubjectTypes:   []impl.TokenType{impl.TokenTypeAccessToken, impl.TokenTypeJWT},
		MaxActorDepth:         impl.ActorChainMaxHops,
		MaxReplayEntries:      impl.ReplayLedgerMaxEntries,
		MaxClockSkew:          30 * time.Second,
		MaxTokenLifetime:      10 * time.Minute,
		MinTokenLifetime:      time.Second,
		MaxScopes:             16,
		MaxScopeBytes:         64,
		MaxAudienceCount:      8,
		MaxResourceCount:      8,
		MaxSubjectTokenBytes:  4096,
		MaxActorTokenBytes:    4096,
		MaxIssuedTokens:       100000,
	}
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

func mustSetNow(t *testing.T, gate *impl.OauthTokenExchangeGate, now time.Time) {
	t.Helper()
	if err := gate.SetNow(now); err != nil {
		t.Fatalf("SetNow(%v) failed: %v", now, err)
	}
}

func subjectSpec(jti string, ttl time.Duration) impl.SubjectTokenSpec {
	return impl.SubjectTokenSpec{
		Subject:  "user-1",
		Audience: []string{testEndpointAudience, testAudienceOrders, testAudienceBilling},
		Resource: []string{testResourceOrders, testResourceBilling},
		Scopes:   []string{"read", "write"},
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
		Audience:   []string{testEndpointAudience},
		Scopes:     []string{"read", "write"},
		JTI:        jti,
		TTL:        5 * time.Minute,
		ActorChain: chain,
	}
}

func actorRef(subject string, expires time.Time) impl.ActorRef {
	return impl.ActorRef{
		Subject:   subject,
		Issuer:    testIssuer,
		JTI:       "ref-" + subject,
		KeyID:     "key-1",
		ExpiresAt: expires,
	}
}

func refs(count int) []impl.ActorRef {
	out := make([]impl.ActorRef, 0, count)
	for i := 0; i < count; i++ {
		out = append(out, actorRef(fmt.Sprintf("hop-%d", i), testNow.Add(10*time.Minute)))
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
		t.Fatalf("Exchange(audience=%v, scopes=%v) failed: %v", req.Audience, req.Scopes, err)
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
			results <- operationResult{err: err, elapsed: time.Since(begin)}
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

func flipped(data []byte, at int) []byte {
	out := append([]byte(nil), data...)
	out[at] ^= 0xff
	return out
}

// Test 1
func TestConfigRejectsInvalidBounds(t *testing.T) {
	cases := []impl.GateConfig{
		{},
		mutatedConfig(func(c *impl.GateConfig) { c.Issuer = "" }),
		mutatedConfig(func(c *impl.GateConfig) { c.TokenEndpointAudience = "" }),
		mutatedConfig(func(c *impl.GateConfig) { c.AllowedAudiences = nil }),
		mutatedConfig(func(c *impl.GateConfig) { c.AllowedResources = nil }),
		mutatedConfig(func(c *impl.GateConfig) { c.AllowedSubjectTypes = nil }),
		mutatedConfig(func(c *impl.GateConfig) { c.MaxActorDepth = impl.ActorChainMaxHops + 1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.MaxActorDepth = -1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.MaxReplayEntries = impl.ReplayLedgerMaxEntries + 1 }),
		mutatedConfig(func(c *impl.GateConfig) { c.MaxReplayEntries = -1 }),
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
	if impl.ActorChainMaxHops != 4 {
		t.Fatalf("ActorChainMaxHops = %d, want 4", impl.ActorChainMaxHops)
	}
	if impl.ReplayLedgerMaxEntries != 8192 {
		t.Fatalf("ReplayLedgerMaxEntries = %d, want 8192", impl.ReplayLedgerMaxEntries)
	}
	if impl.ExchangeP99Budget != 5*time.Millisecond {
		t.Fatalf("ExchangeP99Budget = %v, want 5ms", impl.ExchangeP99Budget)
	}
	cfg := testConfig()
	cfg.MaxActorDepth = 0
	cfg.MaxReplayEntries = 0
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
	if got.MaxActorDepth != impl.ActorChainMaxHops {
		t.Fatalf("MaxActorDepth = %d, want %d", got.MaxActorDepth, impl.ActorChainMaxHops)
	}
	if got.MaxReplayEntries != impl.ReplayLedgerMaxEntries {
		t.Fatalf("MaxReplayEntries = %d, want %d", got.MaxReplayEntries, impl.ReplayLedgerMaxEntries)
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
	if gate.ActorDepthLimit() != impl.ActorChainMaxHops {
		t.Fatalf("ActorDepthLimit() = %d, want %d", gate.ActorDepthLimit(), impl.ActorChainMaxHops)
	}
	if gate.ReplayLimit() != impl.ReplayLedgerMaxEntries {
		t.Fatalf("ReplayLimit() = %d, want %d", gate.ReplayLimit(), impl.ReplayLedgerMaxEntries)
	}
}

// Test 3
func TestMintSubjectTokenBindsClaims(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	minted := mustMintSubject(t, gate, subjectSpec("subject-jti-1", 2*time.Minute))
	claims := minted.Claims
	if claims.Issuer != testIssuer {
		t.Fatalf("Issuer = %q, want %q", claims.Issuer, testIssuer)
	}
	if claims.Subject != "user-1" {
		t.Fatalf("Subject = %q, want user-1", claims.Subject)
	}
	if claims.TokenType != impl.TokenTypeAccessToken {
		t.Fatalf("TokenType = %q, want %q", claims.TokenType, impl.TokenTypeAccessToken)
	}
	if claims.JTI != "subject-jti-1" {
		t.Fatalf("JTI = %q, want subject-jti-1", claims.JTI)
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
	if len(claims.ActorChain) != 0 {
		t.Fatalf("ActorChain = %v, want empty", claims.ActorChain)
	}
	lifetime := claims.ExpiresAt.Sub(claims.IssuedAt)
	if lifetime < 119*time.Second || lifetime > 121*time.Second {
		t.Fatalf("lifetime = %v, want about 2m", lifetime)
	}
	if claims.NotBefore.After(claims.IssuedAt) {
		t.Fatalf("NotBefore %v is after IssuedAt %v", claims.NotBefore, claims.IssuedAt)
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
	specs := []impl.SubjectTokenSpec{
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.Subject = "" }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.TTL = -time.Second }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.TTL = 11 * time.Minute }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.Scopes = tooManyScopes }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.Scopes = []string{fmt.Sprintf("%065d", 0)} }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.Scopes = []string{"read", ""} }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.Scopes = []string{"read", "read"} }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.Audience = []string{testEndpointAudience, testEndpointAudience} }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.Audience = tooManyAudiences }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.Resource = tooManyResources }),
		badSubjectSpec(func(s *impl.SubjectTokenSpec) { s.ActorChain = refs(5) }),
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
}

// Test 5
func TestMintActorTokenBindsActorChain(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	ref := actorRef("user-1", testNow.Add(10*time.Minute))
	spec := actorSpec("actor-jti-1", "svc-a", []impl.ActorRef{ref})
	minted := mustMintActor(t, gate, spec)
	claims := minted.Claims
	if claims.TokenType != impl.TokenTypeJWT {
		t.Fatalf("TokenType = %q, want %q", claims.TokenType, impl.TokenTypeJWT)
	}
	if claims.Subject != "svc-a" || claims.Issuer != testIssuer {
		t.Fatalf("actor identity = (%q, %q), want (svc-a, %q)", claims.Subject, claims.Issuer, testIssuer)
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
	if len(claims.ActorChain) != 1 || claims.ActorChain[0].Subject != "user-1" {
		t.Fatalf("ActorChain = %v, want one user-1 hop", claims.ActorChain)
	}
	if _, err := gate.MintActorToken(spec); !errors.Is(err, impl.ErrDuplicateJTI) {
		t.Fatalf("duplicate actor jti error = %v, want ErrDuplicateJTI", err)
	}
	badSubject := actorSpec("actor-jti-2", "", nil)
	if _, err := gate.MintActorToken(badSubject); err == nil {
		t.Fatal("empty actor subject must be rejected")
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
	badChain := actorSpec("actor-jti-5", "svc-d", refs(5))
	if _, err := gate.MintActorToken(badChain); !errors.Is(err, impl.ErrActorChainTooDeep) {
		t.Fatalf("actor chain error = %v, want ErrActorChainTooDeep", err)
	}
}

// Test 6
func TestExchangeWithoutActorDecaysAndVerifies(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subject := mustMintSubject(t, gate, subjectSpec("subject-6", 5*time.Minute))
	issued := mustExchange(t, gate, baseExchange(subject.Raw))
	if issued.Subject != "user-1" {
		t.Fatalf("Subject = %q, want user-1", issued.Subject)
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
	if claims.Subject != "user-1" || claims.JTI != issued.JTI {
		t.Fatalf("verified claims = (subject=%q, jti=%q)", claims.Subject, claims.JTI)
	}
	record, ok := gate.TokenRecord(issued.JTI)
	if !ok || record.Revoked || record.Subject != "user-1" {
		t.Fatalf("TokenRecord(%q) = (%+v, %v)", issued.JTI, record, ok)
	}
	replay, ok := gate.ReplayRecord(subject.Claims.JTI)
	if !ok || replay.IssuedJTI != issued.JTI {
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
	if stats.Accepted != 1 || stats.ReplayEntries != 1 || stats.IssuedTokens != 1 {
		t.Fatalf("stats = %+v, want one accepted exchange", stats)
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
	stats := gate.Stats()
	if stats.AudienceRejected != 100 || stats.Accepted != 0 {
		t.Fatalf("stats after audience rejections = %+v, want 100 rejected and 0 accepted", stats)
	}
	allowlistSubject := subjectSpec("subject-7-allowlist", 5*time.Minute)
	allowlistSubject.Audience = append(allowlistSubject.Audience, testAudienceReports)
	allowlistRaw := mustMintSubject(t, gate, allowlistSubject)
	allowlistRequest := baseExchange(allowlistRaw.Raw)
	allowlistRequest.Audience = []string{testAudienceReports}
	if _, err := gate.Exchange(allowlistRequest); !errors.Is(err, impl.ErrAudienceMismatch) {
		t.Fatalf("audience outside the gate allowlist error = %v, want ErrAudienceMismatch", err)
	}
	issued := mustExchange(t, gate, baseExchange(subject.Raw))
	if !equalSets(issued.Audience, []string{testAudienceOrders}) {
		t.Fatalf("issued audience = %v, want only orders", issued.Audience)
	}
}

// Test 8
func TestExchangeScopeEscalationRejected(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subject := mustMintSubject(t, gate, subjectSpec("subject-8", 5*time.Minute))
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
	sortedSubject := subjectSpec("subject-8-sorted", 5*time.Minute)
	sortedSubject.Scopes = []string{"write", "read"}
	sortedRaw := mustMintSubject(t, gate, sortedSubject)
	sortedRequest := baseExchange(sortedRaw.Raw)
	sortedRequest.Scopes = []string{"write", "read"}
	sortedIssued := mustExchange(t, gate, sortedRequest)
	if sortedIssued.Scope != "read write" {
		t.Fatalf("Scope = %q, want normalized %q", sortedIssued.Scope, "read write")
	}
}

// Test 9
func TestExchangeActorScopeCapsDelegation(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subjectInput := subjectSpec("subject-9", 5*time.Minute)
	subjectInput.Scopes = []string{"read", "write", "admin"}
	subject := mustMintSubject(t, gate, subjectInput)
	actorInput := actorSpec("actor-9", "svc-a", nil)
	actorInput.Scopes = []string{"read"}
	actor := mustMintActor(t, gate, actorInput)
	for _, scope := range []string{"admin", "write"} {
		request := baseExchange(subject.Raw)
		request.ActorToken = actor.Raw
		request.ActorTokenType = impl.TokenTypeJWT
		request.Scopes = []string{scope}
		if _, err := gate.Exchange(request); !errors.Is(err, impl.ErrScopeEscalation) {
			t.Fatalf("scope %q error = %v, want ErrScopeEscalation", scope, err)
		}
	}
	if _, ok := gate.ReplayRecord(subject.Claims.JTI); ok {
		t.Fatal("an actor-scope rejection must not consume the subject jti")
	}
	valid := baseExchange(subject.Raw)
	valid.ActorToken = actor.Raw
	valid.ActorTokenType = impl.TokenTypeJWT
	valid.Scopes = []string{"read"}
	issued := mustExchange(t, gate, valid)
	if issued.Scope != "read" {
		t.Fatalf("Scope = %q, want read", issued.Scope)
	}
	if len(issued.ActorChain) != 1 || issued.ActorChain[0].Subject != "svc-a" {
		t.Fatalf("ActorChain = %v, want one svc-a hop", issued.ActorChain)
	}
	secondSubject := mustMintSubject(t, gate, subjectSpec("subject-9-intersection", 5*time.Minute))
	intersection := baseExchange(secondSubject.Raw)
	intersection.ActorToken = actor.Raw
	intersection.ActorTokenType = impl.TokenTypeJWT
	intersection.Scopes = nil
	intersectionIssued := mustExchange(t, gate, intersection)
	if intersectionIssued.Scope != "read" {
		t.Fatalf("intersection scope = %q, want read", intersectionIssued.Scope)
	}
}

// Test 10
func TestExchangeResourceDecayEnforced(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subject := mustMintSubject(t, gate, subjectSpec("subject-10", 5*time.Minute))
	bad := baseExchange(subject.Raw)
	bad.Resource = []string{testResourceInventory}
	for i := 0; i < 100; i++ {
		if _, err := gate.Exchange(bad); !errors.Is(err, impl.ErrResourceMismatch) {
			t.Fatalf("attempt %d: resource error = %v, want ErrResourceMismatch", i, err)
		}
	}
	if _, ok := gate.ReplayRecord(subject.Claims.JTI); ok {
		t.Fatal("a resource rejection must not consume the subject jti")
	}
	allowlistSubject := subjectSpec("subject-10-allowlist", 5*time.Minute)
	allowlistSubject.Resource = append(allowlistSubject.Resource, testResourceReports)
	allowlistRaw := mustMintSubject(t, gate, allowlistSubject)
	allowlistRequest := baseExchange(allowlistRaw.Raw)
	allowlistRequest.Resource = []string{testResourceReports}
	if _, err := gate.Exchange(allowlistRequest); !errors.Is(err, impl.ErrResourceMismatch) {
		t.Fatalf("resource outside the gate allowlist error = %v, want ErrResourceMismatch", err)
	}
	issued := mustExchange(t, gate, baseExchange(subject.Raw))
	if !equalSets(issued.Resource, []string{testResourceOrders}) {
		t.Fatalf("Resource = %v, want only orders", issued.Resource)
	}
	if _, err := gate.VerifyAccessToken(issued.AccessToken, impl.AccessCheck{Audience: testAudienceOrders, Resource: testResourceBilling, RequiredScopes: []string{"read"}}); !errors.Is(err, impl.ErrResourceMismatch) {
		t.Fatalf("billing verification error = %v, want ErrResourceMismatch", err)
	}
	inheritSubject := mustMintSubject(t, gate, subjectSpec("subject-10-inherit", 5*time.Minute))
	inheritRequest := baseExchange(inheritSubject.Raw)
	inheritRequest.Resource = nil
	inheritIssued := mustExchange(t, gate, inheritRequest)
	if !equalSets(inheritIssued.Resource, inheritSubject.Claims.Resource) {
		t.Fatalf("inherited resources = %v, want %v", inheritIssued.Resource, inheritSubject.Claims.Resource)
	}
}

// Test 11
func TestExchangeTokenTypeValidation(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subject := mustMintSubject(t, gate, subjectSpec("subject-11", 5*time.Minute))
	actor := mustMintActor(t, gate, actorSpec("actor-11", "svc-a", nil))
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
	actorMismatch := baseExchange(subject.Raw)
	actorMismatch.ActorToken = actor.Raw
	actorMismatch.ActorTokenType = impl.TokenTypeAccessToken
	if _, err := gate.Exchange(actorMismatch); !errors.Is(err, impl.ErrTokenTypeMismatch) {
		t.Fatalf("actor type mismatch error = %v, want ErrTokenTypeMismatch", err)
	}
	valid := baseExchange(subject.Raw)
	valid.ActorToken = actor.Raw
	valid.ActorTokenType = impl.TokenTypeJWT
	issued := mustExchange(t, gate, valid)
	if len(issued.ActorChain) != 1 {
		t.Fatalf("ActorChain = %v, want one hop", issued.ActorChain)
	}
}

// Test 12
func TestExchangeExpiredSubjectTokenRejected(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subject := mustMintSubject(t, gate, subjectSpec("subject-12", 2*time.Second))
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
	fresh := mustMintSubject(t, gate, subjectSpec("subject-12-fresh", 5*time.Minute))
	issued := mustExchange(t, gate, baseExchange(fresh.Raw))
	if issued.ExpiresAt.After(fresh.Claims.ExpiresAt) {
		t.Fatalf("issued expiry %v exceeds subject expiry %v", issued.ExpiresAt, fresh.Claims.ExpiresAt)
	}
	mustSetNow(t, gate, fresh.Claims.ExpiresAt)
	if _, err := gate.VerifyAccessToken(issued.AccessToken, ordersCheck()); !errors.Is(err, impl.ErrTokenExpired) {
		t.Fatalf("expired issued token error = %v, want ErrTokenExpired", err)
	}
}

// Test 13
func TestExchangeExpiredActorTokenRejected(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subject := mustMintSubject(t, gate, subjectSpec("subject-13", 10*time.Minute))
	shortActorSpec := actorSpec("actor-13-expired", "svc-a", nil)
	shortActorSpec.TTL = time.Second
	shortActor := mustMintActor(t, gate, shortActorSpec)
	mustSetNow(t, gate, testNow.Add(2*time.Second))
	request := baseExchange(subject.Raw)
	request.ActorToken = shortActor.Raw
	request.ActorTokenType = impl.TokenTypeJWT
	if _, err := gate.Exchange(request); !errors.Is(err, impl.ErrTokenExpired) {
		t.Fatalf("expired actor error = %v, want ErrTokenExpired", err)
	}
	if _, ok := gate.ReplayRecord(subject.Claims.JTI); ok {
		t.Fatal("an expired actor token must not consume the subject jti")
	}
	validActorSpec := actorSpec("actor-13-valid", "svc-a", nil)
	validActorSpec.TTL = 3 * time.Second
	validActor := mustMintActor(t, gate, validActorSpec)
	valid := baseExchange(subject.Raw)
	valid.ActorToken = validActor.Raw
	valid.ActorTokenType = impl.TokenTypeJWT
	issued := mustExchange(t, gate, valid)
	if issued.ExpiresAt.After(validActor.Claims.ExpiresAt) {
		t.Fatalf("issued expiry %v exceeds actor expiry %v", issued.ExpiresAt, validActor.Claims.ExpiresAt)
	}
}

// Test 14
func TestExchangeNotBeforeAndClockSkewBoundary(t *testing.T) {
	cfg := testConfig()
	cfg.MaxClockSkew = 30 * time.Second
	gate := newGateWithKey(t, cfg)
	farSpec := subjectSpec("subject-14-far", 5*time.Minute)
	farSpec.NotBefore = testNow.Add(31 * time.Second)
	far := mustMintSubject(t, gate, farSpec)
	if _, err := gate.Exchange(baseExchange(far.Raw)); !errors.Is(err, impl.ErrTokenNotYetValid) {
		t.Fatalf("beyond-skew not-before error = %v, want ErrTokenNotYetValid", err)
	}
	nearSpec := subjectSpec("subject-14-near", 5*time.Minute)
	nearSpec.NotBefore = testNow.Add(20 * time.Second)
	near := mustMintSubject(t, gate, nearSpec)
	if issued := mustExchange(t, gate, baseExchange(near.Raw)); issued.ExpiresAt.IsZero() {
		t.Fatal("within-skew not-before token did not produce an expiry")
	}
	expiring := mustMintSubject(t, gate, subjectSpec("subject-14-exp", 2*time.Second))
	mustSetNow(t, gate, expiring.Claims.ExpiresAt)
	if _, err := gate.Exchange(baseExchange(expiring.Raw)); !errors.Is(err, impl.ErrTokenExpired) {
		t.Fatalf("exact expiry boundary error = %v, want ErrTokenExpired", err)
	}
}

// Test 15
func TestExchangeActorChainOneToFourHops(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	for depth := 1; depth <= impl.ActorChainMaxHops; depth++ {
		prior := refs(depth - 1)
		subjectInput := subjectSpec(fmt.Sprintf("subject-15-%d", depth), 5*time.Minute)
		subjectInput.ActorChain = prior
		subject := mustMintSubject(t, gate, subjectInput)
		actorInput := actorSpec(fmt.Sprintf("actor-15-%d", depth), fmt.Sprintf("actor-%d", depth), prior)
		actor := mustMintActor(t, gate, actorInput)
		request := baseExchange(subject.Raw)
		request.ActorToken = actor.Raw
		request.ActorTokenType = impl.TokenTypeJWT
		issued := mustExchange(t, gate, request)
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
}

// Test 16
func TestExchangeActorChainDepthFiveRejected(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	chain := refs(impl.ActorChainMaxHops)
	subjectInput := subjectSpec("subject-16", 5*time.Minute)
	subjectInput.ActorChain = chain
	subject := mustMintSubject(t, gate, subjectInput)
	actor := mustMintActor(t, gate, actorSpec("actor-16", "svc-depth-five", chain))
	request := baseExchange(subject.Raw)
	request.ActorToken = actor.Raw
	request.ActorTokenType = impl.TokenTypeJWT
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
	tooDeepSpec := subjectSpec("subject-16-too-deep", 5*time.Minute)
	tooDeepSpec.ActorChain = refs(5)
	if _, err := gate.MintSubjectToken(tooDeepSpec); !errors.Is(err, impl.ErrActorChainTooDeep) {
		t.Fatalf("mint chain depth error = %v, want ErrActorChainTooDeep", err)
	}
}

// Test 17
func TestExchangeActorChainMismatchRejected(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	chain := []impl.ActorRef{
		actorRef("alice", testNow.Add(10*time.Minute)),
		actorRef("bob", testNow.Add(10*time.Minute)),
	}
	subjectInput := subjectSpec("subject-17", 5*time.Minute)
	subjectInput.ActorChain = chain
	subject := mustMintSubject(t, gate, subjectInput)
	cases := []struct {
		name      string
		actorSubj string
		chain     []impl.ActorRef
	}{
		{name: "missing chain", actorSubj: "carol", chain: nil},
		{name: "truncated chain", actorSubj: "carol", chain: chain[:1]},
		{name: "reordered chain", actorSubj: "carol", chain: []impl.ActorRef{chain[1], chain[0]}},
		{name: "extra hop", actorSubj: "carol", chain: refs(3)},
		{name: "wrong hop", actorSubj: "carol", chain: []impl.ActorRef{chain[0], actorRef("mallory", testNow.Add(10*time.Minute))}},
	}
	for i, testCase := range cases {
		actor := mustMintActor(t, gate, actorSpec(fmt.Sprintf("actor-17-%d", i), testCase.actorSubj, testCase.chain))
		request := baseExchange(subject.Raw)
		request.ActorToken = actor.Raw
		request.ActorTokenType = impl.TokenTypeJWT
		if _, err := gate.Exchange(request); !errors.Is(err, impl.ErrActorChainMismatch) {
			t.Fatalf("case %q: error = %v, want ErrActorChainMismatch", testCase.name, err)
		}
	}
	duplicateActor := mustMintActor(t, gate, actorSpec("actor-17-duplicate", "bob", chain))
	duplicateRequest := baseExchange(subject.Raw)
	duplicateRequest.ActorToken = duplicateActor.Raw
	duplicateRequest.ActorTokenType = impl.TokenTypeJWT
	if _, err := gate.Exchange(duplicateRequest); !errors.Is(err, impl.ErrActorChainMismatch) && !errors.Is(err, impl.ErrActorTokenInvalid) {
		t.Fatalf("duplicate actor error = %v, want chain mismatch or invalid actor", err)
	}
	if _, ok := gate.ReplayRecord(subject.Claims.JTI); ok {
		t.Fatal("a chain-mismatch rejection must not consume the subject jti")
	}
	validActor := mustMintActor(t, gate, actorSpec("actor-17-valid", "carol", chain))
	validRequest := baseExchange(subject.Raw)
	validRequest.ActorToken = validActor.Raw
	validRequest.ActorTokenType = impl.TokenTypeJWT
	issued := mustExchange(t, gate, validRequest)
	if len(issued.ActorChain) != 3 || issued.ActorChain[2].Subject != "carol" {
		t.Fatalf("ActorChain = %v, want alice, bob, carol", issued.ActorChain)
	}
}

// Test 18
func TestExchangePreservesExistingChainWithoutActor(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	twoHop := refs(2)
	twoSpec := subjectSpec("subject-18-two", 5*time.Minute)
	twoSpec.ActorChain = twoHop
	twoSubject := mustMintSubject(t, gate, twoSpec)
	twoIssued := mustExchange(t, gate, baseExchange(twoSubject.Raw))
	if len(twoIssued.ActorChain) != 2 {
		t.Fatalf("two-hop chain length = %d, want 2", len(twoIssued.ActorChain))
	}
	fourHop := refs(impl.ActorChainMaxHops)
	fourSpec := subjectSpec("subject-18-four", 5*time.Minute)
	fourSpec.ActorChain = fourHop
	fourSubject := mustMintSubject(t, gate, fourSpec)
	fourIssued := mustExchange(t, gate, baseExchange(fourSubject.Raw))
	if len(fourIssued.ActorChain) != impl.ActorChainMaxHops {
		t.Fatalf("four-hop chain length = %d, want %d", len(fourIssued.ActorChain), impl.ActorChainMaxHops)
	}
	fiveSpec := subjectSpec("subject-18-five", 5*time.Minute)
	fiveSpec.ActorChain = refs(5)
	if _, err := gate.MintSubjectToken(fiveSpec); !errors.Is(err, impl.ErrActorChainTooDeep) {
		t.Fatalf("five-hop mint error = %v, want ErrActorChainTooDeep", err)
	}
}

// Test 19
func TestExchangeReplayIsSingleUse(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subject := mustMintSubject(t, gate, subjectSpec("subject-19", 5*time.Minute))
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
	actor := mustMintActor(t, gate, actorSpec("actor-19", "svc-a", nil))
	differentActor := baseExchange(subject.Raw)
	differentActor.ActorToken = actor.Raw
	differentActor.ActorTokenType = impl.TokenTypeJWT
	if _, err := gate.Exchange(differentActor); !errors.Is(err, impl.ErrReplay) {
		t.Fatalf("different actor replay error = %v, want ErrReplay", err)
	}
	record, ok := gate.ReplayRecord(subject.Claims.JTI)
	if !ok || record.IssuedJTI != first.JTI {
		t.Fatalf("ReplayRecord = (%+v, %v), want issued jti %q", record, ok, first.JTI)
	}
}

// Test 20
func TestReplayLedgerCapacityAndEviction8192(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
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
	if after.ReplayEntries > impl.ReplayLedgerMaxEntries {
		t.Fatalf("ReplayEntries = %d, exceeds the hard limit", after.ReplayEntries)
	}
	if after.ReplayEntries != 1 {
		t.Fatalf("ReplayEntries after eviction = %d, want 1", after.ReplayEntries)
	}
}

// Test 21
func TestConcurrentSameExchangeSucceedsOnce(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subject := mustMintSubject(t, gate, subjectSpec("subject-21", 5*time.Minute))
	request := baseExchange(subject.Raw)
	results := runConcurrent(t, 128, func(int) error {
		_, err := gate.Exchange(request)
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
			t.Fatalf("unexpected concurrent exchange error: %v", result.err)
		}
	}
	if success != 1 {
		t.Fatalf("successful exchanges = %d, want exactly 1", success)
	}
	if replay != 127 {
		t.Fatalf("replay rejections = %d, want 127", replay)
	}
	stats := gate.Stats()
	if stats.Exchanges != 128 || stats.Accepted != 1 || stats.ReplayRejected != 127 || stats.IssuedTokens != 1 {
		t.Fatalf("stats = %+v, want one accepted and 127 replay rejections", stats)
	}
	if got := p99(durations); got > impl.ExchangeP99Budget {
		t.Fatalf("p99 exchange latency = %v, exceeds %v", got, impl.ExchangeP99Budget)
	}
}

// Test 22
func TestConcurrentDistinctActorsSameSubjectSucceedsOnce(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subject := mustMintSubject(t, gate, subjectSpec("subject-22", 5*time.Minute))
	actors := make([]impl.MintedToken, 0, 64)
	for i := 0; i < 64; i++ {
		actors = append(actors, mustMintActor(t, gate, actorSpec(fmt.Sprintf("actor-22-%d", i), fmt.Sprintf("svc-%d", i), nil)))
	}
	results := runConcurrent(t, 64, func(id int) error {
		request := baseExchange(subject.Raw)
		request.ActorToken = actors[id].Raw
		request.ActorTokenType = impl.TokenTypeJWT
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
			t.Fatalf("unexpected concurrent actor exchange error: %v", result.err)
		}
	}
	if success != 1 || replay != 63 {
		t.Fatalf("success/replay = (%d, %d), want (1, 63)", success, replay)
	}
	if stats := gate.Stats(); stats.Accepted != 1 || stats.IssuedTokens != 1 {
		t.Fatalf("stats = %+v, want one issued token", stats)
	}
}

// Test 23
func TestConcurrentMixedExchangeLinearizes(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	jobs := make([]exchangeJob, 0, 1024)
	for i := 0; i < 512; i++ {
		spec := subjectSpec(fmt.Sprintf("mixed-valid-%d", i), time.Minute)
		spec.Scopes = []string{"read"}
		subject := mustMintSubject(t, gate, spec)
		jobs = append(jobs, exchangeJob{req: baseExchange(subject.Raw)})
	}
	for i := 0; i < 512; i++ {
		spec := subjectSpec(fmt.Sprintf("mixed-invalid-%d", i), time.Minute)
		spec.Audience = []string{testEndpointAudience, testAudienceOrders}
		subject := mustMintSubject(t, gate, spec)
		request := baseExchange(subject.Raw)
		request.Audience = []string{testAudienceInventory}
		jobs = append(jobs, exchangeJob{req: request, want: impl.ErrAudienceMismatch})
	}
	jobsCh := make(chan exchangeJob)
	resultsCh := make(chan jobResult, len(jobs))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for worker := 0; worker < 32; worker++ {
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
		t.Fatal("mixed concurrent exchange operation timed out")
	}
	accepted, rejected := 0, 0
	durations := make([]time.Duration, 0, len(jobs))
	for result := range resultsCh {
		durations = append(durations, result.elapsed)
		if result.job.want == nil {
			if result.err != nil {
				t.Fatalf("valid exchange failed: %v", result.err)
			}
			accepted++
			continue
		}
		if !errors.Is(result.err, result.job.want) {
			t.Fatalf("invalid exchange error = %v, want %v", result.err, result.job.want)
		}
		rejected++
	}
	if accepted != 512 || rejected != 512 {
		t.Fatalf("accepted/rejected = (%d, %d), want (512, 512)", accepted, rejected)
	}
	stats := gate.Stats()
	if stats.Exchanges != 1024 || stats.Accepted != 512 || stats.Rejected != 512 || stats.AudienceRejected != 512 {
		t.Fatalf("stats = %+v, want 512 accepted and 512 audience rejections", stats)
	}
	if stats.ReplayEntries != 512 {
		t.Fatalf("ReplayEntries = %d, want 512", stats.ReplayEntries)
	}
	if got := p99(durations); got > impl.ExchangeP99Budget {
		t.Fatalf("p99 mixed exchange latency = %v, exceeds %v", got, impl.ExchangeP99Budget)
	}
}

// Test 24
func TestKeyGenerationMismatchRejected(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	baseKey := impl.SigningKey{
		KeyID:      "key-2",
		Generation: 2,
		Secret:     testSecret(),
		NotBefore:  testNow,
		NotAfter:   testNow.Add(time.Hour),
	}
	cases := []struct {
		name string
		key  impl.SigningKey
		want error
	}{
		{name: "duplicate key id", key: func() impl.SigningKey { k := baseKey; k.KeyID = "key-1"; return k }(), want: impl.ErrKeyGeneration},
		{name: "reused generation", key: func() impl.SigningKey { k := baseKey; k.Generation = 1; return k }(), want: impl.ErrKeyGeneration},
		{name: "skipped generation", key: func() impl.SigningKey { k := baseKey; k.Generation = 3; return k }(), want: impl.ErrKeyGeneration},
		{name: "zero generation", key: func() impl.SigningKey { k := baseKey; k.Generation = 0; return k }(), want: impl.ErrKeyGeneration},
		{name: "short secret", key: func() impl.SigningKey { k := baseKey; k.Secret = []byte("short"); return k }(), want: impl.ErrInvalidConfig},
		{name: "empty key id", key: func() impl.SigningKey { k := baseKey; k.KeyID = ""; return k }(), want: impl.ErrInvalidConfig},
		{name: "inverted validity", key: func() impl.SigningKey { k := baseKey; k.NotAfter = k.NotBefore.Add(-time.Second); return k }(), want: impl.ErrInvalidConfig},
	}
	for _, testCase := range cases {
		if err := gate.InstallSigningKey(testCase.key); !errors.Is(err, testCase.want) {
			t.Fatalf("%s: error = %v, want %v", testCase.name, err, testCase.want)
		}
		infos := gate.KeyInfo()
		if len(infos) != 1 || activeKeyID(infos) != "key-1" {
			t.Fatalf("%s: keys = %+v, want only active key-1", testCase.name, infos)
		}
	}
	if err := gate.InstallSigningKey(baseKey); err != nil {
		t.Fatalf("valid next generation failed: %v", err)
	}
	infos := gate.KeyInfo()
	if len(infos) != 2 || activeKeyID(infos) != "key-2" {
		t.Fatalf("keys = %+v, want active key-2 with key-1 retained", infos)
	}
}

// Test 25
func TestKeyRotationOverlapAndRetirement(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	firstSubject := mustMintSubject(t, gate, subjectSpec("subject-25-first", 10*time.Minute))
	firstToken := mustExchange(t, gate, baseExchange(firstSubject.Raw))
	if firstToken.KeyID != "key-1" || firstToken.KeyGeneration != 1 {
		t.Fatalf("first token key = (%q, %d), want (key-1, 1)", firstToken.KeyID, firstToken.KeyGeneration)
	}
	secondKey := impl.SigningKey{
		KeyID:      "key-2",
		Generation: 2,
		Secret:     testSecret(),
		NotBefore:  testNow.Add(-time.Minute),
		NotAfter:   testNow.Add(24 * time.Hour),
	}
	if err := gate.InstallSigningKey(secondKey); err != nil {
		t.Fatalf("InstallSigningKey(key-2) failed: %v", err)
	}
	secondSubject := mustMintSubject(t, gate, subjectSpec("subject-25-second", 5*time.Minute))
	secondToken := mustExchange(t, gate, baseExchange(secondSubject.Raw))
	if secondToken.KeyID != "key-2" || secondToken.KeyGeneration != 2 {
		t.Fatalf("second token key = (%q, %d), want (key-2, 2)", secondToken.KeyID, secondToken.KeyGeneration)
	}
	if _, err := gate.VerifyAccessToken(firstToken.AccessToken, ordersCheck()); err != nil {
		t.Fatalf("overlap must keep the old key usable: %v", err)
	}
	if err := gate.RetireSigningKey("key-1"); !errors.Is(err, impl.ErrKeyInUse) {
		t.Fatalf("retiring an in-use key error = %v, want ErrKeyInUse", err)
	}
	mustSetNow(t, gate, testNow.Add(11*time.Minute))
	if err := gate.RetireSigningKey("key-1"); err != nil {
		t.Fatalf("retiring the expired key failed: %v", err)
	}
	if _, err := gate.VerifyAccessToken(firstToken.AccessToken, ordersCheck()); err == nil {
		t.Fatal("a token from the retired key must not verify")
	}
	if err := gate.RetireSigningKey("key-2"); !errors.Is(err, impl.ErrKeyInUse) {
		t.Fatalf("retiring the active key error = %v, want ErrKeyInUse", err)
	}
	if infos := gate.KeyInfo(); len(infos) != 1 || activeKeyID(infos) != "key-2" {
		t.Fatalf("keys after retirement = %+v, want only key-2", infos)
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
	if !ok || !record.Revoked || record.RevocationReason != "compromised" {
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
	if stats := gate.Stats(); stats.RevokedRejected == 0 {
		t.Fatalf("RevokedRejected = 0, want a counter bump")
	}
}

// Test 27
func TestSnapshotRoundTripPreservesState(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subjectA := mustMintSubject(t, gate, subjectSpec("subject-27-a", 5*time.Minute))
	tokenA := mustExchange(t, gate, baseExchange(subjectA.Raw))
	subjectB := mustMintSubject(t, gate, subjectSpec("subject-27-b", 5*time.Minute))
	tokenB := mustExchange(t, gate, baseExchange(subjectB.Raw))
	if err := gate.RevokeAccessToken(tokenB.JTI, "incident"); err != nil {
		t.Fatalf("RevokeAccessToken() failed: %v", err)
	}
	subjectC := mustMintSubject(t, gate, subjectSpec("subject-27-c", 5*time.Minute))
	tokenC := mustExchange(t, gate, baseExchange(subjectC.Raw))
	snapshot := mustSnapshot(t, gate)
	generation := gate.SnapshotGeneration()
	statsBefore := gate.Stats()
	fresh := newGate(t, testConfig())
	if err := fresh.Restore(snapshot); err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}
	if fresh.SnapshotGeneration() != generation {
		t.Fatalf("SnapshotGeneration() = %d, want %d", fresh.SnapshotGeneration(), generation)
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
	if _, err := fresh.Exchange(baseExchange(subjectA.Raw)); !errors.Is(err, impl.ErrReplay) {
		t.Fatalf("restored replay A error = %v, want ErrReplay", err)
	}
	if _, err := fresh.Exchange(baseExchange(subjectC.Raw)); !errors.Is(err, impl.ErrReplay) {
		t.Fatalf("restored replay C error = %v, want ErrReplay", err)
	}
	statsAfterRestore := fresh.Stats()
	if statsAfterRestore.Accepted != statsBefore.Accepted || statsAfterRestore.ReplayEntries != statsBefore.ReplayEntries {
		t.Fatalf("restored stats = %+v, want accepted=%d replayEntries=%d", statsAfterRestore, statsBefore.Accepted, statsBefore.ReplayEntries)
	}
	for _, info := range fresh.KeyInfo() {
		if info.Active && (info.KeyID != "key-1" || info.Generation != 1) {
			t.Fatalf("restored active key = %+v, want key-1 generation 1", info)
		}
	}
	newSubject := mustMintSubject(t, fresh, subjectSpec("subject-27-new", 5*time.Minute))
	mustExchange(t, fresh, baseExchange(newSubject.Raw))
}

// Test 28
func TestSnapshotRestoreFailureIsAtomic(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subjectA := mustMintSubject(t, gate, subjectSpec("subject-28-a", 5*time.Minute))
	tokenA := mustExchange(t, gate, baseExchange(subjectA.Raw))
	subjectB := mustMintSubject(t, gate, subjectSpec("subject-28-b", 5*time.Minute))
	tokenB := mustExchange(t, gate, baseExchange(subjectB.Raw))
	if err := gate.RevokeAccessToken(tokenB.JTI, "incident"); err != nil {
		t.Fatalf("RevokeAccessToken() failed: %v", err)
	}
	subjectC := mustMintSubject(t, gate, subjectSpec("subject-28-c", 5*time.Minute))
	snapshot := mustSnapshot(t, gate)
	statsBefore := gate.Stats()
	keysBefore := gate.KeyInfo()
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
		if _, err := gate.VerifyAccessToken(tokenA.AccessToken, ordersCheck()); err != nil {
			t.Fatalf("corruption %d: existing token was damaged: %v", i, err)
		}
		if _, err := gate.VerifyAccessToken(tokenB.AccessToken, ordersCheck()); !errors.Is(err, impl.ErrTokenRevoked) {
			t.Fatalf("corruption %d: revocation state was damaged: %v", i, err)
		}
		if _, err := gate.Exchange(baseExchange(subjectA.Raw)); !errors.Is(err, impl.ErrReplay) {
			t.Fatalf("corruption %d: replay record was damaged: %v", i, err)
		}
		if infos := gate.KeyInfo(); !reflect.DeepEqual(infos, keysBefore) {
			t.Fatalf("corruption %d: key set changed to %+v", i, infos)
		}
		stats := gate.Stats()
		if stats.Accepted != statsBefore.Accepted || stats.ReplayEntries != statsBefore.ReplayEntries {
			t.Fatalf("corruption %d: exchange state changed: %+v", i, stats)
		}
	}
	if stats := gate.Stats(); stats.SnapshotFailures != len(corruptions) {
		t.Fatalf("SnapshotFailures = %d, want %d", stats.SnapshotFailures, len(corruptions))
	}
	mustExchange(t, gate, baseExchange(subjectC.Raw))
}

// Test 29
func TestSnapshotStaleRollbackRejected(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	subjectOne := mustMintSubject(t, gate, subjectSpec("subject-29-one", 5*time.Minute))
	tokenOne := mustExchange(t, gate, baseExchange(subjectOne.Raw))
	firstSnapshot := mustSnapshot(t, gate)
	firstGeneration := gate.SnapshotGeneration()
	subjectTwo := mustMintSubject(t, gate, subjectSpec("subject-29-two", 5*time.Minute))
	tokenTwo := mustExchange(t, gate, baseExchange(subjectTwo.Raw))
	subjectThree := mustMintSubject(t, gate, subjectSpec("subject-29-three", 5*time.Minute))
	tokenThree := mustExchange(t, gate, baseExchange(subjectThree.Raw))
	secondSnapshot := mustSnapshot(t, gate)
	if gate.SnapshotGeneration() <= firstGeneration {
		t.Fatalf("snapshot generation did not advance: %d", gate.SnapshotGeneration())
	}
	if err := gate.Restore(firstSnapshot); !errors.Is(err, impl.ErrSnapshotStale) {
		t.Fatalf("stale restore error = %v, want ErrSnapshotStale", err)
	}
	for _, token := range []impl.IssuedToken{tokenOne, tokenTwo, tokenThree} {
		if _, err := gate.VerifyAccessToken(token.AccessToken, ordersCheck()); err != nil {
			t.Fatalf("stale restore damaged token %q: %v", token.JTI, err)
		}
	}
	if _, err := gate.Exchange(baseExchange(subjectTwo.Raw)); !errors.Is(err, impl.ErrReplay) {
		t.Fatalf("stale restore damaged replay state: %v", err)
	}
	if err := gate.Restore(secondSnapshot); err != nil {
		t.Fatalf("current snapshot restore failed: %v", err)
	}
	otherConfig := testConfig()
	otherConfig.Issuer = "https://other.example"
	otherConfig.TokenEndpointAudience = "https://other.example/token"
	other := newGate(t, otherConfig)
	if err := other.Restore(secondSnapshot); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("foreign snapshot error = %v, want ErrInvalidConfig", err)
	}
	if infos := other.KeyInfo(); len(infos) != 0 {
		t.Fatalf("foreign snapshot partially populated keys: %+v", infos)
	}
}

// Test 30
func TestBoundaryInputsAndLimits(t *testing.T) {
	gate := newGateWithKey(t, testConfig())
	emptySubject := baseExchange("")
	emptySubject.SubjectTokenType = impl.TokenTypeAccessToken
	emptySubject.RequestedTokenType = impl.TokenTypeAccessToken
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
	missingActorType := baseExchange(subject.Raw)
	missingActorType.ActorToken = actor.Raw
	missingActorType.ActorTokenType = ""
	if _, err := gate.Exchange(missingActorType); !errors.Is(err, impl.ErrTokenTypeUnsupported) {
		t.Fatalf("missing actor type error = %v, want ErrTokenTypeUnsupported", err)
	}
	scopes := make([]string, 16)
	for i := range scopes {
		scopes[i] = fmt.Sprintf("scope-%d", i)
	}
	maxSpec := subjectSpec("subject-30-max", 5*time.Minute)
	maxSpec.Scopes = scopes
	maxSubject := mustMintSubject(t, gate, maxSpec)
	maxRequest := baseExchange(maxSubject.Raw)
	maxRequest.Scopes = append([]string(nil), scopes...)
	maxIssued := mustExchange(t, gate, maxRequest)
	if fields := strings.Fields(maxIssued.Scope); len(fields) != 16 {
		t.Fatalf("exact-limit scope count = %d, want 16", len(fields))
	}
}
