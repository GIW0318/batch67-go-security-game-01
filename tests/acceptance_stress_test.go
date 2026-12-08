package task

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-game-dev-10"
)

// 目标一：同一目标总伤害不超过 TargetCap，溢出计入丢弃，逐丸保留原始伤害。
func TestAcceptanceTargetCapBudget(t *testing.T) {
	r := newResolver()
	registerTarget(t, r, "W", 0, 30, 50)

	// 8 颗近距弹丸，每颗 10 点，原始 80 点，封顶 25。
	result := mustFire(t, r, 0, "shotgun", 1, 8)
	if len(result.Pellets) != 8 {
		t.Fatalf("pellet entries = %d, want 8", len(result.Pellets))
	}
	raw := 0
	for _, pellet := range result.Pellets {
		if pellet.Discarded || pellet.Damage != 10 {
			t.Fatalf("pellet = %+v, want original 10-damage hit retained", pellet)
		}
		raw += pellet.Damage
	}
	if raw != 80 {
		t.Fatalf("raw pellet damage = %d, want 80 preserved per pellet", raw)
	}
	if len(result.Totals) != 1 {
		t.Fatalf("totals = %+v, want one target", result.Totals)
	}
	total := result.Totals[0]
	if total.Damage != 25 || !total.Capped || !result.Capped {
		t.Fatalf("cap total = %+v/%v, want 25 and capped flag", total, result.Capped)
	}
	// 越界 0 点：封顶外 55 点全部计入丢弃，且没有转移给其他目标。
	if result.Discarded != 55 {
		t.Fatalf("discarded points = %d, want 55 overflow points", result.Discarded)
	}
	if r.Stats().CappedShots != 1 || r.Stats().Discarded != 55 {
		t.Fatalf("stats = %+v, want one capped shot with 55 discarded points", r.Stats())
	}
	// 多次重复提交，预算始终一致。
	for i := 0; i < 5; i++ {
		again := mustFire(t, r, 0, "shotgun", 1, 8)
		if again.Totals[0].Damage != 25 || again.Discarded != 55 {
			t.Fatalf("repeat %d broke the cap budget: %+v", i, again)
		}
	}
}

// 多目标封顶互不转移：两个目标各自独立封顶。
func TestAcceptanceCapsDoNotTransferAcrossTargets(t *testing.T) {
	r := newResolver()
	registerTarget(t, r, "A", -30, 5, 50)
	registerTarget(t, r, "B", 30, 5, 50)

	result := mustFire(t, r, 0, "shotgun", 7, 8)
	sum := 0
	seen := map[string]bool{}
	for _, total := range result.Totals {
		if total.Damage > spreadCfg.TargetCap {
			t.Fatalf("target %s damage %d exceeds cap", total.TargetID, total.Damage)
		}
		seen[total.TargetID] = true
		sum += total.Damage
	}
	for _, pellet := range result.Pellets {
		if pellet.Discarded {
			continue
		}
		if !seen[pellet.TargetID] {
			t.Fatalf("pellet target %s missing from totals", pellet.TargetID)
		}
	}
	if sum > spreadCfg.TargetCap*len(seen) {
		t.Fatalf("aggregate %d over global budget", sum)
	}
}

