package task

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-waf-bot-score-ledger"
)

func testBotScoreConfig() impl.Config {
	return impl.Config{
		MaxClients:    16,
		MaxSignals:    8,
		MaxNoteBytes:  64,
		BatchLimit:    8,
		RetainBlocked: 4,
		ByteBudget:    4096,
	}
}

func scoreWAFClient(t *testing.T, l *impl.BotScoreLedger, client, signal, verdict string, score int, note string) impl.ScoreReceipt {
	t.Helper()
	receipt, err := l.Score(impl.ScoreInput{
		Client:  client,
		Signal:  signal,
		Verdict: verdict,
		Score:   score,
		Note:    note,
	})
	if err != nil {
		t.Fatalf("Score(%s/%s) failed: %v", client, signal, err)
	}
	return receipt
}

func TestNewBotScoreLedgerStartsEmptyAndPurgesNothing(t *testing.T) {
	l := impl.NewBotScoreLedger(testBotScoreConfig())
	cfg := l.Config()
	if cfg.MaxClients != 16 || cfg.MaxSignals != 8 || cfg.MaxNoteBytes != 64 || cfg.BatchLimit != 8 || cfg.RetainBlocked != 4 {
		t.Fatalf("config = %+v, want the configured bounds", cfg)
	}
	if budget := l.Budget(); budget != 4096 {
		t.Fatalf("budget = %d, want 4096", budget)
	}
	if generation := l.Generation(); generation != 1 {
		t.Fatalf("generation = %d, want 1", generation)
	}
	if ids := l.ClientIDs(); len(ids) != 0 {
		t.Fatalf("clients = %v, want none", ids)
	}
	if signals := l.Signals(); len(signals) != 0 {
		t.Fatalf("signals = %v, want none", signals)
	}
	if count := l.ClientCount(); count != 0 {
		t.Fatalf("client count = %d, want 0", count)
	}
	if count := l.ScoreCount(); count != 0 {
		t.Fatalf("score count = %d, want 0", count)
	}
	if count := l.BlockedCount(); count != 0 {
		t.Fatalf("blocked count = %d, want 0", count)
	}
	if stats := l.Stats(); stats.Clients != 0 || stats.Scores != 0 || stats.Bytes != 0 {
		t.Fatalf("stats = %+v, want zero activity", stats)
	}
	result, err := l.PurgeBlocked(0)
	if err != nil {
		t.Fatalf("PurgeBlocked(0) on an empty ledger failed: %v", err)
	}
	if result.Dropped != 0 || result.Bytes != 0 || result.Clients != 0 {
		t.Fatalf("empty purge result = %+v, want nothing dropped", result)
	}
}

func TestConfigureRejectsNonPositiveBounds(t *testing.T) {
	l := impl.NewBotScoreLedger(testBotScoreConfig())
	noClients := testBotScoreConfig()
	noClients.MaxClients = 0
	if err := l.Configure(noClients); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero client limit error = %v, want ErrInvalidInput", err)
	}
	noSignals := testBotScoreConfig()
	noSignals.MaxSignals = 0
	if err := l.Configure(noSignals); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero signal limit error = %v, want ErrInvalidInput", err)
	}
	noNote := testBotScoreConfig()
	noNote.MaxNoteBytes = 0
	if err := l.Configure(noNote); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero note limit error = %v, want ErrInvalidInput", err)
	}
	noBatch := testBotScoreConfig()
	noBatch.BatchLimit = 0
	if err := l.Configure(noBatch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero batch limit error = %v, want ErrInvalidInput", err)
	}
	noBudget := testBotScoreConfig()
	noBudget.ByteBudget = 0
	if err := l.Configure(noBudget); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if cfg := l.Config(); cfg.MaxClients != 16 || cfg.MaxSignals != 8 {
		t.Fatalf("config after rejected updates = %+v, want the original bounds", cfg)
	}
	good := testBotScoreConfig()
	good.MaxClients = 32
	good.MaxSignals = 16
	good.ByteBudget = 8192
	if err := l.Configure(good); err != nil {
		t.Fatalf("Configure(good) failed: %v", err)
	}
	if cfg := l.Config(); cfg.MaxClients != 32 || cfg.MaxSignals != 16 {
		t.Fatalf("config after accepted update = %+v, want 32 clients and 16 signals", cfg)
	}
	if budget := l.Budget(); budget != 8192 {
		t.Fatalf("budget after accepted update = %d, want 8192", budget)
	}
}

