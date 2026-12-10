package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-saml-assertion-replay-cache"
)

func testSAMLCacheConfig() impl.SAMLCacheConfig {
	return impl.SAMLCacheConfig{
		MaxAssertions:     64,
		MaxPerIssuer:      8,
		AssertionLifetime: 2,
		ReplayRetention:   1,
		SweepBudget:       16,
	}
}

func newSAMLReplayCache(t *testing.T) *impl.SAMLAssertionReplayCache {
	t.Helper()
	return impl.NewSAMLAssertionReplayCache(testSAMLCacheConfig())
}

func mustRegisterAssertion(t *testing.T, cache *impl.SAMLAssertionReplayCache, assertionID, issuerID, subjectID string) impl.Assertion {
	t.Helper()
	assertion, err := cache.RegisterAssertion(impl.AssertionSpec{
		AssertionID: assertionID,
		IssuerID:    issuerID,
		SubjectID:   subjectID,
		AudienceID:  "sp",
	})
	if err != nil {
		t.Fatalf("RegisterAssertion(%s, %s, %s): %v", assertionID, issuerID, subjectID, err)
	}
	return assertion
}

func mustExchangeAssertion(t *testing.T, cache *impl.SAMLAssertionReplayCache, assertionID, consumerID string) impl.Consumption {
	t.Helper()
	consumption, err := cache.Exchange(assertionID, consumerID)
	if err != nil {
		t.Fatalf("Exchange(%s, %s): %v", assertionID, consumerID, err)
	}
	return consumption
}

func TestNewReplayCacheReportsEmptyState(t *testing.T) {
	cache := newSAMLReplayCache(t)
	if got := cache.Config(); got != testSAMLCacheConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, testSAMLCacheConfig())
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh cache", got)
	}
	if _, ok := cache.Assertion("assertion-1"); ok {
		t.Fatal("Assertion reported an assertion that was never registered")
	}
	if got := cache.Assertions(); len(got) != 0 {
		t.Fatalf("Assertions() = %+v, want no assertions", got)
	}
	if got := cache.AssertionCount(); got != 0 {
		t.Fatalf("AssertionCount() = %d, want 0", got)
	}
	if _, ok := cache.Consumption("consumption-1"); ok {
		t.Fatal("Consumption reported an exchange that was never accepted")
	}
	if got := cache.Consumptions(); len(got) != 0 {
		t.Fatalf("Consumptions() = %+v, want no consumptions", got)
	}
	if _, ok := cache.Replay("assertion-1"); ok {
		t.Fatal("Replay reported an entry that was never written")
	}
	if cache.IsReplayed("assertion-1") {
		t.Fatal("IsReplayed reported an assertion that was never exchanged")
	}
	if got := cache.ReplayCount(); got != 0 {
		t.Fatalf("ReplayCount() = %d, want 0", got)
	}
	if got := cache.IssuerUsage("issuer-1"); got != 0 {
		t.Fatalf("IssuerUsage(issuer-1) = %d, want 0", got)
	}
	stats := cache.Stats()
	if stats.Assertions != 0 || stats.Pending != 0 || stats.Consumed != 0 || stats.Expired != 0 || stats.Revoked != 0 || stats.Replays != 0 {
		t.Fatalf("Stats() = %+v, want an empty cache", stats)
	}
	if stats.Issued != 0 || stats.Exchanged != 0 || stats.Expirations != 0 || stats.Revocations != 0 {
		t.Fatalf("Stats() = %+v, want zero activity counters", stats)
	}
	if stats.Swept != 0 || stats.ReclaimedAssertions != 0 || stats.ReclaimedReplays != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want zero maintenance counters", stats)
	}
	if stats.Generation != 1 {
		t.Fatalf("Stats().Generation = %d, want 1", stats.Generation)
	}
	first := mustRegisterAssertion(t, cache, "assertion-1", "issuer-1", "subject-1")
	if first.AssertionID != "assertion-1" || first.IssuerID != "issuer-1" || first.SubjectID != "subject-1" || first.AudienceID != "sp" {
		t.Fatalf("first assertion = %+v, want the registered identity", first)
	}
	if first.Status != impl.AssertionPending || first.Sequence != 1 || first.Generation != 1 || first.ExpiresAt != 3 {
		t.Fatalf("first assertion = %+v, want a pending assertion expiring at generation 3", first)
	}
}

