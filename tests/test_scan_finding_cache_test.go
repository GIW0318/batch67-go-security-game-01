package task

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-scan-finding-cache"
)

func testScanConfig() impl.Config {
	return impl.Config{
		MaxFindings:      16,
		MaxRules:         8,
		MaxEvidenceBytes: 64,
		BatchLimit:       8,
		RetainClosed:     4,
		ByteBudget:       4096,
	}
}

func ingestFinding(t *testing.T, c *impl.ScanFindingCache, rule, resource, location, severity, evidence string) impl.Receipt {
	t.Helper()
	receipt, err := c.Ingest(impl.FindingInput{
		Rule:     rule,
		Resource: resource,
		Location: location,
		Severity: severity,
		Evidence: []byte(evidence),
	})
	if err != nil {
		t.Fatalf("Ingest(%s/%s/%s) failed: %v", rule, resource, location, err)
	}
	return receipt
}

func TestNewFindingCacheStartsEmptyAndPurgesNothing(t *testing.T) {
	c := impl.NewScanFindingCache(testScanConfig())
	cfg := c.Config()
	if cfg.MaxFindings != 16 || cfg.MaxRules != 8 || cfg.BatchLimit != 8 || cfg.RetainClosed != 4 {
		t.Fatalf("config = %+v, want the configured bounds", cfg)
	}
	if budget := c.Budget(); budget != 4096 {
		t.Fatalf("budget = %d, want 4096", budget)
	}
	if generation := c.Generation(); generation != 1 {
		t.Fatalf("generation = %d, want 1", generation)
	}
	if ids := c.FindingIDs(); len(ids) != 0 {
		t.Fatalf("findings = %v, want none", ids)
	}
	if rules := c.Rules(); len(rules) != 0 {
		t.Fatalf("rules = %v, want none", rules)
	}
	if open, closed := c.OpenCount(), c.ClosedCount(); open != 0 || closed != 0 {
		t.Fatalf("open/closed = %d/%d, want 0/0", open, closed)
	}
	if stats := c.Stats(); stats.Findings != 0 || stats.Bytes != 0 || stats.Created != 0 {
		t.Fatalf("stats = %+v, want zero activity", stats)
	}
	result, err := c.PurgeClosed(0)
	if err != nil {
		t.Fatalf("PurgeClosed(0) on an empty cache failed: %v", err)
	}
	if result.Dropped != 0 || result.Bytes != 0 {
		t.Fatalf("empty purge result = %+v, want nothing dropped", result)
	}
}

func TestConfigureRejectsNonPositiveBounds(t *testing.T) {
	c := impl.NewScanFindingCache(testScanConfig())
	noFindings := testScanConfig()
	noFindings.MaxFindings = 0
	if err := c.Configure(noFindings); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero findings error = %v, want ErrInvalidInput", err)
	}
	noRules := testScanConfig()
	noRules.MaxRules = 0
	if err := c.Configure(noRules); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero rules error = %v, want ErrInvalidInput", err)
	}
	noBudget := testScanConfig()
	noBudget.ByteBudget = 0
	if err := c.Configure(noBudget); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if cfg := c.Config(); cfg.MaxFindings != 16 || cfg.MaxRules != 8 {
		t.Fatalf("config after rejected updates = %+v, want the original bounds", cfg)
	}
	good := testScanConfig()
	good.MaxFindings = 32
	good.MaxRules = 16
	good.ByteBudget = 8192
	if err := c.Configure(good); err != nil {
		t.Fatalf("Configure(good) failed: %v", err)
	}
	if cfg := c.Config(); cfg.MaxFindings != 32 || cfg.MaxRules != 16 {
		t.Fatalf("config after accepted update = %+v, want 32 findings and 16 rules", cfg)
	}
	if budget := c.Budget(); budget != 8192 {
		t.Fatalf("budget after accepted update = %d, want 8192", budget)
	}
}

