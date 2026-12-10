package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-card-personalization-index"
)

func testCardConfig() impl.CardConfig {
	return impl.CardConfig{
		MaxCards:       8,
		BatchCap:       4,
		KeySetVersions: 3,
		SealBudget:     2,
	}
}

func newTestPersonalizer(t *testing.T, cfg impl.CardConfig) *impl.Personalizer {
	t.Helper()
	return impl.NewPersonalizer(cfg)
}

func openCardBatch(t *testing.T, personalizer *impl.Personalizer, batchID string, keySet uint64) impl.Batch {
	t.Helper()
	batch, err := personalizer.OpenBatch(batchID, keySet)
	if err != nil {
		t.Fatalf("OpenBatch(%s, %d): %v", batchID, keySet, err)
	}
	return batch
}

func personalizeCard(t *testing.T, personalizer *impl.Personalizer, cardID, batchID string) impl.Card {
	t.Helper()
	card, err := personalizer.Personalize(cardID, batchID)
	if err != nil {
		t.Fatalf("Personalize(%s, %s): %v", cardID, batchID, err)
	}
	return card
}

func activateCard(t *testing.T, personalizer *impl.Personalizer, cardID string, keySet uint64) impl.Card {
	t.Helper()
	card, err := personalizer.Activate(cardID, keySet)
	if err != nil {
		t.Fatalf("Activate(%s, %d): %v", cardID, keySet, err)
	}
	return card
}

func TestNewPersonalizerStartsEmpty(t *testing.T) {
	cfg := testCardConfig()
	personalizer := newTestPersonalizer(t, cfg)
	if got := personalizer.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := personalizer.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh index", got)
	}
	if got := personalizer.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh index", got)
	}
	if got := personalizer.CardCount(); got != 0 {
		t.Fatalf("CardCount() = %d, want no cards", got)
	}
	if got := personalizer.BatchCount(); got != 0 {
		t.Fatalf("BatchCount() = %d, want no batches", got)
	}
	if got := personalizer.BatchCardCount("batch-7"); got != 0 {
		t.Fatalf("BatchCardCount(batch-7) = %d, want 0", got)
	}
	if got := personalizer.BatchKeySet("batch-7"); got != 0 {
		t.Fatalf("BatchKeySet(batch-7) = %d, want 0 for an unknown batch", got)
	}
	if got := personalizer.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() = %d, want no tickets", got)
	}
	if _, ok := personalizer.Batch("batch-7"); ok {
		t.Fatal("Batch reported a batch that was never opened")
	}
	if _, ok := personalizer.Card("card-1"); ok {
		t.Fatal("Card reported a card that was never personalized")
	}
	if got := personalizer.Cards(); len(got) != 0 {
		t.Fatalf("Cards() = %+v, want no cards", got)
	}
	if got := personalizer.Batches(); len(got) != 0 {
		t.Fatalf("Batches() = %+v, want no batches", got)
	}
	if got := personalizer.CardsByBatch("batch-7"); len(got) != 0 {
		t.Fatalf("CardsByBatch(batch-7) = %+v, want no cards", got)
	}
	if got := personalizer.CardsByState(impl.CardActive); len(got) != 0 {
		t.Fatalf("CardsByState(active) = %+v, want no cards", got)
	}
	if got := personalizer.PendingRepersonalization(); len(got) != 0 {
		t.Fatalf("PendingRepersonalization() = %+v, want no cards", got)
	}
	if stats := personalizer.Stats(); stats.Cards != 0 || stats.Batches != 0 || stats.Personalizations != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want a fresh index", stats)
	}
	audit, err := personalizer.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Cards != 0 || audit.Batches != 0 || audit.Indexed != 0 || audit.Orphaned != 0 {
		t.Fatalf("Audit() = %+v, want an empty index", audit)
	}
	batch := openCardBatch(t, personalizer, "batch-7", 2)
	if batch.State != impl.BatchOpen || batch.KeySet != 2 || batch.Members != 0 || batch.Revision != 1 {
		t.Fatalf("OpenBatch = %+v, want an open batch at key set 2 and revision 1", batch)
	}
	if got := personalizer.BatchKeySet("batch-7"); got != 2 {
		t.Fatalf("BatchKeySet(batch-7) = %d, want 2", got)
	}
	if got := personalizer.BatchCount(); got != 1 {
		t.Fatalf("BatchCount() = %d, want 1", got)
	}
	card := personalizeCard(t, personalizer, "card-1", "batch-7")
	if card.State != impl.CardPersonalized || card.KeySet != 2 || card.BatchID != "batch-7" || card.Revision != 2 {
		t.Fatalf("Personalize = %+v, want a personalized card at key set 2 and revision 2", card)
	}
	if got := personalizer.BatchCardCount("batch-7"); got != 1 {
		t.Fatalf("BatchCardCount(batch-7) = %d, want 1", got)
	}
	if got := personalizer.CardsByBatch("batch-7"); len(got) != 1 || got[0].CardID != "card-1" {
		t.Fatalf("CardsByBatch(batch-7) = %+v, want card-1", got)
	}
	active := activateCard(t, personalizer, "card-1", 2)
	if active.State != impl.CardActive || active.Revision != 3 {
		t.Fatalf("Activate = %+v, want an active card at revision 3", active)
	}
	if stats := personalizer.Stats(); stats.Cards != 1 || stats.Batches != 1 || stats.Active != 1 || stats.Personalizations != 1 || stats.Activations != 1 {
		t.Fatalf("Stats() = %+v, want one active card", stats)
	}
}

