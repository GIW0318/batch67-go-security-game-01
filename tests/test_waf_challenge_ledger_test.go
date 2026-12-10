package task

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-waf-challenge-ledger"
)

func testWAFConfig() impl.Config {
	return impl.Config{
		MaxChallenges: 16,
		MaxClients:    8,
		MaxTokenBytes: 64,
		BatchLimit:    8,
		RetainFailed:  4,
		ByteBudget:    4096,
	}
}

func issueWAFChallenge(t *testing.T, l *impl.WAFChallengeLedger, clientID, nonce, token string) impl.IssueReceipt {
	t.Helper()
	receipt, err := l.Issue(impl.ChallengeInput{
		ClientID: clientID,
		Nonce:    nonce,
		Token:    []byte(token),
	})
	if err != nil {
		t.Fatalf("Issue(%s/%s) failed: %v", clientID, nonce, err)
	}
	return receipt
}

func TestNewWAFChallengeLedgerStartsEmptyAndPurgesNothing(t *testing.T) {
	l := impl.NewWAFChallengeLedger(testWAFConfig())
	cfg := l.Config()
	if cfg.MaxChallenges != 16 || cfg.MaxClients != 8 || cfg.BatchLimit != 8 || cfg.RetainFailed != 4 {
		t.Fatalf("config = %+v, want the configured bounds", cfg)
	}
	if budget := l.Budget(); budget != 4096 {
		t.Fatalf("budget = %d, want 4096", budget)
	}
	if generation := l.Generation(); generation != 1 {
		t.Fatalf("generation = %d, want 1", generation)
	}
	if ids := l.ChallengeIDs(); len(ids) != 0 {
		t.Fatalf("challenges = %v, want none", ids)
	}
	if clients := l.Clients(); len(clients) != 0 {
		t.Fatalf("clients = %v, want none", clients)
	}
	if pending, passed, failed := l.PendingCount(), l.PassedCount(), l.FailedCount(); pending != 0 || passed != 0 || failed != 0 {
		t.Fatalf("pending/passed/failed = %d/%d/%d, want 0/0/0", pending, passed, failed)
	}
	if stats := l.Stats(); stats.Challenges != 0 || stats.Bytes != 0 || stats.Issued != 0 {
		t.Fatalf("stats = %+v, want zero activity", stats)
	}
	result, err := l.PurgeFailed(0)
	if err != nil {
		t.Fatalf("PurgeFailed(0) on an empty ledger failed: %v", err)
	}
	if result.Dropped != 0 || result.Bytes != 0 {
		t.Fatalf("empty purge result = %+v, want nothing dropped", result)
	}
}

func TestConfigureRejectsNonPositiveBounds(t *testing.T) {
	l := impl.NewWAFChallengeLedger(testWAFConfig())
	noChallenges := testWAFConfig()
	noChallenges.MaxChallenges = 0
	if err := l.Configure(noChallenges); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero challenges error = %v, want ErrInvalidInput", err)
	}
	noClients := testWAFConfig()
	noClients.MaxClients = 0
	if err := l.Configure(noClients); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero clients error = %v, want ErrInvalidInput", err)
	}
	noToken := testWAFConfig()
	noToken.MaxTokenBytes = 0
	if err := l.Configure(noToken); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero token limit error = %v, want ErrInvalidInput", err)
	}
	noBatch := testWAFConfig()
	noBatch.BatchLimit = 0
	if err := l.Configure(noBatch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero batch limit error = %v, want ErrInvalidInput", err)
	}
	noBudget := testWAFConfig()
	noBudget.ByteBudget = 0
	if err := l.Configure(noBudget); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if cfg := l.Config(); cfg.MaxChallenges != 16 || cfg.MaxClients != 8 {
		t.Fatalf("config after rejected updates = %+v, want the original bounds", cfg)
	}
	good := testWAFConfig()
	good.MaxChallenges = 32
	good.MaxClients = 16
	good.ByteBudget = 8192
	if err := l.Configure(good); err != nil {
		t.Fatalf("Configure(good) failed: %v", err)
	}
	if cfg := l.Config(); cfg.MaxChallenges != 32 || cfg.MaxClients != 16 {
		t.Fatalf("config after accepted update = %+v, want 32 challenges and 16 clients", cfg)
	}
	if budget := l.Budget(); budget != 8192 {
		t.Fatalf("budget after accepted update = %d, want 8192", budget)
	}
}

