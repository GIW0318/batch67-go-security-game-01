package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-friend-gift-ledger"
)

func giftTestConfig() impl.GiftConfig {
	return impl.GiftConfig{
		MaxGifts:        32,
		DailySendLimit:  3,
		DailyClaimLimit: 3,
		GiftTTL:         2,
		MaxBatch:        4,
		ExpireBudget:    4,
		PruneBudget:     2,
	}
}

func newGiftLedger(t *testing.T) *impl.FriendGiftLedger {
	t.Helper()
	return impl.NewFriendGiftLedger(giftTestConfig())
}

func mustSendGift(t *testing.T, l *impl.FriendGiftLedger, giftID, senderID, recipientID, item string, quantity int) impl.Gift {
	t.Helper()
	gift, err := l.Send(impl.GiftRequest{GiftID: giftID, SenderID: senderID, RecipientID: recipientID, Item: item, Quantity: quantity})
	if err != nil {
		t.Fatalf("Send(%s, %s, %s): %v", giftID, senderID, recipientID, err)
	}
	return gift
}

func mustClaimGift(t *testing.T, l *impl.FriendGiftLedger, giftID, recipientID string) impl.Gift {
	t.Helper()
	gift, err := l.Claim(giftID, recipientID)
	if err != nil {
		t.Fatalf("Claim(%s, %s): %v", giftID, recipientID, err)
	}
	return gift
}

