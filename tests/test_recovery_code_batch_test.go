package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-recovery-code-batch"
)

func testCodeConfig() impl.CodeConfig {
	return impl.CodeConfig{
		MaxCodesPerBatch:       10,
		MaxBatchesPerPrincipal: 4,
		MaxComparisons:         3,
	}
}

func issueTestBatch(t *testing.T, b *impl.RecoveryCodeBook, principal string, count int) (impl.CodeBatch, []string) {
	t.Helper()
	batch, codes, err := b.IssueBatch(principal, count)
	if err != nil {
		t.Fatalf("IssueBatch(%q, %d) failed: %v", principal, count, err)
	}
	return batch, codes
}

func TestIssueBatchReturnsUniqueCodes(t *testing.T) {
	b := impl.NewRecoveryCodeBook(testCodeConfig())
	batch, codes := issueTestBatch(t, b, "alice", 6)
	if batch.ID == 0 || batch.Principal != "alice" || batch.Codes != 6 || batch.State != impl.BatchActive {
		t.Fatalf("batch = %+v, want an active batch of six codes", batch)
	}
	if len(codes) != 6 {
		t.Fatalf("codes = %v, want six codes", codes)
	}
	seen := make(map[string]bool, len(codes))
	for _, code := range codes {
		if code == "" || seen[code] {
			t.Fatalf("codes = %v, want six distinct non-empty codes", codes)
		}
		seen[code] = true
	}
	if stats := b.Stats(); stats.Batches != 1 || stats.ActiveBatches != 1 || stats.Codes != 6 || stats.ActiveCodes != 6 {
		t.Fatalf("stats = %+v, want one active batch with six active codes", stats)
	}
}

func TestConfigureReplacesCodeLimits(t *testing.T) {
	b := impl.NewRecoveryCodeBook(testCodeConfig())
	cfg := impl.CodeConfig{
		MaxCodesPerBatch:       20,
		MaxBatchesPerPrincipal: 8,
		MaxComparisons:         5,
	}
	if err := b.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := b.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		issueTestBatch(t, b, fmt.Sprintf("user-%02d", i), 4)
	}
	if stats := b.Stats(); stats.Batches != 6 || stats.ActiveCodes != 24 {
		t.Fatalf("stats = %+v, want six batches and twenty-four active codes", stats)
	}
}

func TestCodeViewAndActiveCount(t *testing.T) {
	b := impl.NewRecoveryCodeBook(testCodeConfig())
	batch, codes := issueTestBatch(t, b, "alice", 5)
	view, ok := b.CodeView(codes[0])
	if !ok || view.Principal != "alice" || view.Batch != batch.ID || view.State != impl.CodeActive {
		t.Fatalf("CodeView = %+v/%v, want the first active code of the batch", view, ok)
	}
	active, err := b.ActiveCodeCount("alice")
	if err != nil {
		t.Fatalf("ActiveCodeCount failed: %v", err)
	}
	if active != 5 {
		t.Fatalf("active codes = %d, want 5", active)
	}
	if !b.HasActiveCodes("alice") {
		t.Fatalf("HasActiveCodes(alice) = false, want true")
	}
	if b.CodeState("missing") != "" {
		t.Fatalf("CodeState(missing) = %q, want empty", b.CodeState("missing"))
	}
}

func TestRedeemConsumesCodeOnce(t *testing.T) {
	b := impl.NewRecoveryCodeBook(testCodeConfig())
	batch, codes := issueTestBatch(t, b, "alice", 5)
	redemption, err := b.Redeem("alice", codes[0])
	if err != nil {
		t.Fatalf("Redeem failed: %v", err)
	}
	if redemption.Principal != "alice" || redemption.Batch != batch.ID || redemption.CodeID != codes[0] {
		t.Fatalf("redemption = %+v, want the first code of the alice batch", redemption)
	}
	if state := b.CodeState(codes[0]); state != impl.CodeRedeemed {
		t.Fatalf("CodeState = %q, want %q", state, impl.CodeRedeemed)
	}
	active, err := b.ActiveCodeCount("alice")
	if err != nil {
		t.Fatalf("ActiveCodeCount failed: %v", err)
	}
	if active != 4 {
		t.Fatalf("active codes = %d, want 4", active)
	}
	if stats := b.Stats(); stats.Redeemed != 1 {
		t.Fatalf("stats = %+v, want one redemption", stats)
	}
}

