package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-battle-pass-purchase-ledger"
)

func testPurchaseConfig() impl.BattlePassPurchaseConfig {
	return impl.BattlePassPurchaseConfig{
		MaxOrders:    64,
		MaxPerPlayer: 4,
		MaxQuantity:  10,
		MaxPrice:     5000,
		AuditBudget:  4,
	}
}

func newPurchaseLedger(t *testing.T) *impl.BattlePassPurchaseLedger {
	t.Helper()
	return impl.NewBattlePassPurchaseLedger(testPurchaseConfig())
}

func purchaseOrder(t *testing.T, ledger *impl.BattlePassPurchaseLedger, spec impl.OrderSpec) impl.PurchaseReport {
	t.Helper()
	report, err := ledger.Purchase(spec)
	if err != nil {
		t.Fatalf("Purchase(%s): %v", spec.OrderID, err)
	}
	return report
}

func payOrder(t *testing.T, ledger *impl.BattlePassPurchaseLedger, orderID string, amount int) impl.Order {
	t.Helper()
	order, err := ledger.Pay(orderID, amount)
	if err != nil {
		t.Fatalf("Pay(%s, %d): %v", orderID, amount, err)
	}
	return order
}

func grantOrder(t *testing.T, ledger *impl.BattlePassPurchaseLedger, orderID string) impl.GrantReport {
	t.Helper()
	report, err := ledger.Grant(orderID)
	if err != nil {
		t.Fatalf("Grant(%s): %v", orderID, err)
	}
	return report
}

func refundOrder(t *testing.T, ledger *impl.BattlePassPurchaseLedger, orderID string) impl.RefundReport {
	t.Helper()
	report, err := ledger.Refund(orderID)
	if err != nil {
		t.Fatalf("Refund(%s): %v", orderID, err)
	}
	return report
}

func TestNewPurchaseLedgerReportsEmptyState(t *testing.T) {
	ledger := newPurchaseLedger(t)
	if got := ledger.Config(); got != testPurchaseConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, testPurchaseConfig())
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh season", got)
	}
	if got := ledger.OrderCount(); got != 0 {
		t.Fatalf("OrderCount() = %d, want 0", got)
	}
	if got := ledger.Orders(); len(got) != 0 {
		t.Fatalf("Orders() = %+v, want no order", got)
	}
	if got := ledger.PlayerOrders("p1"); len(got) != 0 {
		t.Fatalf("PlayerOrders(p1) = %+v, want no order", got)
	}
	if got := ledger.PlayerOrderCount("p1"); got != 0 {
		t.Fatalf("PlayerOrderCount(p1) = %d, want 0", got)
	}
	if _, ok := ledger.SeasonSummary("s1"); ok {
		t.Fatal("SeasonSummary(s1) reported a season without orders")
	}
	if got := ledger.SeasonOrders("s1", 5); len(got) != 0 {
		t.Fatalf("SeasonOrders(s1, 5) = %+v, want no order", got)
	}
	if got := ledger.StatusCount(impl.OrderPending); got != 0 {
		t.Fatalf("StatusCount(pending) = %d, want 0", got)
	}
	if got := ledger.GrantCount(); got != 0 {
		t.Fatalf("GrantCount() = %d, want 0", got)
	}
	if _, ok := ledger.GrantRecord("o1"); ok {
		t.Fatal("GrantRecord(o1) reported a delivery that was never made")
	}
	if got := ledger.PlayerGrants("p1"); len(got) != 0 {
		t.Fatalf("PlayerGrants(p1) = %+v, want no grant", got)
	}
	if got := ledger.LastAudit(); got != (impl.AuditReport{}) {
		t.Fatalf("LastAudit() = %+v, want a zero report", got)
	}
	stats := ledger.Stats()
	if stats.Orders != 0 || stats.Pending != 0 || stats.Paid != 0 || stats.Granted != 0 {
		t.Fatalf("Stats() = %+v, want an empty season", stats)
	}
	if stats.Refunded != 0 || stats.GrantUnits != 0 || stats.RefundAmount != 0 {
		t.Fatalf("Stats() = %+v, want zero counters", stats)
	}
	if stats.Purchased != 0 || stats.Payments != 0 || stats.Grants != 0 || stats.Refunds != 0 {
		t.Fatalf("Stats() = %+v, want zero counters", stats)
	}
	report, err := ledger.Purchase(impl.OrderSpec{
		OrderID:   "o1",
		PlayerID:  "p1",
		SeasonID:  "s1",
		ProductID: "pass-premium",
		Quantity:  1,
		Price:     990,
	})
	if err != nil {
		t.Fatalf("Purchase(o1): %v", err)
	}
	wantReport := impl.PurchaseReport{
		OrderID:      "o1",
		PlayerID:     "p1",
		SeasonID:     "s1",
		Quantity:     1,
		Price:        990,
		Status:       impl.OrderPending,
		PlayerOrders: 1,
		Generation:   1,
	}
	if report != wantReport {
		t.Fatalf("Purchase(o1) = %+v, want %+v", report, wantReport)
	}
	order, ok := ledger.Order("o1")
	if !ok {
		t.Fatal("Order(o1) did not report the purchased order")
	}
	wantOrder := impl.Order{
		OrderID:    "o1",
		PlayerID:   "p1",
		SeasonID:   "s1",
		ProductID:  "pass-premium",
		Quantity:   1,
		Price:      990,
		Status:     impl.OrderPending,
		Sequence:   1,
		Generation: 1,
	}
	if order != wantOrder {
		t.Fatalf("Order(o1) = %+v, want %+v", order, wantOrder)
	}
	if got := ledger.StatusCount(impl.OrderPending); got != 1 {
		t.Fatalf("StatusCount(pending) = %d, want 1", got)
	}
}