func TestConfigureReplayCacheBoundsTakeEffect(t *testing.T) {
	cache := newSAMLReplayCache(t)
	tight := testSAMLCacheConfig()
	tight.MaxAssertions = 2
	if err := cache.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := cache.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	mustRegisterAssertion(t, cache, "assertion-1", "issuer-1", "subject-1")
	mustRegisterAssertion(t, cache, "assertion-2", "issuer-2", "subject-2")
	if _, err := cache.RegisterAssertion(impl.AssertionSpec{AssertionID: "assertion-3", IssuerID: "issuer-3", SubjectID: "subject-3", AudienceID: "sp"}); !errors.Is(err, impl.ErrAssertionLimit) {
		t.Fatalf("RegisterAssertion past the configured headroom = %v, want ErrAssertionLimit", err)
	}
	if stats := cache.Stats(); stats.Pending != 2 || stats.Issued != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two pending assertions and one rejection", stats)
	}
	if err := cache.ExpireAssertion("assertion-1"); err != nil {
		t.Fatalf("ExpireAssertion: %v", err)
	}
	if got := cache.IssuerUsage("issuer-1"); got != 0 {
		t.Fatalf("IssuerUsage(issuer-1) = %d, want the expired assertion released", got)
	}
	third := mustRegisterAssertion(t, cache, "assertion-3", "issuer-3", "subject-3")
	if third.Status != impl.AssertionPending || third.Sequence != 3 {
		t.Fatalf("third assertion = %+v, want a pending assertion at sequence 3", third)
	}
	if got := cache.AssertionCount(); got != 3 {
		t.Fatalf("AssertionCount() = %d, want the terminal record retained", got)
	}
	stats := cache.Stats()
	if stats.Pending != 2 || stats.Expired != 1 || stats.Assertions != 3 || stats.Issued != 3 {
		t.Fatalf("Stats() = %+v, want two pending and one expired assertion", stats)
	}
}

func TestConfigureReplayCacheBoundsRejected(t *testing.T) {
	cache := newSAMLReplayCache(t)
	base := cache.Config()
	invalid := []impl.SAMLCacheConfig{
		{MaxAssertions: 0, MaxPerIssuer: 8, AssertionLifetime: 2, ReplayRetention: 1, SweepBudget: 16},
		{MaxAssertions: 64, MaxPerIssuer: 0, AssertionLifetime: 2, ReplayRetention: 1, SweepBudget: 16},
		{MaxAssertions: 64, MaxPerIssuer: 8, AssertionLifetime: 0, ReplayRetention: 1, SweepBudget: 16},
		{MaxAssertions: 64, MaxPerIssuer: 8, AssertionLifetime: 2, ReplayRetention: 0, SweepBudget: 16},
		{MaxAssertions: 64, MaxPerIssuer: 8, AssertionLifetime: 2, ReplayRetention: 1, SweepBudget: 0},
	}
	for i, cfg := range invalid {
		if err := cache.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := cache.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
	if got := cache.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration() = %d, want 2", got)
	}
	assertion := mustRegisterAssertion(t, cache, "assertion-1", "issuer-1", "subject-1")
	if assertion.Generation != 2 || assertion.ExpiresAt != 4 {
		t.Fatalf("assertion after rotation = %+v, want generation 2 and expiry 4", assertion)
	}
}

