package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-consent-purpose-restore"
)

func testConsentConfig() impl.ConsentConfig {
	return impl.ConsentConfig{
		MaxPurposes:     8,
		MaxSubjects:     8,
		RetentionRounds: 4,
		CompactBudget:   4,
	}
}

func newTestConsentLedger(t *testing.T, cfg impl.ConsentConfig) *impl.ConsentLedger {
	t.Helper()
	return impl.NewConsentLedger(cfg)
}

func publishConsentPurposes(t *testing.T, ledger *impl.ConsentLedger, purposes ...string) impl.PurposeReport {
	t.Helper()
	report, err := ledger.PublishPurposes(purposes...)
	if err != nil {
		t.Fatalf("PublishPurposes(%v): %v", purposes, err)
	}
	return report
}

func grantConsent(t *testing.T, ledger *impl.ConsentLedger, subjectID, purposeID string) impl.Consent {
	t.Helper()
	consent, err := ledger.Grant(subjectID, purposeID)
	if err != nil {
		t.Fatalf("Grant(%s, %s): %v", subjectID, purposeID, err)
	}
	return consent
}

func advanceConsentRound(t *testing.T, ledger *impl.ConsentLedger) impl.RoundReport {
	t.Helper()
	report, err := ledger.AdvanceRound()
	if err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	return report
}

func TestNewConsentLedgerStartsEmpty(t *testing.T) {
	cfg := testConsentConfig()
	ledger := newTestConsentLedger(t, cfg)
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if got := ledger.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh ledger", got)
	}
	if got := ledger.Round(); got != 0 {
		t.Fatalf("Round() = %d, want 0 for a fresh ledger", got)
	}
	if got := ledger.ConsentCount(); got != 0 {
		t.Fatalf("ConsentCount() = %d, want no consents", got)
	}
	if got := ledger.SubjectCount(); got != 0 {
		t.Fatalf("SubjectCount() = %d, want no subjects", got)
	}
	if got := ledger.PurposeCount(); got != 0 {
		t.Fatalf("PurposeCount() = %d, want no published purposes", got)
	}
	if got := ledger.Purposes(); len(got) != 0 {
		t.Fatalf("Purposes() = %+v, want no published purposes", got)
	}
	if ledger.PurposePublished("purpose-analytics") {
		t.Fatal("PurposePublished reported a purpose that was never published")
	}
	if _, ok := ledger.Consent("sub-1", "purpose-analytics"); ok {
		t.Fatal("Consent reported a consent that was never granted")
	}
	if got := ledger.SubjectConsents("sub-1"); len(got) != 0 {
		t.Fatalf("SubjectConsents(sub-1) = %+v, want no consents", got)
	}
	if got := ledger.EffectivePurposes("sub-1"); len(got) != 0 {
		t.Fatalf("EffectivePurposes(sub-1) = %+v, want no effective purposes", got)
	}
	if got := ledger.SubjectsByPurpose("purpose-analytics"); len(got) != 0 {
		t.Fatalf("SubjectsByPurpose(purpose-analytics) = %+v, want no subjects", got)
	}
	if ledger.Effective("sub-1", "purpose-analytics") {
		t.Fatal("Effective reported an unknown consent as effective")
	}
	if stats := ledger.Stats(); stats.Subjects != 0 || stats.Active != 0 || stats.Grants != 0 || stats.Indexed != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty ledger at generation 1", stats)
	}
	audit, err := ledger.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Consents != 0 || audit.Active != 0 || audit.Indexed != 0 || audit.Orphaned != 0 || audit.Purposes != 0 {
		t.Fatalf("Audit() = %+v, want an empty ledger", audit)
	}
	report := publishConsentPurposes(t, ledger, "purpose-analytics")
	if report.Added != 1 || report.Retired != 0 || report.Epoch != 2 || report.Revision != 1 || report.Generation != 2 {
		t.Fatalf("PublishPurposes = %+v, want one added purpose at epoch 2", report)
	}
	if got := ledger.PurposeCount(); got != 1 {
		t.Fatalf("PurposeCount() = %d, want 1", got)
	}
	if got := ledger.Purposes(); len(got) != 1 || got[0] != "purpose-analytics" {
		t.Fatalf("Purposes() = %+v, want purpose-analytics", got)
	}
	if !ledger.PurposePublished("purpose-analytics") {
		t.Fatal("PurposePublished missed the published purpose")
	}
	if got := ledger.PurposeEpoch("purpose-analytics"); got != 2 {
		t.Fatalf("PurposeEpoch(purpose-analytics) = %d, want 2", got)
	}
	consent := grantConsent(t, ledger, "sub-1", "purpose-analytics")
	if consent.State != impl.ConsentActive || consent.Round != 0 || consent.ExpiresRound != 4 || consent.Revision != 2 {
		t.Fatalf("Grant = %+v, want an active consent valid until round 4 at revision 2", consent)
	}
	if got := ledger.ConsentCount(); got != 1 {
		t.Fatalf("ConsentCount() = %d, want 1", got)
	}
	if !ledger.Effective("sub-1", "purpose-analytics") {
		t.Fatal("Effective reported the fresh consent as ineffective")
	}
	if stats := ledger.Stats(); stats.Subjects != 1 || stats.Purposes != 1 || stats.Active != 1 || stats.Indexed != 1 || stats.Grants != 1 {
		t.Fatalf("Stats() = %+v, want one active consent", stats)
	}
}