func TestConfigurePurchaseLedgerBoundsTakeEffect(t *testing.T) {
	ledger := newPurchaseLedger(t)
	tight := testPurchaseConfig()
	tight.MaxOrders = 2
	tight.MaxPerPlayer = 1
	tight.MaxQuantity = 2
	tight.MaxPrice = 100
	tight.AuditBudget = 1
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure(tight): %v", err)
	}
	if got := ledger.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	first := purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o1", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 50,
	})
	firstOrder, ok := ledger.Order("o1")
	if !ok || firstOrder.Sequence != 1 || first.Generation != 2 {
		t.Fatalf("Purchase(o1) = %+v/%+v, want sequence 1 at generation 2", firstOrder, first)
	}
	if _, err := ledger.Purchase(impl.OrderSpec{
		OrderID: "o2", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 50,
	}); !errors.Is(err, impl.ErrPlayerLimit) {
		t.Fatalf("Purchase past the player limit = %v, want ErrPlayerLimit", err)
	}
	second := purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o2", PlayerID: "p2", SeasonID: "s1", ProductID: "pass", Quantity: 2, Price: 100,
	})
	secondOrder, ok := ledger.Order("o2")
	if !ok || secondOrder.Sequence != 2 || second.PlayerOrders != 1 {
		t.Fatalf("Purchase(o2) = %+v/%+v, want sequence 2 with one player order", secondOrder, second)
	}
	if _, err := ledger.Purchase(impl.OrderSpec{
		OrderID: "o3", PlayerID: "p3", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 50,
	}); !errors.Is(err, impl.ErrOrderLimit) {
		t.Fatalf("Purchase past the order limit = %v, want ErrOrderLimit", err)
	}
	if _, err := ledger.Purchase(impl.OrderSpec{
		OrderID: "o3", PlayerID: "p3", SeasonID: "s1", ProductID: "pass", Quantity: 3, Price: 50,
	}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Purchase past the configured quantity = %v, want ErrInvalidArgument", err)
	}
	stats := ledger.Stats()
	if stats.Purchased != 2 || stats.Rejected != 3 || stats.Orders != 2 {
		t.Fatalf("Stats() = %+v, want two orders and three rejections", stats)
	}
	if stats.Generation != 2 {
		t.Fatalf("Stats().Generation = %d, want 2", stats.Generation)
	}
	wide := testPurchaseConfig()
	if err := ledger.Configure(wide); err != nil {
		t.Fatalf("Configure(wide): %v", err)
	}
	if got := ledger.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after the second reconfiguration", got)
	}
	third := purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o3", PlayerID: "p3", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 1000,
	})
	thirdOrder, ok := ledger.Order("o3")
	if !ok || thirdOrder.Sequence != 3 || third.Generation != 3 {
		t.Fatalf("Purchase(o3) = %+v/%+v, want sequence 3 at generation 3", thirdOrder, third)
	}
	if got := ledger.Stats().Purchased; got != 3 {
		t.Fatalf("Stats().Purchased = %d, want 3", got)
	}
}

