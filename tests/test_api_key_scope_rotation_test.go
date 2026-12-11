package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-api-key-scope-rotation"
)

func testAPIKeyConfig() impl.APIKeyConfig {
	return impl.APIKeyConfig{
		MaxKeysPerSubject: 4,
		MaxScopes:         4,
		RotationRounds:    4,
		MaxComparisons:    4,
	}
}

func issueTestKey(t *testing.T, r *impl.APIKeyRing, subject string, scopes []string) (impl.APIKey, string) {
	t.Helper()
	key, secret, err := r.Issue(subject, scopes)
	if err != nil {
		t.Fatalf("Issue(%q) failed: %v", subject, err)
	}
	return key, secret
}

func TestIssueRecordsActiveKey(t *testing.T) {
	r := impl.NewAPIKeyRing(testAPIKeyConfig())
	key, secret := issueTestKey(t, r, "alice", []string{"read", "write"})
	if key.Prefix == "" || key.Subject != "alice" || key.Generation != 1 || key.State != impl.APIKeyActive || key.ScopeCount != 2 || secret == "" {
		t.Fatalf("key = %+v secret = %q, want an active generation-one key with two scopes", key, secret)
	}
	view, ok := r.KeyView(key.Prefix)
	if !ok || view.Subject != "alice" || view.ScopeCount != 2 {
		t.Fatalf("KeyView = %+v/%v, want the issued key", view, ok)
	}
	keys, err := r.SubjectKeys("alice")
	if err != nil {
		t.Fatalf("SubjectKeys failed: %v", err)
	}
	if len(keys) != 1 || keys[0].Prefix != key.Prefix {
		t.Fatalf("subject keys = %+v, want the issued key", keys)
	}
	scopes, err := r.ScopesOf(key.Prefix)
	if err != nil {
		t.Fatalf("ScopesOf failed: %v", err)
	}
	if len(scopes) != 2 {
		t.Fatalf("scopes = %v, want two scopes", scopes)
	}
	if stats := r.Stats(); stats.Keys != 1 || stats.ActiveKeys != 1 {
		t.Fatalf("stats = %+v, want one active key", stats)
	}
}

func TestConfigureReplacesKeyLimits(t *testing.T) {
	r := impl.NewAPIKeyRing(testAPIKeyConfig())
	cfg := impl.APIKeyConfig{
		MaxKeysPerSubject: 2,
		MaxScopes:         8,
		RotationRounds:    6,
		MaxComparisons:    5,
	}
	if err := r.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := r.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		issueTestKey(t, r, fmt.Sprintf("user-%02d", i), []string{"read"})
	}
	if stats := r.Stats(); stats.Keys != 6 || stats.ActiveKeys != 6 {
		t.Fatalf("stats = %+v, want six active keys under the new limits", stats)
	}
}

func TestActiveKeyCountTracksIssuance(t *testing.T) {
	r := impl.NewAPIKeyRing(testAPIKeyConfig())
	issueTestKey(t, r, "alice", []string{"read"})
	issueTestKey(t, r, "alice", []string{"write"})
	count, err := r.ActiveKeyCount("alice")
	if err != nil {
		t.Fatalf("ActiveKeyCount failed: %v", err)
	}
	if count != 2 {
		t.Fatalf("active key count = %d, want 2", count)
	}
	if stats := r.Stats(); stats.Keys != 2 || stats.ActiveKeys != 2 {
		t.Fatalf("stats = %+v, want two active keys", stats)
	}
}

func TestAuthenticateAcceptsScope(t *testing.T) {
	r := impl.NewAPIKeyRing(testAPIKeyConfig())
	key, secret := issueTestKey(t, r, "alice", []string{"read", "write"})
	claim, err := r.Authenticate(key.Prefix, secret, "read")
	if err != nil {
		t.Fatalf("Authenticate failed: %v", err)
	}
	if claim.Prefix != key.Prefix || claim.Subject != "alice" || claim.Scope != "read" {
		t.Fatalf("claim = %+v, want the read claim for alice", claim)
	}
	stats := r.Stats()
	if stats.Accepted != 1 || stats.Comparisons == 0 || stats.Comparisons > r.Config().MaxComparisons {
		t.Fatalf("stats = %+v, want one acceptance within the comparison budget", stats)
	}
}

