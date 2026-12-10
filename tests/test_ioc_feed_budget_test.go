package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-ioc-feed-budget"
)

func testFeedConfig() impl.FeedConfig {
	return impl.FeedConfig{
		MaxIndicators: 32,
		SourceCap:     8,
		TTLRounds:     16,
		SweepBudget:   4,
	}
}

func newIndicatorFeed(t *testing.T, cfg impl.FeedConfig) *impl.IndicatorFeed {
	t.Helper()
	return impl.NewIndicatorFeed(cfg)
}

func addIndicator(t *testing.T, feed *impl.IndicatorFeed, indicatorID, kind, value, source string) impl.Indicator {
	t.Helper()
	indicator, err := feed.Add(indicatorID, kind, value, source)
	if err != nil {
		t.Fatalf("Add(%s, %s, %s, %s): %v", indicatorID, kind, value, source, err)
	}
	return indicator
}

func TestNewIndicatorFeedStartsEmpty(t *testing.T) {
	cfg := testFeedConfig()
	feed := newIndicatorFeed(t, cfg)
	if got := feed.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := feed.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := feed.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0", got)
	}
	if got := feed.Round(); got != 1 {
		t.Fatalf("Round() = %d, want a fresh feed at round 1", got)
	}
	if got := feed.IndicatorCount(); got != 0 {
		t.Fatalf("IndicatorCount() = %d, want 0", got)
	}
	if got := feed.SourceCount(); got != 0 {
		t.Fatalf("SourceCount() = %d, want 0", got)
	}
	if got := feed.PendingTickets(); got != 0 {
		t.Fatalf("PendingTickets() = %d, want 0", got)
	}
	if got := feed.ExpiredCount(); got != 0 {
		t.Fatalf("ExpiredCount() = %d, want 0", got)
	}
	if _, ok := feed.Indicator("ioc-1"); ok {
		t.Fatal("Indicator(ioc-1) reported an indicator that was never injected")
	}
	if got := feed.Indicators(); len(got) != 0 {
		t.Fatalf("Indicators() = %+v, want none", got)
	}
	if got := feed.IndicatorsBySource("src-a"); len(got) != 0 {
		t.Fatalf("IndicatorsBySource(src-a) = %+v, want none", got)
	}
	if got := feed.IndicatorsByKind(impl.IndicatorDomain); len(got) != 0 {
		t.Fatalf("IndicatorsByKind(domain) = %+v, want none", got)
	}
	if _, ok := feed.IndicatorByValue("bad.example"); ok {
		t.Fatal("IndicatorByValue reported a value that was never injected")
	}
	if _, ok := feed.Ticket("ticket-1"); ok {
		t.Fatal("Ticket(ticket-1) reported a ticket that was never opened")
	}
	stats := feed.Stats()
	if stats.Indicators != 0 || stats.Sources != 0 || stats.Adds != 0 || stats.Round != 1 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty feed at round 1 and generation 1", stats)
	}
	addIndicator(t, feed, "ioc-1", impl.IndicatorDomain, "bad.example", "src-a")
}

func TestConfigureFeedBoundsAdvancesGeneration(t *testing.T) {
	cfg := testFeedConfig()
	feed := newIndicatorFeed(t, cfg)
	wider := cfg
	wider.MaxIndicators = 512
	wider.SourceCap = 16
	wider.TTLRounds = 32
	wider.SweepBudget = 8
	if err := feed.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := feed.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := feed.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := feed.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want the unchanged 0", got)
	}
	if got := feed.Round(); got != 1 {
		t.Fatalf("Round() = %d, want the unchanged 1", got)
	}
	stats := feed.Stats()
	if stats.Generation != 2 || stats.Indicators != 0 {
		t.Fatalf("Stats() = %+v, want generation 2 without indicators", stats)
	}
	addIndicator(t, feed, "ioc-1", impl.IndicatorDomain, "bad.example", "src-a")
}

