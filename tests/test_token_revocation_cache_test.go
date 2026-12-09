package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-token-revocation-cache"
)

func testRevocationConfig() impl.RevocationConfig {
	return impl.RevocationConfig{
		MaxTokens:      8,
		MaxRevocations: 8,
		OverlapEpochs:  1,
		LifetimeEpochs: 4,
	}
}

func mintTestToken(t *testing.T, c *impl.RevocationCache, subject string) impl.Token {
	t.Helper()
	token, err := c.Mint(subject)
	if err != nil {
		t.Fatalf("Mint(%q) failed: %v", subject, err)
	}
	return token
}

func TestMintRecordsTokenUnderCurrentEpoch(t *testing.T) {
	c := impl.NewRevocationCache(testRevocationConfig())
	token := mintTestToken(t, c, "alice")
	if token.ID == "" || token.Subject != "alice" || token.Epoch != 1 {
		t.Fatalf("token = %+v, want a fresh token for alice at epoch 1", token)
	}
	stored, ok := c.Token(token.ID)
	if !ok || stored != token {
		t.Fatalf("stored token = %+v/%v, want the minted token", stored, ok)
	}
	stats := c.Stats()
	if stats.Tokens != 1 || stats.Epoch != 1 || stats.Revoked != 0 {
		t.Fatalf("stats = %+v, want one token at epoch 1 with no recalls", stats)
	}
}

func TestConfigureReplacesRecallBudget(t *testing.T) {
	c := impl.NewRevocationCache(testRevocationConfig())
	cfg := impl.RevocationConfig{
		MaxTokens:      4,
		MaxRevocations: 2,
		OverlapEpochs:  0,
		LifetimeEpochs: 2,
	}
	if err := c.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := c.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	first := mintTestToken(t, c, "alice")
	second := mintTestToken(t, c, "bob")
	third := mintTestToken(t, c, "carol")
	if err := c.Recall(first.ID, "logout"); err != nil {
		t.Fatalf("Recall(first) failed: %v", err)
	}
	if err := c.Recall(second.ID, "logout"); err != nil {
		t.Fatalf("Recall(second) failed: %v", err)
	}
	if err := c.Recall(third.ID, "logout"); !errors.Is(err, impl.ErrRecallCap) {
		t.Fatalf("recall over budget error = %v, want ErrRecallCap", err)
	}
	if got := c.RevokedCount(); got != 2 {
		t.Fatalf("revoked count = %d, want 2", got)
	}
}

func TestMintRejectsEmptySubject(t *testing.T) {
	c := impl.NewRevocationCache(testRevocationConfig())
	if _, err := c.Mint(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty subject error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.Mint("   "); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("blank subject error = %v, want ErrInvalidArgument", err)
	}
	if stats := c.Stats(); stats.Tokens != 0 {
		t.Fatalf("stats = %+v, want no tokens after rejected mints", stats)
	}
}

func TestAdmitAcceptsFreshToken(t *testing.T) {
	c := impl.NewRevocationCache(testRevocationConfig())
	token := mintTestToken(t, c, "alice")
	verdict, err := c.Admit(token.ID)
	if err != nil {
		t.Fatalf("Admit failed: %v", err)
	}
	if !verdict.Valid || verdict.Reason != impl.ReasonValid || verdict.CurrentEpoch != 1 || verdict.TokenEpoch != 1 {
		t.Fatalf("verdict = %+v, want a valid token at epoch 1", verdict)
	}
	stats := c.Stats()
	if stats.Accepted != 1 || stats.Rejected != 0 {
		t.Fatalf("stats = %+v, want one accepted verification", stats)
	}
}

func TestRecallBlocksLaterAdmission(t *testing.T) {
	c := impl.NewRevocationCache(testRevocationConfig())
	token := mintTestToken(t, c, "alice")
	if err := c.Recall(token.ID, "logout"); err != nil {
		t.Fatalf("Recall failed: %v", err)
	}
	record, ok := c.RecallRecord(token.ID)
	if !ok || record.Reason != "logout" || record.Epoch != 1 {
		t.Fatalf("recall record = %+v/%v, want a logout record at epoch 1", record, ok)
	}
	verdict, err := c.Admit(token.ID)
	if err != nil {
		t.Fatalf("Admit failed: %v", err)
	}
	if verdict.Valid || verdict.Reason != impl.ReasonRecalled {
		t.Fatalf("verdict = %+v, want a recalled rejection", verdict)
	}
	stats := c.Stats()
	if stats.Revoked != 1 || stats.Recalls != 1 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want one recall and one rejection", stats)
	}
}

