package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-dpop-proof-binding"
)

func testDPoPConfig() impl.DPoPConfig {
	return impl.DPoPConfig{
		MaxKeysPerClient: 4,
		MaxNonces:        8,
		ProofRounds:      2,
		MaxComparisons:   2,
	}
}

func registerTestKey(t *testing.T, g *impl.DPoPGate, client, keyID string, generation uint64) impl.ClientKey {
	t.Helper()
	key, err := g.RegisterKey(client, keyID, generation)
	if err != nil {
		t.Fatalf("RegisterKey(%q) failed: %v", keyID, err)
	}
	return key
}

func issueTestToken(t *testing.T, g *impl.DPoPGate, tokenID, client, keyID, method, uri string) impl.BoundToken {
	t.Helper()
	token, err := g.IssueToken(tokenID, client, keyID, method, uri)
	if err != nil {
		t.Fatalf("IssueToken(%q) failed: %v", tokenID, err)
	}
	return token
}

func beginTestProofNonce(t *testing.T, g *impl.DPoPGate, client string, round uint64) impl.ProofNonce {
	t.Helper()
	nonce, err := g.BeginNonce(client, round)
	if err != nil {
		t.Fatalf("BeginNonce(%q) failed: %v", client, err)
	}
	return nonce
}

func TestRegisterKeyRecordsGeneration(t *testing.T) {
	g := impl.NewDPoPGate(testDPoPConfig())
	key := registerTestKey(t, g, "client-a", "key-1", 3)
	if key.ID != "key-1" || key.Client != "client-a" || key.Generation != 3 || key.State != impl.DPoPKeyActive {
		t.Fatalf("key = %+v, want an active generation-three key for client-a", key)
	}
	view, ok := g.KeyView("key-1")
	if !ok || view.Generation != 3 || view.Client != "client-a" {
		t.Fatalf("KeyView = %+v/%v, want the registered key", view, ok)
	}
	keys, err := g.ClientKeys("client-a")
	if err != nil {
		t.Fatalf("ClientKeys failed: %v", err)
	}
	if len(keys) != 1 || keys[0].ID != "key-1" {
		t.Fatalf("client keys = %+v, want key-1", keys)
	}
	if stats := g.Stats(); stats.Keys != 1 || stats.ActiveKeys != 1 {
		t.Fatalf("stats = %+v, want one active key", stats)
	}
	if _, err := g.RegisterKey("", "key-2", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty client error = %v, want ErrInvalidArgument", err)
	}
	if _, err := g.RegisterKey("client-a", "key-1", 1); !errors.Is(err, impl.ErrKeyExists) {
		t.Fatalf("duplicate key error = %v, want ErrKeyExists", err)
	}
}

func TestConfigureReplacesGateLimits(t *testing.T) {
	g := impl.NewDPoPGate(testDPoPConfig())
	cfg := impl.DPoPConfig{
		MaxKeysPerClient: 6,
		MaxNonces:        12,
		ProofRounds:      4,
		MaxComparisons:   5,
	}
	if err := g.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := g.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		registerTestKey(t, g, fmt.Sprintf("client-%02d", i), fmt.Sprintf("key-%02d", i), 1)
	}
	if stats := g.Stats(); stats.Keys != 6 || stats.ActiveKeys != 6 {
		t.Fatalf("stats = %+v, want six active keys under the new limits", stats)
	}
}

func TestBeginNonceIsPending(t *testing.T) {
	g := impl.NewDPoPGate(testDPoPConfig())
	nonce := beginTestProofNonce(t, g, "client-a", 10)
	if nonce.ID == "" || nonce.Client != "client-a" || nonce.Round != 10 || nonce.State != impl.ProofNoncePending {
		t.Fatalf("nonce = %+v, want a pending nonce for client-a", nonce)
	}
	view, ok := g.NonceView(nonce.ID)
	if !ok || view.State != impl.ProofNoncePending {
		t.Fatalf("NonceView = %+v/%v, want the pending nonce", view, ok)
	}
	if stats := g.Stats(); stats.Nonces != 1 {
		t.Fatalf("stats = %+v, want one nonce", stats)
	}
}

