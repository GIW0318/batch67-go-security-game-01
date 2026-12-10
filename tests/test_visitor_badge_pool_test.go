package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-visitor-badge-pool"
)

func testPoolConfig() impl.PoolConfig {
	return impl.PoolConfig{
		MaxBadges:   64,
		VisitRounds: 8,
		HostCap:     16,
		SealBudget:  4,
	}
}

func newBadgePool(t *testing.T, cfg impl.PoolConfig) *impl.VisitorBadgePool {
	t.Helper()
	return impl.NewVisitorBadgePool(cfg)
}

func registerVisitor(t *testing.T, pool *impl.VisitorBadgePool, visitorID, hostID string) impl.Visitor {
	t.Helper()
	visitor, err := pool.RegisterVisitor(visitorID, hostID)
	if err != nil {
		t.Fatalf("RegisterVisitor(%s, %s): %v", visitorID, hostID, err)
	}
	return visitor
}

func checkoutBadge(t *testing.T, pool *impl.VisitorBadgePool, visitorID, badgeID string) impl.VisitorBadge {
	t.Helper()
	badge, err := pool.Checkout(visitorID, badgeID)
	if err != nil {
		t.Fatalf("Checkout(%s, %s): %v", visitorID, badgeID, err)
	}
	return badge
}

func TestNewBadgePoolStartsEmpty(t *testing.T) {
	cfg := testPoolConfig()
	pool := newBadgePool(t, cfg)
	if got := pool.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := pool.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := pool.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0", got)
	}
	if got := pool.Round(); got != 1 {
		t.Fatalf("Round() = %d, want a fresh pool at round 1", got)
	}
	if got := pool.BadgeCount(); got != 0 {
		t.Fatalf("BadgeCount() = %d, want 0", got)
	}
	if got := pool.VisitorCount(); got != 0 {
		t.Fatalf("VisitorCount() = %d, want 0", got)
	}
	if got := pool.ActiveVisitors(); got != 0 {
		t.Fatalf("ActiveVisitors() = %d, want 0", got)
	}
	if got := pool.CheckedOutCount(); got != 0 {
		t.Fatalf("CheckedOutCount() = %d, want 0", got)
	}
	if got := pool.AvailableCount(); got != 0 {
		t.Fatalf("AvailableCount() = %d, want 0", got)
	}
	if got := pool.PendingTickets(); got != 0 {
		t.Fatalf("PendingTickets() = %d, want 0", got)
	}
	if _, ok := pool.Badge("badge-1"); ok {
		t.Fatal("Badge(badge-1) reported a badge that was never issued")
	}
	if got := pool.Badges(); len(got) != 0 {
		t.Fatalf("Badges() = %+v, want none", got)
	}
	if _, ok := pool.Visitor("visitor-1"); ok {
		t.Fatal("Visitor(visitor-1) reported a visitor that was never registered")
	}
	if got := pool.Visitors(); len(got) != 0 {
		t.Fatalf("Visitors() = %+v, want none", got)
	}
	if got := pool.BadgesFor("visitor-1"); len(got) != 0 {
		t.Fatalf("BadgesFor(visitor-1) = %+v, want none", got)
	}
	if _, ok := pool.Holder("badge-1"); ok {
		t.Fatal("Holder(badge-1) reported a holder for a badge that was never issued")
	}
	if got := pool.HostBadges("host-a"); len(got) != 0 {
		t.Fatalf("HostBadges(host-a) = %+v, want none", got)
	}
	if _, ok := pool.Ticket("ticket-1"); ok {
		t.Fatal("Ticket(ticket-1) reported a ticket that was never opened")
	}
	stats := pool.Stats()
	if stats.Badges != 0 || stats.Visitors != 0 || stats.Checkouts != 0 || stats.Round != 1 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty pool at round 1 and generation 1", stats)
	}
	registerVisitor(t, pool, "visitor-1", "host-a")
}

func TestConfigurePoolBoundsAdvancesGeneration(t *testing.T) {
	cfg := testPoolConfig()
	pool := newBadgePool(t, cfg)
	wider := cfg
	wider.MaxBadges = 96
	wider.VisitRounds = 12
	wider.HostCap = 24
	wider.SealBudget = 8
	if err := pool.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := pool.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := pool.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := pool.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want the unchanged 0", got)
	}
	if got := pool.Round(); got != 1 {
		t.Fatalf("Round() = %d, want the unchanged 1", got)
	}
	stats := pool.Stats()
	if stats.Generation != 2 || stats.Badges != 0 {
		t.Fatalf("Stats() = %+v, want generation 2 without badges", stats)
	}
	registerVisitor(t, pool, "visitor-1", "host-a")
}

