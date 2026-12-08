package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-18"
)

var ageNow = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func defaultAgeConfig() impl.AgeConfig {
	return impl.AgeConfig{
		MaxPurposes:           4,
		MaxStatusBits:         64,
		ChallengeTTL:          5 * time.Minute,
		MaxDailyVerifications: 20,
	}
}

func newAge(t *testing.T, cfg impl.AgeConfig) *impl.AgePredicateAttestation {
	t.Helper()
	a := impl.NewAgePredicateAttestation(cfg)
	a.SetNow(ageNow)
	return a
}

func ageRegisterIssuer(t *testing.T, a *impl.AgePredicateAttestation, issuer string, generation uint64) {
	t.Helper()
	if err := a.RegisterIssuer(issuer, []byte("issuer-key-"+issuer), generation); err != nil {
		t.Fatalf("RegisterIssuer(%s) failed: %v", issuer, err)
	}
}

func ageIssue(t *testing.T, a *impl.AgePredicateAttestation, issuer string, threshold int, purpose string, status int) impl.AgeCredential {
	t.Helper()
	cred, err := a.IssueCredential(impl.CredentialRequest{
		Issuer:      issuer,
		Threshold:   threshold,
		Purpose:     purpose,
		NotBefore:   ageNow.Add(-time.Hour),
		NotAfter:    ageNow.Add(time.Hour),
		HolderKey:   []byte("holder-key"),
		StatusIndex: status,
	})
	if err != nil {
		t.Fatalf("IssueCredential failed: %v", err)
	}
	return cred
}

func ageSession(t *testing.T, a *impl.AgePredicateAttestation, verifier string, threshold int, purpose string) impl.VerifySession {
	t.Helper()
	session, err := a.BeginVerification(verifier, threshold, purpose)
	if err != nil {
		t.Fatalf("BeginVerification failed: %v", err)
	}
	if len(session.Challenge) == 0 {
		t.Fatal("BeginVerification returned an empty challenge")
	}
	return session
}

func ageProve(t *testing.T, a *impl.AgePredicateAttestation, cred impl.AgeCredential, session impl.VerifySession) []byte {
	t.Helper()
	proof, err := a.ProveHolder(cred, session.Challenge)
	if err != nil {
		t.Fatalf("ProveHolder failed: %v", err)
	}
	if len(proof) == 0 {
		t.Fatal("ProveHolder returned an empty proof")
	}
	return proof
}

func TestRegisterIssuerValidation(t *testing.T) {
	a := newAge(t, defaultAgeConfig())
	if err := a.RegisterIssuer("", []byte("key"), 1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank issuer error = %v, want ErrInvalidRequest", err)
	}
	if err := a.RegisterIssuer("issuer-1", nil, 1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank key error = %v, want ErrInvalidRequest", err)
	}
	if err := a.RegisterIssuer("issuer-1", []byte("key"), 0); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero generation error = %v, want ErrInvalidRequest", err)
	}
	ageRegisterIssuer(t, a, "issuer-1", 1)
	if err := a.RegisterIssuer("issuer-1", []byte("key"), 1); !errors.Is(err, impl.ErrTrustChainStale) {
		t.Fatalf("stale generation error = %v, want ErrTrustChainStale", err)
	}
	if err := a.RegisterIssuer("issuer-1", []byte("key"), 2); err != nil {
		t.Fatalf("advanced generation failed: %v", err)
	}
}

func TestVerificationSessionLimits(t *testing.T) {
	cfg := defaultAgeConfig()
	cfg.MaxDailyVerifications = 2
	a := newAge(t, cfg)
	if _, err := a.BeginVerification("", 18, "age-check"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank verifier error = %v, want ErrInvalidRequest", err)
	}
	if _, err := a.BeginVerification("verifier-1", 0, "age-check"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero threshold error = %v, want ErrInvalidRequest", err)
	}
	if _, err := a.BeginVerification("verifier-1", 18, ""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank purpose error = %v, want ErrInvalidRequest", err)
	}
	first := ageSession(t, a, "verifier-1", 18, "age-check")
	if first.Consumed || !first.ExpiresAt.Equal(ageNow.Add(5*time.Minute)) {
		t.Fatalf("session = %+v, want open until %v", first, ageNow.Add(5*time.Minute))
	}
	ageSession(t, a, "verifier-1", 18, "age-check")
	if _, err := a.BeginVerification("verifier-1", 18, "age-check"); !errors.Is(err, impl.ErrVerificationBudget) {
		t.Fatalf("third session error = %v, want ErrVerificationBudget", err)
	}
	ageSession(t, a, "verifier-2", 18, "age-check")
}

