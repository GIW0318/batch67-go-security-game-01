package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	impl "gsb/batch67-go-safety-auth-01"
)

type Config struct {
	Total             int    `json:"total"`
	Accounts          int    `json:"accounts"`
	Workers           int    `json:"workers"`
	Group             string `json:"group"`
	Prime             string `json:"prime,omitempty"`
	Generator         string `json:"generator,omitempty"`
	ModulusBits       int    `json:"modulusBits"`
	MaxHandshakes     int    `json:"maxHandshakes"`
	MaxPending        int    `json:"maxPending"`
	RatePerAccount    int    `json:"ratePerAccount"`
	ReportPath        string `json:"reportPath,omitempty"`
	CPUProfilePath    string `json:"cpuProfilePath,omitempty"`
	MemoryProfilePath string `json:"memoryProfilePath,omitempty"`
	TracePath         string `json:"tracePath,omitempty"`
	Seed              int64  `json:"seed"`
	Cleanup           bool   `json:"cleanup"`
}

type MemoryReport struct {
	Samples        int     `json:"samples"`
	RSSMaxMB       float64 `json:"rssMaxMb"`
	HeapAllocMaxMB float64 `json:"heapAllocMaxMb"`
	HeapSysMaxMB   float64 `json:"heapSysMaxMb"`
}

type Criteria struct {
	ZeroKeyMismatch     bool     `json:"zeroKeyMismatch"`
	ZeroStaleAccepted   bool     `json:"zeroStaleAccepted"`
	ZeroFalseReject     bool     `json:"zeroFalseReject"`
	ZeroUnexpected      bool     `json:"zeroUnexpected"`
	P99Under50Ms        bool     `json:"p99Under50Ms"`
	RateAtMost120PerMin bool     `json:"rateAtMost120PerMinute"`
	MemoryUnder256MB    bool     `json:"memoryUnder256Mb"`
	Pass                bool     `json:"pass"`
	Failures            []string `json:"failures"`
}

type Report struct {
	GeneratedAt time.Time                 `json:"generatedAt"`
	DurationMs  float64                   `json:"durationMs"`
	Config      Config                    `json:"config"`
	ServerStats impl.SrpStats             `json:"serverStats"`
	Counts      map[string]int64          `json:"counts"`
	Latency     latencySummary            `json:"latency"`
	Stages      map[string]latencySummary `json:"stages"`
	Rate        rateSummary               `json:"rate"`
	Memory      MemoryReport              `json:"memory"`
	Criteria    Criteria                  `json:"criteria"`
}

func writeReport(path string, report *Report) error {
	if path == "" {
		return nil
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return err
	}
	return nil
}

func printReport(report *Report) {
	fmt.Println("=== SRP mixed-load report ===")
	fmt.Printf("duration=%.1fms total_jobs=%d successful_logins=%d\n", report.DurationMs, report.Config.Total, report.Counts["successfulLogins"])
	fmt.Printf("counts: %+v\n", report.Counts)
	fmt.Printf("latency ms: mean=%.3f p50=%.3f p95=%.3f p99=%.3f p999=%.3f max=%.3f n=%d\n",
		report.Latency.MeanMs, report.Latency.P50Ms, report.Latency.P95Ms, report.Latency.P99Ms,
		report.Latency.P999Ms, report.Latency.MaxMs, report.Latency.Count)
	for name, stage := range report.Stages {
		fmt.Printf("stage %-14s p50=%.3f p95=%.3f p99=%.3f max=%.3f n=%d\n",
			name, stage.P50Ms, stage.P95Ms, stage.P99Ms, stage.MaxMs, stage.Count)
	}
	fmt.Printf("rate: begins=%d accounts=%d max_sliding_60s=%d account=%s over120=%v\n",
		report.Rate.BeginCalls, report.Rate.Accounts, report.Rate.MaxSliding60sPerAcct,
		report.Rate.MaxSlidingAccount, report.Rate.AccountsOver120In60s)
	fmt.Printf("memory MB: rss_max=%.1f heap_alloc_max=%.1f heap_sys_max=%.1f samples=%d\n",
		report.Memory.RSSMaxMB, report.Memory.HeapAllocMaxMB, report.Memory.HeapSysMaxMB, report.Memory.Samples)
	fmt.Printf("server stats: %+v\n", report.ServerStats)
	fmt.Printf("criteria pass=%v failures=%v\n", report.Criteria.Pass, report.Criteria.Failures)
	if report.Config.ReportPath != "" {
		fmt.Printf("report written: %s\n", report.Config.ReportPath)
	}
}