func TestSetBudgetAndRetentionValidateBounds(t *testing.T) {
	c := impl.NewScanFindingCache(testScanConfig())
	if err := c.SetBudget(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if err := c.SetBudget(-8); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("negative budget error = %v, want ErrInvalidInput", err)
	}
	if err := c.SetBudget(2048); err != nil {
		t.Fatalf("SetBudget(2048) failed: %v", err)
	}
	if budget := c.Budget(); budget != 2048 {
		t.Fatalf("budget = %d, want 2048", budget)
	}
	if err := c.SetRetention(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero retention error = %v, want ErrInvalidInput", err)
	}
	if err := c.SetRetention(6); err != nil {
		t.Fatalf("SetRetention(6) failed: %v", err)
	}
	if cfg := c.Config(); cfg.RetainClosed != 6 {
		t.Fatalf("retention = %d, want 6", cfg.RetainClosed)
	}
	if stats := c.Stats(); stats.Bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0", stats.Bytes)
	}
}

func TestIngestOpensFindingWithEvidence(t *testing.T) {
	c := impl.NewScanFindingCache(testScanConfig())
	receipt := ingestFinding(t, c, "sqli", "orders-db", "line-42", "high", "payload-abc")
	if receipt.FindingID == "" {
		t.Fatal("receipt carried no finding identifier")
	}
	if receipt.Duplicate || receipt.Hits != 1 || receipt.Status != impl.StatusOpen || receipt.Bytes != 11 || receipt.Rules != 1 {
		t.Fatalf("receipt = %+v, want one open eleven-byte finding", receipt)
	}
	finding, ok := c.Finding(receipt.FindingID)
	if !ok {
		t.Fatal("ingested finding is not retrievable")
	}
	if finding.Rule != "sqli" || finding.Resource != "orders-db" || finding.Location != "line-42" {
		t.Fatalf("finding source = %+v, want sqli/orders-db/line-42", finding)
	}
	if finding.Severity != "high" || finding.Status != impl.StatusOpen || finding.Hits != 1 || finding.Bytes != 11 {
		t.Fatalf("finding = %+v, want high/open/one hit/eleven bytes", finding)
	}
	if ids := c.FindingIDs(); len(ids) != 1 || ids[0] != receipt.FindingID {
		t.Fatalf("finding ids = %v, want exactly %q", ids, receipt.FindingID)
	}
	if open, closed := c.OpenCount(), c.ClosedCount(); open != 1 || closed != 0 {
		t.Fatalf("open/closed = %d/%d, want 1/0", open, closed)
	}
	if count := c.SeverityCount("high"); count != 1 {
		t.Fatalf("high severity count = %d, want 1", count)
	}
	if bytes := c.Bytes(); bytes != 11 {
		t.Fatalf("retained bytes = %d, want 11", bytes)
	}
	stats := c.Stats()
	if stats.Findings != 1 || stats.Ingested != 1 || stats.Created != 1 || stats.Duplicates != 0 || stats.Bytes != 11 || stats.Rules != 1 {
		t.Fatalf("stats = %+v, want one created finding with eleven bytes", stats)
	}
}

