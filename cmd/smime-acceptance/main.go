package main

import (
	"flag"
	"fmt"
	"os"

	"gsb/batch67-go-safety-auth-08/internal/smimeaccept"
)

func main() {
	samples := flag.Int("samples", 20000, "number of adversarial samples; 20000 uses the required family split")
	reportPath := flag.String("report", "artifacts/our-acceptance-20k-report.json", "JSON report output path")
	textPath := flag.String("text", "artifacts/our-acceptance-20k-report.txt", "text report output path")
	cacheCalls := flag.Int("cache-calls", 20000, "cache hit calls after the boundary miss")
	workers := flag.Int("workers", 64, "concurrency probe workers")
	concurrencyCalls := flag.Int("concurrency-calls", 12800, "concurrency probe calls")
	flag.Parse()

	report, err := smimeaccept.Run(smimeaccept.Options{
		TotalSamples:       *samples,
		CacheCalls:         *cacheCalls,
		ConcurrencyWorkers: *workers,
		ConcurrencyCalls:   *concurrencyCalls,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "acceptance run failed: %v\n", err)
		os.Exit(1)
	}
	if err := smimeaccept.WriteReports(report, *reportPath, *textPath); err != nil {
		fmt.Fprintf(os.Stderr, "write reports failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Print(smimeaccept.RenderText(report))
	fmt.Printf("wrote %s and %s\n", *reportPath, *textPath)
	if !report.Pass {
		os.Exit(2)
	}
}
