package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-tpm-quote-attestation"
)

func testQuoteConfig() impl.QuoteConfig {
	return impl.QuoteConfig{
		MaxAKs:         4,
		MaxPolicies:    4,
		MaxNonces:      8,
		MaxSkew:        2,
		MaxComparisons: 3,
	}
}

func registerTestAK(t *testing.T, v *impl.QuoteVerifier, host, akID string, generation uint64) impl.AttestationKey {
	t.Helper()
	key, err := v.RegisterAK(host, akID, generation)
	if err != nil {
		t.Fatalf("RegisterAK(%q) failed: %v", akID, err)
	}
	return key
}

func publishTestPolicy(t *testing.T, v *impl.QuoteVerifier, policyID, digest string) impl.PCRPolicy {
	t.Helper()
	policy, err := v.PublishPCRPolicy(policyID, digest)
	if err != nil {
		t.Fatalf("PublishPCRPolicy(%q) failed: %v", policyID, err)
	}
	return policy
}

func beginTestNonce(t *testing.T, v *impl.QuoteVerifier, akID string, round uint64) impl.QuoteNonce {
	t.Helper()
	nonce, err := v.BeginNonce(akID, round)
	if err != nil {
		t.Fatalf("BeginNonce(%q) failed: %v", akID, err)
	}
	return nonce
}

func TestRegisterAKRecordsGeneration(t *testing.T) {
	v := impl.NewQuoteVerifier(testQuoteConfig())
	key := registerTestAK(t, v, "host-1", "ak-1", 3)
	if key.ID != "ak-1" || key.Host != "host-1" || key.Generation != 3 || key.State != impl.AKActive {
		t.Fatalf("key = %+v, want an active generation-three key for host-1", key)
	}
	view, ok := v.AKView("ak-1")
	if !ok || view.Generation != 3 || view.Host != "host-1" {
		t.Fatalf("AKView = %+v/%v, want the registered key", view, ok)
	}
	keys, err := v.HostAKs("host-1")
	if err != nil {
		t.Fatalf("HostAKs failed: %v", err)
	}
	if len(keys) != 1 || keys[0].ID != "ak-1" {
		t.Fatalf("host keys = %+v, want ak-1", keys)
	}
	if stats := v.Stats(); stats.AKs != 1 || stats.ActiveAKs != 1 {
		t.Fatalf("stats = %+v, want one active key", stats)
	}
}

func TestConfigureReplacesQuoteLimits(t *testing.T) {
	v := impl.NewQuoteVerifier(testQuoteConfig())
	cfg := impl.QuoteConfig{
		MaxAKs:         6,
		MaxPolicies:    8,
		MaxNonces:      12,
		MaxSkew:        4,
		MaxComparisons: 5,
	}
	if err := v.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := v.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		registerTestAK(t, v, fmt.Sprintf("host-%d", i), fmt.Sprintf("ak-%d", i), uint64(i+1))
	}
	if stats := v.Stats(); stats.AKs != 6 || stats.ActiveAKs != 6 {
		t.Fatalf("stats = %+v, want six active keys under the new limits", stats)
	}
}

func TestPublishPCRPolicyIsVisible(t *testing.T) {
	v := impl.NewQuoteVerifier(testQuoteConfig())
	policy := publishTestPolicy(t, v, "policy-1", "sha256:abc")
	if policy.ID != "policy-1" || policy.Digest != "sha256:abc" || policy.State != impl.PCRPolicyActive {
		t.Fatalf("policy = %+v, want an active policy with the published digest", policy)
	}
	view, ok := v.PCRPolicyView("policy-1")
	if !ok || view.Digest != "sha256:abc" || view.State != impl.PCRPolicyActive {
		t.Fatalf("PCRPolicyView = %+v/%v, want the published policy", view, ok)
	}
	if count := v.PolicyCount(); count != 1 {
		t.Fatalf("policy count = %d, want 1", count)
	}
	if stats := v.Stats(); stats.Policies != 1 || stats.ActivePolicies != 1 {
		t.Fatalf("stats = %+v, want one active policy", stats)
	}
}