func TestConfigureRejectsInvalidPoolBounds(t *testing.T) {
	cfg := testPoolConfig()
	pool := newBadgePool(t, cfg)
	cases := []struct {
		name string
		cfg  impl.PoolConfig
	}{
		{"zero badges", impl.PoolConfig{MaxBadges: 0, VisitRounds: 2, HostCap: 2, SealBudget: 2}},
		{"negative rounds", impl.PoolConfig{MaxBadges: 2, VisitRounds: -1, HostCap: 2, SealBudget: 2}},
		{"zero hosts", impl.PoolConfig{MaxBadges: 2, VisitRounds: 2, HostCap: 0, SealBudget: 2}},
		{"negative seal", impl.PoolConfig{MaxBadges: 2, VisitRounds: 2, HostCap: 2, SealBudget: -2}},
	}
	for _, testCase := range cases {
		if err := pool.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := pool.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := pool.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.HostCap = 32
	if err := pool.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := pool.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestRegisterVisitorAndCheckoutBadge(t *testing.T) {
	cfg := testPoolConfig()
	cfg.MaxBadges = 12
	cfg.HostCap = 4
	pool := newBadgePool(t, cfg)
	alice := registerVisitor(t, pool, "visitor-1", "host-a")
	if alice.VisitorID != "visitor-1" || alice.HostID != "host-a" || alice.State != impl.VisitorActive || alice.Round != 1 || alice.Generation != 2 {
		t.Fatalf("RegisterVisitor = %+v, want an active visitor at round 1", alice)
	}
	bob := registerVisitor(t, pool, "visitor-2", "host-a")
	if bob.Generation != 3 {
		t.Fatalf("RegisterVisitor(visitor-2) = %+v, want generation 3", bob)
	}
	badge := checkoutBadge(t, pool, "visitor-1", "badge-1")
	if badge.BadgeID != "badge-1" || badge.VisitorID != "visitor-1" || badge.HostID != "host-a" {
		t.Fatalf("Checkout = %+v, want badge-1 held by visitor-1", badge)
	}
	if badge.State != impl.BadgeIssued || badge.IssuedRound != 1 || badge.Revision != 1 || badge.Generation != 4 {
		t.Fatalf("Checkout = %+v, want a checked-out badge at round 1 and revision 1", badge)
	}
	if got := pool.BadgeCount(); got != 1 {
		t.Fatalf("BadgeCount() = %d, want 1", got)
	}
	if got := pool.VisitorCount(); got != 2 {
		t.Fatalf("VisitorCount() = %d, want 2", got)
	}
	if got := pool.ActiveVisitors(); got != 2 {
		t.Fatalf("ActiveVisitors() = %d, want 2", got)
	}
	if got := pool.CheckedOutCount(); got != 1 {
		t.Fatalf("CheckedOutCount() = %d, want 1", got)
	}
	if got := pool.AvailableCount(); got != 0 {
		t.Fatalf("AvailableCount() = %d, want 0", got)
	}
	if holder, ok := pool.Holder("badge-1"); !ok || holder != "visitor-1" {
		t.Fatalf("Holder(badge-1) = %q/%v, want visitor-1", holder, ok)
	}
	if got := pool.BadgesFor("visitor-1"); len(got) != 1 || got[0].BadgeID != "badge-1" {
		t.Fatalf("BadgesFor(visitor-1) = %+v, want badge-1", got)
	}
	if got := pool.HostBadges("host-a"); len(got) != 1 || got[0].BadgeID != "badge-1" {
		t.Fatalf("HostBadges(host-a) = %+v, want badge-1", got)
	}
	stats := pool.Stats()
	if stats.Badges != 1 || stats.Visitors != 2 || stats.CheckedOut != 1 || stats.Checkouts != 1 {
		t.Fatalf("Stats() = %+v, want one checked-out badge and two visitors", stats)
	}
}

func TestReturnBadgeMakesItAvailable(t *testing.T) {
	pool := newBadgePool(t, testPoolConfig())
	registerVisitor(t, pool, "visitor-1", "host-a")
	checkoutBadge(t, pool, "visitor-1", "badge-1")
	returned, err := pool.Return("visitor-1", "badge-1")
	if err != nil {
		t.Fatalf("Return: %v", err)
	}
	if returned.State != impl.BadgeAvailable || returned.VisitorID != "" || returned.HostID != "" {
		t.Fatalf("Return = %+v, want an available badge with no holder", returned)
	}
	if returned.Revision != 2 || returned.Generation != 4 {
		t.Fatalf("Return = %+v, want revision 2 at generation 4", returned)
	}
	if _, ok := pool.Holder("badge-1"); ok {
		t.Fatal("Holder reported a holder after the badge was returned")
	}
	if got := pool.CheckedOutCount(); got != 0 {
		t.Fatalf("CheckedOutCount() = %d, want 0", got)
	}
	if got := pool.AvailableCount(); got != 1 {
		t.Fatalf("AvailableCount() = %d, want 1", got)
	}
	stored, ok := pool.Badge("badge-1")
	if !ok || stored.State != impl.BadgeAvailable || stored.VisitorID != "" {
		t.Fatalf("Badge(badge-1) = %+v/%v, want the available badge", stored, ok)
	}
	stats := pool.Stats()
	if stats.Returns != 1 || stats.Checkouts != 1 || stats.CheckedOut != 0 || stats.Available != 1 {
		t.Fatalf("Stats() = %+v, want one return and one available badge", stats)
	}
}

func TestTwoPhaseCheckoutCommitAndAbort(t *testing.T) {
	pool := newBadgePool(t, testPoolConfig())
	registerVisitor(t, pool, "visitor-1", "host-a")
	ticket, err := pool.BeginCheckout("visitor-1", "badge-1")
	if err != nil {
		t.Fatalf("BeginCheckout: %v", err)
	}
	if ticket.VisitorID != "visitor-1" || ticket.BadgeID != "badge-1" || ticket.Generation != 2 {
		t.Fatalf("BeginCheckout = %+v, want visitor-1 and badge-1 at generation 2", ticket)
	}
	if got := pool.PendingTickets(); got != 1 {
		t.Fatalf("PendingTickets() = %d, want 1", got)
	}
	if got := pool.BadgeCount(); got != 0 {
		t.Fatalf("BadgeCount() after BeginCheckout = %d, want 0", got)
	}
	if stored, ok := pool.Ticket(ticket.TicketID); !ok || stored.BadgeID != "badge-1" {
		t.Fatalf("Ticket(%s) = %+v/%v, want the open ticket", ticket.TicketID, stored, ok)
	}
	badge, err := pool.CommitCheckout(ticket.TicketID)
	if err != nil {
		t.Fatalf("CommitCheckout: %v", err)
	}
	if badge.BadgeID != "badge-1" || badge.Revision != 1 || badge.Generation != 3 {
		t.Fatalf("CommitCheckout = %+v, want badge-1 at revision 1", badge)
	}
	if got := pool.PendingTickets(); got != 0 {
		t.Fatalf("PendingTickets() after commit = %d, want 0", got)
	}
	if _, ok := pool.Ticket(ticket.TicketID); ok {
		t.Fatal("Ticket reported a ticket that was already committed")
	}
	registerVisitor(t, pool, "visitor-2", "host-b")
	second, err := pool.BeginCheckout("visitor-2", "badge-2")
	if err != nil {
		t.Fatalf("BeginCheckout(visitor-2): %v", err)
	}
	if err := pool.AbortCheckout(second.TicketID); err != nil {
		t.Fatalf("AbortCheckout: %v", err)
	}
	if got := pool.BadgeCount(); got != 1 {
		t.Fatalf("BadgeCount() after abort = %d, want the one committed badge", got)
	}
	if _, ok := pool.Ticket(second.TicketID); ok {
		t.Fatal("Ticket reported an aborted ticket")
	}
	if _, err := pool.CommitCheckout("ticket-unknown"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitCheckout(unknown) = %v, want ErrTicketUnknown", err)
	}
	if err := pool.AbortCheckout("ticket-unknown"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("AbortCheckout(unknown) = %v, want ErrTicketUnknown", err)
	}
	stats := pool.Stats()
	if stats.Checkouts != 1 || stats.Rejected != 2 || stats.Badges != 1 {
		t.Fatalf("Stats() = %+v, want one checkout and two rejections", stats)
	}
}

func TestRetireVisitorReturnsBadges(t *testing.T) {
	pool := newBadgePool(t, testPoolConfig())
	registerVisitor(t, pool, "visitor-1", "host-a")
	registerVisitor(t, pool, "visitor-2", "host-b")
	checkoutBadge(t, pool, "visitor-1", "badge-1")
	checkoutBadge(t, pool, "visitor-2", "badge-2")
	report, err := pool.RetireVisitor("visitor-1")
	if err != nil {
		t.Fatalf("RetireVisitor: %v", err)
	}
	if report.VisitorID != "visitor-1" || report.Badges != 1 || report.Revision != 3 || report.Generation != 6 {
		t.Fatalf("RetireVisitor = %+v, want one badge returned at revision 3", report)
	}
	visitor, ok := pool.Visitor("visitor-1")
	if !ok || visitor.State != impl.VisitorClosed || visitor.HostID != "host-a" {
		t.Fatalf("Visitor(visitor-1) = %+v/%v, want a closed visitor", visitor, ok)
	}
	returned, ok := pool.Badge("badge-1")
	if !ok || returned.State != impl.BadgeAvailable || returned.VisitorID != "" {
		t.Fatalf("Badge(badge-1) = %+v/%v, want an available badge", returned, ok)
	}
	if holder, ok := pool.Holder("badge-2"); !ok || holder != "visitor-2" {
		t.Fatalf("Holder(badge-2) = %q/%v, want visitor-2", holder, ok)
	}
	if got := pool.ActiveVisitors(); got != 1 {
		t.Fatalf("ActiveVisitors() = %d, want 1", got)
	}
	if got := pool.CheckedOutCount(); got != 1 {
		t.Fatalf("CheckedOutCount() = %d, want 1", got)
	}
	if got := pool.AvailableCount(); got != 1 {
		t.Fatalf("AvailableCount() = %d, want 1", got)
	}
	stats := pool.Stats()
	if stats.Retires != 1 || stats.Checkouts != 2 || stats.CheckedOut != 1 || stats.ActiveVisitors != 1 {
		t.Fatalf("Stats() = %+v, want one retirement and one remaining checkout", stats)
	}
}

func TestRegisterRejectsDuplicateAndInvalid(t *testing.T) {
	pool := newBadgePool(t, testPoolConfig())
	if _, err := pool.RegisterVisitor("", "host-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterVisitor with an empty visitor = %v, want ErrInvalidArgument", err)
	}
	if _, err := pool.RegisterVisitor("visitor-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterVisitor with an empty host = %v, want ErrInvalidArgument", err)
	}
	registerVisitor(t, pool, "visitor-1", "host-a")
	if _, err := pool.RegisterVisitor("visitor-1", "host-b"); !errors.Is(err, impl.ErrVisitorExists) {
		t.Fatalf("duplicate RegisterVisitor = %v, want ErrVisitorExists", err)
	}
	stats := pool.Stats()
	if stats.Rejected != 3 || stats.Visitors != 1 || stats.ActiveVisitors != 1 {
		t.Fatalf("Stats() = %+v, want three rejections and one visitor", stats)
	}
}

