package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-auction-settlement-dispute"
)

func testDisputeConfig() impl.DisputeConfig {
	return impl.DisputeConfig{
		MaxSettlements:   8,
		MaxDisputes:      8,
		MaxOpenPerPlayer: 2,
		DisputeWindow:    2,
		SweepBudget:      16,
		CompactBudget:    16,
	}
}

func newDisputeLedger(t *testing.T, cfg impl.DisputeConfig) *impl.AuctionDisputeLedger {
	t.Helper()
	return impl.NewAuctionDisputeLedger(cfg)
}

func recordSettlement(t *testing.T, ledger *impl.AuctionDisputeLedger, settlementID, auctionID, sellerID, buyerID string, amount int64) impl.Settlement {
	t.Helper()
	settlement, err := ledger.RecordSettlement(impl.SettlementRequest{
		SettlementID: settlementID,
		AuctionID:    auctionID,
		SellerID:     sellerID,
		BuyerID:      buyerID,
		Amount:       amount,
	})
	if err != nil {
		t.Fatalf("RecordSettlement(%s, %s): %v", settlementID, auctionID, err)
	}
	return settlement
}

func openDispute(t *testing.T, ledger *impl.AuctionDisputeLedger, disputeID, settlementID, playerID string) impl.Dispute {
	t.Helper()
	dispute, err := ledger.OpenDispute(impl.DisputeRequest{DisputeID: disputeID, SettlementID: settlementID, PlayerID: playerID})
	if err != nil {
		t.Fatalf("OpenDispute(%s, %s, %s): %v", disputeID, settlementID, playerID, err)
	}
	return dispute
}

func assignArbiter(t *testing.T, ledger *impl.AuctionDisputeLedger, disputeID, arbiterID string) {
	t.Helper()
	if err := ledger.AssignArbiter(disputeID, arbiterID); err != nil {
		t.Fatalf("AssignArbiter(%s, %s): %v", disputeID, arbiterID, err)
	}
}

func resolveDispute(t *testing.T, ledger *impl.AuctionDisputeLedger, disputeID, outcome string) impl.Arbitration {
	t.Helper()
	arbitration, err := ledger.Resolve(disputeID, outcome)
	if err != nil {
		t.Fatalf("Resolve(%s, %s): %v", disputeID, outcome, err)
	}
	return arbitration
}

func TestNewDisputeLedgerStartsEmpty(t *testing.T) {
	cfg := testDisputeConfig()
	ledger := newDisputeLedger(t, cfg)
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := ledger.Cycle(); got != 0 {
		t.Fatalf("Cycle() = %d, want a fresh ledger at cycle 0", got)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if got := ledger.Pending(); got != 0 {
		t.Fatalf("Pending() = %d, want no open disputes", got)
	}
	if got := ledger.Settlements(); len(got) != 0 {
		t.Fatalf("Settlements() = %+v, want no settlements", got)
	}
	if _, ok := ledger.Settlement("settlement-a"); ok {
		t.Fatal("Settlement reported a settlement that was never recorded")
	}
	if _, ok := ledger.Dispute("dispute-a"); ok {
		t.Fatal("Dispute reported a dispute that was never opened")
	}
	if _, ok := ledger.Arbitration("dispute-a"); ok {
		t.Fatal("Arbitration reported a record that was never written")
	}
	if got := ledger.Balance("alice"); got != 0 {
		t.Fatalf("Balance(alice) = %d, want 0", got)
	}
	if got := ledger.DisputesByStatus(impl.DisputeOpen); len(got) != 0 {
		t.Fatalf("DisputesByStatus(open) = %+v, want none", got)
	}
	if got := ledger.ArbitrationsByArbiter("arbiter-a"); len(got) != 0 {
		t.Fatalf("ArbitrationsByArbiter = %+v, want none", got)
	}
	stats := ledger.Stats()
	if stats.Settlements != 0 || stats.Disputes != 0 || stats.Upheld != 0 || stats.Refunded != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty ledger at generation 1", stats)
	}
	settlement := recordSettlement(t, ledger, "settlement-a", "auction-a", "alice", "bob", 100)
	if settlement.Status != impl.SettlementSettled || settlement.Cycle != 0 || settlement.Revision != 1 || settlement.Amount != 100 {
		t.Fatalf("RecordSettlement = %+v, want a settled 100 at cycle 0 and revision 1", settlement)
	}
	if got := ledger.Balance("alice"); got != 100 {
		t.Fatalf("Balance(alice) = %d, want 100", got)
	}
	if got := ledger.Balance("bob"); got != -100 {
		t.Fatalf("Balance(bob) = %d, want -100", got)
	}
	dispute := openDispute(t, ledger, "dispute-a", "settlement-a", "bob")
	if dispute.Status != impl.DisputeOpen || dispute.PlayerID != "bob" || dispute.OpenedCycle != 0 || dispute.Deadline != 2 || dispute.Revision != 2 {
		t.Fatalf("OpenDispute = %+v, want an open dispute at revision 2", dispute)
	}
	stored, ok := ledger.Settlement("settlement-a")
	if !ok || stored.Status != impl.SettlementDisputed {
		t.Fatalf("Settlement after dispute = %+v/%v, want disputed", stored, ok)
	}
	if got := ledger.Pending(); got != 1 {
		t.Fatalf("Pending() = %d, want 1", got)
	}
	assignArbiter(t, ledger, "dispute-a", "arbiter-a")
	assigned, ok := ledger.Dispute("dispute-a")
	if !ok || assigned.Status != impl.DisputeAssigned || assigned.ArbiterID != "arbiter-a" {
		t.Fatalf("Dispute after assignment = %+v/%v, want assigned to arbiter-a", assigned, ok)
	}
	if got := ledger.DisputesByArbiter("arbiter-a"); len(got) != 1 || got[0].DisputeID != "dispute-a" {
		t.Fatalf("DisputesByArbiter(arbiter-a) = %+v, want dispute-a", got)
	}
	arbitration := resolveDispute(t, ledger, "dispute-a", impl.OutcomeUpheld)
	if arbitration.Outcome != impl.OutcomeUpheld || arbitration.Amount != 100 || arbitration.ArbiterID != "arbiter-a" || arbitration.SettlementID != "settlement-a" {
		t.Fatalf("Resolve = %+v, want an upheld 100 from arbiter-a", arbitration)
	}
	if got := ledger.Balance("alice"); got != 0 {
		t.Fatalf("Balance(alice) after refund = %d, want 0", got)
	}
	if got := ledger.Balance("bob"); got != 0 {
		t.Fatalf("Balance(bob) after refund = %d, want 0", got)
	}
	stored, ok = ledger.Settlement("settlement-a")
	if !ok || stored.Status != impl.SettlementRefunded {
		t.Fatalf("Settlement after resolution = %+v/%v, want refunded", stored, ok)
	}
	resolved, ok := ledger.Dispute("dispute-a")
	if !ok || resolved.Status != impl.DisputeResolved {
		t.Fatalf("Dispute after resolution = %+v/%v, want resolved", resolved, ok)
	}
	stats = ledger.Stats()
	if stats.Settlements != 1 || stats.Disputes != 1 || stats.Open != 0 || stats.Resolved != 1 || stats.Upheld != 1 || stats.Refunded != 100 {
		t.Fatalf("Stats() = %+v, want one resolved and refunded dispute", stats)
	}
}

