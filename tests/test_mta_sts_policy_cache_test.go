package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-mta-sts-policy-cache"
)

func testPolicyConfig() impl.MTASTSConfig {
	return impl.MTASTSConfig{
		MaxDomains:   32,
		MaxAgeRounds: 16,
		FetchRetries: 2,
		EvictBudget:  4,
	}
}

func newPolicyCache(t *testing.T, cfg impl.MTASTSConfig) *impl.MTASTSPolicyCache {
	t.Helper()
	return impl.NewMTASTSPolicyCache(cfg)
}

func storePolicy(t *testing.T, cache *impl.MTASTSPolicyCache, domain, mode string, mxHosts []string, text string) impl.MTASTSPolicy {
	t.Helper()
	policy, err := cache.Store(domain, mode, mxHosts, text)
	if err != nil {
		t.Fatalf("Store(%s, %s): %v", domain, mode, err)
	}
	return policy
}

func fetchPolicy(t *testing.T, cache *impl.MTASTSPolicyCache, domain, mode string, mxHosts []string, text string) impl.MTASTSFetchTicket {
	t.Helper()
	ticket, err := cache.Fetch(domain, mode, mxHosts, text)
	if err != nil {
		t.Fatalf("Fetch(%s, %s): %v", domain, mode, err)
	}
	return ticket
}

func commitPolicy(t *testing.T, cache *impl.MTASTSPolicyCache, ticketID string) impl.MTASTSPolicy {
	t.Helper()
	policy, err := cache.CommitFetch(ticketID)
	if err != nil {
		t.Fatalf("CommitFetch(%s): %v", ticketID, err)
	}
	return policy
}

func evaluatePolicy(t *testing.T, cache *impl.MTASTSPolicyCache, domain, mxHost string) impl.MTASTSDeliveryVerdict {
	t.Helper()
	verdict, err := cache.Evaluate(domain, mxHost)
	if err != nil {
		t.Fatalf("Evaluate(%s, %s): %v", domain, mxHost, err)
	}
	return verdict
}

func TestNewPolicyCacheStartsEmpty(t *testing.T) {
	cfg := testPolicyConfig()
	cache := impl.NewMTASTSPolicyCache(cfg)
	if got := cache.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh cache", got)
	}
	if got := cache.DomainCount(); got != 0 {
		t.Fatalf("DomainCount() = %d, want no domains", got)
	}
	if got := cache.PendingFetches(); got != 0 {
		t.Fatalf("PendingFetches() = %d, want no pending fetches", got)
	}
	if got := cache.CurrentRound(); got != 0 {
		t.Fatalf("CurrentRound() = %d, want a fresh cache at round 0", got)
	}
	if got := cache.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want an empty table", got)
	}
	if _, ok := cache.Policy("mail.example"); ok {
		t.Fatal("Policy reported a domain that was never stored")
	}
	if got := cache.Policies(); len(got) != 0 {
		t.Fatalf("Policies() = %+v, want none", got)
	}
	if _, ok := cache.Mode("mail.example"); ok {
		t.Fatal("Mode reported a domain that was never stored")
	}
	if got := cache.MXHosts("mail.example"); len(got) != 0 {
		t.Fatalf("MXHosts() = %+v, want none", got)
	}
	stats := cache.Stats()
	if stats.Domains != 0 || stats.Enforce != 0 || stats.Queries != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty cache at generation 1", stats)
	}
	policy := storePolicy(t, cache, "mail.example", impl.PolicyEnforce, []string{"mx1.mail.example"}, "v=STSv1; id=1")
	if policy.Domain != "mail.example" || policy.Mode != impl.PolicyEnforce || len(policy.MXHosts) != 1 || policy.PolicyText != "v=STSv1; id=1" {
		t.Fatalf("Store = %+v, want the enforcing policy", policy)
	}
	if policy.MaxAge != cfg.MaxAgeRounds || policy.IssuedRound != 0 || policy.ExpiresRound != 16 || policy.Revision != 1 || policy.State != impl.PolicyFresh {
		t.Fatalf("Store = %+v, want revision 1 fresh until round 16", policy)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() after the first policy = %d, want 2", got)
	}
	mode, ok := cache.Mode("mail.example")
	if !ok || mode != impl.PolicyEnforce {
		t.Fatalf("Mode(mail.example) = %s/%v, want enforce", mode, ok)
	}
}

