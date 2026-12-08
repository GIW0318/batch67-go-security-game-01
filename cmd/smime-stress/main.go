package main

import (
	"flag"
	"fmt"
	"os"

	"gsb/batch67-go-safety-auth-08/internal/smimeaccept"
)

func main() {
	workers := flag.Int("workers", 256, "worker goroutines")
	iterations := flag.Int("iterations", 2000, "Verify calls per worker")
	messages := flag.Int("messages", 64, "registered rotating messages")
	refreshGenerations := flag.Int("refresh-generations", 500, "final status generation and refresh count target")
	flag.Parse()

	report, err := smimeaccept.RunStress(smimeaccept.StressOptions{
		Workers:             *workers,
		IterationsPerWorker: *iterations,
		Messages:            *messages,
		RefreshGenerations:  *refreshGenerations,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "stress failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("stress workers=%d iterationsPerWorker=%d calls=%d warmCalls=%d failures=%d elapsed=%s goroutines=%d stats=%+v refreshCalls=%d refreshFailures=%d generation=%d\n",
		report.Workers, report.IterationsPerWorker, report.Calls, report.WarmCalls, report.Failures,
		report.Elapsed, report.GoroutinesAfter, report.Stats, report.RefreshCalls, report.RefreshFailures, report.Stats.Generation)
	if report.Failures != 0 || report.RefreshFailures != 0 || report.Stats.Cached != report.Messages {
		os.Exit(2)
	}
}
