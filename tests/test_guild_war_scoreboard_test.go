package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-guild-war-scoreboard"
)

func scoreboardTestConfig() impl.ScoreboardConfig {
	return impl.ScoreboardConfig{
		MaxGuilds:       8,
		MaxReceipts:     8,
		MaxBatch:        4,
		MaxContribution: 1000,
		MaxTop:          4,
		BoardSize:       3,
		WarRetention:    1,
	}
}

func mustRegisterGuild(t *testing.T, s *impl.GuildWarScoreboard, guildID string) impl.GuildRecord {
	t.Helper()
	record, err := s.RegisterGuild(guildID)
	if err != nil {
		t.Fatalf("RegisterGuild(%q): %v", guildID, err)
	}
	return record
}

func mustSubmitContribution(t *testing.T, s *impl.GuildWarScoreboard, receiptID, guildID string, points int64) impl.SubmitResult {
	t.Helper()
	result, err := s.SubmitContribution(impl.Contribution{ReceiptID: receiptID, GuildID: guildID, Points: points})
	if err != nil {
		t.Fatalf("SubmitContribution(%q, %q, %d): %v", receiptID, guildID, points, err)
	}
	return result
}

func mustRefreshGuildBoard(t *testing.T, s *impl.GuildWarScoreboard) impl.BoardReport {
	t.Helper()
	report, err := s.RefreshBoard()
	if err != nil {
		t.Fatalf("RefreshBoard: %v", err)
	}
	return report
}

func TestConfigureRejectsDegenerateScoreboardBounds(t *testing.T) {
	s := impl.NewGuildWarScoreboard(scoreboardTestConfig())
	if err := s.Configure(impl.ScoreboardConfig{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	badTop := scoreboardTestConfig()
	badTop.MaxTop = 9
	if err := s.Configure(badTop); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(top above roster) error = %v, want ErrInvalidArgument", err)
	}
	badBoard := scoreboardTestConfig()
	badBoard.BoardSize = 5
	if err := s.Configure(badBoard); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(board above top) error = %v, want ErrInvalidArgument", err)
	}
	got := s.Config()
	if got.MaxGuilds != 8 || got.MaxReceipts != 8 || got.MaxBatch != 4 || got.MaxContribution != 1000 || got.MaxTop != 4 || got.BoardSize != 3 {
		t.Fatalf("Config after rejected configure = %+v, want the original bounds", got)
	}
}

func TestConfigureAppliesTighterBoundsAndKeepsScores(t *testing.T) {
	s := impl.NewGuildWarScoreboard(scoreboardTestConfig())
	first := mustRegisterGuild(t, s, "guild-a")
	if first.Score != 0 || first.War != 1 || first.State != impl.GuildActive {
		t.Fatalf("registered guild = %+v, want an active zero score", first)
	}
	mustSubmitContribution(t, s, "receipt-1", "guild-a", 300)
	tight := impl.ScoreboardConfig{
		MaxGuilds:       8,
		MaxReceipts:     8,
		MaxBatch:        2,
		MaxContribution: 500,
		MaxTop:          2,
		BoardSize:       1,
		WarRetention:    2,
	}
	if err := s.Configure(tight); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	got := s.Config()
	if got.MaxContribution != 500 || got.MaxBatch != 2 || got.MaxTop != 2 || got.BoardSize != 1 {
		t.Fatalf("Config after configure = %+v, want the tight bounds", got)
	}
	kept, ok := s.GuildScore("guild-a")
	if !ok || kept.Score != 300 || kept.Contributions != 1 || kept.War != 1 || kept.State != impl.GuildActive {
		t.Fatalf("guild-a after configure = %+v/%v, want the score untouched", kept, ok)
	}
	if _, err := s.SubmitContribution(impl.Contribution{ReceiptID: "receipt-2", GuildID: "guild-a", Points: 600}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("contribution above the new maximum error = %v, want ErrInvalidArgument", err)
	}
	grown := mustSubmitContribution(t, s, "receipt-2", "guild-a", 200)
	if grown.Score != 500 || grown.Points != 200 {
		t.Fatalf("contribution after configure = %+v, want 500", grown)
	}
	report := mustRefreshGuildBoard(t, s)
	if report.Size != 1 || report.Entries != 1 {
		t.Fatalf("board report after configure = %+v, want one entry", report)
	}
}