func TestRegisterAssertionValidatesIdentity(t *testing.T) {
	cache := newSAMLReplayCache(t)
	invalid := []impl.AssertionSpec{
		{AssertionID: "", IssuerID: "issuer-1", SubjectID: "subject-1", AudienceID: "sp"},
		{AssertionID: "assertion-1", IssuerID: "", SubjectID: "subject-1", AudienceID: "sp"},
		{AssertionID: "assertion-1", IssuerID: "issuer-1", SubjectID: "", AudienceID: "sp"},
		{AssertionID: "assertion-1", IssuerID: "issuer-1", SubjectID: "subject-1", AudienceID: ""},
	}
	for i, spec := range invalid {
		if _, err := cache.RegisterAssertion(spec); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("RegisterAssertion(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	mustRegisterAssertion(t, cache, "assertion-1", "issuer-1", "subject-1")
	if _, err := cache.RegisterAssertion(impl.AssertionSpec{AssertionID: "assertion-1", IssuerID: "issuer-2", SubjectID: "subject-2", AudienceID: "sp"}); !errors.Is(err, impl.ErrAssertionExists) {
		t.Fatalf("duplicate RegisterAssertion = %v, want ErrAssertionExists", err)
	}
	stats := cache.Stats()
	if stats.Issued != 1 || stats.Pending != 1 || stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want one assertion and five rejections", stats)
	}
}

func TestExchangeAssertionWritesConsumptionAndReplay(t *testing.T) {
	cache := newSAMLReplayCache(t)
	mustRegisterAssertion(t, cache, "assertion-1", "issuer-1", "subject-1")
	consumption := mustExchangeAssertion(t, cache, "assertion-1", "service-1")
	if consumption.ConsumptionID != "consumption-1" || consumption.AssertionID != "assertion-1" {
		t.Fatalf("consumption = %+v, want consumption-1 for assertion-1", consumption)
	}
	if consumption.IssuerID != "issuer-1" || consumption.SubjectID != "subject-1" || consumption.ConsumerID != "service-1" {
		t.Fatalf("consumption = %+v, want the exchanged identity", consumption)
	}
	if consumption.Sequence != 1 || consumption.Generation != 1 {
		t.Fatalf("consumption = %+v, want sequence 1 at generation 1", consumption)
	}
	assertion, ok := cache.Assertion("assertion-1")
	if !ok || assertion.Status != impl.AssertionConsumed {
		t.Fatalf("Assertion(assertion-1) = %+v/%v, want the consumed assertion", assertion, ok)
	}
	if stored, ok := cache.Consumption("consumption-1"); !ok || stored.ConsumerID != "service-1" {
		t.Fatalf("Consumption(consumption-1) = %+v/%v, want the stored consumption", stored, ok)
	}
	if consumptions := cache.Consumptions(); len(consumptions) != 1 || consumptions[0].ConsumptionID != "consumption-1" {
		t.Fatalf("Consumptions() = %+v, want consumption-1", consumptions)
	}
	replay, ok := cache.Replay("assertion-1")
	if !ok || replay.ConsumptionID != "consumption-1" || replay.ExpiresAt != 2 || replay.Generation != 1 {
		t.Fatalf("Replay(assertion-1) = %+v/%v, want a replay entry expiring at generation 2", replay, ok)
	}
	if !cache.IsReplayed("assertion-1") {
		t.Fatal("IsReplayed did not report the consumed assertion")
	}
	if got := cache.ReplayCount(); got != 1 {
		t.Fatalf("ReplayCount() = %d, want 1", got)
	}
	if got := cache.IssuerUsage("issuer-1"); got != 0 {
		t.Fatalf("IssuerUsage(issuer-1) = %d, want the consumed assertion released", got)
	}
	stats := cache.Stats()
	if stats.Assertions != 1 || stats.Pending != 0 || stats.Consumed != 1 || stats.Replays != 1 {
		t.Fatalf("Stats() = %+v, want one consumed assertion and one replay entry", stats)
	}
	if stats.Issued != 1 || stats.Exchanged != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one issue and one exchange", stats)
	}
}

func TestExchangeAssertionRejectsSecondRedemption(t *testing.T) {
	cache := newSAMLReplayCache(t)
	mustRegisterAssertion(t, cache, "assertion-1", "issuer-1", "subject-1")
	mustExchangeAssertion(t, cache, "assertion-1", "service-1")
	if _, err := cache.Exchange("assertion-1", "service-2"); !errors.Is(err, impl.ErrAssertionConsumed) {
		t.Fatalf("second Exchange = %v, want ErrAssertionConsumed", err)
	}
	if got := len(cache.Consumptions()); got != 1 {
		t.Fatalf("Consumptions() length = %d, want 1", got)
	}
	if got := cache.ReplayCount(); got != 1 {
		t.Fatalf("ReplayCount() after rejected exchange = %d, want 1", got)
	}
	if got := len(cache.Consumptions()); got != 1 {
		t.Fatalf("Consumptions() after rejected exchange = %d, want 1", got)
	}
	stats := cache.Stats()
	if stats.Exchanged != 1 || stats.Rejected != 1 || stats.Consumed != 1 {
		t.Fatalf("Stats() = %+v, want one exchange and one rejection", stats)
	}
}