func TestConfigureAcceptsWiderBounds(t *testing.T) {
	personalizer := newTestPersonalizer(t, testCardConfig())
	wider := impl.CardConfig{MaxCards: 128, BatchCap: 16, KeySetVersions: 5, SealBudget: 4}
	if err := personalizer.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := personalizer.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := personalizer.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	openCardBatch(t, personalizer, "batch-7", 2)
	personalizeCard(t, personalizer, "card-1", "batch-7")
	tighter := wider
	tighter.MaxCards = 1
	if err := personalizer.Configure(tighter); err != nil {
		t.Fatalf("Configure at the current card count: %v", err)
	}
	if got := personalizer.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after the second accepted configuration", got)
	}
	if _, err := personalizer.Personalize("card-2", "batch-7"); !errors.Is(err, impl.ErrCardLimit) {
		t.Fatalf("Personalize beyond the tightened card capacity = %v, want ErrCardLimit", err)
	}
	if got := personalizer.Config(); got != tighter {
		t.Fatalf("Config() after the rejected personalization = %+v, want %+v", got, tighter)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testCardConfig()
	personalizer := newTestPersonalizer(t, cfg)
	cases := []struct {
		name string
		cfg  impl.CardConfig
	}{
		{"zero cards", impl.CardConfig{MaxCards: 0, BatchCap: 2, KeySetVersions: 2, SealBudget: 2}},
		{"negative cards", impl.CardConfig{MaxCards: -4, BatchCap: 2, KeySetVersions: 2, SealBudget: 2}},
		{"zero batch cap", impl.CardConfig{MaxCards: 4, BatchCap: 0, KeySetVersions: 2, SealBudget: 2}},
		{"zero key sets", impl.CardConfig{MaxCards: 4, BatchCap: 2, KeySetVersions: 0, SealBudget: 2}},
		{"negative seal budget", impl.CardConfig{MaxCards: 4, BatchCap: 2, KeySetVersions: 2, SealBudget: -1}},
	}
	for _, testCase := range cases {
		if err := personalizer.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := personalizer.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := personalizer.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestOpenPersonalizeAndActivate(t *testing.T) {
	personalizer := newTestPersonalizer(t, testCardConfig())
	batch := openCardBatch(t, personalizer, "batch-7", 2)
	if batch.BatchID != "batch-7" || batch.State != impl.BatchOpen || batch.KeySet != 2 {
		t.Fatalf("OpenBatch = %+v, want an open batch-7 at key set 2", batch)
	}
	if got := personalizer.Batches(); len(got) != 1 || got[0].BatchID != "batch-7" {
		t.Fatalf("Batches() = %+v, want batch-7", got)
	}
	card := personalizeCard(t, personalizer, "card-1", "batch-7")
	if card.State != impl.CardPersonalized || card.KeySet != 2 || card.Revision != 2 {
		t.Fatalf("Personalize = %+v, want a personalized card at key set 2 and revision 2", card)
	}
	if got := personalizer.CardCount(); got != 1 {
		t.Fatalf("CardCount() = %d, want 1", got)
	}
	stored, ok := personalizer.Card("card-1")
	if !ok || stored.State != impl.CardPersonalized || stored.KeySet != 2 {
		t.Fatalf("Card(card-1) = %+v/%v, want the personalized card", stored, ok)
	}
	if got := personalizer.Cards(); len(got) != 1 || got[0].CardID != "card-1" {
		t.Fatalf("Cards() = %+v, want card-1", got)
	}
	active := activateCard(t, personalizer, "card-1", 2)
	if active.State != impl.CardActive || active.Revision != 3 {
		t.Fatalf("Activate = %+v, want an active card at revision 3", active)
	}
	if got := personalizer.CardsByState(impl.CardActive); len(got) != 1 || got[0] != "card-1" {
		t.Fatalf("CardsByState(active) = %+v, want card-1", got)
	}
	if got := personalizer.CardsByState(impl.CardPersonalized); len(got) != 0 {
		t.Fatalf("CardsByState(personalized) = %+v, want no cards", got)
	}
	if got := personalizer.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3 after the open, the personalization and the activation", got)
	}
	stats := personalizer.Stats()
	if stats.Cards != 1 || stats.Batches != 1 || stats.Active != 1 || stats.Personalized != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one active card and no rejections", stats)
	}
}

