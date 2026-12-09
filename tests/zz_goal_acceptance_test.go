package task

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-game-skill-cooldown-ledger"
)

func zzGoalCooldownConfig() impl.CooldownConfig {
	return impl.CooldownConfig{MaxSkills: 8192, MaxCharges: 8, RegenTicks: 10, MaxScanSteps: 32}
}

// 任务书 verification[0]+[2]：tick100 用尽两层 -> tick105 快照装回 ->
// 105 仍零层且下次回补 110；109 仍零层；110 回一层且下次 120；120 回第二层封顶；130 保持两层。
func TestGoalRestartReplayKeepsCoolingCursor(t *testing.T) {
	build := func() *impl.SkillCooldownLedger {
		l := impl.NewSkillCooldownLedger(impl.CooldownConfig{MaxSkills: 16, MaxCharges: 3, RegenTicks: 10, MaxScanSteps: 32})
		if err := l.AdvanceTo(100); err != nil {
			t.Fatal(err)
		}
		if err := l.RegisterSkill(impl.SkillSpec{SkillID: "ember", MaxCharges: 2, RegenTicks: 10}); err != nil {
			t.Fatal(err)
		}
		if _, err := l.Use("ember"); err != nil {
			t.Fatal(err)
		}
		if _, err := l.Use("ember"); err != nil {
			t.Fatal(err)
		}
		if err := l.AdvanceTo(105); err != nil {
			t.Fatal(err)
		}
		return l
	}

	checkReplay := func(t *testing.T, l *impl.SkillCooldownLedger) {
		status, err := l.Ready("ember")
		if err != nil {
			t.Fatal(err)
		}
		if status.Charges != 0 || status.Ready || status.NextChargeTick != 110 {
			t.Fatalf("at 105 after restore = %+v, want 0/false/110", status)
		}
		if err := l.AdvanceTo(109); err != nil {
			t.Fatal(err)
		}
		status, _ = l.Ready("ember")
		if status.Charges != 0 || status.NextChargeTick != 110 {
			t.Fatalf("at 109 = %+v, want 0/110", status)
		}
		if err := l.AdvanceTo(110); err != nil {
			t.Fatal(err)
		}
		status, _ = l.Ready("ember")
		if status.Charges != 1 || !status.Ready || status.NextChargeTick != 120 {
			t.Fatalf("at 110 = %+v, want 1/true/120", status)
		}
		if err := l.AdvanceTo(120); err != nil {
			t.Fatal(err)
		}
		status, _ = l.Ready("ember")
		if status.Charges != 2 || !status.Ready || status.NextChargeTick != 0 {
			t.Fatalf("at 120 = %+v, want capped 2/true/0", status)
		}
		if err := l.AdvanceTo(130); err != nil {
			t.Fatal(err)
		}
		status, _ = l.Ready("ember")
		if status.Charges != 2 || status.NextChargeTick != 0 {
			t.Fatalf("at 130 = %+v, want still capped 2", status)
		}
	}

	src := build()
	data, err := src.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := impl.NewSkillCooldownLedger(impl.CooldownConfig{MaxSkills: 32, MaxCharges: 5, RegenTicks: 4, MaxScanSteps: 32})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got := restored.Generation(); got != src.Generation()+1 {
		t.Fatalf("generation = %d, want %d", got, src.Generation()+1)
	}
	if restored.NowTick() != 105 {
		t.Fatalf("restored tick = %d, want 105", restored.NowTick())
	}
	checkReplay(t, restored)

	same := build()
	data2, _ := same.Snapshot()
	genBefore := same.Generation()
	if err := same.Restore(data2); err != nil {
		t.Fatal(err)
	}
	if same.Generation() != genBefore+1 {
		t.Fatalf("same-ledger generation = %d, want %d", same.Generation(), genBefore+1)
	}
	checkReplay(t, same)
}

