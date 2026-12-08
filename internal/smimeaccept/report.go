package smimeaccept

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// RenderText renders the human-readable acceptance summary.
func RenderText(report *Report) string {
	var builder strings.Builder
	builder.WriteString("================ S/MIME coverage/time acceptance ================\n")
	fmt.Fprintf(&builder, "seed=%d samples=%d falseVerified=%d unexpectedErrors=%d scanViolations=%d pass=%t duration=%s\n",
		report.Seed, report.Total, report.FalseVerified, report.UnexpectedErrors, report.ScanViolations, report.Pass, report.Duration)
	for _, category := range report.Categories {
		fmt.Fprintf(&builder, "  %-42s samples=%5d false=%d maxParts=%d maxBytes=%d errors=%v\n",
			category.Name, category.Samples, category.FalseVerified, category.MaxParts, category.MaxPartBytes, category.ExpectedErrors)
	}
	positive := report.PositiveControls
	fmt.Fprintf(&builder, "positive controls: historicalRevoked=%d/%d currentValid=%d/%d renewed=%d/%d unexpected=%d\n",
		positive.HistoricalRevokedAccepted, positive.HistoricalRevokedSamples,
		positive.CurrentValidAccepted, positive.CurrentValidSamples,
		positive.RenewedCurrentAccepted, positive.RenewedCurrentSamples,
		positive.UnexpectedRejections)
	cache := report.Cache
	fmt.Fprintf(&builder, "cache budget: parts=%d maxBytes=%d calls=%d hits=%d avg=%s total=%s error=%q\n",
		cache.PartsScanned, cache.MaxPartBytes, cache.CacheCalls, cache.CacheHits, cache.AverageLatency, cache.TotalLatency, cache.Error)
	concurrency := report.Concurrency
	fmt.Fprintf(&builder, "concurrency: workers=%d calls=%d failures=%d duration=%s cacheEntries=%d generation=%d\n",
		concurrency.Workers, concurrency.Calls, concurrency.Failures, concurrency.Duration, concurrency.CacheEntries, concurrency.Generation)
	builder.WriteString("==============================================================\n")
	return builder.String()
}

// WriteReports writes JSON and text evidence atomically enough for CLI use.
func WriteReports(report *Report, jsonPath, textPath string) error {
	if err := os.MkdirAll(filepath.Dir(jsonPath), 0o755); err != nil {
		return err
	}
	jsonData, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(jsonPath, jsonData, 0o644); err != nil {
		return err
	}
	if textPath != "" {
		if err := os.WriteFile(textPath, []byte(RenderText(report)), 0o644); err != nil {
			return err
		}
	}
	return nil
}