func TestRotateKeySetMarksCardsPending(t *testing.T) {
	personalizer := newTestPersonalizer(t, testCardConfig())
	openCardBatch(t, personalizer, "batch-7", 2)
	personalizeCard(t, personalizer, "card-1", "batch-7")
	personalizeCard(t, personalizer, "card-2", "batch-7")
	activateCard(t, personalizer, "card-1", 2)
	report, err := personalizer.RotateKeySet("batch-7", 3)
	if err != nil {
		t.Fatalf("RotateKeySet: %v", err)
	}
	if report.BatchID != "batch-7" || report.Previous != 2 || report.KeySet != 3 || report.Repersonalize != 2 {
		t.Fatalf("RotateKeySet = %+v, want key set 3 with two cards to repersonalize", report)
	}
	if report.Revision != 5 || report.Generation != 2 {
		t.Fatalf("RotateKeySet revision/generation = %d/%d, want 5/2", report.Revision, report.Generation)
	}
	if got := personalizer.BatchKeySet("batch-7"); got != 3 {
		t.Fatalf("BatchKeySet(batch-7) = %d, want 3", got)
	}
	pending := personalizer.PendingRepersonalization()
	if len(pending) != 2 || pending[0] != "card-1" || pending[1] != "card-2" {
		t.Fatalf("PendingRepersonalization() = %+v, want card-1 and card-2", pending)
	}
	first, ok := personalizer.Card("card-1")
	if !ok || first.State != impl.CardPending || first.KeySet != 2 {
		t.Fatalf("Card(card-1) after rotation = %+v/%v, want a pending card at the old key set", first, ok)
	}
	ready, err := personalizer.Repersonalize("card-1")
	if err != nil {
		t.Fatalf("Repersonalize: %v", err)
	}
	if ready.State != impl.CardPersonalized || ready.KeySet != 3 || ready.Revision != 6 {
		t.Fatalf("Repersonalize = %+v, want a personalized card at key set 3 and revision 6", ready)
	}
	active := activateCard(t, personalizer, "card-1", 3)
	if active.State != impl.CardActive || active.Revision != 7 {
		t.Fatalf("Activate after repersonalization = %+v, want an active card at revision 7", active)
	}
	if got := personalizer.PendingRepersonalization(); len(got) != 1 || got[0] != "card-2" {
		t.Fatalf("PendingRepersonalization() = %+v, want card-2 only", got)
	}
	if _, err := personalizer.RotateKeySet("batch-7", 3); !errors.Is(err, impl.ErrKeySetCurrent) {
		t.Fatalf("RotateKeySet to the current version = %v, want ErrKeySetCurrent", err)
	}
	stats := personalizer.Stats()
	if stats.Rotations != 1 || stats.Pending != 1 || stats.Active != 1 {
		t.Fatalf("Stats() = %+v, want one rotation, one pending and one active card", stats)
	}
}