func TestRegisterGuildStartsAtZeroScore(t *testing.T) {
	s := impl.NewGuildWarScoreboard(scoreboardTestConfig())
	record := mustRegisterGuild(t, s, "guild-a")
	if record.GuildID != "guild-a" || record.Score != 0 || record.Contributions != 0 || record.War != 1 || record.State != impl.GuildActive || record.Sequence != 1 {
		t.Fatalf("registered record = %+v, want an active zero score at sequence 1", record)
	}
	if _, err := s.RegisterGuild("guild-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("duplicate registration error = %v, want ErrInvalidArgument", err)
	}
	if _, err := s.RegisterGuild(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty registration error = %v, want ErrInvalidArgument", err)
	}
	stats := s.Stats()
	if stats.Registrations != 1 || stats.Guilds != 1 || stats.Active != 1 || stats.Archived != 0 || stats.Receipts != 0 || stats.TopScore != 0 {
		t.Fatalf("stats = %+v, want one active registration", stats)
	}
	if got := s.GuildCount(); got != 1 {
		t.Fatalf("GuildCount = %d, want 1", got)
	}
}

func TestRegisterGuildsRejectsDuplicatesAndEmptyIdentities(t *testing.T) {
	s := impl.NewGuildWarScoreboard(scoreboardTestConfig())
	if _, err := s.RegisterGuilds(nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty batch error = %v, want ErrInvalidArgument", err)
	}
	if _, err := s.RegisterGuilds([]string{"guild-a", "guild-a"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("duplicate guild batch error = %v, want ErrInvalidArgument", err)
	}
	if _, err := s.RegisterGuilds([]string{"guild-a", ""}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty identity batch error = %v, want ErrInvalidArgument", err)
	}
	over := []string{"guild-a", "guild-b", "guild-c", "guild-d", "guild-e"}
	if _, err := s.RegisterGuilds(over); !errors.Is(err, impl.ErrBatchBudget) {
		t.Fatalf("over batch limit error = %v, want ErrBatchBudget", err)
	}
	result, err := s.RegisterGuilds([]string{"guild-a", "guild-b", "guild-c"})
	if err != nil {
		t.Fatalf("RegisterGuilds(valid): %v", err)
	}
	if result.Accepted != 3 || result.Rejected != 0 {
		t.Fatalf("batch result = %+v, want three accepted", result)
	}
	if got := s.GuildCount(); got != 3 {
		t.Fatalf("GuildCount after batch = %d, want 3", got)
	}
	for _, guildID := range []string{"guild-a", "guild-b", "guild-c"} {
		record, ok := s.GuildScore(guildID)
		if !ok || record.Score != 0 || record.State != impl.GuildActive {
			t.Fatalf("%s after batch = %+v/%v, want an active zero score", guildID, record, ok)
		}
	}
	if _, err := s.RegisterGuilds([]string{"guild-d", "guild-a"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("batch with an active guild error = %v, want ErrInvalidArgument", err)
	}
	if got := s.GuildCount(); got != 3 {
		t.Fatalf("GuildCount after rejected batch = %d, want 3", got)
	}
}

func TestSubmitContributionAccumulatesScore(t *testing.T) {
	s := impl.NewGuildWarScoreboard(scoreboardTestConfig())
	mustRegisterGuild(t, s, "guild-a")
	first := mustSubmitContribution(t, s, "receipt-1", "guild-a", 100)
	if first.ReceiptID != "receipt-1" || first.Score != 100 || first.Points != 100 || first.War != 1 || first.Sequence != 2 {
		t.Fatalf("first contribution = %+v, want score 100 at sequence 2", first)
	}
	second := mustSubmitContribution(t, s, "receipt-2", "guild-a", 250)
	if second.Score != 350 || second.Points != 250 || second.Sequence != 3 {
		t.Fatalf("second contribution = %+v, want score 350 at sequence 3", second)
	}
	record, ok := s.GuildScore("guild-a")
	if !ok || record.Score != 350 || record.Contributions != 2 || record.Sequence != 3 || record.State != impl.GuildActive {
		t.Fatalf("guild-a record = %+v/%v, want score 350 from two contributions", record, ok)
	}
	stats := s.Stats()
	if stats.Submissions != 2 || stats.Rejections != 0 || stats.Receipts != 2 || stats.TopScore != 350 {
		t.Fatalf("stats = %+v, want two accepted contributions", stats)
	}
	if got := s.ReceiptCount(); got != 2 {
		t.Fatalf("ReceiptCount = %d, want 2", got)
	}
}

func TestSubmitContributionRejectsConsumedReceipt(t *testing.T) {
	s := impl.NewGuildWarScoreboard(scoreboardTestConfig())
	mustRegisterGuild(t, s, "guild-a")
	mustSubmitContribution(t, s, "receipt-1", "guild-a", 100)
	if _, err := s.SubmitContribution(impl.Contribution{ReceiptID: "receipt-1", GuildID: "guild-a", Points: 100}); !errors.Is(err, impl.ErrReceiptConsumed) {
		t.Fatalf("replayed receipt error = %v, want ErrReceiptConsumed", err)
	}
	if _, err := s.SubmitContribution(impl.Contribution{ReceiptID: "", GuildID: "guild-a", Points: 50}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty receipt error = %v, want ErrInvalidArgument", err)
	}
	if _, err := s.SubmitContribution(impl.Contribution{ReceiptID: "receipt-2", GuildID: "", Points: 50}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty guild error = %v, want ErrInvalidArgument", err)
	}
	record, ok := s.GuildScore("guild-a")
	if !ok || record.Score != 100 || record.Contributions != 1 || record.Sequence != 2 {
		t.Fatalf("guild-a after rejected submissions = %+v/%v, want the first contribution intact", record, ok)
	}
	stats := s.Stats()
	if stats.Submissions != 1 || stats.Rejections != 3 || stats.Receipts != 1 {
		t.Fatalf("stats = %+v, want one accepted contribution and three rejections", stats)
	}
}

func TestSubmitContributionRejectsUnknownArchivedAndOversized(t *testing.T) {
	s := impl.NewGuildWarScoreboard(scoreboardTestConfig())
	mustRegisterGuild(t, s, "guild-a")
	if _, err := s.SubmitContribution(impl.Contribution{ReceiptID: "receipt-1", GuildID: "guild-a", Points: 0}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero points error = %v, want ErrInvalidArgument", err)
	}
	if _, err := s.SubmitContribution(impl.Contribution{ReceiptID: "receipt-2", GuildID: "guild-a", Points: 1001}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("oversized points error = %v, want ErrInvalidArgument", err)
	}
	if _, err := s.SubmitContribution(impl.Contribution{ReceiptID: "receipt-3", GuildID: "guild-ghost", Points: 50}); !errors.Is(err, impl.ErrGuildNotFound) {
		t.Fatalf("unknown guild error = %v, want ErrGuildNotFound", err)
	}
	if got := s.RotateWar(); got != 2 {
		t.Fatalf("RotateWar = %d, want 2", got)
	}
	if _, err := s.SubmitContribution(impl.Contribution{ReceiptID: "receipt-4", GuildID: "guild-a", Points: 50}); !errors.Is(err, impl.ErrWarStale) {
		t.Fatalf("archived guild error = %v, want ErrWarStale", err)
	}
	if _, err := s.RankOf("guild-a"); !errors.Is(err, impl.ErrWarStale) {
		t.Fatalf("archived rank error = %v, want ErrWarStale", err)
	}
	stats := s.Stats()
	if stats.Submissions != 0 || stats.Rejections != 4 || stats.Receipts != 0 {
		t.Fatalf("stats = %+v, want no accepted contributions", stats)
	}
}

func TestSubmitBatchEnforcesReceiptAndBatchBudgets(t *testing.T) {
	cfg := scoreboardTestConfig()
	cfg.MaxBatch = 3
	cfg.MaxReceipts = 4
	s := impl.NewGuildWarScoreboard(cfg)
	for _, guildID := range []string{"guild-a", "guild-b", "guild-c"} {
		mustRegisterGuild(t, s, guildID)
	}
	over := []impl.Contribution{
		{ReceiptID: "receipt-1", GuildID: "guild-a", Points: 10},
		{ReceiptID: "receipt-2", GuildID: "guild-b", Points: 20},
		{ReceiptID: "receipt-3", GuildID: "guild-c", Points: 30},
		{ReceiptID: "receipt-4", GuildID: "guild-a", Points: 40},
	}
	if _, err := s.SubmitBatch(over); !errors.Is(err, impl.ErrBatchBudget) {
		t.Fatalf("over batch limit error = %v, want ErrBatchBudget", err)
	}
	duplicated := []impl.Contribution{
		{ReceiptID: "receipt-1", GuildID: "guild-a", Points: 10},
		{ReceiptID: "receipt-1", GuildID: "guild-b", Points: 20},
	}
	if _, err := s.SubmitBatch(duplicated); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("duplicate receipt batch error = %v, want ErrInvalidArgument", err)
	}
	unknown := []impl.Contribution{
		{ReceiptID: "receipt-1", GuildID: "guild-a", Points: 10},
		{ReceiptID: "receipt-2", GuildID: "guild-ghost", Points: 20},
	}
	if _, err := s.SubmitBatch(unknown); !errors.Is(err, impl.ErrGuildNotFound) {
		t.Fatalf("unknown guild batch error = %v, want ErrGuildNotFound", err)
	}
	if got := s.ReceiptCount(); got != 0 {
		t.Fatalf("ReceiptCount after rejected batches = %d, want 0", got)
	}
	result, err := s.SubmitBatch([]impl.Contribution{
		{ReceiptID: "receipt-1", GuildID: "guild-a", Points: 100},
		{ReceiptID: "receipt-2", GuildID: "guild-b", Points: 200},
		{ReceiptID: "receipt-3", GuildID: "guild-c", Points: 300},
	})
	if err != nil {
		t.Fatalf("SubmitBatch(valid): %v", err)
	}
	if result.Accepted != 3 || result.Rejected != 0 {
		t.Fatalf("batch result = %+v, want three accepted", result)
	}
	if got := s.ReceiptCount(); got != 3 {
		t.Fatalf("ReceiptCount after batch = %d, want 3", got)
	}
	noRoom := []impl.Contribution{
		{ReceiptID: "receipt-4", GuildID: "guild-a", Points: 50},
		{ReceiptID: "receipt-5", GuildID: "guild-b", Points: 60},
	}
	if _, err := s.SubmitBatch(noRoom); !errors.Is(err, impl.ErrReceiptCapacity) {
		t.Fatalf("over receipt capacity batch error = %v, want ErrReceiptCapacity", err)
	}
	if got := s.ReceiptCount(); got != 3 {
		t.Fatalf("ReceiptCount after rejected capacity batch = %d, want 3", got)
	}
	for guildID, want := range map[string]int64{"guild-a": 100, "guild-b": 200, "guild-c": 300} {
		record, ok := s.GuildScore(guildID)
		if !ok || record.Score != want {
			t.Fatalf("%s after rejected capacity batch = %+v/%v, want %d", guildID, record, ok, want)
		}
	}
	single := mustSubmitContribution(t, s, "receipt-4", "guild-a", 50)
	if single.Score != 150 {
		t.Fatalf("single contribution after capacity batch = %+v, want 150", single)
	}
	if _, err := s.SubmitContribution(impl.Contribution{ReceiptID: "receipt-5", GuildID: "guild-b", Points: 60}); !errors.Is(err, impl.ErrReceiptCapacity) {
		t.Fatalf("full ledger error = %v, want ErrReceiptCapacity", err)
	}
	stats := s.Stats()
	if stats.Submissions != 4 || stats.Rejections != 5 || stats.Receipts != 4 {
		t.Fatalf("stats = %+v, want four submissions and five rejections", stats)
	}
}

func TestRankOfOrdersByScoreThenEarlierSequence(t *testing.T) {
	s := impl.NewGuildWarScoreboard(scoreboardTestConfig())
	mustRegisterGuild(t, s, "guild-a")
	mustSubmitContribution(t, s, "receipt-1", "guild-a", 300)
	mustRegisterGuild(t, s, "guild-b")
	mustSubmitContribution(t, s, "receipt-2", "guild-b", 500)
	mustRegisterGuild(t, s, "guild-c")
	mustSubmitContribution(t, s, "receipt-3", "guild-c", 300)
	mustRegisterGuild(t, s, "guild-d")
	mustSubmitContribution(t, s, "receipt-4", "guild-d", 500)
	cases := []struct {
		guild string
		rank  int
		score int64
	}{
		{"guild-b", 1, 500},
		{"guild-d", 2, 500},
		{"guild-a", 3, 300},
		{"guild-c", 4, 300},
	}
	for _, c := range cases {
		report, err := s.RankOf(c.guild)
		if err != nil {
			t.Fatalf("RankOf(%q): %v", c.guild, err)
		}
		if report.GuildID != c.guild || report.Rank != c.rank || report.Score != c.score || report.War != 1 {
			t.Fatalf("RankOf(%q) = %+v, want rank %d at %d", c.guild, report, c.rank, c.score)
		}
	}
	top, err := s.TopGuilds(2)
	if err != nil {
		t.Fatalf("TopGuilds(2): %v", err)
	}
	if len(top) != 2 || top[0].GuildID != "guild-b" || top[0].Rank != 1 || top[1].GuildID != "guild-d" || top[1].Rank != 2 {
		t.Fatalf("TopGuilds(2) = %+v, want guild-b then guild-d", top)
	}
}

func TestTopGuildsEnforcesCeilingBudget(t *testing.T) {
	cfg := scoreboardTestConfig()
	cfg.MaxTop = 3
	cfg.BoardSize = 3
	s := impl.NewGuildWarScoreboard(cfg)
	for i := 1; i <= 5; i++ {
		guildID := fmt.Sprintf("guild-%d", i)
		mustRegisterGuild(t, s, guildID)
		mustSubmitContribution(t, s, fmt.Sprintf("receipt-%d", i), guildID, int64(100*i))
	}
	for _, limit := range []int{0, -1} {
		if _, err := s.TopGuilds(limit); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("TopGuilds(%d) error = %v, want ErrInvalidArgument", limit, err)
		}
	}
	if _, err := s.TopGuilds(4); !errors.Is(err, impl.ErrBoardBudget) {
		t.Fatalf("TopGuilds(4) error = %v, want ErrBoardBudget", err)
	}
	top, err := s.TopGuilds(3)
	if err != nil {
		t.Fatalf("TopGuilds(3): %v", err)
	}
	if len(top) != 3 || top[0].GuildID != "guild-5" || top[1].GuildID != "guild-4" || top[2].GuildID != "guild-3" {
		t.Fatalf("TopGuilds(3) = %+v, want guild-5, guild-4, guild-3", top)
	}
	for i, entry := range top {
		if entry.Rank != i+1 || entry.Score != int64(500-100*i) {
			t.Fatalf("TopGuilds(3)[%d] = %+v, want rank %d at %d", i, entry, i+1, 500-100*i)
		}
	}
}