func TestConfigurePurchaseLedgerRejectsInvalidBounds(t *testing.T) {
	ledger := newPurchaseLedger(t)
	base := ledger.Config()
	invalid := []impl.BattlePassPurchaseConfig{
		{MaxOrders: 0, MaxPerPlayer: 4, MaxQuantity: 10, MaxPrice: 5000, AuditBudget: 4},
		{MaxOrders: 64, MaxPerPlayer: 0, MaxQuantity: 10, MaxPrice: 5000, AuditBudget: 4},
		{MaxOrders: 64, MaxPerPlayer: 4, MaxQuantity: 0, MaxPrice: 5000, AuditBudget: 4},
		{MaxOrders: 64, MaxPerPlayer: 4, MaxQuantity: 10, MaxPrice: 0, AuditBudget: 4},
		{MaxOrders: 64, MaxPerPlayer: 4, MaxQuantity: 10, MaxPrice: 5000, AuditBudget: 0},
	}
	for i, cfg := range invalid {
		if err := ledger.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := ledger.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
	if got := ledger.Stats().Generation; got != 1 {
		t.Fatalf("Stats().Generation after rejected bounds = %d, want 1", got)
	}
}

func TestPurchaseCreatesPendingOrder(t *testing.T) {
	ledger := newPurchaseLedger(t)
	first := purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o1", PlayerID: "p1", SeasonID: "s1", ProductID: "pass-premium", Quantity: 2, Price: 990,
	})
	wantFirst := impl.PurchaseReport{
		OrderID: "o1", PlayerID: "p1", SeasonID: "s1", Quantity: 2, Price: 990,
		Status: impl.OrderPending, PlayerOrders: 1, Generation: 1,
	}
	if first != wantFirst {
		t.Fatalf("Purchase(o1) = %+v, want %+v", first, wantFirst)
	}
	stored, ok := ledger.Order("o1")
	if !ok {
		t.Fatal("Order(o1) did not report the purchased order")
	}
	wantStored := impl.Order{
		OrderID: "o1", PlayerID: "p1", SeasonID: "s1", ProductID: "pass-premium",
		Quantity: 2, Price: 990, Status: impl.OrderPending, Sequence: 1, Generation: 1,
	}
	if stored != wantStored {
		t.Fatalf("Order(o1) = %+v, want %+v", stored, wantStored)
	}
	second := purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o2", PlayerID: "p1", SeasonID: "s1", ProductID: "pass-basic", Quantity: 1, Price: 100,
	})
	secondOrder, ok := ledger.Order("o2")
	if !ok || secondOrder.Sequence != 2 || second.PlayerOrders != 2 {
		t.Fatalf("Purchase(o2) = %+v/%+v, want sequence 2 and two player orders", secondOrder, second)
	}
	if _, err := ledger.Purchase(impl.OrderSpec{
		OrderID: "o1", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 100,
	}); !errors.Is(err, impl.ErrOrderExists) {
		t.Fatalf("duplicate Purchase(o1) = %v, want ErrOrderExists", err)
	}
	invalid := []impl.OrderSpec{
		{OrderID: "", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 100},
		{OrderID: "o3", PlayerID: "", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 100},
		{OrderID: "o4", PlayerID: "p1", SeasonID: "", ProductID: "pass", Quantity: 1, Price: 100},
		{OrderID: "o5", PlayerID: "p1", SeasonID: "s1", ProductID: "", Quantity: 1, Price: 100},
		{OrderID: "o6", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 0, Price: 100},
		{OrderID: "o7", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 11, Price: 100},
		{OrderID: "o8", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 0},
		{OrderID: "o9", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 5001},
	}
	for i, spec := range invalid {
		if _, err := ledger.Purchase(spec); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Purchase(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	stats := ledger.Stats()
	if stats.Purchased != 2 || stats.Rejected != 9 || stats.Orders != 2 || stats.Pending != 2 {
		t.Fatalf("Stats() = %+v, want two pending orders and nine rejections", stats)
	}
	if got := ledger.OrderCount(); got != 2 {
		t.Fatalf("OrderCount() = %d, want 2", got)
	}
	if got := ledger.PlayerOrderCount("p1"); got != 2 {
		t.Fatalf("PlayerOrderCount(p1) = %d, want 2", got)
	}
	orders := ledger.Orders()
	if len(orders) != 2 || orders[0].OrderID != "o1" || orders[1].OrderID != "o2" {
		t.Fatalf("Orders() = %+v, want o1 then o2", orders)
	}
	if got := ledger.StatusCount(impl.OrderPending); got != 2 {
		t.Fatalf("StatusCount(pending) = %d, want 2", got)
	}
}

func TestPayOrderMovesToPaid(t *testing.T) {
	ledger := newPurchaseLedger(t)
	purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o1", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 2, Price: 990,
	})
	purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o2", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 100,
	})
	paid := payOrder(t, ledger, "o1", 990)
	wantPaid := impl.Order{
		OrderID: "o1", PlayerID: "p1", SeasonID: "s1", ProductID: "pass",
		Quantity: 2, Price: 990, Status: impl.OrderPaid, Sequence: 3, Generation: 1,
	}
	if paid != wantPaid {
		t.Fatalf("Pay(o1, 990) = %+v, want %+v", paid, wantPaid)
	}
	if _, err := ledger.Pay("o1", 990); !errors.Is(err, impl.ErrOrderState) {
		t.Fatalf("repeated Pay(o1) = %v, want ErrOrderState", err)
	}
	if _, err := ledger.Pay("ghost", 100); !errors.Is(err, impl.ErrOrderMissing) {
		t.Fatalf("Pay of an unknown order = %v, want ErrOrderMissing", err)
	}
	if _, err := ledger.Pay("o2", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Pay(o2, 0) = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Pay("o2", -5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Pay(o2, -5) = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Pay("o2", 101); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Pay(o2, 101) = %v, want ErrInvalidArgument", err)
	}
	stats := ledger.Stats()
	if stats.Payments != 1 || stats.Rejected != 4 || stats.Paid != 1 || stats.Pending != 1 {
		t.Fatalf("Stats() = %+v, want one payment and four rejections", stats)
	}
	if got := ledger.StatusCount(impl.OrderPaid); got != 1 {
		t.Fatalf("StatusCount(paid) = %d, want 1", got)
	}
	if got := ledger.StatusCount(impl.OrderPending); got != 1 {
		t.Fatalf("StatusCount(pending) = %d, want 1", got)
	}
	second := payOrder(t, ledger, "o2", 100)
	if second.Status != impl.OrderPaid || second.Sequence != 4 {
		t.Fatalf("Pay(o2, 100) = %+v, want paid at sequence 4", second)
	}
	stats = ledger.Stats()
	if stats.Payments != 2 || stats.Paid != 2 || stats.Pending != 0 {
		t.Fatalf("Stats() = %+v, want two paid orders", stats)
	}
	if got := ledger.StatusCount(impl.OrderPaid); got != 2 {
		t.Fatalf("StatusCount(paid) = %d, want 2", got)
	}
}

