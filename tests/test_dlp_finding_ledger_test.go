package task

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-dlp-finding-ledger"
)

func testDLPConfig() impl.Config {
	return impl.Config{
		MaxFindings:      16,
		MaxRules:         8,
		MaxEvidenceBytes: 64,
		BatchLimit:       8,
		RetainDisposed:   4,
		ByteBudget:       4096,
	}
}

func ingestDLPFinding(t *testing.T, l *impl.DLPFindingLedger, rule, dataClass, resource, location, severity, evidence string) impl.Receipt {
	t.Helper()
	receipt, err := l.Ingest(impl.FindingInput{
		Rule:      rule,
		DataClass: dataClass,
		Resource:  resource,
		Location:  location,
		Severity:  severity,
		Evidence:  []byte(evidence),
	})
	if err != nil {
		t.Fatalf("Ingest(%s/%s/%s) failed: %v", rule, resource, location, err)
	}
	return receipt
}

func TestNewDLPLedgerStartsEmptyAndPurgesNothing(t *testing.T) {
	l := impl.NewDLPFindingLedger(testDLPConfig())
	cfg := l.Config()
	if cfg.MaxFindings != 16 || cfg.MaxRules != 8 || cfg.BatchLimit != 8 || cfg.RetainDisposed != 4 {
		t.Fatalf("config = %+v, want the configured bounds", cfg)
	}
	if budget := l.Budget(); budget != 4096 {
		t.Fatalf("budget = %d, want 4096", budget)
	}
	if generation := l.Generation(); generation != 1 {
		t.Fatalf("generation = %d, want 1", generation)
	}
	if ids := l.FindingIDs(); len(ids) != 0 {
		t.Fatalf("findings = %v, want none", ids)
	}
	if rules := l.Rules(); len(rules) != 0 {
		t.Fatalf("rules = %v, want none", rules)
	}
	if open, disposed := l.OpenCount(), l.DisposedCount(); open != 0 || disposed != 0 {
		t.Fatalf("open/disposed = %d/%d, want 0/0", open, disposed)
	}
	if stats := l.Stats(); stats.Findings != 0 || stats.Bytes != 0 || stats.Created != 0 {
		t.Fatalf("stats = %+v, want zero activity", stats)
	}
	result, err := l.PurgeDisposed(0)
	if err != nil {
		t.Fatalf("PurgeDisposed(0) on an empty ledger failed: %v", err)
	}
	if result.Dropped != 0 || result.Bytes != 0 {
		t.Fatalf("empty purge result = %+v, want nothing dropped", result)
	}
}

func TestConfigureRejectsNonPositiveBounds(t *testing.T) {
	l := impl.NewDLPFindingLedger(testDLPConfig())
	noFindings := testDLPConfig()
	noFindings.MaxFindings = 0
	if err := l.Configure(noFindings); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero findings error = %v, want ErrInvalidInput", err)
	}
	noRules := testDLPConfig()
	noRules.MaxRules = 0
	if err := l.Configure(noRules); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero rules error = %v, want ErrInvalidInput", err)
	}
	noEvidence := testDLPConfig()
	noEvidence.MaxEvidenceBytes = 0
	if err := l.Configure(noEvidence); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero evidence limit error = %v, want ErrInvalidInput", err)
	}
	noBatch := testDLPConfig()
	noBatch.BatchLimit = 0
	if err := l.Configure(noBatch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero batch limit error = %v, want ErrInvalidInput", err)
	}
	noBudget := testDLPConfig()
	noBudget.ByteBudget = 0
	if err := l.Configure(noBudget); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if cfg := l.Config(); cfg.MaxFindings != 16 || cfg.MaxRules != 8 {
		t.Fatalf("config after rejected updates = %+v, want the original bounds", cfg)
	}
	good := testDLPConfig()
	good.MaxFindings = 32
	good.MaxRules = 16
	good.ByteBudget = 8192
	if err := l.Configure(good); err != nil {
		t.Fatalf("Configure(good) failed: %v", err)
	}
	if cfg := l.Config(); cfg.MaxFindings != 32 || cfg.MaxRules != 16 {
		t.Fatalf("config after accepted update = %+v, want 32 findings and 16 rules", cfg)
	}
	if budget := l.Budget(); budget != 8192 {
		t.Fatalf("budget after accepted update = %d, want 8192", budget)
	}
}