func TestSetBudgetAndRetentionValidateBounds(t *testing.T) {
	l := impl.NewBotScoreLedger(testBotScoreConfig())
	if err := l.SetBudget(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if err := l.SetBudget(-8); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("negative budget error = %v, want ErrInvalidInput", err)
	}
	if err := l.SetBudget(2048); err != nil {
		t.Fatalf("SetBudget(2048) failed: %v", err)
	}
	if budget := l.Budget(); budget != 2048 {
		t.Fatalf("budget = %d, want 2048", budget)
	}
	if err := l.SetRetention(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero retention error = %v, want ErrInvalidInput", err)
	}
	if err := l.SetRetention(6); err != nil {
		t.Fatalf("SetRetention(6) failed: %v", err)
	}
	if cfg := l.Config(); cfg.RetainBlocked != 6 {
		t.Fatalf("retention = %d, want 6", cfg.RetainBlocked)
	}
	if bytes := l.Bytes(); bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0", bytes)
	}
}

func TestScoreRecordsClientAndSignal(t *testing.T) {
	l := impl.NewBotScoreLedger(testBotScoreConfig())
	receipt := scoreWAFClient(t, l, "client-a", "bot-signal-1", "block", 87, "probe")
	if receipt.ScoreID == "" {
		t.Fatal("receipt carried no score identifier")
	}
	if receipt.Duplicate || receipt.Hits != 1 || receipt.Score != 87 || receipt.Verdict != "block" || receipt.Bytes != 5 {
		t.Fatalf("receipt = %+v, want one freshly tracked block score with five bytes", receipt)
	}
	record, ok := l.Lookup("client-a", "bot-signal-1")
	if !ok {
		t.Fatal("tracked score is not retrievable")
	}
	if record.ID != receipt.ScoreID || record.Client != "client-a" || record.Signal != "bot-signal-1" || record.Verdict != "block" {
		t.Fatalf("score record = %+v, want client-a/bot-signal-1/block", record)
	}
	if record.Score != 87 || record.Hits != 1 || record.Bytes != 5 {
		t.Fatalf("score record = %+v, want score 87 with one hit and five bytes", record)
	}
	client, ok := l.Client("client-a")
	if !ok {
		t.Fatal("tracked client is not retrievable")
	}
	if client.Status != impl.StatusActive || client.Reason != "" || client.Scores != 1 || client.Events != 1 {
		t.Fatalf("client = %+v, want an active client with one score and one event", client)
	}
	if client.MaxScore != 87 || client.LastVerdict != "block" || client.Bytes != 5 {
		t.Fatalf("client = %+v, want max score 87, last verdict block and five bytes", client)
	}
	bucket, ok := l.SignalBucket("bot-signal-1")
	if !ok {
		t.Fatal("signal bucket bot-signal-1 is missing")
	}
	if bucket.Clients != 1 || bucket.Scores != 1 || bucket.Blocked != 0 || bucket.Bytes != 5 {
		t.Fatalf("signal bucket = %+v, want one active five-byte score", bucket)
	}
	if ids := l.ClientIDs(); len(ids) != 1 || ids[0] != "client-a" {
		t.Fatalf("client ids = %v, want [client-a]", ids)
	}
	if signals := l.Signals(); len(signals) != 1 || signals[0] != "bot-signal-1" {
		t.Fatalf("signals = %v, want [bot-signal-1]", signals)
	}
	if count := l.ClientCount(); count != 1 {
		t.Fatalf("client count = %d, want 1", count)
	}
	if count := l.ScoreCount(); count != 1 {
		t.Fatalf("score count = %d, want 1", count)
	}
	if count := l.BlockedCount(); count != 0 {
		t.Fatalf("blocked count = %d, want 0", count)
	}
	if count := l.VerdictCount("block"); count != 1 {
		t.Fatalf("block verdict count = %d, want 1", count)
	}
	if bytes := l.Bytes(); bytes != 5 {
		t.Fatalf("retained bytes = %d, want 5", bytes)
	}
	stats := l.Stats()
	if stats.Clients != 1 || stats.Scores != 1 || stats.Events != 1 || stats.Created != 1 || stats.Duplicates != 0 || stats.Bytes != 5 {
		t.Fatalf("stats = %+v, want one created score with five bytes", stats)
	}
}