func TestGrantOrderDeliversOnce(t *testing.T) {
	ledger := newPurchaseLedger(t)
	purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o1", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 2, Price: 500,
	})
	payOrder(t, ledger, "o1", 500)
	report := grantOrder(t, ledger, "o1")
	if report.GrantID == "" {
		t.Fatal("Grant(o1) reported an empty grant identifier")
	}
	if report.OrderID != "o1" || report.PlayerID != "p1" || report.SeasonID != "s1" {
		t.Fatalf("Grant(o1) = %+v, want the paid order identities", report)
	}
	if report.Units != 2 || report.SeasonUnits != 2 || report.Generation != 1 {
		t.Fatalf("Grant(o1) = %+v, want two units in the season", report)
	}
	stored, ok := ledger.GrantRecord("o1")
	if !ok {
		t.Fatal("GrantRecord(o1) did not report the delivery")
	}
	wantStored := impl.Grant{
		GrantID: report.GrantID, OrderID: "o1", PlayerID: "p1", SeasonID: "s1",
		Units: 2, Sequence: 3, Generation: 1,
	}
	if stored != wantStored {
		t.Fatalf("GrantRecord(o1) = %+v, want %+v", stored, wantStored)
	}
	order, ok := ledger.Order("o1")
	if !ok || order.Status != impl.OrderGranted || order.Sequence != 3 {
		t.Fatalf("Order(o1) after grant = %+v/%v, want granted at sequence 3", order, ok)
	}
	if _, err := ledger.Grant("o1"); !errors.Is(err, impl.ErrOrderGranted) {
		t.Fatalf("repeated Grant(o1) = %v, want ErrOrderGranted", err)
	}
	if _, err := ledger.Refund("o1"); !errors.Is(err, impl.ErrOrderState) {
		t.Fatalf("Refund of a delivered order = %v, want ErrOrderState", err)
	}
	if got := ledger.GrantCount(); got != 1 {
		t.Fatalf("GrantCount() = %d, want 1", got)
	}
	grants := ledger.PlayerGrants("p1")
	if len(grants) != 1 || grants[0] != wantStored {
		t.Fatalf("PlayerGrants(p1) = %+v, want the stored grant", grants)
	}
	summary, ok := ledger.SeasonSummary("s1")
	if !ok {
		t.Fatal("SeasonSummary(s1) did not report the season")
	}
	wantSummary := impl.SeasonSummary{
		SeasonID: "s1", Orders: 1, Paid: 0, Granted: 1, Refunded: 0, Units: 2, Generation: 1,
	}
	if summary != wantSummary {
		t.Fatalf("SeasonSummary(s1) = %+v, want %+v", summary, wantSummary)
	}
	stats := ledger.Stats()
	if stats.Grants != 1 || stats.GrantUnits != 2 || stats.Granted != 1 || stats.Paid != 0 {
		t.Fatalf("Stats() = %+v, want one delivery worth two units", stats)
	}
	if stats.Rejected != 2 {
		t.Fatalf("Stats().Rejected = %d, want 2", stats.Rejected)
	}
	if got := ledger.StatusCount(impl.OrderGranted); got != 1 {
		t.Fatalf("StatusCount(granted) = %d, want 1", got)
	}
}

func TestRefundOrderBeforeGrant(t *testing.T) {
	ledger := newPurchaseLedger(t)
	purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o1", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 990,
	})
	payOrder(t, ledger, "o1", 990)
	report := refundOrder(t, ledger, "o1")
	if report.RefundID == "" {
		t.Fatal("Refund(o1) reported an empty refund identifier")
	}
	wantReport := impl.RefundReport{
		RefundID: report.RefundID, OrderID: "o1", PlayerID: "p1",
		Amount: 990, Status: impl.OrderRefunded, Generation: 1,
	}
	if report != wantReport {
		t.Fatalf("Refund(o1) = %+v, want %+v", report, wantReport)
	}
	order, ok := ledger.Order("o1")
	if !ok || order.Status != impl.OrderRefunded || order.Sequence != 3 {
		t.Fatalf("Order(o1) after refund = %+v/%v, want refunded at sequence 3", order, ok)
	}
	if _, err := ledger.Refund("o1"); !errors.Is(err, impl.ErrOrderState) {
		t.Fatalf("repeated Refund(o1) = %v, want ErrOrderState", err)
	}
	if _, err := ledger.Grant("o1"); !errors.Is(err, impl.ErrOrderState) {
		t.Fatalf("Grant of a refunded order = %v, want ErrOrderState", err)
	}
	if _, err := ledger.Refund("ghost"); !errors.Is(err, impl.ErrOrderMissing) {
		t.Fatalf("Refund of an unknown order = %v, want ErrOrderMissing", err)
	}
	if got := ledger.GrantCount(); got != 0 {
		t.Fatalf("GrantCount() = %d, want 0", got)
	}
	summary, ok := ledger.SeasonSummary("s1")
	if !ok {
		t.Fatal("SeasonSummary(s1) did not report the season")
	}
	wantSummary := impl.SeasonSummary{
		SeasonID: "s1", Orders: 1, Paid: 0, Granted: 0, Refunded: 1, Units: 0, Generation: 1,
	}
	if summary != wantSummary {
		t.Fatalf("SeasonSummary(s1) = %+v, want %+v", summary, wantSummary)
	}
	stats := ledger.Stats()
	if stats.Refunds != 1 || stats.RefundAmount != 990 || stats.Refunded != 1 || stats.Paid != 0 {
		t.Fatalf("Stats() = %+v, want one refund worth 990", stats)
	}
	if stats.Rejected != 3 {
		t.Fatalf("Stats().Rejected = %d, want 3", stats.Rejected)
	}
	if got := ledger.StatusCount(impl.OrderRefunded); got != 1 {
		t.Fatalf("StatusCount(refunded) = %d, want 1", got)
	}
}