func TestAdvanceEpochKeepsPreviousEpochAdmissible(t *testing.T) {
	c := impl.NewRevocationCache(testRevocationConfig())
	old := mintTestToken(t, c, "alice")
	next, err := c.AdvanceEpoch()
	if err != nil {
		t.Fatalf("AdvanceEpoch failed: %v", err)
	}
	if next != 2 {
		t.Fatalf("epoch after advance = %d, want 2", next)
	}
	fresh := mintTestToken(t, c, "bob")
	if fresh.Epoch != 2 {
		t.Fatalf("token epoch after advance = %d, want 2", fresh.Epoch)
	}
	verdict, err := c.Admit(old.ID)
	if err != nil {
		t.Fatalf("Admit of the previous epoch token failed: %v", err)
	}
	if !verdict.Valid || verdict.CurrentEpoch != 2 || verdict.TokenEpoch != 1 {
		t.Fatalf("verdict = %+v, want the previous epoch still admissible at epoch 2", verdict)
	}
	if stats := c.Stats(); stats.Epoch != 2 {
		t.Fatalf("stats = %+v, want the current epoch to be 2", stats)
	}
}

func TestDuplicateRecallKeepsSingleRecord(t *testing.T) {
	c := impl.NewRevocationCache(testRevocationConfig())
	token := mintTestToken(t, c, "alice")
	if err := c.Recall(token.ID, "logout"); err != nil {
		t.Fatalf("Recall failed: %v", err)
	}
	if err := c.Recall(token.ID, "fraud"); err != nil {
		t.Fatalf("duplicate Recall failed: %v", err)
	}
	if got := c.RevokedCount(); got != 1 {
		t.Fatalf("revoked count = %d, want 1 after a duplicate recall", got)
	}
	record, ok := c.RecallRecord(token.ID)
	if !ok || record.Reason != "logout" {
		t.Fatalf("recall record = %+v/%v, want the first reason kept", record, ok)
	}
	if stats := c.Stats(); stats.Revoked != 1 || stats.Recalls != 1 {
		t.Fatalf("stats = %+v, want a single recall counted once", stats)
	}
}

func TestAdmitRejectsUnknownToken(t *testing.T) {
	c := impl.NewRevocationCache(testRevocationConfig())
	if _, err := c.Admit("tok-missing"); !errors.Is(err, impl.ErrTokenNotFound) {
		t.Fatalf("unknown token error = %v, want ErrTokenNotFound", err)
	}
	if got := c.RevokedCount(); got != 0 {
		t.Fatalf("revoked count = %d, want 0", got)
	}
	if stats := c.Stats(); stats.Accepted != 0 || stats.Rejected != 0 {
		t.Fatalf("stats = %+v, want no verification counted", stats)
	}
}

func TestAdmitRejectsTokenOutsideOverlap(t *testing.T) {
	c := impl.NewRevocationCache(testRevocationConfig())
	token := mintTestToken(t, c, "alice")
	if _, err := c.AdvanceEpoch(); err != nil {
		t.Fatalf("first AdvanceEpoch failed: %v", err)
	}
	if _, err := c.AdvanceEpoch(); err != nil {
		t.Fatalf("second AdvanceEpoch failed: %v", err)
	}
	verdict, err := c.Admit(token.ID)
	if err != nil {
		t.Fatalf("Admit failed: %v", err)
	}
	if verdict.Valid || verdict.Reason != impl.ReasonEpochClosed {
		t.Fatalf("verdict = %+v, want an epoch-closed rejection", verdict)
	}
	if stats := c.Stats(); stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want one rejection", stats)
	}
}

func TestRecallRejectsUnknownToken(t *testing.T) {
	c := impl.NewRevocationCache(testRevocationConfig())
	if err := c.Recall("tok-missing", "logout"); !errors.Is(err, impl.ErrTokenNotFound) {
		t.Fatalf("unknown recall error = %v, want ErrTokenNotFound", err)
	}
	if got := c.RevokedCount(); got != 0 {
		t.Fatalf("revoked count = %d, want 0", got)
	}
}

func TestRecallEnforcesRevocationCapacity(t *testing.T) {
	cfg := testRevocationConfig()
	cfg.MaxRevocations = 2
	c := impl.NewRevocationCache(cfg)
	first := mintTestToken(t, c, "alice")
	second := mintTestToken(t, c, "bob")
	third := mintTestToken(t, c, "carol")
	if err := c.Recall(first.ID, "logout"); err != nil {
		t.Fatalf("Recall(first) failed: %v", err)
	}
	if err := c.Recall(second.ID, "logout"); err != nil {
		t.Fatalf("Recall(second) failed: %v", err)
	}
	if err := c.Recall(third.ID, "logout"); !errors.Is(err, impl.ErrRecallCap) {
		t.Fatalf("recall over capacity error = %v, want ErrRecallCap", err)
	}
	if got := c.RevokedCount(); got != 2 {
		t.Fatalf("revoked count = %d, want 2", got)
	}
	if stats := c.Stats(); stats.Revoked != 2 || stats.Recalls != 2 {
		t.Fatalf("stats = %+v, want two recalls recorded", stats)
	}
	verdict, err := c.Admit(third.ID)
	if err != nil {
		t.Fatalf("Admit of the over-budget token failed: %v", err)
	}
	if !verdict.Valid {
		t.Fatalf("verdict = %+v, want the over-budget token to remain usable", verdict)
	}
}

