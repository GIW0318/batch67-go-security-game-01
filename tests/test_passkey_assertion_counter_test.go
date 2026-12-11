package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-passkey-assertion-counter"
)

func testPasskeyConfig() impl.PasskeyConfig {
	return impl.PasskeyConfig{
		MaxCredentialsPerUser: 4,
		MaxChallenges:         4,
		MaxCounterDrift:       16,
		MaxComparisons:        4,
	}
}

func registerTestCredential(t *testing.T, g *impl.PasskeyGate, user, credentialID, rpID string, signCount uint32) impl.Credential {
	t.Helper()
	credential, err := g.RegisterCredential(user, credentialID, rpID, signCount)
	if err != nil {
		t.Fatalf("RegisterCredential(%q) failed: %v", credentialID, err)
	}
	return credential
}

func beginTestChallenge(t *testing.T, g *impl.PasskeyGate, user, rpID string) impl.Challenge {
	t.Helper()
	challenge, err := g.BeginChallenge(user, rpID)
	if err != nil {
		t.Fatalf("BeginChallenge(%q) failed: %v", user, err)
	}
	return challenge
}

func TestRegisterCredentialRecordsSignCount(t *testing.T) {
	g := impl.NewPasskeyGate(testPasskeyConfig())
	credential := registerTestCredential(t, g, "alice", "cred-1", "rp.example", 5)
	if credential.ID != "cred-1" || credential.User != "alice" || credential.RPID != "rp.example" || credential.SignCount != 5 || credential.State != impl.CredentialActive {
		t.Fatalf("credential = %+v, want an active credential for alice at counter five", credential)
	}
	view, ok := g.CredentialView("cred-1")
	if !ok || view.SignCount != 5 || view.RPID != "rp.example" {
		t.Fatalf("CredentialView = %+v/%v, want the registered credential", view, ok)
	}
	stats := g.Stats()
	if stats.Credentials != 1 || stats.ActiveCredentials != 1 {
		t.Fatalf("stats = %+v, want one active credential", stats)
	}
}

func TestConfigureReplacesGateLimits(t *testing.T) {
	g := impl.NewPasskeyGate(testPasskeyConfig())
	cfg := impl.PasskeyConfig{
		MaxCredentialsPerUser: 6,
		MaxChallenges:         8,
		MaxCounterDrift:       32,
		MaxComparisons:        6,
	}
	if err := g.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := g.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		registerTestCredential(t, g, "alice", fmt.Sprintf("cred-cfg-%d", i), "rp.example", uint32(i))
	}
	if stats := g.Stats(); stats.Credentials != 6 || stats.ActiveCredentials != 6 {
		t.Fatalf("stats = %+v, want six active credentials under the new limits", stats)
	}
}

func TestBeginChallengeIsPending(t *testing.T) {
	g := impl.NewPasskeyGate(testPasskeyConfig())
	challenge := beginTestChallenge(t, g, "alice", "rp.example")
	if challenge.ID == "" || challenge.User != "alice" || challenge.RPID != "rp.example" || challenge.State != impl.ChallengePending {
		t.Fatalf("challenge = %+v, want a pending challenge for alice", challenge)
	}
	view, ok := g.ChallengeView(challenge.ID)
	if !ok || view.State != impl.ChallengePending {
		t.Fatalf("ChallengeView = %+v/%v, want the pending challenge", view, ok)
	}
	if stats := g.Stats(); stats.Challenges != 1 {
		t.Fatalf("stats = %+v, want one challenge", stats)
	}
}