func TestConfigureShrinksSettlementHeadroom(t *testing.T) {
	cfg := testDisputeConfig()
	cfg.MaxSettlements = 2
	ledger := newDisputeLedger(t, cfg)
	recordSettlement(t, ledger, "settlement-a", "auction-a", "alice", "bob", 10)
	recordSettlement(t, ledger, "settlement-b", "auction-b", "alice", "bob", 20)
	tight := cfg
	tight.MaxSettlements = 1
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after Configure", got)
	}
	if _, err := ledger.RecordSettlement(impl.SettlementRequest{SettlementID: "settlement-c", AuctionID: "auction-c", SellerID: "alice", BuyerID: "bob", Amount: 30}); !errors.Is(err, impl.ErrSettlementLimit) {
		t.Fatalf("RecordSettlement beyond the tightened capacity = %v, want ErrSettlementLimit", err)
	}
	if got := ledger.Settlements(); len(got) != 2 {
		t.Fatalf("Settlements() = %+v, want the two existing settlements", got)
	}
	stats := ledger.Stats()
	if stats.Settlements != 2 || stats.Rejected != 1 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want two settlements and one rejection", stats)
	}
}

func TestConfigureRejectsInvalidDisputeBounds(t *testing.T) {
	cfg := testDisputeConfig()
	ledger := newDisputeLedger(t, cfg)
	cases := []struct {
		name string
		cfg  impl.DisputeConfig
	}{
		{"zero settlements", impl.DisputeConfig{MaxSettlements: 0, MaxDisputes: 2, MaxOpenPerPlayer: 2, DisputeWindow: 2, SweepBudget: 2, CompactBudget: 2}},
		{"negative disputes", impl.DisputeConfig{MaxSettlements: 2, MaxDisputes: -1, MaxOpenPerPlayer: 2, DisputeWindow: 2, SweepBudget: 2, CompactBudget: 2}},
		{"zero open per player", impl.DisputeConfig{MaxSettlements: 2, MaxDisputes: 2, MaxOpenPerPlayer: 0, DisputeWindow: 2, SweepBudget: 2, CompactBudget: 2}},
		{"zero window", impl.DisputeConfig{MaxSettlements: 2, MaxDisputes: 2, MaxOpenPerPlayer: 2, DisputeWindow: 0, SweepBudget: 2, CompactBudget: 2}},
		{"zero sweep budget", impl.DisputeConfig{MaxSettlements: 2, MaxDisputes: 2, MaxOpenPerPlayer: 2, DisputeWindow: 2, SweepBudget: 0, CompactBudget: 2}},
		{"negative compact budget", impl.DisputeConfig{MaxSettlements: 2, MaxDisputes: 2, MaxOpenPerPlayer: 2, DisputeWindow: 2, SweepBudget: 2, CompactBudget: -3}},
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
	wider := cfg
	wider.MaxSettlements = 12
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestRecordSettlementMovesBalances(t *testing.T) {
	ledger := newDisputeLedger(t, testDisputeConfig())
	first := recordSettlement(t, ledger, "settlement-a", "auction-a", "alice", "bob", 100)
	second := recordSettlement(t, ledger, "settlement-b", "auction-b", "bob", "carol", 40)
	if first.Revision != 1 || second.Revision != 2 {
		t.Fatalf("settlement revisions = %d/%d, want 1/2", first.Revision, second.Revision)
	}
	settlements := ledger.Settlements()
	if len(settlements) != 2 || settlements[0].SettlementID != "settlement-a" || settlements[1].SettlementID != "settlement-b" {
		t.Fatalf("Settlements() = %+v, want settlement-a then settlement-b", settlements)
	}
	if got := ledger.Balance("alice"); got != 100 {
		t.Fatalf("Balance(alice) = %d, want 100", got)
	}
	if got := ledger.Balance("bob"); got != -60 {
		t.Fatalf("Balance(bob) = %d, want -60", got)
	}
	if got := ledger.Balance("carol"); got != -40 {
		t.Fatalf("Balance(carol) = %d, want -40", got)
	}
	if _, err := ledger.RecordSettlement(impl.SettlementRequest{SettlementID: "settlement-a", AuctionID: "auction-c", SellerID: "alice", BuyerID: "bob", Amount: 10}); !errors.Is(err, impl.ErrSettlementExists) {
		t.Fatalf("duplicate settlement identifier = %v, want ErrSettlementExists", err)
	}
	if _, err := ledger.RecordSettlement(impl.SettlementRequest{SettlementID: "settlement-c", AuctionID: "auction-a", SellerID: "alice", BuyerID: "bob", Amount: 10}); !errors.Is(err, impl.ErrSettlementExists) {
		t.Fatalf("duplicate auction = %v, want ErrSettlementExists", err)
	}
	if _, err := ledger.RecordSettlement(impl.SettlementRequest{SettlementID: "", AuctionID: "auction-d", SellerID: "alice", BuyerID: "bob", Amount: 10}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty settlement identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.RecordSettlement(impl.SettlementRequest{SettlementID: "settlement-d", AuctionID: "", SellerID: "alice", BuyerID: "bob", Amount: 10}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty auction identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.RecordSettlement(impl.SettlementRequest{SettlementID: "settlement-d", AuctionID: "auction-d", SellerID: "alice", BuyerID: "bob", Amount: 0}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero amount = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.RecordSettlement(impl.SettlementRequest{SettlementID: "settlement-d", AuctionID: "auction-d", SellerID: "alice", BuyerID: "alice", Amount: 10}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("identical seller and buyer = %v, want ErrInvalidArgument", err)
	}
	stats := ledger.Stats()
	if stats.Settlements != 2 || stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want two settlements and six rejections", stats)
	}
}

func TestOpenDisputeEnforcesWindowAndParty(t *testing.T) {
	ledger := newDisputeLedger(t, testDisputeConfig())
	recordSettlement(t, ledger, "settlement-a", "auction-a", "alice", "bob", 100)
	dispute := openDispute(t, ledger, "dispute-a", "settlement-a", "bob")
	if dispute.Status != impl.DisputeOpen || dispute.Deadline != 2 || dispute.OpenedCycle != 0 {
		t.Fatalf("OpenDispute = %+v, want an open dispute with deadline 2", dispute)
	}
	if _, err := ledger.OpenDispute(impl.DisputeRequest{DisputeID: "dispute-b", SettlementID: "settlement-a", PlayerID: "bob"}); !errors.Is(err, impl.ErrDisputeExists) {
		t.Fatalf("second dispute for one settlement = %v, want ErrDisputeExists", err)
	}
	recordSettlement(t, ledger, "settlement-b", "auction-b", "alice", "bob", 50)
	if _, err := ledger.OpenDispute(impl.DisputeRequest{DisputeID: "dispute-b", SettlementID: "settlement-b", PlayerID: "carol"}); !errors.Is(err, impl.ErrDisputeNotParty) {
		t.Fatalf("dispute by a non-party = %v, want ErrDisputeNotParty", err)
	}
	if err := ledger.AdvanceCycle(3); err != nil {
		t.Fatalf("AdvanceCycle: %v", err)
	}
	if _, err := ledger.OpenDispute(impl.DisputeRequest{DisputeID: "dispute-b", SettlementID: "settlement-b", PlayerID: "alice"}); !errors.Is(err, impl.ErrDisputeWindow) {
		t.Fatalf("dispute after the window = %v, want ErrDisputeWindow", err)
	}
	if _, err := ledger.OpenDispute(impl.DisputeRequest{DisputeID: "dispute-c", SettlementID: "settlement-x", PlayerID: "bob"}); !errors.Is(err, impl.ErrSettlementMissing) {
		t.Fatalf("dispute for an unknown settlement = %v, want ErrSettlementMissing", err)
	}
	if _, err := ledger.OpenDispute(impl.DisputeRequest{DisputeID: "", SettlementID: "settlement-b", PlayerID: "bob"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("dispute with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.OpenDispute(impl.DisputeRequest{DisputeID: "dispute-c", SettlementID: "", PlayerID: "bob"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("dispute with an empty settlement = %v, want ErrInvalidArgument", err)
	}
	if got := ledger.Pending(); got != 1 {
		t.Fatalf("Pending() = %d, want 1", got)
	}
	if got := ledger.Cycle(); got != 3 {
		t.Fatalf("Cycle() = %d, want 3", got)
	}
	stats := ledger.Stats()
	if stats.Settlements != 2 || stats.Disputes != 1 || stats.Open != 1 || stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want one open dispute and six rejections", stats)
	}
}

func TestRespondAndAssignArbiter(t *testing.T) {
	ledger := newDisputeLedger(t, testDisputeConfig())
	recordSettlement(t, ledger, "settlement-a", "auction-a", "alice", "bob", 100)
	openDispute(t, ledger, "dispute-a", "settlement-a", "bob")
	if err := ledger.Respond("dispute-a"); err != nil {
		t.Fatalf("Respond: %v", err)
	}
	if err := ledger.Respond("dispute-a"); err != nil {
		t.Fatalf("second Respond: %v", err)
	}
	dispute, ok := ledger.Dispute("dispute-a")
	if !ok || dispute.Responses != 2 || dispute.Status != impl.DisputeOpen {
		t.Fatalf("Dispute after responses = %+v/%v, want two responses while open", dispute, ok)
	}
	assignArbiter(t, ledger, "dispute-a", "arbiter-a")
	if err := ledger.AssignArbiter("dispute-a", "arbiter-b"); !errors.Is(err, impl.ErrDisputeState) {
		t.Fatalf("second AssignArbiter = %v, want ErrDisputeState", err)
	}
	if err := ledger.Respond("dispute-a"); err != nil {
		t.Fatalf("Respond after assignment: %v", err)
	}
	dispute, ok = ledger.Dispute("dispute-a")
	if !ok || dispute.Responses != 3 || dispute.Status != impl.DisputeAssigned || dispute.ArbiterID != "arbiter-a" {
		t.Fatalf("Dispute after assignment = %+v/%v, want assigned with three responses", dispute, ok)
	}
	arbitration := resolveDispute(t, ledger, "dispute-a", impl.OutcomeRejected)
	if arbitration.Outcome != impl.OutcomeRejected || arbitration.Amount != 0 {
		t.Fatalf("Resolve rejected = %+v, want a dismissed arbitration", arbitration)
	}
	if got := ledger.Balance("alice"); got != 100 {
		t.Fatalf("Balance(alice) after a rejected dispute = %d, want the settlement kept", got)
	}
	if got := ledger.Balance("bob"); got != -100 {
		t.Fatalf("Balance(bob) after a rejected dispute = %d, want the settlement kept", got)
	}
	if got := ledger.DisputesByArbiter("arbiter-a"); len(got) != 1 || got[0].Status != impl.DisputeResolved {
		t.Fatalf("DisputesByArbiter(arbiter-a) = %+v, want the resolved dispute", got)
	}
	stats := ledger.Stats()
	if stats.Resolved != 1 || stats.Dismissed != 1 || stats.Refunded != 0 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one dismissed dispute", stats)
	}
}

func TestResolveUpheldRefundsOnce(t *testing.T) {
	ledger := newDisputeLedger(t, testDisputeConfig())
	recordSettlement(t, ledger, "settlement-a", "auction-a", "alice", "bob", 80)
	openDispute(t, ledger, "dispute-a", "settlement-a", "bob")
	assignArbiter(t, ledger, "dispute-a", "arbiter-a")
	arbitration := resolveDispute(t, ledger, "dispute-a", impl.OutcomeUpheld)
	if arbitration.Amount != 80 || arbitration.Outcome != impl.OutcomeUpheld || arbitration.ArbiterID != "arbiter-a" {
		t.Fatalf("Resolve upheld = %+v, want 80 refunded by arbiter-a", arbitration)
	}
	if got := ledger.Balance("alice"); got != 0 {
		t.Fatalf("Balance(alice) = %d, want the refund to cancel the settlement", got)
	}
	if got := ledger.Balance("bob"); got != 0 {
		t.Fatalf("Balance(bob) = %d, want the refund to cancel the settlement", got)
	}
	if _, err := ledger.Resolve("dispute-a", impl.OutcomeUpheld); !errors.Is(err, impl.ErrDisputeState) {
		t.Fatalf("repeated Resolve = %v, want ErrDisputeState", err)
	}
	settlement, ok := ledger.Settlement("settlement-a")
	if !ok || settlement.Status != impl.SettlementRefunded {
		t.Fatalf("Settlement after refund = %+v/%v, want refunded", settlement, ok)
	}
	dispute, ok := ledger.Dispute("dispute-a")
	if !ok || dispute.Status != impl.DisputeResolved {
		t.Fatalf("Dispute after resolution = %+v/%v, want resolved", dispute, ok)
	}
	if _, ok := ledger.Arbitration("dispute-a"); !ok {
		t.Fatal("Arbitration record missing after resolution")
	}
	if got := ledger.ArbitrationsForSettlement("settlement-a"); len(got) != 1 || got[0].DisputeID != "dispute-a" {
		t.Fatalf("ArbitrationsForSettlement = %+v, want dispute-a", got)
	}
	if got := ledger.ArbitrationsByArbiter("arbiter-a"); len(got) != 1 || got[0].DisputeID != "dispute-a" {
		t.Fatalf("ArbitrationsByArbiter = %+v, want dispute-a", got)
	}
	stats := ledger.Stats()
	if stats.Upheld != 1 || stats.Refunded != 80 || stats.Resolved != 1 || stats.Open != 0 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one upheld refund and one rejection", stats)
	}
}

func TestResolveRejectedAndValidation(t *testing.T) {
	ledger := newDisputeLedger(t, testDisputeConfig())
	recordSettlement(t, ledger, "settlement-a", "auction-a", "alice", "bob", 50)
	recordSettlement(t, ledger, "settlement-b", "auction-b", "alice", "bob", 30)
	openDispute(t, ledger, "dispute-a", "settlement-a", "bob")
	assignArbiter(t, ledger, "dispute-a", "arbiter-a")
	resolveDispute(t, ledger, "dispute-a", impl.OutcomeRejected)
	openDispute(t, ledger, "dispute-b", "settlement-b", "bob")
	assignArbiter(t, ledger, "dispute-b", "arbiter-a")
	if _, err := ledger.Resolve("dispute-x", impl.OutcomeUpheld); !errors.Is(err, impl.ErrDisputeMissing) {
		t.Fatalf("Resolve for an unknown dispute = %v, want ErrDisputeMissing", err)
	}
	if _, err := ledger.Resolve("dispute-a", impl.OutcomeUpheld); !errors.Is(err, impl.ErrDisputeState) {
		t.Fatalf("Resolve for an already resolved dispute = %v, want ErrDisputeState", err)
	}
	if _, err := ledger.Resolve("dispute-b", "partial"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Resolve with an unknown outcome = %v, want ErrInvalidArgument", err)
	}
	kept, ok := ledger.Dispute("dispute-b")
	if !ok || kept.Status != impl.DisputeAssigned {
		t.Fatalf("Dispute after rejected outcome = %+v/%v, want it still assigned", kept, ok)
	}
	arbitration := resolveDispute(t, ledger, "dispute-b", impl.OutcomeUpheld)
	if arbitration.Amount != 30 || arbitration.Outcome != impl.OutcomeUpheld {
		t.Fatalf("Resolve upheld = %+v, want 30 refunded", arbitration)
	}
	if _, err := ledger.Resolve("dispute-b", impl.OutcomeRejected); !errors.Is(err, impl.ErrDisputeState) {
		t.Fatalf("Resolve after resolution = %v, want ErrDisputeState", err)
	}
	if got := ledger.Balance("alice"); got != 50 {
		t.Fatalf("Balance(alice) = %d, want the rejected settlement kept and the upheld refund paid", got)
	}
	if got := ledger.Balance("bob"); got != -50 {
		t.Fatalf("Balance(bob) = %d, want the rejected settlement kept and the upheld refund paid", got)
	}
	stats := ledger.Stats()
	if stats.Dismissed != 1 || stats.Upheld != 1 || stats.Refunded != 30 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want one dismissal, one refund and four rejections", stats)
	}
}

func TestDisputeIndexesFollowStatusAndArbiter(t *testing.T) {
	cfg := testDisputeConfig()
	cfg.MaxOpenPerPlayer = 4
	ledger := newDisputeLedger(t, cfg)
	recordSettlement(t, ledger, "settlement-a", "auction-a", "alice", "bob", 10)
	recordSettlement(t, ledger, "settlement-b", "auction-b", "alice", "bob", 10)
	recordSettlement(t, ledger, "settlement-c", "auction-c", "alice", "bob", 10)
	recordSettlement(t, ledger, "settlement-d", "auction-d", "alice", "bob", 10)
	openDispute(t, ledger, "dispute-a", "settlement-a", "bob")
	openDispute(t, ledger, "dispute-b", "settlement-b", "bob")
	assignArbiter(t, ledger, "dispute-b", "arbiter-1")
	openDispute(t, ledger, "dispute-c", "settlement-c", "bob")
	assignArbiter(t, ledger, "dispute-c", "arbiter-2")
	resolveDispute(t, ledger, "dispute-c", impl.OutcomeUpheld)
	openDispute(t, ledger, "dispute-d", "settlement-d", "bob")
	assignArbiter(t, ledger, "dispute-d", "arbiter-1")
	resolveDispute(t, ledger, "dispute-d", impl.OutcomeRejected)
	openDisputes := ledger.DisputesByStatus(impl.DisputeOpen)
	if len(openDisputes) != 1 || openDisputes[0].DisputeID != "dispute-a" {
		t.Fatalf("DisputesByStatus(open) = %+v, want dispute-a", openDisputes)
	}
	assigned := ledger.DisputesByStatus(impl.DisputeAssigned)
	if len(assigned) != 1 || assigned[0].DisputeID != "dispute-b" {
		t.Fatalf("DisputesByStatus(assigned) = %+v, want dispute-b", assigned)
	}
	resolved := ledger.DisputesByStatus(impl.DisputeResolved)
	if len(resolved) != 2 || resolved[0].DisputeID != "dispute-c" || resolved[1].DisputeID != "dispute-d" {
		t.Fatalf("DisputesByStatus(resolved) = %+v, want dispute-c then dispute-d", resolved)
	}
	if got := ledger.DisputesByStatus("unknown"); len(got) != 0 {
		t.Fatalf("DisputesByStatus(unknown) = %+v, want none", got)
	}
	firstArbiter := ledger.DisputesByArbiter("arbiter-1")
	if len(firstArbiter) != 2 || firstArbiter[0].DisputeID != "dispute-b" || firstArbiter[1].DisputeID != "dispute-d" {
		t.Fatalf("DisputesByArbiter(arbiter-1) = %+v, want dispute-b then dispute-d", firstArbiter)
	}
	secondArbiter := ledger.DisputesByArbiter("arbiter-2")
	if len(secondArbiter) != 1 || secondArbiter[0].DisputeID != "dispute-c" {
		t.Fatalf("DisputesByArbiter(arbiter-2) = %+v, want dispute-c", secondArbiter)
	}
	firstArbitrations := ledger.ArbitrationsByArbiter("arbiter-1")
	if len(firstArbitrations) != 1 || firstArbitrations[0].DisputeID != "dispute-d" || firstArbitrations[0].Outcome != impl.OutcomeRejected {
		t.Fatalf("ArbitrationsByArbiter(arbiter-1) = %+v, want the rejected dispute-d", firstArbitrations)
	}
	secondArbitrations := ledger.ArbitrationsByArbiter("arbiter-2")
	if len(secondArbitrations) != 1 || secondArbitrations[0].DisputeID != "dispute-c" || secondArbitrations[0].Outcome != impl.OutcomeUpheld {
		t.Fatalf("ArbitrationsByArbiter(arbiter-2) = %+v, want the upheld dispute-c", secondArbitrations)
	}
	if got := ledger.ArbitrationsForSettlement("settlement-c"); len(got) != 1 || got[0].Amount != 10 {
		t.Fatalf("ArbitrationsForSettlement(settlement-c) = %+v, want the upheld amount", got)
	}
	if got := ledger.Balance("alice"); got != 30 {
		t.Fatalf("Balance(alice) = %d, want the three open settlements minus the refund", got)
	}
	if got := ledger.Balance("bob"); got != -30 {
		t.Fatalf("Balance(bob) = %d, want the three open settlements minus the refund", got)
	}
	stats := ledger.Stats()
	if stats.Open != 2 || stats.Resolved != 2 || stats.Upheld != 1 || stats.Dismissed != 1 {
		t.Fatalf("Stats() = %+v, want two pending and two resolved disputes", stats)
	}
}

func TestOpenDisputePlayerLimit(t *testing.T) {
	cfg := testDisputeConfig()
	cfg.MaxOpenPerPlayer = 1
	cfg.MaxSettlements = 4
	cfg.MaxDisputes = 4
	ledger := newDisputeLedger(t, cfg)
	recordSettlement(t, ledger, "settlement-a", "auction-a", "alice", "bob", 10)
	recordSettlement(t, ledger, "settlement-b", "auction-b", "alice", "bob", 10)
	openDispute(t, ledger, "dispute-a", "settlement-a", "bob")
	if _, err := ledger.OpenDispute(impl.DisputeRequest{DisputeID: "dispute-b", SettlementID: "settlement-b", PlayerID: "bob"}); !errors.Is(err, impl.ErrDisputeLimit) {
		t.Fatalf("second open dispute for one player = %v, want ErrDisputeLimit", err)
	}
	assignArbiter(t, ledger, "dispute-a", "arbiter-a")
	resolveDispute(t, ledger, "dispute-a", impl.OutcomeRejected)
	second := openDispute(t, ledger, "dispute-b", "settlement-b", "bob")
	if second.Status != impl.DisputeOpen || second.SettlementID != "settlement-b" {
		t.Fatalf("OpenDispute after resolution = %+v, want a new open dispute", second)
	}
	if got := ledger.Pending(); got != 1 {
		t.Fatalf("Pending() = %d, want 1", got)
	}
	stats := ledger.Stats()
	if stats.Disputes != 2 || stats.Open != 1 || stats.Resolved != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one pending and one resolved dispute", stats)
	}
}

func TestSweepStaysWithinBudget(t *testing.T) {
	cfg := testDisputeConfig()
	cfg.MaxSettlements = 64
	cfg.MaxDisputes = 64
	cfg.MaxOpenPerPlayer = 64
	cfg.DisputeWindow = 1
	cfg.SweepBudget = 16
	ledger := newDisputeLedger(t, cfg)
	for i := 0; i < 40; i++ {
		recordSettlement(t, ledger, fmt.Sprintf("settlement-%02d", i), fmt.Sprintf("auction-%02d", i), "seller", "buyer", 1)
	}
	for i := 0; i < 40; i++ {
		openDispute(t, ledger, fmt.Sprintf("dispute-%02d", i), fmt.Sprintf("settlement-%02d", i), "buyer")
	}
	if err := ledger.AdvanceCycle(2); err != nil {
		t.Fatalf("AdvanceCycle: %v", err)
	}
	total := 0
	rounds := 0
	for ledger.Pending() > 0 && rounds < 6 {
		report, err := ledger.Sweep()
		if err != nil {
			t.Fatalf("Sweep round %d: %v", rounds, err)
		}
		if report.Examined < 1 || report.Examined > cfg.SweepBudget {
			t.Fatalf("Sweep round %d examined %d disputes, want between 1 and %d", rounds, report.Examined, cfg.SweepBudget)
		}
		if report.Expired != report.Examined {
			t.Fatalf("Sweep round %d = %+v, want every examined dispute expired", rounds, report)
		}
		if report.BudgetLeft != cfg.SweepBudget-report.Examined {
			t.Fatalf("Sweep round %d budget left = %d, want %d", rounds, report.BudgetLeft, cfg.SweepBudget-report.Examined)
		}
		if report.Generation != uint64(rounds+2) {
			t.Fatalf("Sweep round %d generation = %d, want %d", rounds, report.Generation, rounds+2)
		}
		total += report.Expired
		rounds++
	}
	if total != 40 || rounds != 3 {
		t.Fatalf("expired %d disputes over %d passes, want 40 over 3 bounded passes", total, rounds)
	}
	if got := ledger.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after three changing sweeps", got)
	}
	if got := ledger.Pending(); got != 0 {
		t.Fatalf("Pending() = %d, want 0", got)
	}
	if got := ledger.DisputesByStatus(impl.DisputeExpired); len(got) != 40 {
		t.Fatalf("DisputesByStatus(expired) = %d disputes, want 40", len(got))
	}
	for i := 0; i < 40; i++ {
		settlement, ok := ledger.Settlement(fmt.Sprintf("settlement-%02d", i))
		if !ok || settlement.Status != impl.SettlementReleased {
			t.Fatalf("Settlement(%02d) = %+v/%v, want released", i, settlement, ok)
		}
	}
	empty, err := ledger.Sweep()
	if err != nil {
		t.Fatalf("empty Sweep: %v", err)
	}
	if empty.Examined != 0 || empty.Expired != 0 || empty.Remaining != 0 || empty.BudgetLeft != cfg.SweepBudget || empty.Generation != 4 {
		t.Fatalf("empty Sweep = %+v, want no change at generation 4", empty)
	}
	if got := ledger.Balance("seller"); got != 40 {
		t.Fatalf("Balance(seller) = %d, want the expired settlements kept", got)
	}
	if got := ledger.Balance("buyer"); got != -40 {
		t.Fatalf("Balance(buyer) = %d, want the expired settlements kept", got)
	}
	if err := ledger.AdvanceCycle(2); !errors.Is(err, impl.ErrCycleOrder) {
		t.Fatalf("AdvanceCycle to the same cycle = %v, want ErrCycleOrder", err)
	}
	if err := ledger.AdvanceCycle(1); !errors.Is(err, impl.ErrCycleOrder) {
		t.Fatalf("AdvanceCycle backwards = %v, want ErrCycleOrder", err)
	}
	stats := ledger.Stats()
	if stats.Expired != 40 || stats.Open != 0 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want 40 expired disputes and two rejections", stats)
	}
}