func TestVerifyQuoteAcceptsMatchingDigest(t *testing.T) {
	v := impl.NewQuoteVerifier(testQuoteConfig())
	registerTestAK(t, v, "host-1", "ak-1", 3)
	publishTestPolicy(t, v, "policy-1", "sha256:abc")
	nonce := beginTestNonce(t, v, "ak-1", 10)
	result, err := v.VerifyQuote("ak-1", "policy-1", nonce.ID, "sha256:abc", 3, 10)
	if err != nil {
		t.Fatalf("VerifyQuote failed: %v", err)
	}
	if !result.Accepted || result.AK != "ak-1" || result.Policy != "policy-1" || result.Nonce != nonce.ID {
		t.Fatalf("result = %+v, want an accepted quote for ak-1 and policy-1", result)
	}
	view, ok := v.NonceView(nonce.ID)
	if !ok || view.State != impl.NonceConsumed {
		t.Fatalf("nonce = %+v/%v, want the consumed state", view, ok)
	}
	stats := v.Stats()
	if stats.Accepted != 1 || stats.PendingNonces != 0 {
		t.Fatalf("stats = %+v, want one acceptance and no pending nonce", stats)
	}
	if stats.Comparisons == 0 || stats.Comparisons > v.Config().MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, v.Config().MaxComparisons)
	}
}

func TestBeginNonceIsPending(t *testing.T) {
	v := impl.NewQuoteVerifier(testQuoteConfig())
	registerTestAK(t, v, "host-1", "ak-1", 1)
	nonce := beginTestNonce(t, v, "ak-1", 10)
	if nonce.ID == "" || nonce.AK != "ak-1" || nonce.Round != 10 || nonce.State != impl.NoncePending {
		t.Fatalf("nonce = %+v, want a pending nonce for ak-1", nonce)
	}
	view, ok := v.NonceView(nonce.ID)
	if !ok || view.State != impl.NoncePending {
		t.Fatalf("NonceView = %+v/%v, want the pending nonce", view, ok)
	}
	if stats := v.Stats(); stats.Nonces != 1 || stats.PendingNonces != 1 {
		t.Fatalf("stats = %+v, want one pending nonce", stats)
	}
	if err := v.CancelNonce(nonce.ID); err != nil {
		t.Fatalf("CancelNonce failed: %v", err)
	}
	view, ok = v.NonceView(nonce.ID)
	if !ok || view.State != impl.NonceCancelled {
		t.Fatalf("nonce after cancel = %+v/%v, want cancelled", view, ok)
	}
}

func TestRevokeAKStopsVerification(t *testing.T) {
	v := impl.NewQuoteVerifier(testQuoteConfig())
	registerTestAK(t, v, "host-1", "ak-1", 2)
	publishTestPolicy(t, v, "policy-1", "sha256:abc")
	nonce := beginTestNonce(t, v, "ak-1", 10)
	if err := v.RevokeAK("ak-1"); err != nil {
		t.Fatalf("RevokeAK failed: %v", err)
	}
	view, ok := v.AKView("ak-1")
	if !ok || view.State != impl.AKRevoked {
		t.Fatalf("key = %+v/%v, want the revoked state", view, ok)
	}
	if _, err := v.VerifyQuote("ak-1", "policy-1", nonce.ID, "sha256:abc", 2, 10); !errors.Is(err, impl.ErrAKRevoked) {
		t.Fatalf("revoked key error = %v, want ErrAKRevoked", err)
	}
	if err := v.ActivateAK("ak-1"); err != nil {
		t.Fatalf("ActivateAK failed: %v", err)
	}
	if _, err := v.VerifyQuote("ak-1", "policy-1", nonce.ID, "sha256:abc", 2, 10); err != nil {
		t.Fatalf("verification after reactivation failed: %v", err)
	}
}

func TestGenerationMismatchRejected(t *testing.T) {
	v := impl.NewQuoteVerifier(testQuoteConfig())
	registerTestAK(t, v, "host-1", "ak-1", 3)
	publishTestPolicy(t, v, "policy-1", "sha256:abc")
	nonce := beginTestNonce(t, v, "ak-1", 10)
	if _, err := v.VerifyQuote("ak-1", "policy-1", nonce.ID, "sha256:abc", 4, 10); !errors.Is(err, impl.ErrAKGeneration) {
		t.Fatalf("wrong generation error = %v, want ErrAKGeneration", err)
	}
	if _, err := v.VerifyQuote("ak-1", "policy-1", nonce.ID, "sha256:abc", 3, 10); err != nil {
		t.Fatalf("correct generation failed: %v", err)
	}
}