func TestIssueTokenBindsKey(t *testing.T) {
	g := impl.NewDPoPGate(testDPoPConfig())
	registerTestKey(t, g, "client-a", "key-1", 1)
	token := issueTestToken(t, g, "tok-1", "client-a", "key-1", "POST", "https://api.example/transfer")
	if token.ID != "tok-1" || token.Client != "client-a" || token.Key != "key-1" || token.Generation != 1 || token.Method != "POST" || token.URI != "https://api.example/transfer" || token.State != impl.BoundTokenActive {
		t.Fatalf("token = %+v, want a token bound to key-1 and the transfer request", token)
	}
	view, ok := g.TokenView("tok-1")
	if !ok || view.Key != "key-1" || view.Method != "POST" {
		t.Fatalf("TokenView = %+v/%v, want the bound token", view, ok)
	}
	tokens, err := g.ClientTokens("client-a")
	if err != nil {
		t.Fatalf("ClientTokens failed: %v", err)
	}
	if len(tokens) != 1 || tokens[0].ID != "tok-1" {
		t.Fatalf("client tokens = %+v, want tok-1", tokens)
	}
	if stats := g.Stats(); stats.Tokens != 1 || stats.ActiveTokens != 1 {
		t.Fatalf("stats = %+v, want one active token", stats)
	}
}

func TestVerifyProofAccepts(t *testing.T) {
	g := impl.NewDPoPGate(testDPoPConfig())
	registerTestKey(t, g, "client-a", "key-1", 1)
	issueTestToken(t, g, "tok-1", "client-a", "key-1", "POST", "https://api.example/transfer")
	nonce := beginTestProofNonce(t, g, "client-a", 10)
	claim, err := g.VerifyProof("tok-1", "key-1", nonce.ID, "POST", "https://api.example/transfer", 1, 10)
	if err != nil {
		t.Fatalf("VerifyProof failed: %v", err)
	}
	if claim.TokenID != "tok-1" || claim.Client != "client-a" || claim.Key != "key-1" || claim.Method != "POST" || claim.URI != "https://api.example/transfer" {
		t.Fatalf("claim = %+v, want the bound transfer proof", claim)
	}
	view, ok := g.NonceView(nonce.ID)
	if !ok || view.State != impl.ProofNonceConsumed {
		t.Fatalf("nonce = %+v/%v, want the consumed state", view, ok)
	}
	stats := g.Stats()
	if stats.Accepted != 1 || stats.Comparisons == 0 || stats.Comparisons > g.Config().MaxComparisons {
		t.Fatalf("stats = %+v, want one acceptance within the comparison budget", stats)
	}
}

func TestReplayNonceRejected(t *testing.T) {
	g := impl.NewDPoPGate(testDPoPConfig())
	registerTestKey(t, g, "client-a", "key-1", 1)
	issueTestToken(t, g, "tok-1", "client-a", "key-1", "POST", "https://api.example/transfer")
	nonce := beginTestProofNonce(t, g, "client-a", 10)
	if _, err := g.VerifyProof("tok-1", "key-1", nonce.ID, "POST", "https://api.example/transfer", 1, 10); err != nil {
		t.Fatalf("first verification failed: %v", err)
	}
	if _, err := g.VerifyProof("tok-1", "key-1", nonce.ID, "POST", "https://api.example/transfer", 1, 10); !errors.Is(err, impl.ErrNonceConsumed) {
		t.Fatalf("second verification error = %v, want ErrNonceConsumed", err)
	}
	if stats := g.Stats(); stats.Replays != 1 || stats.Accepted != 1 {
		t.Fatalf("stats = %+v, want one replay and one acceptance", stats)
	}
}

func TestKeyMismatchRejected(t *testing.T) {
	g := impl.NewDPoPGate(testDPoPConfig())
	registerTestKey(t, g, "client-a", "key-1", 1)
	registerTestKey(t, g, "client-a", "key-2", 1)
	issueTestToken(t, g, "tok-1", "client-a", "key-1", "POST", "https://api.example/transfer")
	nonce := beginTestProofNonce(t, g, "client-a", 10)
	if _, err := g.VerifyProof("tok-1", "key-2", nonce.ID, "POST", "https://api.example/transfer", 1, 10); !errors.Is(err, impl.ErrKeyMismatch) {
		t.Fatalf("wrong key error = %v, want ErrKeyMismatch", err)
	}
	if stats := g.Stats(); stats.KeyMismatches != 1 {
		t.Fatalf("stats = %+v, want one key mismatch", stats)
	}
	if _, err := g.VerifyProof("tok-1", "key-1", nonce.ID, "POST", "https://api.example/transfer", 1, 10); err != nil {
		t.Fatalf("correct key after a mismatch failed: %v", err)
	}
}