func TestIngestBatchCreatesDistinctFindings(t *testing.T) {
	c := impl.NewScanFindingCache(testScanConfig())
	result, err := c.IngestBatch([]impl.FindingInput{
		{Rule: "sqli", Resource: "orders-db", Location: "line-42", Severity: "high", Evidence: []byte("aaaa")},
		{Rule: "xss", Resource: "portal", Location: "form-1", Severity: "medium", Evidence: []byte("bb")},
		{Rule: "sqli", Resource: "orders-db", Location: "line-77", Severity: "low", Evidence: []byte("c")},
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
	if ids := c.FindingIDs(); len(ids) != 3 {
		t.Fatalf("finding ids = %v, want three entries", ids)
	}
	if rules := c.Rules(); len(rules) != 2 || rules[0] != "sqli" || rules[1] != "xss" {
		t.Fatalf("rules = %v, want [sqli xss]", rules)
	}
	bucket, ok := c.RuleBucket("sqli")
	if !ok {
		t.Fatal("rule bucket sqli is missing")
	}
	if bucket.Findings != 2 || bucket.Open != 2 || bucket.Closed != 0 || bucket.Bytes != 5 {
		t.Fatalf("rule bucket = %+v, want two open findings with five bytes", bucket)
	}
	if count := c.SeverityCount("medium"); count != 1 {
		t.Fatalf("medium severity count = %d, want 1", count)
	}
	if open := c.OpenCount(); open != 3 {
		t.Fatalf("open count = %d, want 3", open)
	}
	if stats := c.Stats(); stats.Batches != 1 || stats.Created != 3 || stats.Ingested != 3 {
		t.Fatalf("stats = %+v, want one batch with three created findings", stats)
	}
}

func TestLookupFoldsRepeatSourceIntoSameFinding(t *testing.T) {
	c := impl.NewScanFindingCache(testScanConfig())
	first := ingestFinding(t, c, "sqli", "orders-db", "line-42", "high", "payload-abc")
	second := ingestFinding(t, c, "sqli", "orders-db", "line-42", "critical", "other-evidence")
	if second.FindingID != first.FindingID {
		t.Fatalf("repeat source produced %q, want the tracked %q", second.FindingID, first.FindingID)
	}
	if !second.Duplicate || second.Hits != 2 || second.Bytes != 11 {
		t.Fatalf("repeat receipt = %+v, want a duplicate with two hits and eleven bytes", second)
	}
	finding, ok := c.Lookup("sqli", "orders-db", "line-42")
	if !ok {
		t.Fatal("lookup by rule, resource and location found nothing")
	}
	if finding.ID != first.FindingID || finding.Severity != "high" || finding.Hits != 2 || finding.Bytes != 11 {
		t.Fatalf("folded finding = %+v, want the first severity kept with two hits", finding)
	}
	if ids := c.FindingIDs(); len(ids) != 1 {
		t.Fatalf("finding ids = %v, want one entry after dedup", ids)
	}
	if bytes := c.Bytes(); bytes != 11 {
		t.Fatalf("retained bytes = %d, want 11", bytes)
	}
	stats := c.Stats()
	if stats.Ingested != 2 || stats.Created != 1 || stats.Duplicates != 1 || stats.Findings != 1 {
		t.Fatalf("stats = %+v, want two ingests folded into one finding", stats)
	}
}

func TestCloseFindingSucceedsOnceThenRejects(t *testing.T) {
	c := impl.NewScanFindingCache(testScanConfig())
	receipt := ingestFinding(t, c, "sqli", "orders-db", "line-42", "high", "payload-abc")
	closure, err := c.Close(receipt.FindingID)
	if err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if !closure.Closed || closure.Status != impl.StatusClosed || closure.Hits != 1 || closure.Bytes != 11 {
		t.Fatalf("closure = %+v, want a closed finding with one hit and eleven bytes", closure)
	}
	if open, closed := c.OpenCount(), c.ClosedCount(); open != 0 || closed != 1 {
		t.Fatalf("open/closed = %d/%d, want 0/1", open, closed)
	}
	if stats := c.Stats(); stats.Closed != 1 {
		t.Fatalf("closed count = %d, want 1", stats.Closed)
	}
	if _, err := c.Close(receipt.FindingID); !errors.Is(err, impl.ErrAlreadyClosed) {
		t.Fatalf("second close error = %v, want ErrAlreadyClosed", err)
	}
	finding, ok := c.Finding(receipt.FindingID)
	if !ok || finding.Status != impl.StatusClosed || finding.Hits != 1 {
		t.Fatalf("finding after rejected close = %+v/%v, want still closed with one hit", finding, ok)
	}
	if stats := c.Stats(); stats.Closed != 1 {
		t.Fatalf("closed count after rejected close = %d, want 1", stats.Closed)
	}
}

func TestReopenRestoresClosedFinding(t *testing.T) {
	c := impl.NewScanFindingCache(testScanConfig())
	receipt := ingestFinding(t, c, "sqli", "orders-db", "line-42", "high", "payload-abc")
	if _, err := c.Reopen(receipt.FindingID); !errors.Is(err, impl.ErrNotClosed) {
		t.Fatalf("reopen of an open finding error = %v, want ErrNotClosed", err)
	}
	if _, err := c.Close(receipt.FindingID); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	closure, err := c.Reopen(receipt.FindingID)
	if err != nil {
		t.Fatalf("Reopen failed: %v", err)
	}
	if !closure.Reopened || closure.Status != impl.StatusOpen || closure.Hits != 1 || closure.Bytes != 11 {
		t.Fatalf("reopen closure = %+v, want an open finding with one hit", closure)
	}
	if open, closed := c.OpenCount(), c.ClosedCount(); open != 1 || closed != 0 {
		t.Fatalf("open/closed = %d/%d, want 1/0", open, closed)
	}
	if stats := c.Stats(); stats.Reopened != 1 || stats.Closed != 1 {
		t.Fatalf("stats = %+v, want one close and one reopen", stats)
	}
}

func TestIngestRejectsIncompleteSource(t *testing.T) {
	c := impl.NewScanFindingCache(testScanConfig())
	inputs := []impl.FindingInput{
		{Rule: "", Resource: "orders-db", Location: "line-42", Severity: "high", Evidence: []byte("x")},
		{Rule: "sqli", Resource: "", Location: "line-42", Severity: "high", Evidence: []byte("x")},
		{Rule: "sqli", Resource: "orders-db", Location: "", Severity: "high", Evidence: []byte("x")},
		{Rule: "sqli", Resource: "orders-db", Location: "line-42", Severity: "", Evidence: []byte("x")},
	}
	for _, input := range inputs {
		if _, err := c.Ingest(input); !errors.Is(err, impl.ErrInvalidInput) {
			t.Fatalf("incomplete source %+v error = %v, want ErrInvalidInput", input, err)
		}
	}
	if ids := c.FindingIDs(); len(ids) != 0 {
		t.Fatalf("finding ids = %v, want none after rejected sources", ids)
	}
	if stats := c.Stats(); stats.Ingested != 0 || stats.Findings != 0 || stats.Bytes != 0 {
		t.Fatalf("stats = %+v, want no activity after rejected sources", stats)
	}
}

func TestIngestRejectsOversizedEvidenceAndBatch(t *testing.T) {
	c := impl.NewScanFindingCache(testScanConfig())
	oversized := make([]byte, 65)
	if _, err := c.Ingest(impl.FindingInput{
		Rule: "sqli", Resource: "orders-db", Location: "line-42", Severity: "high", Evidence: oversized,
	}); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized evidence error = %v, want ErrInvalidInput", err)
	}
	if bytes := c.Bytes(); bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0 after oversized evidence", bytes)
	}
	batch := make([]impl.FindingInput, 9)
	for i := range batch {
		batch[i] = impl.FindingInput{
			Rule:     "sqli",
			Resource: fmt.Sprintf("host-%02d", i),
			Location: "port-443",
			Severity: "high",
			Evidence: []byte("x"),
		}
	}
	if _, err := c.IngestBatch(batch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized batch error = %v, want ErrInvalidInput", err)
	}
	if stats := c.Stats(); stats.Batches != 0 || stats.Ingested != 0 {
		t.Fatalf("stats = %+v, want no batch activity after rejection", stats)
	}
	exact := make([]byte, 64)
	receipt, err := c.Ingest(impl.FindingInput{
		Rule: "sqli", Resource: "orders-db", Location: "line-42", Severity: "high", Evidence: exact,
	})
	if err != nil {
		t.Fatalf("Ingest with exactly the evidence limit failed: %v", err)
	}
	if receipt.Bytes != 64 || c.Bytes() != 64 {
		t.Fatalf("receipt/bytes = %d/%d, want 64/64", receipt.Bytes, c.Bytes())
	}
}