func TestScoreBatchCreatesDistinctScores(t *testing.T) {
	l := impl.NewBotScoreLedger(testBotScoreConfig())
	result, err := l.ScoreBatch([]impl.ScoreInput{
		{Client: "client-a", Signal: "bot-signal-1", Verdict: "block", Score: 87, Note: "aaaa"},
		{Client: "client-b", Signal: "bot-signal-2", Verdict: "challenge", Score: 40, Note: "bb"},
		{Client: "client-a", Signal: "bot-signal-2", Verdict: "allow", Score: 10, Note: "c"},
	})
	if err != nil {
		t.Fatalf("ScoreBatch failed: %v", err)
	}
	if result.Submitted != 3 || result.Created != 3 || result.Duplicates != 0 {
		t.Fatalf("batch result = %+v, want three created scores", result)
	}
	if result.Clients != 2 || result.Scores != 3 || len(result.Receipts) != 3 {
		t.Fatalf("batch result = %+v, want two clients and three scores", result)
	}
	if ids := l.ClientIDs(); len(ids) != 2 || ids[0] != "client-a" || ids[1] != "client-b" {
		t.Fatalf("client ids = %v, want [client-a client-b]", ids)
	}
	if signals := l.Signals(); len(signals) != 2 || signals[0] != "bot-signal-1" || signals[1] != "bot-signal-2" {
		t.Fatalf("signals = %v, want [bot-signal-1 bot-signal-2]", signals)
	}
	client, ok := l.Client("client-a")
	if !ok {
		t.Fatal("client-a is missing")
	}
	if client.Scores != 2 || client.Events != 2 || client.MaxScore != 87 || client.LastVerdict != "allow" || client.Bytes != 5 {
		t.Fatalf("client-a = %+v, want two scores with max 87 and last verdict allow", client)
	}
	bucket, ok := l.SignalBucket("bot-signal-2")
	if !ok {
		t.Fatal("signal bucket bot-signal-2 is missing")
	}
	if bucket.Clients != 2 || bucket.Scores != 2 || bucket.Blocked != 0 || bucket.Bytes != 3 {
		t.Fatalf("signal bucket = %+v, want two three-byte scores", bucket)
	}
	if count := l.VerdictCount("grant"); count != 0 {
		t.Fatalf("unknown verdict count = %d, want 0", count)
	}
	if count := l.VerdictCount("allow"); count != 1 {
		t.Fatalf("allow verdict count = %d, want 1", count)
	}
	if bytes := l.Bytes(); bytes != 7 {
		t.Fatalf("retained bytes = %d, want 7", bytes)
	}
	stats := l.Stats()
	if stats.Batches != 1 || stats.Created != 3 || stats.Events != 3 || stats.Clients != 2 || stats.Bytes != 7 {
		t.Fatalf("stats = %+v, want one batch with three created scores", stats)
	}
}

func TestLookupFoldsRepeatScoreIntoSameEntry(t *testing.T) {
	l := impl.NewBotScoreLedger(testBotScoreConfig())
	first := scoreWAFClient(t, l, "client-a", "bot-signal-1", "block", 87, "probe")
	second := scoreWAFClient(t, l, "client-a", "bot-signal-1", "allow", 12, "other-note")
	if second.ScoreID != first.ScoreID {
		t.Fatalf("repeat score produced %q, want the tracked %q", second.ScoreID, first.ScoreID)
	}
	if !second.Duplicate || second.Hits != 2 || second.Score != 87 || second.Verdict != "block" || second.Bytes != 5 {
		t.Fatalf("repeat receipt = %+v, want a duplicate keeping the first score and verdict", second)
	}
	record, ok := l.Lookup("client-a", "bot-signal-1")
	if !ok {
		t.Fatal("lookup by client and signal found nothing")
	}
	if record.ID != first.ScoreID || record.Score != 87 || record.Verdict != "block" || record.Hits != 2 {
		t.Fatalf("folded record = %+v, want the first score kept with two hits", record)
	}
	client, ok := l.Client("client-a")
	if !ok {
		t.Fatal("client-a is missing")
	}
	if client.Scores != 1 || client.Events != 2 || client.MaxScore != 87 || client.LastVerdict != "block" || client.Bytes != 5 {
		t.Fatalf("client = %+v, want one score with two events and unchanged aggregates", client)
	}
	if count := l.VerdictCount("allow"); count != 0 {
		t.Fatalf("allow verdict count = %d, want 0 after folding", count)
	}
	if bytes := l.Bytes(); bytes != 5 {
		t.Fatalf("retained bytes = %d, want 5", bytes)
	}
	stats := l.Stats()
	if stats.Duplicates != 1 || stats.Created != 1 || stats.Events != 2 || stats.Scores != 1 {
		t.Fatalf("stats = %+v, want two events folded into one score", stats)
	}
}

