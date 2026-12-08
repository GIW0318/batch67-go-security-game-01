package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-20"
)

var authNow = time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC)

func defaultFastAuthConfig() impl.FastAuthConfig {
	return impl.FastAuthConfig{
		CacheTTL:        10 * time.Minute,
		MaxPending:      4,
		KeyOverlap:      5 * time.Minute,
		FreezeThreshold: 3,
	}
}

func newFastAuthCache(t *testing.T, cfg impl.FastAuthConfig) *impl.MysqlFastAuthCache {
	t.Helper()
	m := impl.NewMysqlFastAuthCache(cfg)
	m.SetNow(authNow)
	if err := m.RegisterAccount("alice", 1, []byte("verifier-secret")); err != nil {
		t.Fatalf("RegisterAccount failed: %v", err)
	}
	return m
}

func fastIssue(t *testing.T, m *impl.MysqlFastAuthCache, account, prefix string) impl.FastAuthChallenge {
	t.Helper()
	challenge, err := m.IssueChallenge(account, prefix)
	if err != nil {
		t.Fatalf("IssueChallenge(%s, %s) failed: %v", account, prefix, err)
	}
	if len(challenge.Nonce) == 0 {
		t.Fatal("IssueChallenge returned an empty nonce")
	}
	return challenge
}

func fastProof(t *testing.T, m *impl.MysqlFastAuthCache, challenge impl.FastAuthChallenge) []byte {
	t.Helper()
	proof, err := m.ProveChallenge(challenge)
	if err != nil {
		t.Fatalf("ProveChallenge failed: %v", err)
	}
	if len(proof) == 0 {
		t.Fatal("ProveChallenge returned an empty proof")
	}
	return proof
}

func fastFullAuth(t *testing.T, m *impl.MysqlFastAuthCache, challenge impl.FastAuthChallenge) impl.FastAuthSession {
	t.Helper()
	session, err := m.FullAuth(challenge, fastProof(t, m, challenge), true, nil)
	if err != nil {
		t.Fatalf("FullAuth failed: %v", err)
	}
	return session
}

func TestRegisterAccountValidation(t *testing.T) {
	m := impl.NewMysqlFastAuthCache(defaultFastAuthConfig())
	m.SetNow(authNow)
	if err := m.RegisterAccount("", 1, []byte("secret")); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank account error = %v, want ErrInvalidRequest", err)
	}
	if err := m.RegisterAccount("alice", 0, []byte("secret")); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero generation error = %v, want ErrInvalidRequest", err)
	}
	if err := m.RegisterAccount("alice", 1, nil); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank verifier error = %v, want ErrInvalidRequest", err)
	}
	if err := m.RegisterAccount("alice", 1, []byte("secret")); err != nil {
		t.Fatalf("RegisterAccount failed: %v", err)
	}
	if err := m.RegisterAccount("alice", 2, []byte("other")); !errors.Is(err, impl.ErrAccountExists) {
		t.Fatalf("duplicate account error = %v, want ErrAccountExists", err)
	}
	if stats := m.Stats(); stats.Accounts != 1 {
		t.Fatalf("accounts = %d, want 1", stats.Accounts)
	}
}

func TestSetServerKeyValidation(t *testing.T) {
	m := newFastAuthCache(t, defaultFastAuthConfig())
	if err := m.SetServerKey(nil, []byte("private")); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank public key error = %v, want ErrInvalidRequest", err)
	}
	if err := m.SetServerKey([]byte("public"), nil); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank private key error = %v, want ErrInvalidRequest", err)
	}
	if err := m.SetServerKey([]byte("public"), []byte("private")); err != nil {
		t.Fatalf("SetServerKey failed: %v", err)
	}
}

