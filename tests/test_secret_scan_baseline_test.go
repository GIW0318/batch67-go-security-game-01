package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-secret-scan-baseline"
)

func testBaselineConfig() impl.Config {
	return impl.Config{
		MaxFindings:    16,
		MaxBaselined:   4,
		MaxSecretBytes: 64,
		ByteBudget:     4096,
		BatchLimit:     8,
	}
}

func recordFinding(t *testing.T, b *impl.SecretScanBaseline, detector, location, digest, severity, material string) impl.Receipt {
	t.Helper()
	receipt, err := b.Record(impl.FindingInput{
		Detector: detector,
		Location: location,
		Digest:   digest,
		Severity: severity,
		Material: []byte(material),
	})
	if err != nil {
		t.Fatalf("Record(%s/%s) failed: %v", detector, location, err)
	}
	return receipt
}

func baselineFinding(t *testing.T, b *impl.SecretScanBaseline, findingID string) impl.BaselineResult {
	t.Helper()
	result, err := b.Baseline(findingID)
	if err != nil {
		t.Fatalf("Baseline(%s) failed: %v", findingID, err)
	}
	return result
}

func TestNewBaselineStartsEmptyAndRejectsUnknownBaseline(t *testing.T) {
	b := impl.NewSecretScanBaseline(testBaselineConfig())
	cfg := b.Config()
	if cfg.MaxFindings != 16 || cfg.MaxBaselined != 4 || cfg.MaxSecretBytes != 64 || cfg.BatchLimit != 8 {
		t.Fatalf("config = %+v, want the configured bounds", cfg)
	}
	if budget, limit := b.Budget(), b.BaselineLimit(); budget != 4096 || limit != 4 {
		t.Fatalf("budget/baseline limit = %d/%d, want 4096/4", budget, limit)
	}
	if generation := b.Generation(); generation != 1 {
		t.Fatalf("generation = %d, want 1", generation)
	}
	if ids := b.FindingIDs(); len(ids) != 0 {
		t.Fatalf("findings = %v, want none", ids)
	}
	if detectors := b.Detectors(); len(detectors) != 0 {
		t.Fatalf("detectors = %v, want none", detectors)
	}
	if baselined, pending := b.BaselinedCount(), b.PendingCount(); baselined != 0 || pending != 0 {
		t.Fatalf("baselined/pending = %d/%d, want 0/0", baselined, pending)
	}
	if stats := b.Stats(); stats.Findings != 0 || stats.Recorded != 0 || stats.Bytes != 0 {
		t.Fatalf("stats = %+v, want zero activity", stats)
	}
	if _, ok := b.Finding("fnd-absent"); ok {
		t.Fatal("absent finding is tracked")
	}
	if _, err := b.Baseline("fnd-absent"); !errors.Is(err, impl.ErrFindingMissing) {
		t.Fatalf("baseline of an absent finding error = %v, want ErrFindingMissing", err)
	}
}

func TestConfigureRejectsNonPositiveBounds(t *testing.T) {
	b := impl.NewSecretScanBaseline(testBaselineConfig())
	zeroFindings := testBaselineConfig()
	zeroFindings.MaxFindings = 0
	if err := b.Configure(zeroFindings); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero findings error = %v, want ErrInvalidInput", err)
	}
	zeroBaselined := testBaselineConfig()
	zeroBaselined.MaxBaselined = 0
	if err := b.Configure(zeroBaselined); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero baseline limit error = %v, want ErrInvalidInput", err)
	}
	zeroSecret := testBaselineConfig()
	zeroSecret.MaxSecretBytes = 0
	if err := b.Configure(zeroSecret); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero secret limit error = %v, want ErrInvalidInput", err)
	}
	zeroBudget := testBaselineConfig()
	zeroBudget.ByteBudget = 0
	if err := b.Configure(zeroBudget); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	zeroBatch := testBaselineConfig()
	zeroBatch.BatchLimit = 0
	if err := b.Configure(zeroBatch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero batch limit error = %v, want ErrInvalidInput", err)
	}
	if cfg := b.Config(); cfg.MaxFindings != 16 || cfg.MaxBaselined != 4 || cfg.ByteBudget != 4096 {
		t.Fatalf("config after rejected updates = %+v, want the original bounds", cfg)
	}
	good := testBaselineConfig()
	good.MaxFindings = 32
	good.MaxBaselined = 8
	good.ByteBudget = 8192
	if err := b.Configure(good); err != nil {
		t.Fatalf("Configure(good) failed: %v", err)
	}
	if cfg := b.Config(); cfg.MaxFindings != 32 || cfg.MaxBaselined != 8 {
		t.Fatalf("config after accepted update = %+v, want 32 findings and 8 baselined", cfg)
	}
	if budget, limit := b.Budget(), b.BaselineLimit(); budget != 8192 || limit != 8 {
		t.Fatalf("budget/baseline limit after accepted update = %d/%d, want 8192/8", budget, limit)
	}
}

