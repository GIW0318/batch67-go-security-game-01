package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-webauthn-credential-cache"
)

func webauthnTestConfig() impl.Config {
	return impl.Config{
		MaxCredentials:        8,
		MaxChallenges:         8,
		MaxCredentialsPerUser: 4,
		ChallengeLifetime:     2,
		RetentionGenerations:  1,
	}
}

func mustBeginChallenge(t *testing.T, c *impl.CredentialCache, challengeID, userID string) impl.ChallengeRecord {
	t.Helper()
	record, err := c.BeginChallenge(challengeID, userID)
	if err != nil {
		t.Fatalf("BeginChallenge(%q, %q): %v", challengeID, userID, err)
	}
	return record
}

func mustRegister(t *testing.T, c *impl.CredentialCache, credentialID, userID, algorithm, challengeID string) impl.Registration {
	t.Helper()
	registration, err := c.Register(impl.CredentialSpec{
		CredentialID: credentialID,
		UserID:       userID,
		Algorithm:    algorithm,
		ChallengeID:  challengeID,
	})
	if err != nil {
		t.Fatalf("Register(%q, %q): %v", credentialID, userID, err)
	}
	return registration
}

func TestConfigureRejectsDegenerateBounds(t *testing.T) {
	c := impl.NewCredentialCache(webauthnTestConfig())
	if err := c.Configure(impl.Config{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	if got := c.Config(); got != webauthnTestConfig() {
		t.Fatalf("Config after rejected configure = %+v, want the original bounds", got)
	}
}

func TestConfigureAppliesTighterCredentialCaps(t *testing.T) {
	c := impl.NewCredentialCache(webauthnTestConfig())
	cfg := impl.Config{
		MaxCredentials:        3,
		MaxChallenges:         6,
		MaxCredentialsPerUser: 1,
		ChallengeLifetime:     2,
		RetentionGenerations:  1,
	}
	if err := c.Configure(cfg); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	if got := c.Config(); got != cfg {
		t.Fatalf("Config after configure = %+v, want %+v", got, cfg)
	}
	mustBeginChallenge(t, c, "challenge-one", "user-one")
	mustRegister(t, c, "credential-one", "user-one", "ES256", "challenge-one")
	mustBeginChallenge(t, c, "challenge-two", "user-two")
	mustRegister(t, c, "credential-two", "user-two", "ES256", "challenge-two")
	mustBeginChallenge(t, c, "challenge-three", "user-three")
	mustRegister(t, c, "credential-three", "user-three", "ES256", "challenge-three")
	mustBeginChallenge(t, c, "challenge-four", "user-four")
	if _, err := c.Register(impl.CredentialSpec{CredentialID: "credential-four", UserID: "user-four", Algorithm: "ES256", ChallengeID: "challenge-four"}); !errors.Is(err, impl.ErrCredentialCapacity) {
		t.Fatalf("over-capacity register error = %v, want ErrCredentialCapacity", err)
	}
	if stored, ok := c.Challenge("challenge-four"); !ok || stored.State != impl.ChallengePending {
		t.Fatalf("challenge after rejected register = %+v/%v, want it pending", stored, ok)
	}
	mustBeginChallenge(t, c, "challenge-five", "user-one")
	if _, err := c.Register(impl.CredentialSpec{CredentialID: "credential-five", UserID: "user-one", Algorithm: "ES256", ChallengeID: "challenge-five"}); !errors.Is(err, impl.ErrUserCredentialBudget) {
		t.Fatalf("over-budget register error = %v, want ErrUserCredentialBudget", err)
	}
	if got := c.CredentialCount(); got != 3 {
		t.Fatalf("CredentialCount = %d, want 3", got)
	}
	if got := c.ActiveCredentialCount(); got != 3 {
		t.Fatalf("ActiveCredentialCount = %d, want 3", got)
	}
	if got := c.UserCredentialCount("user-one"); got != 1 {
		t.Fatalf("UserCredentialCount(user-one) = %d, want 1", got)
	}
	if stats := c.Stats(); stats.Credentials != 3 || stats.Registrations != 3 || stats.RegistrationsRejected != 2 || stats.Challenges != 5 || stats.PendingChallenges != 2 {
		t.Fatalf("stats = %+v, want three credentials and two pending challenges", stats)
	}
}

func TestRotateGenerationStampsCredentialsAndChallenges(t *testing.T) {
	c := impl.NewCredentialCache(webauthnTestConfig())
	first := mustBeginChallenge(t, c, "challenge-first", "user-first")
	if first.Generation != 1 || first.State != impl.ChallengePending {
		t.Fatalf("first challenge = %+v, want a pending challenge at generation 1", first)
	}
	firstRegistration := mustRegister(t, c, "credential-first", "user-first", "ES256", "challenge-first")
	if firstRegistration.Credential.Generation != 1 || firstRegistration.Credential.Revision != 1 {
		t.Fatalf("first credential = %+v, want generation 1 at revision 1", firstRegistration.Credential)
	}
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	if got := c.Generation(); got != 2 {
		t.Fatalf("Generation = %d, want 2", got)
	}
	second := mustBeginChallenge(t, c, "challenge-second", "user-second")
	if second.Generation != 2 {
		t.Fatalf("second challenge generation = %d, want 2", second.Generation)
	}
	secondRegistration := mustRegister(t, c, "credential-second", "user-second", "ES256", "challenge-second")
	if secondRegistration.Credential.Generation != 2 || secondRegistration.Credential.Revision != 2 {
		t.Fatalf("second credential = %+v, want generation 2 at revision 2", secondRegistration.Credential)
	}
	if stored, ok := c.Credential("credential-first"); !ok || stored.Generation != 1 || stored.Revision != 1 {
		t.Fatalf("first credential after rotation = %+v/%v, want generation 1 at revision 1", stored, ok)
	}
	if stats := c.Stats(); stats.Generation != 2 || stats.Revision != 2 || stats.Registrations != 2 {
		t.Fatalf("stats = %+v, want two registrations at generation 2", stats)
	}
}

func TestBeginChallengeAndRegisterCredential(t *testing.T) {
	c := impl.NewCredentialCache(webauthnTestConfig())
	challenge := mustBeginChallenge(t, c, "challenge-main", "user-main")
	if challenge.ChallengeID != "challenge-main" || challenge.UserID != "user-main" || challenge.State != impl.ChallengePending || challenge.Generation != 1 {
		t.Fatalf("challenge = %+v, want a pending challenge at generation 1", challenge)
	}
	if stored, ok := c.Challenge("challenge-main"); !ok || stored.State != impl.ChallengePending {
		t.Fatalf("stored challenge = %+v/%v, want it pending", stored, ok)
	}
	if pending := c.ChallengesFor("user-main"); len(pending) != 1 || pending[0].ChallengeID != "challenge-main" {
		t.Fatalf("ChallengesFor = %+v, want the pending challenge", pending)
	}
	registration := mustRegister(t, c, "credential-main", "user-main", "ES256", "challenge-main")
	credential := registration.Credential
	if credential.CredentialID != "credential-main" || credential.UserID != "user-main" || credential.Algorithm != "ES256" {
		t.Fatalf("registered credential = %+v, want the registered identity", credential)
	}
	if credential.State != impl.CredentialActive || credential.SignCount != 0 || credential.Revision != 1 || credential.Generation != 1 || credential.Authentications != 0 {
		t.Fatalf("registered credential = %+v, want a fresh active credential at revision 1", credential)
	}
	if registration.Challenge.State != impl.ChallengeConsumed {
		t.Fatalf("registration challenge = %+v, want it consumed", registration.Challenge)
	}
	if stored, ok := c.Challenge("challenge-main"); !ok || stored.State != impl.ChallengeConsumed {
		t.Fatalf("stored challenge after registration = %+v/%v, want it consumed", stored, ok)
	}
	if got := c.CredentialCount(); got != 1 {
		t.Fatalf("CredentialCount = %d, want 1", got)
	}
	if got := c.ActiveCredentialCount(); got != 1 {
		t.Fatalf("ActiveCredentialCount = %d, want 1", got)
	}
	if got := c.UserCredentialCount("user-main"); got != 1 {
		t.Fatalf("UserCredentialCount = %d, want 1", got)
	}
	stats := c.Stats()
	if stats.Registrations != 1 || stats.ChallengesIssued != 1 || stats.ChallengesConsumed != 1 || stats.PendingChallenges != 0 {
		t.Fatalf("stats = %+v, want one registration consuming one challenge", stats)
	}
}

func TestRegisterRejectsMismatchedChallenge(t *testing.T) {
	c := impl.NewCredentialCache(webauthnTestConfig())
	mustBeginChallenge(t, c, "challenge-mismatch", "user-a")
	if _, err := c.Register(impl.CredentialSpec{CredentialID: "credential-mismatch", UserID: "user-b", Algorithm: "ES256", ChallengeID: "challenge-mismatch"}); !errors.Is(err, impl.ErrChallengeMismatch) {
		t.Fatalf("mismatched register error = %v, want ErrChallengeMismatch", err)
	}
	if _, ok := c.Credential("credential-mismatch"); ok {
		t.Fatal("credential was installed despite the challenge mismatch")
	}
	if stored, ok := c.Challenge("challenge-mismatch"); !ok || stored.State != impl.ChallengePending {
		t.Fatalf("challenge after mismatch = %+v/%v, want it pending", stored, ok)
	}
	if stats := c.Stats(); stats.Registrations != 0 || stats.RegistrationsRejected != 1 || stats.Credentials != 0 {
		t.Fatalf("stats = %+v, want no registration and one rejection", stats)
	}
}

func TestAuthenticateAdvancesSignCountOnce(t *testing.T) {
	c := impl.NewCredentialCache(webauthnTestConfig())
	mustBeginChallenge(t, c, "challenge-auth", "user-auth")
	mustRegister(t, c, "credential-auth", "user-auth", "ES256", "challenge-auth")
	accepted, err := c.Authenticate("credential-auth", 5)
	if err != nil {
		t.Fatalf("Authenticate(fresh): %v", err)
	}
	if !accepted.Accepted || accepted.Reason != impl.ReasonAccepted || accepted.SignCount != 5 {
		t.Fatalf("verdict = %+v, want an accepted sign count of 5", accepted)
	}
	if accepted.Revision != 1 || accepted.Generation != 1 {
		t.Fatalf("verdict = %+v, want revision 1 at generation 1", accepted)
	}
	stored, ok := c.Credential("credential-auth")
	if !ok || stored.SignCount != 5 || stored.Authentications != 1 || stored.Revision != 1 {
		t.Fatalf("stored credential = %+v/%v, want sign count 5 at revision 1", stored, ok)
	}
	replayed, err := c.Authenticate("credential-auth", 5)
	if err != nil {
		t.Fatalf("Authenticate(replay): %v", err)
	}
	if replayed.Accepted || replayed.Reason != impl.ReasonReplay {
		t.Fatalf("replay verdict = %+v, want a rejected replay", replayed)
	}
	lowered, err := c.Authenticate("credential-auth", 4)
	if err != nil {
		t.Fatalf("Authenticate(lower): %v", err)
	}
	if lowered.Accepted || lowered.Reason != impl.ReasonReplay {
		t.Fatalf("lower verdict = %+v, want a rejected replay", lowered)
	}
	if _, err := c.RevokeCredential("credential-auth"); err != nil {
		t.Fatalf("RevokeCredential: %v", err)
	}
	revoked, err := c.Authenticate("credential-auth", 6)
	if err != nil {
		t.Fatalf("Authenticate(revoked): %v", err)
	}
	if revoked.Accepted || revoked.Reason != impl.ReasonRevoked {
		t.Fatalf("revoked verdict = %+v, want a rejected revocation", revoked)
	}
	if stored, ok := c.Credential("credential-auth"); !ok || stored.SignCount != 5 || stored.Authentications != 1 || stored.Revision != 2 || stored.State != impl.CredentialRevoked {
		t.Fatalf("stored credential after rejected attempts = %+v/%v, want sign count 5 at revision 2", stored, ok)
	}
	stats := c.Stats()
	if stats.Authentications != 1 || stats.AuthRejected != 3 || stats.Revocations != 1 || stats.ActiveCredentials != 0 || stats.RevokedCredentials != 1 {
		t.Fatalf("stats = %+v, want one accepted and three rejected authentications", stats)
	}
}

func TestRevokeCredentialAndUserStopAuthentication(t *testing.T) {
	c := impl.NewCredentialCache(webauthnTestConfig())
	mustBeginChallenge(t, c, "challenge-revoke-one", "user-one")
	mustRegister(t, c, "credential-revoke-one", "user-one", "ES256", "challenge-revoke-one")
	mustBeginChallenge(t, c, "challenge-revoke-two", "user-two")
	mustRegister(t, c, "credential-revoke-two", "user-two", "ES256", "challenge-revoke-two")
	revoked, err := c.RevokeCredential("credential-revoke-one")
	if err != nil {
		t.Fatalf("RevokeCredential: %v", err)
	}
	if revoked.State != impl.CredentialRevoked || revoked.Revision != 3 {
		t.Fatalf("revoked credential = %+v, want a revoked record at revision 3", revoked)
	}
	if _, err := c.RevokeCredential("credential-revoke-one"); !errors.Is(err, impl.ErrCredentialRevoked) {
		t.Fatalf("repeated revocation error = %v, want ErrCredentialRevoked", err)
	}
	if _, err := c.RevokeCredential("credential-missing"); !errors.Is(err, impl.ErrCredentialUnknown) {
		t.Fatalf("unknown revocation error = %v, want ErrCredentialUnknown", err)
	}
	count, err := c.RevokeUser("user-two")
	if err != nil {
		t.Fatalf("RevokeUser: %v", err)
	}
	if count != 1 {
		t.Fatalf("RevokeUser count = %d, want 1", count)
	}
	verdict, err := c.Authenticate("credential-revoke-two", 1)
	if err != nil {
		t.Fatalf("Authenticate(revoked): %v", err)
	}
	if verdict.Accepted || verdict.Reason != impl.ReasonRevoked {
		t.Fatalf("verdict = %+v, want a rejected revocation", verdict)
	}
	count, err = c.RevokeUser("user-two")
	if err != nil {
		t.Fatalf("repeated RevokeUser: %v", err)
	}
	if count != 0 {
		t.Fatalf("repeated RevokeUser count = %d, want 0", count)
	}
	stats := c.Stats()
	if stats.Revocations != 2 || stats.ActiveCredentials != 0 || stats.RevokedCredentials != 2 || stats.AuthRejected != 1 {
		t.Fatalf("stats = %+v, want two revocations and no active credentials", stats)
	}
}

func TestConsumeChallengeBurnsOnce(t *testing.T) {
	c := impl.NewCredentialCache(webauthnTestConfig())
	mustBeginChallenge(t, c, "challenge-burn", "user-burn")
	consumed, err := c.ConsumeChallenge("challenge-burn")
	if err != nil {
		t.Fatalf("ConsumeChallenge: %v", err)
	}
	if consumed.State != impl.ChallengeConsumed || consumed.ChallengeID != "challenge-burn" {
		t.Fatalf("consumed challenge = %+v, want a consumed record", consumed)
	}
	if _, err := c.ConsumeChallenge("challenge-burn"); !errors.Is(err, impl.ErrChallengeConsumed) {
		t.Fatalf("repeated consume error = %v, want ErrChallengeConsumed", err)
	}
	if _, err := c.Register(impl.CredentialSpec{CredentialID: "credential-burn", UserID: "user-burn", Algorithm: "ES256", ChallengeID: "challenge-burn"}); !errors.Is(err, impl.ErrChallengeConsumed) {
		t.Fatalf("register with consumed challenge error = %v, want ErrChallengeConsumed", err)
	}
	if _, ok := c.Credential("credential-burn"); ok {
		t.Fatal("credential was installed with a consumed challenge")
	}
	if stats := c.Stats(); stats.ChallengesConsumed != 1 || stats.Registrations != 0 || stats.PendingChallenges != 0 {
		t.Fatalf("stats = %+v, want one consumed challenge and no registration", stats)
	}
}

func TestExpireChallengesOutsideLifetime(t *testing.T) {
	cfg := webauthnTestConfig()
	cfg.ChallengeLifetime = 1
	c := impl.NewCredentialCache(cfg)
	mustBeginChallenge(t, c, "challenge-expire", "user-expire")
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	report, err := c.ExpireChallenges()
	if err != nil {
		t.Fatalf("ExpireChallenges: %v", err)
	}
	if report.ExpiredChallenges != 1 || report.RemainingChallenges != 0 || report.Generation != 2 {
		t.Fatalf("expire report = %+v, want one expired challenge at generation 2", report)
	}
	if stored, ok := c.Challenge("challenge-expire"); !ok || stored.State != impl.ChallengeExpired {
		t.Fatalf("challenge after expiry = %+v/%v, want it expired", stored, ok)
	}
	report, err = c.ExpireChallenges()
	if err != nil {
		t.Fatalf("repeated ExpireChallenges: %v", err)
	}
	if report.ExpiredChallenges != 0 || report.RemainingChallenges != 0 {
		t.Fatalf("repeated expire report = %+v, want nothing newly expired", report)
	}
	if _, err := c.Register(impl.CredentialSpec{CredentialID: "credential-expire", UserID: "user-expire", Algorithm: "ES256", ChallengeID: "challenge-expire"}); !errors.Is(err, impl.ErrChallengeExpired) {
		t.Fatalf("register with expired challenge error = %v, want ErrChallengeExpired", err)
	}
	if stats := c.Stats(); stats.ChallengesExpired != 1 || stats.Registrations != 0 {
		t.Fatalf("stats = %+v, want one expired challenge and no registration", stats)
	}
}

func TestRejectEmptyAndDuplicateInputs(t *testing.T) {
	c := impl.NewCredentialCache(webauthnTestConfig())
	if _, err := c.BeginChallenge("", "user"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty challenge id error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.BeginChallenge("challenge", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty challenge user error = %v, want ErrInvalidArgument", err)
	}
	badSpecs := []impl.CredentialSpec{
		{CredentialID: "", UserID: "user", Algorithm: "ES256", ChallengeID: "challenge"},
		{CredentialID: "credential", UserID: "", Algorithm: "ES256", ChallengeID: "challenge"},
		{CredentialID: "credential", UserID: "user", Algorithm: "", ChallengeID: "challenge"},
		{CredentialID: "credential", UserID: "user", Algorithm: "ES256", ChallengeID: ""},
	}
	for _, spec := range badSpecs {
		if _, err := c.Register(spec); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Register(%+v) error = %v, want ErrInvalidArgument", spec, err)
		}
	}
	mustBeginChallenge(t, c, "challenge-dup", "user-dup")
	if _, err := c.BeginChallenge("challenge-dup", "user-other"); !errors.Is(err, impl.ErrChallengeExists) {
		t.Fatalf("duplicate challenge error = %v, want ErrChallengeExists", err)
	}
	mustRegister(t, c, "credential-dup", "user-dup", "ES256", "challenge-dup")
	mustBeginChallenge(t, c, "challenge-dup-two", "user-dup")
	if _, err := c.Register(impl.CredentialSpec{CredentialID: "credential-dup", UserID: "user-dup", Algorithm: "ES256", ChallengeID: "challenge-dup-two"}); !errors.Is(err, impl.ErrCredentialExists) {
		t.Fatalf("duplicate credential error = %v, want ErrCredentialExists", err)
	}
	if stored, ok := c.Challenge("challenge-dup-two"); !ok || stored.State != impl.ChallengePending {
		t.Fatalf("second challenge after duplicate = %+v/%v, want it pending", stored, ok)
	}
	if _, err := c.ConsumeChallenge("challenge-missing"); !errors.Is(err, impl.ErrChallengeUnknown) {
		t.Fatalf("unknown consume error = %v, want ErrChallengeUnknown", err)
	}
	if _, err := c.Authenticate("credential-missing", 1); !errors.Is(err, impl.ErrCredentialUnknown) {
		t.Fatalf("unknown authenticate error = %v, want ErrCredentialUnknown", err)
	}
	if got := c.CredentialCount(); got != 1 {
		t.Fatalf("CredentialCount = %d, want 1", got)
	}
	if stats := c.Stats(); stats.Registrations != 1 || stats.Challenges != 2 || stats.PendingChallenges != 1 {
		t.Fatalf("stats = %+v, want one registration and one pending challenge", stats)
	}
}

func TestCredentialCapacityStopsAtLimit(t *testing.T) {
	cfg := webauthnTestConfig()
	cfg.MaxCredentials = 3
	cfg.MaxCredentialsPerUser = 3
	c := impl.NewCredentialCache(cfg)
	for i := 1; i <= 3; i++ {
		challengeID := fmt.Sprintf("challenge-cap-%d", i)
		credentialID := fmt.Sprintf("credential-cap-%d", i)
		mustBeginChallenge(t, c, challengeID, fmt.Sprintf("user-cap-%d", i))
		mustRegister(t, c, credentialID, fmt.Sprintf("user-cap-%d", i), "ES256", challengeID)
	}
	mustBeginChallenge(t, c, "challenge-cap-four", "user-cap-four")
	if _, err := c.Register(impl.CredentialSpec{CredentialID: "credential-cap-four", UserID: "user-cap-four", Algorithm: "ES256", ChallengeID: "challenge-cap-four"}); !errors.Is(err, impl.ErrCredentialCapacity) {
		t.Fatalf("over-capacity register error = %v, want ErrCredentialCapacity", err)
	}
	if _, err := c.RevokeCredential("credential-cap-1"); err != nil {
		t.Fatalf("RevokeCredential: %v", err)
	}
	mustBeginChallenge(t, c, "challenge-cap-five", "user-cap-five")
	if _, err := c.Register(impl.CredentialSpec{CredentialID: "credential-cap-five", UserID: "user-cap-five", Algorithm: "ES256", ChallengeID: "challenge-cap-five"}); !errors.Is(err, impl.ErrCredentialCapacity) {
		t.Fatalf("register over a tombstone error = %v, want ErrCredentialCapacity", err)
	}
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	report, err := c.Compact()
	if err != nil {
		t.Fatalf("Compact at the retention boundary: %v", err)
	}
	if report.ReclaimedCredentials != 0 || report.ReclaimedChallenges != 0 || report.RemainingCredentials != 3 {
		t.Fatalf("compaction report at the boundary = %+v, want nothing reclaimed", report)
	}
	if got := c.RotateGeneration(); got != 3 {
		t.Fatalf("second RotateGeneration = %d, want 3", got)
	}
	report, err = c.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if report.ReclaimedCredentials != 1 || report.ReclaimedChallenges != 3 || report.RemainingCredentials != 2 {
		t.Fatalf("compaction report past the window = %+v, want one credential reclaimed", report)
	}
	if _, ok := c.Credential("credential-cap-1"); ok {
		t.Fatal("compaction kept the revoked credential")
	}
	mustBeginChallenge(t, c, "challenge-cap-six", "user-cap-one")
	reinstalled := mustRegister(t, c, "credential-cap-1", "user-cap-one", "ES256", "challenge-cap-six")
	if reinstalled.Credential.State != impl.CredentialActive || reinstalled.Credential.Generation != 3 || reinstalled.Credential.Revision != 5 {
		t.Fatalf("reinstalled credential = %+v, want a fresh record at revision 5", reinstalled.Credential)
	}
	if got := c.CredentialCount(); got != 3 {
		t.Fatalf("CredentialCount after reinstall = %d, want 3", got)
	}
	stats := c.Stats()
	if stats.Compactions != 2 || stats.ReclaimedCredentials != 1 || stats.ReclaimedChallenges != 3 || stats.Credentials != 3 || stats.Revision != 5 {
		t.Fatalf("stats = %+v, want one reclaimed credential and three tracked", stats)
	}
}

func TestChallengeCapacityStopsAtLimit(t *testing.T) {
	cfg := webauthnTestConfig()
	cfg.MaxChallenges = 3
	c := impl.NewCredentialCache(cfg)
	mustBeginChallenge(t, c, "challenge-cap-a", "user-a")
	mustBeginChallenge(t, c, "challenge-cap-b", "user-b")
	mustBeginChallenge(t, c, "challenge-cap-c", "user-c")
	if _, err := c.BeginChallenge("challenge-cap-d", "user-d"); !errors.Is(err, impl.ErrChallengeCapacity) {
		t.Fatalf("over-capacity challenge error = %v, want ErrChallengeCapacity", err)
	}
	if _, err := c.ConsumeChallenge("challenge-cap-a"); err != nil {
		t.Fatalf("ConsumeChallenge: %v", err)
	}
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	report, err := c.Compact()
	if err != nil {
		t.Fatalf("Compact at the retention boundary: %v", err)
	}
	if report.ReclaimedChallenges != 0 || report.RemainingChallenges != 3 {
		t.Fatalf("compaction report at the boundary = %+v, want all three kept", report)
	}
	if got := c.RotateGeneration(); got != 3 {
		t.Fatalf("second RotateGeneration = %d, want 3", got)
	}
	report, err = c.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if report.ReclaimedChallenges != 1 || report.RemainingChallenges != 2 {
		t.Fatalf("compaction report past the window = %+v, want one challenge reclaimed", report)
	}
	mustBeginChallenge(t, c, "challenge-cap-e", "user-e")
	if got := c.Stats().Challenges; got != 3 {
		t.Fatalf("tracked challenges = %d, want 3", got)
	}
	if _, err := c.Register(impl.CredentialSpec{CredentialID: "credential-cap-b", UserID: "user-b", Algorithm: "ES256", ChallengeID: "challenge-cap-b"}); !errors.Is(err, impl.ErrChallengeExpired) {
		t.Fatalf("register with stale challenge error = %v, want ErrChallengeExpired", err)
	}
	stats := c.Stats()
	if stats.ChallengesIssued != 4 || stats.ChallengesConsumed != 1 || stats.PendingChallenges != 3 {
		t.Fatalf("stats = %+v, want four issued challenges and three pending", stats)
	}
}

func TestCompactReclaimsRevokedRecords(t *testing.T) {
	c := impl.NewCredentialCache(webauthnTestConfig())
	mustBeginChallenge(t, c, "challenge-compact-one", "user-one")
	mustRegister(t, c, "credential-compact-one", "user-one", "ES256", "challenge-compact-one")
	mustBeginChallenge(t, c, "challenge-compact-two", "user-two")
	mustRegister(t, c, "credential-compact-two", "user-two", "ES256", "challenge-compact-two")
	if _, err := c.RevokeCredential("credential-compact-one"); err != nil {
		t.Fatalf("RevokeCredential: %v", err)
	}
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	report, err := c.Compact()
	if err != nil {
		t.Fatalf("Compact at the retention boundary: %v", err)
	}
	if report.ReclaimedCredentials != 0 || report.ReclaimedChallenges != 0 || report.RemainingCredentials != 2 || report.RemainingChallenges != 2 {
		t.Fatalf("compaction report at the boundary = %+v, want nothing reclaimed", report)
	}
	if got := c.RotateGeneration(); got != 3 {
		t.Fatalf("second RotateGeneration = %d, want 3", got)
	}
	report, err = c.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if report.ReclaimedCredentials != 1 || report.ReclaimedChallenges != 2 || report.RemainingCredentials != 1 || report.RemainingChallenges != 0 || report.Generation != 3 {
		t.Fatalf("compaction report past the window = %+v, want the revoked credential and both challenges reclaimed", report)
	}
	if got := c.CredentialCount(); got != 1 {
		t.Fatalf("CredentialCount after compaction = %d, want 1", got)
	}
	if _, ok := c.Credential("credential-compact-one"); ok {
		t.Fatal("compaction kept the revoked credential")
	}
	mustBeginChallenge(t, c, "challenge-compact-three", "user-one")
	reinstalled := mustRegister(t, c, "credential-compact-one", "user-one", "ES256", "challenge-compact-three")
	if reinstalled.Credential.Revision != 4 || reinstalled.Credential.Generation != 3 || reinstalled.Credential.State != impl.CredentialActive {
		t.Fatalf("reinstalled credential = %+v, want a fresh record at revision 4", reinstalled.Credential)
	}
	stats := c.Stats()
	if stats.Compactions != 2 || stats.ReclaimedCredentials != 1 || stats.ReclaimedChallenges != 2 || stats.Credentials != 2 || stats.Revision != 4 {
		t.Fatalf("stats = %+v, want two compactions and two tracked credentials", stats)
	}
	if last := c.LastCompaction(); last.ReclaimedCredentials != 1 || last.ReclaimedChallenges != 2 || last.Generation != 3 {
		t.Fatalf("LastCompaction = %+v, want the latest pass", last)
	}
}

func TestSnapshotRestorePreservesCredentialCache(t *testing.T) {
	c := impl.NewCredentialCache(webauthnTestConfig())
	mustBeginChallenge(t, c, "challenge-snap-one", "user-one")
	mustRegister(t, c, "credential-snap-one", "user-one", "ES256", "challenge-snap-one")
	mustBeginChallenge(t, c, "challenge-snap-two", "user-two")
	mustRegister(t, c, "credential-snap-two", "user-two", "ES256", "challenge-snap-two")
	if verdict, err := c.Authenticate("credential-snap-one", 3); err != nil || !verdict.Accepted {
		t.Fatalf("Authenticate before snapshot = %+v/%v, want an accepted attempt", verdict, err)
	}
	if _, err := c.RevokeCredential("credential-snap-two"); err != nil {
		t.Fatalf("RevokeCredential: %v", err)
	}
	mustBeginChallenge(t, c, "challenge-snap-three", "user-one")
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	restored := impl.NewCredentialCache(webauthnTestConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.Generation(); got != 2 {
		t.Fatalf("restored generation = %d, want 2", got)
	}
	if got := restored.Revision(); got != 3 {
		t.Fatalf("restored revision = %d, want 3", got)
	}
	if got := restored.CredentialCount(); got != 2 {
		t.Fatalf("restored CredentialCount = %d, want 2", got)
	}
	if got := restored.ActiveCredentialCount(); got != 1 {
		t.Fatalf("restored ActiveCredentialCount = %d, want 1", got)
	}
	if got := restored.UserCredentialCount("user-one"); got != 1 {
		t.Fatalf("restored UserCredentialCount = %d, want 1", got)
	}
	first, ok := restored.Credential("credential-snap-one")
	if !ok || first.State != impl.CredentialActive || first.SignCount != 3 || first.Authentications != 1 || first.Revision != 1 || first.Generation != 1 {
		t.Fatalf("restored credential = %+v/%v, want the snapshotted active record", first, ok)
	}
	second, ok := restored.Credential("credential-snap-two")
	if !ok || second.State != impl.CredentialRevoked || second.Revision != 3 || second.Generation != 1 {
		t.Fatalf("restored revoked credential = %+v/%v, want the snapshotted tombstone", second, ok)
	}
	if pending, ok := restored.Challenge("challenge-snap-three"); !ok || pending.State != impl.ChallengePending || pending.Generation != 1 {
		t.Fatalf("restored challenge = %+v/%v, want the pending challenge", pending, ok)
	}
	registration := mustRegister(t, restored, "credential-snap-three", "user-one", "ES256", "challenge-snap-three")
	if registration.Credential.Revision != 4 || registration.Credential.Generation != 2 {
		t.Fatalf("registration after restore = %+v, want revision 4 at generation 2", registration.Credential)
	}
	verdict, err := restored.Authenticate("credential-snap-one", 5)
	if err != nil || !verdict.Accepted || verdict.SignCount != 5 {
		t.Fatalf("Authenticate after restore = %+v/%v, want an accepted sign count of 5", verdict, err)
	}
	stats := restored.Stats()
	if stats.Registrations != 3 || stats.Revocations != 1 || stats.Authentications != 2 || stats.Revision != 4 {
		t.Fatalf("restored stats = %+v, want the snapshotted counters plus one registration", stats)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(garbage) error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.CredentialCount(); got != 3 {
		t.Fatalf("CredentialCount after rejected restore = %d, want 3", got)
	}
	if got := restored.Revision(); got != 4 {
		t.Fatalf("revision after rejected restore = %d, want 4", got)
	}
	if stored, ok := restored.Credential("credential-snap-one"); !ok || stored.SignCount != 5 || stored.Authentications != 2 {
		t.Fatalf("credential after rejected restore = %+v/%v, want the authenticated record", stored, ok)
	}
}

func TestConcurrentRegisterDistinctCredentials(t *testing.T) {
	c := impl.NewCredentialCache(webauthnTestConfig())
	const count = 8
	for i := 0; i < count; i++ {
		mustBeginChallenge(t, c, fmt.Sprintf("challenge-concurrent-%d", i), fmt.Sprintf("user-concurrent-%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			registration, err := c.Register(impl.CredentialSpec{
				CredentialID: fmt.Sprintf("credential-concurrent-%d", index),
				UserID:       fmt.Sprintf("user-concurrent-%d", index),
				Algorithm:    "ES256",
				ChallengeID:  fmt.Sprintf("challenge-concurrent-%d", index),
			})
			if err != nil {
				failures <- fmt.Errorf("Register(%d): %w", index, err)
				return
			}
			if registration.Credential.State != impl.CredentialActive || registration.Challenge.State != impl.ChallengeConsumed {
				failures <- fmt.Errorf("registration %d = %+v", index, registration)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent register: %v", err)
	}
	if got := c.CredentialCount(); got != count {
		t.Fatalf("CredentialCount = %d, want %d", got, count)
	}
	if got := c.ActiveCredentialCount(); got != count {
		t.Fatalf("ActiveCredentialCount = %d, want %d", got, count)
	}
	for i := 0; i < count; i++ {
		credentialID := fmt.Sprintf("credential-concurrent-%d", i)
		stored, ok := c.Credential(credentialID)
		if !ok || stored.State != impl.CredentialActive || stored.Generation != 1 {
			t.Fatalf("credential %q = %+v/%v, want an active record at generation 1", credentialID, stored, ok)
		}
		challenge, ok := c.Challenge(fmt.Sprintf("challenge-concurrent-%d", i))
		if !ok || challenge.State != impl.ChallengeConsumed {
			t.Fatalf("challenge %d = %+v/%v, want it consumed", i, challenge, ok)
		}
	}
	stats := c.Stats()
	if stats.Registrations != count || stats.ChallengesConsumed != count || stats.Revision != count || stats.PendingChallenges != 0 {
		t.Fatalf("stats = %+v, want %d registrations consuming %d challenges", stats, count, count)
	}
}
