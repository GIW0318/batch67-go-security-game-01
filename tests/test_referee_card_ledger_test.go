package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-referee-card-ledger"
)

func testRefereeConfig() impl.RefereeConfig {
	return impl.RefereeConfig{
		MaxMatches: 8,
		MaxPlayers: 8,
		MaxCards:   4,
	}
}

func newTestRefereeLedger(t *testing.T) *impl.RefereeCardLedger {
	t.Helper()
	return impl.NewRefereeCardLedger(testRefereeConfig())
}

func openTestMatch(t *testing.T, l *impl.RefereeCardLedger, id string) impl.Match {
	t.Helper()
	match, err := l.OpenMatch(id, "red", "blue")
	if err != nil {
		t.Fatalf("OpenMatch(%q) failed: %v", id, err)
	}
	return match
}

func registerTestPlayer(t *testing.T, l *impl.RefereeCardLedger, matchID, playerID, team string) impl.Player {
	t.Helper()
	player, err := l.RegisterPlayer(matchID, playerID, team)
	if err != nil {
		t.Fatalf("RegisterPlayer(%q, %q) failed: %v", matchID, playerID, err)
	}
	return player
}

func bookTestCard(t *testing.T, l *impl.RefereeCardLedger, matchID, cardID, playerID, color string, at int64) impl.Card {
	t.Helper()
	card, err := l.Book(matchID, cardID, playerID, color, at)
	if err != nil {
		t.Fatalf("Book(%q) failed: %v", cardID, err)
	}
	return card
}

func TestOpenMatchRecordsTeams(t *testing.T) {
	l := newTestRefereeLedger(t)
	match := openTestMatch(t, l, "match-1")
	if match.ID != "match-1" || match.Home != "red" || match.Away != "blue" ||
		match.State != impl.MatchOpen || match.Yellows != 0 || match.Reds != 0 || match.Cards != 0 {
		t.Fatalf("match = %+v, want an open red-versus-blue match", match)
	}
	stored, ok := l.Match("match-1")
	if !ok || stored.State != impl.MatchOpen {
		t.Fatalf("stored match = %+v/%v, want the open match", stored, ok)
	}
	if active := l.ActiveMatches(); len(active) != 1 || active[0] != "match-1" {
		t.Fatalf("active = %+v, want match-1", active)
	}
	if stats := l.Stats(); stats.Matches != 1 || stats.Cards != 0 {
		t.Fatalf("stats = %+v, want one match with no cards", stats)
	}
}

func TestConfigureReplacesRefereeBounds(t *testing.T) {
	l := newTestRefereeLedger(t)
	cfg := impl.RefereeConfig{
		MaxMatches: 12,
		MaxPlayers: 12,
		MaxCards:   8,
	}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 12; i++ {
		openTestMatch(t, l, fmt.Sprintf("match-cfg-%02d", i))
	}
	if stats := l.Stats(); stats.Matches != 12 {
		t.Fatalf("stats = %+v, want twelve matches", stats)
	}
}

func TestRegisterPlayerAssignsTeam(t *testing.T) {
	l := newTestRefereeLedger(t)
	openTestMatch(t, l, "match-1")
	player := registerTestPlayer(t, l, "match-1", "player-1", "red")
	if player.MatchID != "match-1" || player.ID != "player-1" || player.Team != "red" ||
		player.Yellow != 0 || player.Red || player.Suspended {
		t.Fatalf("player = %+v, want a clean red-team player", player)
	}
	stored, ok := l.Player("match-1", "player-1")
	if !ok || stored.Team != "red" || stored.Yellow != 0 {
		t.Fatalf("stored player = %+v/%v, want the clean player", stored, ok)
	}
	if players := l.Players("match-1"); len(players) != 1 {
		t.Fatalf("players = %+v, want one", players)
	}
	if stats := l.Stats(); stats.Players != 1 {
		t.Fatalf("stats = %+v, want one player", stats)
	}
}

func TestBookYellowRecordsCard(t *testing.T) {
	l := newTestRefereeLedger(t)
	openTestMatch(t, l, "match-1")
	registerTestPlayer(t, l, "match-1", "player-1", "red")
	card := bookTestCard(t, l, "match-1", "card-1", "player-1", impl.CardYellow, 1000)
	if card.MatchID != "match-1" || card.CardID != "card-1" || card.Player != "player-1" ||
		card.Color != impl.CardYellow || card.At != 1000 {
		t.Fatalf("card = %+v, want a yellow card at 1000", card)
	}
	if got := l.YellowCount("match-1", "player-1"); got != 1 {
		t.Fatalf("yellow count = %d, want 1", got)
	}
	if l.RedCount("match-1", "player-1") || l.Suspended("match-1", "player-1") {
		t.Fatalf("player must not be sent off after one yellow")
	}
	if cards := l.Cards("match-1"); len(cards) != 1 {
		t.Fatalf("cards = %+v, want one", cards)
	}
	if stats := l.Stats(); stats.Cards != 1 || stats.Yellows != 1 || stats.Reds != 0 {
		t.Fatalf("stats = %+v, want one yellow card", stats)
	}
}