func TestSetBudgetAndBaselineLimitValidateBounds(t *testing.T) {
	b := impl.NewSecretScanBaseline(testBaselineConfig())
	if err := b.SetBudget(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if err := b.SetBudget(-6); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("negative budget error = %v, want ErrInvalidInput", err)
	}
	if err := b.SetBudget(2048); err != nil {
		t.Fatalf("SetBudget(2048) failed: %v", err)
	}
	if budget := b.Budget(); budget != 2048 {
		t.Fatalf("budget = %d, want 2048", budget)
	}
	if err := b.SetBaselineLimit(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero baseline limit error = %v, want ErrInvalidInput", err)
	}
	if err := b.SetBaselineLimit(-2); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("negative baseline limit error = %v, want ErrInvalidInput", err)
	}
	if err := b.SetBaselineLimit(6); err != nil {
		t.Fatalf("SetBaselineLimit(6) failed: %v", err)
	}
	if limit := b.BaselineLimit(); limit != 6 {
		t.Fatalf("baseline limit = %d, want 6", limit)
	}
	if stats := b.Stats(); stats.Bytes != 0 || stats.Findings != 0 {
		t.Fatalf("stats = %+v, want no finding activity", stats)
	}
}

func TestRecordIndexesFinding(t *testing.T) {
	b := impl.NewSecretScanBaseline(testBaselineConfig())
	receipt := recordFinding(t, b, "aws-key", "config/app.env", "sha256:aaa", "high", "secret-abc")
	if receipt.FindingID == "" {
		t.Fatal("receipt carried no finding identifier")
	}
	if receipt.Duplicate || receipt.Status != impl.StatusPending || receipt.Hits != 1 || receipt.Findings != 1 || receipt.Bytes != 10 {
		t.Fatalf("receipt = %+v, want one pending ten-byte finding", receipt)
	}
	finding, ok := b.Finding(receipt.FindingID)
	if !ok {
		t.Fatal("recorded finding is not retrievable")
	}
	if finding.Detector != "aws-key" || finding.Location != "config/app.env" || finding.Digest != "sha256:aaa" {
		t.Fatalf("finding source = %+v, want aws-key/config/app.env/sha256:aaa", finding)
	}
	if finding.Severity != "high" || finding.Status != impl.StatusPending || finding.Hits != 1 || finding.Bytes != 10 || finding.Baselined {
		t.Fatalf("finding = %+v, want high/pending/one hit/ten bytes and not baselined", finding)
	}
	if ids := b.FindingIDs(); len(ids) != 1 || ids[0] != receipt.FindingID {
		t.Fatalf("finding ids = %v, want exactly %q", ids, receipt.FindingID)
	}
	if detectors := b.Detectors(); len(detectors) != 1 || detectors[0] != "aws-key" {
		t.Fatalf("detectors = %v, want [aws-key]", detectors)
	}
	bucket, ok := b.DetectorBucket("aws-key")
	if !ok || bucket.Findings != 1 || bucket.Baselined != 0 || bucket.Pending != 1 || bucket.Bytes != 10 {
		t.Fatalf("detector bucket = %+v/%v, want one pending finding with ten bytes", bucket, ok)
	}
	if count := b.SeverityCount("high"); count != 1 {
		t.Fatalf("high severity count = %d, want 1", count)
	}
	if baselined, pending := b.BaselinedCount(), b.PendingCount(); baselined != 0 || pending != 1 {
		t.Fatalf("baselined/pending = %d/%d, want 0/1", baselined, pending)
	}
	if bytes := b.Bytes(); bytes != 10 {
		t.Fatalf("retained bytes = %d, want 10", bytes)
	}
	stats := b.Stats()
	if stats.Findings != 1 || stats.Recorded != 1 || stats.Created != 1 || stats.Duplicates != 0 || stats.Bytes != 10 {
		t.Fatalf("stats = %+v, want one created finding with ten bytes", stats)
	}
}

