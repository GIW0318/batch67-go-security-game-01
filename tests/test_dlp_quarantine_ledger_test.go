package task

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-dlp-quarantine-ledger"
)

func testQuarantineConfig() impl.Config {
	return impl.Config{
		MaxQuarantines:  16,
		MaxPolicies:     8,
		MaxContentBytes: 64,
		BatchLimit:      8,
		RetainReleased:  4,
		ByteBudget:      4096,
	}
}

func quarantineDLPFile(t *testing.T, l *impl.QuarantineLedger, path, rule, policy, hash, severity, content string) impl.Receipt {
	t.Helper()
	receipt, err := l.Quarantine(impl.FileInput{
		Path:     path,
		Rule:     rule,
		Policy:   policy,
		Hash:     hash,
		Severity: severity,
		Content:  []byte(content),
	})
	if err != nil {
		t.Fatalf("Quarantine(%s/%s/%s) failed: %v", path, rule, hash, err)
	}
	return receipt
}

func TestNewQuarantineLedgerStartsEmptyAndPurgesNothing(t *testing.T) {
	l := impl.NewQuarantineLedger(testQuarantineConfig())
	cfg := l.Config()
	if cfg.MaxQuarantines != 16 || cfg.MaxPolicies != 8 || cfg.BatchLimit != 8 || cfg.RetainReleased != 4 {
		t.Fatalf("config = %+v, want the configured bounds", cfg)
	}
	if budget := l.Budget(); budget != 4096 {
		t.Fatalf("budget = %d, want 4096", budget)
	}
	if generation := l.Generation(); generation != 1 {
		t.Fatalf("generation = %d, want 1", generation)
	}
	if ids := l.FileIDs(); len(ids) != 0 {
		t.Fatalf("files = %v, want none", ids)
	}
	if policies := l.Policies(); len(policies) != 0 {
		t.Fatalf("policies = %v, want none", policies)
	}
	if quarantined, released := l.QuarantinedCount(), l.ReleasedCount(); quarantined != 0 || released != 0 {
		t.Fatalf("quarantined/released = %d/%d, want 0/0", quarantined, released)
	}
	if stats := l.Stats(); stats.Files != 0 || stats.Bytes != 0 || stats.Created != 0 {
		t.Fatalf("stats = %+v, want zero activity", stats)
	}
	result, err := l.PurgeReleased(0)
	if err != nil {
		t.Fatalf("PurgeReleased(0) on an empty ledger failed: %v", err)
	}
	if result.Dropped != 0 || result.Bytes != 0 {
		t.Fatalf("empty purge result = %+v, want nothing dropped", result)
	}
}

func TestConfigureRejectsNonPositiveBounds(t *testing.T) {
	l := impl.NewQuarantineLedger(testQuarantineConfig())
	noQuarantines := testQuarantineConfig()
	noQuarantines.MaxQuarantines = 0
	if err := l.Configure(noQuarantines); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero quarantine limit error = %v, want ErrInvalidInput", err)
	}
	noPolicies := testQuarantineConfig()
	noPolicies.MaxPolicies = 0
	if err := l.Configure(noPolicies); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero policy limit error = %v, want ErrInvalidInput", err)
	}
	noContent := testQuarantineConfig()
	noContent.MaxContentBytes = 0
	if err := l.Configure(noContent); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero content limit error = %v, want ErrInvalidInput", err)
	}
	noBatch := testQuarantineConfig()
	noBatch.BatchLimit = 0
	if err := l.Configure(noBatch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero batch limit error = %v, want ErrInvalidInput", err)
	}
	noBudget := testQuarantineConfig()
	noBudget.ByteBudget = 0
	if err := l.Configure(noBudget); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if cfg := l.Config(); cfg.MaxQuarantines != 16 || cfg.MaxPolicies != 8 {
		t.Fatalf("config after rejected updates = %+v, want the original bounds", cfg)
	}
	good := testQuarantineConfig()
	good.MaxQuarantines = 32
	good.MaxPolicies = 16
	good.ByteBudget = 8192
	if err := l.Configure(good); err != nil {
		t.Fatalf("Configure(good) failed: %v", err)
	}
	if cfg := l.Config(); cfg.MaxQuarantines != 32 || cfg.MaxPolicies != 16 {
		t.Fatalf("config after accepted update = %+v, want 32 files and 16 policies", cfg)
	}
	if budget := l.Budget(); budget != 8192 {
		t.Fatalf("budget after accepted update = %d, want 8192", budget)
	}
}

