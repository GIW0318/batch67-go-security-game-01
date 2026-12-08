package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"gsb/batch67-go-game-av-01/acceptance"
)

type jsonReport struct {
	Run             int           `json:"run"`
	Seed            int64         `json:"seed"`
	Frames          int           `json:"frames"`
	Gaps            int           `json:"gaps"`
	FrameNumBits    uint          `json:"frame_num_bits"`
	Slots           int           `json:"slots"`
	Window          int           `json:"window"`
	ElapsedMS       float64       `json:"elapsed_ms"`
	Outputs         int           `json:"outputs"`
	ExpectedOutput  int           `json:"expected_outputs"`
	GapRecords      int           `json:"gap_records"`
	WrapTransitions uint64        `json:"wrap_transitions"`
	Decoded         int           `json:"decoded"`
	Dropped         int           `json:"dropped"`
	OutputStats     int           `json:"output_stats"`
	Resets          int           `json:"resets"`
	GapStats        int           `json:"gap_stats"`
	Conceals        int           `json:"conceals"`
	Latency         latencyJSON   `json:"latency"`
	RSSBytes        uint64        `json:"rss_bytes"`
	RSSMiB          float64       `json:"rss_mib"`
	HeapInuseMiB    float64       `json:"heap_inuse_mib"`
	NumGC           uint32        `json:"num_gc"`
	OccupiedSlots   int           `json:"occupied_slots"`
	LatencyLimit    time.Duration `json:"latency_limit"`
	MemoryLimit     uint64        `json:"memory_limit_bytes"`
	Passed          bool          `json:"passed"`
}

type latencyJSON struct {
	Count    int     `json:"count"`
	MinUS    float64 `json:"min_us"`
	MedianUS float64 `json:"median_us"`
	P95US    float64 `json:"p95_us"`
	P99US    float64 `json:"p99_us"`
	P999US   float64 `json:"p999_us"`
	MaxUS    float64 `json:"max_us"`
	AvgUS    float64 `json:"avg_us"`
}

func main() {
	frames := flag.Int("frames", acceptance.DefaultFrames, "number of decoded access units")
	gaps := flag.Int("gaps", acceptance.DefaultGaps, "number of random frame-number gaps")
	seed := flag.Int64("seed", acceptance.DefaultSeed, "deterministic RNG seed")
	bits := flag.Uint("bits", 16, "frame number width in bits")
	slots := flag.Int("slots", 32, "DPB slot count")
	maxGap := flag.Uint64("max-gap", 16, "maximum allowed missing frame count")
	window := flag.Int("window", 8, "POC reorder batch window")
	repeat := flag.Int("repeat", 1, "number of deterministic repeats")
	jsonPath := flag.String("json", "", "write JSON report to this path")
	latencyLimit := flag.Duration("latency-limit", 50*time.Microsecond, "maximum per-Decode latency")
	memoryLimit := flag.Uint64("memory-limit", 256*1024*1024, "maximum RSS in bytes")
	flag.Parse()

	reports := make([]jsonReport, 0, *repeat)
	failed := false
	for run := 0; run < *repeat; run++ {
		opts := acceptance.Options{
			Seed:         *seed + int64(run*1009),
			Frames:       *frames,
			Gaps:         *gaps,
			FrameNumBits: *bits,
			Slots:        *slots,
			MaxGap:       *maxGap,
			Window:       *window,
		}
		report, err := acceptance.RunCorrectness(opts)
		if err != nil {
			fmt.Fprintf(os.Stderr, "run %d failed: %v\n", run+1, err)
			os.Exit(1)
		}
		passed := report.Latency.Max <= *latencyLimit && report.RSSBytes <= *memoryLimit
		item := toJSONReport(run+1, opts, report, *latencyLimit, *memoryLimit, passed)
		reports = append(reports, item)
		printHuman(item)
		if !passed {
			failed = true
		}
	}

	if *jsonPath != "" {
		data, err := json.MarshalIndent(reports, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "marshal JSON: %v\n", err)
			os.Exit(1)
		}
		if err := os.WriteFile(*jsonPath, data, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write JSON: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("JSON report: %s\n", *jsonPath)
	}
	if failed {
		os.Exit(2)
	}
}

func toJSONReport(run int, opts acceptance.Options, report *acceptance.Report, latencyLimit time.Duration, memoryLimit uint64, passed bool) jsonReport {
	return jsonReport{
		Run: run, Seed: opts.Seed, Frames: report.Options.Frames, Gaps: report.Options.Gaps,
		FrameNumBits: report.Options.FrameNumBits, Slots: report.Options.Slots, Window: report.Options.Window,
		ElapsedMS: float64(report.Elapsed.Microseconds()) / 1000.0,
		Outputs:   report.Outputs, ExpectedOutput: report.ExpectedOutput, GapRecords: report.GapRecords,
		WrapTransitions: report.WrapTransitions, Decoded: report.Stats.Decoded, Dropped: report.Stats.Dropped,
		OutputStats: report.Stats.Outputs, Resets: report.Stats.Resets, GapStats: report.Stats.Gaps,
		Conceals: report.Stats.Conceals,
		Latency: latencyJSON{
			Count: report.Latency.Count, MinUS: float64(report.Latency.Min.Nanoseconds()) / 1000.0,
			MedianUS: float64(report.Latency.Median.Nanoseconds()) / 1000.0,
			P95US:    float64(report.Latency.P95.Nanoseconds()) / 1000.0,
			P99US:    float64(report.Latency.P99.Nanoseconds()) / 1000.0,
			P999US:   float64(report.Latency.P999.Nanoseconds()) / 1000.0,
			MaxUS:    float64(report.Latency.Max.Nanoseconds()) / 1000.0,
			AvgUS:    float64(report.Latency.Average.Nanoseconds()) / 1000.0,
		},
		RSSBytes: report.RSSBytes, RSSMiB: float64(report.RSSBytes) / (1024 * 1024),
		HeapInuseMiB: float64(report.HeapInuse) / (1024 * 1024), NumGC: report.NumGC,
		OccupiedSlots: report.OccupiedSlots, LatencyLimit: latencyLimit, MemoryLimit: memoryLimit,
		Passed: passed,
	}
}

func printHuman(report jsonReport) {
	fmt.Printf("run=%d seed=%d frames=%d gaps=%d bits=%d slots=%d wrap=%d\n",
		report.Run, report.Seed, report.Frames, report.Gaps, report.FrameNumBits, report.Slots, report.WrapTransitions)
	fmt.Printf("correctness outputs=%d/%d gapRecords=%d stats decoded=%d dropped=%d outputs=%d gaps=%d conceals=%d resets=%d\n",
		report.Outputs, report.ExpectedOutput, report.GapRecords, report.Decoded, report.Dropped,
		report.OutputStats, report.GapStats, report.Conceals, report.Resets)
	fmt.Printf("latency us min=%.3f median=%.3f p95=%.3f p99=%.3f p999=%.3f max=%.3f avg=%.3f limit=%s\n",
		report.Latency.MinUS, report.Latency.MedianUS, report.Latency.P95US, report.Latency.P99US,
		report.Latency.P999US, report.Latency.MaxUS, report.Latency.AvgUS, report.LatencyLimit)
	fmt.Printf("memory RSS=%.2f MiB heapInuse=%.2f MiB gc=%d occupiedSlots=%d limit=%d MiB passed=%v\n",
		report.RSSMiB, report.HeapInuseMiB, report.NumGC, report.OccupiedSlots,
		report.MemoryLimit/(1024*1024), report.Passed)
}