func TestUnknownFindingOperationsRejected(t *testing.T) {
	c := impl.NewScanFindingCache(testScanConfig())
	if _, ok := c.Finding("F-missing"); ok {
		t.Fatal("missing finding is retrievable")
	}
	if _, ok := c.Lookup("ghost", "ghost", "ghost"); ok {
		t.Fatal("lookup of an unknown source succeeded")
	}
	if _, ok := c.RuleBucket("ghost"); ok {
		t.Fatal("unknown rule bucket is visible")
	}
	if _, err := c.Close(""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty close error = %v, want ErrInvalidInput", err)
	}
	if _, err := c.Close("F-missing"); !errors.Is(err, impl.ErrFindingMissing) {
		t.Fatalf("missing close error = %v, want ErrFindingMissing", err)
	}
	if _, err := c.Reopen("F-missing"); !errors.Is(err, impl.ErrFindingMissing) {
		t.Fatalf("missing reopen error = %v, want ErrFindingMissing", err)
	}
	if _, err := c.DropRule(""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty rule drop error = %v, want ErrInvalidInput", err)
	}
	if _, err := c.DropRule("ghost"); !errors.Is(err, impl.ErrFindingMissing) {
		t.Fatalf("unknown rule drop error = %v, want ErrFindingMissing", err)
	}
	if open, closed := c.OpenCount(), c.ClosedCount(); open != 0 || closed != 0 {
		t.Fatalf("open/closed = %d/%d, want 0/0 after rejected operations", open, closed)
	}
}