func TestCompactKeepsArbitrations(t *testing.T) {
	ledger := newDisputeLedger(t, testDisputeConfig())
	recordSettlement(t, ledger, "settlement-a", "auction-a", "alice", "bob", 10)
	recordSettlement(t, ledger, "settlement-b", "auction-b", "alice", "bob", 10)
	recordSettlement(t, ledger, "settlement-c", "auction-c", "alice", "bob", 10)
	openDispute(t, ledger, "dispute-a", "settlement-a", "bob")
	assignArbiter(t, ledger, "dispute-a", "arbiter-a")
	resolveDispute(t, ledger, "dispute-a", impl.OutcomeUpheld)
	openDispute(t, ledger, "dispute-b", "settlement-b", "bob")
	assignArbiter(t, ledger, "dispute-b", "arbiter-a")
	resolveDispute(t, ledger, "dispute-b", impl.OutcomeRejected)
	openDispute(t, ledger, "dispute-c", "settlement-c", "bob")
	compacted, err := ledger.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if compacted.DisputesBefore != 3 || compacted.DisputesAfter != 1 || compacted.Dropped != 2 || compacted.Arbitrations != 2 || compacted.Generation != 2 {
		t.Fatalf("Compact = %+v, want the two resolved disputes dropped at generation 2", compacted)
	}
	if _, ok := ledger.Dispute("dispute-a"); ok {
		t.Fatal("Dispute(dispute-a) survived compaction")
	}
	if _, ok := ledger.Dispute("dispute-b"); ok {
		t.Fatal("Dispute(dispute-b) survived compaction")
	}
	if _, ok := ledger.Dispute("dispute-c"); !ok {
		t.Fatal("Dispute(dispute-c) was dropped while still open")
	}
	if _, ok := ledger.Arbitration("dispute-a"); !ok {
		t.Fatal("Arbitration(dispute-a) was dropped with the dispute")
	}
	if got := ledger.ArbitrationsByArbiter("arbiter-a"); len(got) != 2 {
		t.Fatalf("ArbitrationsByArbiter(arbiter-a) = %+v, want both records retained", got)
	}
	if got := ledger.DisputesByStatus(impl.DisputeResolved); len(got) != 0 {
		t.Fatalf("DisputesByStatus(resolved) = %+v, want none after compaction", got)
	}
	if got := ledger.DisputesByArbiter("arbiter-a"); len(got) != 0 {
		t.Fatalf("DisputesByArbiter(arbiter-a) = %+v, want none after compaction", got)
	}
	if got := ledger.Settlements(); len(got) != 3 {
		t.Fatalf("Settlements() = %+v, want all three preserved", got)
	}
	first, ok := ledger.Settlement("settlement-a")
	if !ok || first.Status != impl.SettlementRefunded {
		t.Fatalf("Settlement(settlement-a) = %+v/%v, want refunded", first, ok)
	}
	second, ok := ledger.Settlement("settlement-b")
	if !ok || second.Status != impl.SettlementReleased {
		t.Fatalf("Settlement(settlement-b) = %+v/%v, want released", second, ok)
	}
	if got := ledger.Balance("alice"); got != 20 {
		t.Fatalf("Balance(alice) = %d, want two settlements kept and one refunded", got)
	}
	if got := ledger.Balance("bob"); got != -20 {
		t.Fatalf("Balance(bob) = %d, want two settlements kept and one refunded", got)
	}
	stats := ledger.Stats()
	if stats.Disputes != 1 || stats.Open != 1 || stats.Resolved != 0 || stats.Upheld != 1 || stats.Dismissed != 1 || stats.Refunded != 10 {
		t.Fatalf("Stats() = %+v, want one open dispute and the two arbitration totals kept", stats)
	}
	again, err := ledger.Compact()
	if err != nil {
		t.Fatalf("empty Compact: %v", err)
	}
	if again.Dropped != 0 || again.Generation != 2 {
		t.Fatalf("empty Compact = %+v, want no change", again)
	}
}