func TestSecondYellowSendsOff(t *testing.T) {
	l := newTestRefereeLedger(t)
	openTestMatch(t, l, "match-1")
	registerTestPlayer(t, l, "match-1", "player-1", "red")
	bookTestCard(t, l, "match-1", "card-1", "player-1", impl.CardYellow, 1000)
	bookTestCard(t, l, "match-1", "card-2", "player-1", impl.CardYellow, 1010)
	if got := l.YellowCount("match-1", "player-1"); got != 2 {
		t.Fatalf("yellow count = %d, want 2", got)
	}
	if !l.RedCount("match-1", "player-1") || !l.Suspended("match-1", "player-1") {
		t.Fatalf("two yellows must send the player off")
	}
	suspended := l.SuspendedPlayers("match-1")
	if len(suspended) != 1 || suspended[0] != "player-1" {
		t.Fatalf("suspended = %+v, want player-1", suspended)
	}
	if stats := l.Stats(); stats.Yellows != 2 || stats.Reds != 1 || stats.Suspensions != 1 {
		t.Fatalf("stats = %+v, want two yellows and one sending-off", stats)
	}
}

func TestDirectRedSuspends(t *testing.T) {
	l := newTestRefereeLedger(t)
	openTestMatch(t, l, "match-1")
	registerTestPlayer(t, l, "match-1", "player-1", "red")
	bookTestCard(t, l, "match-1", "card-1", "player-1", impl.CardRed, 1000)
	if got := l.YellowCount("match-1", "player-1"); got != 0 {
		t.Fatalf("yellow count = %d, want 0", got)
	}
	if !l.RedCount("match-1", "player-1") || !l.Suspended("match-1", "player-1") {
		t.Fatalf("a direct red must suspend the player")
	}
	if stats := l.Stats(); stats.Reds != 1 || stats.Suspensions != 1 || stats.Cards != 1 {
		t.Fatalf("stats = %+v, want one direct red", stats)
	}
}

func TestEndMatchBlocksBookings(t *testing.T) {
	l := newTestRefereeLedger(t)
	openTestMatch(t, l, "match-1")
	registerTestPlayer(t, l, "match-1", "player-1", "red")
	bookTestCard(t, l, "match-1", "card-1", "player-1", impl.CardYellow, 1000)
	match, err := l.EndMatch("match-1")
	if err != nil {
		t.Fatalf("EndMatch failed: %v", err)
	}
	if match.State != impl.MatchFinished {
		t.Fatalf("match = %+v, want finished", match)
	}
	if _, err := l.Book("match-1", "card-2", "player-1", impl.CardYellow, 1010); !errors.Is(err, impl.ErrMatchClosed) {
		t.Fatalf("book after finish error = %v, want ErrMatchClosed", err)
	}
	if active := l.ActiveMatches(); len(active) != 0 {
		t.Fatalf("active = %+v, want none", active)
	}
	if got := l.YellowCount("match-1", "player-1"); got != 1 {
		t.Fatalf("yellow count = %d, want 1", got)
	}
}

func TestBookRejectsDuplicateCard(t *testing.T) {
	l := newTestRefereeLedger(t)
	openTestMatch(t, l, "match-1")
	registerTestPlayer(t, l, "match-1", "player-1", "red")
	bookTestCard(t, l, "match-1", "card-1", "player-1", impl.CardYellow, 1000)
	if _, err := l.Book("match-1", "card-1", "player-1", impl.CardYellow, 1010); !errors.Is(err, impl.ErrCardExists) {
		t.Fatalf("duplicate card error = %v, want ErrCardExists", err)
	}
	if got := l.YellowCount("match-1", "player-1"); got != 1 {
		t.Fatalf("yellow count = %d, want 1", got)
	}
	if cards := l.Cards("match-1"); len(cards) != 1 {
		t.Fatalf("cards = %+v, want one", cards)
	}
}

func TestBookRejectsUnknownPlayer(t *testing.T) {
	l := newTestRefereeLedger(t)
	openTestMatch(t, l, "match-1")
	if _, err := l.Book("match-1", "card-1", "player-missing", impl.CardYellow, 1000); !errors.Is(err, impl.ErrPlayerNotFound) {
		t.Fatalf("unknown player error = %v, want ErrPlayerNotFound", err)
	}
	if stats := l.Stats(); stats.Cards != 0 {
		t.Fatalf("stats = %+v, want no cards", stats)
	}
}

func TestBookRejectsCardOnSentOffPlayer(t *testing.T) {
	l := newTestRefereeLedger(t)
	openTestMatch(t, l, "match-1")
	registerTestPlayer(t, l, "match-1", "player-1", "red")
	bookTestCard(t, l, "match-1", "card-1", "player-1", impl.CardRed, 1000)
	if _, err := l.Book("match-1", "card-2", "player-1", impl.CardYellow, 1010); !errors.Is(err, impl.ErrPlayerSentOff) {
		t.Fatalf("card on sent-off player error = %v, want ErrPlayerSentOff", err)
	}
	if got := l.YellowCount("match-1", "player-1"); got != 0 {
		t.Fatalf("yellow count = %d, want 0", got)
	}
	if cards := l.Cards("match-1"); len(cards) != 1 {
		t.Fatalf("cards = %+v, want only the red", cards)
	}
}