func TestPurchaseRejectsInvalidSpec(t *testing.T) {
	ledger := newPurchaseLedger(t)
	invalid := []impl.OrderSpec{
		{OrderID: "", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 100},
		{OrderID: "o1", PlayerID: "", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 100},
		{OrderID: "o2", PlayerID: "p1", SeasonID: "", ProductID: "pass", Quantity: 1, Price: 100},
		{OrderID: "o3", PlayerID: "p1", SeasonID: "s1", ProductID: "", Quantity: 1, Price: 100},
		{OrderID: "o4", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 0, Price: 100},
		{OrderID: "o5", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 11, Price: 100},
		{OrderID: "o6", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 0},
		{OrderID: "o7", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 5001},
	}
	for i, spec := range invalid {
		if _, err := ledger.Purchase(spec); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Purchase(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := ledger.OrderCount(); got != 0 {
		t.Fatalf("OrderCount() after rejected purchases = %d, want 0", got)
	}
	purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o1", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 100,
	})
	if _, err := ledger.Purchase(impl.OrderSpec{
		OrderID: "o1", PlayerID: "p2", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 100,
	}); !errors.Is(err, impl.ErrOrderExists) {
		t.Fatalf("duplicate Purchase(o1) = %v, want ErrOrderExists", err)
	}
	stats := ledger.Stats()
	if stats.Purchased != 1 || stats.Rejected != 9 || stats.Orders != 1 || stats.Pending != 1 {
		t.Fatalf("Stats() = %+v, want one order and nine rejections", stats)
	}
}

func TestPayRejectsInvalidState(t *testing.T) {
	ledger := newPurchaseLedger(t)
	purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o1", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 990,
	})
	if _, err := ledger.Pay("ghost", 100); !errors.Is(err, impl.ErrOrderMissing) {
		t.Fatalf("Pay of an unknown order = %v, want ErrOrderMissing", err)
	}
	if _, err := ledger.Pay("o1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Pay(o1, 0) = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Pay("o1", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Pay(o1, -1) = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Pay("o1", 1000); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Pay(o1, 1000) = %v, want ErrInvalidArgument", err)
	}
	payOrder(t, ledger, "o1", 990)
	if _, err := ledger.Pay("o1", 990); !errors.Is(err, impl.ErrOrderState) {
		t.Fatalf("repeated Pay(o1) = %v, want ErrOrderState", err)
	}
	refundOrder(t, ledger, "o1")
	if _, err := ledger.Pay("o1", 990); !errors.Is(err, impl.ErrOrderState) {
		t.Fatalf("Pay of a refunded order = %v, want ErrOrderState", err)
	}
	stats := ledger.Stats()
	if stats.Payments != 1 || stats.Rejected != 6 || stats.Refunds != 1 {
		t.Fatalf("Stats() = %+v, want one payment, one refund and six rejections", stats)
	}
	if got := ledger.StatusCount(impl.OrderPaid); got != 0 {
		t.Fatalf("StatusCount(paid) = %d, want 0", got)
	}
	if got := ledger.StatusCount(impl.OrderRefunded); got != 1 {
		t.Fatalf("StatusCount(refunded) = %d, want 1", got)
	}
}