func TestExpireAssertionBlocksExchange(t *testing.T) {
	cache := newSAMLReplayCache(t)
	mustRegisterAssertion(t, cache, "assertion-1", "issuer-1", "subject-1")
	if err := cache.ExpireAssertion("assertion-1"); err != nil {
		t.Fatalf("ExpireAssertion: %v", err)
	}
	assertion, ok := cache.Assertion("assertion-1")
	if !ok || assertion.Status != impl.AssertionExpired {
		t.Fatalf("Assertion(assertion-1) = %+v/%v, want the expired assertion", assertion, ok)
	}
	if _, err := cache.Exchange("assertion-1", "service-1"); !errors.Is(err, impl.ErrAssertionExpired) {
		t.Fatalf("Exchange of an expired assertion = %v, want ErrAssertionExpired", err)
	}
	if err := cache.ExpireAssertion("assertion-1"); !errors.Is(err, impl.ErrAssertionExpired) {
		t.Fatalf("repeated ExpireAssertion = %v, want ErrAssertionExpired", err)
	}
	if err := cache.ExpireAssertion("assertion-9"); !errors.Is(err, impl.ErrAssertionMissing) {
		t.Fatalf("ExpireAssertion of an unknown assertion = %v, want ErrAssertionMissing", err)
	}
	if cache.IsReplayed("assertion-1") {
		t.Fatal("IsReplayed reported an assertion that was never exchanged")
	}
	stats := cache.Stats()
	if stats.Expirations != 1 || stats.Rejected != 2 || stats.Pending != 0 || stats.Expired != 1 {
		t.Fatalf("Stats() = %+v, want one expiration and two rejections", stats)
	}
}

func TestRevokeAssertionBlocksExchange(t *testing.T) {
	cache := newSAMLReplayCache(t)
	mustRegisterAssertion(t, cache, "assertion-1", "issuer-1", "subject-1")
	if err := cache.RevokeAssertion("assertion-1"); err != nil {
		t.Fatalf("RevokeAssertion: %v", err)
	}
	assertion, ok := cache.Assertion("assertion-1")
	if !ok || assertion.Status != impl.AssertionRevoked {
		t.Fatalf("Assertion(assertion-1) = %+v/%v, want the revoked assertion", assertion, ok)
	}
	if _, err := cache.Exchange("assertion-1", "service-1"); !errors.Is(err, impl.ErrAssertionRevoked) {
		t.Fatalf("Exchange of a revoked assertion = %v, want ErrAssertionRevoked", err)
	}
	if err := cache.RevokeAssertion("assertion-1"); !errors.Is(err, impl.ErrAssertionRevoked) {
		t.Fatalf("repeated RevokeAssertion = %v, want ErrAssertionRevoked", err)
	}
	if err := cache.RevokeAssertion("assertion-9"); !errors.Is(err, impl.ErrAssertionMissing) {
		t.Fatalf("RevokeAssertion of an unknown assertion = %v, want ErrAssertionMissing", err)
	}
	if got := cache.ReplayCount(); got != 0 {
		t.Fatalf("ReplayCount() = %d, want a revocation to write no replay entry", got)
	}
	stats := cache.Stats()
	if stats.Revocations != 1 || stats.Rejected != 2 || stats.Pending != 0 || stats.Revoked != 1 {
		t.Fatalf("Stats() = %+v, want one revocation and two rejections", stats)
	}
}

