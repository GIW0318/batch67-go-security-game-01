package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-deck-legality-check"
)

func testDeckConfig() impl.DeckConfig {
	return impl.DeckConfig{
		MaxCards:         12,
		MaxDecks:         8,
		MaxDeckSize:      6,
		MaxCopiesPerCard: 2,
		MaxSideboard:     3,
	}
}

func newTestValidator(t *testing.T, cfg impl.DeckConfig) *impl.DeckValidator {
	t.Helper()
	return impl.NewDeckValidator(cfg)
}

func addCard(t *testing.T, v *impl.DeckValidator, id string, cost int) impl.Card {
	t.Helper()
	card, err := v.AddCard(id, cost)
	if err != nil {
		t.Fatalf("AddCard(%q) failed: %v", id, err)
	}
	return card
}

func newDeck(t *testing.T, v *impl.DeckValidator, id, owner string) impl.Deck {
	t.Helper()
	deck, err := v.NewDeck(id, owner)
	if err != nil {
		t.Fatalf("NewDeck(%q) failed: %v", id, err)
	}
	return deck
}

func TestNewValidatorStartsEmpty(t *testing.T) {
	v := newTestValidator(t, testDeckConfig())
	if got := v.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := len(v.Cards()); got != 0 {
		t.Fatalf("len(Cards()) = %d, want 0", got)
	}
	card := addCard(t, v, "card-1", 3)
	if card.ID != "card-1" || card.Cost != 3 || card.Banned || card.Generation == 0 {
		t.Fatalf("card = %+v, want an unbanned cost-3 card", card)
	}
	if stats := v.Stats(); stats.Cards != 1 || stats.Decks != 0 || stats.Banned != 0 {
		t.Fatalf("stats = %+v, want one card and no decks", stats)
	}
}