func TestRefreshBoardMaterializesLeadingGuilds(t *testing.T) {
	cfg := scoreboardTestConfig()
	cfg.BoardSize = 2
	s := impl.NewGuildWarScoreboard(cfg)
	mustRegisterGuild(t, s, "guild-a")
	mustSubmitContribution(t, s, "receipt-1", "guild-a", 100)
	mustRegisterGuild(t, s, "guild-b")
	mustSubmitContribution(t, s, "receipt-2", "guild-b", 300)
	mustRegisterGuild(t, s, "guild-c")
	mustSubmitContribution(t, s, "receipt-3", "guild-c", 200)
	if entries := s.Board(); len(entries) != 0 {
		t.Fatalf("Board before refresh = %+v, want no entries", entries)
	}
	status := s.BoardStatus()
	if status.War != 1 || status.Size != 2 || status.Entries != 0 || status.Refreshed || !status.Stale {
		t.Fatalf("BoardStatus before refresh = %+v, want a stale unrefreshed board", status)
	}
	report := mustRefreshGuildBoard(t, s)
	if report.War != 1 || report.Size != 2 || report.Entries != 2 || !report.Refreshed || report.Stale {
		t.Fatalf("RefreshBoard report = %+v, want two fresh entries", report)
	}
	entries := s.Board()
	if len(entries) != 2 || entries[0].GuildID != "guild-b" || entries[0].Rank != 1 || entries[1].GuildID != "guild-c" || entries[1].Rank != 2 {
		t.Fatalf("Board after refresh = %+v, want guild-b then guild-c", entries)
	}
	mustRegisterGuild(t, s, "guild-d")
	mustSubmitContribution(t, s, "receipt-4", "guild-d", 400)
	status = s.BoardStatus()
	if !status.Stale || !status.Refreshed || status.Entries != 2 || status.Size != 2 {
		t.Fatalf("BoardStatus after a new contribution = %+v, want the previous board marked stale", status)
	}
	entries = s.Board()
	if len(entries) != 2 || entries[0].GuildID != "guild-b" {
		t.Fatalf("Board while stale = %+v, want the previous entries", entries)
	}
	mustRefreshGuildBoard(t, s)
	entries = s.Board()
	if len(entries) != 2 || entries[0].GuildID != "guild-d" || entries[1].GuildID != "guild-b" {
		t.Fatalf("Board after second refresh = %+v, want guild-d then guild-b", entries)
	}
	if got := s.Stats().Refreshes; got != 2 {
		t.Fatalf("Refreshes = %d, want 2", got)
	}
}