func TestCheckoutRejectsInvalidUnknownAndBusy(t *testing.T) {
	pool := newBadgePool(t, testPoolConfig())
	registerVisitor(t, pool, "visitor-1", "host-a")
	registerVisitor(t, pool, "visitor-2", "host-b")
	if _, err := pool.Checkout("", "badge-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Checkout with an empty visitor = %v, want ErrInvalidArgument", err)
	}
	if _, err := pool.Checkout("visitor-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Checkout with an empty badge = %v, want ErrInvalidArgument", err)
	}
	if _, err := pool.Checkout("visitor-x", "badge-1"); !errors.Is(err, impl.ErrVisitorUnknown) {
		t.Fatalf("Checkout for an unknown visitor = %v, want ErrVisitorUnknown", err)
	}
	checkoutBadge(t, pool, "visitor-1", "badge-1")
	if _, err := pool.Checkout("visitor-1", "badge-2"); !errors.Is(err, impl.ErrVisitorHolding) {
		t.Fatalf("Checkout while holding a badge = %v, want ErrVisitorHolding", err)
	}
	if _, err := pool.Checkout("visitor-2", "badge-1"); !errors.Is(err, impl.ErrBadgeCheckedOut) {
		t.Fatalf("Checkout of a held badge = %v, want ErrBadgeCheckedOut", err)
	}
	stats := pool.Stats()
	if stats.Rejected != 5 || stats.Checkouts != 1 || stats.Badges != 1 {
		t.Fatalf("Stats() = %+v, want five rejections and one checkout", stats)
	}
}

