package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-redteam-target-lease"
)

func testRangeConfig() impl.RangeConfig {
	return impl.RangeConfig{
		MaxTargets:   8,
		CampaignCap:  8,
		LeaseRounds:  4,
		ExpireBudget: 4,
	}
}

func newRangeLedger(t *testing.T, cfg impl.RangeConfig) *impl.RangeLedger {
	t.Helper()
	return impl.NewRange(cfg)
}

func registerTarget(t *testing.T, ledger *impl.RangeLedger, targetID string) impl.Target {
	t.Helper()
	target, err := ledger.RegisterTarget(targetID)
	if err != nil {
		t.Fatalf("RegisterTarget(%s): %v", targetID, err)
	}
	return target
}

func registerCampaign(t *testing.T, ledger *impl.RangeLedger, campaignID string) impl.Campaign {
	t.Helper()
	campaign, err := ledger.RegisterCampaign(campaignID)
	if err != nil {
		t.Fatalf("RegisterCampaign(%s): %v", campaignID, err)
	}
	return campaign
}

func beginReservation(t *testing.T, ledger *impl.RangeLedger, campaignID, targetID string) impl.Lease {
	t.Helper()
	lease, err := ledger.Begin(campaignID, targetID)
	if err != nil {
		t.Fatalf("Begin(%s, %s): %v", campaignID, targetID, err)
	}
	return lease
}

func commitReservation(t *testing.T, ledger *impl.RangeLedger, campaignID string, generation uint64) impl.Lease {
	t.Helper()
	lease, err := ledger.Commit(campaignID, generation)
	if err != nil {
		t.Fatalf("Commit(%s, %d): %v", campaignID, generation, err)
	}
	return lease
}

func TestNewRangeStartsEmpty(t *testing.T) {
	cfg := testRangeConfig()
	ledger := impl.NewRange(cfg)
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := ledger.Round(); got != 0 {
		t.Fatalf("Round() = %d, want a fresh ledger at round 0", got)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if got := ledger.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh ledger", got)
	}
	if got := ledger.TargetCount(); got != 0 {
		t.Fatalf("TargetCount() = %d, want no targets", got)
	}
	if got := ledger.CampaignCount(); got != 0 {
		t.Fatalf("CampaignCount() = %d, want no campaigns", got)
	}
	if got := ledger.ActiveLeaseCount(); got != 0 {
		t.Fatalf("ActiveLeaseCount() = %d, want no active leases", got)
	}
	if got := ledger.PendingLeaseCount(); got != 0 {
		t.Fatalf("PendingLeaseCount() = %d, want no pending reservations", got)
	}
	if _, ok := ledger.Target("target-a"); ok {
		t.Fatal("Target reported a target that was never registered")
	}
	if _, ok := ledger.Campaign("camp-a"); ok {
		t.Fatal("Campaign reported a campaign that was never registered")
	}
	if _, ok := ledger.LeaseOf("camp-a"); ok {
		t.Fatal("LeaseOf reported a lease that was never begun")
	}
	if got := ledger.Targets(); len(got) != 0 {
		t.Fatalf("Targets() = %+v, want none", got)
	}
	if got := ledger.Campaigns(); len(got) != 0 {
		t.Fatalf("Campaigns() = %+v, want none", got)
	}
	if got := ledger.ActiveLeases(); len(got) != 0 {
		t.Fatalf("ActiveLeases() = %+v, want none", got)
	}
	if got := ledger.LeasesOnTarget("target-a"); len(got) != 0 {
		t.Fatalf("LeasesOnTarget(target-a) = %+v, want none", got)
	}
	stats := ledger.Stats()
	if stats.Targets != 0 || stats.Campaigns != 0 || stats.Begins != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty ledger at generation 1", stats)
	}
	target := registerTarget(t, ledger, "target-a")
	if target.TargetID != "target-a" || target.State != impl.TargetFree || target.Holder != "" || target.Revision != 1 {
		t.Fatalf("RegisterTarget = %+v, want a free target at revision 1", target)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted registration", got)
	}
	if got := ledger.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted registration", got)
	}
	stats = ledger.Stats()
	if stats.Targets != 1 || stats.Free != 1 || stats.Revision != 1 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one free target", stats)
	}
}