func TestConfigureRejectsInvalidFeedBounds(t *testing.T) {
	cfg := testFeedConfig()
	feed := newIndicatorFeed(t, cfg)
	cases := []struct {
		name string
		cfg  impl.FeedConfig
	}{
		{"zero indicators", impl.FeedConfig{MaxIndicators: 0, SourceCap: 2, TTLRounds: 2, SweepBudget: 2}},
		{"negative sources", impl.FeedConfig{MaxIndicators: 2, SourceCap: -1, TTLRounds: 2, SweepBudget: 2}},
		{"zero ttl", impl.FeedConfig{MaxIndicators: 2, SourceCap: 2, TTLRounds: 0, SweepBudget: 2}},
		{"negative sweep", impl.FeedConfig{MaxIndicators: 2, SourceCap: 2, TTLRounds: 2, SweepBudget: -4}},
	}
	for _, testCase := range cases {
		if err := feed.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := feed.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := feed.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.TTLRounds = 24
	if err := feed.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := feed.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestAddIndicatorsBuildsMatchIndex(t *testing.T) {
	feed := newIndicatorFeed(t, testFeedConfig())
	first := addIndicator(t, feed, "ioc-1", impl.IndicatorDomain, "bad.example", "src-a")
	if first.IndicatorID != "ioc-1" || first.Kind != impl.IndicatorDomain || first.Value != "bad.example" || first.Source != "src-a" {
		t.Fatalf("Add(ioc-1) = %+v, want the injected indicator", first)
	}
	if first.AddedRound != 1 || first.Revision != 1 || first.Generation != 2 {
		t.Fatalf("Add(ioc-1) = %+v, want round 1 and revision 1", first)
	}
	second := addIndicator(t, feed, "ioc-2", impl.IndicatorIP, "192.0.2.7", "src-b")
	if second.Revision != 2 || second.Generation != 3 {
		t.Fatalf("Add(ioc-2) = %+v, want revision 2 at generation 3", second)
	}
	third, err := feed.AddAt("ioc-3", impl.IndicatorHash, "abc123", "src-a", feed.Generation())
	if err != nil {
		t.Fatalf("AddAt(ioc-3): %v", err)
	}
	if third.Revision != 3 || third.Generation != 4 || third.Source != "src-a" {
		t.Fatalf("AddAt(ioc-3) = %+v, want revision 3 at generation 4", third)
	}
	if got := feed.IndicatorCount(); got != 3 {
		t.Fatalf("IndicatorCount() = %d, want 3", got)
	}
	if got := feed.SourceCount(); got != 2 {
		t.Fatalf("SourceCount() = %d, want 2", got)
	}
	all := feed.Indicators()
	if len(all) != 3 || all[0].IndicatorID != "ioc-1" || all[1].IndicatorID != "ioc-2" || all[2].IndicatorID != "ioc-3" {
		t.Fatalf("Indicators() = %+v, want the three injected indicators in order", all)
	}
	if got := feed.IndicatorsBySource("src-a"); len(got) != 2 || got[0].IndicatorID != "ioc-1" || got[1].IndicatorID != "ioc-3" {
		t.Fatalf("IndicatorsBySource(src-a) = %+v, want ioc-1 and ioc-3", got)
	}
	if got := feed.IndicatorsByKind(impl.IndicatorDomain); len(got) != 1 || got[0].IndicatorID != "ioc-1" {
		t.Fatalf("IndicatorsByKind(domain) = %+v, want ioc-1", got)
	}
	stored, ok := feed.IndicatorByValue("bad.example")
	if !ok || stored.IndicatorID != "ioc-1" || stored.Kind != impl.IndicatorDomain {
		t.Fatalf("IndicatorByValue(bad.example) = %+v/%v, want ioc-1", stored, ok)
	}
	stats := feed.Stats()
	if stats.Indicators != 3 || stats.Sources != 2 || stats.Domains != 1 || stats.IPs != 1 || stats.Hashes != 1 || stats.Indexed != 3 {
		t.Fatalf("Stats() = %+v, want three indexed indicators across two sources", stats)
	}
}

func TestMatchFindsIndicatorsByValue(t *testing.T) {
	feed := newIndicatorFeed(t, testFeedConfig())
	addIndicator(t, feed, "ioc-1", impl.IndicatorDomain, "bad.example", "src-a")
	addIndicator(t, feed, "ioc-2", impl.IndicatorIP, "192.0.2.7", "src-b")
	hit, err := feed.Match("bad.example")
	if err != nil {
		t.Fatalf("Match(bad.example): %v", err)
	}
	if !hit.Matched || hit.Indicator.IndicatorID != "ioc-1" || hit.Compared != 1 || hit.Generation != 3 {
		t.Fatalf("Match(bad.example) = %+v, want a hit on ioc-1", hit)
	}
	miss, err := feed.Match("unknown.example")
	if err != nil {
		t.Fatalf("Match(unknown.example): %v", err)
	}
	if miss.Matched || miss.Compared != 0 || miss.Indicator.IndicatorID != "" {
		t.Fatalf("Match(unknown.example) = %+v, want a miss", miss)
	}
	observed, err := feed.MatchAt("192.0.2.7", feed.Generation())
	if err != nil {
		t.Fatalf("MatchAt(192.0.2.7): %v", err)
	}
	if !observed.Matched || observed.Indicator.IndicatorID != "ioc-2" || observed.Compared != 1 {
		t.Fatalf("MatchAt(192.0.2.7) = %+v, want a hit on ioc-2", observed)
	}
	stats := feed.Stats()
	if stats.Matches != 2 || stats.Misses != 1 || stats.Adds != 2 {
		t.Fatalf("Stats() = %+v, want two hits and one miss", stats)
	}
}

func TestTwoPhaseIndicatorAddCommitAndAbort(t *testing.T) {
	feed := newIndicatorFeed(t, testFeedConfig())
	ticket, err := feed.BeginAdd("ioc-1", impl.IndicatorDomain, "bad.example", "src-a")
	if err != nil {
		t.Fatalf("BeginAdd: %v", err)
	}
	if ticket.IndicatorID != "ioc-1" || ticket.Kind != impl.IndicatorDomain || ticket.Value != "bad.example" || ticket.Generation != 1 {
		t.Fatalf("BeginAdd = %+v, want ioc-1 at generation 1", ticket)
	}
	if got := feed.PendingTickets(); got != 1 {
		t.Fatalf("PendingTickets() = %d, want 1", got)
	}
	if got := feed.IndicatorCount(); got != 0 {
		t.Fatalf("IndicatorCount() after BeginAdd = %d, want 0", got)
	}
	if stored, ok := feed.Ticket(ticket.TicketID); !ok || stored.IndicatorID != "ioc-1" {
		t.Fatalf("Ticket(%s) = %+v/%v, want the open ticket", ticket.TicketID, stored, ok)
	}
	indicator, err := feed.CommitAdd(ticket.TicketID)
	if err != nil {
		t.Fatalf("CommitAdd: %v", err)
	}
	if indicator.IndicatorID != "ioc-1" || indicator.Revision != 1 || indicator.Generation != 2 {
		t.Fatalf("CommitAdd = %+v, want ioc-1 at revision 1", indicator)
	}
	if got := feed.PendingTickets(); got != 0 {
		t.Fatalf("PendingTickets() after commit = %d, want 0", got)
	}
	if _, ok := feed.Ticket(ticket.TicketID); ok {
		t.Fatal("Ticket reported a ticket that was already committed")
	}
	second, err := feed.BeginAdd("ioc-2", impl.IndicatorIP, "192.0.2.7", "src-b")
	if err != nil {
		t.Fatalf("BeginAdd(ioc-2): %v", err)
	}
	if err := feed.AbortAdd(second.TicketID); err != nil {
		t.Fatalf("AbortAdd: %v", err)
	}
	if got := feed.IndicatorCount(); got != 1 {
		t.Fatalf("IndicatorCount() after abort = %d, want the one committed indicator", got)
	}
	if _, ok := feed.Ticket(second.TicketID); ok {
		t.Fatal("Ticket reported an aborted ticket")
	}
	if _, err := feed.CommitAdd("ticket-unknown"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitAdd(unknown) = %v, want ErrTicketUnknown", err)
	}
	if err := feed.AbortAdd("ticket-unknown"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("AbortAdd(unknown) = %v, want ErrTicketUnknown", err)
	}
	stats := feed.Stats()
	if stats.Adds != 1 || stats.Rejected != 2 || stats.Indicators != 1 {
		t.Fatalf("Stats() = %+v, want one injection and two rejections", stats)
	}
}

func TestIndicatorsBySourceAndKind(t *testing.T) {
	feed := newIndicatorFeed(t, testFeedConfig())
	addIndicator(t, feed, "ioc-1", impl.IndicatorDomain, "a.example", "src-a")
	addIndicator(t, feed, "ioc-2", impl.IndicatorDomain, "b.example", "src-a")
	addIndicator(t, feed, "ioc-3", impl.IndicatorIP, "192.0.2.7", "src-b")
	if got := feed.IndicatorsBySource("src-a"); len(got) != 2 || got[0].IndicatorID != "ioc-1" || got[1].IndicatorID != "ioc-2" {
		t.Fatalf("IndicatorsBySource(src-a) = %+v, want ioc-1 and ioc-2", got)
	}
	if got := feed.IndicatorsBySource("src-z"); len(got) != 0 {
		t.Fatalf("IndicatorsBySource(src-z) = %+v, want none", got)
	}
	if got := feed.IndicatorsByKind(impl.IndicatorDomain); len(got) != 2 || got[0].IndicatorID != "ioc-1" || got[1].IndicatorID != "ioc-2" {
		t.Fatalf("IndicatorsByKind(domain) = %+v, want ioc-1 and ioc-2", got)
	}
	if got := feed.IndicatorsByKind(impl.IndicatorHash); len(got) != 0 {
		t.Fatalf("IndicatorsByKind(hash) = %+v, want none", got)
	}
	stats := feed.Stats()
	if stats.Indicators != 3 || stats.Sources != 2 || stats.Domains != 2 || stats.IPs != 1 {
		t.Fatalf("Stats() = %+v, want three indicators across two sources", stats)
	}
}

func TestAddRejectsInvalidDuplicateAndKind(t *testing.T) {
	feed := newIndicatorFeed(t, testFeedConfig())
	if _, err := feed.Add("", impl.IndicatorDomain, "bad.example", "src-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Add with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := feed.Add("ioc-1", "", "bad.example", "src-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Add with an empty kind = %v, want ErrInvalidArgument", err)
	}
	if _, err := feed.Add("ioc-1", impl.IndicatorDomain, "", "src-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Add with an empty value = %v, want ErrInvalidArgument", err)
	}
	if _, err := feed.Add("ioc-1", impl.IndicatorDomain, "bad.example", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Add with an empty source = %v, want ErrInvalidArgument", err)
	}
	if _, err := feed.Add("ioc-1", "cidr", "10.0.0.0/8", "src-a"); !errors.Is(err, impl.ErrKindUnknown) {
		t.Fatalf("Add with an unknown kind = %v, want ErrKindUnknown", err)
	}
	addIndicator(t, feed, "ioc-1", impl.IndicatorDomain, "bad.example", "src-a")
	if _, err := feed.Add("ioc-1", impl.IndicatorIP, "192.0.2.7", "src-b"); !errors.Is(err, impl.ErrIndicatorExists) {
		t.Fatalf("duplicate Add = %v, want ErrIndicatorExists", err)
	}
	if _, err := feed.Add("ioc-2", impl.IndicatorDomain, "bad.example", "src-b"); !errors.Is(err, impl.ErrValueDuplicate) {
		t.Fatalf("Add with a duplicate value = %v, want ErrValueDuplicate", err)
	}
	stats := feed.Stats()
	if stats.Rejected != 7 || stats.Indicators != 1 || stats.Adds != 1 {
		t.Fatalf("Stats() = %+v, want seven rejections and one injection", stats)
	}
}

func TestRemoveAndMatchRejectUnknownAndEmpty(t *testing.T) {
	feed := newIndicatorFeed(t, testFeedConfig())
	addIndicator(t, feed, "ioc-1", impl.IndicatorDomain, "bad.example", "src-a")
	if _, err := feed.Remove(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Remove with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := feed.Remove("ioc-x"); !errors.Is(err, impl.ErrIndicatorMissing) {
		t.Fatalf("Remove(ioc-x) = %v, want ErrIndicatorMissing", err)
	}
	if _, err := feed.Match(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Match with an empty value = %v, want ErrInvalidArgument", err)
	}
	miss, err := feed.Match("unknown.example")
	if err != nil {
		t.Fatalf("Match(unknown.example): %v", err)
	}
	if miss.Matched {
		t.Fatalf("Match(unknown.example) = %+v, want a miss", miss)
	}
	if _, ok := feed.IndicatorByValue("unknown.example"); ok {
		t.Fatal("IndicatorByValue reported a value that was never injected")
	}
	if got := feed.IndicatorsByKind("unknown-kind"); len(got) != 0 {
		t.Fatalf("IndicatorsByKind(unknown-kind) = %+v, want none", got)
	}
	stats := feed.Stats()
	if stats.Rejected != 3 || stats.Misses != 1 || stats.Indicators != 1 {
		t.Fatalf("Stats() = %+v, want three rejections and one miss", stats)
	}
}

func TestAddRejectsDuplicateValueAcrossKinds(t *testing.T) {
	feed := newIndicatorFeed(t, testFeedConfig())
	addIndicator(t, feed, "ioc-1", impl.IndicatorDomain, "bad.example", "src-a")
	if _, err := feed.Add("ioc-2", impl.IndicatorIP, "bad.example", "src-b"); !errors.Is(err, impl.ErrValueDuplicate) {
		t.Fatalf("Add with the same value under another kind = %v, want ErrValueDuplicate", err)
	}
	if _, err := feed.Add("ioc-3", "cidr", "10.0.0.0/8", "src-b"); !errors.Is(err, impl.ErrKindUnknown) {
		t.Fatalf("Add with an unsupported kind = %v, want ErrKindUnknown", err)
	}
	if got := feed.IndicatorCount(); got != 1 {
		t.Fatalf("IndicatorCount() = %d, want 1", got)
	}
	stats := feed.Stats()
	if stats.Rejected != 2 || stats.Adds != 1 || stats.Indicators != 1 {
		t.Fatalf("Stats() = %+v, want two rejections and one injection", stats)
	}
}

func TestIndicatorCapRejectsExtraInjection(t *testing.T) {
	cfg := testFeedConfig()
	cfg.MaxIndicators = 8
	cfg.SourceCap = 8
	feed := newIndicatorFeed(t, cfg)
	for i := 0; i < 8; i++ {
		addIndicator(t, feed, fmt.Sprintf("ioc-%02d", i), impl.IndicatorDomain, fmt.Sprintf("val-%02d.example", i), fmt.Sprintf("src-%02d", i))
	}
	if _, err := feed.Add("ioc-08", impl.IndicatorDomain, "val-08.example", "src-00"); !errors.Is(err, impl.ErrIndicatorLimit) {
		t.Fatalf("Add beyond the indicator cap = %v, want ErrIndicatorLimit", err)
	}
	if got := feed.IndicatorCount(); got != 8 {
		t.Fatalf("IndicatorCount() = %d, want 8", got)
	}
	if _, err := feed.Remove("ioc-03"); err != nil {
		t.Fatalf("Remove(ioc-03): %v", err)
	}
	addIndicator(t, feed, "ioc-08", impl.IndicatorDomain, "val-08.example", "src-08")
	if got := feed.IndicatorCount(); got != 8 {
		t.Fatalf("IndicatorCount() after freeing a slot = %d, want 8", got)
	}
	if stored, ok := feed.Indicator("ioc-08"); !ok || stored.Source != "src-08" {
		t.Fatalf("Indicator(ioc-08) = %+v/%v, want the replacement indicator", stored, ok)
	}
	stats := feed.Stats()
	if stats.Adds != 9 || stats.Removals != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want nine injections and one removal", stats)
	}
}

func TestSourceCapAndSweepBudget(t *testing.T) {
	cfg := testFeedConfig()
	cfg.MaxIndicators = 16
	cfg.SourceCap = 2
	cfg.TTLRounds = 4
	cfg.SweepBudget = 2
	feed := newIndicatorFeed(t, cfg)
	addIndicator(t, feed, "ioc-1", impl.IndicatorDomain, "a.example", "src-a")
	addIndicator(t, feed, "ioc-2", impl.IndicatorIP, "192.0.2.7", "src-b")
	if _, err := feed.Add("ioc-3", impl.IndicatorHash, "abc123", "src-c"); !errors.Is(err, impl.ErrSourceLimit) {
		t.Fatalf("Add from a third source = %v, want ErrSourceLimit", err)
	}
	addIndicator(t, feed, "ioc-4", impl.IndicatorDomain, "b.example", "src-a")
	addIndicator(t, feed, "ioc-5", impl.IndicatorIP, "192.0.2.8", "src-b")
	addIndicator(t, feed, "ioc-6", impl.IndicatorHash, "def456", "src-a")
	for i := 0; i < 4; i++ {
		if _, err := feed.AdvanceRound(); err != nil {
			t.Fatalf("AdvanceRound %d: %v", i, err)
		}
	}
	if got := feed.Round(); got != 5 {
		t.Fatalf("Round() = %d, want 5", got)
	}
	if got := feed.ExpiredCount(); got != 5 {
		t.Fatalf("ExpiredCount() = %d, want 5", got)
	}
	first, err := feed.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if first.Examined != 2 || first.Removed != 2 || first.BudgetLeft != 0 || first.Round != 5 {
		t.Fatalf("Sweep = %+v, want two removed within the budget", first)
	}
	second, err := feed.Sweep()
	if err != nil {
		t.Fatalf("second Sweep: %v", err)
	}
	if second.Examined != 2 || second.Removed != 2 || second.BudgetLeft != 0 {
		t.Fatalf("second Sweep = %+v, want two more removed", second)
	}
	third, err := feed.Sweep()
	if err != nil {
		t.Fatalf("third Sweep: %v", err)
	}
	if third.Examined != 1 || third.Removed != 1 || third.BudgetLeft != 1 {
		t.Fatalf("third Sweep = %+v, want the last expired indicator removed", third)
	}
	fourth, err := feed.Sweep()
	if err != nil {
		t.Fatalf("fourth Sweep: %v", err)
	}
	if fourth.Examined != 0 || fourth.Removed != 0 || fourth.BudgetLeft != cfg.SweepBudget {
		t.Fatalf("fourth Sweep = %+v, want no work left", fourth)
	}
	if got := feed.IndicatorCount(); got != 0 {
		t.Fatalf("IndicatorCount() = %d, want no expired indicators left", got)
	}
	if got := feed.SourceCount(); got != 0 {
		t.Fatalf("SourceCount() = %d, want the source index emptied", got)
	}
	stats := feed.Stats()
	if stats.Sweeps != 4 || stats.Removals != 5 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want five removals over four passes", stats)
	}
}