func TestIssuerQuotaLimitsRegistrations(t *testing.T) {
	cfg := testSAMLCacheConfig()
	cfg.MaxPerIssuer = 2
	cache := impl.NewSAMLAssertionReplayCache(cfg)
	mustRegisterAssertion(t, cache, "assertion-1", "issuer-1", "subject-1")
	mustRegisterAssertion(t, cache, "assertion-2", "issuer-1", "subject-2")
	if _, err := cache.RegisterAssertion(impl.AssertionSpec{AssertionID: "assertion-3", IssuerID: "issuer-1", SubjectID: "subject-3", AudienceID: "sp"}); !errors.Is(err, impl.ErrIssuerLimit) {
		t.Fatalf("third assertion for the same issuer = %v, want ErrIssuerLimit", err)
	}
	mustRegisterAssertion(t, cache, "assertion-4", "issuer-2", "subject-4")
	if err := cache.ExpireAssertion("assertion-1"); err != nil {
		t.Fatalf("ExpireAssertion: %v", err)
	}
	mustRegisterAssertion(t, cache, "assertion-3", "issuer-1", "subject-3")
	if got := cache.IssuerUsage("issuer-1"); got != 2 {
		t.Fatalf("IssuerUsage(issuer-1) = %d, want 2", got)
	}
	if err := cache.SetIssuerLimit("issuer-1", 3); err != nil {
		t.Fatalf("SetIssuerLimit: %v", err)
	}
	mustRegisterAssertion(t, cache, "assertion-5", "issuer-1", "subject-5")
	if got := cache.IssuerUsage("issuer-1"); got != 3 {
		t.Fatalf("IssuerUsage(issuer-1) = %d, want 3", got)
	}
	if err := cache.SetIssuerLimit("issuer-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SetIssuerLimit(0) = %v, want ErrInvalidArgument", err)
	}
	stats := cache.Stats()
	if stats.Issued != 5 || stats.Pending != 4 || stats.Expired != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want five issues and two rejections", stats)
	}
}

func TestVerifyAssertionLeavesItPending(t *testing.T) {
	cache := newSAMLReplayCache(t)
	mustRegisterAssertion(t, cache, "assertion-1", "issuer-1", "subject-1")
	for attempt := 0; attempt < 2; attempt++ {
		verdict, err := cache.Verify("assertion-1")
		if err != nil {
			t.Fatalf("Verify attempt %d: %v", attempt, err)
		}
		if !verdict.Usable || verdict.Reason != impl.ReasonUsable || verdict.Generation != 1 {
			t.Fatalf("Verify attempt %d = %+v, want the pending assertion usable", attempt, verdict)
		}
	}
	assertion, ok := cache.Assertion("assertion-1")
	if !ok || assertion.Status != impl.AssertionPending {
		t.Fatalf("Assertion(assertion-1) = %+v/%v, want verification to leave it pending", assertion, ok)
	}
	if got := cache.IssuerUsage("issuer-1"); got != 1 {
		t.Fatalf("IssuerUsage(issuer-1) = %d, want 1", got)
	}
	mustExchangeAssertion(t, cache, "assertion-1", "service-1")
	consumed, err := cache.Verify("assertion-1")
	if err != nil {
		t.Fatalf("Verify after exchange: %v", err)
	}
	if consumed.Usable || consumed.Reason != impl.ReasonConsumed {
		t.Fatalf("Verify after exchange = %+v, want the consumed verdict", consumed)
	}
	mustRegisterAssertion(t, cache, "assertion-2", "issuer-2", "subject-2")
	if got := cache.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration() = %d, want 2", got)
	}
	if got := cache.RotateGeneration(); got != 3 {
		t.Fatalf("RotateGeneration() = %d, want 3", got)
	}
	expired, err := cache.Verify("assertion-2")
	if err != nil {
		t.Fatalf("Verify at the expiry generation: %v", err)
	}
	if expired.Usable || expired.Reason != impl.ReasonExpired {
		t.Fatalf("Verify at the expiry generation = %+v, want the expired verdict", expired)
	}
	if _, err := cache.Verify("assertion-9"); !errors.Is(err, impl.ErrAssertionMissing) {
		t.Fatalf("Verify of an unknown assertion = %v, want ErrAssertionMissing", err)
	}
}