func TestRegisterRejectsDuplicateAndBadArgument(t *testing.T) {
	v := impl.NewQuoteVerifier(testQuoteConfig())
	registerTestAK(t, v, "host-1", "ak-1", 1)
	if _, err := v.RegisterAK("", "ak-2", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty host error = %v, want ErrInvalidArgument", err)
	}
	if _, err := v.RegisterAK("host-2", "", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty key error = %v, want ErrInvalidArgument", err)
	}
	if _, err := v.RegisterAK("host-2", "ak-1", 1); !errors.Is(err, impl.ErrAKExists) {
		t.Fatalf("duplicate key error = %v, want ErrAKExists", err)
	}
	if err := v.RevokeAK("ghost"); !errors.Is(err, impl.ErrAKNotFound) {
		t.Fatalf("unknown key error = %v, want ErrAKNotFound", err)
	}
	if stats := v.Stats(); stats.AKs != 1 {
		t.Fatalf("stats = %+v, want the original key only", stats)
	}
}

func TestVerifyRejectsPCRMismatch(t *testing.T) {
	v := impl.NewQuoteVerifier(testQuoteConfig())
	registerTestAK(t, v, "host-1", "ak-1", 2)
	publishTestPolicy(t, v, "policy-1", "sha256:abc")
	nonce := beginTestNonce(t, v, "ak-1", 10)
	if _, err := v.VerifyQuote("ak-1", "policy-1", nonce.ID, "sha256:def", 2, 10); !errors.Is(err, impl.ErrPCRMismatch) {
		t.Fatalf("mismatched digest error = %v, want ErrPCRMismatch", err)
	}
	view, ok := v.NonceView(nonce.ID)
	if !ok || view.State != impl.NoncePending {
		t.Fatalf("nonce = %+v/%v, want it still pending after a mismatch", view, ok)
	}
	if _, err := v.VerifyQuote("ak-1", "policy-1", nonce.ID, "sha256:abc", 2, 10); err != nil {
		t.Fatalf("matching digest failed: %v", err)
	}
	if stats := v.Stats(); stats.PCRMismatches != 1 || stats.Accepted != 1 {
		t.Fatalf("stats = %+v, want one mismatch and one acceptance", stats)
	}
}

func TestNonceCannotBeReused(t *testing.T) {
	v := impl.NewQuoteVerifier(testQuoteConfig())
	registerTestAK(t, v, "host-1", "ak-1", 2)
	publishTestPolicy(t, v, "policy-1", "sha256:abc")
	nonce := beginTestNonce(t, v, "ak-1", 10)
	if _, err := v.VerifyQuote("ak-1", "policy-1", nonce.ID, "sha256:abc", 2, 10); err != nil {
		t.Fatalf("first verification failed: %v", err)
	}
	if _, err := v.VerifyQuote("ak-1", "policy-1", nonce.ID, "sha256:abc", 2, 10); !errors.Is(err, impl.ErrNonceConsumed) {
		t.Fatalf("second verification error = %v, want ErrNonceConsumed", err)
	}
	if stats := v.Stats(); stats.Accepted != 1 {
		t.Fatalf("stats = %+v, want one acceptance", stats)
	}
}

func TestStaleNonceRejected(t *testing.T) {
	v := impl.NewQuoteVerifier(testQuoteConfig())
	registerTestAK(t, v, "host-1", "ak-1", 2)
	publishTestPolicy(t, v, "policy-1", "sha256:abc")
	nonce := beginTestNonce(t, v, "ak-1", 10)
	if _, err := v.VerifyQuote("ak-1", "policy-1", nonce.ID, "sha256:abc", 2, 13); !errors.Is(err, impl.ErrNonceExpired) {
		t.Fatalf("stale nonce error = %v, want ErrNonceExpired", err)
	}
	if stats := v.Stats(); stats.StaleNonces != 1 || stats.Accepted != 0 {
		t.Fatalf("stats = %+v, want one stale rejection", stats)
	}
}