func TestSetBudgetAndRetentionValidateBounds(t *testing.T) {
	l := impl.NewWAFChallengeLedger(testWAFConfig())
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
	if cfg := l.Config(); cfg.RetainFailed != 6 {
		t.Fatalf("retention = %d, want 6", cfg.RetainFailed)
	}
	if stats := l.Stats(); stats.Bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0", stats.Bytes)
	}
}

func TestIssueCreatesPendingChallenge(t *testing.T) {
	l := impl.NewWAFChallengeLedger(testWAFConfig())
	receipt := issueWAFChallenge(t, l, "client-1", "nonce-1", "token-aa")
	if receipt.ChallengeID == "" {
		t.Fatal("receipt carried no challenge identifier")
	}
	if receipt.Nonce != "nonce-1" || receipt.Status != impl.StatusPending || receipt.Challenges != 1 || receipt.Clients != 1 || receipt.Bytes != 8 {
		t.Fatalf("receipt = %+v, want one pending eight-byte challenge", receipt)
	}
	challenge, ok := l.Challenge(receipt.ChallengeID)
	if !ok {
		t.Fatal("issued challenge is not retrievable")
	}
	if challenge.ClientID != "client-1" || challenge.Nonce != "nonce-1" || challenge.Status != impl.StatusPending || challenge.Bytes != 8 {
		t.Fatalf("challenge = %+v, want client-1/nonce-1/pending/eight bytes", challenge)
	}
	if found, ok := l.LookupNonce("nonce-1"); !ok || found.ID != receipt.ChallengeID {
		t.Fatalf("nonce lookup = %+v/%v, want %q", found, ok, receipt.ChallengeID)
	}
	if ids := l.ChallengeIDs(); len(ids) != 1 || ids[0] != receipt.ChallengeID {
		t.Fatalf("challenge ids = %v, want exactly %q", ids, receipt.ChallengeID)
	}
	if clients := l.Clients(); len(clients) != 1 || clients[0] != "client-1" {
		t.Fatalf("clients = %v, want [client-1]", clients)
	}
	bucket, ok := l.ClientBucket("client-1")
	if !ok || bucket.Challenges != 1 || bucket.Pending != 1 || bucket.Passed != 0 || bucket.Failed != 0 || bucket.Bytes != 8 {
		t.Fatalf("client bucket = %+v/%v, want one pending eight-byte challenge", bucket, ok)
	}
	if pending, passed, failed := l.PendingCount(), l.PassedCount(), l.FailedCount(); pending != 1 || passed != 0 || failed != 0 {
		t.Fatalf("pending/passed/failed = %d/%d/%d, want 1/0/0", pending, passed, failed)
	}
	if bytes := l.Bytes(); bytes != 8 {
		t.Fatalf("retained bytes = %d, want 8", bytes)
	}
	stats := l.Stats()
	if stats.Challenges != 1 || stats.Issued != 1 || stats.Clients != 1 || stats.Bytes != 8 {
		t.Fatalf("stats = %+v, want one issued eight-byte challenge", stats)
	}
}

func TestIssueBatchCreatesDistinctChallenges(t *testing.T) {
	l := impl.NewWAFChallengeLedger(testWAFConfig())
	result, err := l.IssueBatch([]impl.ChallengeInput{
		{ClientID: "client-1", Nonce: "nonce-1", Token: []byte("token-a")},
		{ClientID: "client-2", Nonce: "nonce-2", Token: []byte("bb")},
		{ClientID: "client-1", Nonce: "nonce-3", Token: []byte("c")},
	})
	if err != nil {
		t.Fatalf("IssueBatch failed: %v", err)
	}
	if result.Submitted != 3 || result.Created != 3 || result.Rejected != 0 {
		t.Fatalf("batch result = %+v, want three created challenges", result)
	}
	if result.Challenges != 3 || len(result.Receipts) != 3 {
		t.Fatalf("batch result = %+v, want three receipts for three challenges", result)
	}
	if ids := l.ChallengeIDs(); len(ids) != 3 {
		t.Fatalf("challenge ids = %v, want three entries", ids)
	}
	if clients := l.Clients(); len(clients) != 2 || clients[0] != "client-1" || clients[1] != "client-2" {
		t.Fatalf("clients = %v, want [client-1 client-2]", clients)
	}
	bucket, ok := l.ClientBucket("client-1")
	if !ok || bucket.Challenges != 2 || bucket.Pending != 2 || bucket.Passed != 0 || bucket.Failed != 0 || bucket.Bytes != 8 {
		t.Fatalf("client bucket = %+v/%v, want two pending challenges with eight bytes", bucket, ok)
	}
	if pending := l.PendingCount(); pending != 3 {
		t.Fatalf("pending count = %d, want 3", pending)
	}
	if bytes := l.Bytes(); bytes != 10 {
		t.Fatalf("retained bytes = %d, want 10", bytes)
	}
	stats := l.Stats()
	if stats.Batches != 1 || stats.Challenges != 3 || stats.Issued != 3 {
		t.Fatalf("stats = %+v, want one batch with three issued challenges", stats)
	}
}