func TestNewGiftLedgerReportsEmptyState(t *testing.T) {
	l := newGiftLedger(t)
	if got := l.Config(); got != giftTestConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, giftTestConfig())
	}
	if got := l.Day(); got != 0 {
		t.Fatalf("Day() = %d, want 0", got)
	}
	if got := l.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := l.TotalCount(); got != 0 {
		t.Fatalf("TotalCount() = %d, want 0", got)
	}
	if got := l.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	if got := l.ClaimedCount(); got != 0 {
		t.Fatalf("ClaimedCount() = %d, want 0", got)
	}
	if got := l.ExpiredCount(); got != 0 {
		t.Fatalf("ExpiredCount() = %d, want 0", got)
	}
	if _, ok := l.Gift("gift-1"); ok {
		t.Fatal("Gift reported a gift that was never sent")
	}
	if got := l.SentBy("alice"); len(got) != 0 {
		t.Fatalf("SentBy(alice) = %+v, want no gifts", got)
	}
	if got := l.ReceivedBy("bob"); len(got) != 0 {
		t.Fatalf("ReceivedBy(bob) = %+v, want no gifts", got)
	}
	sendQuota := l.DailySendQuota("alice", "bob", 0)
	if sendQuota.SenderID != "alice" || sendQuota.RecipientID != "bob" || sendQuota.Day != 0 || sendQuota.Used != 0 || sendQuota.Limit != 3 || sendQuota.Left != 3 {
		t.Fatalf("DailySendQuota(alice, bob, 0) = %+v, want an untouched quota", sendQuota)
	}
	claimQuota := l.DailyClaimQuota("bob", 0)
	if claimQuota.PlayerID != "bob" || claimQuota.Day != 0 || claimQuota.Used != 0 || claimQuota.Limit != 3 || claimQuota.Left != 3 {
		t.Fatalf("DailyClaimQuota(bob, 0) = %+v, want an untouched quota", claimQuota)
	}
	stats := l.Stats()
	if stats.Gifts != 0 || stats.Unclaimed != 0 || stats.Claimed != 0 || stats.Expired != 0 || stats.Generation != 1 || stats.Day != 0 {
		t.Fatalf("Stats() = %+v, want an empty ledger", stats)
	}
	first := mustSendGift(t, l, "gift-1", "alice", "bob", "sword", 2)
	if first.GiftID != "gift-1" || first.SenderID != "alice" || first.RecipientID != "bob" || first.Item != "sword" || first.Quantity != 2 {
		t.Fatalf("first gift = %+v, want gift-1 from alice to bob", first)
	}
	if first.Day != 0 || first.Expires != 2 || first.Status != impl.GiftSent || first.Sequence != 1 || first.Generation != 1 {
		t.Fatalf("first gift = %+v, want a sent gift expiring on day 2", first)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	l := newGiftLedger(t)
	base := l.Config()
	invalid := []impl.GiftConfig{
		{MaxGifts: 0, DailySendLimit: 3, DailyClaimLimit: 3, GiftTTL: 2, MaxBatch: 4, ExpireBudget: 4, PruneBudget: 2},
		{MaxGifts: 32, DailySendLimit: 0, DailyClaimLimit: 3, GiftTTL: 2, MaxBatch: 4, ExpireBudget: 4, PruneBudget: 2},
		{MaxGifts: 32, DailySendLimit: 3, DailyClaimLimit: 0, GiftTTL: 2, MaxBatch: 4, ExpireBudget: 4, PruneBudget: 2},
		{MaxGifts: 32, DailySendLimit: 3, DailyClaimLimit: 3, GiftTTL: 0, MaxBatch: 4, ExpireBudget: 4, PruneBudget: 2},
		{MaxGifts: 32, DailySendLimit: 3, DailyClaimLimit: 3, GiftTTL: 2, MaxBatch: 0, ExpireBudget: 4, PruneBudget: 2},
		{MaxGifts: 32, DailySendLimit: 3, DailyClaimLimit: 3, GiftTTL: 2, MaxBatch: 4, ExpireBudget: 0, PruneBudget: 2},
		{MaxGifts: 32, DailySendLimit: 3, DailyClaimLimit: 3, GiftTTL: 2, MaxBatch: 4, ExpireBudget: 4, PruneBudget: 0},
	}
	for i, cfg := range invalid {
		if err := l.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := l.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := l.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
	if err := l.AdvanceDay(0); !errors.Is(err, impl.ErrDayBackwards) {
		t.Fatalf("AdvanceDay(0) = %v, want ErrDayBackwards", err)
	}
	if err := l.AdvanceDay(2); err != nil {
		t.Fatalf("AdvanceDay(2): %v", err)
	}
	if got := l.Day(); got != 2 {
		t.Fatalf("Day() = %d, want 2", got)
	}
	if err := l.AdvanceDay(1); !errors.Is(err, impl.ErrDayBackwards) {
		t.Fatalf("AdvanceDay(1) = %v, want ErrDayBackwards", err)
	}
	if err := l.AdvanceDay(2); !errors.Is(err, impl.ErrDayBackwards) {
		t.Fatalf("AdvanceDay(2) again = %v, want ErrDayBackwards", err)
	}
	if got := l.Day(); got != 2 {
		t.Fatalf("Day() after rejected advances = %d, want 2", got)
	}
}

func TestConfigureAppliesBoundsAndKeepsGifts(t *testing.T) {
	l := newGiftLedger(t)
	mustSendGift(t, l, "gift-1", "alice", "bob", "sword", 1)
	tight := impl.GiftConfig{
		MaxGifts:        2,
		DailySendLimit:  1,
		DailyClaimLimit: 1,
		GiftTTL:         1,
		MaxBatch:        2,
		ExpireBudget:    1,
		PruneBudget:     1,
	}
	if err := l.Configure(tight); err != nil {
		t.Fatalf("Configure(tight): %v", err)
	}
	if got := l.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := l.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	stored, ok := l.Gift("gift-1")
	if !ok || stored.Status != impl.GiftSent || stored.Quantity != 1 {
		t.Fatalf("Gift(gift-1) = %+v/%v, want the sent gift", stored, ok)
	}
	if _, err := l.Send(impl.GiftRequest{GiftID: "gift-2", SenderID: "alice", RecipientID: "bob", Item: "shield", Quantity: 1}); !errors.Is(err, impl.ErrSendQuota) {
		t.Fatalf("second gift to the same recipient = %v, want ErrSendQuota", err)
	}
	second := mustSendGift(t, l, "gift-2", "alice", "carol", "shield", 1)
	if second.Sequence != 2 || second.Expires != 1 {
		t.Fatalf("second gift = %+v, want sequence 2 expiring on day 1", second)
	}
	if _, err := l.Send(impl.GiftRequest{GiftID: "gift-3", SenderID: "carol", RecipientID: "bob", Item: "ring", Quantity: 1}); !errors.Is(err, impl.ErrGiftCapacity) {
		t.Fatalf("third gift past capacity = %v, want ErrGiftCapacity", err)
	}
}

func TestSendCreatesGiftAndConsumesSendQuota(t *testing.T) {
	l := newGiftLedger(t)
	first := mustSendGift(t, l, "gift-1", "alice", "bob", "sword", 2)
	if first.GiftID != "gift-1" || first.Day != 0 || first.Expires != 2 || first.Status != impl.GiftSent || first.Sequence != 1 {
		t.Fatalf("first gift = %+v, want a sent gift expiring on day 2", first)
	}
	quota := l.DailySendQuota("alice", "bob", 0)
	if quota.Used != 1 || quota.Limit != 3 || quota.Left != 2 {
		t.Fatalf("DailySendQuota after one gift = %+v, want one of three used", quota)
	}
	if got := l.DailyClaimQuota("bob", 0).Used; got != 0 {
		t.Fatalf("DailyClaimQuota(bob) used = %d, want 0", got)
	}
	if got := l.SentBy("alice"); len(got) != 1 || got[0].GiftID != "gift-1" {
		t.Fatalf("SentBy(alice) = %+v, want gift-1", got)
	}
	if got := l.ReceivedBy("bob"); len(got) != 1 || got[0].GiftID != "gift-1" {
		t.Fatalf("ReceivedBy(bob) = %+v, want gift-1", got)
	}
	if got := l.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() = %d, want 1", got)
	}
	stats := l.Stats()
	if stats.Gifts != 1 || stats.Unclaimed != 1 || stats.Claimed != 0 || stats.SentTotal != 1 {
		t.Fatalf("Stats() = %+v, want one unclaimed gift", stats)
	}
	mustSendGift(t, l, "gift-2", "alice", "bob", "shield", 1)
	mustSendGift(t, l, "gift-3", "alice", "bob", "ring", 1)
	if quota := l.DailySendQuota("alice", "bob", 0); quota.Used != 3 || quota.Left != 0 {
		t.Fatalf("DailySendQuota after three gifts = %+v, want the quota exhausted", quota)
	}
	if _, err := l.Send(impl.GiftRequest{GiftID: "gift-4", SenderID: "alice", RecipientID: "bob", Item: "gem", Quantity: 1}); !errors.Is(err, impl.ErrSendQuota) {
		t.Fatalf("fourth gift to the same recipient = %v, want ErrSendQuota", err)
	}
	if got := l.TotalCount(); got != 3 {
		t.Fatalf("TotalCount() = %d, want 3", got)
	}
}