func TestGrantRejectsOrderInWrongState(t *testing.T) {
	ledger := newPurchaseLedger(t)
	purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o1", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 100,
	})
	if _, err := ledger.Grant("o1"); !errors.Is(err, impl.ErrOrderState) {
		t.Fatalf("Grant of an unpaid order = %v, want ErrOrderState", err)
	}
	if _, err := ledger.Grant("ghost"); !errors.Is(err, impl.ErrOrderMissing) {
		t.Fatalf("Grant of an unknown order = %v, want ErrOrderMissing", err)
	}
	purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o2", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 100,
	})
	payOrder(t, ledger, "o2", 100)
	grantOrder(t, ledger, "o2")
	if _, err := ledger.Grant("o2"); !errors.Is(err, impl.ErrOrderGranted) {
		t.Fatalf("repeated Grant(o2) = %v, want ErrOrderGranted", err)
	}
	purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o3", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 100,
	})
	payOrder(t, ledger, "o3", 100)
	refundOrder(t, ledger, "o3")
	if _, err := ledger.Grant("o3"); !errors.Is(err, impl.ErrOrderState) {
		t.Fatalf("Grant of a refunded order = %v, want ErrOrderState", err)
	}
	stats := ledger.Stats()
	if stats.Grants != 1 || stats.Rejected != 4 || stats.Purchased != 3 {
		t.Fatalf("Stats() = %+v, want one delivery and four rejections", stats)
	}
	if got := ledger.GrantCount(); got != 1 {
		t.Fatalf("GrantCount() = %d, want 1", got)
	}
	if got := ledger.PlayerOrderCount("p1"); got != 3 {
		t.Fatalf("PlayerOrderCount(p1) = %d, want 3", got)
	}
}

func TestOrderIndexTracksPlayersAndSeasons(t *testing.T) {
	cfg := testPurchaseConfig()
	cfg.MaxOrders = 20
	cfg.MaxPerPlayer = 3
	cfg.AuditBudget = 8
	ledger := impl.NewBattlePassPurchaseLedger(cfg)
	purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o1", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 100,
	})
	purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o2", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 2, Price: 200,
	})
	payOrder(t, ledger, "o2", 200)
	purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o3", PlayerID: "p1", SeasonID: "s2", ProductID: "pass", Quantity: 3, Price: 300,
	})
	payOrder(t, ledger, "o3", 300)
	grantOrder(t, ledger, "o3")
	purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o4", PlayerID: "p2", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 400,
	})
	payOrder(t, ledger, "o4", 400)
	firstPlayer := ledger.PlayerOrders("p1")
	if len(firstPlayer) != 3 {
		t.Fatalf("PlayerOrders(p1) has %d orders, want 3", len(firstPlayer))
	}
	if firstPlayer[0].OrderID != "o1" || firstPlayer[1].OrderID != "o2" || firstPlayer[2].OrderID != "o3" {
		t.Fatalf("PlayerOrders(p1) = %+v, want o1 then o2 then o3", firstPlayer)
	}
	if got := ledger.PlayerOrderCount("p2"); got != 1 {
		t.Fatalf("PlayerOrderCount(p2) = %d, want 1", got)
	}
	if _, err := ledger.Purchase(impl.OrderSpec{
		OrderID: "o5", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 100,
	}); !errors.Is(err, impl.ErrPlayerLimit) {
		t.Fatalf("fourth order for p1 = %v, want ErrPlayerLimit", err)
	}
	s1, ok := ledger.SeasonSummary("s1")
	if !ok {
		t.Fatal("SeasonSummary(s1) did not report the season")
	}
	wantS1 := impl.SeasonSummary{
		SeasonID: "s1", Orders: 3, Paid: 2, Granted: 0, Refunded: 0, Units: 0, Generation: 1,
	}
	if s1 != wantS1 {
		t.Fatalf("SeasonSummary(s1) = %+v, want %+v", s1, wantS1)
	}
	s2, ok := ledger.SeasonSummary("s2")
	if !ok {
		t.Fatal("SeasonSummary(s2) did not report the season")
	}
	wantS2 := impl.SeasonSummary{
		SeasonID: "s2", Orders: 1, Paid: 0, Granted: 1, Refunded: 0, Units: 3, Generation: 1,
	}
	if s2 != wantS2 {
		t.Fatalf("SeasonSummary(s2) = %+v, want %+v", s2, wantS2)
	}
	firstTwo := ledger.SeasonOrders("s1", 2)
	if len(firstTwo) != 2 || firstTwo[0].OrderID != "o1" || firstTwo[1].OrderID != "o2" {
		t.Fatalf("SeasonOrders(s1, 2) = %+v, want o1 then o2", firstTwo)
	}
	if got := ledger.SeasonOrders("s1", 0); len(got) != 0 {
		t.Fatalf("SeasonOrders(s1, 0) = %+v, want no order", got)
	}
	if got := ledger.SeasonOrders("s9", 5); len(got) != 0 {
		t.Fatalf("SeasonOrders(s9, 5) = %+v, want no order", got)
	}
	if got := ledger.StatusCount(impl.OrderPending); got != 1 {
		t.Fatalf("StatusCount(pending) = %d, want 1", got)
	}
	if got := ledger.StatusCount(impl.OrderPaid); got != 2 {
		t.Fatalf("StatusCount(paid) = %d, want 2", got)
	}
	if got := ledger.StatusCount(impl.OrderGranted); got != 1 {
		t.Fatalf("StatusCount(granted) = %d, want 1", got)
	}
	if got := ledger.StatusCount(impl.OrderRefunded); got != 0 {
		t.Fatalf("StatusCount(refunded) = %d, want 0", got)
	}
	if got := ledger.GrantCount(); got != 1 {
		t.Fatalf("GrantCount() = %d, want 1", got)
	}
	grant, ok := ledger.GrantRecord("o3")
	if !ok || grant.Units != 3 {
		t.Fatalf("GrantRecord(o3) = %+v/%v, want three units", grant, ok)
	}
	if _, ok := ledger.GrantRecord("o1"); ok {
		t.Fatal("GrantRecord(o1) reported a delivery that was never made")
	}
	if got := ledger.PlayerGrants("p1"); len(got) != 1 {
		t.Fatalf("PlayerGrants(p1) = %+v, want one grant", got)
	}
	stats := ledger.Stats()
	if stats.Orders != 4 || stats.Pending != 1 || stats.Paid != 2 || stats.Granted != 1 {
		t.Fatalf("Stats() = %+v, want four orders across the three states", stats)
	}
	if stats.Purchased != 4 || stats.Payments != 3 || stats.Grants != 1 {
		t.Fatalf("Stats() = %+v, want four purchases, three payments and one grant", stats)
	}
}