func TestBlockClientSucceedsOnceThenRejects(t *testing.T) {
	l := impl.NewBotScoreLedger(testBotScoreConfig())
	scoreWAFClient(t, l, "client-a", "bot-signal-1", "block", 87, "probe")
	verdict, err := l.Block("client-a", "credential-stuffing")
	if err != nil {
		t.Fatalf("Block failed: %v", err)
	}
	if !verdict.Blocked || verdict.Status != impl.StatusBlocked || verdict.Reason != "credential-stuffing" || verdict.Scores != 1 || verdict.Bytes != 5 {
		t.Fatalf("block verdict = %+v, want a blocked client with one five-byte score", verdict)
	}
	if count := l.BlockedCount(); count != 1 {
		t.Fatalf("blocked count = %d, want 1", count)
	}
	if stats := l.Stats(); stats.Blocked != 1 {
		t.Fatalf("blocked count = %d, want 1", stats.Blocked)
	}
	client, ok := l.Client("client-a")
	if !ok || client.Status != impl.StatusBlocked || client.Reason != "credential-stuffing" {
		t.Fatalf("client after block = %+v/%v, want blocked with the reason", client, ok)
	}
	if _, err := l.Block("client-a", "second-reason"); !errors.Is(err, impl.ErrAlreadyBlocked) {
		t.Fatalf("second block error = %v, want ErrAlreadyBlocked", err)
	}
	client, ok = l.Client("client-a")
	if !ok || client.Status != impl.StatusBlocked || client.Reason != "credential-stuffing" {
		t.Fatalf("client after rejected block = %+v/%v, want the first reason kept", client, ok)
	}
	if stats := l.Stats(); stats.Blocked != 1 {
		t.Fatalf("blocked count after rejected block = %d, want 1", stats.Blocked)
	}
}

func TestUnblockAndPurgeBlockedReleaseClients(t *testing.T) {
	l := impl.NewBotScoreLedger(testBotScoreConfig())
	scoreWAFClient(t, l, "client-a", "bot-signal-1", "block", 87, "probe")
	scoreWAFClient(t, l, "client-b", "bot-signal-2", "block", 64, "probe")
	if _, err := l.Block("client-a", "rule-a"); err != nil {
		t.Fatalf("Block(client-a) failed: %v", err)
	}
	if _, err := l.Block("client-b", "rule-b"); err != nil {
		t.Fatalf("Block(client-b) failed: %v", err)
	}
	result, err := l.PurgeBlocked(1)
	if err != nil {
		t.Fatalf("PurgeBlocked(1) failed: %v", err)
	}
	if result.Dropped != 1 || result.Bytes != 5 || result.Clients != 1 {
		t.Fatalf("purge result = %+v, want the oldest blocked client and its score dropped", result)
	}
	if count := l.ClientCount(); count != 1 {
		t.Fatalf("client count = %d, want 1", count)
	}
	if count := l.ScoreCount(); count != 1 {
		t.Fatalf("score count = %d, want 1", count)
	}
	if count := l.BlockedCount(); count != 1 {
		t.Fatalf("blocked count = %d, want 1", count)
	}
	if _, ok := l.Client("client-a"); ok {
		t.Fatal("purged client-a is still visible")
	}
	if _, err := l.Unblock("client-a"); !errors.Is(err, impl.ErrClientMissing) {
		t.Fatalf("unblock of a purged client error = %v, want ErrClientMissing", err)
	}
	verdict, err := l.Unblock("client-b")
	if err != nil {
		t.Fatalf("Unblock(client-b) failed: %v", err)
	}
	if !verdict.Unblocked || verdict.Status != impl.StatusActive || verdict.Reason != "" || verdict.Scores != 1 || verdict.Bytes != 5 {
		t.Fatalf("unblock verdict = %+v, want an active client with one five-byte score", verdict)
	}
	if count := l.BlockedCount(); count != 0 {
		t.Fatalf("blocked count = %d, want 0", count)
	}
	if _, err := l.Unblock("client-b"); !errors.Is(err, impl.ErrNotBlocked) {
		t.Fatalf("second unblock error = %v, want ErrNotBlocked", err)
	}
	stats := l.Stats()
	if stats.Blocked != 2 || stats.Unblocked != 1 || stats.Purged != 1 {
		t.Fatalf("stats = %+v, want two blocks, one unblock and one purge", stats)
	}
}