func TestIssueCredentialLimits(t *testing.T) {
	cfg := defaultAgeConfig()
	cfg.MaxPurposes = 1
	a := newAge(t, cfg)
	ageRegisterIssuer(t, a, "issuer-1", 1)
	if _, err := a.IssueCredential(impl.CredentialRequest{
		Issuer: "issuer-ghost", Threshold: 18, Purpose: "age-check",
		NotBefore: ageNow.Add(-time.Hour), NotAfter: ageNow.Add(time.Hour),
		HolderKey: []byte("holder-key"),
	}); !errors.Is(err, impl.ErrIssuerNotFound) {
		t.Fatalf("unknown issuer error = %v, want ErrIssuerNotFound", err)
	}
	if _, err := a.IssueCredential(impl.CredentialRequest{
		Issuer: "issuer-1", Threshold: 0, Purpose: "age-check",
		NotBefore: ageNow.Add(-time.Hour), NotAfter: ageNow.Add(time.Hour),
		HolderKey: []byte("holder-key"),
	}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero threshold issue error = %v, want ErrInvalidRequest", err)
	}
	if _, err := a.IssueCredential(impl.CredentialRequest{
		Issuer: "issuer-1", Threshold: 18, Purpose: "age-check", StatusIndex: 64,
		NotBefore: ageNow.Add(-time.Hour), NotAfter: ageNow.Add(time.Hour),
		HolderKey: []byte("holder-key"),
	}); !errors.Is(err, impl.ErrStatusIndex) {
		t.Fatalf("status index outside bits error = %v, want ErrStatusIndex", err)
	}
	if _, err := a.IssueCredential(impl.CredentialRequest{
		Issuer: "issuer-1", Threshold: 18, Purpose: "age-check",
		NotBefore: ageNow.Add(time.Hour), NotAfter: ageNow,
		HolderKey: []byte("holder-key"),
	}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("inverted validity window error = %v, want ErrInvalidRequest", err)
	}
	if _, err := a.IssueCredential(impl.CredentialRequest{
		Issuer: "issuer-1", Threshold: 18, Purpose: "age-check",
		NotBefore: ageNow.Add(-time.Hour), NotAfter: ageNow.Add(time.Hour),
		HolderKey: nil,
	}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty holder key error = %v, want ErrInvalidRequest", err)
	}
	ageIssue(t, a, "issuer-1", 18, "age-check", 0)
	if _, err := a.IssueCredential(impl.CredentialRequest{
		Issuer: "issuer-1", Threshold: 18, Purpose: "drive-license",
		NotBefore: ageNow.Add(-time.Hour), NotAfter: ageNow.Add(time.Hour),
		HolderKey: []byte("holder-key"),
	}); !errors.Is(err, impl.ErrPurposeBudget) {
		t.Fatalf("second purpose error = %v, want ErrPurposeBudget", err)
	}
}

func TestUnknownIssuerRejected(t *testing.T) {
	a := newAge(t, defaultAgeConfig())
	ageRegisterIssuer(t, a, "issuer-1", 1)
	cred := ageIssue(t, a, "issuer-1", 18, "age-check", 1)
	session := ageSession(t, a, "verifier-1", 18, "age-check")
	proof := ageProve(t, a, cred, session)
	cred.Issuer = "issuer-ghost"
	if _, err := a.Present(session.SessionID, cred, proof); !errors.Is(err, impl.ErrIssuerNotFound) {
		t.Fatalf("unknown issuer present error = %v, want ErrIssuerNotFound", err)
	}
}