func TestSuspendAndRevoke(t *testing.T) {
	personalizer := newTestPersonalizer(t, testCardConfig())
	openCardBatch(t, personalizer, "batch-7", 2)
	personalizeCard(t, personalizer, "card-1", "batch-7")
	activateCard(t, personalizer, "card-1", 2)
	suspended, err := personalizer.Suspend("card-1")
	if err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if suspended.State != impl.CardSuspended || suspended.Revision != 4 {
		t.Fatalf("Suspend = %+v, want a suspended card at revision 4", suspended)
	}
	if got := personalizer.CardsByState(impl.CardSuspended); len(got) != 1 || got[0] != "card-1" {
		t.Fatalf("CardsByState(suspended) = %+v, want card-1", got)
	}
	if _, err := personalizer.Activate("card-1", 2); !errors.Is(err, impl.ErrCardState) {
		t.Fatalf("Activate on a suspended card = %v, want ErrCardState", err)
	}
	revoked, err := personalizer.Revoke("card-1")
	if err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if revoked.State != impl.CardRevoked || revoked.Revision != 5 {
		t.Fatalf("Revoke = %+v, want a revoked card at revision 5", revoked)
	}
	if got := personalizer.CardsByState(impl.CardRevoked); len(got) != 1 || got[0] != "card-1" {
		t.Fatalf("CardsByState(revoked) = %+v, want card-1", got)
	}
	if _, err := personalizer.Revoke("card-1"); !errors.Is(err, impl.ErrCardState) {
		t.Fatalf("repeated Revoke = %v, want ErrCardState", err)
	}
	if stats := personalizer.Stats(); stats.Revoked != 1 || stats.Active != 0 || stats.Suspended != 0 {
		t.Fatalf("Stats() = %+v, want one revoked card", stats)
	}
}

func TestTwoPhasePersonalization(t *testing.T) {
	personalizer := newTestPersonalizer(t, testCardConfig())
	openCardBatch(t, personalizer, "batch-7", 2)
	ticket, err := personalizer.BeginPersonalize("card-1", "batch-7")
	if err != nil {
		t.Fatalf("BeginPersonalize: %v", err)
	}
	if ticket.TicketID == "" || ticket.CardID != "card-1" || ticket.BatchID != "batch-7" || ticket.KeySet != 2 {
		t.Fatalf("BeginPersonalize = %+v, want a ticket for card-1 in batch-7 at key set 2", ticket)
	}
	if got := personalizer.TicketCount(); got != 1 {
		t.Fatalf("TicketCount() = %d, want 1", got)
	}
	if _, ok := personalizer.Card("card-1"); ok {
		t.Fatal("Card reported a card that is only staged")
	}
	committed, err := personalizer.CommitPersonalize(ticket.TicketID)
	if err != nil {
		t.Fatalf("CommitPersonalize: %v", err)
	}
	if committed.State != impl.CardPersonalized || committed.KeySet != 2 || committed.Revision != 2 {
		t.Fatalf("CommitPersonalize = %+v, want a personalized card at revision 2", committed)
	}
	if got := personalizer.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() after the commit = %d, want 0", got)
	}
	aborted, err := personalizer.BeginPersonalize("card-2", "batch-7")
	if err != nil {
		t.Fatalf("BeginPersonalize for the abort: %v", err)
	}
	if err := personalizer.AbortPersonalize(aborted.TicketID); err != nil {
		t.Fatalf("AbortPersonalize: %v", err)
	}
	if _, ok := personalizer.Card("card-2"); ok {
		t.Fatal("Card reported a card whose ticket was aborted")
	}
	if got := personalizer.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() after the abort = %d, want 0", got)
	}
	if _, err := personalizer.CommitPersonalize("ticket-unknown"); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("CommitPersonalize on an unknown ticket = %v, want ErrTicketMissing", err)
	}
	if _, err := personalizer.BeginPersonalize("card-3", "batch-unknown"); !errors.Is(err, impl.ErrBatchUnknown) {
		t.Fatalf("BeginPersonalize into an unknown batch = %v, want ErrBatchUnknown", err)
	}
	if got := personalizer.CardCount(); got != 1 {
		t.Fatalf("CardCount() = %d, want 1", got)
	}
}