func TestScoreRejectsIncompleteInput(t *testing.T) {
	l := impl.NewBotScoreLedger(testBotScoreConfig())
	inputs := []impl.ScoreInput{
		{Client: "", Signal: "bot-signal-1", Verdict: "allow", Score: 10, Note: "x"},
		{Client: "client-a", Signal: "", Verdict: "allow", Score: 10, Note: "x"},
		{Client: "client-a", Signal: "bot-signal-1", Verdict: "", Score: 10, Note: "x"},
		{Client: "client-a", Signal: "bot-signal-1", Verdict: "allow", Score: -1, Note: "x"},
		{Client: "client-a", Signal: "bot-signal-1", Verdict: "allow", Score: 101, Note: "x"},
	}
	for _, input := range inputs {
		if _, err := l.Score(input); !errors.Is(err, impl.ErrInvalidInput) {
			t.Fatalf("incomplete score %+v error = %v, want ErrInvalidInput", input, err)
		}
	}
	if ids := l.ClientIDs(); len(ids) != 0 {
		t.Fatalf("client ids = %v, want none after rejected scores", ids)
	}
	if stats := l.Stats(); stats.Events != 0 || stats.Clients != 0 || stats.Bytes != 0 {
		t.Fatalf("stats = %+v, want no activity after rejected scores", stats)
	}
}

func TestScoreRejectsOversizedNoteAndBatch(t *testing.T) {
	l := impl.NewBotScoreLedger(testBotScoreConfig())
	oversized := strings.Repeat("n", 65)
	if _, err := l.Score(impl.ScoreInput{
		Client: "client-a", Signal: "bot-signal-1", Verdict: "allow", Score: 10, Note: oversized,
	}); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized note error = %v, want ErrInvalidInput", err)
	}
	if bytes := l.Bytes(); bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0 after oversized note", bytes)
	}
	batch := make([]impl.ScoreInput, 9)
	for i := range batch {
		batch[i] = impl.ScoreInput{
			Client:  fmt.Sprintf("client-%02d", i),
			Signal:  "bot-signal-1",
			Verdict: "allow",
			Score:   10,
			Note:    "x",
		}
	}
	if _, err := l.ScoreBatch(batch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized batch error = %v, want ErrInvalidInput", err)
	}
	if stats := l.Stats(); stats.Batches != 0 || stats.Events != 0 {
		t.Fatalf("stats = %+v, want no batch activity after rejection", stats)
	}
	exact := strings.Repeat("n", 64)
	receipt := scoreWAFClient(t, l, "client-a", "bot-signal-1", "allow", 10, exact)
	if receipt.Bytes != 64 || l.Bytes() != 64 {
		t.Fatalf("receipt/bytes = %d/%d, want 64/64", receipt.Bytes, l.Bytes())
	}
}

func TestUnknownClientOperationsRejected(t *testing.T) {
	l := impl.NewBotScoreLedger(testBotScoreConfig())
	if _, ok := l.Client("ghost"); ok {
		t.Fatal("unknown client is retrievable")
	}
	if _, ok := l.Lookup("ghost", "ghost"); ok {
		t.Fatal("lookup of an unknown client succeeded")
	}
	if _, ok := l.SignalBucket("ghost"); ok {
		t.Fatal("unknown signal bucket is visible")
	}
	if _, err := l.Block("", "reason"); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty block error = %v, want ErrInvalidInput", err)
	}
	if _, err := l.Block("ghost", "reason"); !errors.Is(err, impl.ErrClientMissing) {
		t.Fatalf("missing block error = %v, want ErrClientMissing", err)
	}
	if _, err := l.Block("ghost", ""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty block reason error = %v, want ErrInvalidInput", err)
	}
	if _, err := l.Unblock("ghost"); !errors.Is(err, impl.ErrClientMissing) {
		t.Fatalf("missing unblock error = %v, want ErrClientMissing", err)
	}
	if _, err := l.DropSignal(""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty signal drop error = %v, want ErrInvalidInput", err)
	}
	if _, err := l.DropSignal("ghost"); !errors.Is(err, impl.ErrSignalMissing) {
		t.Fatalf("unknown signal drop error = %v, want ErrSignalMissing", err)
	}
	if _, err := l.PurgeBlocked(-1); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("negative purge error = %v, want ErrInvalidInput", err)
	}
	if count := l.ClientCount(); count != 0 {
		t.Fatalf("client count = %d, want 0 after rejected operations", count)
	}
}