// 任务书 verification[1]：仅剩一层时多路并发，恰好等于剩余层数的成功，
// 其余返回 ErrNoCharge，最终层数为 0 且不为负。
func TestGoalConcurrentSameSkillNoOverDeduct(t *testing.T) {
	for _, setup := range []struct {
		name       string
		maxCharges int
		usesBefore int
	}{
		{"one-of-two", 2, 1},
		{"single-charge", 1, 0},
		{"one-of-five", 5, 4},
	} {
		t.Run(setup.name, func(t *testing.T) {
			l := impl.NewSkillCooldownLedger(zzGoalCooldownConfig())
			if err := l.AdvanceTo(100); err != nil {
				t.Fatal(err)
			}
			spec := impl.SkillSpec{SkillID: "same", MaxCharges: setup.maxCharges, RegenTicks: 10}
			if err := l.RegisterSkill(spec); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < setup.usesBefore; i++ {
				if _, err := l.Use("same"); err != nil {
					t.Fatalf("pre-use %d: %v", i, err)
				}
			}
			remaining := setup.maxCharges - setup.usesBefore
			const workers = 32
			var wg sync.WaitGroup
			var successes, noCharge, otherErrs int64
			start := make(chan struct{})
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					_, err := l.Use("same")
					switch {
					case err == nil:
						atomic.AddInt64(&successes, 1)
					case errors.Is(err, impl.ErrNoCharge):
						atomic.AddInt64(&noCharge, 1)
					default:
						atomic.AddInt64(&otherErrs, 1)
						t.Errorf("unexpected Use error: %v", err)
					}
				}()
			}
			close(start)
			wg.Wait()
			if successes != int64(remaining) {
				t.Fatalf("successes = %d, want %d (remaining charges)", successes, remaining)
			}
			if noCharge != int64(workers-remaining) {
				t.Fatalf("noCharge = %d, want %d", noCharge, workers-remaining)
			}
			if otherErrs != 0 {
				t.Fatalf("other errors = %d", otherErrs)
			}
			stored, ok := l.Lookup("same")
			if !ok || stored.Charges != 0 {
				t.Fatalf("final state = %+v/%v, want 0 charges", stored, ok)
			}
			stats := l.Stats()
			if stats.Uses != setup.usesBefore+remaining {
				t.Fatalf("Uses = %d, want %d", stats.Uses, setup.usesBefore+remaining)
			}
			if stats.RejectedUses != workers-remaining {
				t.Fatalf("RejectedUses = %d, want %d", stats.RejectedUses, workers-remaining)
			}
		})
	}
}

// 目标二：8192 技能下每次 Ready 比较 <=32，且单次调用分配 <=1（实测应为 0）。
func TestGoalReadyComparisonAndAllocBudget(t *testing.T) {
	l := impl.NewSkillCooldownLedger(impl.CooldownConfig{MaxSkills: 8192, MaxCharges: 1, RegenTicks: 10, MaxScanSteps: 32})
	if err := l.AdvanceTo(100); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8192; i++ {
		id := fmt.Sprintf("skill-%04d", i)
		if err := l.RegisterSkill(impl.SkillSpec{SkillID: id, MaxCharges: 1, RegenTicks: 10}); err != nil {
			t.Fatalf("register %s: %v", id, err)
		}
	}
	maxComparisons := 0
	for i := 0; i < 8192; i++ {
		id := fmt.Sprintf("skill-%04d", i)
		status, err := l.Ready(id)
		if err != nil {
			t.Fatalf("Ready(%s): %v", id, err)
		}
		if !status.Ready || status.Charges != 1 {
			t.Fatalf("Ready(%s) = %+v", id, status)
		}
		got := l.Stats().LastReadyComparisons
		if got > 32 {
			t.Fatalf("comparisons for %s = %d > 32", id, got)
		}
		if got > maxComparisons {
			maxComparisons = got
		}
	}
	t.Logf("max binary-search comparisons across 8192 hits = %d", maxComparisons)

	allocs := testing.AllocsPerRun(300, func() {
		_, err := l.Ready("skill-4096")
		if err != nil {
			t.Fatalf("Ready in alloc probe: %v", err)
		}
	})
	t.Logf("Ready allocs/op = %.3f", allocs)
	if allocs > 1 {
		t.Fatalf("Ready allocated %.2f per call, want at most 1", allocs)
	}

	useAllocs := testing.AllocsPerRun(300, func() {
		// The first call consumes the only charge; later calls return
		// ErrNoCharge. Both paths stay allocation-free.
		_, _ = l.Use("skill-0001")
	})
	t.Logf("Use allocs/op (first probe consumes the charge) = %.3f", useAllocs)
	if useAllocs > 1 {
		t.Fatalf("Use allocated %.2f per call, want at most 1", useAllocs)
	}
}