func TestSetBudgetAndRetentionValidateBounds(t *testing.T) {
	l := impl.NewDLPFindingLedger(testDLPConfig())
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
	if cfg := l.Config(); cfg.RetainDisposed != 6 {
		t.Fatalf("retention = %d, want 6", cfg.RetainDisposed)
	}
	if stats := l.Stats(); stats.Bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0", stats.Bytes)
	}
}

func TestIngestOpensFindingWithEvidence(t *testing.T) {
	l := impl.NewDLPFindingLedger(testDLPConfig())
	receipt := ingestDLPFinding(t, l, "pii-scan", "pii", "orders-db", "line-42", "high", "payload-abc")
	if receipt.FindingID == "" {
		t.Fatal("receipt carried no finding identifier")
	}
	if receipt.Duplicate || receipt.Hits != 1 || receipt.Status != impl.StatusOpen || receipt.Bytes != 11 || receipt.Rules != 1 {
		t.Fatalf("receipt = %+v, want one open eleven-byte finding", receipt)
	}
	finding, ok := l.Finding(receipt.FindingID)
	if !ok {
		t.Fatal("ingested finding is not retrievable")
	}
	if finding.Rule != "pii-scan" || finding.DataClass != "pii" || finding.Resource != "orders-db" || finding.Location != "line-42" {
		t.Fatalf("finding source = %+v, want pii-scan/pii/orders-db/line-42", finding)
	}
	if finding.Severity != "high" || finding.Status != impl.StatusOpen || finding.Hits != 1 || finding.Bytes != 11 {
		t.Fatalf("finding = %+v, want high/open/one hit/eleven bytes", finding)
	}
	if ids := l.FindingIDs(); len(ids) != 1 || ids[0] != receipt.FindingID {
		t.Fatalf("finding ids = %v, want exactly %q", ids, receipt.FindingID)
	}
	if open, disposed := l.OpenCount(), l.DisposedCount(); open != 1 || disposed != 0 {
		t.Fatalf("open/disposed = %d/%d, want 1/0", open, disposed)
	}
	if count := l.SeverityCount("high"); count != 1 {
		t.Fatalf("high severity count = %d, want 1", count)
	}
	if count := l.DataClassCount("pii"); count != 1 {
		t.Fatalf("pii data class count = %d, want 1", count)
	}
	if bytes := l.Bytes(); bytes != 11 {
		t.Fatalf("retained bytes = %d, want 11", bytes)
	}
	stats := l.Stats()
	if stats.Findings != 1 || stats.Ingested != 1 || stats.Created != 1 || stats.Duplicates != 0 || stats.Bytes != 11 || stats.Rules != 1 {
		t.Fatalf("stats = %+v, want one created finding with eleven bytes", stats)
	}
}