func TestConfigureAdoptsTighterBounds(t *testing.T) {
	cache := newPolicyCache(t, testPolicyConfig())
	tight := impl.MTASTSConfig{MaxDomains: 1, MaxAgeRounds: 4, FetchRetries: 1, EvictBudget: 1}
	if err := cache.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := cache.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	storePolicy(t, cache, "mail.example", impl.PolicyTesting, []string{"mx1.mail.example"}, "v=STSv1; id=2")
	if _, err := cache.Store("other.example", impl.PolicyTesting, []string{"mx1.other.example"}, "v=STSv1; id=3"); !errors.Is(err, impl.ErrDomainLimit) {
		t.Fatalf("Store beyond the configured capacity = %v, want ErrDomainLimit", err)
	}
	if got := cache.DomainCount(); got != 1 {
		t.Fatalf("DomainCount() = %d, want the accepted domain", got)
	}
	mode, ok := cache.Mode("mail.example")
	if !ok || mode != impl.PolicyTesting {
		t.Fatalf("Mode(mail.example) = %s/%v, want testing", mode, ok)
	}
	stats := cache.Stats()
	if stats.Domains != 1 || stats.Testing != 1 || stats.Enforce != 0 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want one testing domain at generation 3", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testPolicyConfig()
	cache := impl.NewMTASTSPolicyCache(cfg)
	cases := []struct {
		name string
		cfg  impl.MTASTSConfig
	}{
		{"zero domains", impl.MTASTSConfig{MaxDomains: 0, MaxAgeRounds: 4, FetchRetries: 1, EvictBudget: 1}},
		{"negative domains", impl.MTASTSConfig{MaxDomains: -2, MaxAgeRounds: 4, FetchRetries: 1, EvictBudget: 1}},
		{"zero age", impl.MTASTSConfig{MaxDomains: 2, MaxAgeRounds: 0, FetchRetries: 1, EvictBudget: 1}},
		{"zero retries", impl.MTASTSConfig{MaxDomains: 2, MaxAgeRounds: 4, FetchRetries: 0, EvictBudget: 1}},
		{"negative budget", impl.MTASTSConfig{MaxDomains: 2, MaxAgeRounds: 4, FetchRetries: 1, EvictBudget: -1}},
	}
	for _, testCase := range cases {
		if err := cache.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := cache.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxDomains = 40
	if err := cache.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := cache.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	storePolicy(t, cache, "mail.example", impl.PolicyEnforce, []string{"mx1.mail.example"}, "v=STSv1; id=1")
	if got := cache.Generation(); got != 3 {
		t.Fatalf("Generation() after the first policy = %d, want 3", got)
	}
}

func TestStoreAndMode(t *testing.T) {
	cache := newPolicyCache(t, testPolicyConfig())
	policy := storePolicy(t, cache, "mail.example", impl.PolicyEnforce, []string{"mx1.mail.example", "mx2.mail.example"}, "v=STSv1; id=1")
	if policy.Revision != 1 || policy.State != impl.PolicyFresh || policy.Mode != impl.PolicyEnforce {
		t.Fatalf("Store = %+v, want revision 1 in the enforcing mode", policy)
	}
	mode, ok := cache.Mode("mail.example")
	if !ok || mode != impl.PolicyEnforce {
		t.Fatalf("Mode = %s/%v, want enforce", mode, ok)
	}
	hosts := cache.MXHosts("mail.example")
	if len(hosts) != 2 || hosts[0] != "mx1.mail.example" || hosts[1] != "mx2.mail.example" {
		t.Fatalf("MXHosts() = %+v, want both exchangers in policy order", hosts)
	}
	matched := evaluatePolicy(t, cache, "mail.example", "mx2.mail.example")
	if !matched.Allowed || matched.Reason != impl.DeliveryMatched || matched.Mode != impl.PolicyEnforce || matched.PolicyRevision != 1 {
		t.Fatalf("Evaluate(listed) = %+v, want a match at revision 1", matched)
	}
	rejected, err := cache.Evaluate("mail.example", "mx9.mail.example")
	if !errors.Is(err, impl.ErrMXNotAllowed) {
		t.Fatalf("Evaluate(unlisted) = %v, want ErrMXNotAllowed", err)
	}
	if rejected.Allowed || rejected.Reason != impl.DeliveryMXMismatch || rejected.PolicyRevision != 1 {
		t.Fatalf("Evaluate(unlisted) = %+v, want a mismatch at revision 1", rejected)
	}
	if mode, ok := cache.Mode("mail.example"); !ok || mode != impl.PolicyEnforce {
		t.Fatalf("Mode after the rejection = %s/%v, want enforce", mode, ok)
	}
	stats := cache.Stats()
	if stats.Domains != 1 || stats.Enforce != 1 || stats.Queries != 2 || stats.Rejections != 1 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one domain and one rejection", stats)
	}
}