func TestVerifyAssertionAdvancesCounter(t *testing.T) {
	g := impl.NewPasskeyGate(testPasskeyConfig())
	registerTestCredential(t, g, "alice", "cred-1", "rp.example", 5)
	challenge := beginTestChallenge(t, g, "alice", "rp.example")
	assertion, err := g.VerifyAssertion("alice", "cred-1", challenge.ID, 6)
	if err != nil {
		t.Fatalf("VerifyAssertion failed: %v", err)
	}
	if assertion.CredentialID != "cred-1" || assertion.User != "alice" || assertion.ChallengeID != challenge.ID || assertion.SignCount != 6 {
		t.Fatalf("assertion = %+v, want counter six for cred-1", assertion)
	}
	view, ok := g.CredentialView("cred-1")
	if !ok || view.SignCount != 6 {
		t.Fatalf("credential = %+v/%v, want the counter advanced to six", view, ok)
	}
	challengeView, ok := g.ChallengeView(challenge.ID)
	if !ok || challengeView.State != impl.ChallengeConsumed {
		t.Fatalf("challenge = %+v/%v, want the consumed state", challengeView, ok)
	}
	stats := g.Stats()
	if stats.Accepted != 1 || stats.Consumed != 1 {
		t.Fatalf("stats = %+v, want one accepted assertion and one consumed challenge", stats)
	}
	if stats.Comparisons == 0 || stats.Comparisons > g.Config().MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, g.Config().MaxComparisons)
	}
}

func TestSecondChallengeAdvancesAgain(t *testing.T) {
	g := impl.NewPasskeyGate(testPasskeyConfig())
	registerTestCredential(t, g, "alice", "cred-1", "rp.example", 5)
	for _, counter := range []uint32{6, 7} {
		challenge := beginTestChallenge(t, g, "alice", "rp.example")
		if _, err := g.VerifyAssertion("alice", "cred-1", challenge.ID, counter); err != nil {
			t.Fatalf("VerifyAssertion at counter %d failed: %v", counter, err)
		}
	}
	view, ok := g.CredentialView("cred-1")
	if !ok || view.SignCount != 7 {
		t.Fatalf("credential = %+v/%v, want counter seven", view, ok)
	}
	if stats := g.Stats(); stats.Accepted != 2 || stats.Consumed != 2 {
		t.Fatalf("stats = %+v, want two accepted assertions", stats)
	}
}

func TestRevokeCredentialStopsAssertions(t *testing.T) {
	g := impl.NewPasskeyGate(testPasskeyConfig())
	registerTestCredential(t, g, "alice", "cred-1", "rp.example", 5)
	if err := g.RevokeCredential("cred-1"); err != nil {
		t.Fatalf("RevokeCredential failed: %v", err)
	}
	view, ok := g.CredentialView("cred-1")
	if !ok || view.State != impl.CredentialRevoked {
		t.Fatalf("credential = %+v/%v, want the revoked state", view, ok)
	}
	challenge := beginTestChallenge(t, g, "alice", "rp.example")
	if _, err := g.VerifyAssertion("alice", "cred-1", challenge.ID, 6); !errors.Is(err, impl.ErrCredentialRevoked) {
		t.Fatalf("assertion with revoked credential error = %v, want ErrCredentialRevoked", err)
	}
	if stats := g.Stats(); stats.Rejected != 1 || stats.Accepted != 0 {
		t.Fatalf("stats = %+v, want one rejection and no acceptance", stats)
	}
}

func TestRotateUserRevokesActiveCredentials(t *testing.T) {
	g := impl.NewPasskeyGate(testPasskeyConfig())
	registerTestCredential(t, g, "alice", "cred-1", "rp.example", 5)
	registerTestCredential(t, g, "alice", "cred-2", "rp.example", 9)
	revoked, err := g.RotateUser("alice")
	if err != nil {
		t.Fatalf("RotateUser failed: %v", err)
	}
	if revoked != 2 {
		t.Fatalf("revoked credentials = %d, want 2", revoked)
	}
	active, err := g.ActiveCredentialCount("alice")
	if err != nil {
		t.Fatalf("ActiveCredentialCount failed: %v", err)
	}
	if active != 0 {
		t.Fatalf("active credentials = %d, want 0 after rotation", active)
	}
	for _, credentialID := range []string{"cred-1", "cred-2"} {
		view, ok := g.CredentialView(credentialID)
		if !ok || view.State != impl.CredentialRevoked {
			t.Fatalf("credential %q = %+v/%v, want revoked", credentialID, view, ok)
		}
	}
	registerTestCredential(t, g, "alice", "cred-3", "rp.example", 1)
	if active, _ := g.ActiveCredentialCount("alice"); active != 1 {
		t.Fatalf("active credentials = %d, want 1 after re-registration", active)
	}
}