func TestOpenBatchRejectsInvalidArguments(t *testing.T) {
	personalizer := newTestPersonalizer(t, testCardConfig())
	if _, err := personalizer.OpenBatch("", 2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("OpenBatch with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := personalizer.OpenBatch("batch-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("OpenBatch with key set 0 = %v, want ErrInvalidArgument", err)
	}
	if _, err := personalizer.OpenBatch("batch-1", 4); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("OpenBatch above the key set versions = %v, want ErrInvalidArgument", err)
	}
	openCardBatch(t, personalizer, "batch-1", 2)
	if _, err := personalizer.OpenBatch("batch-1", 3); !errors.Is(err, impl.ErrBatchExists) {
		t.Fatalf("duplicate OpenBatch = %v, want ErrBatchExists", err)
	}
	if _, err := personalizer.SealBatch("batch-1"); err != nil {
		t.Fatalf("SealBatch: %v", err)
	}
	if _, err := personalizer.OpenBatch("batch-1", 3); !errors.Is(err, impl.ErrBatchExists) {
		t.Fatalf("OpenBatch after sealing = %v, want ErrBatchExists", err)
	}
	if got := personalizer.BatchCount(); got != 1 {
		t.Fatalf("BatchCount() after the rejected opens = %d, want 1", got)
	}
	if stats := personalizer.Stats(); stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want five rejections", stats)
	}
}

func TestPersonalizeRejectsInvalidAndDuplicate(t *testing.T) {
	personalizer := newTestPersonalizer(t, testCardConfig())
	if _, err := personalizer.Personalize("", "batch-7"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Personalize with an empty card = %v, want ErrInvalidArgument", err)
	}
	if _, err := personalizer.Personalize("card-1", "batch-unknown"); !errors.Is(err, impl.ErrBatchUnknown) {
		t.Fatalf("Personalize into an unknown batch = %v, want ErrBatchUnknown", err)
	}
	openCardBatch(t, personalizer, "batch-7", 2)
	personalizeCard(t, personalizer, "card-1", "batch-7")
	if _, err := personalizer.Personalize("card-1", "batch-7"); !errors.Is(err, impl.ErrCardExists) {
		t.Fatalf("duplicate Personalize = %v, want ErrCardExists", err)
	}
	if _, err := personalizer.SealBatch("batch-7"); err != nil {
		t.Fatalf("SealBatch: %v", err)
	}
	if _, err := personalizer.Personalize("card-2", "batch-7"); !errors.Is(err, impl.ErrBatchSealed) {
		t.Fatalf("Personalize into a sealed batch = %v, want ErrBatchSealed", err)
	}
	if got := personalizer.CardCount(); got != 1 {
		t.Fatalf("CardCount() = %d, want 1", got)
	}
	if stats := personalizer.Stats(); stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want four rejections", stats)
	}
}

func TestActivateAndSealRejectWrongState(t *testing.T) {
	personalizer := newTestPersonalizer(t, testCardConfig())
	if _, err := personalizer.Activate("card-unknown", 2); !errors.Is(err, impl.ErrCardMissing) {
		t.Fatalf("Activate on an unknown card = %v, want ErrCardMissing", err)
	}
	openCardBatch(t, personalizer, "batch-7", 2)
	personalizeCard(t, personalizer, "card-1", "batch-7")
	activateCard(t, personalizer, "card-1", 2)
	if _, err := personalizer.Activate("card-1", 2); !errors.Is(err, impl.ErrCardState) {
		t.Fatalf("repeated Activate = %v, want ErrCardState", err)
	}
	if _, err := personalizer.Suspend("card-unknown"); !errors.Is(err, impl.ErrCardMissing) {
		t.Fatalf("Suspend on an unknown card = %v, want ErrCardMissing", err)
	}
	if _, err := personalizer.Revoke("card-unknown"); !errors.Is(err, impl.ErrCardMissing) {
		t.Fatalf("Revoke on an unknown card = %v, want ErrCardMissing", err)
	}
	if _, err := personalizer.SealBatch("batch-unknown"); !errors.Is(err, impl.ErrBatchUnknown) {
		t.Fatalf("SealBatch on an unknown batch = %v, want ErrBatchUnknown", err)
	}
	if _, err := personalizer.SealBatch("batch-7"); err != nil {
		t.Fatalf("SealBatch: %v", err)
	}
	if _, err := personalizer.SealBatch("batch-7"); !errors.Is(err, impl.ErrBatchState) {
		t.Fatalf("repeated SealBatch = %v, want ErrBatchState", err)
	}
	if stats := personalizer.Stats(); stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want six rejections", stats)
	}
}