// 目标二：超射程弹丸丢弃且条目不缺，丢弃数与超射程数严格一致。
func TestAcceptanceOutOfRangeBookkeeping(t *testing.T) {
	r := newResolver()
	registerTarget(t, r, "O", 0, 30, 600) // 超出 MaxRange=500
	result := mustFire(t, r, 0, "gun", 1, 5)
	if len(result.Pellets) != 5 {
		t.Fatalf("pellet entries = %d, want 5", len(result.Pellets))
	}
	outOfRange := 0
	for _, pellet := range result.Pellets {
		if !pellet.Discarded || pellet.TargetID != "" || pellet.Damage != 0 {
			t.Fatalf("pellet = %+v, want marked discard with empty target and zero damage", pellet)
		}
		outOfRange++
	}
	if result.Discarded != outOfRange || result.Discarded != 5 {
		t.Fatalf("discarded = %d vs out-of-range pellets %d", result.Discarded, outOfRange)
	}
	if len(result.Totals) != 0 {
		t.Fatalf("totals = %+v, want none for fully discarded shot", result.Totals)
	}

	// 混合：部分命中、部分无目标可扫到，条目数仍等于弹丸总数。
	r2 := newResolver()
	registerTarget(t, r2, "W", 0, 1, 50)
	mixed := mustFire(t, r2, 0, "gun", 2, 8)
	if len(mixed.Pellets) != 8 {
		t.Fatalf("mixed pellet entries = %d, want 8", len(mixed.Pellets))
	}
	dropped := 0
	for _, pellet := range mixed.Pellets {
		if pellet.Discarded {
			dropped++
		}
	}
	if mixed.Discarded != dropped {
		t.Fatalf("discarded counter %d != discarded entries %d", mixed.Discarded, dropped)
	}
}

// 目标二：同序号重复提交 100% 返回首次分布，跨快照恢复同样成立。
func TestAcceptanceIdempotencyUnderResubmitAndRestore(t *testing.T) {
	r := newResolver()
	registerTarget(t, r, "W", 0, 30, 50)
	registerTarget(t, r, "O", 0, 30, 600)
	original := mustFire(t, r, 0, "rifle", 42, 7)

	for i := 0; i < 50; i++ {
		dup := mustFire(t, r, 0, "rifle", 42, 7)
		if !equalResults(dup, original) {
			t.Fatalf("resubmit %d drifted: %+v vs %+v", i, dup, original)
		}
	}
	if r.SettledShots() != 1 {
		t.Fatalf("settled = %d, want 1", r.SettledShots())
	}

	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	restored := newResolver()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("restore: %v", err)
	}
	again := mustFire(t, restored, 0, "rifle", 42, 7)
	if !equalResults(again, original) {
		t.Fatalf("post-restore resubmit drifted: %+v vs %+v", again, original)
	}
	if restored.SettledShots() != 1 {
		t.Fatalf("restored settled = %d, want 1", restored.SettledShots())
	}
}