func TestReturnRejectsUnknownAndWrongVisitor(t *testing.T) {
	pool := newBadgePool(t, testPoolConfig())
	registerVisitor(t, pool, "visitor-1", "host-a")
	registerVisitor(t, pool, "visitor-2", "host-b")
	checkoutBadge(t, pool, "visitor-1", "badge-1")
	if _, err := pool.Return("", "badge-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Return with an empty visitor = %v, want ErrInvalidArgument", err)
	}
	if _, err := pool.Return("visitor-x", "badge-1"); !errors.Is(err, impl.ErrVisitorUnknown) {
		t.Fatalf("Return for an unknown visitor = %v, want ErrVisitorUnknown", err)
	}
	if _, err := pool.Return("visitor-2", "badge-1"); !errors.Is(err, impl.ErrBadgeNotHeld) {
		t.Fatalf("Return by the wrong visitor = %v, want ErrBadgeNotHeld", err)
	}
	if _, err := pool.Return("visitor-1", "badge-2"); !errors.Is(err, impl.ErrBadgeUnknown) {
		t.Fatalf("Return of an unknown badge = %v, want ErrBadgeUnknown", err)
	}
	stored, ok := pool.Badge("badge-1")
	if !ok || stored.State != impl.BadgeIssued || stored.VisitorID != "visitor-1" {
		t.Fatalf("Badge(badge-1) = %+v/%v, want it still held by visitor-1", stored, ok)
	}
	stats := pool.Stats()
	if stats.Rejected != 4 || stats.Returns != 0 || stats.CheckedOut != 1 {
		t.Fatalf("Stats() = %+v, want four rejections and the checkout intact", stats)
	}
}