func TestAuditStaysWithinBudget(t *testing.T) {
	cfg := testPurchaseConfig()
	cfg.MaxOrders = 100
	cfg.MaxPerPlayer = 2
	cfg.AuditBudget = 16
	ledger := impl.NewBattlePassPurchaseLedger(cfg)
	for i := 0; i < 40; i++ {
		orderID := fmt.Sprintf("order-%02d", i)
		playerID := fmt.Sprintf("player-%02d", i)
		purchaseOrder(t, ledger, impl.OrderSpec{
			OrderID: orderID, PlayerID: playerID, SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 100,
		})
		payOrder(t, ledger, orderID, 100)
		grantOrder(t, ledger, orderID)
	}
	if got := ledger.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration() = %d, want 2", got)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() after rotation = %d, want 2", got)
	}
	examined := 0
	rounds := 0
	var last impl.AuditReport
	for examined < 40 && rounds < 8 {
		report, err := ledger.Audit()
		if err != nil {
			t.Fatalf("Audit round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.AuditBudget {
			t.Fatalf("Audit round %d examined %d entries, want at most %d", rounds, report.Examined, cfg.AuditBudget)
		}
		if report.Repaired != report.Examined || report.Retained != 0 {
			t.Fatalf("Audit round %d = %+v, want every stale entry rebuilt", rounds, report)
		}
		if report.BudgetLeft != cfg.AuditBudget-report.Examined {
			t.Fatalf("Audit round %d left %d entries of budget, want %d", rounds, report.BudgetLeft, cfg.AuditBudget-report.Examined)
		}
		if report.Generation != 2 {
			t.Fatalf("Audit round %d generation = %d, want 2", rounds, report.Generation)
		}
		examined += report.Examined
		rounds++
		last = report
	}
	if examined != 40 {
		t.Fatalf("audited %d entries over %d passes, want 40", examined, rounds)
	}
	if rounds < 3 {
		t.Fatalf("40 entries were audited in %d passes, want at least 3 bounded passes", rounds)
	}
	if got := ledger.LastAudit(); got != last {
		t.Fatalf("LastAudit() = %+v, want the latest pass %+v", got, last)
	}
	if got := ledger.Stats().Repaired; got != 40 {
		t.Fatalf("Stats().Repaired = %d, want 40", got)
	}
	if got := ledger.PlayerOrderCount("player-00"); got != 1 {
		t.Fatalf("PlayerOrderCount(player-00) = %d, want 1", got)
	}
	summary, ok := ledger.SeasonSummary("s1")
	if !ok || summary.Units != 40 || summary.Granted != 40 {
		t.Fatalf("SeasonSummary(s1) = %+v/%v, want 40 delivered units", summary, ok)
	}
	if got := ledger.StatusCount(impl.OrderGranted); got != 40 {
		t.Fatalf("StatusCount(granted) = %d, want 40", got)
	}
}