func TestLookupNonceFindsSingleChallenge(t *testing.T) {
	l := impl.NewWAFChallengeLedger(testWAFConfig())
	first := issueWAFChallenge(t, l, "client-1", "nonce-1", "abcde")
	if found, ok := l.LookupNonce("nonce-1"); !ok || found.ID != first.ChallengeID {
		t.Fatalf("nonce lookup = %+v/%v, want %q", found, ok, first.ChallengeID)
	}
	if _, err := l.Issue(impl.ChallengeInput{
		ClientID: "client-2", Nonce: "nonce-1", Token: []byte("x"),
	}); !errors.Is(err, impl.ErrNonceExists) {
		t.Fatalf("duplicate nonce error = %v, want ErrNonceExists", err)
	}
	if _, ok := l.Challenge(first.ChallengeID); !ok {
		t.Fatal("the original challenge disappeared after a rejected duplicate nonce")
	}
	if found, ok := l.LookupNonce("nonce-1"); !ok || found.ClientID != "client-1" {
		t.Fatalf("nonce lookup after rejected duplicate = %+v/%v, want the original client", found, ok)
	}
	if ids := l.ChallengeIDs(); len(ids) != 1 {
		t.Fatalf("challenge ids = %v, want one entry", ids)
	}
	if bytes := l.Bytes(); bytes != 5 {
		t.Fatalf("retained bytes = %d, want 5", bytes)
	}
	stats := l.Stats()
	if stats.Issued != 1 || stats.Challenges != 1 {
		t.Fatalf("stats = %+v, want one issued challenge after a rejected nonce", stats)
	}
}

func TestPassChallengeSucceedsOnceThenRejects(t *testing.T) {
	l := impl.NewWAFChallengeLedger(testWAFConfig())
	receipt := issueWAFChallenge(t, l, "client-1", "nonce-1", "abcde")
	verdict, err := l.Pass(receipt.ChallengeID)
	if err != nil {
		t.Fatalf("Pass failed: %v", err)
	}
	if !verdict.Passed || verdict.Status != impl.StatusPassed || verdict.ClientID != "client-1" || verdict.Bytes != 5 {
		t.Fatalf("verdict = %+v, want a passed five-byte challenge", verdict)
	}
	if pending, passed := l.PendingCount(), l.PassedCount(); pending != 0 || passed != 1 {
		t.Fatalf("pending/passed = %d/%d, want 0/1", pending, passed)
	}
	bucket, ok := l.ClientBucket("client-1")
	if !ok || bucket.Pending != 0 || bucket.Passed != 1 || bucket.Bytes != 5 {
		t.Fatalf("client bucket = %+v/%v, want one passed challenge", bucket, ok)
	}
	if stats := l.Stats(); stats.Passed != 1 {
		t.Fatalf("passed count = %d, want 1", stats.Passed)
	}
	if _, err := l.Pass(receipt.ChallengeID); !errors.Is(err, impl.ErrAlreadyPassed) {
		t.Fatalf("second pass error = %v, want ErrAlreadyPassed", err)
	}
	if _, err := l.Fail(receipt.ChallengeID, "late"); !errors.Is(err, impl.ErrNotPending) {
		t.Fatalf("fail after pass error = %v, want ErrNotPending", err)
	}
	challenge, ok := l.Challenge(receipt.ChallengeID)
	if !ok || challenge.Status != impl.StatusPassed {
		t.Fatalf("challenge after rejected transitions = %+v/%v, want still passed", challenge, ok)
	}
	if stats := l.Stats(); stats.Passed != 1 || stats.Failed != 0 {
		t.Fatalf("stats after rejected transitions = %+v, want one pass", stats)
	}
}