func TestGuildCapacityCountsArchivedGuilds(t *testing.T) {
	cfg := scoreboardTestConfig()
	cfg.MaxGuilds = 3
	cfg.MaxBatch = 2
	cfg.MaxReceipts = 5
	s := impl.NewGuildWarScoreboard(cfg)
	for _, guildID := range []string{"guild-a", "guild-b", "guild-c"} {
		mustRegisterGuild(t, s, guildID)
	}
	if _, err := s.RegisterGuild("guild-d"); !errors.Is(err, impl.ErrGuildCapacity) {
		t.Fatalf("over guild capacity error = %v, want ErrGuildCapacity", err)
	}
	if _, err := s.RegisterGuild("guild-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("re-registration error = %v, want ErrInvalidArgument", err)
	}
	mustSubmitContribution(t, s, "receipt-1", "guild-a", 100)
	if got := s.RotateWar(); got != 2 {
		t.Fatalf("RotateWar = %d, want 2", got)
	}
	if got := s.ArchivedGuildCount(); got != 3 {
		t.Fatalf("ArchivedGuildCount = %d, want 3", got)
	}
	if _, err := s.RegisterGuild("guild-d"); !errors.Is(err, impl.ErrGuildCapacity) {
		t.Fatalf("new guild with archived roster error = %v, want ErrGuildCapacity", err)
	}
	reactivated := mustRegisterGuild(t, s, "guild-a")
	if reactivated.Score != 0 || reactivated.War != 2 || reactivated.State != impl.GuildActive {
		t.Fatalf("reactivated record = %+v, want an active zero score in war 2", reactivated)
	}
	if got := s.ActiveGuildCount(); got != 1 {
		t.Fatalf("ActiveGuildCount after reactivation = %d, want 1", got)
	}
	if got := s.ArchivedGuildCount(); got != 2 {
		t.Fatalf("ArchivedGuildCount after reactivation = %d, want 2", got)
	}
	if err := s.WithdrawGuild("guild-b"); err != nil {
		t.Fatalf("WithdrawGuild(guild-b): %v", err)
	}
	if got := s.GuildCount(); got != 2 {
		t.Fatalf("GuildCount after withdrawal = %d, want 2", got)
	}
	added := mustRegisterGuild(t, s, "guild-d")
	if added.Score != 0 || added.State != impl.GuildActive {
		t.Fatalf("registration after freeing a slot = %+v, want an active zero score", added)
	}
	if got := s.GuildCount(); got != 3 {
		t.Fatalf("GuildCount after refill = %d, want 3", got)
	}
	stats := s.Stats()
	if stats.Removals != 1 || stats.Wars != 1 || stats.Guilds != 3 || stats.Active != 2 || stats.Archived != 1 {
		t.Fatalf("stats = %+v, want one withdrawal and one war rotation", stats)
	}
}