func TestSnapshotRestoresPurchaseLedger(t *testing.T) {
	ledger := newPurchaseLedger(t)
	purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o1", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 2, Price: 500,
	})
	purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o2", PlayerID: "p2", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 100,
	})
	payOrder(t, ledger, "o2", 100)
	purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o3", PlayerID: "p1", SeasonID: "s2", ProductID: "pass", Quantity: 3, Price: 700,
	})
	payOrder(t, ledger, "o3", 700)
	grantOrder(t, ledger, "o3")
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewBattlePassPurchaseLedger(impl.BattlePassPurchaseConfig{
		MaxOrders:    1,
		MaxPerPlayer: 1,
		MaxQuantity:  1,
		MaxPrice:     1,
		AuditBudget:  1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != testPurchaseConfig() {
		t.Fatalf("Config() after restore = %+v, want the checkpointed bounds", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.OrderCount(); got != 3 {
		t.Fatalf("OrderCount() after restore = %d, want 3", got)
	}
	if got := fresh.PlayerOrderCount("p1"); got != 2 {
		t.Fatalf("PlayerOrderCount(p1) after restore = %d, want 2", got)
	}
	paid, ok := fresh.Order("o2")
	if !ok || paid.Status != impl.OrderPaid || paid.Sequence != 3 {
		t.Fatalf("Order(o2) after restore = %+v/%v, want paid at sequence 3", paid, ok)
	}
	grant, ok := fresh.GrantRecord("o3")
	if !ok || grant.Units != 3 {
		t.Fatalf("GrantRecord(o3) after restore = %+v/%v, want three units", grant, ok)
	}
	summary, ok := fresh.SeasonSummary("s2")
	if !ok || summary.Granted != 1 || summary.Units != 3 {
		t.Fatalf("SeasonSummary(s2) after restore = %+v/%v, want one delivery worth three units", summary, ok)
	}
	stats := fresh.Stats()
	if stats.Orders != 3 || stats.Payments != 2 || stats.Grants != 1 {
		t.Fatalf("Stats() after restore = %+v, want three orders, two payments and one grant", stats)
	}
	paid = payOrder(t, fresh, "o1", 500)
	if paid.Status != impl.OrderPaid || paid.Sequence != 7 {
		t.Fatalf("Pay(o1) after restore = %+v, want paid at sequence 7", paid)
	}
	granted := grantOrder(t, fresh, "o1")
	if granted.Units != 2 || granted.SeasonUnits != 2 {
		t.Fatalf("Grant(o1) after restore = %+v, want two units in season s1", granted)
	}
	s1, ok := fresh.SeasonSummary("s1")
	if !ok || s1.Granted != 1 || s1.Units != 2 || s1.Paid != 0 {
		t.Fatalf("SeasonSummary(s1) after restore = %+v/%v, want one delivery worth two units", s1, ok)
	}
	if got := fresh.Stats().GrantUnits; got != 5 {
		t.Fatalf("Stats().GrantUnits after restore = %d, want 5", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	ledger := newPurchaseLedger(t)
	purchaseOrder(t, ledger, impl.OrderSpec{
		OrderID: "o1", PlayerID: "p1", SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 100,
	})
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	payloads := [][]byte{
		nil,
		{},
		[]byte("not-a-snapshot"),
		data[:len(data)/2],
		append(append([]byte{}, data...), 0),
	}
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d) = %v, want ErrBadSnapshot", i, err)
		}
		if got := ledger.OrderCount(); got != 1 {
			t.Fatalf("OrderCount() after payload %d = %d, want 1", i, got)
		}
		order, ok := ledger.Order("o1")
		if !ok || order.Status != impl.OrderPending {
			t.Fatalf("Order(o1) after payload %d = %+v/%v, want the untouched pending order", i, order, ok)
		}
		if got := ledger.Generation(); got != 1 {
			t.Fatalf("Generation() after payload %d = %d, want 1", i, got)
		}
	}
}

func TestParallelGrantsForSeparateOrders(t *testing.T) {
	ledger := newPurchaseLedger(t)
	const orders = 6
	for i := 0; i < orders; i++ {
		orderID := fmt.Sprintf("order-%d", i)
		playerID := fmt.Sprintf("player-%d", i)
		purchaseOrder(t, ledger, impl.OrderSpec{
			OrderID: orderID, PlayerID: playerID, SeasonID: "s1", ProductID: "pass", Quantity: 1, Price: 100,
		})
		payOrder(t, ledger, orderID, 100)
	}
	var wg sync.WaitGroup
	results := make(chan impl.GrantReport, orders)
	failures := make(chan error, orders)
	for i := 0; i < orders; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			report, err := ledger.Grant(fmt.Sprintf("order-%d", index))
			if err != nil {
				failures <- err
				return
			}
			results <- report
		}(i)
	}
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Fatalf("Grant: %v", err)
	}
	seen := make(map[string]bool)
	for report := range results {
		if report.Units != 1 || report.SeasonUnits != 1 {
			t.Fatalf("parallel grant = %+v, want one unit in the season", report)
		}
		if report.GrantID == "" {
			t.Fatalf("parallel grant = %+v, want a grant identifier", report)
		}
		if seen[report.OrderID] {
			t.Fatalf("duplicate grant for order %s", report.OrderID)
		}
		seen[report.OrderID] = true
	}
	if len(seen) != orders {
		t.Fatalf("collected %d grants, want %d", len(seen), orders)
	}
	if got := ledger.GrantCount(); got != orders {
		t.Fatalf("GrantCount() = %d, want %d", got, orders)
	}
	if got := ledger.Stats().Grants; got != orders {
		t.Fatalf("Stats().Grants = %d, want %d", got, orders)
	}
	if got := ledger.Stats().Rejected; got != 0 {
		t.Fatalf("Stats().Rejected = %d, want 0", got)
	}
	if got := ledger.StatusCount(impl.OrderGranted); got != orders {
		t.Fatalf("StatusCount(granted) = %d, want %d", got, orders)
	}
	for i := 0; i < orders; i++ {
		orderID := fmt.Sprintf("order-%d", i)
		playerID := fmt.Sprintf("player-%d", i)
		grant, ok := ledger.GrantRecord(orderID)
		if !ok || grant.Units != 1 {
			t.Fatalf("GrantRecord(%s) = %+v/%v, want one unit", orderID, grant, ok)
		}
		if got := ledger.PlayerGrants(playerID); len(got) != 1 {
			t.Fatalf("PlayerGrants(%s) = %+v, want one grant", playerID, got)
		}
	}
}