func TestSnapshotRoundTripKeepsIndicatorsAndIndex(t *testing.T) {
	cfg := testFeedConfig()
	cfg.MaxIndicators = 32
	cfg.SourceCap = 8
	cfg.TTLRounds = 16
	cfg.SweepBudget = 4
	feed := newIndicatorFeed(t, cfg)
	addIndicator(t, feed, "ioc-1", impl.IndicatorDomain, "bad.example", "src-a")
	addIndicator(t, feed, "ioc-2", impl.IndicatorIP, "192.0.2.7", "src-b")
	addIndicator(t, feed, "ioc-3", impl.IndicatorHash, "abc123", "src-a")
	if _, err := feed.Match("bad.example"); err != nil {
		t.Fatalf("Match: %v", err)
	}
	if _, err := feed.AdvanceRound(); err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	data, err := feed.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewIndicatorFeed(impl.FeedConfig{
		MaxIndicators: 4,
		SourceCap:     8,
		TTLRounds:     1,
		SweepBudget:   1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 5 {
		t.Fatalf("Generation() after restore = %d, want 5", got)
	}
	if got := fresh.Revision(); got != 3 {
		t.Fatalf("Revision() after restore = %d, want 3", got)
	}
	if got := fresh.Round(); got != 2 {
		t.Fatalf("Round() after restore = %d, want 2", got)
	}
	if got := fresh.IndicatorCount(); got != 3 {
		t.Fatalf("IndicatorCount() after restore = %d, want 3", got)
	}
	first, ok := fresh.Indicator("ioc-1")
	if !ok || first.Value != "bad.example" || first.Source != "src-a" || first.AddedRound != 1 || first.Revision != 1 {
		t.Fatalf("Indicator(ioc-1) after restore = %+v/%v, want the original indicator", first, ok)
	}
	second, ok := fresh.Indicator("ioc-2")
	if !ok || second.Kind != impl.IndicatorIP || second.Value != "192.0.2.7" || second.Revision != 2 {
		t.Fatalf("Indicator(ioc-2) after restore = %+v/%v, want the ip indicator", second, ok)
	}
	stored, ok := fresh.IndicatorByValue("bad.example")
	if !ok || stored.IndicatorID != "ioc-1" {
		t.Fatalf("IndicatorByValue(bad.example) after restore = %+v/%v, want ioc-1", stored, ok)
	}
	if got := fresh.IndicatorsBySource("src-a"); len(got) != 2 || got[0].IndicatorID != "ioc-1" || got[1].IndicatorID != "ioc-3" {
		t.Fatalf("IndicatorsBySource(src-a) after restore = %+v, want ioc-1 and ioc-3", got)
	}
	hit, err := fresh.Match("bad.example")
	if err != nil {
		t.Fatalf("Match after restore: %v", err)
	}
	if !hit.Matched || hit.Indicator.IndicatorID != "ioc-1" || hit.Compared != 1 {
		t.Fatalf("Match after restore = %+v, want a hit on ioc-1", hit)
	}
	next := addIndicator(t, fresh, "ioc-4", impl.IndicatorDomain, "new.example", "src-c")
	if next.Revision != 4 || next.Generation != 6 {
		t.Fatalf("Add after restore = %+v, want revision 4 at generation 6", next)
	}
	stats := fresh.Stats()
	if stats.Indicators != 4 || stats.Sources != 3 || stats.Adds != 4 || stats.Matches != 2 {
		t.Fatalf("Stats() after restore = %+v, want four indicators and two hits", stats)
	}
}

func TestRestoreRejectsUnreadableFeedPayload(t *testing.T) {
	feed := newIndicatorFeed(t, testFeedConfig())
	addIndicator(t, feed, "ioc-1", impl.IndicatorDomain, "bad.example", "src-a")
	good, err := feed.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-an-indicator-feed-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := feed.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := feed.IndicatorCount(); got != 1 {
			t.Fatalf("IndicatorCount() after rejected payload %d = %d, want 1", i, got)
		}
		stored, ok := feed.Indicator("ioc-1")
		if !ok || stored.Value != "bad.example" || stored.Source != "src-a" {
			t.Fatalf("Indicator(ioc-1) after rejected payload %d = %+v/%v, want the live indicator", i, stored, ok)
		}
		if got := feed.Revision(); got != 1 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 1", i, got)
		}
		if got := feed.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
	}
	addIndicator(t, feed, "ioc-2", impl.IndicatorIP, "192.0.2.7", "src-b")
	if got := feed.IndicatorCount(); got != 2 {
		t.Fatalf("IndicatorCount() after the rejected payloads = %d, want 2", got)
	}
	stats := feed.Stats()
	if stats.Adds != 2 || stats.Rejected != 0 || stats.Indicators != 2 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live feed untouched", stats)
	}
}