func TestSendBatchValidatesAndSends(t *testing.T) {
	l := newGiftLedger(t)
	report, err := l.SendBatch([]impl.GiftRequest{
		{GiftID: "gift-1", SenderID: "alice", RecipientID: "bob", Item: "sword", Quantity: 1},
		{GiftID: "gift-2", SenderID: "bob", RecipientID: "alice", Item: "shield", Quantity: 2},
	})
	if err != nil {
		t.Fatalf("SendBatch(valid): %v", err)
	}
	if report.Sent != 2 {
		t.Fatalf("SendBatch(valid) = %+v, want two sent", report)
	}
	if got := l.DailySendQuota("alice", "bob", 0).Used; got != 1 {
		t.Fatalf("alice to bob quota used = %d, want 1", got)
	}
	if got := l.DailySendQuota("bob", "alice", 0).Used; got != 1 {
		t.Fatalf("bob to alice quota used = %d, want 1", got)
	}
	if got := l.TotalCount(); got != 2 {
		t.Fatalf("TotalCount() = %d, want 2", got)
	}
	if _, err := l.SendBatch([]impl.GiftRequest{
		{GiftID: "gift-3", SenderID: "alice", RecipientID: "bob", Item: "ring", Quantity: 1},
		{GiftID: "gift-3", SenderID: "carol", RecipientID: "dave", Item: "ring", Quantity: 1},
	}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("batch with a duplicated identifier = %v, want ErrInvalidArgument", err)
	}
	if _, ok := l.Gift("gift-3"); ok {
		t.Fatal("duplicated batch applied its first entry")
	}
	over := make([]impl.GiftRequest, 5)
	for i := range over {
		over[i] = impl.GiftRequest{GiftID: fmt.Sprintf("gift-x%d", i), SenderID: fmt.Sprintf("sender-%d", i), RecipientID: "bob", Item: "gem", Quantity: 1}
	}
	if _, err := l.SendBatch(over); !errors.Is(err, impl.ErrBatchBudget) {
		t.Fatalf("oversized send batch = %v, want ErrBatchBudget", err)
	}
	if _, err := l.SendBatch([]impl.GiftRequest{
		{GiftID: "gift-4", SenderID: "alice", RecipientID: "carol", Item: "gem", Quantity: 1},
		{GiftID: "gift-5", SenderID: "alice", RecipientID: "alice", Item: "gem", Quantity: 1},
	}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("batch with the same sender and recipient = %v, want ErrInvalidArgument", err)
	}
	if _, ok := l.Gift("gift-4"); ok {
		t.Fatal("rejected batch applied its first entry")
	}
	if got := l.TotalCount(); got != 2 {
		t.Fatalf("TotalCount() after rejected batches = %d, want 2", got)
	}
}