func TestBadgeCapAndHostCapEnforced(t *testing.T) {
	cfg := testPoolConfig()
	cfg.MaxBadges = 8
	cfg.HostCap = 2
	pool := newBadgePool(t, cfg)
	registerVisitor(t, pool, "visitor-1", "host-a")
	registerVisitor(t, pool, "visitor-2", "host-a")
	if _, err := pool.RegisterVisitor("visitor-3", "host-a"); !errors.Is(err, impl.ErrHostLimit) {
		t.Fatalf("RegisterVisitor beyond the host cap = %v, want ErrHostLimit", err)
	}
	registerVisitor(t, pool, "visitor-3", "host-b")
	registerVisitor(t, pool, "visitor-4", "host-b")
	registerVisitor(t, pool, "visitor-5", "host-c")
	registerVisitor(t, pool, "visitor-6", "host-c")
	registerVisitor(t, pool, "visitor-7", "host-d")
	registerVisitor(t, pool, "visitor-8", "host-d")
	for i := 1; i <= 8; i++ {
		checkoutBadge(t, pool, fmt.Sprintf("visitor-%d", i), fmt.Sprintf("badge-%02d", i))
	}
	registerVisitor(t, pool, "visitor-9", "host-e")
	if _, err := pool.Checkout("visitor-9", "badge-09"); !errors.Is(err, impl.ErrBadgeLimit) {
		t.Fatalf("Checkout beyond the badge cap = %v, want ErrBadgeLimit", err)
	}
	if got := pool.BadgeCount(); got != 8 {
		t.Fatalf("BadgeCount() = %d, want 8", got)
	}
	if got := pool.CheckedOutCount(); got != 8 {
		t.Fatalf("CheckedOutCount() = %d, want 8", got)
	}
	stats := pool.Stats()
	if stats.ActiveVisitors != 9 || stats.Checkouts != 8 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want eight checkouts and two rejections", stats)
	}
}