func TestParallelIndicatorsUseDistinctValues(t *testing.T) {
	cfg := testFeedConfig()
	cfg.MaxIndicators = 16
	cfg.SourceCap = 8
	feed := newIndicatorFeed(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			indicatorID := fmt.Sprintf("ioc-%d", index)
			value := fmt.Sprintf("value-%d.example", index)
			source := fmt.Sprintf("src-%d", index)
			if _, err := feed.Add(indicatorID, impl.IndicatorDomain, value, source); err != nil {
				failures <- fmt.Errorf("Add(%s): %w", indicatorID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel injection: %v", err)
	}
	for i := 0; i < 6; i++ {
		indicatorID := fmt.Sprintf("ioc-%d", i)
		stored, ok := feed.Indicator(indicatorID)
		if !ok || stored.Value != fmt.Sprintf("value-%d.example", i) || stored.Source != fmt.Sprintf("src-%d", i) {
			t.Fatalf("Indicator(%s) = %+v/%v, want its own value and source", indicatorID, stored, ok)
		}
	}
	if got := feed.IndicatorCount(); got != 6 {
		t.Fatalf("IndicatorCount() = %d, want 6", got)
	}
	if got := feed.SourceCount(); got != 6 {
		t.Fatalf("SourceCount() = %d, want 6", got)
	}
	if got := feed.Revision(); got != 6 {
		t.Fatalf("Revision() = %d, want 6", got)
	}
	stats := feed.Stats()
	if stats.Adds != 6 || stats.Rejected != 0 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want six independent injections", stats)
	}
}