func TestSetBudgetAndRetentionValidateBounds(t *testing.T) {
	l := impl.NewQuarantineLedger(testQuarantineConfig())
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
	if cfg := l.Config(); cfg.RetainReleased != 6 {
		t.Fatalf("retention = %d, want 6", cfg.RetainReleased)
	}
	if bytes := l.Bytes(); bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0", bytes)
	}
}

func TestQuarantineTracksFileWithContent(t *testing.T) {
	l := impl.NewQuarantineLedger(testQuarantineConfig())
	receipt := quarantineDLPFile(t, l, "/srv/share/payroll.xlsx", "pii-scan", "finance-lockdown", "sha256:aa11", "high", "payload-abc")
	if receipt.FileID == "" {
		t.Fatal("receipt carried no file identifier")
	}
	if receipt.Duplicate || receipt.Hits != 1 || receipt.Status != impl.StatusQuarantined || receipt.Bytes != 11 {
		t.Fatalf("receipt = %+v, want one quarantined eleven-byte file", receipt)
	}
	file, ok := l.File(receipt.FileID)
	if !ok {
		t.Fatal("quarantined file is not retrievable")
	}
	if file.Path != "/srv/share/payroll.xlsx" || file.Rule != "pii-scan" || file.Policy != "finance-lockdown" || file.Hash != "sha256:aa11" {
		t.Fatalf("file source = %+v, want the reported path, rule, policy and hash", file)
	}
	if file.Severity != "high" || file.Status != impl.StatusQuarantined || file.Reason != "" || file.Hits != 1 || file.Bytes != 11 {
		t.Fatalf("file = %+v, want high/quarantined/one hit/eleven bytes", file)
	}
	if ids := l.FileIDs(); len(ids) != 1 || ids[0] != receipt.FileID {
		t.Fatalf("file ids = %v, want exactly %q", ids, receipt.FileID)
	}
	if quarantined, released := l.QuarantinedCount(), l.ReleasedCount(); quarantined != 1 || released != 0 {
		t.Fatalf("quarantined/released = %d/%d, want 1/0", quarantined, released)
	}
	if count := l.SeverityCount("high"); count != 1 {
		t.Fatalf("high severity count = %d, want 1", count)
	}
	if count := l.RuleCount("pii-scan"); count != 1 {
		t.Fatalf("pii-scan rule count = %d, want 1", count)
	}
	if bytes := l.Bytes(); bytes != 11 {
		t.Fatalf("retained bytes = %d, want 11", bytes)
	}
	stats := l.Stats()
	if stats.Files != 1 || stats.Observed != 1 || stats.Created != 1 || stats.Duplicates != 0 || stats.Bytes != 11 || stats.Policies != 1 {
		t.Fatalf("stats = %+v, want one created file with eleven bytes", stats)
	}
}