func TestSweepReclaimsExpiredAssertionsWithinBudget(t *testing.T) {
	cfg := testSAMLCacheConfig()
	cfg.MaxAssertions = 100
	cfg.AssertionLifetime = 1
	cfg.ReplayRetention = 1
	cfg.SweepBudget = 16
	cache := impl.NewSAMLAssertionReplayCache(cfg)
	for i := 0; i < 40; i++ {
		mustRegisterAssertion(t, cache, fmt.Sprintf("assertion-%02d", i), fmt.Sprintf("issuer-%02d", i), fmt.Sprintf("subject-%02d", i))
	}
	if got := cache.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration() = %d, want 2", got)
	}
	if got := cache.RotateGeneration(); got != 3 {
		t.Fatalf("RotateGeneration() = %d, want 3", got)
	}
	reclaimed := 0
	rounds := 0
	for reclaimed < 40 && rounds < 8 {
		report, err := cache.Sweep()
		if err != nil {
			t.Fatalf("Sweep round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.SweepBudget {
			t.Fatalf("Sweep round %d examined %d records, want at most %d", rounds, report.Examined, cfg.SweepBudget)
		}
		if report.BudgetLeft != cfg.SweepBudget-report.Examined {
			t.Fatalf("Sweep round %d left %d of the budget, want %d", rounds, report.BudgetLeft, cfg.SweepBudget-report.Examined)
		}
		if report.Retained != cache.AssertionCount() {
			t.Fatalf("Sweep round %d retained %d records, want %d", rounds, report.Retained, cache.AssertionCount())
		}
		reclaimed += report.ReclaimedAssertions
		rounds++
	}
	if reclaimed != 40 {
		t.Fatalf("sweep reclaimed %d assertions, want 40", reclaimed)
	}
	if rounds < 3 {
		t.Fatalf("40 assertions were reclaimed in %d passes, want at least 3 bounded passes", rounds)
	}
	if got := cache.AssertionCount(); got != 0 {
		t.Fatalf("AssertionCount() = %d, want every expired assertion reclaimed", got)
	}
	stats := cache.Stats()
	if stats.Assertions != 0 || stats.Pending != 0 || stats.Swept != int64(rounds) {
		t.Fatalf("Stats() = %+v, want %d sweeps over an empty cache", stats, rounds)
	}
	if stats.ReclaimedAssertions != 40 {
		t.Fatalf("Stats().ReclaimedAssertions = %d, want 40", stats.ReclaimedAssertions)
	}
}

func TestLastSweepReportsLatestPass(t *testing.T) {
	cache := newSAMLReplayCache(t)
	mustRegisterAssertion(t, cache, "assertion-1", "issuer-1", "subject-1")
	mustRegisterAssertion(t, cache, "assertion-2", "issuer-2", "subject-2")
	mustExchangeAssertion(t, cache, "assertion-1", "service-1")
	if got := cache.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration() = %d, want 2", got)
	}
	report, err := cache.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if report.ReclaimedReplays != 1 || report.ReclaimedAssertions != 0 || report.Generation != 2 {
		t.Fatalf("Sweep = %+v, want the expired replay entry reclaimed", report)
	}
	if got := cache.LastSweep(); got != report {
		t.Fatalf("LastSweep() = %+v, want %+v", got, report)
	}
	if got := cache.ReplayCount(); got != 0 {
		t.Fatalf("ReplayCount() = %d, want the expired replay entry reclaimed", got)
	}
	if got := cache.AssertionCount(); got != 2 {
		t.Fatalf("AssertionCount() = %d, want the assertion records retained", got)
	}
	if stats := cache.Stats(); stats.Swept != 1 || stats.ReclaimedReplays != 1 {
		t.Fatalf("Stats() = %+v, want one sweep and one reclaimed replay entry", stats)
	}
}