func TestRotateWarArchivesScoresAndReceipts(t *testing.T) {
	cfg := scoreboardTestConfig()
	cfg.MaxBatch = 2
	s := impl.NewGuildWarScoreboard(cfg)
	mustRegisterGuild(t, s, "guild-a")
	mustSubmitContribution(t, s, "receipt-1", "guild-a", 300)
	mustRegisterGuild(t, s, "guild-b")
	mustSubmitContribution(t, s, "receipt-2", "guild-b", 500)
	if got := s.RotateWar(); got != 2 {
		t.Fatalf("RotateWar = %d, want 2", got)
	}
	if got := s.War(); got != 2 {
		t.Fatalf("War = %d, want 2", got)
	}
	if got := s.ActiveGuildCount(); got != 0 {
		t.Fatalf("ActiveGuildCount = %d, want 0", got)
	}
	if got := s.ArchivedGuildCount(); got != 2 {
		t.Fatalf("ArchivedGuildCount = %d, want 2", got)
	}
	if got := s.GuildCount(); got != 2 {
		t.Fatalf("GuildCount = %d, want 2", got)
	}
	if got := s.ReceiptCount(); got != 2 {
		t.Fatalf("ReceiptCount = %d, want the submitted receipts retained", got)
	}
	archived, ok := s.GuildScore("guild-b")
	if !ok || archived.Score != 500 || archived.War != 1 || archived.State != impl.GuildArchived || archived.Contributions != 1 {
		t.Fatalf("guild-b after rotation = %+v/%v, want an archived war one score", archived, ok)
	}
	if _, err := s.RankOf("guild-b"); !errors.Is(err, impl.ErrWarStale) {
		t.Fatalf("archived rank error = %v, want ErrWarStale", err)
	}
	first, err := s.Compact()
	if err != nil {
		t.Fatalf("Compact at war 2: %v", err)
	}
	if first.Guilds != 0 || first.Receipts != 0 || first.Pending != 2 || first.War != 2 {
		t.Fatalf("compaction at war 2 = %+v, want everything retained", first)
	}
	mustRegisterGuild(t, s, "guild-c")
	mustSubmitContribution(t, s, "receipt-3", "guild-c", 100)
	if got := s.RotateWar(); got != 3 {
		t.Fatalf("second rotation = %d, want 3", got)
	}
	second, err := s.Compact()
	if err != nil {
		t.Fatalf("Compact at war 3: %v", err)
	}
	if second.Guilds != 2 || second.Receipts != 2 || second.Pending != 1 || second.War != 3 {
		t.Fatalf("compaction at war 3 = %+v, want two guilds and two receipts reclaimed", second)
	}
	if got := s.GuildCount(); got != 1 {
		t.Fatalf("GuildCount after compaction = %d, want 1", got)
	}
	if got := s.ReceiptCount(); got != 1 {
		t.Fatalf("ReceiptCount after compaction = %d, want 1", got)
	}
	if _, ok := s.GuildScore("guild-a"); ok {
		t.Fatal("GuildScore returned a reclaimed record")
	}
	if _, ok := s.GuildScore("guild-c"); !ok {
		t.Fatal("GuildScore dropped a record inside the retention window")
	}
	last := s.Compaction()
	if last.Guilds != 2 || last.Receipts != 2 || last.Pending != 1 || last.War != 3 {
		t.Fatalf("Compaction = %+v, want the latest pass", last)
	}
	if got := s.RotateWar(); got != 4 {
		t.Fatalf("third rotation = %d, want 4", got)
	}
	third, err := s.Compact()
	if err != nil {
		t.Fatalf("third Compact: %v", err)
	}
	if third.Guilds != 1 || third.Receipts != 1 || third.Pending != 0 {
		t.Fatalf("third compaction = %+v, want the retained record reclaimed", third)
	}
	if got := s.GuildCount(); got != 0 {
		t.Fatalf("GuildCount after third compaction = %d, want 0", got)
	}
	if got := s.ReceiptCount(); got != 0 {
		t.Fatalf("ReceiptCount after third compaction = %d, want 0", got)
	}
	stats := s.Stats()
	if stats.Compactions != 3 || stats.Reclaimed != 3 || stats.ReceiptsReclaimed != 3 {
		t.Fatalf("stats after compactions = %+v, want three passes reclaiming three guilds and receipts", stats)
	}
}