func TestSnapshotRoundTripKeepsDisputeBook(t *testing.T) {
	cfg := testDisputeConfig()
	cfg.MaxDisputes = 12
	ledger := newDisputeLedger(t, cfg)
	recordSettlement(t, ledger, "settlement-a", "auction-a", "alice", "bob", 100)
	openDispute(t, ledger, "dispute-a", "settlement-a", "bob")
	assignArbiter(t, ledger, "dispute-a", "arbiter-1")
	resolveDispute(t, ledger, "dispute-a", impl.OutcomeUpheld)
	recordSettlement(t, ledger, "settlement-b", "auction-b", "bob", "carol", 40)
	openDispute(t, ledger, "dispute-b", "settlement-b", "carol")
	assignArbiter(t, ledger, "dispute-b", "arbiter-2")
	resolveDispute(t, ledger, "dispute-b", impl.OutcomeRejected)
	recordSettlement(t, ledger, "settlement-c", "auction-c", "carol", "alice", 25)
	openDispute(t, ledger, "dispute-c", "settlement-c", "alice")
	if err := ledger.AdvanceCycle(2); err != nil {
		t.Fatalf("AdvanceCycle: %v", err)
	}
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewAuctionDisputeLedger(impl.DisputeConfig{
		MaxSettlements:   2,
		MaxDisputes:      2,
		MaxOpenPerPlayer: 1,
		DisputeWindow:    1,
		SweepBudget:      1,
		CompactBudget:    1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Cycle(); got != 2 {
		t.Fatalf("Cycle() after restore = %d, want 2", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	stats := fresh.Stats()
	if stats.Settlements != 3 || stats.Disputes != 3 || stats.Open != 1 || stats.Resolved != 2 || stats.Upheld != 1 || stats.Dismissed != 1 || stats.Refunded != 100 {
		t.Fatalf("Stats() after restore = %+v, want all three settlements and two resolutions", stats)
	}
	if got := fresh.Balance("alice"); got != -25 {
		t.Fatalf("Balance(alice) after restore = %d, want -25", got)
	}
	if got := fresh.Balance("bob"); got != 40 {
		t.Fatalf("Balance(bob) after restore = %d, want 40", got)
	}
	if got := fresh.Balance("carol"); got != -15 {
		t.Fatalf("Balance(carol) after restore = %d, want -15", got)
	}
	refunded, ok := fresh.Settlement("settlement-a")
	if !ok || refunded.Status != impl.SettlementRefunded {
		t.Fatalf("Settlement(settlement-a) after restore = %+v/%v, want refunded", refunded, ok)
	}
	released, ok := fresh.Settlement("settlement-b")
	if !ok || released.Status != impl.SettlementReleased {
		t.Fatalf("Settlement(settlement-b) after restore = %+v/%v, want released", released, ok)
	}
	disputed, ok := fresh.Settlement("settlement-c")
	if !ok || disputed.Status != impl.SettlementDisputed {
		t.Fatalf("Settlement(settlement-c) after restore = %+v/%v, want disputed", disputed, ok)
	}
	arbitration, ok := fresh.Arbitration("dispute-a")
	if !ok || arbitration.Amount != 100 || arbitration.Outcome != impl.OutcomeUpheld {
		t.Fatalf("Arbitration(dispute-a) after restore = %+v/%v, want the upheld refund", arbitration, ok)
	}
	if got := fresh.DisputesByStatus(impl.DisputeOpen); len(got) != 1 || got[0].DisputeID != "dispute-c" {
		t.Fatalf("DisputesByStatus(open) after restore = %+v, want dispute-c", got)
	}
	if err := fresh.AdvanceCycle(3); err != nil {
		t.Fatalf("AdvanceCycle after restore: %v", err)
	}
	swept, err := fresh.Sweep()
	if err != nil {
		t.Fatalf("Sweep after restore: %v", err)
	}
	if swept.Examined != 1 || swept.Expired != 1 || swept.Remaining != 0 || swept.Generation != 2 {
		t.Fatalf("Sweep after restore = %+v, want dispute-c expired at generation 2", swept)
	}
	expired, ok := fresh.Settlement("settlement-c")
	if !ok || expired.Status != impl.SettlementReleased {
		t.Fatalf("Settlement(settlement-c) after sweep = %+v/%v, want released", expired, ok)
	}
	recordSettlement(t, fresh, "settlement-d", "auction-d", "alice", "bob", 10)
	openDispute(t, fresh, "dispute-d", "settlement-d", "bob")
	assignArbiter(t, fresh, "dispute-d", "arbiter-1")
	resolveDispute(t, fresh, "dispute-d", impl.OutcomeUpheld)
	if got := fresh.Balance("alice"); got != -25 {
		t.Fatalf("Balance(alice) after the new refund = %d, want -25", got)
	}
	if got := fresh.Balance("bob"); got != 40 {
		t.Fatalf("Balance(bob) after the new refund = %d, want 40", got)
	}
	compacted, err := fresh.Compact()
	if err != nil {
		t.Fatalf("Compact after restore: %v", err)
	}
	if compacted.DisputesBefore != 4 || compacted.DisputesAfter != 0 || compacted.Dropped != 4 || compacted.Arbitrations != 3 || compacted.Generation != 3 {
		t.Fatalf("Compact after restore = %+v, want every resolved or expired dispute dropped", compacted)
	}
	stats = fresh.Stats()
	if stats.Disputes != 0 || stats.Open != 0 || stats.Resolved != 0 || stats.Expired != 0 || stats.Upheld != 2 || stats.Dismissed != 1 || stats.Refunded != 110 || stats.Settlements != 4 {
		t.Fatalf("Stats() after compaction = %+v", stats)
	}
}

func TestRestoreRejectsUnreadableDisputePayload(t *testing.T) {
	ledger := newDisputeLedger(t, testDisputeConfig())
	recordSettlement(t, ledger, "settlement-a", "auction-a", "alice", "bob", 60)
	openDispute(t, ledger, "dispute-a", "settlement-a", "bob")
	assignArbiter(t, ledger, "dispute-a", "arbiter-a")
	good, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-dispute-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if stored, ok := ledger.Dispute("dispute-a"); !ok || stored.Status != impl.DisputeAssigned {
			t.Fatalf("Dispute after rejected payload %d = %+v/%v, want the assigned dispute", i, stored, ok)
		}
		if got := ledger.Pending(); got != 1 {
			t.Fatalf("Pending() after rejected payload %d = %d, want 1", i, got)
		}
		if got := ledger.Balance("alice"); got != 60 {
			t.Fatalf("Balance(alice) after rejected payload %d = %d, want 60", i, got)
		}
		if got := ledger.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", i, got)
		}
	}
	arbitration := resolveDispute(t, ledger, "dispute-a", impl.OutcomeUpheld)
	if arbitration.Amount != 60 || arbitration.Outcome != impl.OutcomeUpheld {
		t.Fatalf("Resolve after rejected payloads = %+v, want the 60 refund", arbitration)
	}
	if got := ledger.Balance("alice"); got != 0 {
		t.Fatalf("Balance(alice) after the refund = %d, want 0", got)
	}
	stats := ledger.Stats()
	if stats.Upheld != 1 || stats.Refunded != 60 || stats.Rejected != 0 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live ledger untouched", stats)
	}
}

func TestParallelDisputesForSeparateSettlements(t *testing.T) {
	cfg := testDisputeConfig()
	cfg.MaxSettlements = 16
	cfg.MaxDisputes = 16
	cfg.MaxOpenPerPlayer = 2
	ledger := newDisputeLedger(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			sellerID := fmt.Sprintf("seller-%d", index)
			buyerID := fmt.Sprintf("buyer-%d", index)
			settlementID := fmt.Sprintf("settlement-%d", index)
			auctionID := fmt.Sprintf("auction-%d", index)
			disputeID := fmt.Sprintf("dispute-%d", index)
			arbiterID := fmt.Sprintf("arbiter-%d", index)
			if _, err := ledger.RecordSettlement(impl.SettlementRequest{SettlementID: settlementID, AuctionID: auctionID, SellerID: sellerID, BuyerID: buyerID, Amount: 100}); err != nil {
				failures <- fmt.Errorf("RecordSettlement(%s): %w", settlementID, err)
				return
			}
			if _, err := ledger.OpenDispute(impl.DisputeRequest{DisputeID: disputeID, SettlementID: settlementID, PlayerID: buyerID}); err != nil {
				failures <- fmt.Errorf("OpenDispute(%s): %w", disputeID, err)
				return
			}
			if err := ledger.AssignArbiter(disputeID, arbiterID); err != nil {
				failures <- fmt.Errorf("AssignArbiter(%s): %w", disputeID, err)
				return
			}
			if _, err := ledger.Resolve(disputeID, impl.OutcomeUpheld); err != nil {
				failures <- fmt.Errorf("Resolve(%s): %w", disputeID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel dispute: %v", err)
	}
	for i := 0; i < 6; i++ {
		sellerID := fmt.Sprintf("seller-%d", i)
		buyerID := fmt.Sprintf("buyer-%d", i)
		if got := ledger.Balance(sellerID); got != 0 {
			t.Fatalf("Balance(%s) = %d, want the refund to cancel the settlement", sellerID, got)
		}
		if got := ledger.Balance(buyerID); got != 0 {
			t.Fatalf("Balance(%s) = %d, want the refund to cancel the settlement", buyerID, got)
		}
		dispute, ok := ledger.Dispute(fmt.Sprintf("dispute-%d", i))
		if !ok || dispute.Status != impl.DisputeResolved {
			t.Fatalf("Dispute(%d) = %+v/%v, want resolved", i, dispute, ok)
		}
		if got := ledger.ArbitrationsByArbiter(fmt.Sprintf("arbiter-%d", i)); len(got) != 1 {
			t.Fatalf("ArbitrationsByArbiter(%d) = %d records, want 1", i, len(got))
		}
	}
	stats := ledger.Stats()
	if stats.Settlements != 6 || stats.Disputes != 6 || stats.Open != 0 || stats.Resolved != 6 || stats.Upheld != 6 || stats.Refunded != 600 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six resolved and refunded disputes", stats)
	}
}