func TestConfigureAcceptsWiderBounds(t *testing.T) {
	ledger := newTestConsentLedger(t, testConsentConfig())
	wider := impl.ConsentConfig{MaxPurposes: 12, MaxSubjects: 128, RetentionRounds: 8, CompactBudget: 6}
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	publishConsentPurposes(t, ledger, "purpose-analytics")
	grantConsent(t, ledger, "sub-1", "purpose-analytics")
	tighter := wider
	tighter.MaxSubjects = 1
	if err := ledger.Configure(tighter); err != nil {
		t.Fatalf("Configure at the current subject count: %v", err)
	}
	if got := ledger.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after the second accepted configuration", got)
	}
	if _, err := ledger.Grant("sub-2", "purpose-analytics"); !errors.Is(err, impl.ErrSubjectLimit) {
		t.Fatalf("Grant beyond the tightened subject capacity = %v, want ErrSubjectLimit", err)
	}
	if got := ledger.Config(); got != tighter {
		t.Fatalf("Config() after the rejected grant = %+v, want %+v", got, tighter)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testConsentConfig()
	ledger := newTestConsentLedger(t, cfg)
	cases := []struct {
		name string
		cfg  impl.ConsentConfig
	}{
		{"zero purposes", impl.ConsentConfig{MaxPurposes: 0, MaxSubjects: 4, RetentionRounds: 2, CompactBudget: 2}},
		{"negative purposes", impl.ConsentConfig{MaxPurposes: -1, MaxSubjects: 4, RetentionRounds: 2, CompactBudget: 2}},
		{"zero subjects", impl.ConsentConfig{MaxPurposes: 4, MaxSubjects: 0, RetentionRounds: 2, CompactBudget: 2}},
		{"zero retention", impl.ConsentConfig{MaxPurposes: 4, MaxSubjects: 4, RetentionRounds: 0, CompactBudget: 2}},
		{"negative budget", impl.ConsentConfig{MaxPurposes: 4, MaxSubjects: 4, RetentionRounds: 2, CompactBudget: -2}},
	}
	for _, testCase := range cases {
		if err := ledger.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestGrantRenewAndWithdrawLifecycle(t *testing.T) {
	ledger := newTestConsentLedger(t, testConsentConfig())
	publishConsentPurposes(t, ledger, "purpose-analytics")
	granted := grantConsent(t, ledger, "sub-1", "purpose-analytics")
	if granted.State != impl.ConsentActive || granted.Round != 0 || granted.ExpiresRound != 4 || granted.Revision != 2 {
		t.Fatalf("Grant = %+v, want an active consent valid until round 4 at revision 2", granted)
	}
	renewed, err := ledger.Renew("sub-1", "purpose-analytics")
	if err != nil {
		t.Fatalf("Renew: %v", err)
	}
	if renewed.ExpiresRound != 8 || renewed.Revision != 3 {
		t.Fatalf("Renew = %+v, want a consent valid until round 8 at revision 3", renewed)
	}
	withdrawn, err := ledger.Withdraw("sub-1", "purpose-analytics")
	if err != nil {
		t.Fatalf("Withdraw: %v", err)
	}
	if withdrawn.State != impl.ConsentWithdrawn || withdrawn.Revision != 4 {
		t.Fatalf("Withdraw = %+v, want a withdrawn consent at revision 4", withdrawn)
	}
	if ledger.Effective("sub-1", "purpose-analytics") {
		t.Fatal("Effective reported a withdrawn consent as effective")
	}
	stored, ok := ledger.Consent("sub-1", "purpose-analytics")
	if !ok || stored.State != impl.ConsentWithdrawn {
		t.Fatalf("Consent after withdrawal = %+v/%v, want the withdrawn entry", stored, ok)
	}
	revived := grantConsent(t, ledger, "sub-1", "purpose-analytics")
	if revived.State != impl.ConsentActive || revived.Round != 0 || revived.ExpiresRound != 4 || revived.Revision != 5 {
		t.Fatalf("Grant after withdrawal = %+v, want the consent revived at revision 5", revived)
	}
	if got := ledger.ConsentCount(); got != 1 {
		t.Fatalf("ConsentCount() = %d, want one revived consent", got)
	}
	stats := ledger.Stats()
	if stats.Grants != 2 || stats.Withdrawals != 1 || stats.Renewals != 1 || stats.Active != 1 || stats.Withdrawn != 0 {
		t.Fatalf("Stats() = %+v, want two grants, one withdrawal and one renewal", stats)
	}
}

func TestEffectiveFollowsRetentionRounds(t *testing.T) {
	ledger := newTestConsentLedger(t, testConsentConfig())
	publishConsentPurposes(t, ledger, "purpose-analytics")
	grantConsent(t, ledger, "sub-1", "purpose-analytics")
	if !ledger.Effective("sub-1", "purpose-analytics") {
		t.Fatal("Effective missed a fresh consent")
	}
	if got := ledger.EffectivePurposes("sub-1"); len(got) != 1 || got[0] != "purpose-analytics" {
		t.Fatalf("EffectivePurposes(sub-1) = %+v, want purpose-analytics", got)
	}
	for i := 0; i < 4; i++ {
		advanceConsentRound(t, ledger)
	}
	if got := ledger.Round(); got != 4 {
		t.Fatalf("Round() = %d, want 4", got)
	}
	if !ledger.Effective("sub-1", "purpose-analytics") {
		t.Fatal("Effective dropped a consent that is still inside its retention window")
	}
	advanceConsentRound(t, ledger)
	if got := ledger.Round(); got != 5 {
		t.Fatalf("Round() = %d, want 5", got)
	}
	if ledger.Effective("sub-1", "purpose-analytics") {
		t.Fatal("Effective kept a consent past its retention window")
	}
	if got := ledger.EffectivePurposes("sub-1"); len(got) != 0 {
		t.Fatalf("EffectivePurposes(sub-1) = %+v, want no effective purposes", got)
	}
	report, err := ledger.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.Examined != 1 || report.Dropped != 1 || report.Kept != 0 || report.Generation != 3 {
		t.Fatalf("Compact = %+v, want the expired consent dropped at generation 3", report)
	}
	if _, ok := ledger.Consent("sub-1", "purpose-analytics"); ok {
		t.Fatal("Consent reported an expired entry after compaction")
	}
}

func TestPublishPurposesReplacesTheSet(t *testing.T) {
	ledger := newTestConsentLedger(t, testConsentConfig())
	first := publishConsentPurposes(t, ledger, "purpose-analytics", "purpose-marketing")
	if first.Added != 2 || first.Retired != 0 || first.Epoch != 2 || first.Revision != 1 || first.Generation != 2 {
		t.Fatalf("first PublishPurposes = %+v, want two purposes at epoch 2", first)
	}
	grantConsent(t, ledger, "sub-1", "purpose-analytics")
	grantConsent(t, ledger, "sub-2", "purpose-marketing")
	second := publishConsentPurposes(t, ledger, "purpose-marketing", "purpose-security")
	if second.Added != 1 || second.Retired != 1 || second.Epoch != 3 || second.Revision != 4 || second.Generation != 3 {
		t.Fatalf("second PublishPurposes = %+v, want one added and one retired purpose at epoch 3", second)
	}
	if ledger.PurposePublished("purpose-analytics") {
		t.Fatal("PurposePublished kept a purpose that left the set")
	}
	if !ledger.PurposePublished("purpose-security") {
		t.Fatal("PurposePublished missed a purpose that entered the set")
	}
	if got := ledger.Purposes(); len(got) != 2 || got[0] != "purpose-marketing" || got[1] != "purpose-security" {
		t.Fatalf("Purposes() = %+v, want purpose-marketing and purpose-security", got)
	}
	if got := ledger.PurposeEpoch("purpose-analytics"); got != 3 {
		t.Fatalf("PurposeEpoch(retired) = %d, want 3", got)
	}
	if got := ledger.PurposeEpoch("purpose-security"); got != 3 {
		t.Fatalf("PurposeEpoch(security) = %d, want 3", got)
	}
	if got := ledger.PurposeCount(); got != 2 {
		t.Fatalf("PurposeCount() = %d, want 2", got)
	}
	retired, err := ledger.RetirePurpose("purpose-security")
	if err != nil {
		t.Fatalf("RetirePurpose: %v", err)
	}
	if retired.Retired != 1 || retired.Epoch != 4 || retired.Revision != 5 || retired.Generation != 4 {
		t.Fatalf("RetirePurpose = %+v, want one retired purpose at epoch 4", retired)
	}
	if ledger.PurposePublished("purpose-security") {
		t.Fatal("PurposePublished kept a retired purpose")
	}
}

func TestConsentIndexesFollowTheirSubject(t *testing.T) {
	ledger := newTestConsentLedger(t, testConsentConfig())
	publishConsentPurposes(t, ledger, "purpose-analytics", "purpose-marketing")
	grantConsent(t, ledger, "sub-b", "purpose-analytics")
	grantConsent(t, ledger, "sub-a", "purpose-analytics")
	grantConsent(t, ledger, "sub-a", "purpose-marketing")
	if got := ledger.SubjectsByPurpose("purpose-analytics"); len(got) != 2 || got[0] != "sub-a" || got[1] != "sub-b" {
		t.Fatalf("SubjectsByPurpose(analytics) = %+v, want sub-a and sub-b", got)
	}
	if got := ledger.SubjectsByPurpose("purpose-marketing"); len(got) != 1 || got[0] != "sub-a" {
		t.Fatalf("SubjectsByPurpose(marketing) = %+v, want sub-a", got)
	}
	entries := ledger.SubjectConsents("sub-a")
	if len(entries) != 2 || entries[0].PurposeID != "purpose-analytics" || entries[1].PurposeID != "purpose-marketing" {
		t.Fatalf("SubjectConsents(sub-a) = %+v, want both purposes in order", entries)
	}
	if got := ledger.EffectivePurposes("sub-a"); len(got) != 2 || got[0] != "purpose-analytics" || got[1] != "purpose-marketing" {
		t.Fatalf("EffectivePurposes(sub-a) = %+v, want both purposes", got)
	}
	if got := ledger.SubjectCount(); got != 2 {
		t.Fatalf("SubjectCount() = %d, want 2", got)
	}
	if stats := ledger.Stats(); stats.Subjects != 2 || stats.Active != 3 || stats.Indexed != 3 || stats.Purposes != 2 {
		t.Fatalf("Stats() = %+v, want two subjects and three indexed consents", stats)
	}
	audit, err := ledger.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Consents != 3 || audit.Active != 3 || audit.Withdrawn != 0 || audit.Indexed != 3 || audit.Orphaned != 0 {
		t.Fatalf("Audit() = %+v, want three active consents and no orphans", audit)
	}
	if got := ledger.Revision(); got != 4 {
		t.Fatalf("Revision() = %d, want 4 after one publish and three grants", got)
	}
}

func TestGrantRejectsInvalidAndDuplicate(t *testing.T) {
	ledger := newTestConsentLedger(t, testConsentConfig())
	publishConsentPurposes(t, ledger, "purpose-analytics")
	if _, err := ledger.Grant("", "purpose-analytics"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Grant with an empty subject = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Grant("sub-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Grant with an empty purpose = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Grant("sub-1", "purpose-unknown"); !errors.Is(err, impl.ErrPurposeUnknown) {
		t.Fatalf("Grant for an unpublished purpose = %v, want ErrPurposeUnknown", err)
	}
	grantConsent(t, ledger, "sub-1", "purpose-analytics")
	if _, err := ledger.Grant("sub-1", "purpose-analytics"); !errors.Is(err, impl.ErrConsentExists) {
		t.Fatalf("duplicate Grant = %v, want ErrConsentExists", err)
	}
	if got := ledger.ConsentCount(); got != 1 {
		t.Fatalf("ConsentCount() after the rejected grants = %d, want 1", got)
	}
	if stats := ledger.Stats(); stats.Rejected != 4 || stats.Grants != 1 {
		t.Fatalf("Stats() = %+v, want four rejections and one accepted grant", stats)
	}
}

func TestWithdrawAndRenewRejectWrongState(t *testing.T) {
	ledger := newTestConsentLedger(t, testConsentConfig())
	publishConsentPurposes(t, ledger, "purpose-analytics")
	grantConsent(t, ledger, "sub-1", "purpose-analytics")
	if _, err := ledger.Withdraw("sub-2", "purpose-analytics"); !errors.Is(err, impl.ErrConsentMissing) {
		t.Fatalf("Withdraw for an unknown subject = %v, want ErrConsentMissing", err)
	}
	if _, err := ledger.Renew("sub-2", "purpose-analytics"); !errors.Is(err, impl.ErrConsentMissing) {
		t.Fatalf("Renew for an unknown subject = %v, want ErrConsentMissing", err)
	}
	if _, err := ledger.Withdraw("sub-1", "purpose-analytics"); err != nil {
		t.Fatalf("Withdraw: %v", err)
	}
	if _, err := ledger.Withdraw("sub-1", "purpose-analytics"); !errors.Is(err, impl.ErrConsentState) {
		t.Fatalf("repeated Withdraw = %v, want ErrConsentState", err)
	}
	if _, err := ledger.Renew("sub-1", "purpose-analytics"); !errors.Is(err, impl.ErrConsentState) {
		t.Fatalf("Renew on a withdrawn consent = %v, want ErrConsentState", err)
	}
	if got := ledger.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3 after the publish, the grant and the withdrawal", got)
	}
	if stats := ledger.Stats(); stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want four rejections", stats)
	}
}

func TestGrantAtRejectsStalePurposeEpoch(t *testing.T) {
	ledger := newTestConsentLedger(t, testConsentConfig())
	publishConsentPurposes(t, ledger, "purpose-analytics")
	if _, err := ledger.GrantAt("sub-1", "purpose-analytics", 1); !errors.Is(err, impl.ErrEpochStale) {
		t.Fatalf("GrantAt with the previous epoch = %v, want ErrEpochStale", err)
	}
	if got := ledger.ConsentCount(); got != 0 {
		t.Fatalf("ConsentCount() after the stale grant = %d, want 0", got)
	}
	if _, err := ledger.GrantAt("sub-1", "purpose-analytics", 2); err != nil {
		t.Fatalf("GrantAt with the current epoch: %v", err)
	}
	publishConsentPurposes(t, ledger, "purpose-analytics")
	if _, err := ledger.GrantAt("sub-2", "purpose-analytics", 2); !errors.Is(err, impl.ErrEpochStale) {
		t.Fatalf("GrantAt after the purpose was republished = %v, want ErrEpochStale", err)
	}
	if got := ledger.ConsentCount(); got != 1 {
		t.Fatalf("ConsentCount() = %d, want 1", got)
	}
	if stats := ledger.Stats(); stats.Rejected != 2 || stats.Grants != 1 {
		t.Fatalf("Stats() = %+v, want two rejections and one grant", stats)
	}
}

func TestSubjectAndPurposeCapacity(t *testing.T) {
	cfg := testConsentConfig()
	cfg.MaxSubjects = 2
	cfg.MaxPurposes = 2
	ledger := newTestConsentLedger(t, cfg)
	publishConsentPurposes(t, ledger, "purpose-a", "purpose-b")
	grantConsent(t, ledger, "sub-a", "purpose-a")
	grantConsent(t, ledger, "sub-b", "purpose-b")
	if _, err := ledger.Grant("sub-c", "purpose-a"); !errors.Is(err, impl.ErrSubjectLimit) {
		t.Fatalf("Grant beyond the subject capacity = %v, want ErrSubjectLimit", err)
	}
	if _, err := ledger.PublishPurposes("purpose-a", "purpose-b", "purpose-c"); !errors.Is(err, impl.ErrPurposeLimit) {
		t.Fatalf("PublishPurposes beyond the purpose capacity = %v, want ErrPurposeLimit", err)
	}
	if err := ledger.Configure(impl.ConsentConfig{MaxPurposes: 2, MaxSubjects: 1, RetentionRounds: 4, CompactBudget: 4}); !errors.Is(err, impl.ErrSubjectLimit) {
		t.Fatalf("Configure below the subject count = %v, want ErrSubjectLimit", err)
	}
	if err := ledger.Configure(impl.ConsentConfig{MaxPurposes: 1, MaxSubjects: 2, RetentionRounds: 4, CompactBudget: 4}); !errors.Is(err, impl.ErrPurposeLimit) {
		t.Fatalf("Configure below the published purpose count = %v, want ErrPurposeLimit", err)
	}
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after the single accepted publish", got)
	}
	if stats := ledger.Stats(); stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want four rejections", stats)
	}
}