func TestSnapshotRestorePreservesScoresBoardAndWar(t *testing.T) {
	cfg := scoreboardTestConfig()
	cfg.BoardSize = 2
	s := impl.NewGuildWarScoreboard(cfg)
	mustRegisterGuild(t, s, "guild-a")
	mustSubmitContribution(t, s, "receipt-1", "guild-a", 300)
	if got := s.RotateWar(); got != 2 {
		t.Fatalf("RotateWar = %d, want 2", got)
	}
	mustRegisterGuild(t, s, "guild-c")
	mustSubmitContribution(t, s, "receipt-2", "guild-c", 100)
	mustRefreshGuildBoard(t, s)
	before := s.Stats()
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	restored := impl.NewGuildWarScoreboard(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.War(); got != 2 {
		t.Fatalf("restored war = %d, want 2", got)
	}
	if got := restored.GuildCount(); got != 2 {
		t.Fatalf("restored GuildCount = %d, want 2", got)
	}
	if got := restored.ActiveGuildCount(); got != 1 {
		t.Fatalf("restored ActiveGuildCount = %d, want 1", got)
	}
	if got := restored.ArchivedGuildCount(); got != 1 {
		t.Fatalf("restored ArchivedGuildCount = %d, want 1", got)
	}
	if got := restored.ReceiptCount(); got != 2 {
		t.Fatalf("restored ReceiptCount = %d, want 2", got)
	}
	archived, ok := restored.GuildScore("guild-a")
	if !ok || archived.Score != 300 || archived.War != 1 || archived.State != impl.GuildArchived {
		t.Fatalf("restored guild-a = %+v/%v, want an archived war one score", archived, ok)
	}
	active, ok := restored.GuildScore("guild-c")
	if !ok || active.Score != 100 || active.War != 2 || active.State != impl.GuildActive {
		t.Fatalf("restored guild-c = %+v/%v, want an active war two score", active, ok)
	}
	rank, err := restored.RankOf("guild-c")
	if err != nil {
		t.Fatalf("RankOf(guild-c) after restore: %v", err)
	}
	if rank.Rank != 1 || rank.Score != 100 {
		t.Fatalf("rank after restore = %+v, want rank 1 at 100", rank)
	}
	entries := restored.Board()
	if len(entries) != 1 || entries[0].GuildID != "guild-c" || entries[0].Rank != 1 {
		t.Fatalf("restored board = %+v, want guild-c alone", entries)
	}
	status := restored.BoardStatus()
	if status.War != 2 || status.Size != 2 || status.Entries != 1 || !status.Refreshed || status.Stale {
		t.Fatalf("restored board status = %+v, want the snapshotted board", status)
	}
	next := mustSubmitContribution(t, restored, "receipt-3", "guild-c", 50)
	if next.Score != 150 || next.War != 2 {
		t.Fatalf("contribution after restore = %+v, want 150 in war 2", next)
	}
	stats := restored.Stats()
	if stats.Submissions != before.Submissions+1 || stats.Guilds != 2 {
		t.Fatalf("stats after restore = %+v, want the snapshotted counters plus one contribution", stats)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(corrupt) error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.War(); got != 2 {
		t.Fatalf("War after rejected restore = %d, want 2", got)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(nil) error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentSubmitDistinctGuilds(t *testing.T) {
	cfg := scoreboardTestConfig()
	cfg.MaxGuilds = 12
	cfg.MaxReceipts = 12
	cfg.MaxBatch = 8
	cfg.BoardSize = 3
	s := impl.NewGuildWarScoreboard(cfg)
	const count = 12
	for i := 0; i < count; i++ {
		mustRegisterGuild(t, s, fmt.Sprintf("guild-%02d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			guildID := fmt.Sprintf("guild-%02d", index)
			receiptID := fmt.Sprintf("receipt-%02d", index)
			points := int64(10 * (index + 1))
			result, err := s.SubmitContribution(impl.Contribution{ReceiptID: receiptID, GuildID: guildID, Points: points})
			if err != nil {
				failures <- fmt.Errorf("SubmitContribution(%q): %w", guildID, err)
				return
			}
			if result.Score != points || result.War != 1 {
				failures <- fmt.Errorf("SubmitContribution(%q) result = %+v", guildID, result)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent contribution: %v", err)
	}
	stats := s.Stats()
	if stats.Submissions != count || stats.Rejections != 0 || stats.Receipts != count || stats.Active != count {
		t.Fatalf("stats = %+v, want %d accepted contributions", stats, count)
	}
	if got := s.ReceiptCount(); got != count {
		t.Fatalf("ReceiptCount = %d, want %d", got, count)
	}
	for i := 0; i < count; i++ {
		guildID := fmt.Sprintf("guild-%02d", i)
		record, ok := s.GuildScore(guildID)
		if !ok || record.Score != int64(10*(i+1)) || record.Contributions != 1 || record.State != impl.GuildActive {
			t.Fatalf("%s = %+v/%v, want one accepted contribution", guildID, record, ok)
		}
	}
	report := mustRefreshGuildBoard(t, s)
	if report.Entries != 3 {
		t.Fatalf("board entries = %d, want 3", report.Entries)
	}
	entries := s.Board()
	if len(entries) != 3 || entries[0].Score != 120 || entries[1].Score != 110 || entries[2].Score != 100 {
		t.Fatalf("board = %+v, want the three highest scores", entries)
	}
	for _, entry := range entries {
		report, err := s.RankOf(entry.GuildID)
		if err != nil {
			t.Fatalf("RankOf(%q): %v", entry.GuildID, err)
		}
		if report.Rank != entry.Rank {
			t.Fatalf("RankOf(%q) = %d, want board rank %d", entry.GuildID, report.Rank, entry.Rank)
		}
	}
}
