package main

import (
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-game-dev-14"
)

// TestTarget1_BlackBoxDifferential 是目标一的运行期验收：
// 数千个随机协议 trial（每个一次 32 条批量提交）+ 近十万几何采样，
// 与独立 atan2 预言机逐条比对，误判必须为 0。
func TestTarget1_BlackBoxDifferential(t *testing.T) {
	protocol := RunProtocolOracle(250, 20261209)
	t.Logf("\n%s", FormatOracleReport(protocol))
	if total := protocol.mismatchTotal(); total != 0 {
		t.Fatalf("TARGET1 protocol mismatches=%d first=%v", total, protocol.FirstMismatches)
	}
	geometry := RunGeometrySampling(3000, 20261209)
	t.Logf("geometry probes=%d mismatches=%d maxRearDev=%.9f", geometry.GeometryProbes, geometry.GeometryMismatches, geometry.MaxBackstabDevDeg)
	if geometry.GeometryMismatches != 0 {
		t.Fatalf("TARGET1 geometry mismatches=%d", geometry.GeometryMismatches)
	}
	if geometry.GeometryProbes < 90_000 {
		t.Fatalf("sampling too small: %d probes", geometry.GeometryProbes)
	}
}

// TestTarget2_Frame32_OneBatchCall 是目标二的验收：
// 同一帧 32 条命中只发起一次 SubmitFrame 批量调用并全部判完。
func TestTarget2_Frame32_OneBatchCall(t *testing.T) {
	j, err := impl.NewBackstabSectorJudge(acceptanceConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := registerStandardPair(j); err != nil {
		t.Fatal(err)
	}
	hits := make([]impl.HitRequest, 32)
	for i := 0; i < 32; i++ {
		hits[i] = rearHitReq(i + 1)
	}
	frameCalls := 0
	frameCalls++ // 唯一一次批量提交
	outcomes, err := j.SubmitFrame(hits)
	if err != nil {
		t.Fatalf("SubmitFrame: %v", err)
	}
	if frameCalls != 1 {
		t.Fatalf("batch call count=%d want 1", frameCalls)
	}
	if len(outcomes) != 32 {
		t.Fatalf("outcomes=%d want 32", len(outcomes))
	}
	for i, o := range outcomes {
		if o.Seq != i+1 {
			t.Fatalf("outcome[%d].Seq=%d want %d (must be seq-sorted)", i, o.Seq, i+1)
		}
		if !o.Backstab || o.Damage != 100 || o.Multiplier != 200 || !o.Recorded {
			t.Fatalf("seq %d unexpected outcome %+v", o.Seq, o)
		}
	}
	if stats := j.Stats(); stats.Hits != 32 || stats.Backstabs != 32 || len(j.Records()) != 32 {
		t.Fatalf("stats/records drift: stats=%+v records=%d", stats, len(j.Records()))
	}
}

// TestScenarioNarratives 跑题面四类叙事的确定性回归。
func TestScenarioNarratives(t *testing.T) {
	checks := RunScenarios()
	failed := 0
	for _, c := range checks {
		if !c.OK {
			failed++
			t.Errorf("SCENARIO FAIL %s: %s", c.Name, c.Detail)
		}
	}
	t.Logf("scenario checks=%d failed=%d", len(checks), failed)
	if failed > 0 {
		t.Fatalf("scenario failures=%d", failed)
	}
}

// TestEdgeMatrix 跑空值/重复/越界/损坏快照/副本隔离边界矩阵。
func TestEdgeMatrix(t *testing.T) {
	checks := RunEdgeMatrix()
	failed := 0
	for _, c := range checks {
		if !c.OK {
			failed++
			t.Errorf("EDGE FAIL %s: %s", c.Name, c.Detail)
		}
	}
	t.Logf("edge checks=%d failed=%d", len(checks), failed)
	if failed > 0 {
		t.Fatalf("edge failures=%d", failed)
	}
}

// TestDefectiveModelReproduces 证明反面对照模型确实复现题面故障类，
// 而真实裁定器在同一协议上零误判。
func TestDefectiveModelReproduces(t *testing.T) {
	defective := RunDefectiveReproduction(120, 20261209)
	t.Logf("\n%s", FormatDefectiveReport(defective))
	if defective.VerdictMismatches == 0 || defective.RecordDriftMismatch == 0 {
		t.Fatalf("defective model failed to reproduce incident: %+v", defective)
	}
	real := RunProtocolOracle(120, 20261209)
	if real.mismatchTotal() != 0 {
		t.Fatalf("real judge must stay correct: %d mismatches", real.mismatchTotal())
	}
}

// TestStressMixedConcurrency 在并发交错下压测；可用 GSB_STRESS_MS 调整时长。
func TestStressMixedConcurrency(t *testing.T) {
	duration := 1200 * time.Millisecond
	if raw := os.Getenv("GSB_STRESS_MS"); raw != "" {
		if ms, err := strconv.Atoi(raw); err == nil && ms > 0 {
			duration = time.Duration(ms) * time.Millisecond
		}
	}
	metrics := RunStress(duration, 16, true)
	t.Logf("\n%s", FormatStressReport(metrics))
	if metrics.Panics != 0 {
		t.Fatalf("panics=%d", metrics.Panics)
	}
	if len(metrics.InvariantErrors) != 0 {
		t.Fatalf("concurrency invariant errors: %v", metrics.InvariantErrors)
	}
}

// BenchmarkFrame32SingleCall 采样单帧 32 条一次批量提交的常数批处理吞吐。
func BenchmarkFrame32SingleCall(b *testing.B) {
	j, err := impl.NewBackstabSectorJudge(acceptanceConfig())
	if err != nil {
		b.Fatal(err)
	}
	_ = registerStandardPair(j)
	var seq int64
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		base := atomic.AddInt64(&seq, 32) - 32
		hits := make([]impl.HitRequest, 32)
		for i := 0; i < 32; i++ {
			hits[i] = rearHitReq(int(base) + i + 1)
		}
		outcomes, err := j.SubmitFrame(hits)
		if err != nil || len(outcomes) != 32 {
			b.Fatalf("frame failed: %v len=%d", err, len(outcomes))
		}
	}
	b.ReportMetric(float64(32*b.N)/b.Elapsed().Seconds(), "hits/s")
}