func TestIngestBatchCreatesDistinctFindings(t *testing.T) {
	l := impl.NewDLPFindingLedger(testDLPConfig())
	result, err := l.IngestBatch([]impl.FindingInput{
		{Rule: "pii-scan", DataClass: "pii", Resource: "orders-db", Location: "line-42", Severity: "high", Evidence: []byte("aaaa")},
		{Rule: "credential-scan", DataClass: "pii", Resource: "portal", Location: "form-1", Severity: "medium", Evidence: []byte("bb")},
		{Rule: "pii-scan", DataClass: "credential", Resource: "orders-db", Location: "line-77", Severity: "low", Evidence: []byte("c")},
	})
	if err != nil {
		t.Fatalf("IngestBatch failed: %v", err)
	}
	if result.Submitted != 3 || result.Created != 3 || result.Duplicates != 0 || result.Rejected != 0 {
		t.Fatalf("batch result = %+v, want three created findings", result)
	}
	if result.Findings != 3 || len(result.Receipts) != 3 {
		t.Fatalf("batch result = %+v, want three receipts for three findings", result)
	}
	if ids := l.FindingIDs(); len(ids) != 3 {
		t.Fatalf("finding ids = %v, want three entries", ids)
	}
	if rules := l.Rules(); len(rules) != 2 || rules[0] != "credential-scan" || rules[1] != "pii-scan" {
		t.Fatalf("rules = %v, want [credential-scan pii-scan]", rules)
	}
	bucket, ok := l.RuleBucket("pii-scan")
	if !ok {
		t.Fatal("rule bucket pii-scan is missing")
	}
	if bucket.Findings != 2 || bucket.Open != 2 || bucket.Disposed != 0 || bucket.Bytes != 5 {
		t.Fatalf("rule bucket = %+v, want two open findings with five bytes", bucket)
	}
	if count := l.SeverityCount("medium"); count != 1 {
		t.Fatalf("medium severity count = %d, want 1", count)
	}
	if count := l.DataClassCount("pii"); count != 2 {
		t.Fatalf("pii data class count = %d, want 2", count)
	}
	if open := l.OpenCount(); open != 3 {
		t.Fatalf("open count = %d, want 3", open)
	}
	if stats := l.Stats(); stats.Batches != 1 || stats.Created != 3 || stats.Ingested != 3 {
		t.Fatalf("stats = %+v, want one batch with three created findings", stats)
	}
}

func TestLookupFoldsRepeatSourceIntoSameFinding(t *testing.T) {
	l := impl.NewDLPFindingLedger(testDLPConfig())
	first := ingestDLPFinding(t, l, "pii-scan", "pii", "orders-db", "line-42", "high", "payload-abc")
	second := ingestDLPFinding(t, l, "pii-scan", "credential", "orders-db", "line-42", "critical", "other-evidence")
	if second.FindingID != first.FindingID {
		t.Fatalf("repeat source produced %q, want the tracked %q", second.FindingID, first.FindingID)
	}
	if !second.Duplicate || second.Hits != 2 || second.Bytes != 11 {
		t.Fatalf("repeat receipt = %+v, want a duplicate with two hits and eleven bytes", second)
	}
	finding, ok := l.Lookup("pii-scan", "orders-db", "line-42")
	if !ok {
		t.Fatal("lookup by rule, resource and location found nothing")
	}
	if finding.ID != first.FindingID || finding.Severity != "high" || finding.DataClass != "pii" || finding.Hits != 2 || finding.Bytes != 11 {
		t.Fatalf("folded finding = %+v, want the first severity and data class kept with two hits", finding)
	}
	if ids := l.FindingIDs(); len(ids) != 1 {
		t.Fatalf("finding ids = %v, want one entry after dedup", ids)
	}
	if bytes := l.Bytes(); bytes != 11 {
		t.Fatalf("retained bytes = %d, want 11", bytes)
	}
	if count := l.DataClassCount("credential"); count != 0 {
		t.Fatalf("credential data class count = %d, want 0 after folding", count)
	}
	stats := l.Stats()
	if stats.Ingested != 2 || stats.Created != 1 || stats.Duplicates != 1 || stats.Findings != 1 {
		t.Fatalf("stats = %+v, want two ingests folded into one finding", stats)
	}
}