// 快照语义损坏（合法 JSON 但内容不一致）必须整次拒绝且账本逐项不变。
func TestGoalSnapshotSemanticRejectionAtomic(t *testing.T) {
	l := impl.NewSkillCooldownLedger(impl.CooldownConfig{MaxSkills: 16, MaxCharges: 3, RegenTicks: 10, MaxScanSteps: 32})
	if err := l.AdvanceTo(100); err != nil {
		t.Fatal(err)
	}
	if err := l.RegisterSkill(impl.SkillSpec{SkillID: "fireball", MaxCharges: 2, RegenTicks: 10}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Use("fireball"); err != nil {
		t.Fatal(err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	genBefore := l.Generation()
	statsBefore := l.Stats()

	tampered := map[string][]byte{
		"bad-magic": []byte(`{"magic":"nope","version":1,"tick":100,"stats":{"Skills":1},"skills":[]}`),
		"trailing-junk": func() []byte {
			out := append([]byte{}, data...)
			return append(out, 0)
		}(),
		"raw-negative": []byte(`{"magic":"gsb/skill-cooldown-ledger","version":1,"tick":100,"generation":1,"stats":{"NowTick":100,"Generation":1,"Skills":1,"Uses":1},"skills":[{"skill_id":"x","max_charges":2,"regen_ticks":10,"charges":-1,"next_charge_tick":110}]}`),
		"duplicate-ids": []byte(`{"magic":"gsb/skill-cooldown-ledger","version":1,"tick":100,"generation":1,"stats":{"NowTick":100,"Generation":1,"Skills":2},"skills":[
{"skill_id":"x","max_charges":1,"regen_ticks":10,"charges":1,"next_charge_tick":0},
{"skill_id":"x","max_charges":1,"regen_ticks":10,"charges":1,"next_charge_tick":0}]}`),
		"full-with-cursor":     []byte(`{"magic":"gsb/skill-cooldown-ledger","version":1,"tick":100,"generation":1,"stats":{"NowTick":100,"Generation":1,"Skills":1},"skills":[{"skill_id":"x","max_charges":2,"regen_ticks":10,"charges":2,"next_charge_tick":110}]}`),
		"empty-cursor":         []byte(`{"magic":"gsb/skill-cooldown-ledger","version":1,"tick":100,"generation":1,"stats":{"NowTick":100,"Generation":1,"Skills":1},"skills":[{"skill_id":"x","max_charges":2,"regen_ticks":10,"charges":0,"next_charge_tick":0}]}`),
		"stats-count-mismatch": []byte(`{"magic":"gsb/skill-cooldown-ledger","version":1,"tick":100,"generation":1,"stats":{"NowTick":100,"Generation":1,"Skills":9},"skills":[{"skill_id":"x","max_charges":1,"regen_ticks":10,"charges":1,"next_charge_tick":0}]}`),
	}
	for name, bad := range tampered {
		if err := l.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("%s: Restore error = %v, want ErrBadSnapshot", name, err)
		}
	}
	if l.Generation() != genBefore {
		t.Fatalf("generation changed after rejected restores: %d vs %d", l.Generation(), genBefore)
	}
	if got := l.Stats(); got != statsBefore {
		t.Fatalf("stats changed after rejected restores:\nbefore=%+v\nafter =%+v", statsBefore, got)
	}
	if _, ok := l.Lookup("fireball"); !ok {
		t.Fatal("skill lost after rejected restores")
	}
	status, err := l.Ready("fireball")
	if err != nil {
		t.Fatal(err)
	}
	if status.Charges != 1 || status.NextChargeTick != 110 {
		t.Fatalf("fireball after rejections = %+v, want original 1/110", status)
	}
}

// 长时间错位场景：多种间隔交错用尽，恢复顺序必须只由各自游标决定。
func TestGoalStaggeredRecoveryOracle(t *testing.T) {
	l := impl.NewSkillCooldownLedger(impl.CooldownConfig{MaxSkills: 64, MaxCharges: 3, RegenTicks: 1, MaxScanSteps: 32})
	intervals := []uint64{3, 7, 5, 11, 2, 13, 4, 9}
	ids := make([]string, len(intervals))
	for i, r := range intervals {
		id := fmt.Sprintf("s-%02d", i)
		ids[i] = id
		if err := l.RegisterSkill(impl.SkillSpec{SkillID: id, MaxCharges: 3, RegenTicks: r}); err != nil {
			t.Fatal(err)
		}
		for k := 0; k < 3; k++ {
			if _, err := l.Use(id); err != nil {
				t.Fatal(err)
			}
		}
	}
	for tick := uint64(1); tick <= 40; tick++ {
		if err := l.AdvanceTo(tick); err != nil {
			t.Fatal(err)
		}
		for i, id := range ids {
			r := intervals[i]
			got, err := l.Ready(id)
			if err != nil {
				t.Fatal(err)
			}
			wantCharges := int(tick / r)
			if wantCharges > 3 {
				wantCharges = 3
			}
			if got.Charges != wantCharges {
				t.Fatalf("tick %d %s r=%d: charges=%d want %d (status=%+v)", tick, id, r, got.Charges, wantCharges, got)
			}
		}
	}
}

// 高频同技能竞争压测：多轮屏障并发，计数始终精确、无负层、无 panic。
func TestGoalSameSkillStressRepeated(t *testing.T) {
	for round := 0; round < 200; round++ {
		l := impl.NewSkillCooldownLedger(zzGoalCooldownConfig())
		if err := l.AdvanceTo(1); err != nil {
			t.Fatal(err)
		}
		const maxCharges = 4
		if err := l.RegisterSkill(impl.SkillSpec{SkillID: "k", MaxCharges: maxCharges, RegenTicks: 1000}); err != nil {
			t.Fatal(err)
		}
		const workers = 64
		var wg sync.WaitGroup
		var success int64
		start := make(chan struct{})
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if _, err := l.Use("k"); err == nil {
					atomic.AddInt64(&success, 1)
				}
			}()
		}
		close(start)
		wg.Wait()
		if success != maxCharges {
			t.Fatalf("round %d: successes = %d, want %d", round, success, maxCharges)
		}
		stored, _ := l.Lookup("k")
		if stored.Charges != 0 {
			t.Fatalf("round %d: charges = %d, want 0", round, stored.Charges)
		}
	}
}