func TestIssueChallengeValidation(t *testing.T) {
	m := newFastAuthCache(t, defaultFastAuthConfig())
	if _, err := m.IssueChallenge("bob", "10.1."); !errors.Is(err, impl.ErrAccountNotFound) {
		t.Fatalf("unknown account error = %v, want ErrAccountNotFound", err)
	}
	if _, err := m.IssueChallenge("alice", ""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank prefix error = %v, want ErrInvalidRequest", err)
	}
	challenge := fastIssue(t, m, "alice", "10.1.")
	if challenge.Account != "alice" || challenge.AddressPrefix != "10.1." || challenge.CredentialGeneration != 1 {
		t.Fatalf("challenge = %+v, want alice at generation 1 and prefix 10.1.", challenge)
	}
	if !challenge.ExpiresAt.Equal(authNow.Add(10 * time.Minute)) {
		t.Fatalf("challenge expiry = %v, want %v", challenge.ExpiresAt, authNow.Add(10*time.Minute))
	}
}

func TestPendingChallengeBudget(t *testing.T) {
	cfg := defaultFastAuthConfig()
	cfg.MaxPending = 1
	m := newFastAuthCache(t, cfg)
	first := fastIssue(t, m, "alice", "10.1.")
	if _, err := m.IssueChallenge("alice", "10.1."); !errors.Is(err, impl.ErrPendingBudget) {
		t.Fatalf("second pending challenge error = %v, want ErrPendingBudget", err)
	}
	fastFullAuth(t, m, first)
	if _, err := m.IssueChallenge("alice", "10.1."); err != nil {
		t.Fatalf("challenge after consumed pending slot failed: %v", err)
	}
}

func TestFastAuthMissWithoutCache(t *testing.T) {
	m := newFastAuthCache(t, defaultFastAuthConfig())
	challenge := fastIssue(t, m, "alice", "10.1.")
	if _, err := m.FastAuth(challenge, fastProof(t, m, challenge)); !errors.Is(err, impl.ErrCacheMiss) {
		t.Fatalf("fast auth without cache error = %v, want ErrCacheMiss", err)
	}
	if stats := m.Stats(); stats.FastHits != 0 {
		t.Fatalf("fast hits = %d, want 0", stats.FastHits)
	}
}

func TestFullAuthFailsClosedWithoutProtection(t *testing.T) {
	cfg := defaultFastAuthConfig()
	m := newFastAuthCache(t, cfg)
	challenge := fastIssue(t, m, "alice", "10.1.")
	proof := fastProof(t, m, challenge)
	if _, err := m.FullAuth(challenge, proof, false, nil); !errors.Is(err, impl.ErrInsecureChannel) {
		t.Fatalf("unprotected full auth error = %v, want ErrInsecureChannel", err)
	}
	session, err := m.FullAuth(challenge, proof, true, nil)
	if err != nil {
		t.Fatalf("protected full auth failed: %v", err)
	}
	if session.Path != "full" || session.Account != "alice" {
		t.Fatalf("session = %+v, want a full path session for alice", session)
	}
}

func TestFullAuthAcceptsServerPublicKey(t *testing.T) {
	m := newFastAuthCache(t, defaultFastAuthConfig())
	if err := m.SetServerKey([]byte("server-public"), []byte("server-private")); err != nil {
		t.Fatalf("SetServerKey failed: %v", err)
	}
	challenge := fastIssue(t, m, "alice", "10.1.")
	if _, err := m.FullAuth(challenge, fastProof(t, m, challenge), false, []byte("wrong-public")); !errors.Is(err, impl.ErrServerKeyMismatch) {
		t.Fatalf("wrong server key error = %v, want ErrServerKeyMismatch", err)
	}
	if _, err := m.FullAuth(challenge, fastProof(t, m, challenge), false, []byte("server-public")); err != nil {
		t.Fatalf("full auth with server key failed: %v", err)
	}
}