func TestQuarantineBatchCreatesDistinctFiles(t *testing.T) {
	l := impl.NewQuarantineLedger(testQuarantineConfig())
	result, err := l.QuarantineBatch([]impl.FileInput{
		{Path: "/srv/share/ledger.xlsx", Rule: "pii-scan", Policy: "finance-lockdown", Hash: "sha256:bb", Severity: "high", Content: []byte("aaaa")},
		{Path: "/srv/share/notes.txt", Rule: "secret-scan", Policy: "legal-hold", Hash: "sha256:cc", Severity: "medium", Content: []byte("bb")},
		{Path: "/srv/share/ledger.xlsx", Rule: "pii-scan", Policy: "finance-lockdown", Hash: "sha256:dd", Severity: "low", Content: []byte("c")},
	})
	if err != nil {
		t.Fatalf("QuarantineBatch failed: %v", err)
	}
	if result.Submitted != 3 || result.Created != 3 || result.Duplicates != 0 {
		t.Fatalf("batch result = %+v, want three created files", result)
	}
	if result.Files != 3 || len(result.Receipts) != 3 {
		t.Fatalf("batch result = %+v, want three receipts for three files", result)
	}
	if ids := l.FileIDs(); len(ids) != 3 {
		t.Fatalf("file ids = %v, want three entries", ids)
	}
	if policies := l.Policies(); len(policies) != 2 || policies[0] != "finance-lockdown" || policies[1] != "legal-hold" {
		t.Fatalf("policies = %v, want [finance-lockdown legal-hold]", policies)
	}
	bucket, ok := l.PolicyBucket("finance-lockdown")
	if !ok {
		t.Fatal("policy bucket finance-lockdown is missing")
	}
	if bucket.Files != 2 || bucket.Quarantined != 2 || bucket.Released != 0 || bucket.Bytes != 5 {
		t.Fatalf("policy bucket = %+v, want two quarantined files with five bytes", bucket)
	}
	if count := l.SeverityCount("medium"); count != 1 {
		t.Fatalf("medium severity count = %d, want 1", count)
	}
	if count := l.RuleCount("pii-scan"); count != 2 {
		t.Fatalf("pii-scan rule count = %d, want 2", count)
	}
	if quarantined := l.QuarantinedCount(); quarantined != 3 {
		t.Fatalf("quarantined count = %d, want 3", quarantined)
	}
	if bytes := l.Bytes(); bytes != 7 {
		t.Fatalf("retained bytes = %d, want 7", bytes)
	}
	stats := l.Stats()
	if stats.Batches != 1 || stats.Created != 3 || stats.Observed != 3 || stats.Files != 3 {
		t.Fatalf("stats = %+v, want one batch with three created files", stats)
	}
}

func TestLookupFoldsRepeatObservationIntoSameFile(t *testing.T) {
	l := impl.NewQuarantineLedger(testQuarantineConfig())
	first := quarantineDLPFile(t, l, "/srv/share/payroll.xlsx", "pii-scan", "finance-lockdown", "sha256:aa11", "high", "payload-abc")
	second := quarantineDLPFile(t, l, "/srv/share/payroll.xlsx", "pii-scan", "finance-lockdown", "sha256:aa11", "critical", "other-evidence")
	if second.FileID != first.FileID {
		t.Fatalf("repeat observation produced %q, want the tracked %q", second.FileID, first.FileID)
	}
	if !second.Duplicate || second.Hits != 2 || second.Bytes != 11 {
		t.Fatalf("repeat receipt = %+v, want a duplicate with two hits and eleven bytes", second)
	}
	file, ok := l.Lookup("/srv/share/payroll.xlsx", "pii-scan", "sha256:aa11")
	if !ok {
		t.Fatal("lookup by path, rule and hash found nothing")
	}
	if file.ID != first.FileID || file.Severity != "high" || file.Policy != "finance-lockdown" || file.Hits != 2 || file.Bytes != 11 {
		t.Fatalf("folded file = %+v, want the first severity and policy kept with two hits", file)
	}
	if ids := l.FileIDs(); len(ids) != 1 {
		t.Fatalf("file ids = %v, want one entry after folding", ids)
	}
	if policies := l.Policies(); len(policies) != 1 || policies[0] != "finance-lockdown" {
		t.Fatalf("policies = %v, want only finance-lockdown", policies)
	}
	if bytes := l.Bytes(); bytes != 11 {
		t.Fatalf("retained bytes = %d, want 11", bytes)
	}
	if count := l.SeverityCount("critical"); count != 0 {
		t.Fatalf("critical severity count = %d, want 0 after folding", count)
	}
	stats := l.Stats()
	if stats.Observed != 2 || stats.Created != 1 || stats.Duplicates != 1 || stats.Files != 1 {
		t.Fatalf("stats = %+v, want two observations folded into one file", stats)
	}
}