func TestAKCapacityIsEnforced(t *testing.T) {
	cfg := testQuoteConfig()
	cfg.MaxAKs = 2
	v := impl.NewQuoteVerifier(cfg)
	registerTestAK(t, v, "host-1", "ak-1", 1)
	registerTestAK(t, v, "host-2", "ak-2", 1)
	if _, err := v.RegisterAK("host-3", "ak-3", 1); !errors.Is(err, impl.ErrAKCap) {
		t.Fatalf("key over capacity error = %v, want ErrAKCap", err)
	}
	if stats := v.Stats(); stats.AKs != 2 {
		t.Fatalf("stats = %+v, want two keys", stats)
	}
	if err := v.RevokeAK("ak-1"); err != nil {
		t.Fatalf("RevokeAK failed: %v", err)
	}
	registerTestAK(t, v, "host-3", "ak-3", 1)
	if stats := v.Stats(); stats.AKs != 3 || stats.ActiveAKs != 2 {
		t.Fatalf("stats = %+v, want three keys and two active", stats)
	}
}

func TestPolicyCapacityAndComparisonBudget(t *testing.T) {
	cfg := testQuoteConfig()
	cfg.MaxPolicies = 2
	v := impl.NewQuoteVerifier(cfg)
	publishTestPolicy(t, v, "policy-1", "sha256:one")
	publishTestPolicy(t, v, "policy-2", "sha256:two")
	if _, err := v.PublishPCRPolicy("policy-3", "sha256:three"); !errors.Is(err, impl.ErrPolicyCap) {
		t.Fatalf("policy over capacity error = %v, want ErrPolicyCap", err)
	}
	if err := v.RetirePCRPolicy("policy-1"); err != nil {
		t.Fatalf("RetirePCRPolicy failed: %v", err)
	}
	publishTestPolicy(t, v, "policy-3", "sha256:three")
	registerTestAK(t, v, "host-1", "ak-1", 1)
	nonce := beginTestNonce(t, v, "ak-1", 10)
	if _, err := v.VerifyQuote("ak-1", "policy-3", nonce.ID, "sha256:three", 1, 10); err != nil {
		t.Fatalf("verification failed: %v", err)
	}
	if stats := v.Stats(); stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestSnapshotRestoresNonceStates(t *testing.T) {
	v := impl.NewQuoteVerifier(testQuoteConfig())
	registerTestAK(t, v, "host-1", "ak-1", 2)
	publishTestPolicy(t, v, "policy-1", "sha256:abc")
	nonce := beginTestNonce(t, v, "ak-1", 10)
	data, err := v.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewQuoteVerifier(testQuoteConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	key, ok := restored.AKView("ak-1")
	if !ok || key.Generation != 2 || key.State != impl.AKActive {
		t.Fatalf("restored key = %+v/%v, want active generation two", key, ok)
	}
	if _, err := restored.VerifyQuote("ak-1", "policy-1", nonce.ID, "sha256:abc", 2, 10); err != nil {
		t.Fatalf("verification after restore failed: %v", err)
	}
	if _, err := restored.VerifyQuote("ak-1", "policy-1", nonce.ID, "sha256:abc", 2, 10); !errors.Is(err, impl.ErrNonceConsumed) {
		t.Fatalf("replayed nonce after restore error = %v, want ErrNonceConsumed", err)
	}
}

func TestConcurrentQuotesOnDistinctKeys(t *testing.T) {
	v := impl.NewQuoteVerifier(testQuoteConfig())
	publishTestPolicy(t, v, "policy-1", "sha256:shared")
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			host := fmt.Sprintf("host-%02d", i)
			akID := fmt.Sprintf("ak-%02d", i)
			if _, err := v.RegisterAK(host, akID, 1); err != nil {
				errs[i] = err
				return
			}
			nonce, err := v.BeginNonce(akID, uint64(10+i))
			if err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = v.VerifyQuote(akID, "policy-1", nonce.ID, "sha256:shared", 1, uint64(10+i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("quote %d failed: %v", i, err)
		}
	}
	if stats := v.Stats(); stats.AKs != workers || stats.Accepted != workers {
		t.Fatalf("stats = %+v, want %d accepted quotes", stats, workers)
	}
	for i := 0; i < workers; i++ {
		view, ok := v.AKView(fmt.Sprintf("ak-%02d", i))
		if !ok || view.State != impl.AKActive {
			t.Fatalf("key %d = %+v/%v, want active", i, view, ok)
		}
	}
}