// 刁钻边界：空值、重复、越界、时序交错。
func TestAcceptanceEdgeCases(t *testing.T) {
	r := newResolver()

	if _, err := r.Fire(impl.FireRequest{}); err != impl.ErrInvalidRequest {
		t.Fatalf("empty request error = %v", err)
	}
	if err := r.Restore(nil); err != impl.ErrBadSnapshot {
		t.Fatalf("nil restore = %v", err)
	}
	if err := r.Restore([]byte("{bad")); err != impl.ErrBadSnapshot {
		t.Fatalf("garbage restore = %v", err)
	}
	registerTarget(t, r, "W", 0, 30, 50)

	// 帧回退即使序号相同也先拦截。
	mustFire(t, r, 9, "gun", 1, 2)
	if _, err := r.Fire(impl.FireRequest{Frame: 8, WeaponID: "gun", ShotSeq: 2, PelletCount: 2}); err != impl.ErrFrameRegression {
		t.Fatalf("regression error = %v", err)
	}
	// 同帧不同序号合法，帧保持单调。
	mustFire(t, r, 9, "gun", 2, 2)
	if r.Frame() != 9 {
		t.Fatalf("frame = %d, want 9", r.Frame())
	}
	// 同序号不同武器互不干扰。
	mustFire(t, r, 10, "other", 1, 3)
	if r.SettledShots() != 3 {
		t.Fatalf("settled = %d, want 3", r.SettledShots())
	}
	// 删除目标后新射击全部丢弃但仍占序号。
	if err := r.RemoveTarget("W"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	dropped := mustFire(t, r, 11, "gun", 3, 4)
	if dropped.Discarded != 4 || len(dropped.Pellets) != 4 {
		t.Fatalf("post-removal shot = %+v", dropped)
	}
}

// 远段衰减跌破 PelletFloor 归零，但条目保留且不算越界丢弃之外的额外计数。
func TestAcceptanceFarFloorZeroesDamage(t *testing.T) {
	r := newResolver()
	// 490 落在远段且接近 MaxRange=500，线性衰减 6->1 跌破 floor=2，归零。
	registerTarget(t, r, "F", 0, 30, 490)
	result := mustFire(t, r, 0, "gun", 1, 4)
	if len(result.Pellets) != 4 {
		t.Fatalf("entries = %d, want 4", len(result.Pellets))
	}
	for _, pellet := range result.Pellets {
		if pellet.Discarded || pellet.TargetID != "F" {
			t.Fatalf("far pellet = %+v, want in-range retained entry", pellet)
		}
		if pellet.Damage != 0 {
			t.Fatalf("far damage = %d, want 0 after crossing the floor", pellet.Damage)
		}
	}
	if result.Discarded != 0 {
		t.Fatalf("discarded = %d, want 0 for in-range pellets", result.Discarded)
	}
}

// 并发在线稳定性：多协程混合注册、开火、重复提交、快照、统计，race 下无崩溃/死锁。
func TestAcceptanceConcurrentStress(t *testing.T) {
	r := newResolver()
	registerTarget(t, r, "W", 0, 30, 50)

	var spinWg sync.WaitGroup
	var failures int64
	workers := runtime.NumCPU() * 4
	if workers > 16 {
		workers = 16
	}
	const rounds = 200

	type fireJob struct {
		req impl.FireRequest
		out chan impl.FireResult
	}
	jobs := make(chan fireJob, workers*rounds)

	// 单写协程：所有开火按到达顺序处理并分配单调帧号，模拟服务器帧时间线。
	var writerWg sync.WaitGroup
	writerWg.Add(1)
	go func() {
		defer writerWg.Done()
		frame := 0
		for job := range jobs {
			frame++
			req := job.req
			req.Frame = frame
			result, err := r.Fire(req)
			if err != nil {
				atomic.AddInt64(&failures, 1)
				close(job.out)
				continue
			}
			job.out <- result
		}
	}()

	// 多武器协程并发提交首发，各自收集首次分布。
	var workerWg sync.WaitGroup
	first := make([]map[int]impl.FireResult, workers)
	for w := 0; w < workers; w++ {
		weapon := fmt.Sprintf("w%d", w)
		first[w] = map[int]impl.FireResult{}
		workerWg.Add(1)
		go func() {
			defer workerWg.Done()
			for seq := 0; seq < rounds; seq++ {
				out := make(chan impl.FireResult, 1)
				jobs <- fireJob{
					req: impl.FireRequest{WeaponID: weapon, ShotSeq: seq, PelletCount: 1 + seq%spreadCfg.MaxPellets},
					out: out,
				}
				result, ok := <-out
				if !ok {
					atomic.AddInt64(&failures, 1)
					return
				}
				stored, found := r.ShotResult(weapon, seq)
				if !found || !equalResults(stored, result) {
					atomic.AddInt64(&failures, 1)
					return
				}
				first[w][seq] = result
			}
		}()
	}
	workerWg.Wait()
	close(jobs)
	writerWg.Wait()

	if r.SettledShots() != workers*rounds {
		t.Fatalf("settled = %d, want %d", r.SettledShots(), workers*rounds)
	}

	// 重复提交阶段：所有协程直接并发重放（帧号任意），必须逐字段等于首次分布。
	for w := 0; w < workers; w++ {
		weapon := fmt.Sprintf("w%d", w)
		workerWg.Add(1)
		go func() {
			defer workerWg.Done()
			for seq := 0; seq < rounds; seq++ {
				dup, err := r.Fire(impl.FireRequest{
					Frame:       seq % 3, // 故意交错的非单调帧号，验证幂等优先
					WeaponID:    weapon,
					ShotSeq:     seq,
					PelletCount: 1 + seq%spreadCfg.MaxPellets,
				})
				if err != nil || !equalResults(dup, first[w][seq]) {
					atomic.AddInt64(&failures, 1)
					return
				}
			}
		}()
	}

	// 读与快照协程在重复提交期间持续并发，制造锁竞争与状态读取。
	stop := make(chan struct{})
	spinWg.Add(2)
	go func() {
		defer spinWg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				runtime.Gosched()
				r.Stats()
				r.Targets()
				if _, ok := r.LastShot(); !ok && r.SettledShots() > 0 {
					atomic.AddInt64(&failures, 1)
				}
			}
		}
	}()
	go func() {
		defer spinWg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				runtime.Gosched()
				data, err := r.Snapshot()
				if err != nil {
					atomic.AddInt64(&failures, 1)
					continue
				}
				clone := newResolver()
				if err := clone.Restore(data); err != nil {
					atomic.AddInt64(&failures, 1)
				}
			}
		}
	}()

	// 目标增删与开火并发，验证 sweep 表在变更下不崩溃、不脏读。
	spinWg.Add(1)
	go func() {
		defer spinWg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
				runtime.Gosched()
				id := fmt.Sprintf("dyn%d", i%4)
				spec := impl.PelletTarget{ID: id, AngleDeg: 0, HalfAngleDeg: 30, Distance: 50 + i%400}
				if err := r.RegisterTarget(spec); err != nil && err != impl.ErrDuplicateTarget {
					atomic.AddInt64(&failures, 1)
				}
				if i%2 == 0 {
					if err := r.RemoveTarget(id); err != nil && err != impl.ErrUnknownTarget {
						atomic.AddInt64(&failures, 1)
					}
				}
			}
		}
	}()

	workerWg.Wait()
	close(stop)
	spinWg.Wait()

	if failures != 0 {
		t.Fatalf("concurrent stress had %d failures", failures)
	}
	if r.SettledShots() != workers*rounds {
		t.Fatalf("settled after replay = %d, want %d", r.SettledShots(), workers*rounds)
	}
}