func TestStoreTestingAllowsUnlistedMX(t *testing.T) {
	cache := newPolicyCache(t, testPolicyConfig())
	storePolicy(t, cache, "mail.example", impl.PolicyTesting, []string{"mx1.mail.example"}, "v=STSv1; id=7")
	matched := evaluatePolicy(t, cache, "mail.example", "mx1.mail.example")
	if !matched.Allowed || matched.Reason != impl.DeliveryMatched {
		t.Fatalf("Evaluate(listed) = %+v, want a match", matched)
	}
	relaxed := evaluatePolicy(t, cache, "mail.example", "mx9.mail.example")
	if !relaxed.Allowed || relaxed.Reason != impl.DeliveryTesting || relaxed.Mode != impl.PolicyTesting {
		t.Fatalf("Evaluate(unlisted in testing) = %+v, want an allowed testing mismatch", relaxed)
	}
	stats := cache.Stats()
	if stats.Testing != 1 || stats.Enforce != 0 || stats.Queries != 2 || stats.Rejections != 0 {
		t.Fatalf("Stats() = %+v, want two queries and no rejections", stats)
	}
}

func TestTwoPhaseFetchCommit(t *testing.T) {
	cache := newPolicyCache(t, testPolicyConfig())
	ticket := fetchPolicy(t, cache, "mail.example", impl.PolicyTesting, []string{"mx1.mail.example"}, "v=STSv1; id=9")
	if ticket.TicketID == "" || ticket.Domain != "mail.example" || ticket.BaseRevision != 0 || ticket.Attempt != 1 || ticket.Serial != 1 {
		t.Fatalf("Fetch = %+v, want a ticket against revision 0", ticket)
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() after Fetch = %d, want 1", got)
	}
	if got := cache.PendingFetches(); got != 1 {
		t.Fatalf("PendingFetches() = %d, want 1", got)
	}
	policy := commitPolicy(t, cache, ticket.TicketID)
	if policy.Revision != 1 || policy.Mode != impl.PolicyTesting || policy.PolicyText != "v=STSv1; id=9" {
		t.Fatalf("CommitFetch = %+v, want revision 1 in the testing mode", policy)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() after the commit = %d, want 2", got)
	}
	if got := cache.PendingFetches(); got != 0 {
		t.Fatalf("PendingFetches() after the commit = %d, want 0", got)
	}
	relaxed := evaluatePolicy(t, cache, "mail.example", "mx9.mail.example")
	if !relaxed.Allowed || relaxed.Reason != impl.DeliveryTesting || relaxed.PolicyRevision != 1 {
		t.Fatalf("Evaluate after the commit = %+v, want the testing policy", relaxed)
	}
	second := fetchPolicy(t, cache, "mail.example", impl.PolicyEnforce, []string{"mx1.mail.example"}, "v=STSv1; id=10")
	if second.BaseRevision != 1 || second.Attempt != 1 {
		t.Fatalf("second Fetch = %+v, want a ticket against revision 1", second)
	}
	if err := cache.AbortFetch(second.TicketID); err != nil {
		t.Fatalf("AbortFetch: %v", err)
	}
	if got := cache.PendingFetches(); got != 0 {
		t.Fatalf("PendingFetches() after the abort = %d, want 0", got)
	}
	stats := cache.Stats()
	if stats.Fetches != 2 || stats.Commits != 1 || stats.Domains != 1 || stats.Testing != 1 {
		t.Fatalf("Stats() = %+v, want two fetches and one commit", stats)
	}
}