func TestFindingQuotaStopsExtraFindings(t *testing.T) {
	cfg := testScanConfig()
	cfg.MaxFindings = 3
	c := impl.NewScanFindingCache(cfg)
	for i := 0; i < 3; i++ {
		ingestFinding(t, c, "rule-a", fmt.Sprintf("res-%d", i), "line-1", "high", "aa")
	}
	if open := c.OpenCount(); open != 3 {
		t.Fatalf("open count = %d, want 3", open)
	}
	_, err := c.Ingest(impl.FindingInput{
		Rule: "rule-a", Resource: "res-9", Location: "line-1", Severity: "high", Evidence: []byte("aa"),
	})
	if !errors.Is(err, impl.ErrFindingQuota) {
		t.Fatalf("over-quota ingest error = %v, want ErrFindingQuota", err)
	}
	if ids := c.FindingIDs(); len(ids) != 3 {
		t.Fatalf("finding ids = %v, want three entries", ids)
	}
	stats := c.Stats()
	if stats.Findings != 3 || stats.Created != 3 || stats.Bytes != 6 {
		t.Fatalf("stats = %+v, want three findings with six bytes", stats)
	}
}

func TestByteBudgetStopsExtraEvidence(t *testing.T) {
	cfg := testScanConfig()
	cfg.ByteBudget = 100
	c := impl.NewScanFindingCache(cfg)
	first := ingestFinding(t, c, "sqli", "orders-db", "line-1", "high", strings.Repeat("a", 40))
	if bytes := c.Bytes(); bytes != 40 {
		t.Fatalf("retained bytes = %d, want 40", bytes)
	}
	ingestFinding(t, c, "xss", "portal", "form-1", "medium", strings.Repeat("b", 40))
	if bytes := c.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes = %d, want 80", bytes)
	}
	_, err := c.Ingest(impl.FindingInput{
		Rule: "csrf", Resource: "admin", Location: "body-1", Severity: "low", Evidence: []byte(strings.Repeat("c", 40)),
	})
	if !errors.Is(err, impl.ErrEvidenceBudget) {
		t.Fatalf("over-budget ingest error = %v, want ErrEvidenceBudget", err)
	}
	if bytes := c.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after rejection = %d, want 80", bytes)
	}
	if open := c.OpenCount(); open != 2 {
		t.Fatalf("open count = %d, want 2", open)
	}
	repeat := ingestFinding(t, c, "sqli", "orders-db", "line-1", "high", strings.Repeat("z", 40))
	if !repeat.Duplicate || repeat.Hits != 2 || repeat.FindingID != first.FindingID {
		t.Fatalf("repeat receipt = %+v, want a duplicate of the first finding", repeat)
	}
	if bytes := c.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after repeat = %d, want 80", bytes)
	}
	stats := c.Stats()
	if stats.Duplicates != 1 || stats.Findings != 2 || stats.Bytes != 80 {
		t.Fatalf("stats = %+v, want two findings, one duplicate and eighty bytes", stats)
	}
}