func TestFailChallengeRecordsReasonAndBlocksPass(t *testing.T) {
	l := impl.NewWAFChallengeLedger(testWAFConfig())
	receipt := issueWAFChallenge(t, l, "client-1", "nonce-1", "abcde")
	if _, err := l.Fail(receipt.ChallengeID, ""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty reason error = %v, want ErrInvalidInput", err)
	}
	verdict, err := l.Fail(receipt.ChallengeID, "timeout")
	if err != nil {
		t.Fatalf("Fail failed: %v", err)
	}
	if !verdict.Failed || verdict.Status != impl.StatusFailed || verdict.Reason != "timeout" || verdict.Bytes != 5 {
		t.Fatalf("verdict = %+v, want a failed five-byte challenge with the reason", verdict)
	}
	if _, err := l.Pass(receipt.ChallengeID); !errors.Is(err, impl.ErrNotPending) {
		t.Fatalf("pass after fail error = %v, want ErrNotPending", err)
	}
	if _, err := l.Fail(receipt.ChallengeID, "second"); !errors.Is(err, impl.ErrNotPending) {
		t.Fatalf("second fail error = %v, want ErrNotPending", err)
	}
	if pending, failed := l.PendingCount(), l.FailedCount(); pending != 0 || failed != 1 {
		t.Fatalf("pending/failed = %d/%d, want 0/1", pending, failed)
	}
	bucket, ok := l.ClientBucket("client-1")
	if !ok || bucket.Pending != 0 || bucket.Passed != 0 || bucket.Failed != 1 || bucket.Bytes != 5 {
		t.Fatalf("client bucket = %+v/%v, want one failed challenge", bucket, ok)
	}
	if stats := l.Stats(); stats.Failed != 1 || stats.Passed != 0 {
		t.Fatalf("stats = %+v, want one failed challenge", stats)
	}
}

func TestIssueRejectsIncompleteChallenge(t *testing.T) {
	l := impl.NewWAFChallengeLedger(testWAFConfig())
	inputs := []impl.ChallengeInput{
		{ClientID: "", Nonce: "nonce-1", Token: []byte("x")},
		{ClientID: "client-1", Nonce: "", Token: []byte("x")},
		{ClientID: "client-1", Nonce: "nonce-1", Token: nil},
		{ClientID: "client-1", Nonce: "nonce-1", Token: []byte{}},
	}
	for _, input := range inputs {
		if _, err := l.Issue(input); !errors.Is(err, impl.ErrInvalidInput) {
			t.Fatalf("incomplete challenge %+v error = %v, want ErrInvalidInput", input, err)
		}
	}
	if ids := l.ChallengeIDs(); len(ids) != 0 {
		t.Fatalf("challenge ids = %v, want none after rejected challenges", ids)
	}
	if stats := l.Stats(); stats.Issued != 0 || stats.Challenges != 0 || stats.Bytes != 0 {
		t.Fatalf("stats = %+v, want no activity after rejected challenges", stats)
	}
}

func TestIssueRejectsOversizedTokenAndBatch(t *testing.T) {
	l := impl.NewWAFChallengeLedger(testWAFConfig())
	oversized := make([]byte, 65)
	if _, err := l.Issue(impl.ChallengeInput{
		ClientID: "client-1", Nonce: "nonce-1", Token: oversized,
	}); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized token error = %v, want ErrInvalidInput", err)
	}
	if bytes := l.Bytes(); bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0 after oversized token", bytes)
	}
	batch := make([]impl.ChallengeInput, 9)
	for i := range batch {
		batch[i] = impl.ChallengeInput{
			ClientID: fmt.Sprintf("client-%02d", i),
			Nonce:    fmt.Sprintf("nonce-%02d", i),
			Token:    []byte("x"),
		}
	}
	if _, err := l.IssueBatch(batch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized batch error = %v, want ErrInvalidInput", err)
	}
	if stats := l.Stats(); stats.Batches != 0 || stats.Issued != 0 {
		t.Fatalf("stats = %+v, want no batch activity after rejection", stats)
	}
	exact := make([]byte, 64)
	receipt, err := l.Issue(impl.ChallengeInput{
		ClientID: "client-1", Nonce: "nonce-1", Token: exact,
	})
	if err != nil {
		t.Fatalf("Issue with exactly the token limit failed: %v", err)
	}
	if receipt.Bytes != 64 || l.Bytes() != 64 {
		t.Fatalf("receipt/bytes = %d/%d, want 64/64", receipt.Bytes, l.Bytes())
	}
}