func TestCompactStaysWithinBudget(t *testing.T) {
	cfg := testConsentConfig()
	cfg.MaxSubjects = 8
	cfg.CompactBudget = 2
	ledger := newTestConsentLedger(t, cfg)
	publishConsentPurposes(t, ledger, "purpose-analytics")
	for i := 0; i < 5; i++ {
		grantConsent(t, ledger, fmt.Sprintf("sub-%d", i+1), "purpose-analytics")
	}
	for i := 0; i < 3; i++ {
		if _, err := ledger.Withdraw(fmt.Sprintf("sub-%d", i+1), "purpose-analytics"); err != nil {
			t.Fatalf("Withdraw(%d): %v", i+1, err)
		}
	}
	first, err := ledger.Compact()
	if err != nil {
		t.Fatalf("first Compact: %v", err)
	}
	if first.Examined != 2 || first.Dropped != 2 || first.Kept != 0 || first.BudgetLeft != 0 || first.Generation != 3 {
		t.Fatalf("first Compact = %+v, want two withdrawn consents dropped at generation 3", first)
	}
	second, err := ledger.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if second.Examined != 2 || second.Dropped != 1 || second.Kept != 1 || second.BudgetLeft != 0 || second.Generation != 4 {
		t.Fatalf("second Compact = %+v, want the last withdrawn consent dropped at generation 4", second)
	}
	third, err := ledger.Compact()
	if err != nil {
		t.Fatalf("third Compact: %v", err)
	}
	if third.Examined != 2 || third.Dropped != 0 || third.Kept != 2 || third.BudgetLeft != 0 || third.Generation != 4 {
		t.Fatalf("third Compact = %+v, want both active consents kept at generation 4", third)
	}
	empty, err := ledger.Compact()
	if err != nil {
		t.Fatalf("empty Compact: %v", err)
	}
	if empty.Examined != 0 || empty.Dropped != 0 || empty.Kept != 0 || empty.BudgetLeft != cfg.CompactBudget || empty.Generation != 4 {
		t.Fatalf("empty Compact = %+v, want no change at generation 4", empty)
	}
	if got := ledger.ConsentCount(); got != 2 {
		t.Fatalf("ConsentCount() after the passes = %d, want 2", got)
	}
	if stats := ledger.Stats(); stats.Compactions != 4 {
		t.Fatalf("Stats() = %+v, want four compaction passes", stats)
	}
}