func TestDisposeFindingSucceedsOnceThenRejects(t *testing.T) {
	l := impl.NewDLPFindingLedger(testDLPConfig())
	receipt := ingestDLPFinding(t, l, "pii-scan", "pii", "orders-db", "line-42", "high", "payload-abc")
	result, err := l.Dispose(receipt.FindingID, "blocked")
	if err != nil {
		t.Fatalf("Dispose failed: %v", err)
	}
	if !result.Disposed || result.Status != impl.StatusDisposed || result.Disposition != "blocked" || result.Hits != 1 || result.Bytes != 11 {
		t.Fatalf("disposition = %+v, want a blocked disposed finding with one hit and eleven bytes", result)
	}
	if open, disposed := l.OpenCount(), l.DisposedCount(); open != 0 || disposed != 1 {
		t.Fatalf("open/disposed = %d/%d, want 0/1", open, disposed)
	}
	if stats := l.Stats(); stats.Disposed != 1 {
		t.Fatalf("disposed count = %d, want 1", stats.Disposed)
	}
	if _, err := l.Dispose(receipt.FindingID, "redacted"); !errors.Is(err, impl.ErrAlreadyDisposed) {
		t.Fatalf("second dispose error = %v, want ErrAlreadyDisposed", err)
	}
	finding, ok := l.Finding(receipt.FindingID)
	if !ok || finding.Status != impl.StatusDisposed || finding.Disposition != "blocked" || finding.Hits != 1 {
		t.Fatalf("finding after rejected dispose = %+v/%v, want still blocked with one hit", finding, ok)
	}
	if stats := l.Stats(); stats.Disposed != 1 {
		t.Fatalf("disposed count after rejected dispose = %d, want 1", stats.Disposed)
	}
}

func TestReinstateRequiresDisposedFinding(t *testing.T) {
	l := impl.NewDLPFindingLedger(testDLPConfig())
	receipt := ingestDLPFinding(t, l, "pii-scan", "pii", "orders-db", "line-42", "high", "payload-abc")
	if _, err := l.Dispose(receipt.FindingID, ""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty disposition error = %v, want ErrInvalidInput", err)
	}
	if _, err := l.Reinstate(receipt.FindingID); !errors.Is(err, impl.ErrNotDisposed) {
		t.Fatalf("reinstate of an open finding error = %v, want ErrNotDisposed", err)
	}
	if _, err := l.Dispose(receipt.FindingID, "redacted"); err != nil {
		t.Fatalf("Dispose failed: %v", err)
	}
	result, err := l.Reinstate(receipt.FindingID)
	if err != nil {
		t.Fatalf("Reinstate failed: %v", err)
	}
	if !result.Reinstated || result.Status != impl.StatusOpen || result.Disposition != "" || result.Hits != 1 || result.Bytes != 11 {
		t.Fatalf("reinstate result = %+v, want an open finding with no disposition", result)
	}
	if open, disposed := l.OpenCount(), l.DisposedCount(); open != 1 || disposed != 0 {
		t.Fatalf("open/disposed = %d/%d, want 1/0", open, disposed)
	}
	if stats := l.Stats(); stats.Reinstated != 1 || stats.Disposed != 1 {
		t.Fatalf("stats = %+v, want one dispose and one reinstate", stats)
	}
}

func TestIngestRejectsIncompleteSource(t *testing.T) {
	l := impl.NewDLPFindingLedger(testDLPConfig())
	inputs := []impl.FindingInput{
		{Rule: "", DataClass: "pii", Resource: "orders-db", Location: "line-42", Severity: "high", Evidence: []byte("x")},
		{Rule: "pii-scan", DataClass: "", Resource: "orders-db", Location: "line-42", Severity: "high", Evidence: []byte("x")},
		{Rule: "pii-scan", DataClass: "pii", Resource: "", Location: "line-42", Severity: "high", Evidence: []byte("x")},
		{Rule: "pii-scan", DataClass: "pii", Resource: "orders-db", Location: "", Severity: "high", Evidence: []byte("x")},
		{Rule: "pii-scan", DataClass: "pii", Resource: "orders-db", Location: "line-42", Severity: "", Evidence: []byte("x")},
	}
	for _, input := range inputs {
		if _, err := l.Ingest(input); !errors.Is(err, impl.ErrInvalidInput) {
			t.Fatalf("incomplete source %+v error = %v, want ErrInvalidInput", input, err)
		}
	}
	if ids := l.FindingIDs(); len(ids) != 0 {
		t.Fatalf("finding ids = %v, want none after rejected sources", ids)
	}
	if stats := l.Stats(); stats.Ingested != 0 || stats.Findings != 0 || stats.Bytes != 0 {
		t.Fatalf("stats = %+v, want no activity after rejected sources", stats)
	}
}