func TestRedeemRejectsUsedCode(t *testing.T) {
	b := impl.NewRecoveryCodeBook(testCodeConfig())
	_, codes := issueTestBatch(t, b, "alice", 3)
	if _, err := b.Redeem("alice", codes[1]); err != nil {
		t.Fatalf("first Redeem failed: %v", err)
	}
	if _, err := b.Redeem("alice", codes[1]); !errors.Is(err, impl.ErrCodeRedeemed) {
		t.Fatalf("second redemption error = %v, want ErrCodeRedeemed", err)
	}
	if stats := b.Stats(); stats.Redeemed != 1 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want one redemption and one rejection", stats)
	}
}

func TestRetireBatchRetiresUnusedCodes(t *testing.T) {
	b := impl.NewRecoveryCodeBook(testCodeConfig())
	batch, codes := issueTestBatch(t, b, "alice", 4)
	if _, err := b.Redeem("alice", codes[0]); err != nil {
		t.Fatalf("Redeem failed: %v", err)
	}
	retired, err := b.RetireBatch(batch.ID)
	if err != nil {
		t.Fatalf("RetireBatch failed: %v", err)
	}
	if retired != 3 {
		t.Fatalf("retired codes = %d, want 3", retired)
	}
	view, ok := b.BatchView(batch.ID)
	if !ok || view.State != impl.BatchRetired {
		t.Fatalf("BatchView = %+v/%v, want the retired batch", view, ok)
	}
	if _, err := b.Redeem("alice", codes[1]); !errors.Is(err, impl.ErrCodeRetired) {
		t.Fatalf("redeem of retired code error = %v, want ErrCodeRetired", err)
	}
	if active, _ := b.ActiveCodeCount("alice"); active != 0 {
		t.Fatalf("active codes = %d, want 0 after retiring the batch", active)
	}
}

func TestRegenerateRetiresEarlierBatches(t *testing.T) {
	b := impl.NewRecoveryCodeBook(testCodeConfig())
	oldBatch, oldCodes := issueTestBatch(t, b, "alice", 4)
	newBatch, newCodes := func() (impl.CodeBatch, []string) {
		batch, codes, err := b.Regenerate("alice", 6)
		if err != nil {
			t.Fatalf("Regenerate failed: %v", err)
		}
		return batch, codes
	}()
	if newBatch.ID == oldBatch.ID || len(newCodes) != 6 {
		t.Fatalf("new batch = %+v with %d codes, want a distinct batch of six", newBatch, len(newCodes))
	}
	view, ok := b.BatchView(oldBatch.ID)
	if !ok || view.State != impl.BatchRetired {
		t.Fatalf("old batch = %+v/%v, want retired", view, ok)
	}
	if _, err := b.Redeem("alice", oldCodes[0]); !errors.Is(err, impl.ErrCodeRetired) {
		t.Fatalf("old code redemption error = %v, want ErrCodeRetired", err)
	}
	if active, _ := b.ActiveCodeCount("alice"); active != 6 {
		t.Fatalf("active codes = %d, want only the six new codes", active)
	}
	if stats := b.Stats(); stats.ActiveBatches != 1 {
		t.Fatalf("stats = %+v, want one active batch", stats)
	}
}

func TestIssueBatchRejectsInvalidCount(t *testing.T) {
	b := impl.NewRecoveryCodeBook(testCodeConfig())
	if _, _, err := b.IssueBatch("alice", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero count error = %v, want ErrInvalidArgument", err)
	}
	if _, _, err := b.IssueBatch("alice", 11); !errors.Is(err, impl.ErrBatchFull) {
		t.Fatalf("over batch limit error = %v, want ErrBatchFull", err)
	}
	if stats := b.Stats(); stats.Batches != 0 || stats.Codes != 0 {
		t.Fatalf("stats = %+v, want nothing issued after rejections", stats)
	}
}

func TestIssueBatchRejectsEmptyPrincipal(t *testing.T) {
	b := impl.NewRecoveryCodeBook(testCodeConfig())
	if _, _, err := b.IssueBatch("", 3); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty principal error = %v, want ErrInvalidArgument", err)
	}
	if _, err := b.ActiveCodeCount(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty principal count error = %v, want ErrInvalidArgument", err)
	}
	if stats := b.Stats(); stats.Batches != 0 {
		t.Fatalf("stats = %+v, want no batch", stats)
	}
}