func TestReleaseSucceedsOnceThenRejects(t *testing.T) {
	l := impl.NewQuarantineLedger(testQuarantineConfig())
	receipt := quarantineDLPFile(t, l, "/srv/share/payroll.xlsx", "pii-scan", "finance-lockdown", "sha256:aa11", "high", "payload-abc")
	result, err := l.Release(receipt.FileID, "blocked")
	if err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if !result.Released || result.Status != impl.StatusReleased || result.Reason != "blocked" || result.Hits != 1 || result.Bytes != 11 {
		t.Fatalf("release result = %+v, want a blocked released file with one hit and eleven bytes", result)
	}
	if quarantined, released := l.QuarantinedCount(), l.ReleasedCount(); quarantined != 0 || released != 1 {
		t.Fatalf("quarantined/released = %d/%d, want 0/1", quarantined, released)
	}
	if stats := l.Stats(); stats.Released != 1 {
		t.Fatalf("released count = %d, want 1", stats.Released)
	}
	if _, err := l.Release(receipt.FileID, "redacted"); !errors.Is(err, impl.ErrAlreadyReleased) {
		t.Fatalf("second release error = %v, want ErrAlreadyReleased", err)
	}
	file, ok := l.File(receipt.FileID)
	if !ok || file.Status != impl.StatusReleased || file.Reason != "blocked" || file.Hits != 1 {
		t.Fatalf("file after rejected release = %+v/%v, want still blocked with one hit", file, ok)
	}
	if stats := l.Stats(); stats.Released != 1 {
		t.Fatalf("released count after rejected release = %d, want 1", stats.Released)
	}
}

func TestReinstateRequiresReleasedFile(t *testing.T) {
	l := impl.NewQuarantineLedger(testQuarantineConfig())
	receipt := quarantineDLPFile(t, l, "/srv/share/payroll.xlsx", "pii-scan", "finance-lockdown", "sha256:aa11", "high", "payload-abc")
	if _, err := l.Release(receipt.FileID, ""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty release reason error = %v, want ErrInvalidInput", err)
	}
	if _, err := l.Reinstate(receipt.FileID); !errors.Is(err, impl.ErrNotReleased) {
		t.Fatalf("reinstate of a quarantined file error = %v, want ErrNotReleased", err)
	}
	if _, err := l.Release(receipt.FileID, "redacted"); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	result, err := l.Reinstate(receipt.FileID)
	if err != nil {
		t.Fatalf("Reinstate failed: %v", err)
	}
	if !result.Reinstated || result.Status != impl.StatusQuarantined || result.Reason != "" || result.Hits != 1 || result.Bytes != 11 {
		t.Fatalf("reinstate result = %+v, want a quarantined file with no reason", result)
	}
	if quarantined, released := l.QuarantinedCount(), l.ReleasedCount(); quarantined != 1 || released != 0 {
		t.Fatalf("quarantined/released = %d/%d, want 1/0", quarantined, released)
	}
	if _, err := l.Reinstate(receipt.FileID); !errors.Is(err, impl.ErrNotReleased) {
		t.Fatalf("second reinstate error = %v, want ErrNotReleased", err)
	}
	if stats := l.Stats(); stats.Reinstated != 1 || stats.Released != 1 {
		t.Fatalf("stats = %+v, want one release and one reinstate", stats)
	}
}

func TestQuarantineRejectsIncompleteSource(t *testing.T) {
	l := impl.NewQuarantineLedger(testQuarantineConfig())
	inputs := []impl.FileInput{
		{Path: "", Rule: "pii-scan", Policy: "finance-lockdown", Hash: "sha256:aa", Severity: "high", Content: []byte("x")},
		{Path: "/srv/share/a.txt", Rule: "", Policy: "finance-lockdown", Hash: "sha256:aa", Severity: "high", Content: []byte("x")},
		{Path: "/srv/share/a.txt", Rule: "pii-scan", Policy: "", Hash: "sha256:aa", Severity: "high", Content: []byte("x")},
		{Path: "/srv/share/a.txt", Rule: "pii-scan", Policy: "finance-lockdown", Hash: "", Severity: "high", Content: []byte("x")},
		{Path: "/srv/share/a.txt", Rule: "pii-scan", Policy: "finance-lockdown", Hash: "sha256:aa", Severity: "", Content: []byte("x")},
	}
	for _, input := range inputs {
		if _, err := l.Quarantine(input); !errors.Is(err, impl.ErrInvalidInput) {
			t.Fatalf("incomplete source %+v error = %v, want ErrInvalidInput", input, err)
		}
	}
	if ids := l.FileIDs(); len(ids) != 0 {
		t.Fatalf("file ids = %v, want none after rejected sources", ids)
	}
	if stats := l.Stats(); stats.Observed != 0 || stats.Files != 0 || stats.Bytes != 0 {
		t.Fatalf("stats = %+v, want no activity after rejected sources", stats)
	}
}

