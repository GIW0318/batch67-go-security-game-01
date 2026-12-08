package smimeaccept

import "testing"

func TestAcceptanceMatrixMeetsRequiredThresholds(t *testing.T) {
	report, err := Run(Options{
		TotalSamples:         20000,
		CacheCalls:           20000,
		ConcurrencyWorkers:   64,
		ConcurrencyCalls:     12800,
		IncludeTraceExamples: true,
	})
	if err != nil {
		t.Fatalf("Run acceptance matrix: %v", err)
	}
	if !report.Pass {
		t.Fatalf("acceptance thresholds failed:\n%s", RenderText(report))
	}
	if report.Total != 20000 || report.FalseVerified != 0 || report.UnexpectedErrors != 0 || report.ScanViolations != 0 {
		t.Fatalf("matrix counts = total=%d false=%d unexpected=%d scan=%d",
			report.Total, report.FalseVerified, report.UnexpectedErrors, report.ScanViolations)
	}
	if report.Cache.PartsScanned > 256 || report.Cache.MaxPartBytes > 1<<20 {
		t.Fatalf("scan budget = parts=%d bytes=%d", report.Cache.PartsScanned, report.Cache.MaxPartBytes)
	}
	if report.Cache.CacheHits != report.Cache.CacheCalls || report.Cache.AverageLatency > 5_000_000 {
		t.Fatalf("cache budget = calls=%d hits=%d avg=%s",
			report.Cache.CacheCalls, report.Cache.CacheHits, report.Cache.AverageLatency)
	}
	if report.Concurrency.Failures != 0 || report.Concurrency.Calls != 12800 {
		t.Fatalf("concurrency = %+v", report.Concurrency)
	}
	if report.PositiveControls.UnexpectedRejections != 0 {
		t.Fatalf("positive controls had %d unexpected rejections", report.PositiveControls.UnexpectedRejections)
	}
}
