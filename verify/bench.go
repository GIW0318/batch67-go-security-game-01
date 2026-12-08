package main

import (
	"fmt"
	"sort"
	"time"

	impl "gsb/batch67-go-game-dev-14"
)

// BenchReport 是单帧批量判定的吞吐采样结果。
type BenchReport struct {
	FrameSize         int
	Frames            int
	BatchCalls        int
	TotalLatency      time.Duration
	AvgLatency        time.Duration
	P50               time.Duration
	P95               time.Duration
	P99               time.Duration
	MaxLatency        time.Duration
	FramesPerSecond   float64
	HitsPerSecond     float64
	AllOutcomes32     bool
	AllSorted         bool
	AllRear           bool
	LargeBatchHits    int
	LargeBatchCalls   int
	LargeBatchLatency time.Duration
	LargeBatchOK      bool
}

func percentileDurations(durations []time.Duration, q float64) time.Duration {
	if len(durations) == 0 {
		return 0
	}
	idx := int(float64(len(durations)-1) * q)
	return durations[idx]
}

// RunFrame32Bench 测量“同一帧 32 条命中在一次 SubmitFrame 内判完”的真实延迟与吞吐；
// BatchCalls 是驱动侧对批量入口的调用计数，每个帧恰好 +1（阈值：32 条 / 调用 1）。
func RunFrame32Bench(frames int) BenchReport {
	report := BenchReport{FrameSize: protocolHitsPerFrame, Frames: frames}
	cfg := acceptanceConfig()
	cfg.ThreatTransferPercent = 0
	cfg.ThreatBoostPercent = 0
	cfg.ThreatBoostFrames = 0
	judge, err := impl.NewBackstabSectorJudge(cfg)
	if err != nil {
		return report
	}
	_ = judge.Register(impl.Combatant{ID: "a", Pos: impl.Point{X: -10, Y: 0}, Facing: impl.Facing{X: 1, Y: 0}, Category: "player"})
	_ = judge.Register(impl.Combatant{ID: "t", Pos: impl.Point{}, Facing: impl.Facing{X: 1, Y: 0}, Category: "normal"})

	durations := make([]time.Duration, 0, frames)
	allOutcomes32 := true
	allSorted := true
	allRear := true
	startAll := time.Now()
	for frame := 0; frame < frames; frame++ {
		hits := make([]impl.HitRequest, protocolHitsPerFrame)
		base := frame * protocolHitsPerFrame
		for i := 0; i < protocolHitsPerFrame; i++ {
			hits[i] = impl.HitRequest{
				Seq:        base + i + 1,
				AttackerID: "a",
				TargetID:   "t",
				HitPoint:   impl.Point{X: -5, Y: 0},
				BaseDamage: 50,
			}
		}
		start := time.Now()
		outcomes, err := judge.SubmitFrame(hits) // 一次批量提交
		elapsed := time.Since(start)
		durations = append(durations, elapsed)
		report.BatchCalls++
		if err != nil || len(outcomes) != protocolHitsPerFrame {
			allOutcomes32 = false
			continue
		}
		for i, o := range outcomes {
			if o.Seq != base+i+1 {
				allSorted = false
			}
			if !o.Backstab || o.Damage != 100 || o.Multiplier != 200 || !o.Recorded {
				allRear = false
			}
		}
	}
	report.TotalLatency = time.Since(startAll)
	sortedDurations := append([]time.Duration(nil), durations...)
	sort.Slice(sortedDurations, func(i, k int) bool { return sortedDurations[i] < sortedDurations[k] })
	if len(sortedDurations) > 0 {
		report.AvgLatency = report.TotalLatency / time.Duration(frames)
		report.P50 = percentileDurations(sortedDurations, 0.50)
		report.P95 = percentileDurations(sortedDurations, 0.95)
		report.P99 = percentileDurations(sortedDurations, 0.99)
		report.MaxLatency = sortedDurations[len(sortedDurations)-1]
	}
	if d := report.TotalLatency.Seconds(); d > 0 {
		report.FramesPerSecond = float64(frames) / d
		report.HitsPerSecond = float64(frames*protocolHitsPerFrame) / d
	}
	report.AllOutcomes32 = allOutcomes32
	report.AllSorted = allSorted
	report.AllRear = allRear

	// 单批 10000 条：证明“排序后逐条判定”的批处理路径在线性规模下仍是一次调用。
	const largeN = 10000
	largeHits := make([]impl.HitRequest, largeN)
	largeBase := frames * protocolHitsPerFrame
	for i := 0; i < largeN; i++ {
		largeHits[i] = impl.HitRequest{
			Seq: largeBase + i + 1, AttackerID: "a", TargetID: "t",
			HitPoint: impl.Point{X: -5, Y: 0}, BaseDamage: 1,
		}
	}
	start := time.Now()
	largeOutcomes, largeErr := judge.SubmitFrame(largeHits)
	report.LargeBatchLatency = time.Since(start)
	report.LargeBatchCalls = 1
	report.LargeBatchHits = len(largeOutcomes)
	report.LargeBatchOK = largeErr == nil && len(largeOutcomes) == largeN
	return report
}

func FormatBenchReport(r BenchReport) string {
	return fmt.Sprintf(`frame32 throughput report
  frames=%d frame_size=%d batch_submit_calls=%d (threshold: calls per frame = 1)
  outcomes_all_32=%v seq_sorted=%v all_rear_verified=%v
  per-frame SubmitFrame latency: avg=%s p50=%s p95=%s p99=%s max=%s
  throughput: %.0f frames/s = %.0f hits/s
  large single batch: hits=%d calls=%d ok=%v latency=%s
`, r.Frames, r.FrameSize, r.BatchCalls, r.AllOutcomes32, r.AllSorted, r.AllRear,
		r.AvgLatency, r.P50, r.P95, r.P99, r.MaxLatency,
		r.FramesPerSecond, r.HitsPerSecond,
		r.LargeBatchHits, r.LargeBatchCalls, r.LargeBatchOK, r.LargeBatchLatency)
}
