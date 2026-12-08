package verify

import (
	"fmt"
	"math/rand"
	"sort"
	"time"

	impl "gsb/batch67-go-safety-net-11"
)

// TailReport holds latency percentiles for a continuous judgement stream and
// the cross-generation amplification ratio.
type TailReport struct {
	N                        int
	Swaps                    int
	CheckViolations          int64
	Duration                 time.Duration
	ThroughputPerSec         float64
	P50NS                    int64
	P95NS                    int64
	P99NS                    int64
	P999NS                   int64
	MaxNS                    int64
	RatioP999ChurnOverStable float64
	OK                       bool
	EvidenceLine             string
}

func percentile(sorted []int64, q float64) int64 {
	if len(sorted) == 0 {
		return 0
	}
	index := int(float64(len(sorted)-1) * q)
	return sorted[index]
}

// runTailStream judges n paths from a deterministic ring. When churn is true a
// generation swap (with periodic rollback) is inserted between samples. Latency
// measurement covers only EvaluatePathWithHopCount, i.e. single-path judgement.
func runTailStream(n int, churn bool, seed int64) *TailReport {
	cfg := HeadlineConfig()
	gate := impl.NewAspaRouteLeakGate(cfg)
	relations := BaseRelations()
	if err := gate.LoadRelations(relations, 1); err != nil {
		panic(fmt.Sprintf("tail load failed: %v", err))
	}
	rng := rand.New(rand.NewSource(seed))
	ring := make([][]uint32, 512)
	adversarialRing := GenerateAdversarial(256, seed)
	controlRing := GenerateControls(seed)
	for i := range ring {
		switch i % 4 {
		case 0:
			ring[i] = adversarialRing[i%len(adversarialRing)].Path
		case 1:
			ring[i] = controlRing[i%len(controlRing)].Path
		case 2:
			ring[i] = []uint32{1, 2, uint32(900 + rng.Intn(badCount)), 70, 71}
		default:
			ring[i] = []uint32{uint32(1 + rng.Intn(15)), uint32(1 + rng.Intn(15)), uint32(1 + rng.Intn(15))}
		}
	}

	samples := make([]int64, n)
	report := &TailReport{N: n}
	swapEvery := n / 200
	if swapEvery < 1 {
		swapEvery = 1
	}
	generationID := uint64(1)
	epoch := 0
	start := time.Now()
	for i := 0; i < n; i++ {
		if churn && i > 0 && i%swapEvery == 0 {
			generationID++
			epoch++
			if err := gate.LoadRelations(EpochRelations(epoch), generationID); err != nil {
				panic(fmt.Sprintf("tail churn load: %v", err))
			}
			report.Swaps++
			if report.Swaps%4 == 0 {
				if err := gate.Rollback(); err != nil {
					panic(fmt.Sprintf("tail rollback: %v", err))
				}
				generationID++
				if err := gate.LoadRelations(BaseRelations(), generationID); err != nil {
					panic(fmt.Sprintf("tail reload: %v", err))
				}
			}
		}
		path := ring[i%len(ring)]
		before := time.Now()
		decision, checks, err := gate.EvaluatePathWithHopCount("tail/stream", path)
		samples[i] = time.Since(before).Nanoseconds()
		if err != nil {
			panic(fmt.Sprintf("tail evaluate: %v", err))
		}
		if checks > cfg.MaxHops || (decision.Reason != impl.ReasonLoop && decision.Reason != impl.ReasonHopLimit &&
			decision.Reason != impl.ReasonFallback && len(path) > 0 && checks != len(decision.Path)-1) {
			report.CheckViolations++
		}
	}
	report.Duration = time.Since(start)
	report.ThroughputPerSec = float64(n) / report.Duration.Seconds()
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	report.P50NS = percentile(samples, 0.50)
	report.P95NS = percentile(samples, 0.95)
	report.P99NS = percentile(samples, 0.99)
	report.P999NS = percentile(samples, 0.999)
	report.MaxNS = samples[len(samples)-1]
	return report
}

// RunTailLatency runs the stable and churned streams and compares tail
// latency. Strict thresholds are applied by the gatecheck CLI; the Go test
// uses looser bounds to stay stable under the race detector.
func RunTailLatency(n int, seed int64) (stable, churned *TailReport) {
	stable = runTailStream(n, false, seed)
	churned = runTailStream(n, true, seed+1)
	if stable.P999NS > 0 {
		churned.RatioP999ChurnOverStable = float64(churned.P999NS) / float64(stable.P999NS)
	}
	churned.EvidenceLine = fmt.Sprintf(
		"tail_latency paths=%d stable_p50=%dns p99=%dns p999=%dns max=%dns | churn_p50=%dns p99=%dns p999=%dns max=%dns swaps=%d ratio_p999=%.2f throughput=%.0f/s check_violations=%d",
		n, stable.P50NS, stable.P99NS, stable.P999NS, stable.MaxNS,
		churned.P50NS, churned.P99NS, churned.P999NS, churned.MaxNS, churned.Swaps,
		churned.RatioP999ChurnOverStable, churned.ThroughputPerSec, churned.CheckViolations)
	return stable, churned
}