func TestSnapshotRoundTripKeepsFindings(t *testing.T) {
	c := impl.NewScanFindingCache(testScanConfig())
	a := ingestFinding(t, c, "sqli", "orders-db", "line-1", "high", "aaaa")
	b := ingestFinding(t, c, "xss", "portal", "form-1", "medium", "bb")
	if _, err := c.Close(b.FindingID); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	broken := impl.NewScanFindingCache(testScanConfig())
	if err := broken.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrCorruptSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrCorruptSnapshot", err)
	}
	if ids := broken.FindingIDs(); len(ids) != 0 {
		t.Fatalf("finding ids after rejected snapshot = %v, want none", ids)
	}
	next := impl.NewScanFindingCache(testScanConfig())
	if err := next.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if generation := next.Generation(); generation != 2 {
		t.Fatalf("generation after restore = %d, want 2", generation)
	}
	if cfg := next.Config(); cfg.MaxFindings != 16 || cfg.RetainClosed != 4 {
		t.Fatalf("config after restore = %+v, want the snapshot bounds", cfg)
	}
	if open, closed := next.OpenCount(), next.ClosedCount(); open != 1 || closed != 1 {
		t.Fatalf("open/closed after restore = %d/%d, want 1/1", open, closed)
	}
	if bytes := next.Bytes(); bytes != 6 {
		t.Fatalf("retained bytes after restore = %d, want 6", bytes)
	}
	if rules := next.Rules(); len(rules) != 2 {
		t.Fatalf("rules after restore = %v, want two entries", rules)
	}
	open, ok := next.Finding(a.FindingID)
	if !ok || open.Rule != "sqli" || open.Status != impl.StatusOpen || open.Hits != 1 {
		t.Fatalf("restored open finding = %+v/%v, want sqli/open", open, ok)
	}
	closed, ok := next.Finding(b.FindingID)
	if !ok || closed.Rule != "xss" || closed.Status != impl.StatusClosed {
		t.Fatalf("restored closed finding = %+v/%v, want xss/closed", closed, ok)
	}
	if _, err := next.Close(a.FindingID); err != nil {
		t.Fatalf("Close after restore failed: %v", err)
	}
	repeat := ingestFinding(t, next, "sqli", "orders-db", "line-1", "high", "zz")
	if !repeat.Duplicate || repeat.FindingID != a.FindingID || repeat.Hits != 2 {
		t.Fatalf("repeat after restore = %+v, want the restored finding with two hits", repeat)
	}
	if bytes := next.Bytes(); bytes != 6 {
		t.Fatalf("retained bytes after resume = %d, want 6", bytes)
	}
}

func TestConcurrentIngestDistinctSources(t *testing.T) {
	c := impl.NewScanFindingCache(testScanConfig())
	const workers = 8
	receipts := make([]impl.Receipt, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			receipts[idx], errs[idx] = c.Ingest(impl.FindingInput{
				Rule:     "concurrent-rule",
				Resource: fmt.Sprintf("host-%02d", idx),
				Location: "port-443",
				Severity: "high",
				Evidence: []byte("probe"),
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
	if open := c.OpenCount(); open != workers {
		t.Fatalf("open count = %d, want %d", open, workers)
	}
	bucket, ok := c.RuleBucket("concurrent-rule")
	if !ok || bucket.Findings != workers || bucket.Open != workers || bucket.Bytes != 5*workers {
		t.Fatalf("rule bucket = %+v/%v, want %d open sources with %d bytes", bucket, ok, workers, 5*workers)
	}
	stats := c.Stats()
	if stats.Ingested != workers || stats.Created != workers || stats.Duplicates != 0 || stats.Findings != workers {
		t.Fatalf("stats = %+v, want %d independently created findings", stats, workers)
	}
}