func TestRotateKeepsOldKeyInOverlap(t *testing.T) {
	r := impl.NewAPIKeyRing(testAPIKeyConfig())
	first, firstSecret := issueTestKey(t, r, "alice", []string{"read"})
	second, secondSecret, err := r.Rotate(first.Prefix, 10)
	if err != nil {
		t.Fatalf("Rotate failed: %v", err)
	}
	if second.Subject != "alice" || second.Generation != 2 || second.State != impl.APIKeyActive {
		t.Fatalf("rotated key = %+v, want an active generation-two key for alice", second)
	}
	oldView, ok := r.KeyView(first.Prefix)
	if !ok || oldView.State != impl.APIKeyRotating {
		t.Fatalf("old key = %+v/%v, want the rotating state", oldView, ok)
	}
	if _, err := r.Authenticate(first.Prefix, firstSecret, "read"); err != nil {
		t.Fatalf("authentication with the rotating key failed: %v", err)
	}
	if _, err := r.Authenticate(second.Prefix, secondSecret, "read"); err != nil {
		t.Fatalf("authentication with the successor key failed: %v", err)
	}
	if stats := r.Stats(); stats.ActiveKeys != 1 || stats.RotatingKeys != 1 {
		t.Fatalf("stats = %+v, want one active and one rotating key", stats)
	}
}

func TestSweepExpiredRetiresRotatedKey(t *testing.T) {
	r := impl.NewAPIKeyRing(testAPIKeyConfig())
	first, firstSecret := issueTestKey(t, r, "alice", []string{"read"})
	if _, _, err := r.Rotate(first.Prefix, 10); err != nil {
		t.Fatalf("Rotate failed: %v", err)
	}
	expired, err := r.SweepExpired(14)
	if err != nil {
		t.Fatalf("SweepExpired failed: %v", err)
	}
	if expired != 1 {
		t.Fatalf("expired keys = %d, want 1", expired)
	}
	view, ok := r.KeyView(first.Prefix)
	if !ok || view.State != impl.APIKeyExpired {
		t.Fatalf("old key = %+v/%v, want the expired state", view, ok)
	}
	if _, err := r.Authenticate(first.Prefix, firstSecret, "read"); !errors.Is(err, impl.ErrKeyExpired) {
		t.Fatalf("expired key error = %v, want ErrKeyExpired", err)
	}
}

func TestRevokeStopsAuthentication(t *testing.T) {
	r := impl.NewAPIKeyRing(testAPIKeyConfig())
	key, secret := issueTestKey(t, r, "alice", []string{"read"})
	if err := r.Revoke(key.Prefix); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	view, ok := r.KeyView(key.Prefix)
	if !ok || view.State != impl.APIKeyRevoked {
		t.Fatalf("key = %+v/%v, want the revoked state", view, ok)
	}
	if _, err := r.Authenticate(key.Prefix, secret, "read"); !errors.Is(err, impl.ErrKeyRevoked) {
		t.Fatalf("revoked key error = %v, want ErrKeyRevoked", err)
	}
	if stats := r.Stats(); stats.RevokedRejects != 1 || stats.Accepted != 0 {
		t.Fatalf("stats = %+v, want one revoked rejection", stats)
	}
}