func TestAdvanceRoundAndSweep(t *testing.T) {
	cache := newPolicyCache(t, testPolicyConfig())
	storePolicy(t, cache, "mail.example", impl.PolicyEnforce, []string{"mx1.mail.example"}, "v=STSv1; id=1")
	if err := cache.AdvanceRound(16); err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	if got := cache.CurrentRound(); got != 16 {
		t.Fatalf("CurrentRound() = %d, want 16", got)
	}
	if got := cache.Generation(); got != 3 {
		t.Fatalf("Generation() after the round = %d, want 3", got)
	}
	policy, ok := cache.Policy("mail.example")
	if !ok || policy.State != impl.PolicyStale || policy.ExpiresRound != 16 {
		t.Fatalf("Policy after the round = %+v/%v, want a stale policy at round 16", policy, ok)
	}
	if err := cache.AdvanceRound(16); !errors.Is(err, impl.ErrRoundOrder) {
		t.Fatalf("AdvanceRound to the same round = %v, want ErrRoundOrder", err)
	}
	report, err := cache.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if report.Examined != 1 || report.Evicted != 1 || report.BudgetLeft != 3 || report.Generation != 4 {
		t.Fatalf("Sweep = %+v, want the stale policy removed at generation 4", report)
	}
	if got := cache.DomainCount(); got != 0 {
		t.Fatalf("DomainCount() after the sweep = %d, want 0", got)
	}
	empty, err := cache.Sweep()
	if err != nil {
		t.Fatalf("empty Sweep: %v", err)
	}
	if empty.Examined != 0 || empty.Evicted != 0 || empty.BudgetLeft != 4 || empty.Generation != 4 {
		t.Fatalf("empty Sweep = %+v, want no change at generation 4", empty)
	}
	stats := cache.Stats()
	if stats.Domains != 0 || stats.Stale != 0 || stats.Evictions != 1 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want one eviction", stats)
	}
}

func TestStoreRejectsInvalidInput(t *testing.T) {
	cache := newPolicyCache(t, testPolicyConfig())
	if _, err := cache.Store("", impl.PolicyEnforce, []string{"mx1.mail.example"}, "v=STSv1; id=1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Store with an empty domain = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.Store("mail.example", "bogus", []string{"mx1.mail.example"}, "v=STSv1; id=1"); !errors.Is(err, impl.ErrInvalidMode) {
		t.Fatalf("Store with an unknown mode = %v, want ErrInvalidMode", err)
	}
	if _, err := cache.Store("mail.example", impl.PolicyEnforce, nil, "v=STSv1; id=1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Store without exchangers = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.Store("mail.example", impl.PolicyEnforce, []string{""}, "v=STSv1; id=1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Store with an empty exchanger = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.Store("mail.example", impl.PolicyTesting, []string{"mx1.mail.example"}, ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Store without policy text = %v, want ErrInvalidArgument", err)
	}
	storePolicy(t, cache, "mail.example", impl.PolicyTesting, []string{"mx1.mail.example"}, "v=STSv1; id=1")
	storePolicy(t, cache, "plain.example", impl.PolicyNone, nil, "v=STSv1; id=2")
	if got := cache.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after two accepted policies", got)
	}
	stats := cache.Stats()
	if stats.Domains != 2 || stats.Testing != 1 || stats.None != 1 {
		t.Fatalf("Stats() = %+v, want one testing and one none domain", stats)
	}
}