func TestClientQuotaStopsExtraClients(t *testing.T) {
	cfg := testBotScoreConfig()
	cfg.MaxClients = 3
	l := impl.NewBotScoreLedger(cfg)
	for i := 0; i < 3; i++ {
		scoreWAFClient(t, l, fmt.Sprintf("client-%d", i), "waf-signal", "allow", 10, "aa")
	}
	if count := l.ClientCount(); count != 3 {
		t.Fatalf("client count = %d, want 3", count)
	}
	_, err := l.Score(impl.ScoreInput{
		Client: "client-9", Signal: "waf-signal", Verdict: "allow", Score: 10, Note: "aa",
	})
	if !errors.Is(err, impl.ErrClientQuota) {
		t.Fatalf("over-quota score error = %v, want ErrClientQuota", err)
	}
	if ids := l.ClientIDs(); len(ids) != 3 {
		t.Fatalf("client ids = %v, want three entries", ids)
	}
	stats := l.Stats()
	if stats.Clients != 3 || stats.Created != 3 || stats.Bytes != 6 {
		t.Fatalf("stats = %+v, want three clients with six bytes", stats)
	}
}

func TestByteBudgetStopsExtraNotes(t *testing.T) {
	cfg := testBotScoreConfig()
	cfg.ByteBudget = 100
	l := impl.NewBotScoreLedger(cfg)
	first := scoreWAFClient(t, l, "client-a", "bot-signal-1", "allow", 20, strings.Repeat("a", 40))
	if bytes := l.Bytes(); bytes != 40 {
		t.Fatalf("retained bytes = %d, want 40", bytes)
	}
	scoreWAFClient(t, l, "client-b", "bot-signal-2", "challenge", 55, strings.Repeat("b", 40))
	if bytes := l.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes = %d, want 80", bytes)
	}
	_, err := l.Score(impl.ScoreInput{
		Client: "client-c", Signal: "bot-signal-3", Verdict: "block", Score: 90, Note: strings.Repeat("c", 40),
	})
	if !errors.Is(err, impl.ErrByteBudget) {
		t.Fatalf("over-budget score error = %v, want ErrByteBudget", err)
	}
	if bytes := l.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after rejection = %d, want 80", bytes)
	}
	if count := l.ClientCount(); count != 2 {
		t.Fatalf("client count = %d, want 2", count)
	}
	repeat := scoreWAFClient(t, l, "client-a", "bot-signal-1", "allow", 20, strings.Repeat("z", 40))
	if !repeat.Duplicate || repeat.Hits != 2 || repeat.ScoreID != first.ScoreID {
		t.Fatalf("repeat receipt = %+v, want a duplicate of the first score", repeat)
	}
	if bytes := l.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after repeat = %d, want 80", bytes)
	}
	stats := l.Stats()
	if stats.Duplicates != 1 || stats.Clients != 2 || stats.Scores != 2 || stats.Bytes != 80 {
		t.Fatalf("stats = %+v, want two clients, one duplicate and eighty bytes", stats)
	}
}