func TestRegisterRejectsDuplicateAndBadArgument(t *testing.T) {
	g := impl.NewPasskeyGate(testPasskeyConfig())
	registerTestCredential(t, g, "alice", "cred-1", "rp.example", 1)
	if _, err := g.RegisterCredential("", "cred-2", "rp.example", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty user error = %v, want ErrInvalidArgument", err)
	}
	if _, err := g.RegisterCredential("alice", "", "rp.example", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty credential error = %v, want ErrInvalidArgument", err)
	}
	if _, err := g.RegisterCredential("alice", "cred-3", "", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty relying party error = %v, want ErrInvalidArgument", err)
	}
	if _, err := g.RegisterCredential("bob", "cred-1", "rp.example", 1); !errors.Is(err, impl.ErrCredentialExists) {
		t.Fatalf("duplicate credential error = %v, want ErrCredentialExists", err)
	}
	if stats := g.Stats(); stats.Credentials != 1 {
		t.Fatalf("stats = %+v, want the original credential only", stats)
	}
}

func TestVerifyRejectsCounterRegression(t *testing.T) {
	g := impl.NewPasskeyGate(testPasskeyConfig())
	registerTestCredential(t, g, "alice", "cred-1", "rp.example", 5)
	challenge := beginTestChallenge(t, g, "alice", "rp.example")
	if _, err := g.VerifyAssertion("alice", "cred-1", challenge.ID, 5); !errors.Is(err, impl.ErrCounterRegression) {
		t.Fatalf("equal counter error = %v, want ErrCounterRegression", err)
	}
	if _, err := g.VerifyAssertion("alice", "cred-1", challenge.ID, 4); !errors.Is(err, impl.ErrCounterRegression) {
		t.Fatalf("lower counter error = %v, want ErrCounterRegression", err)
	}
	if _, err := g.VerifyAssertion("alice", "cred-1", challenge.ID, 6); err != nil {
		t.Fatalf("higher counter failed: %v", err)
	}
	stats := g.Stats()
	if stats.CounterRegressions != 2 || stats.Accepted != 1 {
		t.Fatalf("stats = %+v, want two regressions and one acceptance", stats)
	}
}

func TestConsumedChallengeCannotBeReused(t *testing.T) {
	g := impl.NewPasskeyGate(testPasskeyConfig())
	registerTestCredential(t, g, "alice", "cred-1", "rp.example", 5)
	challenge := beginTestChallenge(t, g, "alice", "rp.example")
	if _, err := g.VerifyAssertion("alice", "cred-1", challenge.ID, 6); err != nil {
		t.Fatalf("first assertion failed: %v", err)
	}
	if _, err := g.VerifyAssertion("alice", "cred-1", challenge.ID, 7); !errors.Is(err, impl.ErrChallengeConsumed) {
		t.Fatalf("second assertion error = %v, want ErrChallengeConsumed", err)
	}
	if stats := g.Stats(); stats.Consumed != 1 || stats.Accepted != 1 {
		t.Fatalf("stats = %+v, want the challenge consumed exactly once", stats)
	}
}

func TestVerifyRejectsSuspendedUser(t *testing.T) {
	g := impl.NewPasskeyGate(testPasskeyConfig())
	registerTestCredential(t, g, "alice", "cred-1", "rp.example", 5)
	if err := g.SuspendUser("alice"); err != nil {
		t.Fatalf("SuspendUser failed: %v", err)
	}
	if _, err := g.BeginChallenge("alice", "rp.example"); !errors.Is(err, impl.ErrUserSuspended) {
		t.Fatalf("challenge for suspended user error = %v, want ErrUserSuspended", err)
	}
	if err := g.ResumeUser("alice"); err != nil {
		t.Fatalf("ResumeUser failed: %v", err)
	}
	challenge := beginTestChallenge(t, g, "alice", "rp.example")
	if _, err := g.VerifyAssertion("alice", "cred-1", challenge.ID, 6); err != nil {
		t.Fatalf("assertion after resume failed: %v", err)
	}
}