func TestEvaluateRejectsForeignAndExpired(t *testing.T) {
	cache := newPolicyCache(t, testPolicyConfig())
	storePolicy(t, cache, "mail.example", impl.PolicyEnforce, []string{"mx1.mail.example"}, "v=STSv1; id=1")
	if _, err := cache.Evaluate("mail.example", "mx9.mail.example"); !errors.Is(err, impl.ErrMXNotAllowed) {
		t.Fatalf("Evaluate(unlisted) = %v, want ErrMXNotAllowed", err)
	}
	if _, err := cache.Evaluate("", "mx1.mail.example"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Evaluate with an empty domain = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.Evaluate("mail.example", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Evaluate with an empty target = %v, want ErrInvalidArgument", err)
	}
	absent := evaluatePolicy(t, cache, "other.example", "mx1.other.example")
	if !absent.Allowed || absent.Reason != impl.DeliveryNoPolicy || absent.Mode != "" || absent.PolicyRevision != 0 {
		t.Fatalf("Evaluate without a policy = %+v, want opportunistic delivery", absent)
	}
	if err := cache.AdvanceRound(16); err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	expired, err := cache.Evaluate("mail.example", "mx1.mail.example")
	if !errors.Is(err, impl.ErrPolicyExpired) {
		t.Fatalf("Evaluate on an expired policy = %v, want ErrPolicyExpired", err)
	}
	if expired.Allowed || expired.Reason != impl.DeliveryPolicyStale {
		t.Fatalf("Evaluate on an expired policy = %+v, want a rejection", expired)
	}
	stats := cache.Stats()
	if stats.Queries != 3 || stats.Rejections != 2 {
		t.Fatalf("Stats() = %+v, want three queries and two rejections", stats)
	}
}

func TestFetchAndCommitRejectInvalidInput(t *testing.T) {
	cache := newPolicyCache(t, testPolicyConfig())
	if _, err := cache.Fetch("", impl.PolicyTesting, []string{"mx1.mail.example"}, "v=STSv1; id=1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Fetch with an empty domain = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.Fetch("mail.example", "bogus", []string{"mx1.mail.example"}, "v=STSv1; id=1"); !errors.Is(err, impl.ErrInvalidMode) {
		t.Fatalf("Fetch with an unknown mode = %v, want ErrInvalidMode", err)
	}
	if _, err := cache.Fetch("mail.example", impl.PolicyEnforce, nil, "v=STSv1; id=1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Fetch without exchangers = %v, want ErrInvalidArgument", err)
	}
	ticket := fetchPolicy(t, cache, "mail.example", impl.PolicyTesting, []string{"mx1.mail.example"}, "v=STSv1; id=1")
	if _, err := cache.CommitFetch(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CommitFetch with an empty ticket = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.CommitFetch("ticket-x"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitFetch for an unknown ticket = %v, want ErrTicketUnknown", err)
	}
	if err := cache.AbortFetch("ticket-x"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("AbortFetch for an unknown ticket = %v, want ErrTicketUnknown", err)
	}
	commitPolicy(t, cache, ticket.TicketID)
	stats := cache.Stats()
	if stats.Fetches != 1 || stats.Commits != 1 || stats.Domains != 1 {
		t.Fatalf("Stats() = %+v, want one fetch and one commit", stats)
	}
}

func TestDomainCapacityRejectsExtraStore(t *testing.T) {
	cfg := testPolicyConfig()
	cfg.MaxDomains = 2
	cache := impl.NewMTASTSPolicyCache(cfg)
	storePolicy(t, cache, "one.example", impl.PolicyEnforce, []string{"mx1.one.example"}, "v=STSv1; id=1")
	storePolicy(t, cache, "two.example", impl.PolicyEnforce, []string{"mx1.two.example"}, "v=STSv1; id=2")
	if _, err := cache.Store("three.example", impl.PolicyEnforce, []string{"mx1.three.example"}, "v=STSv1; id=3"); !errors.Is(err, impl.ErrDomainLimit) {
		t.Fatalf("Store beyond the domain capacity = %v, want ErrDomainLimit", err)
	}
	if got := cache.DomainCount(); got != 2 {
		t.Fatalf("DomainCount() after the rejected store = %d, want 2", got)
	}
	matched := evaluatePolicy(t, cache, "one.example", "mx1.one.example")
	if !matched.Allowed {
		t.Fatalf("Evaluate after the rejected store = %+v, want a match", matched)
	}
	stats := cache.Stats()
	if stats.Domains != 2 || stats.Enforce != 2 || stats.Queries != 1 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want the two accepted domains", stats)
	}
}

