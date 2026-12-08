package main

import (
	"testing"
	"time"
)

// TestOracleZeroErrorCounters runs a seeded randomized differential sequence
// and asserts the three acceptance accuracy counters stay at zero.
func TestOracleZeroErrorCounters(t *testing.T) {
	met, logs := runOracle(30, 25, 20261209, false)
	if met.crossIssuer != 0 || met.removeResurrect != 0 || met.expiredAllow != 0 || met.totalDrift != 0 || met.rejectedDrift != 0 {
		for i, line := range logs {
			if i >= 40 {
				break
			}
			t.Log(line)
		}
		t.Fatalf("oracle drift: cross=%d remove=%d expired=%d drift=%d rejected=%d probes=%d",
			met.crossIssuer, met.removeResurrect, met.expiredAllow, met.totalDrift, met.rejectedDrift, met.probes)
	}
}

// TestMergeLatencyThresholdSmoke checks the p99 budget at a modest scale so
// `go test ./...` guards the 10ms requirement. The large-scale measurement
// with sampling lives in `verify` bench mode and artifacts logs.
func TestMergeLatencyThresholdSmoke(t *testing.T) {
	latencies, ratio, err := benchWorkload(3000, 80, 100)
	if err != nil {
		t.Fatalf("benchWorkload: %v", err)
	}
	p99 := percentile(latencies, 0.99)
	if p99 > thresholdP99 {
		t.Fatalf("p99=%s exceeds %s (ratio=%.3f)", p99, thresholdP99, ratio)
	}
	if ratio > thresholdScanRatio {
		t.Fatalf("scan ratio=%.3f exceeds %.1f", ratio, thresholdScanRatio)
	}
	t.Logf("smoke p99=%s ratio=%.3f", p99, ratio)
}

func TestEdgeMatrix(t *testing.T) {
	if failures := runEdge(); failures != 0 {
		t.Fatalf("edge matrix failures=%d", failures)
	}
}

func TestStressShort(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode skips stress")
	}
	if failures := runStress(3 * time.Second); failures != 0 {
		t.Fatalf("stress failures=%d", failures)
	}
}