func TestUnknownChallengeOperationsRejected(t *testing.T) {
	l := impl.NewWAFChallengeLedger(testWAFConfig())
	if _, ok := l.Challenge("W-missing"); ok {
		t.Fatal("missing challenge is retrievable")
	}
	if _, ok := l.LookupNonce("nonce-ghost"); ok {
		t.Fatal("lookup of an unknown nonce succeeded")
	}
	if _, ok := l.ClientBucket("client-ghost"); ok {
		t.Fatal("unknown client bucket is visible")
	}
	if _, err := l.Pass(""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty pass error = %v, want ErrInvalidInput", err)
	}
	if _, err := l.Pass("W-missing"); !errors.Is(err, impl.ErrChallengeMissing) {
		t.Fatalf("missing pass error = %v, want ErrChallengeMissing", err)
	}
	if _, err := l.Fail("W-missing", "timeout"); !errors.Is(err, impl.ErrChallengeMissing) {
		t.Fatalf("missing fail error = %v, want ErrChallengeMissing", err)
	}
	if _, err := l.Expire("W-missing"); !errors.Is(err, impl.ErrChallengeMissing) {
		t.Fatalf("missing expire error = %v, want ErrChallengeMissing", err)
	}
	if _, err := l.DropClient(""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty client drop error = %v, want ErrInvalidInput", err)
	}
	if _, err := l.DropClient("client-ghost"); !errors.Is(err, impl.ErrClientMissing) {
		t.Fatalf("unknown client drop error = %v, want ErrClientMissing", err)
	}
	if pending, passed, failed := l.PendingCount(), l.PassedCount(), l.FailedCount(); pending != 0 || passed != 0 || failed != 0 {
		t.Fatalf("pending/passed/failed = %d/%d/%d, want 0/0/0 after rejected operations", pending, passed, failed)
	}
}

func TestChallengeQuotaStopsExtraChallenges(t *testing.T) {
	cfg := testWAFConfig()
	cfg.MaxChallenges = 3
	l := impl.NewWAFChallengeLedger(cfg)
	for i := 0; i < 3; i++ {
		issueWAFChallenge(t, l, "client-1", fmt.Sprintf("nonce-%d", i), "aa")
	}
	if pending := l.PendingCount(); pending != 3 {
		t.Fatalf("pending count = %d, want 3", pending)
	}
	_, err := l.Issue(impl.ChallengeInput{
		ClientID: "client-1", Nonce: "nonce-9", Token: []byte("aa"),
	})
	if !errors.Is(err, impl.ErrChallengeQuota) {
		t.Fatalf("over-quota issue error = %v, want ErrChallengeQuota", err)
	}
	if ids := l.ChallengeIDs(); len(ids) != 3 {
		t.Fatalf("challenge ids = %v, want three entries", ids)
	}
	stats := l.Stats()
	if stats.Challenges != 3 || stats.Issued != 3 || stats.Bytes != 6 {
		t.Fatalf("stats = %+v, want three challenges with six bytes", stats)
	}
}

func TestTokenBudgetStopsExtraTokens(t *testing.T) {
	cfg := testWAFConfig()
	cfg.ByteBudget = 100
	l := impl.NewWAFChallengeLedger(cfg)
	first := issueWAFChallenge(t, l, "client-1", "nonce-1", strings.Repeat("a", 40))
	if bytes := l.Bytes(); bytes != 40 {
		t.Fatalf("retained bytes = %d, want 40", bytes)
	}
	issueWAFChallenge(t, l, "client-2", "nonce-2", strings.Repeat("b", 40))
	if bytes := l.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes = %d, want 80", bytes)
	}
	_, err := l.Issue(impl.ChallengeInput{
		ClientID: "client-3", Nonce: "nonce-3", Token: []byte(strings.Repeat("c", 40)),
	})
	if !errors.Is(err, impl.ErrTokenBudget) {
		t.Fatalf("over-budget issue error = %v, want ErrTokenBudget", err)
	}
	if bytes := l.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after rejection = %d, want 80", bytes)
	}
	if pending := l.PendingCount(); pending != 2 {
		t.Fatalf("pending count = %d, want 2", pending)
	}
	if _, err := l.Issue(impl.ChallengeInput{
		ClientID: "client-1", Nonce: "nonce-1", Token: []byte("z"),
	}); !errors.Is(err, impl.ErrNonceExists) {
		t.Fatalf("reissued nonce error = %v, want ErrNonceExists", err)
	}
	if bytes := l.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after reissued nonce = %d, want 80", bytes)
	}
	stats := l.Stats()
	if stats.Challenges != 2 || stats.Bytes != 80 {
		t.Fatalf("stats = %+v, want two challenges and eighty bytes", stats)
	}
	if _, ok := l.Challenge(first.ChallengeID); !ok {
		t.Fatal("the first challenge disappeared after a rejected issue")
	}
}