func TestIngestRejectsOversizedEvidenceAndBatch(t *testing.T) {
	l := impl.NewDLPFindingLedger(testDLPConfig())
	oversized := make([]byte, 65)
	if _, err := l.Ingest(impl.FindingInput{
		Rule: "pii-scan", DataClass: "pii", Resource: "orders-db", Location: "line-42", Severity: "high", Evidence: oversized,
	}); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized evidence error = %v, want ErrInvalidInput", err)
	}
	if bytes := l.Bytes(); bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0 after oversized evidence", bytes)
	}
	batch := make([]impl.FindingInput, 9)
	for i := range batch {
		batch[i] = impl.FindingInput{
			Rule:      "pii-scan",
			DataClass: "pii",
			Resource:  fmt.Sprintf("host-%02d", i),
			Location:  "port-443",
			Severity:  "high",
			Evidence:  []byte("x"),
		}
	}
	if _, err := l.IngestBatch(batch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized batch error = %v, want ErrInvalidInput", err)
	}
	if stats := l.Stats(); stats.Batches != 0 || stats.Ingested != 0 {
		t.Fatalf("stats = %+v, want no batch activity after rejection", stats)
	}
	exact := make([]byte, 64)
	receipt, err := l.Ingest(impl.FindingInput{
		Rule: "pii-scan", DataClass: "pii", Resource: "orders-db", Location: "line-42", Severity: "high", Evidence: exact,
	})
	if err != nil {
		t.Fatalf("Ingest with exactly the evidence limit failed: %v", err)
	}
	if receipt.Bytes != 64 || l.Bytes() != 64 {
		t.Fatalf("receipt/bytes = %d/%d, want 64/64", receipt.Bytes, l.Bytes())
	}
}

func TestUnknownFindingOperationsRejected(t *testing.T) {
	l := impl.NewDLPFindingLedger(testDLPConfig())
	if _, ok := l.Finding("F-missing"); ok {
		t.Fatal("missing finding is retrievable")
	}
	if _, ok := l.Lookup("ghost", "ghost", "ghost"); ok {
		t.Fatal("lookup of an unknown source succeeded")
	}
	if _, ok := l.RuleBucket("ghost"); ok {
		t.Fatal("unknown rule bucket is visible")
	}
	if _, err := l.Dispose("", "blocked"); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty dispose error = %v, want ErrInvalidInput", err)
	}
	if _, err := l.Dispose("F-missing", "blocked"); !errors.Is(err, impl.ErrFindingMissing) {
		t.Fatalf("missing dispose error = %v, want ErrFindingMissing", err)
	}
	if _, err := l.Reinstate("F-missing"); !errors.Is(err, impl.ErrFindingMissing) {
		t.Fatalf("missing reinstate error = %v, want ErrFindingMissing", err)
	}
	if _, err := l.DropRule(""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty rule drop error = %v, want ErrInvalidInput", err)
	}
	if _, err := l.DropRule("ghost"); !errors.Is(err, impl.ErrFindingMissing) {
		t.Fatalf("unknown rule drop error = %v, want ErrFindingMissing", err)
	}
	if open, disposed := l.OpenCount(), l.DisposedCount(); open != 0 || disposed != 0 {
		t.Fatalf("open/disposed = %d/%d, want 0/0 after rejected operations", open, disposed)
	}
}