func TestQuarantineRejectsOversizedContentAndBatch(t *testing.T) {
	l := impl.NewQuarantineLedger(testQuarantineConfig())
	oversized := make([]byte, 65)
	if _, err := l.Quarantine(impl.FileInput{
		Path: "/srv/share/a.txt", Rule: "pii-scan", Policy: "finance-lockdown", Hash: "sha256:aa", Severity: "high", Content: oversized,
	}); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized content error = %v, want ErrInvalidInput", err)
	}
	if bytes := l.Bytes(); bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0 after oversized content", bytes)
	}
	batch := make([]impl.FileInput, 9)
	for i := range batch {
		batch[i] = impl.FileInput{
			Path:     fmt.Sprintf("/srv/share/host-%02d.txt", i),
			Rule:     "pii-scan",
			Policy:   "finance-lockdown",
			Hash:     "sha256:bb",
			Severity: "high",
			Content:  []byte("x"),
		}
	}
	if _, err := l.QuarantineBatch(batch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized batch error = %v, want ErrInvalidInput", err)
	}
	if stats := l.Stats(); stats.Batches != 0 || stats.Observed != 0 {
		t.Fatalf("stats = %+v, want no batch activity after rejection", stats)
	}
	exact := make([]byte, 64)
	receipt, err := l.Quarantine(impl.FileInput{
		Path: "/srv/share/a.txt", Rule: "pii-scan", Policy: "finance-lockdown", Hash: "sha256:aa", Severity: "high", Content: exact,
	})
	if err != nil {
		t.Fatalf("Quarantine with exactly the content limit failed: %v", err)
	}
	if receipt.Bytes != 64 || l.Bytes() != 64 {
		t.Fatalf("receipt/bytes = %d/%d, want 64/64", receipt.Bytes, l.Bytes())
	}
}

func TestUnknownFileOperationsRejected(t *testing.T) {
	l := impl.NewQuarantineLedger(testQuarantineConfig())
	if _, ok := l.File("Q-missing"); ok {
		t.Fatal("missing file is retrievable")
	}
	if _, ok := l.Lookup("ghost", "ghost", "ghost"); ok {
		t.Fatal("lookup of an unknown source succeeded")
	}
	if _, ok := l.PolicyBucket("ghost"); ok {
		t.Fatal("unknown policy bucket is visible")
	}
	if _, err := l.Release("", "blocked"); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty release error = %v, want ErrInvalidInput", err)
	}
	if _, err := l.Release("Q-missing", "blocked"); !errors.Is(err, impl.ErrFileMissing) {
		t.Fatalf("missing release error = %v, want ErrFileMissing", err)
	}
	if _, err := l.Reinstate("Q-missing"); !errors.Is(err, impl.ErrFileMissing) {
		t.Fatalf("missing reinstate error = %v, want ErrFileMissing", err)
	}
	if _, err := l.DropPolicy(""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty policy drop error = %v, want ErrInvalidInput", err)
	}
	if _, err := l.DropPolicy("ghost"); !errors.Is(err, impl.ErrPolicyMissing) {
		t.Fatalf("unknown policy drop error = %v, want ErrPolicyMissing", err)
	}
	if _, err := l.PurgeReleased(-1); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("negative purge error = %v, want ErrInvalidInput", err)
	}
	if quarantined, released := l.QuarantinedCount(), l.ReleasedCount(); quarantined != 0 || released != 0 {
		t.Fatalf("quarantined/released = %d/%d, want 0/0 after rejected operations", quarantined, released)
	}
}

