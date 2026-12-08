package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-auth-05"
)

func newDPoPGate(t *testing.T) *impl.DPoPProofGate {
	t.Helper()
	g := impl.NewDPoPProofGate(impl.DPoPConfig{
		MaxProofAgeSec: 60,
		ClockSkewSec:   2,
		NonceTTLSec:    30,
		CacheLimit:     4,
	})
	if _, err := g.RegisterKey("key-1", "public-key-1"); err != nil {
		t.Fatalf("RegisterKey failed: %v", err)
	}
	return g
}

func issueDPoPNonce(t *testing.T, g *impl.DPoPProofGate, keyID string, now int64) impl.DPoPNonce {
	t.Helper()
	nonce, err := g.IssueNonce(keyID, now)
	if err != nil {
		t.Fatalf("IssueNonce failed: %v", err)
	}
	return nonce
}

func validDPoPProof(g *impl.DPoPProofGate, keyID, jti, method, target, token, nonce string, iat int64) impl.DPoPProof {
	return impl.DPoPProof{
		KeyID:           keyID,
		JTI:             jti,
		HTM:             method,
		HTU:             target,
		IAT:             iat,
		Nonce:           nonce,
		AccessTokenHash: impl.HashAccessToken(token),
		Signature:       "signature",
	}
}