func TestFindingQuotaStopsExtraFindings(t *testing.T) {
	cfg := testDLPConfig()
	cfg.MaxFindings = 3
	l := impl.NewDLPFindingLedger(cfg)
	for i := 0; i < 3; i++ {
		ingestDLPFinding(t, l, "pii-scan", "pii", fmt.Sprintf("res-%d", i), "line-1", "high", "aa")
	}
	if open := l.OpenCount(); open != 3 {
		t.Fatalf("open count = %d, want 3", open)
	}
	_, err := l.Ingest(impl.FindingInput{
		Rule: "pii-scan", DataClass: "pii", Resource: "res-9", Location: "line-1", Severity: "high", Evidence: []byte("aa"),
	})
	if !errors.Is(err, impl.ErrFindingQuota) {
		t.Fatalf("over-quota ingest error = %v, want ErrFindingQuota", err)
	}
	if ids := l.FindingIDs(); len(ids) != 3 {
		t.Fatalf("finding ids = %v, want three entries", ids)
	}
	stats := l.Stats()
	if stats.Findings != 3 || stats.Created != 3 || stats.Bytes != 6 {
		t.Fatalf("stats = %+v, want three findings with six bytes", stats)
	}
}

func TestByteBudgetStopsExtraEvidence(t *testing.T) {
	cfg := testDLPConfig()
	cfg.ByteBudget = 100
	l := impl.NewDLPFindingLedger(cfg)
	first := ingestDLPFinding(t, l, "pii-scan", "pii", "orders-db", "line-1", "high", strings.Repeat("a", 40))
	if bytes := l.Bytes(); bytes != 40 {
		t.Fatalf("retained bytes = %d, want 40", bytes)
	}
	ingestDLPFinding(t, l, "credential-scan", "credential", "portal", "form-1", "medium", strings.Repeat("b", 40))
	if bytes := l.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes = %d, want 80", bytes)
	}
	_, err := l.Ingest(impl.FindingInput{
		Rule: "secret-scan", DataClass: "secret", Resource: "admin", Location: "body-1", Severity: "low", Evidence: []byte(strings.Repeat("c", 40)),
	})
	if !errors.Is(err, impl.ErrEvidenceBudget) {
		t.Fatalf("over-budget ingest error = %v, want ErrEvidenceBudget", err)
	}
	if bytes := l.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after rejection = %d, want 80", bytes)
	}
	if open := l.OpenCount(); open != 2 {
		t.Fatalf("open count = %d, want 2", open)
	}
	repeat := ingestDLPFinding(t, l, "pii-scan", "pii", "orders-db", "line-1", "high", strings.Repeat("z", 40))
	if !repeat.Duplicate || repeat.Hits != 2 || repeat.FindingID != first.FindingID {
		t.Fatalf("repeat receipt = %+v, want a duplicate of the first finding", repeat)
	}
	if bytes := l.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after repeat = %d, want 80", bytes)
	}
	stats := l.Stats()
	if stats.Duplicates != 1 || stats.Findings != 2 || stats.Bytes != 80 {
		t.Fatalf("stats = %+v, want two findings, one duplicate and eighty bytes", stats)
	}
}