func TestOpenMatchEnforcesMatchCap(t *testing.T) {
	cfg := testRefereeConfig()
	cfg.MaxMatches = 2
	l := impl.NewRefereeCardLedger(cfg)
	openTestMatch(t, l, "match-1")
	openTestMatch(t, l, "match-2")
	if _, err := l.OpenMatch("match-3", "red", "blue"); !errors.Is(err, impl.ErrMatchCap) {
		t.Fatalf("match cap error = %v, want ErrMatchCap", err)
	}
	if stats := l.Stats(); stats.Matches != 2 {
		t.Fatalf("stats = %+v, want two matches", stats)
	}
}

func TestBookEnforcesCardCap(t *testing.T) {
	cfg := testRefereeConfig()
	cfg.MaxCards = 2
	l := impl.NewRefereeCardLedger(cfg)
	openTestMatch(t, l, "match-1")
	registerTestPlayer(t, l, "match-1", "player-1", "red")
	registerTestPlayer(t, l, "match-1", "player-2", "blue")
	registerTestPlayer(t, l, "match-1", "player-3", "red")
	bookTestCard(t, l, "match-1", "card-1", "player-1", impl.CardYellow, 1000)
	bookTestCard(t, l, "match-1", "card-2", "player-2", impl.CardYellow, 1010)
	if _, err := l.Book("match-1", "card-3", "player-3", impl.CardYellow, 1020); !errors.Is(err, impl.ErrCardCap) {
		t.Fatalf("card cap error = %v, want ErrCardCap", err)
	}
	if cards := l.Cards("match-1"); len(cards) != 2 {
		t.Fatalf("cards = %+v, want two", cards)
	}
}

func TestSnapshotRestoresCards(t *testing.T) {
	l := newTestRefereeLedger(t)
	openTestMatch(t, l, "match-1")
	registerTestPlayer(t, l, "match-1", "player-1", "red")
	registerTestPlayer(t, l, "match-1", "player-2", "blue")
	bookTestCard(t, l, "match-1", "card-1", "player-1", impl.CardYellow, 1000)
	bookTestCard(t, l, "match-1", "card-2", "player-2", impl.CardRed, 1010)
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewRefereeCardLedger(testRefereeConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.YellowCount("match-1", "player-1"); got != 1 {
		t.Fatalf("player-1 yellow count = %d, want 1", got)
	}
	if !restored.RedCount("match-1", "player-2") || !restored.Suspended("match-1", "player-2") {
		t.Fatalf("player-2 must stay sent off after restore")
	}
	if cards := restored.Cards("match-1"); len(cards) != 2 {
		t.Fatalf("restored cards = %+v, want two", cards)
	}
	if _, err := restored.Book("match-1", "card-3", "player-2", impl.CardYellow, 1020); !errors.Is(err, impl.ErrPlayerSentOff) {
		t.Fatalf("card on restored sent-off player error = %v, want ErrPlayerSentOff", err)
	}
	bookTestCard(t, restored, "match-1", "card-3", "player-1", impl.CardYellow, 1030)
	if !restored.RedCount("match-1", "player-1") || !restored.Suspended("match-1", "player-1") {
		t.Fatalf("player-1 must be sent off after the restored second yellow")
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	l := newTestRefereeLedger(t)
	openTestMatch(t, l, "match-1")
	registerTestPlayer(t, l, "match-1", "player-1", "red")
	bookTestCard(t, l, "match-1", "card-1", "player-1", impl.CardYellow, 1000)
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := l.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken snapshot error = %v, want ErrBadSnapshot", err)
	}
	if got := l.YellowCount("match-1", "player-1"); got != 1 {
		t.Fatalf("yellow count after rejected restore = %d, want 1", got)
	}
	if cards := l.Cards("match-1"); len(cards) != 1 {
		t.Fatalf("cards after rejected restore = %+v, want one", cards)
	}
}

func TestConcurrentDistinctMatchesAreIsolated(t *testing.T) {
	cfg := testRefereeConfig()
	cfg.MaxMatches = 16
	l := impl.NewRefereeCardLedger(cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		id := fmt.Sprintf("match-%02d", i)
		openTestMatch(t, l, id)
		registerTestPlayer(t, l, id, "player-1", "red")
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = l.Book(fmt.Sprintf("match-%02d", i), "card-1", "player-1", impl.CardYellow, 1000)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("match %d card failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		id := fmt.Sprintf("match-%02d", i)
		if got := l.YellowCount(id, "player-1"); got != 1 {
			t.Fatalf("%s yellow count = %d, want 1", id, got)
		}
		match, ok := l.Match(id)
		if !ok || match.Cards != 1 || match.Yellows != 1 {
			t.Fatalf("%s = %+v/%v, want one yellow card", id, match, ok)
		}
	}
	if stats := l.Stats(); stats.Cards != workers || stats.Yellows != workers {
		t.Fatalf("stats = %+v, want %d yellow cards", stats, workers)
	}
}