func TestIssueRejectsBadArgument(t *testing.T) {
	cfg := testAPIKeyConfig()
	cfg.MaxScopes = 2
	r := impl.NewAPIKeyRing(cfg)
	if _, _, err := r.Issue("", []string{"read"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty subject error = %v, want ErrInvalidArgument", err)
	}
	if _, _, err := r.Issue("alice", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty scopes error = %v, want ErrInvalidArgument", err)
	}
	if _, _, err := r.Issue("alice", []string{"read", "read"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("duplicate scopes error = %v, want ErrInvalidArgument", err)
	}
	if _, _, err := r.Issue("alice", []string{"read", "write", "admin"}); !errors.Is(err, impl.ErrScopeCap) {
		t.Fatalf("too many scopes error = %v, want ErrScopeCap", err)
	}
}

func TestAuthenticateRejectsWrongSecret(t *testing.T) {
	r := impl.NewAPIKeyRing(testAPIKeyConfig())
	key, _ := issueTestKey(t, r, "alice", []string{"read"})
	if _, err := r.Authenticate(key.Prefix, "wrong-secret", "read"); !errors.Is(err, impl.ErrSecretMismatch) {
		t.Fatalf("wrong secret error = %v, want ErrSecretMismatch", err)
	}
	view, ok := r.KeyView(key.Prefix)
	if !ok || view.State != impl.APIKeyActive {
		t.Fatalf("key = %+v/%v, want it still active", view, ok)
	}
}

func TestAuthenticateRejectsMissingScope(t *testing.T) {
	r := impl.NewAPIKeyRing(testAPIKeyConfig())
	key, secret := issueTestKey(t, r, "alice", []string{"read"})
	if _, err := r.Authenticate(key.Prefix, secret, "admin"); !errors.Is(err, impl.ErrScopeDenied) {
		t.Fatalf("missing scope error = %v, want ErrScopeDenied", err)
	}
	if stats := r.Stats(); stats.ScopeRejects != 1 || stats.Accepted != 0 {
		t.Fatalf("stats = %+v, want one scope rejection", stats)
	}
}

func TestSuspendSubjectRejectsAuthentication(t *testing.T) {
	r := impl.NewAPIKeyRing(testAPIKeyConfig())
	key, secret := issueTestKey(t, r, "alice", []string{"read"})
	if err := r.SuspendSubject("alice"); err != nil {
		t.Fatalf("SuspendSubject failed: %v", err)
	}
	if _, err := r.Authenticate(key.Prefix, secret, "read"); !errors.Is(err, impl.ErrSubjectSuspended) {
		t.Fatalf("suspended subject error = %v, want ErrSubjectSuspended", err)
	}
	if err := r.ResumeSubject("alice"); err != nil {
		t.Fatalf("ResumeSubject failed: %v", err)
	}
	if _, err := r.Authenticate(key.Prefix, secret, "read"); err != nil {
		t.Fatalf("authentication after resume failed: %v", err)
	}
}

func TestKeyCapacityIsEnforced(t *testing.T) {
	cfg := testAPIKeyConfig()
	cfg.MaxKeysPerSubject = 2
	r := impl.NewAPIKeyRing(cfg)
	first, _ := issueTestKey(t, r, "alice", []string{"read"})
	issueTestKey(t, r, "alice", []string{"write"})
	if _, _, err := r.Issue("alice", []string{"admin"}); !errors.Is(err, impl.ErrKeyCap) {
		t.Fatalf("key over capacity error = %v, want ErrKeyCap", err)
	}
	if err := r.Revoke(first.Prefix); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	issueTestKey(t, r, "alice", []string{"admin"})
	count, err := r.ActiveKeyCount("alice")
	if err != nil {
		t.Fatalf("ActiveKeyCount failed: %v", err)
	}
	if count != 2 {
		t.Fatalf("active key count = %d, want 2", count)
	}
}

func TestScopeCapacityAndComparisonBudget(t *testing.T) {
	cfg := testAPIKeyConfig()
	cfg.MaxScopes = 2
	r := impl.NewAPIKeyRing(cfg)
	if _, _, err := r.Issue("alice", []string{"read", "write", "admin"}); !errors.Is(err, impl.ErrScopeCap) {
		t.Fatalf("scope over capacity error = %v, want ErrScopeCap", err)
	}
	key, secret := issueTestKey(t, r, "alice", []string{"read", "write"})
	if _, err := r.Authenticate(key.Prefix, secret, "write"); err != nil {
		t.Fatalf("authentication failed: %v", err)
	}
	if stats := r.Stats(); stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestSnapshotRestoresRotationState(t *testing.T) {
	r := impl.NewAPIKeyRing(testAPIKeyConfig())
	first, firstSecret := issueTestKey(t, r, "alice", []string{"read"})
	second, secondSecret, err := r.Rotate(first.Prefix, 10)
	if err != nil {
		t.Fatalf("Rotate failed: %v", err)
	}
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewAPIKeyRing(testAPIKeyConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	oldView, ok := restored.KeyView(first.Prefix)
	if !ok || oldView.State != impl.APIKeyRotating {
		t.Fatalf("restored old key = %+v/%v, want the rotating state", oldView, ok)
	}
	if _, err := restored.Authenticate(first.Prefix, firstSecret, "read"); err != nil {
		t.Fatalf("authentication with the rotating key after restore failed: %v", err)
	}
	if _, err := restored.Authenticate(second.Prefix, secondSecret, "read"); err != nil {
		t.Fatalf("authentication with the successor after restore failed: %v", err)
	}
	if expired, err := restored.SweepExpired(14); err != nil || expired != 1 {
		t.Fatalf("SweepExpired = %d/%v, want 1", expired, err)
	}
	if _, err := restored.Authenticate(first.Prefix, firstSecret, "read"); !errors.Is(err, impl.ErrKeyExpired) {
		t.Fatalf("expired key after restore error = %v, want ErrKeyExpired", err)
	}
}

func TestConcurrentAuthenticationOnDistinctKeys(t *testing.T) {
	cfg := testAPIKeyConfig()
	cfg.MaxKeysPerSubject = 4
	r := impl.NewAPIKeyRing(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			subject := fmt.Sprintf("user-%02d", i)
			key, secret, err := r.Issue(subject, []string{"read"})
			if err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = r.Authenticate(key.Prefix, secret, "read")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("authentication %d failed: %v", i, err)
		}
	}
	if stats := r.Stats(); stats.Accepted != workers || stats.Keys != workers {
		t.Fatalf("stats = %+v, want %d keys and acceptances", stats, workers)
	}
}