func TestRecordBatchCreatesDistinctFindings(t *testing.T) {
	b := impl.NewSecretScanBaseline(testBaselineConfig())
	result, err := b.RecordBatch([]impl.FindingInput{
		{Detector: "aws-key", Location: "config/app.env", Digest: "sha256:a", Severity: "high", Material: []byte("aaaa")},
		{Detector: "aws-key", Location: "config/db.env", Digest: "sha256:b", Severity: "medium", Material: []byte("bb")},
		{Detector: "ssh-key", Location: "home/deploy/id_rsa", Digest: "sha256:c", Severity: "low", Material: []byte("c")},
	})
	if err != nil {
		t.Fatalf("RecordBatch failed: %v", err)
	}
	if result.Submitted != 3 || result.Created != 3 || result.Duplicates != 0 || result.Rejected != 0 {
		t.Fatalf("batch result = %+v, want three created findings", result)
	}
	if result.Findings != 3 || len(result.Receipts) != 3 {
		t.Fatalf("batch result = %+v, want three receipts for three findings", result)
	}
	if ids := b.FindingIDs(); len(ids) != 3 {
		t.Fatalf("finding ids = %v, want three entries", ids)
	}
	if detectors := b.Detectors(); len(detectors) != 2 || detectors[0] != "aws-key" || detectors[1] != "ssh-key" {
		t.Fatalf("detectors = %v, want [aws-key ssh-key]", detectors)
	}
	bucket, ok := b.DetectorBucket("aws-key")
	if !ok || bucket.Findings != 2 || bucket.Baselined != 0 || bucket.Pending != 2 || bucket.Bytes != 6 {
		t.Fatalf("detector bucket = %+v/%v, want two pending findings with six bytes", bucket, ok)
	}
	if count := b.SeverityCount("medium"); count != 1 {
		t.Fatalf("medium severity count = %d, want 1", count)
	}
	if pending := b.PendingCount(); pending != 3 {
		t.Fatalf("pending count = %d, want 3", pending)
	}
	stats := b.Stats()
	if stats.Batches != 1 || stats.Created != 3 || stats.Recorded != 3 || stats.Detectors != 2 {
		t.Fatalf("stats = %+v, want one batch with three created findings", stats)
	}
}

func TestLookupFoldsRepeatFinding(t *testing.T) {
	b := impl.NewSecretScanBaseline(testBaselineConfig())
	first := recordFinding(t, b, "aws-key", "config/app.env", "sha256:aaa", "high", "aaaaa")
	second := recordFinding(t, b, "aws-key", "config/app.env", "sha256:aaa", "critical", "bbbbbbb")
	if second.FindingID != first.FindingID {
		t.Fatalf("repeat finding produced %q, want the tracked %q", second.FindingID, first.FindingID)
	}
	if !second.Duplicate || second.Hits != 2 || second.Bytes != 5 || second.Status != impl.StatusPending {
		t.Fatalf("repeat receipt = %+v, want a duplicate with two hits and five bytes", second)
	}
	finding, ok := b.Lookup("aws-key", "config/app.env", "sha256:aaa")
	if !ok {
		t.Fatal("lookup by detector, location and digest found nothing")
	}
	if finding.ID != first.FindingID || finding.Severity != "high" || finding.Hits != 2 || finding.Bytes != 5 {
		t.Fatalf("folded finding = %+v, want the first severity kept with two hits", finding)
	}
	if ids := b.FindingIDs(); len(ids) != 1 {
		t.Fatalf("finding ids = %v, want one entry after dedup", ids)
	}
	if bytes := b.Bytes(); bytes != 5 {
		t.Fatalf("retained bytes = %d, want 5", bytes)
	}
	stats := b.Stats()
	if stats.Recorded != 2 || stats.Created != 1 || stats.Duplicates != 1 || stats.Findings != 1 {
		t.Fatalf("stats = %+v, want two recordings folded into one finding", stats)
	}
}

