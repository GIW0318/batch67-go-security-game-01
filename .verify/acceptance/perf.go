package main

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"runtime/pprof"
	"sort"
	"time"

	impl "gsb/batch67-go-safety-auth-04"
)

func percentileDuration(values []time.Duration, quantile float64) time.Duration {
	sorted := append([]time.Duration(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	index := int(math.Ceil(quantile*float64(len(sorted)))) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return sorted[index]
}

func measureSealLatency(payloadBytes, samples int) PerfSize {
	const warmup = 1000
	d := newChannel(4, warmup+samples+10, 4096, math.MaxInt64)
	session, err := openSession(d)
	if err != nil {
		panic(err)
	}
	payload := bytes.Repeat([]byte("P"), payloadBytes)
	for i := 0; i < warmup; i++ {
		if _, err := d.SealMessage(session.ID, payload); err != nil {
			panic(err)
		}
	}
	durations := make([]time.Duration, samples)
	for i := 0; i < samples; i++ {
		start := time.Now()
		if _, err := d.SealMessage(session.ID, payload); err != nil {
			panic(err)
		}
		durations[i] = time.Since(start)
	}
	var sum time.Duration
	for _, duration := range durations {
		sum += duration
	}
	limit := 1000 * time.Microsecond
	result := PerfSize{
		Samples:      samples,
		PayloadBytes: payloadBytes,
		MinUs:        float64(minDuration(durations)) / float64(time.Microsecond),
		P50Us:        float64(percentileDuration(durations, 0.50)) / float64(time.Microsecond),
		P95Us:        float64(percentileDuration(durations, 0.95)) / float64(time.Microsecond),
		P99Us:        float64(percentileDuration(durations, 0.99)) / float64(time.Microsecond),
		MaxUs:        float64(maxDuration(durations)) / float64(time.Microsecond),
		MeanUs:       float64(sum) / float64(samples) / float64(time.Microsecond),
		P99LimitUs:   float64(limit) / float64(time.Microsecond),
	}
	result.Pass = time.Duration(percentileDuration(durations, 0.99)) <= limit
	return result
}

func minDuration(values []time.Duration) time.Duration {
	result := values[0]
	for _, value := range values[1:] {
		if value < result {
			result = value
		}
	}
	return result
}

func maxDuration(values []time.Duration) time.Duration {
	result := values[0]
	for _, value := range values[1:] {
		if value > result {
			result = value
		}
	}
	return result
}

func runPerf(samples int, artifactDir string) {
	sizes := []int{0, 8, 64, 256}
	results := make([]PerfSize, 0, len(sizes))
	for _, size := range sizes {
		result := measureSealLatency(size, samples)
		results = append(results, result)
		fmt.Printf("[PERF] payload=%dB n=%d min=%.2fus p50=%.2fus p95=%.2fus p99=%.2fus mean=%.2fus max=%.2fus limit=1000us pass=%v\n",
			size, samples, result.MinUs, result.P50Us, result.P95Us, result.P99Us, result.MeanUs, result.MaxUs, result.Pass)
		addScenario(fmt.Sprintf("target2/seal-latency-payload-%d", size), result.Pass,
			fmt.Sprintf("payload=%dB n=%d min=%.2fus p50=%.2fus p95=%.2fus p99=%.2fus mean=%.2fus max=%.2fus limit=1000us pass=%v",
				size, samples, result.MinUs, result.P50Us, result.P95Us, result.P99Us, result.MeanUs, result.MaxUs, result.Pass),
			map[string]any{"p99Us": result.P99Us, "limitUs": 1000.0, "samples": samples})
	}
	report.PerfSizes = results
	for _, result := range results {
		if result.PayloadBytes == 64 {
			copy := result
			report.Perf = &copy
		}
	}
	writeSealCPUProfile(artifactDir)
}

func writeSealCPUProfile(artifactDir string) {
	path := artifactDir + "/uid74270-seal-cpu.prof"
	file, err := os.Create(path)
	if err != nil {
		fmt.Printf("[WARN] create cpu profile: %v\n", err)
		return
	}
	if err := pprof.StartCPUProfile(file); err != nil {
		fmt.Printf("[WARN] start cpu profile: %v\n", err)
		_ = file.Close()
		return
	}
	d := newChannel(4, 100000, 4096, math.MaxInt64)
	session, err := openSession(d)
	if err != nil {
		fmt.Printf("[WARN] profile session: %v\n", err)
		pprof.StopCPUProfile()
		_ = file.Close()
		return
	}
	payload := bytes.Repeat([]byte("P"), 64)
	for i := 0; i < 20000; i++ {
		if _, err := d.SealMessage(session.ID, payload); err != nil {
			fmt.Printf("[WARN] profile seal %d: %v\n", i, err)
			break
		}
	}
	pprof.StopCPUProfile()
	_ = file.Close()
	fmt.Printf("[PROFILE] cpu samples written: %s\n", path)
}

var _ = impl.ErrCounterMismatch