func TestMintEnforcesTokenCapacity(t *testing.T) {
	cfg := testRevocationConfig()
	cfg.MaxTokens = 2
	c := impl.NewRevocationCache(cfg)
	mintTestToken(t, c, "alice")
	mintTestToken(t, c, "bob")
	if _, err := c.Mint("carol"); !errors.Is(err, impl.ErrTokenCap) {
		t.Fatalf("mint over capacity error = %v, want ErrTokenCap", err)
	}
	if stats := c.Stats(); stats.Tokens != 2 || stats.Epoch != 1 {
		t.Fatalf("stats = %+v, want two tokens at epoch 1", stats)
	}
}

func TestSnapshotCarriesRecalledAndLiveTokens(t *testing.T) {
	c := impl.NewRevocationCache(testRevocationConfig())
	recalled := mintTestToken(t, c, "alice")
	live := mintTestToken(t, c, "bob")
	if err := c.Recall(recalled.ID, "logout"); err != nil {
		t.Fatalf("Recall failed: %v", err)
	}
	if _, err := c.AdvanceEpoch(); err != nil {
		t.Fatalf("AdvanceEpoch failed: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewRevocationCache(testRevocationConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if stats := restored.Stats(); stats.Epoch != 2 || stats.Revoked != 1 {
		t.Fatalf("stats = %+v, want epoch 2 with one revoked token", stats)
	}
	if got := restored.RevokedCount(); got != 1 {
		t.Fatalf("revoked count = %d, want 1", got)
	}
	record, ok := restored.RecallRecord(recalled.ID)
	if !ok || record.Reason != "logout" || record.Epoch != 1 {
		t.Fatalf("restored recall record = %+v/%v, want the original logout record", record, ok)
	}
	stored, ok := restored.Token(live.ID)
	if !ok || stored.Subject != "bob" || stored.Epoch != 1 {
		t.Fatalf("restored token = %+v/%v, want the original bob token", stored, ok)
	}
	verdict, err := restored.Admit(live.ID)
	if err != nil {
		t.Fatalf("Admit after restore failed: %v", err)
	}
	if !verdict.Valid || verdict.CurrentEpoch != 2 || verdict.TokenEpoch != 1 {
		t.Fatalf("verdict = %+v, want the live token accepted at epoch 2", verdict)
	}
}

func TestDamagedStateLeavesCacheUntouched(t *testing.T) {
	c := impl.NewRevocationCache(testRevocationConfig())
	token := mintTestToken(t, c, "alice")
	if err := c.Recall(token.ID, "logout"); err != nil {
		t.Fatalf("Recall failed: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := c.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil state error = %v, want ErrBadSnapshot", err)
	}
	if err := c.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated state error = %v, want ErrBadSnapshot", err)
	}
	if err := c.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("damaged state error = %v, want ErrBadSnapshot", err)
	}
	if got := c.RevokedCount(); got != 1 {
		t.Fatalf("revoked count = %d, want the original recall kept", got)
	}
	record, ok := c.RecallRecord(token.ID)
	if !ok || record.Reason != "logout" {
		t.Fatalf("recall record = %+v/%v, want the original record kept", record, ok)
	}
	verdict, err := c.Admit(token.ID)
	if err != nil {
		t.Fatalf("Admit failed: %v", err)
	}
	if verdict.Valid || verdict.Reason != impl.ReasonRecalled {
		t.Fatalf("verdict = %+v, want the token still recalled", verdict)
	}
}

func TestConcurrentMintsAreDistinct(t *testing.T) {
	cfg := testRevocationConfig()
	cfg.MaxTokens = 16
	c := impl.NewRevocationCache(cfg)
	const workers = 8
	var wg sync.WaitGroup
	tokens := make([]impl.Token, workers)
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			tokens[i], errs[i] = c.Mint(fmt.Sprintf("user-%02d", i))
		}(i)
	}
	wg.Wait()
	seen := make(map[string]bool, workers)
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("mint %d failed: %v", i, errs[i])
		}
		if tokens[i].ID == "" || seen[tokens[i].ID] {
			t.Fatalf("token %d = %+v, want a distinct identifier", i, tokens[i])
		}
		seen[tokens[i].ID] = true
	}
	if stats := c.Stats(); stats.Tokens != workers {
		t.Fatalf("stats = %+v, want %d tokens", stats, workers)
	}
}