func TestBaselineAndUnbaselineLifecycle(t *testing.T) {
	b := impl.NewSecretScanBaseline(testBaselineConfig())
	receipt := recordFinding(t, b, "aws-key", "config/app.env", "sha256:aaa", "high", "secret")
	baselined := baselineFinding(t, b, receipt.FindingID)
	if !baselined.Baselined || baselined.Status != impl.StatusBaselined || baselined.Hits != 1 || baselined.BaselinedCount != 1 {
		t.Fatalf("baseline = %+v, want a baselined finding with one hit", baselined)
	}
	if baselined, pending := b.BaselinedCount(), b.PendingCount(); baselined != 1 || pending != 0 {
		t.Fatalf("baselined/pending = %d/%d, want 1/0", baselined, pending)
	}
	finding, ok := b.Finding(receipt.FindingID)
	if !ok || finding.Status != impl.StatusBaselined || !finding.Baselined {
		t.Fatalf("finding after baseline = %+v/%v, want it baselined", finding, ok)
	}
	unbaselined, err := b.Unbaseline(receipt.FindingID)
	if err != nil {
		t.Fatalf("Unbaseline failed: %v", err)
	}
	if unbaselined.Baselined || unbaselined.Status != impl.StatusPending || unbaselined.BaselinedCount != 0 {
		t.Fatalf("unbaseline = %+v, want a pending finding with no baselined entries", unbaselined)
	}
	if baselined, pending := b.BaselinedCount(), b.PendingCount(); baselined != 0 || pending != 1 {
		t.Fatalf("baselined/pending = %d/%d, want 0/1", baselined, pending)
	}
	stats := b.Stats()
	if stats.Baselined != 1 || stats.Unbaselined != 1 {
		t.Fatalf("stats = %+v, want one baseline and one unbaseline", stats)
	}
}

func TestRecordRejectsIncompleteFinding(t *testing.T) {
	b := impl.NewSecretScanBaseline(testBaselineConfig())
	inputs := []impl.FindingInput{
		{Detector: "", Location: "config/app.env", Digest: "sha256:a", Severity: "high", Material: []byte("x")},
		{Detector: "aws-key", Location: "", Digest: "sha256:a", Severity: "high", Material: []byte("x")},
		{Detector: "aws-key", Location: "config/app.env", Digest: "", Severity: "high", Material: []byte("x")},
		{Detector: "aws-key", Location: "config/app.env", Digest: "sha256:a", Severity: "", Material: []byte("x")},
		{Detector: "aws-key", Location: "config/app.env", Digest: "sha256:a", Severity: "high", Material: nil},
	}
	for _, input := range inputs {
		if _, err := b.Record(input); !errors.Is(err, impl.ErrInvalidInput) {
			t.Fatalf("incomplete finding %+v error = %v, want ErrInvalidInput", input, err)
		}
	}
	if ids := b.FindingIDs(); len(ids) != 0 {
		t.Fatalf("finding ids = %v, want none after rejected findings", ids)
	}
	if stats := b.Stats(); stats.Recorded != 0 || stats.Findings != 0 || stats.Bytes != 0 {
		t.Fatalf("stats = %+v, want no activity after rejected findings", stats)
	}
}