func TestSnapshotRoundTripKeepsConsents(t *testing.T) {
	cfg := testConsentConfig()
	ledger := newTestConsentLedger(t, cfg)
	publishConsentPurposes(t, ledger, "purpose-analytics", "purpose-marketing")
	grantConsent(t, ledger, "sub-1", "purpose-analytics")
	grantConsent(t, ledger, "sub-2", "purpose-marketing")
	advanceConsentRound(t, ledger)
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewConsentLedger(impl.ConsentConfig{MaxPurposes: 2, MaxSubjects: 2, RetentionRounds: 1, CompactBudget: 1})
	publishConsentPurposes(t, fresh, "purpose-analytics", "purpose-marketing")
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 2 {
		t.Fatalf("Generation() after restore = %d, want 2", got)
	}
	if got := fresh.Revision(); got != 3 {
		t.Fatalf("Revision() after restore = %d, want 3", got)
	}
	if got := fresh.Round(); got != 1 {
		t.Fatalf("Round() after restore = %d, want 1", got)
	}
	if got := fresh.ConsentCount(); got != 2 {
		t.Fatalf("ConsentCount() after restore = %d, want 2", got)
	}
	restored, ok := fresh.Consent("sub-1", "purpose-analytics")
	if !ok || restored.State != impl.ConsentActive || restored.ExpiresRound != 4 || restored.Revision != 2 {
		t.Fatalf("Consent after restore = %+v/%v, want the active grant at revision 2", restored, ok)
	}
	if !fresh.Effective("sub-2", "purpose-marketing") {
		t.Fatal("Effective missed a restored consent")
	}
	withdrawn, err := fresh.Withdraw("sub-2", "purpose-marketing")
	if err != nil {
		t.Fatalf("Withdraw after restore: %v", err)
	}
	if withdrawn.Revision != 4 {
		t.Fatalf("Withdraw after restore = %+v, want revision 4", withdrawn)
	}
	if _, err := fresh.Grant("sub-3", "purpose-analytics"); err != nil {
		t.Fatalf("Grant after restore: %v", err)
	}
	if got := fresh.ConsentCount(); got != 3 {
		t.Fatalf("ConsentCount() after the new grant = %d, want 3", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	ledger := newTestConsentLedger(t, testConsentConfig())
	publishConsentPurposes(t, ledger, "purpose-analytics")
	grantConsent(t, ledger, "sub-1", "purpose-analytics")
	good, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-consent-ledger"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		stored, ok := ledger.Consent("sub-1", "purpose-analytics")
		if !ok || stored.State != impl.ConsentActive {
			t.Fatalf("Consent after rejected payload %d = %+v/%v, want the live consent", i, stored, ok)
		}
		if got := ledger.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", i, got)
		}
		if got := ledger.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
	}
	if _, err := ledger.Grant("sub-2", "purpose-analytics"); err != nil {
		t.Fatalf("Grant after the rejected payloads: %v", err)
	}
	if got := ledger.ConsentCount(); got != 2 {
		t.Fatalf("ConsentCount() after the rejected payloads = %d, want 2", got)
	}
}