func TestFetchRetriesAndSweepBudget(t *testing.T) {
	cfg := impl.MTASTSConfig{MaxDomains: 4, MaxAgeRounds: 2, FetchRetries: 2, EvictBudget: 1}
	cache := impl.NewMTASTSPolicyCache(cfg)
	storePolicy(t, cache, "one.example", impl.PolicyEnforce, []string{"mx1.one.example"}, "v=STSv1; id=1")
	storePolicy(t, cache, "two.example", impl.PolicyTesting, []string{"mx1.two.example"}, "v=STSv1; id=2")
	if err := cache.AdvanceRound(2); err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	firstSweep, err := cache.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if firstSweep.Examined != 1 || firstSweep.Evicted != 1 || firstSweep.BudgetLeft != 0 || firstSweep.Generation != 4 {
		t.Fatalf("first Sweep = %+v, want one stale policy at generation 4", firstSweep)
	}
	secondSweep, err := cache.Sweep()
	if err != nil {
		t.Fatalf("second Sweep: %v", err)
	}
	if secondSweep.Examined != 1 || secondSweep.Evicted != 1 || secondSweep.BudgetLeft != 0 || secondSweep.Generation != 5 {
		t.Fatalf("second Sweep = %+v, want the second stale policy at generation 5", secondSweep)
	}
	if got := cache.DomainCount(); got != 0 {
		t.Fatalf("DomainCount() after the sweeps = %d, want 0", got)
	}
	first := fetchPolicy(t, cache, "three.example", impl.PolicyTesting, []string{"mx1.three.example"}, "v=STSv1; id=3")
	if first.Attempt != 1 {
		t.Fatalf("first Fetch attempt = %d, want 1", first.Attempt)
	}
	if err := cache.AbortFetch(first.TicketID); err != nil {
		t.Fatalf("AbortFetch: %v", err)
	}
	second := fetchPolicy(t, cache, "three.example", impl.PolicyTesting, []string{"mx1.three.example"}, "v=STSv1; id=4")
	if second.Attempt != 2 {
		t.Fatalf("second Fetch attempt = %d, want 2", second.Attempt)
	}
	if err := cache.AbortFetch(second.TicketID); err != nil {
		t.Fatalf("AbortFetch: %v", err)
	}
	if _, err := cache.Fetch("three.example", impl.PolicyTesting, []string{"mx1.three.example"}, "v=STSv1; id=5"); !errors.Is(err, impl.ErrFetchRetries) {
		t.Fatalf("Fetch beyond the retry budget = %v, want ErrFetchRetries", err)
	}
	stats := cache.Stats()
	if stats.Fetches != 2 || stats.Evictions != 2 || stats.Domains != 0 {
		t.Fatalf("Stats() = %+v, want two fetches and two evictions", stats)
	}
}