func TestRedeemRejectsUnknownCode(t *testing.T) {
	b := impl.NewRecoveryCodeBook(testCodeConfig())
	if _, err := b.Redeem("alice", "no-such-code"); !errors.Is(err, impl.ErrCodeNotFound) {
		t.Fatalf("unknown code error = %v, want ErrCodeNotFound", err)
	}
	if stats := b.Stats(); stats.Redeemed != 0 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want no redemption and one rejection", stats)
	}
}

func TestRedeemRejectsCodeOfAnotherPrincipal(t *testing.T) {
	b := impl.NewRecoveryCodeBook(testCodeConfig())
	_, codes := issueTestBatch(t, b, "alice", 3)
	if _, err := b.Redeem("bob", codes[0]); !errors.Is(err, impl.ErrCodeNotFound) {
		t.Fatalf("foreign code error = %v, want ErrCodeNotFound", err)
	}
	if state := b.CodeState(codes[0]); state != impl.CodeActive {
		t.Fatalf("CodeState = %q, want the code to stay active", state)
	}
	if stats := b.Stats(); stats.Redeemed != 0 {
		t.Fatalf("stats = %+v, want no redemption", stats)
	}
}

func TestBatchLimitIsEnforced(t *testing.T) {
	cfg := testCodeConfig()
	cfg.MaxBatchesPerPrincipal = 2
	b := impl.NewRecoveryCodeBook(cfg)
	issueTestBatch(t, b, "alice", 2)
	issueTestBatch(t, b, "alice", 2)
	if _, _, err := b.IssueBatch("alice", 2); !errors.Is(err, impl.ErrBatchLimit) {
		t.Fatalf("batch over limit error = %v, want ErrBatchLimit", err)
	}
	if count, err := b.BatchCount("alice"); err != nil || count != 2 {
		t.Fatalf("BatchCount = %d/%v, want 2", count, err)
	}
}

func TestRedeemHonorsComparisonBudget(t *testing.T) {
	cfg := testCodeConfig()
	cfg.MaxCodesPerBatch = 50
	cfg.MaxComparisons = 3
	b := impl.NewRecoveryCodeBook(cfg)
	_, codes := issueTestBatch(t, b, "alice", 50)
	if _, err := b.Redeem("alice", codes[49]); err != nil {
		t.Fatalf("Redeem failed: %v", err)
	}
	stats := b.Stats()
	if stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestSnapshotRestoresBatchesAndRedemptions(t *testing.T) {
	b := impl.NewRecoveryCodeBook(testCodeConfig())
	batch, codes := issueTestBatch(t, b, "alice", 4)
	if _, err := b.Redeem("alice", codes[0]); err != nil {
		t.Fatalf("Redeem failed: %v", err)
	}
	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewRecoveryCodeBook(testCodeConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	view, ok := restored.BatchView(batch.ID)
	if !ok || view.State != impl.BatchActive || view.Codes != 4 {
		t.Fatalf("restored batch = %+v/%v, want the active four-code batch", view, ok)
	}
	if state := restored.CodeState(codes[0]); state != impl.CodeRedeemed {
		t.Fatalf("restored code state = %q, want redeemed", state)
	}
	if _, err := restored.Redeem("alice", codes[1]); err != nil {
		t.Fatalf("Redeem after restore failed: %v", err)
	}
	if _, err := restored.Redeem("alice", codes[0]); !errors.Is(err, impl.ErrCodeRedeemed) {
		t.Fatalf("redeemed code after restore error = %v, want ErrCodeRedeemed", err)
	}
	if stats := restored.Stats(); stats.Redeemed != 1 || stats.ActiveCodes != 2 {
		t.Fatalf("stats before further redemptions = %+v, want one redeemed and two active", stats)
	}
}

func TestConcurrentRedemptionsOnDistinctPrincipals(t *testing.T) {
	cfg := testCodeConfig()
	cfg.MaxBatchesPerPrincipal = 2
	b := impl.NewRecoveryCodeBook(cfg)
	const workers = 8
	codes := make([]string, workers)
	for i := 0; i < workers; i++ {
		_, issued := issueTestBatch(t, b, fmt.Sprintf("user-%02d", i), 2)
		codes[i] = issued[0]
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = b.Redeem(fmt.Sprintf("user-%02d", i), codes[i])
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("redemption %d failed: %v", i, err)
		}
	}
	if stats := b.Stats(); stats.Redeemed != workers {
		t.Fatalf("stats = %+v, want %d redemptions", stats, workers)
	}
	for i := 0; i < workers; i++ {
		if state := b.CodeState(codes[i]); state != impl.CodeRedeemed {
			t.Fatalf("code %d state = %q, want redeemed", i, state)
		}
	}
}