func TestSnapshotRoundTripKeepsChallenges(t *testing.T) {
	l := impl.NewWAFChallengeLedger(testWAFConfig())
	a := issueWAFChallenge(t, l, "client-1", "nonce-1", "aaaa")
	b := issueWAFChallenge(t, l, "client-2", "nonce-2", "bb")
	if _, err := l.Pass(b.ChallengeID); err != nil {
		t.Fatalf("Pass failed: %v", err)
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
	broken := impl.NewWAFChallengeLedger(testWAFConfig())
	if err := broken.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrCorruptSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrCorruptSnapshot", err)
	}
	if ids := broken.ChallengeIDs(); len(ids) != 0 {
		t.Fatalf("challenge ids after rejected snapshot = %v, want none", ids)
	}
	next := impl.NewWAFChallengeLedger(testWAFConfig())
	if err := next.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if generation := next.Generation(); generation != 2 {
		t.Fatalf("generation after restore = %d, want 2", generation)
	}
	if cfg := next.Config(); cfg.MaxChallenges != 16 || cfg.RetainFailed != 4 {
		t.Fatalf("config after restore = %+v, want the snapshot bounds", cfg)
	}
	if ids, clients := len(next.ChallengeIDs()), len(next.Clients()); ids != 2 || clients != 2 {
		t.Fatalf("challenge/client counts after restore = %d/%d, want 2/2", ids, clients)
	}
	if pending, passed := next.PendingCount(), next.PassedCount(); pending != 1 || passed != 1 {
		t.Fatalf("pending/passed after restore = %d/%d, want 1/1", pending, passed)
	}
	if bytes := next.Bytes(); bytes != 6 {
		t.Fatalf("retained bytes after restore = %d, want 6", bytes)
	}
	restored, ok := next.LookupNonce("nonce-1")
	if !ok || restored.ID != a.ChallengeID || restored.ClientID != "client-1" || restored.Status != impl.StatusPending {
		t.Fatalf("restored challenge = %+v/%v, want client-1 pending", restored, ok)
	}
	if _, err := next.Pass(a.ChallengeID); err != nil {
		t.Fatalf("Pass after restore failed: %v", err)
	}
	if _, err := next.Issue(impl.ChallengeInput{
		ClientID: "client-1", Nonce: "nonce-1", Token: []byte("zz"),
	}); !errors.Is(err, impl.ErrNonceExists) {
		t.Fatalf("reissued restored nonce error = %v, want ErrNonceExists", err)
	}
	if bytes := next.Bytes(); bytes != 6 {
		t.Fatalf("retained bytes after resume = %d, want 6", bytes)
	}
}

func TestConcurrentIssueDistinctChallenges(t *testing.T) {
	l := impl.NewWAFChallengeLedger(testWAFConfig())
	const workers = 8
	receipts := make([]impl.IssueReceipt, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			receipts[idx], errs[idx] = l.Issue(impl.ChallengeInput{
				ClientID: fmt.Sprintf("client-%02d", idx),
				Nonce:    fmt.Sprintf("nonce-%02d", idx),
				Token:    []byte("probe"),
			})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent issue on challenge %d failed: %v", i, err)
		}
	}
	seen := make(map[string]struct{}, workers)
	for i, receipt := range receipts {
		if receipt.Status != impl.StatusPending || receipt.Bytes != 5 {
			t.Fatalf("receipt %d = %+v, want a pending five-byte challenge", i, receipt)
		}
		seen[receipt.ChallengeID] = struct{}{}
	}
	if len(seen) != workers {
		t.Fatalf("distinct challenges = %d, want %d", len(seen), workers)
	}
	if pending := l.PendingCount(); pending != workers {
		t.Fatalf("pending count = %d, want %d", pending, workers)
	}
	if clients := l.Clients(); len(clients) != workers {
		t.Fatalf("client count = %d, want %d", len(clients), workers)
	}
	stats := l.Stats()
	if stats.Issued != workers || stats.Challenges != workers || stats.Bytes != 5*workers {
		t.Fatalf("stats = %+v, want %d independently issued challenges", stats, workers)
	}
}