func TestMethodMismatchRejected(t *testing.T) {
	g := impl.NewDPoPGate(testDPoPConfig())
	registerTestKey(t, g, "client-a", "key-1", 1)
	issueTestToken(t, g, "tok-1", "client-a", "key-1", "POST", "https://api.example/transfer")
	nonce := beginTestProofNonce(t, g, "client-a", 10)
	if _, err := g.VerifyProof("tok-1", "key-1", nonce.ID, "GET", "https://api.example/transfer", 1, 10); !errors.Is(err, impl.ErrMethodMismatch) {
		t.Fatalf("wrong method error = %v, want ErrMethodMismatch", err)
	}
	if _, err := g.VerifyProof("tok-1", "key-1", nonce.ID, "POST", "https://api.example/transfer", 1, 10); err != nil {
		t.Fatalf("correct method after a mismatch failed: %v", err)
	}
}

func TestURIMismatchRejected(t *testing.T) {
	g := impl.NewDPoPGate(testDPoPConfig())
	registerTestKey(t, g, "client-a", "key-1", 1)
	issueTestToken(t, g, "tok-1", "client-a", "key-1", "POST", "https://api.example/transfer")
	nonce := beginTestProofNonce(t, g, "client-a", 10)
	if _, err := g.VerifyProof("tok-1", "key-1", nonce.ID, "POST", "https://api.example/other", 1, 10); !errors.Is(err, impl.ErrURIMismatch) {
		t.Fatalf("wrong uri error = %v, want ErrURIMismatch", err)
	}
	if _, err := g.VerifyProof("tok-1", "key-1", nonce.ID, "POST", "https://api.example/transfer", 1, 10); err != nil {
		t.Fatalf("correct uri after a mismatch failed: %v", err)
	}
}

func TestRevokeKeyStopsProof(t *testing.T) {
	g := impl.NewDPoPGate(testDPoPConfig())
	registerTestKey(t, g, "client-a", "key-1", 1)
	issueTestToken(t, g, "tok-1", "client-a", "key-1", "POST", "https://api.example/transfer")
	nonce := beginTestProofNonce(t, g, "client-a", 10)
	if err := g.RevokeKey("key-1"); err != nil {
		t.Fatalf("RevokeKey failed: %v", err)
	}
	view, ok := g.KeyView("key-1")
	if !ok || view.State != impl.DPoPKeyRevoked {
		t.Fatalf("key = %+v/%v, want the revoked state", view, ok)
	}
	if _, err := g.VerifyProof("tok-1", "key-1", nonce.ID, "POST", "https://api.example/transfer", 1, 10); !errors.Is(err, impl.ErrKeyRevoked) {
		t.Fatalf("proof with revoked key error = %v, want ErrKeyRevoked", err)
	}
	if err := g.ActivateKey("key-1"); err != nil {
		t.Fatalf("ActivateKey failed: %v", err)
	}
	if _, err := g.VerifyProof("tok-1", "key-1", nonce.ID, "POST", "https://api.example/transfer", 1, 10); err != nil {
		t.Fatalf("proof after key reactivation failed: %v", err)
	}
}

func TestRevokeTokenStopsProof(t *testing.T) {
	g := impl.NewDPoPGate(testDPoPConfig())
	registerTestKey(t, g, "client-a", "key-1", 1)
	issueTestToken(t, g, "tok-1", "client-a", "key-1", "POST", "https://api.example/transfer")
	nonce := beginTestProofNonce(t, g, "client-a", 10)
	if err := g.RevokeToken("tok-1"); err != nil {
		t.Fatalf("RevokeToken failed: %v", err)
	}
	view, ok := g.TokenView("tok-1")
	if !ok || view.State != impl.BoundTokenRevoked {
		t.Fatalf("token = %+v/%v, want the revoked state", view, ok)
	}
	if _, err := g.VerifyProof("tok-1", "key-1", nonce.ID, "POST", "https://api.example/transfer", 1, 10); !errors.Is(err, impl.ErrTokenRevoked) {
		t.Fatalf("proof with revoked token error = %v, want ErrTokenRevoked", err)
	}
}