func TestParallelSubjectsGrantDistinctPurposes(t *testing.T) {
	cfg := testConsentConfig()
	cfg.MaxSubjects = 16
	ledger := newTestConsentLedger(t, cfg)
	publishConsentPurposes(t, ledger, "purpose-analytics")
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			subjectID := fmt.Sprintf("sub-%d", index)
			if _, err := ledger.Grant(subjectID, "purpose-analytics"); err != nil {
				failures <- fmt.Errorf("Grant(%s): %w", subjectID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel grant: %v", err)
	}
	if got := ledger.ConsentCount(); got != 6 {
		t.Fatalf("ConsentCount() = %d, want 6", got)
	}
	if got := ledger.SubjectsByPurpose("purpose-analytics"); len(got) != 6 {
		t.Fatalf("SubjectsByPurpose(analytics) = %+v, want six subjects", got)
	}
	seen := make(map[uint64]bool, 6)
	for i := 0; i < 6; i++ {
		subjectID := fmt.Sprintf("sub-%d", i)
		stored, ok := ledger.Consent(subjectID, "purpose-analytics")
		if !ok || stored.State != impl.ConsentActive {
			t.Fatalf("Consent(%s) = %+v/%v, want an active consent", subjectID, stored, ok)
		}
		if seen[stored.Revision] {
			t.Fatalf("revision %d was handed out twice", stored.Revision)
		}
		seen[stored.Revision] = true
	}
	if got := ledger.Revision(); got != 7 {
		t.Fatalf("Revision() = %d, want 7 after one publish and six grants", got)
	}
	if stats := ledger.Stats(); stats.Subjects != 6 || stats.Active != 6 || stats.Indexed != 6 || stats.Grants != 6 {
		t.Fatalf("Stats() = %+v, want six independent grants", stats)
	}
}