func TestCredentialCapacityIsEnforced(t *testing.T) {
	cfg := testPasskeyConfig()
	cfg.MaxCredentialsPerUser = 2
	g := impl.NewPasskeyGate(cfg)
	registerTestCredential(t, g, "alice", "cred-1", "rp.example", 1)
	registerTestCredential(t, g, "alice", "cred-2", "rp.example", 2)
	if _, err := g.RegisterCredential("alice", "cred-3", "rp.example", 3); !errors.Is(err, impl.ErrCredentialCap) {
		t.Fatalf("credential over capacity error = %v, want ErrCredentialCap", err)
	}
	if stats := g.Stats(); stats.Credentials != 2 {
		t.Fatalf("stats = %+v, want two credentials", stats)
	}
	if err := g.RevokeCredential("cred-1"); err != nil {
		t.Fatalf("RevokeCredential failed: %v", err)
	}
	registerTestCredential(t, g, "alice", "cred-3", "rp.example", 3)
	if stats := g.Stats(); stats.Credentials != 3 || stats.ActiveCredentials != 2 {
		t.Fatalf("stats = %+v, want three credentials and two active", stats)
	}
}

func TestChallengeCapacityAndComparisonBudget(t *testing.T) {
	cfg := testPasskeyConfig()
	cfg.MaxChallenges = 2
	g := impl.NewPasskeyGate(cfg)
	first := beginTestChallenge(t, g, "alice", "rp.example")
	beginTestChallenge(t, g, "alice", "rp.example")
	if _, err := g.BeginChallenge("alice", "rp.example"); !errors.Is(err, impl.ErrChallengeCap) {
		t.Fatalf("challenge over capacity error = %v, want ErrChallengeCap", err)
	}
	if err := g.CancelChallenge(first.ID); err != nil {
		t.Fatalf("CancelChallenge failed: %v", err)
	}
	third := beginTestChallenge(t, g, "alice", "rp.example")
	registerTestCredential(t, g, "alice", "cred-1", "rp.example", 5)
	if _, err := g.VerifyAssertion("alice", "cred-1", third.ID, 6); err != nil {
		t.Fatalf("assertion failed: %v", err)
	}
	if stats := g.Stats(); stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestSnapshotRestoresCounterHighWater(t *testing.T) {
	g := impl.NewPasskeyGate(testPasskeyConfig())
	registerTestCredential(t, g, "alice", "cred-1", "rp.example", 5)
	challenge := beginTestChallenge(t, g, "alice", "rp.example")
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewPasskeyGate(testPasskeyConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	view, ok := restored.CredentialView("cred-1")
	if !ok || view.SignCount != 5 || view.State != impl.CredentialActive {
		t.Fatalf("restored credential = %+v/%v, want the active counter-five credential", view, ok)
	}
	assertion, err := restored.VerifyAssertion("alice", "cred-1", challenge.ID, 6)
	if err != nil {
		t.Fatalf("assertion after restore failed: %v", err)
	}
	if assertion.SignCount != 6 {
		t.Fatalf("assertion counter = %d, want 6", assertion.SignCount)
	}
	next := beginTestChallenge(t, restored, "alice", "rp.example")
	if _, err := restored.VerifyAssertion("alice", "cred-1", next.ID, 7); err != nil {
		t.Fatalf("second assertion after restore failed: %v", err)
	}
}

func TestConcurrentAssertionsOnDistinctCredentials(t *testing.T) {
	cfg := testPasskeyConfig()
	cfg.MaxCredentialsPerUser = 8
	cfg.MaxChallenges = 16
	g := impl.NewPasskeyGate(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			user := fmt.Sprintf("user-%02d", i)
			credentialID := fmt.Sprintf("cred-%02d", i)
			if _, err := g.RegisterCredential(user, credentialID, "rp.example", 1); err != nil {
				errs[i] = err
				return
			}
			challenge, err := g.BeginChallenge(user, "rp.example")
			if err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = g.VerifyAssertion(user, credentialID, challenge.ID, 2)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("assertion %d failed: %v", i, err)
		}
	}
	if stats := g.Stats(); stats.Credentials != workers || stats.Accepted != workers || stats.Consumed != workers {
		t.Fatalf("stats = %+v, want %d credentials and assertions", stats, workers)
	}
	for i := 0; i < workers; i++ {
		view, ok := g.CredentialView(fmt.Sprintf("cred-%02d", i))
		if !ok || view.SignCount != 2 {
			t.Fatalf("credential %d = %+v/%v, want counter two", i, view, ok)
		}
	}
}