func TestCardCapacity(t *testing.T) {
	cfg := testCardConfig()
	cfg.MaxCards = 2
	cfg.BatchCap = 4
	personalizer := newTestPersonalizer(t, cfg)
	openCardBatch(t, personalizer, "batch-7", 2)
	personalizeCard(t, personalizer, "card-1", "batch-7")
	personalizeCard(t, personalizer, "card-2", "batch-7")
	if _, err := personalizer.Personalize("card-3", "batch-7"); !errors.Is(err, impl.ErrCardLimit) {
		t.Fatalf("Personalize beyond the card capacity = %v, want ErrCardLimit", err)
	}
	if got := personalizer.CardCount(); got != 2 {
		t.Fatalf("CardCount() = %d, want 2", got)
	}
	if got := personalizer.BatchCardCount("batch-7"); got != 2 {
		t.Fatalf("BatchCardCount(batch-7) = %d, want 2", got)
	}
	if stats := personalizer.Stats(); stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one rejection", stats)
	}
}

func TestSealCompletedStaysWithinBudget(t *testing.T) {
	cfg := testCardConfig()
	cfg.MaxCards = 8
	cfg.BatchCap = 4
	cfg.SealBudget = 2
	personalizer := newTestPersonalizer(t, cfg)
	for i := 1; i <= 3; i++ {
		batchID := fmt.Sprintf("batch-%d", i)
		cardID := fmt.Sprintf("card-%d", i)
		openCardBatch(t, personalizer, batchID, 2)
		personalizeCard(t, personalizer, cardID, batchID)
		activateCard(t, personalizer, cardID, 2)
	}
	first, err := personalizer.SealCompleted()
	if err != nil {
		t.Fatalf("first SealCompleted: %v", err)
	}
	if first.Examined != 2 || first.Sealed != 2 || first.Cards != 2 || first.BudgetLeft != 0 || first.Generation != 2 {
		t.Fatalf("first SealCompleted = %+v, want two batches sealed at generation 2", first)
	}
	second, err := personalizer.SealCompleted()
	if err != nil {
		t.Fatalf("second SealCompleted: %v", err)
	}
	if second.Examined != 1 || second.Sealed != 1 || second.Cards != 1 || second.BudgetLeft != 1 || second.Generation != 3 {
		t.Fatalf("second SealCompleted = %+v, want the last batch sealed at generation 3", second)
	}
	empty, err := personalizer.SealCompleted()
	if err != nil {
		t.Fatalf("empty SealCompleted: %v", err)
	}
	if empty.Examined != 0 || empty.Sealed != 0 || empty.Cards != 0 || empty.BudgetLeft != cfg.SealBudget || empty.Generation != 3 {
		t.Fatalf("empty SealCompleted = %+v, want no change at generation 3", empty)
	}
	batch, ok := personalizer.Batch("batch-1")
	if !ok || batch.State != impl.BatchSealed {
		t.Fatalf("Batch(batch-1) = %+v/%v, want a sealed batch", batch, ok)
	}
	if _, err := personalizer.Personalize("card-9", "batch-1"); !errors.Is(err, impl.ErrBatchSealed) {
		t.Fatalf("Personalize into a sealed batch = %v, want ErrBatchSealed", err)
	}
	if stats := personalizer.Stats(); stats.Seals != 2 || stats.Cards != 3 {
		t.Fatalf("Stats() = %+v, want two sealing passes and three cards", stats)
	}
}