func TestSealStaysWithinBudget(t *testing.T) {
	cfg := testPoolConfig()
	cfg.MaxBadges = 16
	cfg.VisitRounds = 4
	cfg.HostCap = 8
	cfg.SealBudget = 2
	pool := newBadgePool(t, cfg)
	for i := 1; i <= 5; i++ {
		registerVisitor(t, pool, fmt.Sprintf("visitor-%d", i), fmt.Sprintf("host-%d", i))
		checkoutBadge(t, pool, fmt.Sprintf("visitor-%d", i), fmt.Sprintf("badge-%d", i))
	}
	for i := 0; i < 4; i++ {
		if _, err := pool.AdvanceRound(); err != nil {
			t.Fatalf("AdvanceRound %d: %v", i, err)
		}
	}
	first, err := pool.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if first.Examined != 2 || first.Closed != 2 || first.Returned != 2 || first.BudgetLeft != 0 || first.Round != 5 {
		t.Fatalf("Seal = %+v, want two visits closed within the budget", first)
	}
	second, err := pool.Seal()
	if err != nil {
		t.Fatalf("second Seal: %v", err)
	}
	if second.Examined != 2 || second.Closed != 2 || second.Returned != 2 || second.BudgetLeft != 0 {
		t.Fatalf("second Seal = %+v, want two more visits closed", second)
	}
	third, err := pool.Seal()
	if err != nil {
		t.Fatalf("third Seal: %v", err)
	}
	if third.Examined != 1 || third.Closed != 1 || third.Returned != 1 || third.BudgetLeft != 1 {
		t.Fatalf("third Seal = %+v, want the last visit closed", third)
	}
	fourth, err := pool.Seal()
	if err != nil {
		t.Fatalf("fourth Seal: %v", err)
	}
	if fourth.Examined != 0 || fourth.Closed != 0 || fourth.Returned != 0 || fourth.BudgetLeft != cfg.SealBudget {
		t.Fatalf("fourth Seal = %+v, want no work left", fourth)
	}
	if got := pool.ActiveVisitors(); got != 0 {
		t.Fatalf("ActiveVisitors() = %d, want 0", got)
	}
	if got := pool.CheckedOutCount(); got != 0 {
		t.Fatalf("CheckedOutCount() = %d, want 0", got)
	}
	if got := pool.AvailableCount(); got != 5 {
		t.Fatalf("AvailableCount() = %d, want 5", got)
	}
	stats := pool.Stats()
	if stats.Sealed != 5 || stats.Checkouts != 5 || stats.ActiveVisitors != 0 {
		t.Fatalf("Stats() = %+v, want five sealed visits", stats)
	}
}

func TestSnapshotRoundTripKeepsCheckouts(t *testing.T) {
	cfg := testPoolConfig()
	cfg.MaxBadges = 12
	cfg.VisitRounds = 8
	cfg.HostCap = 4
	cfg.SealBudget = 2
	pool := newBadgePool(t, cfg)
	registerVisitor(t, pool, "visitor-1", "host-a")
	registerVisitor(t, pool, "visitor-2", "host-b")
	checkoutBadge(t, pool, "visitor-1", "badge-1")
	checkoutBadge(t, pool, "visitor-2", "badge-2")
	if _, err := pool.AdvanceRound(); err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	data, err := pool.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewVisitorBadgePool(impl.PoolConfig{
		MaxBadges:   2,
		VisitRounds: 2,
		HostCap:     1,
		SealBudget:  1,
	})
	registerVisitor(t, fresh, "visitor-1", "host-a")
	registerVisitor(t, fresh, "visitor-2", "host-b")
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 6 {
		t.Fatalf("Generation() after restore = %d, want 6", got)
	}
	if got := fresh.Revision(); got != 2 {
		t.Fatalf("Revision() after restore = %d, want 2", got)
	}
	if got := fresh.Round(); got != 2 {
		t.Fatalf("Round() after restore = %d, want 2", got)
	}
	if got := fresh.BadgeCount(); got != 2 {
		t.Fatalf("BadgeCount() after restore = %d, want 2", got)
	}
	if got := fresh.CheckedOutCount(); got != 2 {
		t.Fatalf("CheckedOutCount() after restore = %d, want 2", got)
	}
	if got := fresh.AvailableCount(); got != 0 {
		t.Fatalf("AvailableCount() after restore = %d, want 0", got)
	}
	if got := fresh.ActiveVisitors(); got != 2 {
		t.Fatalf("ActiveVisitors() after restore = %d, want 2", got)
	}
	first, ok := fresh.Badge("badge-1")
	if !ok || first.VisitorID != "visitor-1" || first.HostID != "host-a" || first.State != impl.BadgeIssued || first.IssuedRound != 1 || first.Revision != 1 {
		t.Fatalf("Badge(badge-1) after restore = %+v/%v, want the original checkout", first, ok)
	}
	second, ok := fresh.Badge("badge-2")
	if !ok || second.VisitorID != "visitor-2" || second.HostID != "host-b" || second.Revision != 2 {
		t.Fatalf("Badge(badge-2) after restore = %+v/%v, want the second checkout", second, ok)
	}
	if holder, ok := fresh.Holder("badge-1"); !ok || holder != "visitor-1" {
		t.Fatalf("Holder(badge-1) after restore = %q/%v, want visitor-1", holder, ok)
	}
	if holder, ok := fresh.Holder("badge-2"); !ok || holder != "visitor-2" {
		t.Fatalf("Holder(badge-2) after restore = %q/%v, want visitor-2", holder, ok)
	}
	if _, err := fresh.Return("visitor-1", "badge-1"); err != nil {
		t.Fatalf("Return after restore: %v", err)
	}
	next := checkoutBadge(t, fresh, "visitor-1", "badge-3")
	if next.Revision != 4 || next.Generation != 8 {
		t.Fatalf("Checkout after restore = %+v, want revision 4 at generation 8", next)
	}
	stats := fresh.Stats()
	if stats.Badges != 3 || stats.Visitors != 2 || stats.Checkouts != 3 || stats.Returns != 1 {
		t.Fatalf("Stats() after restore = %+v, want three checkouts and one return", stats)
	}
}