func TestClaimTransfersGiftAndConsumesClaimQuota(t *testing.T) {
	l := newGiftLedger(t)
	mustSendGift(t, l, "gift-1", "alice", "bob", "sword", 2)
	claimed := mustClaimGift(t, l, "gift-1", "bob")
	if claimed.Status != impl.GiftClaimed || claimed.GiftID != "gift-1" {
		t.Fatalf("Claim(gift-1) = %+v, want a claimed gift", claimed)
	}
	quota := l.DailyClaimQuota("bob", 0)
	if quota.Used != 1 || quota.Left != 2 {
		t.Fatalf("DailyClaimQuota(bob) = %+v, want one of three used", quota)
	}
	if got := l.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	if got := l.ClaimedCount(); got != 1 {
		t.Fatalf("ClaimedCount() = %d, want 1", got)
	}
	if got := l.Stats().ClaimedTotal; got != 1 {
		t.Fatalf("ClaimedTotal = %d, want 1", got)
	}
	if _, err := l.Claim("gift-1", "bob"); !errors.Is(err, impl.ErrGiftState) {
		t.Fatalf("second Claim(gift-1) = %v, want ErrGiftState", err)
	}
	if _, err := l.Claim("gift-ghost", "bob"); !errors.Is(err, impl.ErrGiftMissing) {
		t.Fatalf("Claim(unknown) = %v, want ErrGiftMissing", err)
	}
}