func equalResults(a, b impl.FireResult) bool {
	if a.Frame != b.Frame || a.WeaponID != b.WeaponID || a.ShotSeq != b.ShotSeq ||
		a.Discarded != b.Discarded || a.Capped != b.Capped ||
		len(a.Pellets) != len(b.Pellets) || len(a.Totals) != len(b.Totals) {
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

// 自定义配置与零锥角鲁棒性：不除零、不越界，角度恒为 0。
func TestAcceptanceZeroConeAndCustomConfig(t *testing.T) {
	cfg := spreadCfg
	cfg.ConeDegrees = 0
	r := impl.NewPelletSpreadResolver(cfg)
	registerTarget(t, r, "W", 0, 1, 50)
	result := mustFire(t, r, 0, "gun", 1, 6)
	if len(result.Pellets) != 6 {
		t.Fatalf("entries = %d, want 6", len(result.Pellets))
	}
	for _, pellet := range result.Pellets {
		if pellet.AngleDeg != 0 {
			t.Fatalf("angle = %d, want 0 under zero cone", pellet.AngleDeg)
		}
	}

	// 全部弹丸落在无目标窗口：条目齐全且全部标记丢弃。
	cfg2 := spreadCfg
	r2 := impl.NewPelletSpreadResolver(cfg2)
	registerTarget(t, r2, "SIDE", 90, 1, 50)
	miss := mustFire(t, r2, 0, "gun", 1, 8)
	if len(miss.Pellets) != 8 || miss.Discarded != 8 {
		t.Fatalf("miss shot = %+v, want 8 discarded entries", miss)
	}
	if miss.Capped || len(miss.Totals) != 0 {
		t.Fatalf("miss shot totals = %+v capped=%v", miss.Totals, miss.Capped)
	}
}