func TestRestoreRejectsUnreadablePoolPayload(t *testing.T) {
	pool := newBadgePool(t, testPoolConfig())
	registerVisitor(t, pool, "visitor-1", "host-a")
	checkoutBadge(t, pool, "visitor-1", "badge-1")
	good, err := pool.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-visitor-badge-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := pool.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := pool.BadgeCount(); got != 1 {
			t.Fatalf("BadgeCount() after rejected payload %d = %d, want 1", i, got)
		}
		stored, ok := pool.Badge("badge-1")
		if !ok || stored.VisitorID != "visitor-1" || stored.State != impl.BadgeIssued {
			t.Fatalf("Badge(badge-1) after rejected payload %d = %+v/%v, want the live checkout", i, stored, ok)
		}
		if got := pool.Revision(); got != 1 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 1", i, got)
		}
		if got := pool.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", i, got)
		}
	}
	if _, err := pool.Return("visitor-1", "badge-1"); err != nil {
		t.Fatalf("Return after rejected payloads: %v", err)
	}
	if got := pool.AvailableCount(); got != 1 {
		t.Fatalf("AvailableCount() after the return = %d, want 1", got)
	}
	stats := pool.Stats()
	if stats.Returns != 1 || stats.Rejected != 0 || stats.Checkouts != 1 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live pool untouched", stats)
	}
}

func TestParallelCheckoutsUseDistinctVisitors(t *testing.T) {
	cfg := testPoolConfig()
	cfg.MaxBadges = 16
	cfg.HostCap = 16
	pool := newBadgePool(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			visitorID := fmt.Sprintf("visitor-%d", index)
			hostID := fmt.Sprintf("host-%d", index)
			badgeID := fmt.Sprintf("badge-%d", index)
			if _, err := pool.RegisterVisitor(visitorID, hostID); err != nil {
				failures <- fmt.Errorf("RegisterVisitor(%s): %w", visitorID, err)
				return
			}
			if _, err := pool.Checkout(visitorID, badgeID); err != nil {
				failures <- fmt.Errorf("Checkout(%s, %s): %w", visitorID, badgeID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel checkout: %v", err)
	}
	for i := 0; i < 6; i++ {
		badgeID := fmt.Sprintf("badge-%d", i)
		stored, ok := pool.Badge(badgeID)
		if !ok || stored.VisitorID != fmt.Sprintf("visitor-%d", i) || stored.State != impl.BadgeIssued {
			t.Fatalf("Badge(%s) = %+v/%v, want its own visitor", badgeID, stored, ok)
		}
	}
	if got := pool.BadgeCount(); got != 6 {
		t.Fatalf("BadgeCount() = %d, want 6", got)
	}
	if got := pool.CheckedOutCount(); got != 6 {
		t.Fatalf("CheckedOutCount() = %d, want 6", got)
	}
	if got := pool.ActiveVisitors(); got != 6 {
		t.Fatalf("ActiveVisitors() = %d, want 6", got)
	}
	if got := pool.Revision(); got != 6 {
		t.Fatalf("Revision() = %d, want 6", got)
	}
	stats := pool.Stats()
	if stats.Checkouts != 6 || stats.Rejected != 0 || stats.Generation != 13 {
		t.Fatalf("Stats() = %+v, want six independent checkouts", stats)
	}
}