func TestSnapshotRoundTripKeepsFindings(t *testing.T) {
	l := impl.NewDLPFindingLedger(testDLPConfig())
	a := ingestDLPFinding(t, l, "pii-scan", "pii", "orders-db", "line-1", "high", "aaaa")
	b := ingestDLPFinding(t, l, "credential-scan", "credential", "portal", "form-1", "medium", "bb")
	if _, err := l.Dispose(b.FindingID, "blocked"); err != nil {
		t.Fatalf("Dispose failed: %v", err)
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
	broken := impl.NewDLPFindingLedger(testDLPConfig())
	if err := broken.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrCorruptSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrCorruptSnapshot", err)
	}
	if ids := broken.FindingIDs(); len(ids) != 0 {
		t.Fatalf("finding ids after rejected snapshot = %v, want none", ids)
	}
	next := impl.NewDLPFindingLedger(testDLPConfig())
	if err := next.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if generation := next.Generation(); generation != 2 {
		t.Fatalf("generation after restore = %d, want 2", generation)
	}
	if cfg := next.Config(); cfg.MaxFindings != 16 || cfg.RetainDisposed != 4 {
		t.Fatalf("config after restore = %+v, want the snapshot bounds", cfg)
	}
	if open, disposed := next.OpenCount(), next.DisposedCount(); open != 1 || disposed != 1 {
		t.Fatalf("open/disposed after restore = %d/%d, want 1/1", open, disposed)
	}
	if bytes := next.Bytes(); bytes != 6 {
		t.Fatalf("retained bytes after restore = %d, want 6", bytes)
	}
	if rules := next.Rules(); len(rules) != 2 {
		t.Fatalf("rules after restore = %v, want two entries", rules)
	}
	open, ok := next.Finding(a.FindingID)
	if !ok || open.Rule != "pii-scan" || open.Status != impl.StatusOpen || open.Hits != 1 {
		t.Fatalf("restored open finding = %+v/%v, want pii-scan/open", open, ok)
	}
	disposed, ok := next.Finding(b.FindingID)
	if !ok || disposed.Rule != "credential-scan" || disposed.Status != impl.StatusDisposed || disposed.Disposition != "blocked" {
		t.Fatalf("restored disposed finding = %+v/%v, want credential-scan/blocked", disposed, ok)
	}
	if _, err := next.Reinstate(b.FindingID); err != nil {
		t.Fatalf("Reinstate after restore failed: %v", err)
	}
	repeat := ingestDLPFinding(t, next, "pii-scan", "pii", "orders-db", "line-1", "high", "zz")
	if !repeat.Duplicate || repeat.FindingID != a.FindingID || repeat.Hits != 2 {
		t.Fatalf("repeat after restore = %+v, want the restored finding with two hits", repeat)
	}
	if bytes := next.Bytes(); bytes != 6 {
		t.Fatalf("retained bytes after resume = %d, want 6", bytes)
	}
}

func TestConcurrentIngestDistinctSources(t *testing.T) {
	l := impl.NewDLPFindingLedger(testDLPConfig())
	const workers = 8
	receipts := make([]impl.Receipt, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			receipts[idx], errs[idx] = l.Ingest(impl.FindingInput{
				Rule:      "concurrent-rule",
				DataClass: "pii",
				Resource:  fmt.Sprintf("host-%02d", idx),
				Location:  "port-443",
				Severity:  "high",
				Evidence:  []byte("probe"),
			})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent ingest on source %d failed: %v", i, err)
		}
	}
	seen := make(map[string]struct{}, workers)
	for i, receipt := range receipts {
		if receipt.Duplicate {
			t.Fatalf("receipt %d folded a distinct source: %+v", i, receipt)
		}
		if receipt.Status != impl.StatusOpen || receipt.Hits != 1 || receipt.Bytes != 5 {
			t.Fatalf("receipt %d = %+v, want an open five-byte finding", i, receipt)
		}
		seen[receipt.FindingID] = struct{}{}
	}
	if len(seen) != workers {
		t.Fatalf("distinct findings = %d, want %d", len(seen), workers)
	}
	if open := l.OpenCount(); open != workers {
		t.Fatalf("open count = %d, want %d", open, workers)
	}
	bucket, ok := l.RuleBucket("concurrent-rule")
	if !ok || bucket.Findings != workers || bucket.Open != workers || bucket.Bytes != 5*workers {
		t.Fatalf("rule bucket = %+v/%v, want %d open sources with %d bytes", bucket, ok, workers, 5*workers)
	}
	stats := l.Stats()
	if stats.Ingested != workers || stats.Created != workers || stats.Duplicates != 0 || stats.Findings != workers {
		t.Fatalf("stats = %+v, want %d independently created findings", stats, workers)
	}
}
