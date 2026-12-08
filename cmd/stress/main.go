// 独立压测/采样工具：大样本下验证两个验收阈值、幂等率与 goroutine 稳定性。
// 运行：go run ./cmd/stress
package main

import (
	"fmt"
	"os"
	"runtime"
	"sync"
	"sync/atomic"

	impl "gsb/batch67-go-game-dev-10"
)

type fireJob struct {
	req impl.FireRequest
	out chan impl.FireResult
}

func main() {
	cfg := impl.SpreadConfig{
		MaxPellets: 8, MaxRange: 500, ConeDegrees: 15,
		NearRange: 100, MidRange: 250,
		NearDamage: 10, MidDamage: 6, FarDamage: 1,
		PelletFloor: 2, TargetCap: 25,
	}
	r := impl.NewPelletSpreadResolver(cfg)
	must(r.RegisterTarget(impl.PelletTarget{ID: "W", AngleDeg: 0, HalfAngleDeg: 30, Distance: 50}))
	must(r.RegisterTarget(impl.PelletTarget{ID: "F", AngleDeg: 0, HalfAngleDeg: 30, Distance: 490}))
	must(r.RegisterTarget(impl.PelletTarget{ID: "O", AngleDeg: 0, HalfAngleDeg: 30, Distance: 600}))

	const weapons, rounds, resubmits = 24, 500, 10
	jobs := make(chan fireJob, weapons*rounds)

	// 单写协程按到达顺序分配单调帧并结算，模拟服务器帧时间线。
	var writer sync.WaitGroup
	writer.Add(1)
	go func() {
		defer writer.Done()
		frame := 0
		for job := range jobs {
			frame++
			req := job.req
			req.Frame = frame
			res, err := r.Fire(req)
			if err != nil {
				fmt.Println("fire error:", err)
				os.Exit(1)
			}
			job.out <- res
		}
	}()

	var violations int64
	var idempotent, totalChecks int64
	var wg sync.WaitGroup

	for w := 0; w < weapons; w++ {
		weapon := fmt.Sprintf("gun-%d", w)
		wg.Add(1)
		go func() {
			defer wg.Done()
			first := make([]impl.FireResult, rounds)
			for seq := 0; seq < rounds; seq++ {
				out := make(chan impl.FireResult, 1)
				jobs <- fireJob{
					req: impl.FireRequest{WeaponID: weapon, ShotSeq: seq, PelletCount: 1 + seq%8},
					out: out,
				}
				res := <-out
				first[seq] = res
				audit(res, &violations)
			}

			// 并发重放：任意非单调帧号，验证幂等优先且 100% 复现首次分布。
			for k := 0; k < resubmits; k++ {
				for seq := 0; seq < rounds; seq++ {
					dup, err := r.Fire(impl.FireRequest{
						Frame: k % 3, WeaponID: weapon, ShotSeq: seq, PelletCount: 1 + seq%8,
					})
					if err != nil {
						fmt.Println("replay error:", err)
						os.Exit(1)
					}
					atomic.AddInt64(&totalChecks, 1)
					if sameResult(dup, first[seq]) {
						atomic.AddInt64(&idempotent, 1)
					} else {
						atomic.AddInt64(&violations, 1)
					}
				}
			}
		}()
	}
	wg.Wait()
	close(jobs)
	writer.Wait()

	before := runtime.NumGoroutine()
	runtime.GC()
	after := runtime.NumGoroutine()

	stats := r.Stats()
	rate := 100.0 * float64(idempotent) / float64(totalChecks)
	fmt.Printf("shots=%d settled=%d pellets=%d hits=%d discarded=%d capped=%d\n",
		stats.Shots, stats.Settled, stats.Pellets, stats.Hits, stats.Discarded, stats.CappedShots)
	fmt.Printf("idempotent=%d/%d (%.4f%%)\n", idempotent, totalChecks, rate)
	fmt.Printf("budget/bookkeeping violations=%d\n", violations)
	fmt.Printf("goroutines before GC=%d after GC=%d\n", before, after)

	if violations != 0 || idempotent != totalChecks || rate < 100.0 {
		os.Exit(1)
	}
}

func audit(res impl.FireResult, violations *int64) {
	if len(res.Pellets) == 0 {
		atomic.AddInt64(violations, 1)
	}
	droppedEntries := 0
	rawByTarget := map[string]int{}
	for _, p := range res.Pellets {
		if p.Discarded {
			droppedEntries++
			continue
		}
		rawByTarget[p.TargetID] += p.Damage
	}
	overflow := 0
	capTotal := 0
	for _, total := range res.Totals {
		if total.Damage > 25 {
			atomic.AddInt64(violations, 1) // 目标一：越界
		}
		if raw := rawByTarget[total.TargetID]; raw > 25 {
			overflow += raw - 25
		}
		capTotal += total.Damage
	}
	if res.Discarded != droppedEntries+overflow {
		atomic.AddInt64(violations, 1) // 丢弃数与（超射程条目+封顶溢出）不一致
	}
	if capTotal > 25*len(res.Totals) {
		atomic.AddInt64(violations, 1)
	}
}

func sameResult(a, b impl.FireResult) bool {
	if a.ShotSeq != b.ShotSeq || a.WeaponID != b.WeaponID || a.Discarded != b.Discarded ||
		a.Capped != b.Capped || len(a.Pellets) != len(b.Pellets) || len(a.Totals) != len(b.Totals) {
		return false
	}
	for i := range a.Pellets {
		if a.Pellets[i] != b.Pellets[i] {
			return false
		}
	}
	for i := range a.Totals {
		if a.Totals[i] != b.Totals[i] {
			return false
		}
	}
	return true
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}