func TestTamperedSignatureRejected(t *testing.T) {
	a := newAge(t, defaultAgeConfig())
	ageRegisterIssuer(t, a, "issuer-1", 1)
	cred := ageIssue(t, a, "issuer-1", 18, "age-check", 1)
	session := ageSession(t, a, "verifier-1", 18, "age-check")
	proof := ageProve(t, a, cred, session)
	tampered := cred
	tampered.Signature = append([]byte(nil), cred.Signature...)
	tampered.Signature[len(tampered.Signature)-1] ^= 0xff
	if _, err := a.Present(session.SessionID, tampered, proof); !errors.Is(err, impl.ErrSignatureInvalid) {
		t.Fatalf("tampered signature error = %v, want ErrSignatureInvalid", err)
	}
	raised := cred
	raised.Threshold = 21
	if _, err := a.Present(session.SessionID, raised, proof); !errors.Is(err, impl.ErrSignatureInvalid) {
		t.Fatalf("raised threshold error = %v, want ErrSignatureInvalid", err)
	}
	if _, err := a.Present(session.SessionID, cred, proof); err != nil {
		t.Fatalf("original credential failed after tampered attempts: %v", err)
	}
}

func TestPurposeMismatchRejected(t *testing.T) {
	a := newAge(t, defaultAgeConfig())
	ageRegisterIssuer(t, a, "issuer-1", 1)
	cred := ageIssue(t, a, "issuer-1", 18, "drive-license", 1)
	session := ageSession(t, a, "verifier-1", 18, "age-check")
	proof := ageProve(t, a, cred, session)
	if _, err := a.Present(session.SessionID, cred, proof); !errors.Is(err, impl.ErrPurposeMismatch) {
		t.Fatalf("purpose mismatch error = %v, want ErrPurposeMismatch", err)
	}
}

func TestThresholdAndValidityWindowRejected(t *testing.T) {
	a := newAge(t, defaultAgeConfig())
	ageRegisterIssuer(t, a, "issuer-1", 1)
	low := ageIssue(t, a, "issuer-1", 18, "age-check", 1)
	highSession := ageSession(t, a, "verifier-1", 21, "age-check")
	proof := ageProve(t, a, low, highSession)
	if _, err := a.Present(highSession.SessionID, low, proof); !errors.Is(err, impl.ErrThresholdUnsatisfied) {
		t.Fatalf("insufficient threshold error = %v, want ErrThresholdUnsatisfied", err)
	}
	expired, err := a.IssueCredential(impl.CredentialRequest{
		Issuer: "issuer-1", Threshold: 18, Purpose: "age-check",
		NotBefore: ageNow.Add(-2 * time.Hour), NotAfter: ageNow.Add(-time.Hour),
		HolderKey: []byte("holder-key"), StatusIndex: 2,
	})
	if err != nil {
		t.Fatalf("expired credential issue failed: %v", err)
	}
	session := ageSession(t, a, "verifier-1", 18, "age-check")
	if _, err := a.Present(session.SessionID, expired, ageProve(t, a, expired, session)); !errors.Is(err, impl.ErrCredentialExpired) {
		t.Fatalf("expired credential error = %v, want ErrCredentialExpired", err)
	}
	early, err := a.IssueCredential(impl.CredentialRequest{
		Issuer: "issuer-1", Threshold: 18, Purpose: "age-check",
		NotBefore: ageNow.Add(time.Hour), NotAfter: ageNow.Add(2 * time.Hour),
		HolderKey: []byte("holder-key"), StatusIndex: 3,
	})
	if err != nil {
		t.Fatalf("future credential issue failed: %v", err)
	}
	session = ageSession(t, a, "verifier-1", 18, "age-check")
	if _, err := a.Present(session.SessionID, early, ageProve(t, a, early, session)); !errors.Is(err, impl.ErrCredentialNotValid) {
		t.Fatalf("future credential error = %v, want ErrCredentialNotValid", err)
	}
}