func TestFileQuotaStopsExtraFiles(t *testing.T) {
	cfg := testQuarantineConfig()
	cfg.MaxQuarantines = 3
	l := impl.NewQuarantineLedger(cfg)
	for i := 0; i < 3; i++ {
		quarantineDLPFile(t, l, fmt.Sprintf("/srv/share/res-%d.txt", i), "pii-scan", "finance-lockdown", "sha256:aa", "high", "aa")
	}
	if quarantined := l.QuarantinedCount(); quarantined != 3 {
		t.Fatalf("quarantined count = %d, want 3", quarantined)
	}
	_, err := l.Quarantine(impl.FileInput{
		Path: "/srv/share/res-9.txt", Rule: "pii-scan", Policy: "finance-lockdown", Hash: "sha256:aa", Severity: "high", Content: []byte("aa"),
	})
	if !errors.Is(err, impl.ErrFileQuota) {
		t.Fatalf("over-quota quarantine error = %v, want ErrFileQuota", err)
	}
	if ids := l.FileIDs(); len(ids) != 3 {
		t.Fatalf("file ids = %v, want three entries", ids)
	}
	stats := l.Stats()
	if stats.Files != 3 || stats.Created != 3 || stats.Bytes != 6 {
		t.Fatalf("stats = %+v, want three files with six bytes", stats)
	}
}

func TestByteBudgetStopsExtraContent(t *testing.T) {
	cfg := testQuarantineConfig()
	cfg.ByteBudget = 100
	l := impl.NewQuarantineLedger(cfg)
	first := quarantineDLPFile(t, l, "/srv/share/payroll.xlsx", "pii-scan", "finance-lockdown", "sha256:aa", "high", strings.Repeat("a", 40))
	if bytes := l.Bytes(); bytes != 40 {
		t.Fatalf("retained bytes = %d, want 40", bytes)
	}
	quarantineDLPFile(t, l, "/srv/share/notes.txt", "secret-scan", "legal-hold", "sha256:bb", "medium", strings.Repeat("b", 40))
	if bytes := l.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes = %d, want 80", bytes)
	}
	_, err := l.Quarantine(impl.FileInput{
		Path: "/srv/share/admin.txt", Rule: "secret-scan", Policy: "legal-hold", Hash: "sha256:cc", Severity: "low", Content: []byte(strings.Repeat("c", 40)),
	})
	if !errors.Is(err, impl.ErrByteBudget) {
		t.Fatalf("over-budget quarantine error = %v, want ErrByteBudget", err)
	}
	if bytes := l.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after rejection = %d, want 80", bytes)
	}
	if quarantined := l.QuarantinedCount(); quarantined != 2 {
		t.Fatalf("quarantined count = %d, want 2", quarantined)
	}
	repeat := quarantineDLPFile(t, l, "/srv/share/payroll.xlsx", "pii-scan", "finance-lockdown", "sha256:aa", "high", strings.Repeat("z", 40))
	if !repeat.Duplicate || repeat.Hits != 2 || repeat.FileID != first.FileID {
		t.Fatalf("repeat receipt = %+v, want a duplicate of the first file", repeat)
	}
	if bytes := l.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after repeat = %d, want 80", bytes)
	}
	stats := l.Stats()
	if stats.Duplicates != 1 || stats.Files != 2 || stats.Bytes != 80 {
		t.Fatalf("stats = %+v, want two files, one duplicate and eighty bytes", stats)
	}
}