func TestSnapshotRoundTripKeepsScores(t *testing.T) {
	l := impl.NewBotScoreLedger(testBotScoreConfig())
	a := scoreWAFClient(t, l, "client-a", "bot-signal-1", "block", 87, "aaaa")
	b := scoreWAFClient(t, l, "client-b", "bot-signal-2", "challenge", 40, "bb")
	if _, err := l.Block("client-b", "confirmed-bot"); err != nil {
		t.Fatalf("Block failed: %v", err)
	}
	if _, err := l.Checkpoint(); err != nil {
		t.Fatalf("Checkpoint failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	broken := impl.NewBotScoreLedger(testBotScoreConfig())
	if err := broken.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrCorruptSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrCorruptSnapshot", err)
	}
	if ids := broken.ClientIDs(); len(ids) != 0 {
		t.Fatalf("client ids after rejected snapshot = %v, want none", ids)
	}
	next := impl.NewBotScoreLedger(testBotScoreConfig())
	if err := next.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if generation := next.Generation(); generation != 2 {
		t.Fatalf("generation after restore = %d, want 2", generation)
	}
	if cfg := next.Config(); cfg.MaxClients != 16 || cfg.RetainBlocked != 4 {
		t.Fatalf("config after restore = %+v, want the snapshot bounds", cfg)
	}
	if count := next.ClientCount(); count != 2 {
		t.Fatalf("client count after restore = %d, want 2", count)
	}
	if count := next.ScoreCount(); count != 2 {
		t.Fatalf("score count after restore = %d, want 2", count)
	}
	if count := next.BlockedCount(); count != 1 {
		t.Fatalf("blocked count after restore = %d, want 1", count)
	}
	if bytes := next.Bytes(); bytes != 6 {
		t.Fatalf("retained bytes after restore = %d, want 6", bytes)
	}
	blocked, ok := next.Client("client-b")
	if !ok || blocked.Status != impl.StatusBlocked || blocked.Reason != "confirmed-bot" || blocked.Scores != 1 {
		t.Fatalf("restored blocked client = %+v/%v, want blocked with the reason", blocked, ok)
	}
	record, ok := next.Lookup("client-a", "bot-signal-1")
	if !ok || record.ID != a.ScoreID || record.Verdict != "block" || record.Score != 87 || record.Hits != 1 {
		t.Fatalf("restored score = %+v/%v, want the client-a block score", record, ok)
	}
	if _, err := next.Unblock("client-b"); err != nil {
		t.Fatalf("Unblock after restore failed: %v", err)
	}
	if count := next.BlockedCount(); count != 0 {
		t.Fatalf("blocked count after unblock = %d, want 0", count)
	}
	repeat := scoreWAFClient(t, next, "client-a", "bot-signal-1", "block", 87, "zz")
	if !repeat.Duplicate || repeat.ScoreID != a.ScoreID || repeat.Hits != 2 {
		t.Fatalf("repeat after restore = %+v, want the restored score with two hits", repeat)
	}
	if bytes := next.Bytes(); bytes != 6 {
		t.Fatalf("retained bytes after resume = %d, want 6", bytes)
	}
	if b.ScoreID == repeat.ScoreID {
		t.Fatalf("repeat reused %q, want the client-a identifier", b.ScoreID)
	}
}

func TestConcurrentScoreDistinctClients(t *testing.T) {
	l := impl.NewBotScoreLedger(testBotScoreConfig())
	const workers = 8
	receipts := make([]impl.ScoreReceipt, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			receipts[idx], errs[idx] = l.Score(impl.ScoreInput{
				Client:  fmt.Sprintf("client-%02d", idx),
				Signal:  "bot-signal-1",
				Verdict: "allow",
				Score:   30,
				Note:    "probe",
			})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent score on client %d failed: %v", i, err)
		}
	}
	seen := make(map[string]struct{}, workers)
	for i, receipt := range receipts {
		if receipt.Duplicate {
			t.Fatalf("receipt %d folded a distinct client: %+v", i, receipt)
		}
		if receipt.Hits != 1 || receipt.Score != 30 || receipt.Verdict != "allow" || receipt.Bytes != 5 {
			t.Fatalf("receipt %d = %+v, want a fresh five-byte allow score", i, receipt)
		}
		seen[receipt.ScoreID] = struct{}{}
	}
	if len(seen) != workers {
		t.Fatalf("distinct scores = %d, want %d", len(seen), workers)
	}
	if count := l.ClientCount(); count != workers {
		t.Fatalf("client count = %d, want %d", count, workers)
	}
	if count := l.ScoreCount(); count != workers {
		t.Fatalf("score count = %d, want %d", count, workers)
	}
	bucket, ok := l.SignalBucket("bot-signal-1")
	if !ok || bucket.Clients != workers || bucket.Scores != workers || bucket.Bytes != 5*workers {
		t.Fatalf("signal bucket = %+v/%v, want %d five-byte scores", bucket, ok, workers)
	}
	stats := l.Stats()
	if stats.Events != workers || stats.Created != workers || stats.Duplicates != 0 || stats.Clients != workers {
		t.Fatalf("stats = %+v, want %d independently created scores", stats, workers)
	}
}