func TestHolderProofRequired(t *testing.T) {
	a := newAge(t, defaultAgeConfig())
	ageRegisterIssuer(t, a, "issuer-1", 1)
	cred := ageIssue(t, a, "issuer-1", 18, "age-check", 1)
	session := ageSession(t, a, "verifier-1", 18, "age-check")
	if _, err := a.Present(session.SessionID, cred, nil); !errors.Is(err, impl.ErrHolderProofInvalid) {
		t.Fatalf("empty proof error = %v, want ErrHolderProofInvalid", err)
	}
	proof := ageProve(t, a, cred, session)
	wrong := append([]byte(nil), proof...)
	wrong[0] ^= 0xff
	if _, err := a.Present(session.SessionID, cred, wrong); !errors.Is(err, impl.ErrHolderProofInvalid) {
		t.Fatalf("wrong proof error = %v, want ErrHolderProofInvalid", err)
	}
	if _, err := a.Present(session.SessionID, cred, proof); err != nil {
		t.Fatalf("correct proof failed: %v", err)
	}
}

func TestRevokedStatusRejected(t *testing.T) {
	a := newAge(t, defaultAgeConfig())
	ageRegisterIssuer(t, a, "issuer-1", 1)
	revoked := ageIssue(t, a, "issuer-1", 18, "age-check", 3)
	active := ageIssue(t, a, "issuer-1", 18, "age-check", 4)
	if err := a.RevokeStatus(3); err != nil {
		t.Fatalf("RevokeStatus failed: %v", err)
	}
	if !a.IsRevoked(3) || a.IsRevoked(4) {
		t.Fatalf("revocation bits = %v/%v, want only index 3", a.IsRevoked(3), a.IsRevoked(4))
	}
	if err := a.RevokeStatus(1000); !errors.Is(err, impl.ErrStatusIndex) {
		t.Fatalf("out of range revocation error = %v, want ErrStatusIndex", err)
	}
	session := ageSession(t, a, "verifier-1", 18, "age-check")
	if _, err := a.Present(session.SessionID, revoked, ageProve(t, a, revoked, session)); !errors.Is(err, impl.ErrStatusRevoked) {
		t.Fatalf("revoked credential error = %v, want ErrStatusRevoked", err)
	}
	session = ageSession(t, a, "verifier-1", 18, "age-check")
	if _, err := a.Present(session.SessionID, active, ageProve(t, a, active, session)); err != nil {
		t.Fatalf("active credential failed: %v", err)
	}
}