func TestRecordRejectsOversizedMaterialAndBatch(t *testing.T) {
	b := impl.NewSecretScanBaseline(testBaselineConfig())
	oversized := make([]byte, 65)
	if _, err := b.Record(impl.FindingInput{
		Detector: "aws-key", Location: "config/app.env", Digest: "sha256:a", Severity: "high", Material: oversized,
	}); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized material error = %v, want ErrInvalidInput", err)
	}
	if bytes := b.Bytes(); bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0 after oversized material", bytes)
	}
	batch := make([]impl.FindingInput, 9)
	for i := range batch {
		batch[i] = impl.FindingInput{
			Detector: "aws-key",
			Location: fmt.Sprintf("config/file-%02d.env", i),
			Digest:   "sha256:a",
			Severity: "high",
			Material: []byte("x"),
		}
	}
	if _, err := b.RecordBatch(batch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized batch error = %v, want ErrInvalidInput", err)
	}
	if stats := b.Stats(); stats.Batches != 0 || stats.Recorded != 0 {
		t.Fatalf("stats = %+v, want no batch activity after rejection", stats)
	}
	exact := make([]byte, 64)
	receipt, err := b.Record(impl.FindingInput{
		Detector: "aws-key", Location: "config/app.env", Digest: "sha256:a", Severity: "high", Material: exact,
	})
	if err != nil {
		t.Fatalf("Record with exactly the material limit failed: %v", err)
	}
	if receipt.Bytes != 64 || b.Bytes() != 64 {
		t.Fatalf("receipt/bytes = %d/%d, want 64/64", receipt.Bytes, b.Bytes())
	}
}

func TestUnknownFindingOperationsRejected(t *testing.T) {
	b := impl.NewSecretScanBaseline(testBaselineConfig())
	if _, err := b.Baseline(""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty baseline error = %v, want ErrInvalidInput", err)
	}
	if _, err := b.Unbaseline(""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty unbaseline error = %v, want ErrInvalidInput", err)
	}
	if _, err := b.Baseline("fnd-missing"); !errors.Is(err, impl.ErrFindingMissing) {
		t.Fatalf("missing baseline error = %v, want ErrFindingMissing", err)
	}
	if _, err := b.Unbaseline("fnd-missing"); !errors.Is(err, impl.ErrFindingMissing) {
		t.Fatalf("missing unbaseline error = %v, want ErrFindingMissing", err)
	}
	receipt := recordFinding(t, b, "aws-key", "config/app.env", "sha256:a", "high", "x")
	if _, err := b.Unbaseline(receipt.FindingID); !errors.Is(err, impl.ErrNotBaselined) {
		t.Fatalf("unbaseline of a pending finding error = %v, want ErrNotBaselined", err)
	}
	if _, err := b.Baseline(receipt.FindingID); err != nil {
		t.Fatalf("Baseline failed: %v", err)
	}
	if _, err := b.Baseline(receipt.FindingID); !errors.Is(err, impl.ErrAlreadyBaselined) {
		t.Fatalf("second baseline error = %v, want ErrAlreadyBaselined", err)
	}
	if _, ok := b.Lookup("ghost", "ghost", "ghost"); ok {
		t.Fatal("lookup of an unknown finding succeeded")
	}
	if _, ok := b.DetectorBucket("ghost"); ok {
		t.Fatal("unknown detector bucket is visible")
	}
	if baselined, pending := b.BaselinedCount(), b.PendingCount(); baselined != 1 || pending != 0 {
		t.Fatalf("baselined/pending = %d/%d, want 1/0 after rejected operations", baselined, pending)
	}
}

func TestFindingQuotaStopsExtraFindings(t *testing.T) {
	cfg := testBaselineConfig()
	cfg.MaxFindings = 3
	b := impl.NewSecretScanBaseline(cfg)
	for i := 0; i < 3; i++ {
		recordFinding(t, b, "aws-key", fmt.Sprintf("config/file-%02d.env", i), fmt.Sprintf("sha256:%02d", i), "high", "aa")
	}
	if pending := b.PendingCount(); pending != 3 {
		t.Fatalf("pending count = %d, want 3", pending)
	}
	if _, err := b.Record(impl.FindingInput{
		Detector: "aws-key", Location: "config/overflow.env", Digest: "sha256:ff", Severity: "high", Material: []byte("aa"),
	}); !errors.Is(err, impl.ErrFindingQuota) {
		t.Fatalf("over-quota finding error = %v, want ErrFindingQuota", err)
	}
	if ids := b.FindingIDs(); len(ids) != 3 {
		t.Fatalf("finding ids = %v, want three entries", ids)
	}
	stats := b.Stats()
	if stats.Findings != 3 || stats.Created != 3 || stats.Bytes != 6 {
		t.Fatalf("stats = %+v, want three findings with six bytes", stats)
	}
}

