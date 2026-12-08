package verify

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-game-dev-19"
)

// TestConcurrentMixedStress runs 16 workers against one resolver with
// worker-private monotonic streams, a shared replay storm over cached hits,
// concurrent immunity toggles and EndSkill churn. It asserts no panic, no
// unexpected error and the exact runtime invariant StepTraceCount ==
// 2*Stats.Strikes under interleaving.
func TestConcurrentMixedStress(t *testing.T) {
	r := impl.NewCriticalHitEntropy(Cfg(37, 62, 1, 3, 3, 50, 100, 10))
	const workers = 16
	const perWorker = 400
	for worker := 0; worker < workers; worker++ {
		if err := r.RegisterAttacker(fmt.Sprintf("worker-%02d", worker)); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.RegisterAttacker("shared"); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterTarget("dummy", false); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterTarget("warden", true); err != nil {
		t.Fatal(err)
	}
	for seq := 1; seq <= 8; seq++ {
		if _, err := r.Strike(impl.CritHit{
			Attacker: "shared", Target: "dummy", Skill: "cut", HitSeq: seq, BaseDamage: 100,
		}); err != nil {
			t.Fatal(err)
		}
	}

	var unexpectedErrors, panics int64
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					atomic.AddInt64(&panics, 1)
					t.Errorf("worker-%02d panic: %v", id, recovered)
				}
			}()
			attackerID := fmt.Sprintf("worker-%02d", id)
			seq := 0
			for iteration := 0; iteration < perWorker; iteration++ {
				switch iteration % 10 {
				case 0, 1:
					_, err := r.Strike(impl.CritHit{
						Attacker: "shared", Target: "dummy", Skill: "cut",
						HitSeq: 1 + iteration%8, BaseDamage: 100,
					})
					if err != nil {
						atomic.AddInt64(&unexpectedErrors, 1)
					}
				case 2:
					if err := r.SetTargetImmune("warden", iteration%2 == 0); err != nil {
						atomic.AddInt64(&unexpectedErrors, 1)
					}
				case 3:
					if _, err := r.EndSkill(attackerID, "cut"); err != nil {
						atomic.AddInt64(&unexpectedErrors, 1)
					}
				default:
					seq++
					target := "dummy"
					if iteration%3 == 0 {
						target = "warden"
					}
					_, err := r.Strike(impl.CritHit{
						Attacker: attackerID, Target: target, Skill: "cut",
						HitSeq: seq, BaseDamage: 100 + iteration%500,
					})
					if err != nil {
						atomic.AddInt64(&unexpectedErrors, 1)
					}
				}
			}
		}(worker)
	}
	wg.Wait()

	if panics != 0 {
		t.Fatalf("concurrent stress panics=%d", panics)
	}
	if unexpectedErrors != 0 {
		t.Fatalf("concurrent stress unexpected errors=%d", unexpectedErrors)
	}
	stats := r.Stats()
	steps := r.StepTraceCount()
	if steps != 2*uint64(stats.Strikes) {
		t.Fatalf("step invariant broken under concurrency: steps=%d strikes=%d (want 2x)", steps, stats.Strikes)
	}
	t.Logf("CONCURRENT_MIXED workers=%d perWorker=%d stats=%+v steps=%d", workers, perWorker, stats, steps)
}

// TestConcurrentSnapshotInterleave hammers Snapshot/Restore while strikes
// are in flight; the mutex must keep the maps race-free and no call may
// panic. Run under -race in the verification script.
func TestConcurrentSnapshotInterleave(t *testing.T) {
	r := impl.NewCriticalHitEntropy(DefaultConfig())
	const strikers = 8
	for worker := 0; worker < strikers; worker++ {
		if err := r.RegisterAttacker(fmt.Sprintf("racer-%02d", worker)); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.RegisterTarget("dummy", false); err != nil {
		t.Fatal(err)
	}
	snapshot, err := r.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 300; i++ {
			if err := r.Restore(snapshot); err != nil {
				t.Errorf("concurrent Restore %d: %v", i, err)
				return
			}
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 300; i++ {
			if _, err := r.Snapshot(); err != nil {
				t.Errorf("concurrent Snapshot %d: %v", i, err)
				return
			}
		}
	}()
	for worker := 0; worker < strikers; worker++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			attackerID := fmt.Sprintf("racer-%02d", id)
			for seq := 1; seq <= 200; seq++ {
				_, _ = r.Strike(impl.CritHit{
					Attacker: attackerID, Target: "dummy", Skill: "cut",
					HitSeq: seq, BaseDamage: 10,
				})
			}
		}(worker)
	}
	wg.Wait()
}

// TestSoakRunnerShort exercises the shared timed soak runner at one second
// so the default go test run covers the soak machinery itself. The long
// 20s soak is executed by verify/cmd/critaudit and the verification script.
func TestSoakRunnerShort(t *testing.T) {
	report := RunSoak(timeSecond, 8)
	t.Logf("SOAK_SHORT ops=%d panics=%d unexpected=%d order=%d duplicates=%d goroutines %d->%d heap=%.2fMB noDeadlock=%v",
		report.Operations, report.Panics, report.UnexpectedErrs, report.OrderErrs, report.DuplicateHits,
		report.GoroutinesBefore, report.GoroutinesAfter, report.HeapAllocAfterMB, report.NoDeadlock)
	if report.Panics != 0 || report.UnexpectedErrs != 0 || !report.NoDeadlock {
		t.Fatalf("short soak failed: %+v", report)
	}
	if report.Operations < 1000 {
		t.Fatalf("soak only performed %d operations", report.Operations)
	}
}

const timeSecond = 1_000_000_000