func TestConfigureAdoptsNewBounds(t *testing.T) {
	cfg := testRangeConfig()
	ledger := newRangeLedger(t, cfg)
	wider := cfg
	wider.MaxTargets = 16
	wider.CampaignCap = 12
	wider.ExpireBudget = 8
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := ledger.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 because configuration is not a ledger revision", got)
	}
	registerTarget(t, ledger, "target-a")
	registerCampaign(t, ledger, "camp-a")
	stats := ledger.Stats()
	if stats.Targets != 1 || stats.Campaigns != 1 || stats.Free != 1 {
		t.Fatalf("Stats() = %+v, want one target and one campaign under the new bounds", stats)
	}
	if got := ledger.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after registration under the new bounds", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testRangeConfig()
	ledger := newRangeLedger(t, cfg)
	cases := []struct {
		name string
		cfg  impl.RangeConfig
	}{
		{"zero targets", impl.RangeConfig{MaxTargets: 0, CampaignCap: 4, LeaseRounds: 4, ExpireBudget: 2}},
		{"negative targets", impl.RangeConfig{MaxTargets: -1, CampaignCap: 4, LeaseRounds: 4, ExpireBudget: 2}},
		{"zero campaigns", impl.RangeConfig{MaxTargets: 4, CampaignCap: 0, LeaseRounds: 4, ExpireBudget: 2}},
		{"zero lease rounds", impl.RangeConfig{MaxTargets: 4, CampaignCap: 4, LeaseRounds: 0, ExpireBudget: 2}},
		{"zero expire budget", impl.RangeConfig{MaxTargets: 4, CampaignCap: 4, LeaseRounds: 4, ExpireBudget: 0}},
	}
	for _, testCase := range cases {
		if err := ledger.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := ledger.Configure(cfg); err != nil {
		t.Fatalf("Configure(original bounds): %v", err)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestBeginReservesTargetForCampaign(t *testing.T) {
	ledger := newRangeLedger(t, testRangeConfig())
	registerTarget(t, ledger, "target-a")
	registerCampaign(t, ledger, "camp-a")
	lease := beginReservation(t, ledger, "camp-a", "target-a")
	if lease.CampaignID != "camp-a" || lease.TargetID != "target-a" {
		t.Fatalf("Begin = %+v, want camp-a on target-a", lease)
	}
	if lease.State != impl.LeasePending || lease.Round != 0 || lease.ExpiresAt != 4 || lease.Renewals != 0 {
		t.Fatalf("Begin = %+v, want a pending lease expiring at round 4", lease)
	}
	if lease.Generation != 1 || lease.Revision != 3 {
		t.Fatalf("Begin = %+v, want reservation generation 1 at revision 3", lease)
	}
	target, ok := ledger.Target("target-a")
	if !ok || target.State != impl.TargetReserved || target.Holder != "camp-a" || target.Revision != 3 {
		t.Fatalf("Target(target-a) = %+v/%v, want a reservation held by camp-a", target, ok)
	}
	campaign, ok := ledger.Campaign("camp-a")
	if !ok || campaign.State != impl.CampaignPending || campaign.TargetID != "target-a" || campaign.Epoch != 1 || campaign.Leases != 1 || campaign.Revision != 3 {
		t.Fatalf("Campaign(camp-a) = %+v/%v, want a pending campaign at epoch 1", campaign, ok)
	}
	if got := ledger.ActiveLeaseCount(); got != 0 {
		t.Fatalf("ActiveLeaseCount() = %d, want 0 before the commit", got)
	}
	if got := ledger.PendingLeaseCount(); got != 1 {
		t.Fatalf("PendingLeaseCount() = %d, want 1", got)
	}
	stats := ledger.Stats()
	if stats.Targets != 1 || stats.Campaigns != 1 || stats.Reserved != 1 || stats.Pending != 1 || stats.Active != 0 || stats.Begins != 1 {
		t.Fatalf("Stats() = %+v, want one pending reservation", stats)
	}
	if got := ledger.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4", got)
	}
	if got := ledger.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
}

func TestCommitActivatesReservedLease(t *testing.T) {
	ledger := newRangeLedger(t, testRangeConfig())
	registerTarget(t, ledger, "target-a")
	registerCampaign(t, ledger, "camp-a")
	lease := beginReservation(t, ledger, "camp-a", "target-a")
	committed := commitReservation(t, ledger, "camp-a", lease.Generation)
	if committed.State != impl.LeaseActive || committed.Round != 0 || committed.ExpiresAt != 4 || committed.Generation != lease.Generation {
		t.Fatalf("Commit = %+v, want an active lease at round 0 expiring at round 4", committed)
	}
	if got := ledger.Generation(); got != 5 {
		t.Fatalf("Generation() = %d, want 5 after the commit", got)
	}
	if got := ledger.Revision(); got != 4 {
		t.Fatalf("Revision() = %d, want 4 after the commit", got)
	}
	target, ok := ledger.Target("target-a")
	if !ok || target.State != impl.TargetLeased || target.Holder != "camp-a" {
		t.Fatalf("Target(target-a) = %+v/%v, want a lease held by camp-a", target, ok)
	}
	campaign, ok := ledger.Campaign("camp-a")
	if !ok || campaign.State != impl.CampaignActive || campaign.Epoch != 1 || campaign.Leases != 1 {
		t.Fatalf("Campaign(camp-a) = %+v/%v, want an active campaign", campaign, ok)
	}
	if got := ledger.ActiveLeaseCount(); got != 1 {
		t.Fatalf("ActiveLeaseCount() = %d, want 1", got)
	}
	if got := ledger.PendingLeaseCount(); got != 0 {
		t.Fatalf("PendingLeaseCount() = %d, want 0", got)
	}
	stats := ledger.Stats()
	if stats.Active != 1 || stats.Leased != 1 || stats.Pending != 0 || stats.Commits != 1 {
		t.Fatalf("Stats() = %+v, want one active lease and one commit", stats)
	}
}

func TestRenewExtendsActiveLease(t *testing.T) {
	ledger := newRangeLedger(t, testRangeConfig())
	registerTarget(t, ledger, "target-a")
	registerCampaign(t, ledger, "camp-a")
	lease := beginReservation(t, ledger, "camp-a", "target-a")
	if err := ledger.AdvanceRound(2); err != nil {
		t.Fatalf("AdvanceRound(2): %v", err)
	}
	committed := commitReservation(t, ledger, "camp-a", lease.Generation)
	if committed.ExpiresAt != 4 {
		t.Fatalf("Commit at round 2 = %+v, want the reservation expiry at round 4", committed)
	}
	renewed, err := ledger.Renew("camp-a", committed.Generation)
	if err != nil {
		t.Fatalf("Renew: %v", err)
	}
	if renewed.State != impl.LeaseActive || renewed.Round != 2 || renewed.ExpiresAt != 6 || renewed.Renewals != 1 {
		t.Fatalf("Renew = %+v, want an active lease renewed to round 6", renewed)
	}
	if got := ledger.Round(); got != 2 {
		t.Fatalf("Round() = %d, want 2", got)
	}
	if got := ledger.Stats().Renewals; got != 1 {
		t.Fatalf("Stats().Renewals = %d, want 1", got)
	}
}

func TestReleaseFreesTargetForAnotherCampaign(t *testing.T) {
	ledger := newRangeLedger(t, testRangeConfig())
	registerTarget(t, ledger, "target-a")
	registerCampaign(t, ledger, "camp-a")
	registerCampaign(t, ledger, "camp-b")
	lease := beginReservation(t, ledger, "camp-a", "target-a")
	committed := commitReservation(t, ledger, "camp-a", lease.Generation)
	released, err := ledger.Release("camp-a", committed.Generation)
	if err != nil {
		t.Fatalf("Release: %v", err)
	}
	if released.State != impl.LeaseActive || released.TargetID != "target-a" {
		t.Fatalf("Release = %+v, want the ended lease on target-a", released)
	}
	if _, ok := ledger.LeaseOf("camp-a"); ok {
		t.Fatal("LeaseOf(camp-a) still reported a lease after the release")
	}
	target, ok := ledger.Target("target-a")
	if !ok || target.State != impl.TargetFree || target.Holder != "" {
		t.Fatalf("Target(target-a) = %+v/%v, want a free target", target, ok)
	}
	campaign, ok := ledger.Campaign("camp-a")
	if !ok || campaign.State != impl.CampaignIdle || campaign.TargetID != "" {
		t.Fatalf("Campaign(camp-a) = %+v/%v, want an idle campaign", campaign, ok)
	}
	if got := ledger.ActiveLeaseCount(); got != 0 {
		t.Fatalf("ActiveLeaseCount() = %d, want 0", got)
	}
	if got := ledger.Stats().Releases; got != 1 {
		t.Fatalf("Stats().Releases = %d, want 1", got)
	}
	second := beginReservation(t, ledger, "camp-b", "target-a")
	if second.State != impl.LeasePending || second.CampaignID != "camp-b" || second.Generation != 1 {
		t.Fatalf("Begin after release = %+v, want camp-b pending at generation 1", second)
	}
	target, ok = ledger.Target("target-a")
	if !ok || target.Holder != "camp-b" {
		t.Fatalf("Target(target-a) = %+v/%v, want camp-b as the new holder", target, ok)
	}
}

func TestRegisterAndBeginRejectInvalidIdentifiers(t *testing.T) {
	ledger := newRangeLedger(t, testRangeConfig())
	registerTarget(t, ledger, "target-a")
	registerCampaign(t, ledger, "camp-a")
	if _, err := ledger.RegisterTarget(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterTarget with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.RegisterCampaign(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterCampaign with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.RegisterTarget("target-a"); !errors.Is(err, impl.ErrTargetExists) {
		t.Fatalf("duplicate RegisterTarget = %v, want ErrTargetExists", err)
	}
	if _, err := ledger.RegisterCampaign("camp-a"); !errors.Is(err, impl.ErrCampaignExists) {
		t.Fatalf("duplicate RegisterCampaign = %v, want ErrCampaignExists", err)
	}
	if _, err := ledger.Begin("camp-x", "target-a"); !errors.Is(err, impl.ErrCampaignUnknown) {
		t.Fatalf("Begin for an unknown campaign = %v, want ErrCampaignUnknown", err)
	}
	if _, err := ledger.Begin("camp-a", "target-x"); !errors.Is(err, impl.ErrTargetUnknown) {
		t.Fatalf("Begin on an unknown target = %v, want ErrTargetUnknown", err)
	}
	stats := ledger.Stats()
	if stats.Rejected != 6 || stats.Targets != 1 || stats.Campaigns != 1 {
		t.Fatalf("Stats() = %+v, want six rejections and one target and campaign", stats)
	}
	if got := ledger.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 because rejections change nothing", got)
	}
	if got := ledger.Revision(); got != 2 {
		t.Fatalf("Revision() = %d, want 2 because rejections change nothing", got)
	}
}

func TestPhaseRejectsWrongStateAndMissingLease(t *testing.T) {
	ledger := newRangeLedger(t, testRangeConfig())
	registerTarget(t, ledger, "target-1")
	registerCampaign(t, ledger, "camp-a")
	registerCampaign(t, ledger, "camp-b")
	lease := beginReservation(t, ledger, "camp-a", "target-1")
	if _, err := ledger.Begin("camp-a", "target-1"); !errors.Is(err, impl.ErrCampaignState) {
		t.Fatalf("Begin while a reservation is pending = %v, want ErrCampaignState", err)
	}
	if _, err := ledger.Commit("camp-b", 1); !errors.Is(err, impl.ErrLeaseMissing) {
		t.Fatalf("Commit without a reservation = %v, want ErrLeaseMissing", err)
	}
	if _, err := ledger.Release("camp-a", lease.Generation); err != nil {
		t.Fatalf("Release pending reservation: %v", err)
	}
	if _, err := ledger.Commit("camp-a", lease.Generation); !errors.Is(err, impl.ErrLeaseMissing) {
		t.Fatalf("Commit after the reservation was released = %v, want ErrLeaseMissing", err)
	}
	stats := ledger.Stats()
	if stats.Rejected != 3 || stats.Pending != 0 || stats.Active != 0 {
		t.Fatalf("Stats() = %+v, want three rejections and no lease", stats)
	}
	target, ok := ledger.Target("target-1")
	if !ok || target.State != impl.TargetFree {
		t.Fatalf("Target(target-1) = %+v/%v, want a free target", target, ok)
	}
}

func TestExpiredLeaseRejectsCommitAndRenew(t *testing.T) {
	ledger := newRangeLedger(t, testRangeConfig())
	registerTarget(t, ledger, "target-1")
	registerCampaign(t, ledger, "camp-a")
	lease := beginReservation(t, ledger, "camp-a", "target-1")
	if err := ledger.AdvanceRound(4); err != nil {
		t.Fatalf("AdvanceRound(4): %v", err)
	}
	if _, err := ledger.Commit("camp-a", lease.Generation); !errors.Is(err, impl.ErrLeaseExpired) {
		t.Fatalf("Commit of an expired reservation = %v, want ErrLeaseExpired", err)
	}
	pending, ok := ledger.LeaseOf("camp-a")
	if !ok || pending.State != impl.LeasePending {
		t.Fatalf("LeaseOf(camp-a) = %+v/%v, want the expired reservation still pending", pending, ok)
	}
	if _, err := ledger.Release("camp-a", lease.Generation); err != nil {
		t.Fatalf("Release expired reservation: %v", err)
	}
	second := beginReservation(t, ledger, "camp-a", "target-1")
	if second.Generation != 2 || second.ExpiresAt != 8 {
		t.Fatalf("Begin after release = %+v, want generation 2 expiring at round 8", second)
	}
	committed := commitReservation(t, ledger, "camp-a", second.Generation)
	if committed.State != impl.LeaseActive {
		t.Fatalf("Commit = %+v, want an active lease", committed)
	}
	if err := ledger.AdvanceRound(8); err != nil {
		t.Fatalf("AdvanceRound(8): %v", err)
	}
	if _, err := ledger.Renew("camp-a", committed.Generation); !errors.Is(err, impl.ErrLeaseExpired) {
		t.Fatalf("Renew of an expired lease = %v, want ErrLeaseExpired", err)
	}
	if got := ledger.Stats().Rejected; got != 2 {
		t.Fatalf("Stats().Rejected = %d, want 2", got)
	}
}

func TestTargetAndCampaignCapacityLimits(t *testing.T) {
	cfg := testRangeConfig()
	cfg.MaxTargets = 2
	cfg.CampaignCap = 2
	ledger := newRangeLedger(t, cfg)
	registerTarget(t, ledger, "target-a")
	registerTarget(t, ledger, "target-b")
	if _, err := ledger.RegisterTarget("target-c"); !errors.Is(err, impl.ErrTargetLimit) {
		t.Fatalf("RegisterTarget beyond capacity = %v, want ErrTargetLimit", err)
	}
	registerCampaign(t, ledger, "camp-a")
	registerCampaign(t, ledger, "camp-b")
	if _, err := ledger.RegisterCampaign("camp-c"); !errors.Is(err, impl.ErrCampaignLimit) {
		t.Fatalf("RegisterCampaign beyond capacity = %v, want ErrCampaignLimit", err)
	}
	if got := ledger.TargetCount(); got != 2 {
		t.Fatalf("TargetCount() = %d, want 2", got)
	}
	if got := ledger.CampaignCount(); got != 2 {
		t.Fatalf("CampaignCount() = %d, want 2", got)
	}
	stats := ledger.Stats()
	if stats.Rejected != 2 || stats.Targets != 2 || stats.Campaigns != 2 {
		t.Fatalf("Stats() = %+v, want two rejections and two targets", stats)
	}
}

func TestExpireSweepStaysWithinBudget(t *testing.T) {
	cfg := testRangeConfig()
	cfg.MaxTargets = 8
	cfg.CampaignCap = 8
	cfg.LeaseRounds = 2
	cfg.ExpireBudget = 3
	ledger := newRangeLedger(t, cfg)
	for i := 1; i <= 6; i++ {
		registerTarget(t, ledger, fmt.Sprintf("target-%d", i))
		registerCampaign(t, ledger, fmt.Sprintf("camp-%d", i))
	}
	for i := 1; i <= 6; i++ {
		lease := beginReservation(t, ledger, fmt.Sprintf("camp-%d", i), fmt.Sprintf("target-%d", i))
		commitReservation(t, ledger, fmt.Sprintf("camp-%d", i), lease.Generation)
	}
	if got := ledger.ActiveLeaseCount(); got != 6 {
		t.Fatalf("ActiveLeaseCount() = %d, want 6", got)
	}
	if err := ledger.AdvanceRound(2); err != nil {
		t.Fatalf("AdvanceRound(2): %v", err)
	}
	genBefore := ledger.Generation()
	revBefore := ledger.Revision()
	first, err := ledger.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if first.Examined != 3 || first.Expired != 3 || first.Targets != 3 || first.Campaigns != 3 {
		t.Fatalf("Expire = %+v, want three expired leases on three targets", first)
	}
	if first.BudgetLeft != 0 || first.Round != 2 {
		t.Fatalf("Expire = %+v, want an exhausted budget at round 2", first)
	}
	if first.Generation != genBefore+1 || first.Revision != revBefore+1 {
		t.Fatalf("Expire = %+v, want one generation and revision step from %d/%d", first, genBefore, revBefore)
	}
	if got := ledger.ActiveLeaseCount(); got != 3 {
		t.Fatalf("ActiveLeaseCount() = %d, want 3 after the first pass", got)
	}
	second, err := ledger.Expire()
	if err != nil {
		t.Fatalf("second Expire: %v", err)
	}
	if second.Examined != 3 || second.Expired != 3 || second.BudgetLeft != 0 {
		t.Fatalf("second Expire = %+v, want the remaining three leases", second)
	}
	if got := ledger.ActiveLeaseCount(); got != 0 {
		t.Fatalf("ActiveLeaseCount() = %d, want 0", got)
	}
	empty, err := ledger.Expire()
	if err != nil {
		t.Fatalf("empty Expire: %v", err)
	}
	if empty.Examined != 0 || empty.Expired != 0 || empty.BudgetLeft != cfg.ExpireBudget {
		t.Fatalf("empty Expire = %+v, want no work and the full budget", empty)
	}
	if empty.Generation != genBefore+2 || empty.Revision != revBefore+2 {
		t.Fatalf("empty Expire = %+v, want no generation or revision change", empty)
	}
	for i := 1; i <= 6; i++ {
		target, ok := ledger.Target(fmt.Sprintf("target-%d", i))
		if !ok || target.State != impl.TargetFree {
			t.Fatalf("Target(target-%d) = %+v/%v, want free after the expire passes", i, target, ok)
		}
	}
}

func TestSnapshotRoundTripKeepsLeases(t *testing.T) {
	cfg := testRangeConfig()
	ledger := newRangeLedger(t, cfg)
	registerTarget(t, ledger, "target-a")
	registerTarget(t, ledger, "target-b")
	registerCampaign(t, ledger, "camp-a")
	registerCampaign(t, ledger, "camp-b")
	first := beginReservation(t, ledger, "camp-a", "target-a")
	commitReservation(t, ledger, "camp-a", first.Generation)
	if err := ledger.AdvanceRound(1); err != nil {
		t.Fatalf("AdvanceRound(1): %v", err)
	}
	second := beginReservation(t, ledger, "camp-b", "target-b")
	if second.ExpiresAt != 5 {
		t.Fatalf("Begin at round 1 = %+v, want expiry at round 5", second)
	}
	gen := ledger.Generation()
	rev := ledger.Revision()
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewRange(impl.RangeConfig{MaxTargets: 1, CampaignCap: 1, LeaseRounds: 2, ExpireBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Round(); got != 1 {
		t.Fatalf("Round() after restore = %d, want 1", got)
	}
	if got := fresh.Generation(); got != gen {
		t.Fatalf("Generation() after restore = %d, want %d", got, gen)
	}
	if got := fresh.Revision(); got != rev {
		t.Fatalf("Revision() after restore = %d, want %d", got, rev)
	}
	if got := fresh.TargetCount(); got != 2 {
		t.Fatalf("TargetCount() after restore = %d, want 2", got)
	}
	if got := fresh.CampaignCount(); got != 2 {
		t.Fatalf("CampaignCount() after restore = %d, want 2", got)
	}
	active, ok := fresh.LeaseOf("camp-a")
	if !ok || active.State != impl.LeaseActive || active.ExpiresAt != 4 {
		t.Fatalf("LeaseOf(camp-a) after restore = %+v/%v, want the active lease", active, ok)
	}
	pending, ok := fresh.LeaseOf("camp-b")
	if !ok || pending.State != impl.LeasePending || pending.ExpiresAt != 5 {
		t.Fatalf("LeaseOf(camp-b) after restore = %+v/%v, want the pending reservation", pending, ok)
	}
	targets := fresh.Targets()
	if len(targets) != 2 {
		t.Fatalf("Targets() after restore = %+v, want two targets", targets)
	}
	seen := map[string]bool{}
	for _, target := range targets {
		seen[target.TargetID] = true
	}
	if !seen["target-a"] || !seen["target-b"] {
		t.Fatalf("Targets() after restore = %+v, want target-a and target-b", targets)
	}
	if got := fresh.ActiveLeaseCount(); got != 1 {
		t.Fatalf("ActiveLeaseCount() after restore = %d, want 1", got)
	}
	if got := fresh.PendingLeaseCount(); got != 1 {
		t.Fatalf("PendingLeaseCount() after restore = %d, want 1", got)
	}
	if _, err := fresh.Release("camp-a", active.Generation); err != nil {
		t.Fatalf("Release after restore: %v", err)
	}
	again := beginReservation(t, fresh, "camp-a", "target-a")
	if again.State != impl.LeasePending || again.Generation != 2 {
		t.Fatalf("Begin after restore and release = %+v, want a new pending reservation at generation 2", again)
	}
	stats := fresh.Stats()
	if stats.Begins != 3 || stats.Commits != 1 || stats.Releases != 1 || stats.Targets != 2 || stats.Campaigns != 2 {
		t.Fatalf("Stats() after restore = %+v, want the restored counters plus the new reservation", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	ledger := newRangeLedger(t, testRangeConfig())
	registerTarget(t, ledger, "target-a")
	registerCampaign(t, ledger, "camp-a")
	lease := beginReservation(t, ledger, "camp-a", "target-a")
	commitReservation(t, ledger, "camp-a", lease.Generation)
	gen := ledger.Generation()
	rev := ledger.Revision()
	good, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-range-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := ledger.Generation(); got != gen {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, gen)
		}
		if got := ledger.Revision(); got != rev {
			t.Fatalf("Revision() after rejected payload %d = %d, want %d", i, got, rev)
		}
		stored, ok := ledger.LeaseOf("camp-a")
		if !ok || stored.State != impl.LeaseActive {
			t.Fatalf("LeaseOf(camp-a) after rejected payload %d = %+v/%v, want the live lease", i, stored, ok)
		}
	}
	if _, err := ledger.Release("camp-a", lease.Generation); err != nil {
		t.Fatalf("Release after rejected payloads: %v", err)
	}
}

func TestParallelCampaignsOnDistinctTargets(t *testing.T) {
	cfg := testRangeConfig()
	cfg.MaxTargets = 8
	cfg.CampaignCap = 8
	ledger := newRangeLedger(t, cfg)
	for i := 0; i < 6; i++ {
		registerTarget(t, ledger, fmt.Sprintf("target-%d", i))
		registerCampaign(t, ledger, fmt.Sprintf("camp-%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			campaignID := fmt.Sprintf("camp-%d", index)
			lease, err := ledger.Begin(campaignID, fmt.Sprintf("target-%d", index))
			if err != nil {
				failures <- fmt.Errorf("Begin(%s): %w", campaignID, err)
				return
			}
			if _, err := ledger.Commit(campaignID, lease.Generation); err != nil {
				failures <- fmt.Errorf("Commit(%s): %w", campaignID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel campaign: %v", err)
	}
	for i := 0; i < 6; i++ {
		campaignID := fmt.Sprintf("camp-%d", i)
		lease, ok := ledger.LeaseOf(campaignID)
		if !ok || lease.State != impl.LeaseActive {
			t.Fatalf("LeaseOf(%s) = %+v/%v, want an active lease", campaignID, lease, ok)
		}
		target, ok := ledger.Target(fmt.Sprintf("target-%d", i))
		if !ok || target.State != impl.TargetLeased || target.Holder != campaignID {
			t.Fatalf("Target(target-%d) = %+v/%v, want %s as holder", i, target, ok, campaignID)
		}
	}
	stats := ledger.Stats()
	if stats.Active != 6 || stats.Commits != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six active leases and no rejections", stats)
	}
}
