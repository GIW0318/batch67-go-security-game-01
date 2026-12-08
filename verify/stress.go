package main

import (
	"errors"
	"fmt"
	"math/rand"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-game-dev-14"
)

// StressMetrics 是并发在线稳定性压测的计数与结论。
type StressMetrics struct {
	Duration          time.Duration
	Workers           int
	FrameCalls        int64
	FrameHitsAccepted int64
	HitCalls          int64
	FacingUpdates     int64
	PositionUpdates   int64
	ReadOps           int64
	Snapshots         int64
	Restores          int64
	OutOfOrder        int64
	UnknownCombatant  int64
	OtherErrors       int64
	Panics            int64
	GoroutineBefore   int
	GoroutineAfter    int
	GoroutinePeak     int
	InvariantErrors   []string
}

// RunStress 在真实并发下混合批量提交、单发、转身、移位、只读与快照恢复，
// 持续 duration；结束后校验无 panic、无 goroutine 泄漏与状态不变量。
func RunStress(duration time.Duration, workers int, withRestore bool) StressMetrics {
	metrics := StressMetrics{Duration: duration, Workers: workers}
	cfg := acceptanceConfig()
	judge, err := impl.NewBackstabSectorJudge(cfg)
	if err != nil {
		metrics.InvariantErrors = append(metrics.InvariantErrors, "new judge: "+err.Error())
		return metrics
	}

	const attackerCount = 4
	const targetCount = 8
	for i := 0; i < attackerCount; i++ {
		_ = judge.Register(impl.Combatant{
			ID: fmt.Sprintf("atk%d", i), Pos: impl.Point{X: float64(i * -3), Y: 0},
			Facing: impl.Facing{X: 1, Y: 0}, Category: "player", Threat: 100,
		})
	}
	for i := 0; i < targetCount; i++ {
		category := "normal"
		if i%3 == 0 {
			category = "boss"
		} else if i%3 == 1 {
			category = "elite"
		}
		_ = judge.Register(impl.Combatant{
			ID: fmt.Sprintf("tgt%d", i), Pos: impl.Point{X: float64(i*2 - 8), Y: float64(i)},
			Facing:   impl.Facing{X: 1, Y: 0},
			Category: category, Threat: 1000 + i*7,
		})
	}

	metrics.GoroutineBefore = runtime.NumGoroutine()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var seqAllocator int64 = 1_000_000

	deadline := time.Now().Add(duration)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(workerID) + 991))
			defer func() {
				if recovered := recover(); recovered != nil {
					atomic.AddInt64(&metrics.Panics, 1)
					metrics.InvariantErrors = append(metrics.InvariantErrors, fmt.Sprintf("worker %d panic: %v", workerID, recovered))
				}
			}()
			for time.Now().Before(deadline) {
				select {
				case <-stop:
					return
				default:
				}
				roll := rng.Float64()
				switch {
				case roll < 0.42:
					// 32 条命中一个批次一次提交。
					base := atomic.AddInt64(&seqAllocator, protocolHitsPerFrame) - protocolHitsPerFrame
					hits := make([]impl.HitRequest, protocolHitsPerFrame)
					attackerID := fmt.Sprintf("atk%d", rng.Intn(attackerCount))
					for i := 0; i < protocolHitsPerFrame; i++ {
						targetID := fmt.Sprintf("tgt%d", rng.Intn(targetCount))
						angle := rng.Float64() * 2 * 3.141592653589793
						radius := 1 + rng.Float64()*30
						hits[i] = impl.HitRequest{
							Seq:        int(base + int64(i) + 1),
							AttackerID: attackerID,
							TargetID:   targetID,
							HitPoint:   impl.Point{X: radius * cosFloat(angle), Y: radius * sinFloat(angle)},
							BaseDamage: 1 + rng.Intn(100),
						}
					}
					rng.Shuffle(len(hits), func(i, k int) { hits[i], hits[k] = hits[k], hits[i] })
					outcomes, err := judge.SubmitFrame(hits)
					atomic.AddInt64(&metrics.FrameCalls, 1)
					if err != nil {
						switch {
						case isErr(err, impl.ErrOutOfOrder):
							atomic.AddInt64(&metrics.OutOfOrder, 1)
						case isErr(err, impl.ErrUnknownCombatant):
							atomic.AddInt64(&metrics.UnknownCombatant, 1)
						default:
							atomic.AddInt64(&metrics.OtherErrors, 1)
							if len(metrics.InvariantErrors) < 20 {
								metrics.InvariantErrors = append(metrics.InvariantErrors, "frame err: "+err.Error())
							}
						}
						continue
					}
					atomic.AddInt64(&metrics.FrameHitsAccepted, int64(len(outcomes)))
					if len(outcomes) != protocolHitsPerFrame {
						metrics.InvariantErrors = append(metrics.InvariantErrors, fmt.Sprintf("frame outcomes=%d want 32", len(outcomes)))
					}
					for _, o := range outcomes {
						if o.Recorded != o.Backstab {
							metrics.InvariantErrors = append(metrics.InvariantErrors, "Recorded != Backstab")
						}
					}
				case roll < 0.62:
					seq := atomic.AddInt64(&seqAllocator, 1)
					req := impl.HitRequest{
						Seq:        int(seq),
						AttackerID: fmt.Sprintf("atk%d", rng.Intn(attackerCount)),
						TargetID:   fmt.Sprintf("tgt%d", rng.Intn(targetCount)),
						HitPoint:   impl.Point{X: (rng.Float64() - 0.5) * 40, Y: (rng.Float64() - 0.5) * 40},
						BaseDamage: 1 + rng.Intn(100),
					}
					_, err := judge.SubmitHit(req)
					atomic.AddInt64(&metrics.HitCalls, 1)
					if err != nil {
						switch {
						case isErr(err, impl.ErrOutOfOrder):
							atomic.AddInt64(&metrics.OutOfOrder, 1)
						case isErr(err, impl.ErrUnknownCombatant):
							atomic.AddInt64(&metrics.UnknownCombatant, 1)
						default:
							atomic.AddInt64(&metrics.OtherErrors, 1)
						}
					}
				case roll < 0.78:
					id := fmt.Sprintf("tgt%d", rng.Intn(targetCount))
					angle := rng.Float64() * 2 * 3.141592653589793
					if err := judge.SetFacing(id, impl.Facing{X: cosFloat(angle), Y: sinFloat(angle)}); err != nil {
						atomic.AddInt64(&metrics.OtherErrors, 1)
					}
					atomic.AddInt64(&metrics.FacingUpdates, 1)
				case roll < 0.88:
					id := fmt.Sprintf("tgt%d", rng.Intn(targetCount))
					if err := judge.SetPosition(id, impl.Point{X: (rng.Float64() - 0.5) * 60, Y: (rng.Float64() - 0.5) * 60}); err != nil {
						atomic.AddInt64(&metrics.OtherErrors, 1)
					}
					atomic.AddInt64(&metrics.PositionUpdates, 1)
				case roll < 0.96:
					switch rng.Intn(4) {
					case 0:
						_ = judge.Stats()
					case 1:
						_ = judge.Records()
					case 2:
						_ = judge.ThreatOf(fmt.Sprintf("tgt%d", rng.Intn(targetCount)))
					default:
						_ = judge.Config()
					}
					atomic.AddInt64(&metrics.ReadOps, 1)
				default:
					if withRestore {
						snap, err := judge.Snapshot()
						atomic.AddInt64(&metrics.Snapshots, 1)
						if err == nil {
							if err := judge.Restore(snap); err != nil {
								atomic.AddInt64(&metrics.Restores, 1) // 恢复失败也计数
								atomic.AddInt64(&metrics.OtherErrors, 1)
							} else {
								atomic.AddInt64(&metrics.Restores, 1)
							}
						}
					} else {
						judge.Advance(rng.Intn(3) + 1)
						atomic.AddInt64(&metrics.ReadOps, 1)
					}
				}
			}
		}(w)
	}
	wg.Wait()
	close(stop)

	// 给运行时一点时间回收临时 goroutine；本裁定器不启动任何常驻 goroutine。
	deadlineLeak := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > metrics.GoroutineBefore+8 && time.Now().Before(deadlineLeak) {
		runtime.GC()
		time.Sleep(20 * time.Millisecond)
	}
	metrics.GoroutineAfter = runtime.NumGoroutine()
	metrics.GoroutinePeak = metrics.GoroutineAfter

	// 静止后不变量校验。
	records := judge.Records()
	stats := judge.Stats()
	if len(records) != stats.Backstabs {
		metrics.InvariantErrors = append(metrics.InvariantErrors, fmt.Sprintf("records=%d != stats.Backstabs=%d", len(records), stats.Backstabs))
	}
	seenSeq := make(map[int]struct{}, len(records))
	for i, rec := range records {
		if i > 0 && records[i-1].Seq >= rec.Seq {
			metrics.InvariantErrors = append(metrics.InvariantErrors, "records not strictly ordered")
			break
		}
		if _, dup := seenSeq[rec.Seq]; dup {
			metrics.InvariantErrors = append(metrics.InvariantErrors, fmt.Sprintf("duplicate record seq %d", rec.Seq))
		}
		seenSeq[rec.Seq] = struct{}{}
		if rec.Damage <= 0 || rec.Multiplier <= 0 {
			metrics.InvariantErrors = append(metrics.InvariantErrors, fmt.Sprintf("bad record %+v", rec))
		}
	}
	for i := 0; i < targetCount; i++ {
		if threat := judge.ThreatOf(fmt.Sprintf("tgt%d", i)); threat < 0 {
			metrics.InvariantErrors = append(metrics.InvariantErrors, fmt.Sprintf("target %d negative threat %d", i, threat))
		}
	}
	for i := 0; i < attackerCount; i++ {
		if threat := judge.ThreatOf(fmt.Sprintf("atk%d", i)); threat < 0 {
			metrics.InvariantErrors = append(metrics.InvariantErrors, fmt.Sprintf("attacker %d negative threat %d", i, threat))
		}
	}
	if metrics.Panics != 0 {
		metrics.InvariantErrors = append(metrics.InvariantErrors, "worker panics observed")
	}
	if metrics.UnknownCombatant != 0 {
		metrics.InvariantErrors = append(metrics.InvariantErrors, fmt.Sprintf("unexpected unknown combatant errors=%d", metrics.UnknownCombatant))
	}
	if metrics.OtherErrors != 0 {
		metrics.InvariantErrors = append(metrics.InvariantErrors, fmt.Sprintf("unexpected other errors=%d", metrics.OtherErrors))
	}
	if metrics.GoroutineAfter > metrics.GoroutineBefore+8 {
		metrics.InvariantErrors = append(metrics.InvariantErrors, fmt.Sprintf("goroutine leak: before=%d after=%d", metrics.GoroutineBefore, metrics.GoroutineAfter))
	}
	return metrics
}

func isErr(err, target error) bool {
	return errors.Is(err, target)
}

func FormatStressReport(m StressMetrics) string {
	return fmt.Sprintf(`concurrency stress report
  duration=%s workers=%d restore_mixing=%v
  frame_calls=%d frame_hits_accepted=%d hit_calls=%d
  facing_updates=%d position_updates=%d reads=%d snapshots=%d restores=%d
  out_of_order(expected under concurrent seq blocks)=%d unknown_combatant=%d other_errors=%d panics=%d
  goroutines before=%d after=%d (leak bound +8)
  invariant_errors=%d
`, m.Duration, m.Workers, m.Snapshots > 0 || m.Restores > 0,
		m.FrameCalls, m.FrameHitsAccepted, m.HitCalls,
		m.FacingUpdates, m.PositionUpdates, m.ReadOps, m.Snapshots, m.Restores,
		m.OutOfOrder, m.UnknownCombatant, m.OtherErrors, m.Panics,
		m.GoroutineBefore, m.GoroutineAfter, len(m.InvariantErrors))
}