func TestConfigAndRegisterKey(t *testing.T) {
	cfg := impl.DPoPConfig{MaxProofAgeSec: 60, ClockSkewSec: 2, NonceTTLSec: 30, CacheLimit: 4}
	g := impl.NewDPoPProofGate(cfg)
	if got := g.Config(); got != cfg {
		t.Fatalf("Config = %+v, want %+v", got, cfg)
	}
	if _, err := g.RegisterKey("", "public-key-1"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank key error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.RegisterKey("key-1", ""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank public key error = %v, want ErrInvalidRequest", err)
	}
	key, err := g.RegisterKey("key-1", "public-key-1")
	if err != nil {
		t.Fatalf("RegisterKey failed: %v", err)
	}
	if key.KeyID != "key-1" || key.Generation != 1 || key.Revoked {
		t.Fatalf("key = %+v, want generation 1 and active", key)
	}
	if _, err := g.RegisterKey("key-1", "other"); !errors.Is(err, impl.ErrKeyExists) {
		t.Fatalf("duplicate key error = %v, want ErrKeyExists", err)
	}
	if _, ok := g.KeyInfo("key-ghost"); ok {
		t.Fatal("KeyInfo reported an unknown key")
	}
}

func TestRevokeKeyBlocksIssuance(t *testing.T) {
	g := newDPoPGate(t)
	if err := g.RevokeKey("key-ghost"); !errors.Is(err, impl.ErrKeyNotFound) {
		t.Fatalf("unknown revoke error = %v, want ErrKeyNotFound", err)
	}
	if err := g.RevokeKey("key-1"); err != nil {
		t.Fatalf("RevokeKey failed: %v", err)
	}
	key, ok := g.KeyInfo("key-1")
	if !ok || !key.Revoked {
		t.Fatalf("key = %+v/%v, want revoked", key, ok)
	}
	if _, err := g.IssueNonce("key-1", 1000); !errors.Is(err, impl.ErrKeyRevoked) {
		t.Fatalf("nonce for revoked key error = %v, want ErrKeyRevoked", err)
	}
}

func TestIssueNonceExpiryAndSingleUse(t *testing.T) {
	g := newDPoPGate(t)
	nonce := issueDPoPNonce(t, g, "key-1", 1000)
	if nonce.Value == "" || nonce.KeyID != "key-1" || nonce.ExpiresAt != 1030 || nonce.Used {
		t.Fatalf("nonce = %+v, want value bound to key-1 expiring at 1030", nonce)
	}
	if err := g.ConsumeNonce(nonce.Value, 1000); err != nil {
		t.Fatalf("ConsumeNonce failed: %v", err)
	}
	if err := g.ConsumeNonce(nonce.Value, 1000); !errors.Is(err, impl.ErrNonceUsed) {
		t.Fatalf("second consume error = %v, want ErrNonceUsed", err)
	}
	expired := issueDPoPNonce(t, g, "key-1", 2000)
	if err := g.ConsumeNonce(expired.Value, 2031); !errors.Is(err, impl.ErrNonceExpired) {
		t.Fatalf("expired consume error = %v, want ErrNonceExpired", err)
	}
}

func TestValidateProofHappyPath(t *testing.T) {
	g := newDPoPGate(t)
	nonce := issueDPoPNonce(t, g, "key-1", 1000)
	proof := validDPoPProof(g, "key-1", "jti-1", "POST", "https://api.example/items", "token-1", nonce.Value, 1000)
	key, err := g.ValidateProof(proof, "POST", "https://api.example/items", "token-1", 1000)
	if err != nil {
		t.Fatalf("ValidateProof failed: %v", err)
	}
	if key.KeyID != "key-1" || key.Revoked {
		t.Fatalf("key = %+v, want active key-1", key)
	}
	if stats := g.Stats(); stats.Validated != 1 {
		t.Fatalf("validated = %d, want 1", stats.Validated)
	}
	if err := g.ConsumeNonce(nonce.Value, 1000); !errors.Is(err, impl.ErrNonceUsed) {
		t.Fatalf("nonce after validation error = %v, want ErrNonceUsed", err)
	}
}

func TestMethodAndURLBinding(t *testing.T) {
	g := newDPoPGate(t)
	nonce := issueDPoPNonce(t, g, "key-1", 1000)
	proof := validDPoPProof(g, "key-1", "jti-1", "GET", "https://api.example/items", "token-1", nonce.Value, 1000)
	if _, err := g.ValidateProof(proof, "POST", "https://api.example/items", "token-1", 1000); !errors.Is(err, impl.ErrMethodMismatch) {
		t.Fatalf("method mismatch error = %v, want ErrMethodMismatch", err)
	}
	if _, err := g.ValidateProof(proof, "GET", "https://api.example/items", "token-1", 1000); err != nil {
		t.Fatalf("same proof after method rejection failed: %v", err)
	}

	urlNonce := issueDPoPNonce(t, g, "key-1", 1000)
	urlProof := validDPoPProof(g, "key-1", "jti-2", "GET", "https://api.example/items", "token-1", urlNonce.Value, 1000)
	if _, err := g.ValidateProof(urlProof, "GET", "https://api.example/other", "token-1", 1000); !errors.Is(err, impl.ErrURLMismatch) {
		t.Fatalf("url mismatch error = %v, want ErrURLMismatch", err)
	}
	if _, err := g.ValidateProof(urlProof, "GET", "https://api.example/items", "token-1", 1000); err != nil {
		t.Fatalf("same proof after url rejection failed: %v", err)
	}
}

func TestTokenHashBinding(t *testing.T) {
	g := newDPoPGate(t)
	nonce := issueDPoPNonce(t, g, "key-1", 1000)
	proof := validDPoPProof(g, "key-1", "jti-1", "POST", "https://api.example/items", "other-token", nonce.Value, 1000)
	if _, err := g.ValidateProof(proof, "POST", "https://api.example/items", "token-1", 1000); !errors.Is(err, impl.ErrTokenBinding) {
		t.Fatalf("token binding error = %v, want ErrTokenBinding", err)
	}
	proof.AccessTokenHash = impl.HashAccessToken("token-1")
	if _, err := g.ValidateProof(proof, "POST", "https://api.example/items", "token-1", 1000); err != nil {
		t.Fatalf("same proof after token rejection failed: %v", err)
	}
}

func TestExpiredProofRejected(t *testing.T) {
	g := newDPoPGate(t)
	nonce := issueDPoPNonce(t, g, "key-1", 1000)
	old := validDPoPProof(g, "key-1", "jti-old", "POST", "https://api.example/items", "token-1", nonce.Value, 1000-60-2-1)
	if _, err := g.ValidateProof(old, "POST", "https://api.example/items", "token-1", 1000); !errors.Is(err, impl.ErrProofExpired) {
		t.Fatalf("old proof error = %v, want ErrProofExpired", err)
	}
	future := validDPoPProof(g, "key-1", "jti-future", "POST", "https://api.example/items", "token-1", nonce.Value, 1000+2+1)
	if _, err := g.ValidateProof(future, "POST", "https://api.example/items", "token-1", 1000); !errors.Is(err, impl.ErrProofExpired) {
		t.Fatalf("future proof error = %v, want ErrProofExpired", err)
	}
}

func TestUnknownNonceRejected(t *testing.T) {
	g := newDPoPGate(t)
	proof := validDPoPProof(g, "key-1", "jti-1", "POST", "https://api.example/items", "token-1", "ghost-nonce", 1000)
	if _, err := g.ValidateProof(proof, "POST", "https://api.example/items", "token-1", 1000); !errors.Is(err, impl.ErrNonceUnknown) {
		t.Fatalf("unknown nonce error = %v, want ErrNonceUnknown", err)
	}
}

func TestNonceSingleUse(t *testing.T) {
	g := newDPoPGate(t)
	nonce := issueDPoPNonce(t, g, "key-1", 1000)
	first := validDPoPProof(g, "key-1", "jti-1", "POST", "https://api.example/items", "token-1", nonce.Value, 1000)
	if _, err := g.ValidateProof(first, "POST", "https://api.example/items", "token-1", 1000); err != nil {
		t.Fatalf("first proof failed: %v", err)
	}
	second := validDPoPProof(g, "key-1", "jti-2", "POST", "https://api.example/items", "token-1", nonce.Value, 1000)
	if _, err := g.ValidateProof(second, "POST", "https://api.example/items", "token-1", 1000); !errors.Is(err, impl.ErrNonceUsed) {
		t.Fatalf("second proof error = %v, want ErrNonceUsed", err)
	}
}

func TestProofIdentifierReplayRejected(t *testing.T) {
	g := newDPoPGate(t)
	firstNonce := issueDPoPNonce(t, g, "key-1", 1000)
	first := validDPoPProof(g, "key-1", "jti-replayed", "POST", "https://api.example/items", "token-1", firstNonce.Value, 1000)
	if _, err := g.ValidateProof(first, "POST", "https://api.example/items", "token-1", 1000); err != nil {
		t.Fatalf("first proof failed: %v", err)
	}
	secondNonce := issueDPoPNonce(t, g, "key-1", 1000)
	second := validDPoPProof(g, "key-1", "jti-replayed", "POST", "https://api.example/items", "token-1", secondNonce.Value, 1000)
	if _, err := g.ValidateProof(second, "POST", "https://api.example/items", "token-1", 1000); !errors.Is(err, impl.ErrProofReplay) {
		t.Fatalf("replayed identifier error = %v, want ErrProofReplay", err)
	}
}

func TestConcurrentValidateOnlyOneWins(t *testing.T) {
	g := newDPoPGate(t)
	nonce := issueDPoPNonce(t, g, "key-1", 1000)
	proof := validDPoPProof(g, "key-1", "jti-shared", "POST", "https://api.example/items", "token-1", nonce.Value, 1000)
	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i += 1 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := g.ValidateProof(proof, "POST", "https://api.example/items", "token-1", 1000)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	success := 0
	for err := range errs {
		if err == nil {
			success += 1
			continue
		}
		if !errors.Is(err, impl.ErrProofReplay) && !errors.Is(err, impl.ErrNonceUsed) {
			t.Fatalf("unexpected concurrent error = %v", err)
		}
	}
	if success != 1 {
		t.Fatalf("success = %d, want exactly 1", success)
	}
}

func TestCacheLimitAndPurge(t *testing.T) {
	g := impl.NewDPoPProofGate(impl.DPoPConfig{MaxProofAgeSec: 60, ClockSkewSec: 2, NonceTTLSec: 30, CacheLimit: 1})
	if _, err := g.RegisterKey("key-1", "public-key-1"); err != nil {
		t.Fatalf("RegisterKey failed: %v", err)
	}
	firstNonce := issueDPoPNonce(t, g, "key-1", 1000)
	first := validDPoPProof(g, "key-1", "jti-1", "POST", "https://api.example/items", "token-1", firstNonce.Value, 1000)
	if _, err := g.ValidateProof(first, "POST", "https://api.example/items", "token-1", 1000); err != nil {
		t.Fatalf("first proof failed: %v", err)
	}
	secondNonce := issueDPoPNonce(t, g, "key-1", 1000)
	second := validDPoPProof(g, "key-1", "jti-2", "POST", "https://api.example/items", "token-1", secondNonce.Value, 1000)
	if _, err := g.ValidateProof(second, "POST", "https://api.example/items", "token-1", 1000); !errors.Is(err, impl.ErrCacheFull) {
		t.Fatalf("full cache error = %v, want ErrCacheFull", err)
	}
	if removed := g.PurgeExpired(1000 + 60 + 2 + 1); removed == 0 {
		t.Fatal("PurgeExpired removed nothing")
	}
	thirdNonce := issueDPoPNonce(t, g, "key-1", 2000)
	third := validDPoPProof(g, "key-1", "jti-3", "POST", "https://api.example/items", "token-1", thirdNonce.Value, 2000)
	if _, err := g.ValidateProof(third, "POST", "https://api.example/items", "token-1", 2000); err != nil {
		t.Fatalf("proof after purge failed: %v", err)
	}
}

func TestPurgeExpiredNonces(t *testing.T) {
	g := newDPoPGate(t)
	nonce := issueDPoPNonce(t, g, "key-1", 1000)
	if removed := g.PurgeExpired(1000); removed != 0 {
		t.Fatalf("early purge removed %d, want 0", removed)
	}
	if removed := g.PurgeExpired(1031); removed == 0 {
		t.Fatal("purge removed no expired nonce")
	}
	if err := g.ConsumeNonce(nonce.Value, 1031); !errors.Is(err, impl.ErrNonceUnknown) {
		t.Fatalf("purged nonce error = %v, want ErrNonceUnknown", err)
	}
}

func TestSnapshotRestorePreservesReplayState(t *testing.T) {
	g := newDPoPGate(t)
	nonce := issueDPoPNonce(t, g, "key-1", 1000)
	proof := validDPoPProof(g, "key-1", "jti-1", "POST", "https://api.example/items", "token-1", nonce.Value, 1000)
	if _, err := g.ValidateProof(proof, "POST", "https://api.example/items", "token-1", 1000); err != nil {
		t.Fatalf("ValidateProof failed: %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no data")
	}
	restored := impl.NewDPoPProofGate(impl.DPoPConfig{MaxProofAgeSec: 60, ClockSkewSec: 2, NonceTTLSec: 30, CacheLimit: 4})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if key, ok := restored.KeyInfo("key-1"); !ok || key.KeyID != "key-1" {
		t.Fatalf("restored key = %+v/%v, want key-1", key, ok)
	}
	if stats := restored.Stats(); stats.Validated != 1 {
		t.Fatalf("restored validated = %d, want 1", stats.Validated)
	}
	if _, err := restored.ValidateProof(proof, "POST", "https://api.example/items", "token-1", 1000); err == nil {
		t.Fatal("restored gate accepted a replayed proof")
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := restored.KeyInfo("key-1"); !ok {
		t.Fatal("failed restore dropped the existing state")
	}
}

func TestStatsCounters(t *testing.T) {
	g := newDPoPGate(t)
	if _, err := g.RegisterKey("key-2", "public-key-2"); err != nil {
		t.Fatalf("RegisterKey failed: %v", err)
	}
	nonce := issueDPoPNonce(t, g, "key-1", 1000)
	proof := validDPoPProof(g, "key-1", "jti-1", "POST", "https://api.example/items", "token-1", nonce.Value, 1000)
	if _, err := g.ValidateProof(proof, "POST", "https://api.example/items", "token-1", 1000); err != nil {
		t.Fatalf("ValidateProof failed: %v", err)
	}
	badNonce := issueDPoPNonce(t, g, "key-1", 1000)
	bad := validDPoPProof(g, "key-1", "jti-2", "GET", "https://api.example/items", "token-1", badNonce.Value, 1000)
	if _, err := g.ValidateProof(bad, "POST", "https://api.example/items", "token-1", 1000); !errors.Is(err, impl.ErrMethodMismatch) {
		t.Fatalf("expected method mismatch, got %v", err)
	}
	stats := g.Stats()
	if stats.Keys != 2 || stats.IssuedNonces != 2 || stats.Validated != 1 || stats.Rejected == 0 {
		t.Fatalf("stats = %+v, want 2 keys, 2 nonces, 1 validated and rejections", stats)
	}
}