func TestSnapshotRoundTripKeepsFiles(t *testing.T) {
	l := impl.NewQuarantineLedger(testQuarantineConfig())
	a := quarantineDLPFile(t, l, "/srv/share/payroll.xlsx", "pii-scan", "finance-lockdown", "sha256:aa", "high", "payload-abc")
	b := quarantineDLPFile(t, l, "/srv/share/notes.txt", "secret-scan", "legal-hold", "sha256:bb", "medium", "bb")
	if _, err := l.Release(b.FileID, "blocked"); err != nil {
		t.Fatalf("Release failed: %v", err)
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
	broken := impl.NewQuarantineLedger(testQuarantineConfig())
	if err := broken.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrCorruptSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrCorruptSnapshot", err)
	}
	if ids := broken.FileIDs(); len(ids) != 0 {
		t.Fatalf("file ids after rejected snapshot = %v, want none", ids)
	}
	next := impl.NewQuarantineLedger(testQuarantineConfig())
	if err := next.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if generation := next.Generation(); generation != 2 {
		t.Fatalf("generation after restore = %d, want 2", generation)
	}
	if cfg := next.Config(); cfg.MaxQuarantines != 16 || cfg.RetainReleased != 4 {
		t.Fatalf("config after restore = %+v, want the snapshot bounds", cfg)
	}
	if quarantined, released := next.QuarantinedCount(), next.ReleasedCount(); quarantined != 1 || released != 1 {
		t.Fatalf("quarantined/released after restore = %d/%d, want 1/1", quarantined, released)
	}
	if bytes := next.Bytes(); bytes != 13 {
		t.Fatalf("retained bytes after restore = %d, want 13", bytes)
	}
	if policies := next.Policies(); len(policies) != 2 {
		t.Fatalf("policies after restore = %v, want two entries", policies)
	}
	open, ok := next.File(a.FileID)
	if !ok || open.Rule != "pii-scan" || open.Status != impl.StatusQuarantined || open.Hits != 1 {
		t.Fatalf("restored quarantined file = %+v/%v, want pii-scan/quarantined", open, ok)
	}
	done, ok := next.File(b.FileID)
	if !ok || done.Rule != "secret-scan" || done.Status != impl.StatusReleased || done.Reason != "blocked" {
		t.Fatalf("restored released file = %+v/%v, want secret-scan/blocked", done, ok)
	}
	if _, err := next.Reinstate(b.FileID); err != nil {
		t.Fatalf("Reinstate after restore failed: %v", err)
	}
	repeat := quarantineDLPFile(t, next, "/srv/share/payroll.xlsx", "pii-scan", "finance-lockdown", "sha256:aa", "high", "zz")
	if !repeat.Duplicate || repeat.FileID != a.FileID || repeat.Hits != 2 {
		t.Fatalf("repeat after restore = %+v, want the restored file with two hits", repeat)
	}
	if bytes := next.Bytes(); bytes != 13 {
		t.Fatalf("retained bytes after resume = %d, want 13", bytes)
	}
}

func TestConcurrentQuarantineDistinctFiles(t *testing.T) {
	l := impl.NewQuarantineLedger(testQuarantineConfig())
	const workers = 8
	receipts := make([]impl.Receipt, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			receipts[idx], errs[idx] = l.Quarantine(impl.FileInput{
				Path:     fmt.Sprintf("/srv/share/host-%02d.txt", idx),
				Rule:     "concurrent-rule",
				Policy:   "concurrent-policy",
				Hash:     "sha256:probe",
				Severity: "high",
				Content:  []byte("probe"),
			})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent quarantine on source %d failed: %v", i, err)
		}
	}
	seen := make(map[string]struct{}, workers)
	for i, receipt := range receipts {
		if receipt.Duplicate {
			t.Fatalf("receipt %d folded a distinct source: %+v", i, receipt)
		}
		if receipt.Status != impl.StatusQuarantined || receipt.Hits != 1 || receipt.Bytes != 5 {
			t.Fatalf("receipt %d = %+v, want a quarantined five-byte file", i, receipt)
		}
		seen[receipt.FileID] = struct{}{}
	}
	if len(seen) != workers {
		t.Fatalf("distinct files = %d, want %d", len(seen), workers)
	}
	if quarantined := l.QuarantinedCount(); quarantined != workers {
		t.Fatalf("quarantined count = %d, want %d", quarantined, workers)
	}
	bucket, ok := l.PolicyBucket("concurrent-policy")
	if !ok || bucket.Files != workers || bucket.Quarantined != workers || bucket.Bytes != 5*workers {
		t.Fatalf("policy bucket = %+v/%v, want %d quarantined sources with %d bytes", bucket, ok, workers, 5*workers)
	}
	stats := l.Stats()
	if stats.Observed != workers || stats.Created != workers || stats.Duplicates != 0 || stats.Files != workers {
		t.Fatalf("stats = %+v, want %d independently created files", stats, workers)
	}
}