func TestBaselineLimitStopsExtraBaselines(t *testing.T) {
	cfg := testBaselineConfig()
	cfg.MaxBaselined = 2
	b := impl.NewSecretScanBaseline(cfg)
	first := recordFinding(t, b, "aws-key", "config/a.env", "sha256:a", "high", "aa")
	second := recordFinding(t, b, "aws-key", "config/b.env", "sha256:b", "high", "bb")
	third := recordFinding(t, b, "aws-key", "config/c.env", "sha256:c", "high", "cc")
	baselineFinding(t, b, first.FindingID)
	baselineFinding(t, b, second.FindingID)
	if _, err := b.Baseline(third.FindingID); !errors.Is(err, impl.ErrBaselineLimit) {
		t.Fatalf("over-limit baseline error = %v, want ErrBaselineLimit", err)
	}
	if count := b.BaselinedCount(); count != 2 {
		t.Fatalf("baselined count = %d, want 2", count)
	}
	if _, err := b.Unbaseline(first.FindingID); err != nil {
		t.Fatalf("Unbaseline(first) failed: %v", err)
	}
	baselined := baselineFinding(t, b, third.FindingID)
	if !baselined.Baselined || baselined.BaselinedCount != 2 {
		t.Fatalf("baseline after unbaseline = %+v, want two baselined findings", baselined)
	}
	stats := b.Stats()
	if stats.Baselined != 3 || stats.Unbaselined != 1 {
		t.Fatalf("stats = %+v, want three baselines and one unbaseline", stats)
	}
}

func TestDetectorBucketTracksBaselineStates(t *testing.T) {
	b := impl.NewSecretScanBaseline(testBaselineConfig())
	first := recordFinding(t, b, "aws-key", "config/a.env", "sha256:a", "high", "aaa")
	recordFinding(t, b, "aws-key", "config/b.env", "sha256:b", "medium", "bb")
	recordFinding(t, b, "aws-key", "config/c.env", "sha256:c", "low", "c")
	bucket, ok := b.DetectorBucket("aws-key")
	if !ok || bucket.Findings != 3 || bucket.Baselined != 0 || bucket.Pending != 3 || bucket.Bytes != 6 {
		t.Fatalf("initial bucket = %+v/%v, want three pending findings with six bytes", bucket, ok)
	}
	baselineFinding(t, b, first.FindingID)
	bucket, ok = b.DetectorBucket("aws-key")
	if !ok || bucket.Findings != 3 || bucket.Baselined != 1 || bucket.Pending != 2 || bucket.Bytes != 6 {
		t.Fatalf("bucket after baseline = %+v/%v, want one baselined and two pending", bucket, ok)
	}
	if _, ok := b.Lookup("aws-key", "config/a.env", "sha256:a"); !ok {
		t.Fatal("finding is missing from lookup after baseline")
	}
	if _, err := b.Unbaseline(first.FindingID); err != nil {
		t.Fatalf("Unbaseline(first) failed: %v", err)
	}
	bucket, ok = b.DetectorBucket("aws-key")
	if !ok || bucket.Baselined != 0 || bucket.Pending != 3 {
		t.Fatalf("bucket after unbaseline = %+v/%v, want three pending findings", bucket, ok)
	}
}