func TestFastAuthHitAfterFullAuth(t *testing.T) {
	m := newFastAuthCache(t, defaultFastAuthConfig())
	fastFullAuth(t, m, fastIssue(t, m, "alice", "10.1."))
	challenge := fastIssue(t, m, "alice", "10.1.")
	session, err := m.FastAuth(challenge, fastProof(t, m, challenge))
	if err != nil {
		t.Fatalf("FastAuth failed: %v", err)
	}
	if session.Path != "fast" || session.CredentialGeneration != 1 {
		t.Fatalf("session = %+v, want fast path at generation 1", session)
	}
	if stats := m.Stats(); stats.FastHits != 1 || stats.FullAuths != 1 {
		t.Fatalf("stats = %+v, want one full and one fast authentication", stats)
	}
	entry, ok := m.CacheEntry("alice")
	if !ok || entry.Account != "alice" || entry.AddressPrefix != "10.1." {
		t.Fatalf("cache entry = %+v/%v, want alice at prefix 10.1.", entry, ok)
	}
}

func TestFastAuthRejectsAddressChange(t *testing.T) {
	m := newFastAuthCache(t, defaultFastAuthConfig())
	fastFullAuth(t, m, fastIssue(t, m, "alice", "10.1."))
	challenge := fastIssue(t, m, "alice", "10.2.")
	if _, err := m.FastAuth(challenge, fastProof(t, m, challenge)); !errors.Is(err, impl.ErrCacheMiss) {
		t.Fatalf("changed address prefix error = %v, want ErrCacheMiss", err)
	}
}

func TestRotateCredentialInvalidatesCache(t *testing.T) {
	m := newFastAuthCache(t, defaultFastAuthConfig())
	fastFullAuth(t, m, fastIssue(t, m, "alice", "10.1."))
	stale := fastIssue(t, m, "alice", "10.1.")
	generation, err := m.RotateCredential("alice")
	if err != nil {
		t.Fatalf("RotateCredential failed: %v", err)
	}
	if generation != 2 {
		t.Fatalf("generation after rotation = %d, want 2", generation)
	}
	if _, ok := m.CacheEntry("alice"); ok {
		t.Fatal("cache entry survived credential rotation")
	}
	if _, err := m.FullAuth(stale, fastProof(t, m, stale), true, nil); !errors.Is(err, impl.ErrGenerationMismatch) {
		t.Fatalf("stale challenge error = %v, want ErrGenerationMismatch", err)
	}
	challenge := fastIssue(t, m, "alice", "10.1.")
	if _, err := m.FastAuth(challenge, fastProof(t, m, challenge)); !errors.Is(err, impl.ErrCacheMiss) {
		t.Fatalf("fast auth after rotation error = %v, want ErrCacheMiss", err)
	}
	renewed := fastFullAuth(t, m, challenge)
	if renewed.CredentialGeneration != 2 {
		t.Fatalf("renewed session = %+v, want generation 2", renewed)
	}
}

func TestChallengeSingleUse(t *testing.T) {
	m := newFastAuthCache(t, defaultFastAuthConfig())
	challenge := fastIssue(t, m, "alice", "10.1.")
	proof := fastProof(t, m, challenge)
	if _, err := m.FullAuth(challenge, proof, true, nil); err != nil {
		t.Fatalf("first full auth failed: %v", err)
	}
	if _, err := m.FullAuth(challenge, proof, true, nil); !errors.Is(err, impl.ErrChallengeReused) {
		t.Fatalf("replayed challenge error = %v, want ErrChallengeReused", err)
	}
}

func TestConcurrentFastAuthSingleWinner(t *testing.T) {
	m := newFastAuthCache(t, defaultFastAuthConfig())
	fastFullAuth(t, m, fastIssue(t, m, "alice", "10.1."))
	challenge := fastIssue(t, m, "alice", "10.1.")
	proof := fastProof(t, m, challenge)

	const workers = 16
	var wg sync.WaitGroup
	results := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := m.FastAuth(challenge, proof)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	success := 0
	reused := 0
	for err := range results {
		switch {
		case err == nil:
			success++
		case errors.Is(err, impl.ErrChallengeReused):
			reused++
		default:
			t.Fatalf("unexpected concurrent error = %v", err)
		}
	}
	if success != 1 || reused != workers-1 {
		t.Fatalf("success/reused = %d/%d, want 1/%d", success, reused, workers-1)
	}
}