func TestSnapshotRoundTripKeepsCards(t *testing.T) {
	cfg := testCardConfig()
	personalizer := newTestPersonalizer(t, cfg)
	openCardBatch(t, personalizer, "batch-7", 2)
	personalizeCard(t, personalizer, "card-1", "batch-7")
	personalizeCard(t, personalizer, "card-2", "batch-7")
	activateCard(t, personalizer, "card-1", 2)
	data, err := personalizer.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewPersonalizer(impl.CardConfig{MaxCards: 2, BatchCap: 1, KeySetVersions: 2, SealBudget: 1})
	openCardBatch(t, fresh, "batch-7", 2)
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.Revision(); got != 4 {
		t.Fatalf("Revision() after restore = %d, want 4", got)
	}
	if got := fresh.CardCount(); got != 2 {
		t.Fatalf("CardCount() after restore = %d, want 2", got)
	}
	first, ok := fresh.Card("card-1")
	if !ok || first.State != impl.CardActive || first.KeySet != 2 || first.Revision != 4 {
		t.Fatalf("Card(card-1) after restore = %+v/%v, want the active card at revision 4", first, ok)
	}
	second, ok := fresh.Card("card-2")
	if !ok || second.State != impl.CardPersonalized || second.KeySet != 2 || second.Revision != 3 {
		t.Fatalf("Card(card-2) after restore = %+v/%v, want the personalized card at revision 3", second, ok)
	}
	if got := fresh.BatchCardCount("batch-7"); got != 2 {
		t.Fatalf("BatchCardCount(batch-7) after restore = %d, want 2", got)
	}
	if got := fresh.CardsByBatch("batch-7"); len(got) != 2 || got[0].CardID != "card-1" || got[1].CardID != "card-2" {
		t.Fatalf("CardsByBatch(batch-7) after restore = %+v, want both cards", got)
	}
	if got := fresh.BatchKeySet("batch-7"); got != 2 {
		t.Fatalf("BatchKeySet(batch-7) after restore = %d, want 2", got)
	}
	active := activateCard(t, fresh, "card-2", 2)
	if active.State != impl.CardActive || active.Revision != 5 {
		t.Fatalf("Activate after restore = %+v, want an active card at revision 5", active)
	}
	if stats := fresh.Stats(); stats.Cards != 2 || stats.Active != 2 || stats.Personalizations != 2 {
		t.Fatalf("Stats() after restore = %+v, want two active cards", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	personalizer := newTestPersonalizer(t, testCardConfig())
	openCardBatch(t, personalizer, "batch-7", 2)
	personalizeCard(t, personalizer, "card-1", "batch-7")
	good, err := personalizer.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-card-index"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := personalizer.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		stored, ok := personalizer.Card("card-1")
		if !ok || stored.State != impl.CardPersonalized || stored.KeySet != 2 {
			t.Fatalf("Card after rejected payload %d = %+v/%v, want the live card", i, stored, ok)
		}
		if got := personalizer.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", i, got)
		}
		if got := personalizer.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", i, got)
		}
	}
	if _, err := personalizer.Personalize("card-2", "batch-7"); err != nil {
		t.Fatalf("Personalize after the rejected payloads: %v", err)
	}
	if got := personalizer.CardCount(); got != 2 {
		t.Fatalf("CardCount() after the rejected payloads = %d, want 2", got)
	}
}

func TestParallelPersonalizeDistinctCards(t *testing.T) {
	cfg := testCardConfig()
	cfg.MaxCards = 16
	cfg.BatchCap = 8
	personalizer := newTestPersonalizer(t, cfg)
	openCardBatch(t, personalizer, "batch-7", 2)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			cardID := fmt.Sprintf("card-%d", index)
			if _, err := personalizer.Personalize(cardID, "batch-7"); err != nil {
				failures <- fmt.Errorf("Personalize(%s): %w", cardID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel personalization: %v", err)
	}
	if got := personalizer.CardCount(); got != 6 {
		t.Fatalf("CardCount() = %d, want 6", got)
	}
	if got := personalizer.BatchCardCount("batch-7"); got != 6 {
		t.Fatalf("BatchCardCount(batch-7) = %d, want 6", got)
	}
	seen := make(map[uint64]bool, 6)
	for i := 0; i < 6; i++ {
		cardID := fmt.Sprintf("card-%d", i)
		stored, ok := personalizer.Card(cardID)
		if !ok || stored.State != impl.CardPersonalized || stored.KeySet != 2 {
			t.Fatalf("Card(%s) = %+v/%v, want a personalized card", cardID, stored, ok)
		}
		if seen[stored.Revision] {
			t.Fatalf("revision %d was handed out twice", stored.Revision)
		}
		seen[stored.Revision] = true
	}
	if got := personalizer.Revision(); got != 7 {
		t.Fatalf("Revision() = %d, want 7 after the open and six personalizations", got)
	}
	if stats := personalizer.Stats(); stats.Cards != 6 || stats.Batches != 1 || stats.Personalizations != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent personalizations", stats)
	}
}