func TestClaimBatchClaimsMultipleGifts(t *testing.T) {
	l := newGiftLedger(t)
	mustSendGift(t, l, "gift-1", "alice", "bob", "sword", 1)
	mustSendGift(t, l, "gift-2", "carol", "bob", "shield", 1)
	mustSendGift(t, l, "gift-3", "dave", "bob", "ring", 1)
	report, err := l.ClaimBatch([]impl.ClaimRequest{{GiftID: "gift-1", RecipientID: "bob"}, {GiftID: "gift-2", RecipientID: "bob"}})
	if err != nil {
		t.Fatalf("ClaimBatch(valid): %v", err)
	}
	if report.Claimed != 2 {
		t.Fatalf("ClaimBatch(valid) = %+v, want two claimed", report)
	}
	quota := l.DailyClaimQuota("bob", 0)
	if quota.Used != 2 || quota.Left != 1 {
		t.Fatalf("DailyClaimQuota(bob) = %+v, want two of three used", quota)
	}
	if _, err := l.ClaimBatch([]impl.ClaimRequest{{GiftID: "gift-3", RecipientID: "bob"}, {GiftID: "gift-1", RecipientID: "bob"}}); !errors.Is(err, impl.ErrGiftState) {
		t.Fatalf("batch with an already claimed gift = %v, want ErrGiftState", err)
	}
	if stored, ok := l.Gift("gift-3"); !ok || stored.Status != impl.GiftSent {
		t.Fatalf("Gift(gift-3) = %+v/%v, want it still sent", stored, ok)
	}
	if got := l.DailyClaimQuota("bob", 0).Used; got != 2 {
		t.Fatalf("DailyClaimQuota after a rejected batch = %d, want 2", got)
	}
	if _, err := l.ClaimBatch([]impl.ClaimRequest{{GiftID: "gift-3", RecipientID: "bob"}, {GiftID: "gift-3", RecipientID: "bob"}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("batch with a duplicated identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.ClaimBatch(nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty claim batch = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.ClaimBatch([]impl.ClaimRequest{{GiftID: "gift-3", RecipientID: "bob"}, {GiftID: "gift-2", RecipientID: "bob"}, {GiftID: "gift-1", RecipientID: "bob"}, {GiftID: "gift-2", RecipientID: "bob"}, {GiftID: "gift-1", RecipientID: "bob"}}); !errors.Is(err, impl.ErrBatchBudget) {
		t.Fatalf("oversized claim batch = %v, want ErrBatchBudget", err)
	}
}

func TestRevokeOnlyBySender(t *testing.T) {
	l := newGiftLedger(t)
	mustSendGift(t, l, "gift-1", "alice", "bob", "sword", 1)
	if _, err := l.Revoke("gift-1", "bob"); !errors.Is(err, impl.ErrNotSender) {
		t.Fatalf("Revoke by the recipient = %v, want ErrNotSender", err)
	}
	revoked, err := l.Revoke("gift-1", "alice")
	if err != nil {
		t.Fatalf("Revoke(gift-1): %v", err)
	}
	if revoked.Status != impl.GiftRevoked {
		t.Fatalf("Revoke(gift-1) = %+v, want a revoked gift", revoked)
	}
	if _, err := l.Revoke("gift-1", "alice"); !errors.Is(err, impl.ErrGiftState) {
		t.Fatalf("second Revoke(gift-1) = %v, want ErrGiftState", err)
	}
	if _, err := l.Claim("gift-1", "bob"); !errors.Is(err, impl.ErrGiftState) {
		t.Fatalf("Claim of a revoked gift = %v, want ErrGiftState", err)
	}
	sent := l.SentBy("alice")
	if len(sent) != 1 || sent[0].Status != impl.GiftRevoked {
		t.Fatalf("SentBy(alice) = %+v, want the revoked gift retained", sent)
	}
	if got := l.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	if got := l.Stats().RevokedTotal; got != 1 {
		t.Fatalf("RevokedTotal = %d, want 1", got)
	}
}

func TestExpireMarksStaleGifts(t *testing.T) {
	l := newGiftLedger(t)
	mustSendGift(t, l, "gift-1", "alice", "bob", "sword", 1)
	mustSendGift(t, l, "gift-2", "carol", "bob", "shield", 1)
	if err := l.AdvanceDay(2); err != nil {
		t.Fatalf("AdvanceDay(2): %v", err)
	}
	report, err := l.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if report.Day != 2 || report.Examined != 2 || report.Expired != 2 || report.Retained != 0 || report.BudgetLeft != 2 {
		t.Fatalf("Expire = %+v, want two expired gifts on day 2", report)
	}
	if got := l.LastExpire(); got != report {
		t.Fatalf("LastExpire() = %+v, want the latest pass", got)
	}
	for _, giftID := range []string{"gift-1", "gift-2"} {
		stored, ok := l.Gift(giftID)
		if !ok || stored.Status != impl.GiftExpired {
			t.Fatalf("Gift(%s) = %+v/%v, want an expired gift", giftID, stored, ok)
		}
	}
	if _, err := l.Claim("gift-1", "bob"); !errors.Is(err, impl.ErrGiftState) {
		t.Fatalf("Claim of an expired gift = %v, want ErrGiftState", err)
	}
	mustSendGift(t, l, "gift-3", "dave", "bob", "ring", 1)
	report, err = l.Expire()
	if err != nil {
		t.Fatalf("second Expire: %v", err)
	}
	if report.Examined != 1 || report.Expired != 0 || report.Retained != 1 || report.BudgetLeft != 3 {
		t.Fatalf("second Expire = %+v, want one retained live gift", report)
	}
	stats := l.Stats()
	if stats.ExpiredTotal != 2 || stats.Unclaimed != 1 || stats.Expired != 2 {
		t.Fatalf("Stats() = %+v, want two expired and one unclaimed", stats)
	}
}

func TestSendRejectsInvalidAndOverQuota(t *testing.T) {
	l := newGiftLedger(t)
	bad := []impl.GiftRequest{
		{GiftID: "", SenderID: "alice", RecipientID: "bob", Item: "sword", Quantity: 1},
		{GiftID: "gift-1", SenderID: "", RecipientID: "bob", Item: "sword", Quantity: 1},
		{GiftID: "gift-1", SenderID: "alice", RecipientID: "", Item: "sword", Quantity: 1},
		{GiftID: "gift-1", SenderID: "alice", RecipientID: "bob", Item: "", Quantity: 1},
		{GiftID: "gift-1", SenderID: "alice", RecipientID: "bob", Item: "sword", Quantity: 0},
	}
	for i, req := range bad {
		if _, err := l.Send(req); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Send(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	if _, err := l.Send(impl.GiftRequest{GiftID: "gift-1", SenderID: "alice", RecipientID: "alice", Item: "sword", Quantity: 1}); !errors.Is(err, impl.ErrSamePlayer) {
		t.Fatalf("Send to self = %v, want ErrSamePlayer", err)
	}
	mustSendGift(t, l, "gift-1", "alice", "bob", "sword", 1)
	if _, err := l.Send(impl.GiftRequest{GiftID: "gift-1", SenderID: "alice", RecipientID: "carol", Item: "sword", Quantity: 1}); !errors.Is(err, impl.ErrGiftExists) {
		t.Fatalf("duplicate gift identifier = %v, want ErrGiftExists", err)
	}
	mustSendGift(t, l, "gift-2", "alice", "bob", "shield", 1)
	mustSendGift(t, l, "gift-3", "alice", "bob", "ring", 1)
	if _, err := l.Send(impl.GiftRequest{GiftID: "gift-4", SenderID: "alice", RecipientID: "bob", Item: "gem", Quantity: 1}); !errors.Is(err, impl.ErrSendQuota) {
		t.Fatalf("fourth gift to the same recipient = %v, want ErrSendQuota", err)
	}
	if got := l.TotalCount(); got != 3 {
		t.Fatalf("TotalCount() = %d, want 3", got)
	}
	small := impl.NewFriendGiftLedger(impl.GiftConfig{
		MaxGifts:        2,
		DailySendLimit:  3,
		DailyClaimLimit: 3,
		GiftTTL:         2,
		MaxBatch:        4,
		ExpireBudget:    4,
		PruneBudget:     2,
	})
	mustSendGift(t, small, "gift-1", "alice", "bob", "sword", 1)
	mustSendGift(t, small, "gift-2", "alice", "carol", "shield", 1)
	if _, err := small.Send(impl.GiftRequest{GiftID: "gift-3", SenderID: "alice", RecipientID: "dave", Item: "ring", Quantity: 1}); !errors.Is(err, impl.ErrGiftCapacity) {
		t.Fatalf("third gift past capacity = %v, want ErrGiftCapacity", err)
	}
}

func TestClaimRejectsWrongRecipientAndExpired(t *testing.T) {
	cfg := giftTestConfig()
	cfg.DailyClaimLimit = 2
	l := impl.NewFriendGiftLedger(cfg)
	mustSendGift(t, l, "gift-1", "alice", "bob", "sword", 1)
	mustSendGift(t, l, "gift-2", "carol", "bob", "shield", 1)
	mustSendGift(t, l, "gift-3", "dave", "bob", "ring", 1)
	if _, err := l.Claim("gift-1", "carol"); !errors.Is(err, impl.ErrNotRecipient) {
		t.Fatalf("Claim by a non-recipient = %v, want ErrNotRecipient", err)
	}
	if _, err := l.Claim("gift-ghost", "bob"); !errors.Is(err, impl.ErrGiftMissing) {
		t.Fatalf("Claim(unknown) = %v, want ErrGiftMissing", err)
	}
	mustClaimGift(t, l, "gift-1", "bob")
	if _, err := l.Claim("gift-1", "bob"); !errors.Is(err, impl.ErrGiftState) {
		t.Fatalf("second Claim(gift-1) = %v, want ErrGiftState", err)
	}
	mustClaimGift(t, l, "gift-2", "bob")
	if quota := l.DailyClaimQuota("bob", 0); quota.Used != 2 || quota.Left != 0 {
		t.Fatalf("DailyClaimQuota(bob) = %+v, want the quota exhausted", quota)
	}
	if _, err := l.Claim("gift-3", "bob"); !errors.Is(err, impl.ErrClaimQuota) {
		t.Fatalf("Claim past the daily quota = %v, want ErrClaimQuota", err)
	}
	if stored, ok := l.Gift("gift-3"); !ok || stored.Status != impl.GiftSent {
		t.Fatalf("Gift(gift-3) = %+v/%v, want it still sent", stored, ok)
	}
	mustSendGift(t, l, "gift-4", "erin", "bob", "gem", 1)
	if err := l.AdvanceDay(2); err != nil {
		t.Fatalf("AdvanceDay(2): %v", err)
	}
	if _, err := l.Claim("gift-4", "bob"); !errors.Is(err, impl.ErrGiftExpired) {
		t.Fatalf("Claim of an expired gift = %v, want ErrGiftExpired", err)
	}
	if got := l.DailyClaimQuota("bob", 0).Used; got != 2 {
		t.Fatalf("DailyClaimQuota after rejected claims = %d, want 2", got)
	}
}

func TestDailyQuotaIndexReportsUsedAndLeft(t *testing.T) {
	l := newGiftLedger(t)
	mustSendGift(t, l, "gift-1", "alice", "bob", "sword", 1)
	mustSendGift(t, l, "gift-2", "alice", "bob", "shield", 1)
	mustSendGift(t, l, "gift-3", "alice", "carol", "ring", 1)
	mustSendGift(t, l, "gift-4", "bob", "carol", "gem", 1)
	if quota := l.DailySendQuota("alice", "bob", 0); quota.Used != 2 || quota.Limit != 3 || quota.Left != 1 {
		t.Fatalf("DailySendQuota(alice, bob) = %+v, want two of three used", quota)
	}
	if quota := l.DailySendQuota("alice", "carol", 0); quota.Used != 1 || quota.Left != 2 {
		t.Fatalf("DailySendQuota(alice, carol) = %+v, want one of three used", quota)
	}
	if quota := l.DailySendQuota("bob", "carol", 0); quota.Used != 1 || quota.Left != 2 {
		t.Fatalf("DailySendQuota(bob, carol) = %+v, want one of three used", quota)
	}
	mustClaimGift(t, l, "gift-1", "bob")
	mustClaimGift(t, l, "gift-2", "bob")
	mustClaimGift(t, l, "gift-3", "carol")
	if quota := l.DailyClaimQuota("bob", 0); quota.Used != 2 || quota.Left != 1 {
		t.Fatalf("DailyClaimQuota(bob) = %+v, want two of three used", quota)
	}
	if quota := l.DailyClaimQuota("carol", 0); quota.Used != 1 || quota.Left != 2 {
		t.Fatalf("DailyClaimQuota(carol) = %+v, want one of three used", quota)
	}
	if err := l.AdvanceDay(1); err != nil {
		t.Fatalf("AdvanceDay(1): %v", err)
	}
	if quota := l.DailySendQuota("alice", "bob", 1); quota.Used != 0 || quota.Left != 3 {
		t.Fatalf("DailySendQuota on day 1 = %+v, want a fresh quota", quota)
	}
	if quota := l.DailyClaimQuota("bob", 0); quota.Used != 2 {
		t.Fatalf("DailyClaimQuota for day 0 after advancing = %+v, want the historical count", quota)
	}
	mustSendGift(t, l, "gift-5", "alice", "bob", "sword", 1)
	if quota := l.DailySendQuota("alice", "bob", 1); quota.Used != 1 || quota.Left != 2 {
		t.Fatalf("DailySendQuota on day 1 after a gift = %+v, want one of three used", quota)
	}
}

func TestPruneRemovesTerminalGifts(t *testing.T) {
	cfg := giftTestConfig()
	cfg.MaxGifts = 12
	cfg.DailyClaimLimit = 6
	cfg.PruneBudget = 2
	l := impl.NewFriendGiftLedger(cfg)
	mustSendGift(t, l, "gift-1", "alice", "bob", "sword", 1)
	mustSendGift(t, l, "gift-2", "carol", "bob", "shield", 1)
	mustSendGift(t, l, "gift-3", "dave", "bob", "ring", 1)
	mustSendGift(t, l, "gift-4", "erin", "bob", "gem", 1)
	mustSendGift(t, l, "gift-5", "alice", "bob", "potion", 1)
	mustSendGift(t, l, "gift-6", "carol", "bob", "scroll", 1)
	for _, giftID := range []string{"gift-1", "gift-2", "gift-3", "gift-4"} {
		mustClaimGift(t, l, giftID, "bob")
	}
	if _, err := l.Revoke("gift-5", "alice"); err != nil {
		t.Fatalf("Revoke(gift-5): %v", err)
	}
	first, err := l.Prune()
	if err != nil {
		t.Fatalf("Prune(first): %v", err)
	}
	if first.Removed != 2 || first.Remaining != 3 || first.Generation != 1 {
		t.Fatalf("first Prune = %+v, want two removed and three remaining", first)
	}
	if got := l.LastPrune(); got != first {
		t.Fatalf("LastPrune() = %+v, want the first pass", got)
	}
	if _, ok := l.Gift("gift-1"); ok {
		t.Fatal("Gift(gift-1) survived the first prune")
	}
	if _, ok := l.Gift("gift-2"); ok {
		t.Fatal("Gift(gift-2) survived the first prune")
	}
	second, err := l.Prune()
	if err != nil {
		t.Fatalf("Prune(second): %v", err)
	}
	if second.Removed != 2 || second.Remaining != 1 {
		t.Fatalf("second Prune = %+v, want two removed and one remaining", second)
	}
	if _, ok := l.Gift("gift-4"); ok {
		t.Fatal("Gift(gift-4) survived the second prune")
	}
	third, err := l.Prune()
	if err != nil {
		t.Fatalf("Prune(third): %v", err)
	}
	if third.Removed != 1 || third.Remaining != 0 {
		t.Fatalf("third Prune = %+v, want the revoked gift removed", third)
	}
	if _, ok := l.Gift("gift-6"); !ok {
		t.Fatal("Gift(gift-6) was removed while still sent")
	}
	if got := l.TotalCount(); got != 1 {
		t.Fatalf("TotalCount() = %d, want 1", got)
	}
	if quota := l.DailyClaimQuota("bob", 0); quota.Used != 4 || quota.Left != 2 {
		t.Fatalf("DailyClaimQuota(bob) after prune = %+v, want the quota count retained", quota)
	}
	stats := l.Stats()
	if stats.Gifts != 1 || stats.Unclaimed != 1 || stats.PrunedTotal != 5 {
		t.Fatalf("Stats() = %+v, want one retained gift and five pruned", stats)
	}
}

func TestSnapshotRestorePreservesGiftsAndQuota(t *testing.T) {
	l := newGiftLedger(t)
	mustSendGift(t, l, "gift-1", "alice", "bob", "sword", 1)
	mustSendGift(t, l, "gift-2", "carol", "bob", "shield", 1)
	mustClaimGift(t, l, "gift-1", "bob")
	if _, err := l.Revoke("gift-2", "carol"); err != nil {
		t.Fatalf("Revoke(gift-2): %v", err)
	}
	mustSendGift(t, l, "gift-3", "alice", "bob", "ring", 1)
	if err := l.AdvanceDay(2); err != nil {
		t.Fatalf("AdvanceDay(2): %v", err)
	}
	mustSendGift(t, l, "gift-4", "dave", "bob", "gem", 1)
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	fresh := impl.NewFriendGiftLedger(impl.GiftConfig{
		MaxGifts:        1,
		DailySendLimit:  1,
		DailyClaimLimit: 1,
		GiftTTL:         1,
		MaxBatch:        1,
		ExpireBudget:    1,
		PruneBudget:     1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != giftTestConfig() {
		t.Fatalf("Config() after restore = %+v, want the snapshotted bounds", got)
	}
	if got := fresh.Day(); got != 2 {
		t.Fatalf("Day() after restore = %d, want 2", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.TotalCount(); got != 4 {
		t.Fatalf("TotalCount() after restore = %d, want 4", got)
	}
	claimed, ok := fresh.Gift("gift-1")
	if !ok || claimed.Status != impl.GiftClaimed || claimed.Day != 0 {
		t.Fatalf("Gift(gift-1) after restore = %+v/%v, want the claimed gift", claimed, ok)
	}
	revoked, ok := fresh.Gift("gift-2")
	if !ok || revoked.Status != impl.GiftRevoked {
		t.Fatalf("Gift(gift-2) after restore = %+v/%v, want the revoked gift", revoked, ok)
	}
	pending, ok := fresh.Gift("gift-3")
	if !ok || pending.Status != impl.GiftSent || pending.Expires != 2 {
		t.Fatalf("Gift(gift-3) after restore = %+v/%v, want the pending gift", pending, ok)
	}
	if quota := fresh.DailySendQuota("alice", "bob", 0); quota.Used != 2 || quota.Left != 1 {
		t.Fatalf("DailySendQuota after restore = %+v, want two of three used", quota)
	}
	if quota := fresh.DailySendQuota("alice", "bob", 2); quota.Used != 0 || quota.Left != 3 {
		t.Fatalf("DailySendQuota on day 2 after restore = %+v, want a fresh quota", quota)
	}
	if quota := fresh.DailyClaimQuota("bob", 0); quota.Used != 1 || quota.Left != 2 {
		t.Fatalf("DailyClaimQuota after restore = %+v, want one of three used", quota)
	}
	if got := fresh.SentBy("alice"); len(got) != 2 || got[0].GiftID != "gift-1" || got[1].GiftID != "gift-3" {
		t.Fatalf("SentBy(alice) after restore = %+v, want gift-1 then gift-3", got)
	}
	next := mustClaimGift(t, fresh, "gift-4", "bob")
	if next.Status != impl.GiftClaimed {
		t.Fatalf("Claim(gift-4) after restore = %+v, want claimed", next)
	}
	mustSendGift(t, fresh, "gift-5", "alice", "bob", "sword", 1)
	if quota := fresh.DailySendQuota("alice", "bob", 2); quota.Used != 1 || quota.Left != 2 {
		t.Fatalf("DailySendQuota on day 2 = %+v, want one of three used", quota)
	}
	if err := fresh.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(corrupt) = %v, want ErrBadSnapshot", err)
	}
	if got := fresh.TotalCount(); got != 5 {
		t.Fatalf("TotalCount after rejected restore = %d, want 5", got)
	}
	if got := fresh.ClaimedCount(); got != 2 {
		t.Fatalf("ClaimedCount after rejected restore = %d, want 2", got)
	}
	if err := fresh.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(nil) = %v, want ErrBadSnapshot", err)
	}
	if got := fresh.Day(); got != 2 {
		t.Fatalf("Day after rejected restores = %d, want 2", got)
	}
}

func TestConcurrentClaimDistinctGifts(t *testing.T) {
	cfg := giftTestConfig()
	cfg.DailyClaimLimit = 8
	cfg.MaxGifts = 16
	l := impl.NewFriendGiftLedger(cfg)
	const count = 6
	for i := 0; i < count; i++ {
		mustSendGift(t, l, fmt.Sprintf("gift-%d", i), fmt.Sprintf("sender-%d", i), "bob", "sword", 1)
	}
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			giftID := fmt.Sprintf("gift-%d", index)
			gift, err := l.Claim(giftID, "bob")
			if err != nil {
				failures <- fmt.Errorf("Claim(%s): %w", giftID, err)
				return
			}
			if gift.Status != impl.GiftClaimed {
				failures <- fmt.Errorf("Claim(%s) = %+v, want claimed", giftID, gift)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent claim: %v", err)
	}
	if got := l.ClaimedCount(); got != count {
		t.Fatalf("ClaimedCount() = %d, want %d", got, count)
	}
	if got := l.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	quota := l.DailyClaimQuota("bob", 0)
	if quota.Used != count || quota.Left != 2 {
		t.Fatalf("DailyClaimQuota(bob) = %+v, want %d of eight used", quota, count)
	}
	if got := l.Stats().ClaimedTotal; got != count {
		t.Fatalf("ClaimedTotal = %d, want %d", got, count)
	}
	for i := 0; i < count; i++ {
		giftID := fmt.Sprintf("gift-%d", i)
		stored, ok := l.Gift(giftID)
		if !ok || stored.Status != impl.GiftClaimed {
			t.Fatalf("Gift(%s) = %+v/%v, want claimed", giftID, stored, ok)
		}
	}
}