func TestChallengeConsumedOnceUnderConcurrency(t *testing.T) {
	a := newAge(t, defaultAgeConfig())
	ageRegisterIssuer(t, a, "issuer-1", 1)
	cred := ageIssue(t, a, "issuer-1", 18, "age-check", 1)
	session := ageSession(t, a, "verifier-1", 18, "age-check")
	proof := ageProve(t, a, cred, session)

	const workers = 16
	var wg sync.WaitGroup
	results := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := a.Present(session.SessionID, cred, proof)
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

func TestChallengeExpiryFailsClosed(t *testing.T) {
	a := newAge(t, defaultAgeConfig())
	ageRegisterIssuer(t, a, "issuer-1", 1)
	cred := ageIssue(t, a, "issuer-1", 18, "age-check", 1)
	session := ageSession(t, a, "verifier-1", 18, "age-check")
	proof := ageProve(t, a, cred, session)
	a.SetNow(ageNow.Add(6 * time.Minute))
	if _, err := a.Present(session.SessionID, cred, proof); !errors.Is(err, impl.ErrChallengeExpired) {
		t.Fatalf("expired challenge error = %v, want ErrChallengeExpired", err)
	}
}

func TestPseudonymStablePerVerifier(t *testing.T) {
	a := newAge(t, defaultAgeConfig())
	ageRegisterIssuer(t, a, "issuer-1", 1)
	cred := ageIssue(t, a, "issuer-1", 18, "age-check", 1)
	first, err := a.Pseudonym(cred, "verifier-1")
	if err != nil {
		t.Fatalf("Pseudonym failed: %v", err)
	}
	second, err := a.Pseudonym(cred, "verifier-1")
	if err != nil {
		t.Fatalf("second Pseudonym failed: %v", err)
	}
	if first == "" || first != second {
		t.Fatalf("pseudonym = %q then %q, want a stable non-empty value", first, second)
	}
}

func TestPresentationResultCarriesConclusion(t *testing.T) {
	a := newAge(t, defaultAgeConfig())
	ageRegisterIssuer(t, a, "issuer-1", 1)
	cred := ageIssue(t, a, "issuer-1", 18, "age-check", 1)
	session := ageSession(t, a, "verifier-1", 18, "age-check")
	result, err := a.Present(session.SessionID, cred, ageProve(t, a, cred, session))
	if err != nil {
		t.Fatalf("Present failed: %v", err)
	}
	if !result.Passed || result.Threshold != 18 || result.Issuer != "issuer-1" {
		t.Fatalf("result = %+v, want a passing conclusion for threshold 18", result)
	}
	if result.Pseudonym == "" {
		t.Fatal("result did not record a pseudonym")
	}
	want, err := a.Pseudonym(cred, session.VerifierID)
	if err != nil {
		t.Fatalf("Pseudonym failed: %v", err)
	}
	if result.Pseudonym != want {
		t.Fatalf("result pseudonym = %q, want %q", result.Pseudonym, want)
	}
}

func TestStatsCounters(t *testing.T) {
	a := newAge(t, defaultAgeConfig())
	ageRegisterIssuer(t, a, "issuer-1", 1)
	pass := ageIssue(t, a, "issuer-1", 18, "age-check", 1)
	other := ageIssue(t, a, "issuer-1", 18, "drive-license", 2)
	session := ageSession(t, a, "verifier-1", 18, "age-check")
	if _, err := a.Present(session.SessionID, pass, ageProve(t, a, pass, session)); err != nil {
		t.Fatalf("passing present failed: %v", err)
	}
	session = ageSession(t, a, "verifier-1", 18, "age-check")
	if _, err := a.Present(session.SessionID, other, ageProve(t, a, other, session)); !errors.Is(err, impl.ErrPurposeMismatch) {
		t.Fatalf("rejected present error = %v, want ErrPurposeMismatch", err)
	}
	stats := a.Stats()
	if stats.Credentials != 2 || stats.Verifications != 2 || stats.Passed != 1 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want 2 credentials, 2 verifications, 1 passed and 1 rejected", stats)
	}
}

func TestSnapshotRestorePreservesAttestationState(t *testing.T) {
	a := newAge(t, defaultAgeConfig())
	ageRegisterIssuer(t, a, "issuer-1", 2)
	cred := ageIssue(t, a, "issuer-1", 18, "age-check", 5)
	if err := a.RevokeStatus(5); err != nil {
		t.Fatalf("RevokeStatus failed: %v", err)
	}
	session := ageSession(t, a, "verifier-1", 18, "age-check")
	proof := ageProve(t, a, cred, session)
	if _, err := a.Present(session.SessionID, cred, proof); err != nil {
		t.Fatalf("Present failed: %v", err)
	}
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newAge(t, impl.AgeConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Config() != a.Config() {
		t.Fatalf("restored config = %+v, want %+v", restored.Config(), a.Config())
	}
	if !restored.IsRevoked(5) {
		t.Fatal("restored registry lost revocation index 5")
	}
	if _, err := restored.Present(session.SessionID, cred, proof); !errors.Is(err, impl.ErrChallengeReused) {
		t.Fatalf("consumed challenge after restore error = %v, want ErrChallengeReused", err)
	}
	if err := restored.RegisterIssuer("issuer-1", []byte("issuer-key-issuer-1"), 1); !errors.Is(err, impl.ErrTrustChainStale) {
		t.Fatalf("stale generation after restore error = %v, want ErrTrustChainStale", err)
	}
	if _, err := restored.IssueCredential(impl.CredentialRequest{
		Issuer: "issuer-1", Threshold: 21, Purpose: "age-check",
		NotBefore: ageNow.Add(-time.Hour), NotAfter: ageNow.Add(time.Hour),
		HolderKey: []byte("holder-key"), StatusIndex: 6,
	}); err != nil {
		t.Fatalf("issuance after restore failed: %v", err)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if !restored.IsRevoked(5) {
		t.Fatal("rejected restore cleared the revocation bits")
	}
}