func TestConfigureReplacesDeckLimits(t *testing.T) {
	v := newTestValidator(t, testDeckConfig())
	cfg := impl.DeckConfig{MaxCards: 20, MaxDecks: 10, MaxDeckSize: 10, MaxCopiesPerCard: 4, MaxSideboard: 5}
	if err := v.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := v.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	addCard(t, v, "card-cfg", 1)
	deck := newDeck(t, v, "deck-cfg", "alice")
	if deck.State != impl.DeckDraft {
		t.Fatalf("deck = %+v, want a draft deck", deck)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	v := newTestValidator(t, testDeckConfig())
	cases := []impl.DeckConfig{
		{MaxCards: 0, MaxDecks: 8, MaxDeckSize: 6, MaxCopiesPerCard: 2, MaxSideboard: 3},
		{MaxCards: 12, MaxDecks: 0, MaxDeckSize: 6, MaxCopiesPerCard: 2, MaxSideboard: 3},
		{MaxCards: 12, MaxDecks: 8, MaxDeckSize: 0, MaxCopiesPerCard: 2, MaxSideboard: 3},
		{MaxCards: 12, MaxDecks: 8, MaxDeckSize: 6, MaxCopiesPerCard: 0, MaxSideboard: 3},
		{MaxCards: 12, MaxDecks: 8, MaxDeckSize: 6, MaxCopiesPerCard: 2, MaxSideboard: 0},
	}
	for i, cfg := range cases {
		if err := v.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := v.Config(); got != testDeckConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestAddCardRecordsCost(t *testing.T) {
	v := newTestValidator(t, testDeckConfig())
	addCard(t, v, "card-a", 1)
	addCard(t, v, "card-b", 4)
	card, ok := v.Card("card-b")
	if !ok || card.Cost != 4 || card.Banned {
		t.Fatalf("card = %+v/%v, want the cost-4 card", card, ok)
	}
	if cards := v.Cards(); len(cards) != 2 || cards[1] != "card-b" {
		t.Fatalf("Cards() = %v, want [card-a card-b]", cards)
	}
	if got := v.CardRevision("card-a"); got == 0 {
		t.Fatalf("CardRevision() = 0, want a generation")
	}
}

func TestAddToDeckCountsCopies(t *testing.T) {
	v := newTestValidator(t, testDeckConfig())
	addCard(t, v, "card-a", 1)
	addCard(t, v, "card-b", 2)
	newDeck(t, v, "deck-a", "alice")
	deck, err := v.AddToDeck("deck-a", "card-a", 2)
	if err != nil {
		t.Fatalf("AddToDeck failed: %v", err)
	}
	if deck.Main != 2 || deck.State != impl.DeckDraft {
		t.Fatalf("deck = %+v, want two main-deck cards", deck)
	}
	if _, err := v.AddToDeck("deck-a", "card-b", 1); err != nil {
		t.Fatalf("AddToDeck card-b failed: %v", err)
	}
	if got := v.DeckSize("deck-a"); got != 3 {
		t.Fatalf("DeckSize() = %d, want 3", got)
	}
	if got := v.Copies("deck-a", "card-a"); got != 2 {
		t.Fatalf("Copies(card-a) = %d, want 2", got)
	}
	if stats := v.Stats(); stats.Adds != 2 || stats.Decks != 1 {
		t.Fatalf("stats = %+v, want two adds on one deck", stats)
	}
}

func TestValidateAndSubmitDeck(t *testing.T) {
	v := newTestValidator(t, testDeckConfig())
	addCard(t, v, "card-a", 1)
	addCard(t, v, "card-b", 2)
	newDeck(t, v, "deck-a", "alice")
	if _, err := v.AddToDeck("deck-a", "card-a", 2); err != nil {
		t.Fatalf("AddToDeck failed: %v", err)
	}
	if _, err := v.AddToDeck("deck-a", "card-b", 1); err != nil {
		t.Fatalf("AddToDeck failed: %v", err)
	}
	validation, err := v.ValidateDeck("deck-a")
	if err != nil {
		t.Fatalf("ValidateDeck failed: %v", err)
	}
	if !validation.Valid || validation.Main != 3 || validation.Reason != "" {
		t.Fatalf("validation = %+v, want a valid three-card deck", validation)
	}
	deck, err := v.Submit("deck-a")
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	if deck.State != impl.DeckSubmitted {
		t.Fatalf("deck = %+v, want the submitted state", deck)
	}
	if _, err := v.AddToDeck("deck-a", "card-a", 1); !errors.Is(err, impl.ErrDeckSubmitted) {
		t.Fatalf("edit after submit error = %v, want ErrDeckSubmitted", err)
	}
	if stats := v.Stats(); stats.Submitted != 1 {
		t.Fatalf("stats = %+v, want one submission", stats)
	}
}

func TestSideboardAndRemoval(t *testing.T) {
	v := newTestValidator(t, testDeckConfig())
	addCard(t, v, "card-a", 1)
	newDeck(t, v, "deck-a", "alice")
	if _, err := v.AddToDeck("deck-a", "card-a", 2); err != nil {
		t.Fatalf("AddToDeck failed: %v", err)
	}
	deck, err := v.AddSideboard("deck-a", "card-a", 2)
	if err != nil {
		t.Fatalf("AddSideboard failed: %v", err)
	}
	if deck.Side != 2 || deck.Main != 2 {
		t.Fatalf("deck = %+v, want two main and two side copies", deck)
	}
	if got := v.SideCopies("deck-a", "card-a"); got != 2 {
		t.Fatalf("SideCopies() = %d, want 2", got)
	}
	deck, err = v.RemoveFromDeck("deck-a", "card-a", 1)
	if err != nil {
		t.Fatalf("RemoveFromDeck failed: %v", err)
	}
	if deck.Main != 1 {
		t.Fatalf("deck = %+v, want one main-deck card left", deck)
	}
	if got := v.SideboardSize("deck-a"); got != 2 {
		t.Fatalf("SideboardSize() = %d, want 2", got)
	}
}

func TestAddRejectsDuplicateIdentity(t *testing.T) {
	v := newTestValidator(t, testDeckConfig())
	addCard(t, v, "card-a", 1)
	if _, err := v.AddCard("card-a", 2); !errors.Is(err, impl.ErrCardExists) {
		t.Fatalf("duplicate card error = %v, want ErrCardExists", err)
	}
	newDeck(t, v, "deck-a", "alice")
	if _, err := v.NewDeck("deck-a", "bob"); !errors.Is(err, impl.ErrDeckExists) {
		t.Fatalf("duplicate deck error = %v, want ErrDeckExists", err)
	}
	if got := v.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want 1", got)
	}
}

func TestAddRejectsUnknownDeckOrCard(t *testing.T) {
	v := newTestValidator(t, testDeckConfig())
	addCard(t, v, "card-a", 1)
	newDeck(t, v, "deck-a", "alice")
	if _, err := v.AddToDeck("deck-missing", "card-a", 1); !errors.Is(err, impl.ErrDeckNotFound) {
		t.Fatalf("unknown deck error = %v, want ErrDeckNotFound", err)
	}
	if _, err := v.AddToDeck("deck-a", "card-missing", 1); !errors.Is(err, impl.ErrCardNotFound) {
		t.Fatalf("unknown card error = %v, want ErrCardNotFound", err)
	}
	if got := v.DeckSize("deck-a"); got != 0 {
		t.Fatalf("DeckSize() = %d, want 0", got)
	}
}

func TestBannedCardRejected(t *testing.T) {
	v := newTestValidator(t, testDeckConfig())
	addCard(t, v, "card-a", 1)
	addCard(t, v, "card-b", 1)
	newDeck(t, v, "deck-a", "alice")
	if _, err := v.AddToDeck("deck-a", "card-a", 1); err != nil {
		t.Fatalf("AddToDeck failed: %v", err)
	}
	banned, err := v.BanCard("card-a")
	if err != nil {
		t.Fatalf("BanCard failed: %v", err)
	}
	if !banned.Banned {
		t.Fatalf("card = %+v, want the banned state", banned)
	}
	if _, err := v.AddToDeck("deck-a", "card-a", 1); !errors.Is(err, impl.ErrBannedCard) {
		t.Fatalf("banned add error = %v, want ErrBannedCard", err)
	}
	if _, err := v.Submit("deck-a"); !errors.Is(err, impl.ErrBannedCard) {
		t.Fatalf("banned submit error = %v, want ErrBannedCard", err)
	}
	if _, err := v.AddToDeck("deck-a", "card-b", 1); err != nil {
		t.Fatalf("unbanned add failed: %v", err)
	}
}

func TestDeckSizeCapEnforced(t *testing.T) {
	cfg := testDeckConfig()
	cfg.MaxDeckSize = 3
	v := newTestValidator(t, cfg)
	addCard(t, v, "card-a", 1)
	addCard(t, v, "card-b", 1)
	newDeck(t, v, "deck-a", "alice")
	if _, err := v.AddToDeck("deck-a", "card-a", 2); err != nil {
		t.Fatalf("AddToDeck failed: %v", err)
	}
	if _, err := v.AddToDeck("deck-a", "card-b", 2); !errors.Is(err, impl.ErrDeckFull) {
		t.Fatalf("deck over size error = %v, want ErrDeckFull", err)
	}
	if got := v.DeckSize("deck-a"); got != 2 {
		t.Fatalf("DeckSize() = %d, want 2", got)
	}
}

func TestCopyLimitEnforced(t *testing.T) {
	cfg := testDeckConfig()
	cfg.MaxCopiesPerCard = 2
	v := newTestValidator(t, cfg)
	addCard(t, v, "card-a", 1)
	newDeck(t, v, "deck-a", "alice")
	if _, err := v.AddToDeck("deck-a", "card-a", 2); err != nil {
		t.Fatalf("AddToDeck failed: %v", err)
	}
	if _, err := v.AddToDeck("deck-a", "card-a", 1); !errors.Is(err, impl.ErrCopyLimit) {
		t.Fatalf("copy over limit error = %v, want ErrCopyLimit", err)
	}
	if _, err := v.AddSideboard("deck-a", "card-a", 3); !errors.Is(err, impl.ErrCopyLimit) {
		t.Fatalf("sideboard copy over limit error = %v, want ErrCopyLimit", err)
	}
	if got := v.Copies("deck-a", "card-a"); got != 2 {
		t.Fatalf("Copies() = %d, want 2", got)
	}
}

func TestSnapshotRestoresDecksAndBans(t *testing.T) {
	v := newTestValidator(t, testDeckConfig())
	addCard(t, v, "card-a", 1)
	addCard(t, v, "card-b", 2)
	newDeck(t, v, "deck-a", "alice")
	if _, err := v.AddToDeck("deck-a", "card-a", 2); err != nil {
		t.Fatalf("AddToDeck failed: %v", err)
	}
	if _, err := v.AddSideboard("deck-a", "card-b", 1); err != nil {
		t.Fatalf("AddSideboard failed: %v", err)
	}
	if _, err := v.BanCard("card-b"); err != nil {
		t.Fatalf("BanCard failed: %v", err)
	}
	data, err := v.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewDeckValidator(testDeckConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.Copies("deck-a", "card-a"); got != 2 {
		t.Fatalf("restored copies = %d, want 2", got)
	}
	if got := restored.SideCopies("deck-a", "card-b"); got != 1 {
		t.Fatalf("restored side copies = %d, want 1", got)
	}
	if card, _ := restored.Card("card-b"); !card.Banned {
		t.Fatalf("restored card = %+v, want the banned state", card)
	}
	if _, err := restored.Submit("deck-a"); !errors.Is(err, impl.ErrBannedCard) {
		t.Fatalf("submit after restore error = %v, want ErrBannedCard", err)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	v := newTestValidator(t, testDeckConfig())
	addCard(t, v, "card-a", 1)
	newDeck(t, v, "deck-a", "alice")
	if _, err := v.AddToDeck("deck-a", "card-a", 1); err != nil {
		t.Fatalf("AddToDeck failed: %v", err)
	}
	data, err := v.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := v.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := v.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := v.Restore([]byte("{not-deck")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if got := v.DeckSize("deck-a"); got != 1 {
		t.Fatalf("DeckSize() = %d, want the original 1", got)
	}
}

func TestConcurrentNewDecksDifferentIDs(t *testing.T) {
	cfg := testDeckConfig()
	cfg.MaxDecks = 16
	v := newTestValidator(t, cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = v.NewDeck(fmt.Sprintf("deck-c%02d", i), "alice")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("new deck %d failed: %v", i, err)
		}
	}
	if got := v.Usage(); got != workers {
		t.Fatalf("Usage() = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		if _, ok := v.Deck(fmt.Sprintf("deck-c%02d", i)); !ok {
			t.Fatalf("deck %d missing after concurrent creation", i)
		}
	}
}