func TestFailureFreezeBlocksFastPath(t *testing.T) {
	cfg := defaultFastAuthConfig()
	cfg.FreezeThreshold = 2
	m := newFastAuthCache(t, cfg)
	fastFullAuth(t, m, fastIssue(t, m, "alice", "10.1."))
	for attempt := 0; attempt < 2; attempt++ {
		challenge := fastIssue(t, m, "alice", "10.1.")
		bad := fastProof(t, m, challenge)
		bad[0] ^= 0xff
		if _, err := m.FastAuth(challenge, bad); !errors.Is(err, impl.ErrProofInvalid) {
			t.Fatalf("attempt %d error = %v, want ErrProofInvalid", attempt, err)
		}
	}
	if !m.Frozen("alice") {
		t.Fatal("alice is not frozen after two failed proof attempts")
	}
	challenge := fastIssue(t, m, "alice", "10.1.")
	if _, err := m.FastAuth(challenge, fastProof(t, m, challenge)); !errors.Is(err, impl.ErrFastAuthFrozen) {
		t.Fatalf("frozen fast auth error = %v, want ErrFastAuthFrozen", err)
	}
	if _, err := m.FullAuth(challenge, fastProof(t, m, challenge), true, nil); err != nil {
		t.Fatalf("full auth on frozen account failed: %v", err)
	}
	if stats := m.Stats(); stats.Freezes != 1 {
		t.Fatalf("freeze count = %d, want 1", stats.Freezes)
	}
}

func TestChallengeExpiryFailsClosed(t *testing.T) {
	m := newFastAuthCache(t, defaultFastAuthConfig())
	challenge := fastIssue(t, m, "alice", "10.1.")
	proof := fastProof(t, m, challenge)
	m.SetNow(authNow.Add(11 * time.Minute))
	if _, err := m.FastAuth(challenge, proof); !errors.Is(err, impl.ErrChallengeExpired) {
		t.Fatalf("expired fast auth error = %v, want ErrChallengeExpired", err)
	}
	if _, err := m.FullAuth(challenge, proof, true, nil); !errors.Is(err, impl.ErrChallengeExpired) {
		t.Fatalf("expired full auth error = %v, want ErrChallengeExpired", err)
	}
}

func TestSnapshotRestorePreservesCacheState(t *testing.T) {
	cfg := defaultFastAuthConfig()
	cfg.FreezeThreshold = 1
	m := newFastAuthCache(t, cfg)
	fastFullAuth(t, m, fastIssue(t, m, "alice", "10.1."))
	failing := fastIssue(t, m, "alice", "10.1.")
	bad := fastProof(t, m, failing)
	bad[0] ^= 0xff
	if _, err := m.FastAuth(failing, bad); !errors.Is(err, impl.ErrProofInvalid) {
		t.Fatalf("bad proof error = %v, want ErrProofInvalid", err)
	}
	data, err := m.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewMysqlFastAuthCache(impl.FastAuthConfig{})
	restored.SetNow(authNow)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Config() != m.Config() {
		t.Fatalf("restored config = %+v, want %+v", restored.Config(), m.Config())
	}
	if !restored.Frozen("alice") {
		t.Fatal("restored cache lost the frozen account")
	}
	entry, ok := restored.CacheEntry("alice")
	if !ok || entry.CredentialGeneration != 1 {
		t.Fatalf("restored cache entry = %+v/%v, want generation 1", entry, ok)
	}
	if err := restored.RegisterAccount("alice", 3, []byte("other")); !errors.Is(err, impl.ErrAccountExists) {
		t.Fatalf("account after restore error = %v, want ErrAccountExists", err)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := restored.CacheEntry("alice"); !ok {
		t.Fatal("rejected restore cleared the cache entry")
	}
}