func TestSnapshotRoundTripKeepsPolicyState(t *testing.T) {
	cfg := testPolicyConfig()
	cache := impl.NewMTASTSPolicyCache(cfg)
	ticket := fetchPolicy(t, cache, "mail.example", impl.PolicyTesting, []string{"mx1.mail.example", "mx2.mail.example"}, "v=STSv1; id=11")
	commitPolicy(t, cache, ticket.TicketID)
	if err := cache.AdvanceRound(3); err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	data, err := cache.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewMTASTSPolicyCache(impl.MTASTSConfig{MaxDomains: 1, MaxAgeRounds: 1, FetchRetries: 1, EvictBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.CurrentRound(); got != 3 {
		t.Fatalf("CurrentRound() after restore = %d, want 3", got)
	}
	if got := fresh.Generation(); got != 3 {
		t.Fatalf("Generation() after restore = %d, want 3", got)
	}
	if got := fresh.DomainCount(); got != 1 {
		t.Fatalf("DomainCount() after restore = %d, want 1", got)
	}
	policy, ok := fresh.Policy("mail.example")
	if !ok || policy.Mode != impl.PolicyTesting || policy.Revision != 1 || policy.IssuedRound != 0 || policy.ExpiresRound != 16 || policy.State != impl.PolicyFresh {
		t.Fatalf("Policy after restore = %+v/%v, want the fresh testing policy at revision 1", policy, ok)
	}
	if len(policy.MXHosts) != 2 || policy.MXHosts[0] != "mx1.mail.example" || policy.PolicyText != "v=STSv1; id=11" {
		t.Fatalf("Policy after restore = %+v, want the exchangers and text carried over", policy)
	}
	verdict := evaluatePolicy(t, fresh, "mail.example", "mx9.mail.example")
	if !verdict.Allowed || verdict.Reason != impl.DeliveryTesting || verdict.PolicyRevision != 1 {
		t.Fatalf("Evaluate after restore = %+v, want the restored testing policy", verdict)
	}
	storePolicy(t, fresh, "other.example", impl.PolicyEnforce, []string{"mx1.other.example"}, "v=STSv1; id=12")
	stats := fresh.Stats()
	if stats.Domains != 2 || stats.Testing != 1 || stats.Enforce != 1 || stats.Queries != 1 || stats.Generation != 4 {
		t.Fatalf("Stats() after restore = %+v, want two domains and one query", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	cache := newPolicyCache(t, testPolicyConfig())
	storePolicy(t, cache, "mail.example", impl.PolicyEnforce, []string{"mx1.mail.example"}, "v=STSv1; id=1")
	evaluatePolicy(t, cache, "mail.example", "mx1.mail.example")
	good, err := cache.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-policy-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for index, payload := range payloads {
		if err := cache.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(payload), err)
		}
		policy, ok := cache.Policy("mail.example")
		if !ok || policy.Mode != impl.PolicyEnforce || policy.Revision != 1 || policy.PolicyText != "v=STSv1; id=1" {
			t.Fatalf("Policy after rejected payload %d = %+v/%v, want the live policy", index, policy, ok)
		}
		if got := cache.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", index, got)
		}
	}
	matched := evaluatePolicy(t, cache, "mail.example", "mx1.mail.example")
	if !matched.Allowed {
		t.Fatalf("Evaluate after the rejected payloads = %+v, want a match", matched)
	}
	removed, err := cache.Remove("mail.example")
	if err != nil || !removed {
		t.Fatalf("Remove(mail.example) = %v/%v, want a removal", removed, err)
	}
	if got := cache.DomainCount(); got != 0 {
		t.Fatalf("DomainCount() after the removal = %d, want 0", got)
	}
}

func TestParallelDomainsStoreAndEvaluate(t *testing.T) {
	cfg := testPolicyConfig()
	cache := impl.NewMTASTSPolicyCache(cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(position int) {
			defer wg.Done()
			domain := fmt.Sprintf("mail-%d.example", position)
			mxHost := fmt.Sprintf("mx1.mail-%d.example", position)
			if _, err := cache.Store(domain, impl.PolicyEnforce, []string{mxHost}, fmt.Sprintf("v=STSv1; id=%d", position)); err != nil {
				failures <- fmt.Errorf("Store(%s): %w", domain, err)
				return
			}
			verdict, err := cache.Evaluate(domain, mxHost)
			if err != nil {
				failures <- fmt.Errorf("Evaluate(%s): %w", domain, err)
				return
			}
			if !verdict.Allowed {
				failures <- fmt.Errorf("Evaluate(%s) = %+v, want a match", domain, verdict)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel domain: %v", err)
	}
	if got := cache.DomainCount(); got != 6 {
		t.Fatalf("DomainCount() = %d, want six independent domains", got)
	}
	for index := 0; index < 6; index++ {
		domain := fmt.Sprintf("mail-%d.example", index)
		mode, ok := cache.Mode(domain)
		if !ok || mode != impl.PolicyEnforce {
			t.Fatalf("Mode(%s) = %s/%v, want enforce", domain, mode, ok)
		}
	}
	stats := cache.Stats()
	if stats.Domains != 6 || stats.Enforce != 6 || stats.Queries != 6 || stats.Rejections != 0 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want six independent domains and queries", stats)
	}
}