func TestSnapshotRoundTripKeepsFindings(t *testing.T) {
	b := impl.NewSecretScanBaseline(testBaselineConfig())
	first := recordFinding(t, b, "aws-key", "config/a.env", "sha256:a", "high", "secret-abc")
	second := recordFinding(t, b, "aws-key", "config/b.env", "sha256:b", "medium", "xy")
	if _, err := b.Baseline(second.FindingID); err != nil {
		t.Fatalf("Baseline failed: %v", err)
	}
	mark, err := b.Checkpoint()
	if err != nil {
		t.Fatalf("Checkpoint failed: %v", err)
	}
	if mark.Generation != 2 || mark.Findings != 2 || mark.Detectors != 1 || mark.Baselined != 1 || mark.Bytes != 12 {
		t.Fatalf("checkpoint = %+v, want generation 2 with two findings and twelve bytes", mark)
	}
	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	broken := impl.NewSecretScanBaseline(testBaselineConfig())
	if err := broken.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrCorruptSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrCorruptSnapshot", err)
	}
	if ids := broken.FindingIDs(); len(ids) != 0 {
		t.Fatalf("finding ids after rejected snapshot = %v, want none", ids)
	}
	next := impl.NewSecretScanBaseline(testBaselineConfig())
	if err := next.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if generation := next.Generation(); generation != 2 {
		t.Fatalf("generation after restore = %d, want 2", generation)
	}
	if cfg := next.Config(); cfg.MaxFindings != 16 || cfg.MaxBaselined != 4 || cfg.ByteBudget != 4096 {
		t.Fatalf("config after restore = %+v, want the snapshot bounds", cfg)
	}
	if ids := next.FindingIDs(); len(ids) != 2 {
		t.Fatalf("finding ids after restore = %v, want two entries", ids)
	}
	if baselined, pending := next.BaselinedCount(), next.PendingCount(); baselined != 1 || pending != 1 {
		t.Fatalf("baselined/pending after restore = %d/%d, want 1/1", baselined, pending)
	}
	if bytes := next.Bytes(); bytes != 12 {
		t.Fatalf("retained bytes after restore = %d, want 12", bytes)
	}
	if detectors := next.Detectors(); len(detectors) != 1 || detectors[0] != "aws-key" {
		t.Fatalf("detectors after restore = %v, want [aws-key]", detectors)
	}
	baselined := baselineFinding(t, next, first.FindingID)
	if baselined.BaselinedCount != 2 {
		t.Fatalf("baseline after restore = %+v, want two baselined findings", baselined)
	}
	repeat := recordFinding(t, next, "aws-key", "config/b.env", "sha256:b", "low", "zz")
	if !repeat.Duplicate || repeat.FindingID != second.FindingID || repeat.Hits != 2 {
		t.Fatalf("repeat after restore = %+v, want the restored finding with two hits", repeat)
	}
	if bytes := next.Bytes(); bytes != 12 {
		t.Fatalf("retained bytes after resume = %d, want 12", bytes)
	}
	watermark, ok := next.Watermark()
	if !ok || watermark.Generation != 2 || watermark.Findings != 2 || watermark.Bytes != 12 {
		t.Fatalf("watermark after restore = %+v/%v, want the checkpoint marker", watermark, ok)
	}
}

func TestConcurrentRecordDistinctDetectors(t *testing.T) {
	b := impl.NewSecretScanBaseline(testBaselineConfig())
	const workers = 8
	receipts := make([]impl.Receipt, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			receipts[idx], errs[idx] = b.Record(impl.FindingInput{
				Detector: fmt.Sprintf("detector-%02d", idx),
				Location: "config/shared.env",
				Digest:   "sha256:shared",
				Severity: "high",
				Material: []byte("probe"),
			})
		}(i)
	}
	wg.Wait()
	seen := make(map[string]struct{}, workers)
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent recording %d failed: %v", i, err)
		}
		if receipts[i].Duplicate {
			t.Fatalf("receipt %d folded a distinct detector: %+v", i, receipts[i])
		}
		if receipts[i].Status != impl.StatusPending || receipts[i].Hits != 1 || receipts[i].Bytes != 5 {
			t.Fatalf("receipt %d = %+v, want a pending five-byte finding", i, receipts[i])
		}
		seen[receipts[i].FindingID] = struct{}{}
	}
	if len(seen) != workers {
		t.Fatalf("distinct findings = %d, want %d", len(seen), workers)
	}
	if pending := b.PendingCount(); pending != workers {
		t.Fatalf("pending count = %d, want %d", pending, workers)
	}
	if detectors := b.Detectors(); len(detectors) != workers {
		t.Fatalf("detectors = %v, want %d entries", detectors, workers)
	}
	stats := b.Stats()
	if stats.Recorded != workers || stats.Created != workers || stats.Duplicates != 0 || stats.Findings != workers {
		t.Fatalf("stats = %+v, want %d independently created findings", stats, workers)
	}
}