func TestSnapshotRestoresReplayCache(t *testing.T) {
	cache := newSAMLReplayCache(t)
	mustRegisterAssertion(t, cache, "assertion-1", "issuer-1", "subject-1")
	mustRegisterAssertion(t, cache, "assertion-2", "issuer-2", "subject-2")
	mustExchangeAssertion(t, cache, "assertion-1", "service-1")
	data, err := cache.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewSAMLAssertionReplayCache(impl.SAMLCacheConfig{
		MaxAssertions:     2,
		MaxPerIssuer:      1,
		AssertionLifetime: 9,
		ReplayRetention:   9,
		SweepBudget:       1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != testSAMLCacheConfig() {
		t.Fatalf("Config() after restore = %+v, want the checkpointed bounds", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.AssertionCount(); got != 2 {
		t.Fatalf("AssertionCount() after restore = %d, want 2", got)
	}
	if assertion, ok := fresh.Assertion("assertion-1"); !ok || assertion.Status != impl.AssertionConsumed {
		t.Fatalf("Assertion(assertion-1) after restore = %+v/%v, want the consumed record", assertion, ok)
	}
	if stored, ok := fresh.Consumption("consumption-1"); !ok || stored.ConsumerID != "service-1" {
		t.Fatalf("Consumption(consumption-1) after restore = %+v/%v, want the original consumption", stored, ok)
	}
	replay, ok := fresh.Replay("assertion-1")
	if !ok || replay.ConsumptionID != "consumption-1" || replay.ExpiresAt != 2 {
		t.Fatalf("Replay(assertion-1) after restore = %+v/%v, want the original replay entry", replay, ok)
	}
	consumption := mustExchangeAssertion(t, fresh, "assertion-2", "service-2")
	if consumption.ConsumptionID != "consumption-2" || consumption.Sequence != 2 {
		t.Fatalf("exchange after restore = %+v, want consumption-2 at sequence 2", consumption)
	}
	if got := fresh.ReplayCount(); got != 2 {
		t.Fatalf("ReplayCount() after restore and exchange = %d, want 2", got)
	}
	stats := fresh.Stats()
	if stats.Exchanged != 2 || stats.Consumed != 2 || stats.Pending != 0 {
		t.Fatalf("Stats() after restore = %+v, want the counters to continue", stats)
	}
}

func TestRestoreRejectsUnreadableSAMLPayload(t *testing.T) {
	cache := newSAMLReplayCache(t)
	mustRegisterAssertion(t, cache, "assertion-1", "issuer-1", "subject-1")
	mustExchangeAssertion(t, cache, "assertion-1", "service-1")
	good, err := cache.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := cache.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if assertion, ok := cache.Assertion("assertion-1"); !ok || assertion.Status != impl.AssertionConsumed {
			t.Fatalf("Assertion(assertion-1) after rejected payload %d = %+v/%v, want the consumed record", i, assertion, ok)
		}
		if got := len(cache.Consumptions()); got != 1 {
			t.Fatalf("Consumptions() after rejected payload %d = %d, want 1", i, got)
		}
		if got := cache.ReplayCount(); got != 1 {
			t.Fatalf("ReplayCount() after rejected payload %d = %d, want 1", i, got)
		}
	}
	mustRegisterAssertion(t, cache, "assertion-2", "issuer-2", "subject-2")
	consumption := mustExchangeAssertion(t, cache, "assertion-2", "service-2")
	if consumption.ConsumptionID != "consumption-2" {
		t.Fatalf("exchange after rejected payloads = %+v, want consumption-2", consumption)
	}
	if stats := cache.Stats(); stats.Exchanged != 2 || stats.Replays != 2 || stats.Consumed != 2 {
		t.Fatalf("Stats() = %+v, want the cache still usable", stats)
	}
}

func TestParallelExchangesForSeparateAssertions(t *testing.T) {
	cache := newSAMLReplayCache(t)
	const assertions = 6
	for i := 0; i < assertions; i++ {
		mustRegisterAssertion(t, cache, fmt.Sprintf("assertion-%d", i), fmt.Sprintf("issuer-%d", i), fmt.Sprintf("subject-%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, assertions)
	for i := 0; i < assertions; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			if _, err := cache.Exchange(fmt.Sprintf("assertion-%d", worker), fmt.Sprintf("service-%d", worker)); err != nil {
				failures <- err
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("Exchange: %v", err)
	}
	if got := len(cache.Consumptions()); got != assertions {
		t.Fatalf("Consumptions() length = %d, want %d", got, assertions)
	}
	if got := cache.ReplayCount(); got != assertions {
		t.Fatalf("ReplayCount() = %d, want %d", got, assertions)
	}
	for i := 0; i < assertions; i++ {
		if !cache.IsReplayed(fmt.Sprintf("assertion-%d", i)) {
			t.Fatalf("assertion-%d was not retained in the replay cache", i)
		}
	}
	stats := cache.Stats()
	if stats.Exchanged != assertions || stats.Consumed != assertions || stats.Replays != assertions {
		t.Fatalf("Stats() = %+v, want %d exchanged assertions", stats, assertions)
	}
	if stats.Rejected != 0 {
		t.Fatalf("Stats().Rejected = %d, want 0", stats.Rejected)
	}
}