func TestKeyCapacityAndComparisonBudget(t *testing.T) {
	cfg := testDPoPConfig()
	cfg.MaxKeysPerClient = 2
	g := impl.NewDPoPGate(cfg)
	first := registerTestKey(t, g, "client-a", "key-1", 1)
	registerTestKey(t, g, "client-a", "key-2", 1)
	if _, err := g.RegisterKey("client-a", "key-3", 1); !errors.Is(err, impl.ErrKeyCap) {
		t.Fatalf("key over capacity error = %v, want ErrKeyCap", err)
	}
	if err := g.RevokeKey(first.ID); err != nil {
		t.Fatalf("RevokeKey failed: %v", err)
	}
	registerTestKey(t, g, "client-a", "key-3", 1)
	issueTestToken(t, g, "tok-1", "client-a", "key-3", "POST", "https://api.example/transfer")
	nonce := beginTestProofNonce(t, g, "client-a", 10)
	if _, err := g.VerifyProof("tok-1", "key-3", nonce.ID, "POST", "https://api.example/transfer", 1, 10); err != nil {
		t.Fatalf("proof failed: %v", err)
	}
	if stats := g.Stats(); stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestNonceCapacityAndExpiry(t *testing.T) {
	cfg := testDPoPConfig()
	cfg.MaxNonces = 2
	g := impl.NewDPoPGate(cfg)
	first := beginTestProofNonce(t, g, "client-a", 10)
	beginTestProofNonce(t, g, "client-a", 10)
	if _, err := g.BeginNonce("client-a", 10); !errors.Is(err, impl.ErrNonceCap) {
		t.Fatalf("nonce over capacity error = %v, want ErrNonceCap", err)
	}
	if err := g.CancelNonce(first.ID); err != nil {
		t.Fatalf("CancelNonce failed: %v", err)
	}
	stale := beginTestProofNonce(t, g, "client-a", 10)
	registerTestKey(t, g, "client-a", "key-1", 1)
	issueTestToken(t, g, "tok-1", "client-a", "key-1", "POST", "https://api.example/transfer")
	if _, err := g.VerifyProof("tok-1", "key-1", stale.ID, "POST", "https://api.example/transfer", 1, 13); !errors.Is(err, impl.ErrNonceExpired) {
		t.Fatalf("stale nonce error = %v, want ErrNonceExpired", err)
	}
	if stats := g.Stats(); stats.Expired != 1 {
		t.Fatalf("stats = %+v, want one expired nonce", stats)
	}
}

func TestSnapshotRestoresNonceAndToken(t *testing.T) {
	g := impl.NewDPoPGate(testDPoPConfig())
	registerTestKey(t, g, "client-a", "key-1", 1)
	issueTestToken(t, g, "tok-1", "client-a", "key-1", "POST", "https://api.example/transfer")
	nonce := beginTestProofNonce(t, g, "client-a", 10)
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewDPoPGate(testDPoPConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	token, ok := restored.TokenView("tok-1")
	if !ok || token.Key != "key-1" || token.Method != "POST" || token.State != impl.BoundTokenActive {
		t.Fatalf("restored token = %+v/%v, want the active bound token", token, ok)
	}
	if _, err := restored.VerifyProof("tok-1", "key-1", nonce.ID, "POST", "https://api.example/transfer", 1, 10); err != nil {
		t.Fatalf("verification after restore failed: %v", err)
	}
	if _, err := restored.VerifyProof("tok-1", "key-1", nonce.ID, "POST", "https://api.example/transfer", 1, 10); !errors.Is(err, impl.ErrNonceConsumed) {
		t.Fatalf("replayed nonce after restore error = %v, want ErrNonceConsumed", err)
	}
}

func TestConcurrentProofsOnDistinctClients(t *testing.T) {
	cfg := testDPoPConfig()
	cfg.MaxKeysPerClient = 2
	cfg.MaxNonces = 16
	g := impl.NewDPoPGate(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			client := fmt.Sprintf("client-%02d", i)
			keyID := fmt.Sprintf("key-%02d", i)
			tokenID := fmt.Sprintf("tok-%02d", i)
			if _, err := g.RegisterKey(client, keyID, 1); err != nil {
				errs[i] = err
				return
			}
			if _, err := g.IssueToken(tokenID, client, keyID, "POST", "https://api.example/transfer"); err != nil {
				errs[i] = err
				return
			}
			nonce, err := g.BeginNonce(client, uint64(10+i))
			if err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = g.VerifyProof(tokenID, keyID, nonce.ID, "POST", "https://api.example/transfer", 1, uint64(10+i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("proof %d failed: %v", i, err)
		}
	}
	if stats := g.Stats(); stats.Accepted != workers || stats.Keys != workers || stats.Tokens != workers {
		t.Fatalf("stats = %+v, want %d accepted proofs", stats, workers)
	}
}
