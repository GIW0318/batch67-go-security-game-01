package main

import (
	"math"
	"os"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

type counter struct {
	value atomic.Int64
}

func (c *counter) Inc() { c.value.Add(1) }

func (c *counter) Add(delta int64) { c.value.Add(delta) }

func (c *counter) Load() int64 { return c.value.Load() }

type metrics struct {
	total             counter
	correctJobs       counter
	dropRetryJobs     counter
	wrongPasswordJobs counter
	staleJobs         counter
	reregisterJobs    counter
	successfulLogins  counter
	mismatchKeys      counter
	proofMismatches   counter
	staleAccepted     counter
	falseReject       counter
	duplicateFailures counter
	generationRetries counter
	budgetRejections  counter
	pendingRejections counter
	unexpected        counter
	panics            counter

	latencyMu  sync.Mutex
	latencies  []time.Duration
	stages     map[string][]time.Duration
	beginTimes map[string][]int64
}

func newMetrics() *metrics {
	return &metrics{
		stages:     make(map[string][]time.Duration),
		beginTimes: make(map[string][]int64),
	}
}

func (m *metrics) addLatency(duration time.Duration) {
	m.latencyMu.Lock()
	m.latencies = append(m.latencies, duration)
	m.latencyMu.Unlock()
}

func (m *metrics) addStage(name string, duration time.Duration) {
	m.latencyMu.Lock()
	m.stages[name] = append(m.stages[name], duration)
	m.latencyMu.Unlock()
}

func (m *metrics) addBegin(account string, at time.Time) {
	m.latencyMu.Lock()
	m.beginTimes[account] = append(m.beginTimes[account], at.UnixNano())
	m.latencyMu.Unlock()
}

type latencySummary struct {
	Count  int     `json:"count"`
	MeanMs float64 `json:"meanMs"`
	P50Ms  float64 `json:"p50Ms"`
	P95Ms  float64 `json:"p95Ms"`
	P99Ms  float64 `json:"p99Ms"`
	P999Ms float64 `json:"p999Ms"`
	MaxMs  float64 `json:"maxMs"`
}

func summarizeDurations(samples []time.Duration) latencySummary {
	if len(samples) == 0 {
		return latencySummary{}
	}
	sorted := append([]time.Duration(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })

	var sum time.Duration
	for _, sample := range sorted {
		sum += sample
	}
	return latencySummary{
		Count:  len(sorted),
		MeanMs: float64(sum.Microseconds()) / 1000 / float64(len(sorted)),
		P50Ms:  percentileDuration(sorted, 0.50).Seconds() * 1000,
		P95Ms:  percentileDuration(sorted, 0.95).Seconds() * 1000,
		P99Ms:  percentileDuration(sorted, 0.99).Seconds() * 1000,
		P999Ms: percentileDuration(sorted, 0.999).Seconds() * 1000,
		MaxMs:  sorted[len(sorted)-1].Seconds() * 1000,
	}
}

func percentileDuration(sorted []time.Duration, percentile float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	index := int(math.Ceil(percentile*float64(len(sorted)))) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return sorted[index]
}

type rateSummary struct {
	BeginCalls           int            `json:"beginCalls"`
	Accounts             int            `json:"accounts"`
	MaxSliding60sPerAcct int            `json:"maxSliding60sPerAccount"`
	MaxSlidingAccount    string         `json:"maxSlidingAccount"`
	AccountsOver120In60s []string       `json:"accountsOver120In60s"`
	MaxPerAccountByCount map[string]int `json:"maxBeginCountPerAccount"`
	SlidingByAccount     map[string]int `json:"sliding60sByAccount"`
}

func (m *metrics) rateSummary() rateSummary {
	m.latencyMu.Lock()
	defer m.latencyMu.Unlock()

	result := rateSummary{
		Accounts:             len(m.beginTimes),
		MaxPerAccountByCount: make(map[string]int, len(m.beginTimes)),
		SlidingByAccount:     make(map[string]int, len(m.beginTimes)),
		AccountsOver120In60s: make([]string, 0),
	}
	window := int64(60 * time.Second)
	for account, times := range m.beginTimes {
		result.BeginCalls += len(times)
		result.MaxPerAccountByCount[account] = len(times)
		sorted := append([]int64(nil), times...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
		maxWindow := 0
		left := 0
		for right := range sorted {
			for sorted[right]-sorted[left] > window {
				left++
			}
			if current := right - left + 1; current > maxWindow {
				maxWindow = current
			}
		}
		result.SlidingByAccount[account] = maxWindow
		if maxWindow > result.MaxSliding60sPerAcct {
			result.MaxSliding60sPerAcct = maxWindow
			result.MaxSlidingAccount = account
		}
		if maxWindow > 120 {
			result.AccountsOver120In60s = append(result.AccountsOver120In60s, account)
		}
	}
	sort.Strings(result.AccountsOver120In60s)
	return result
}

type memorySample struct {
	rssBytes   uint64
	heapAlloc  uint64
	heapSys    uint64
	stackInuse uint64
}

func readRSSBytes() uint64 {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range splitLines(string(data)) {
		if len(line) >= 5 && line[:5] == "VmRSS" {
			fields := splitFields(line)
			if len(fields) >= 2 {
				value, err := strconv.ParseUint(fields[1], 10, 64)
				if err == nil {
					return value * 1024
				}
			}
		}
	}
	return 0
}

func splitLines(value string) []string {
	var lines []string
	start := 0
	for i := 0; i < len(value); i++ {
		if value[i] == '\n' {
			lines = append(lines, value[start:i])
			start = i + 1
		}
	}
	if start < len(value) {
		lines = append(lines, value[start:])
	}
	return lines
}

func splitFields(value string) []string {
	var fields []string
	current := make([]byte, 0, 16)
	inField := false
	for i := 0; i < len(value); i++ {
		if value[i] == ' ' || value[i] == '\t' {
			if inField {
				fields = append(fields, string(current))
				current = current[:0]
				inField = false
			}
		} else {
			current = append(current, value[i])
			inField = true
		}
	}
	if inField {
		fields = append(fields, string(current))
	}
	return fields
}
