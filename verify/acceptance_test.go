package verify

import (
	"errors"
	"fmt"
	"math/rand"
	"runtime"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-dev-18"
)

func testCfg(perHit, perSec, frames, maxReduction int) impl.LifestealConfig {
	return impl.LifestealConfig{
		PerHitCap:           perHit,
		PerSecondCap:        perSec,
		WindowFrames:        frames,
		MaxReductionPercent: maxReduction,
	}
}

// errKind reduces an error to the sentinel class the contract promises.
func errKind(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, impl.ErrInvalidRequest):
		return impl.ErrInvalidRequest
	case errors.Is(err, impl.ErrActorExists):
		return impl.ErrActorExists
	case errors.Is(err, impl.ErrActorUnknown):
		return impl.ErrActorUnknown
	case errors.Is(err, impl.ErrSourceExists):
		return impl.ErrSourceExists
	case errors.Is(err, impl.ErrSourceUnknown):
		return impl.ErrSourceUnknown
	case errors.Is(err, impl.ErrEventOrder):
		return impl.ErrEventOrder
	case errors.Is(err, impl.ErrBadSnapshot):
		return impl.ErrBadSnapshot
	default:
		return fmt.Errorf("unexpected error: %v", err)
	}
}

func assertSameErr(t *testing.T, where string, got, want error) {
	t.Helper()
	gk, wk := errKind(got), errKind(want)
	if (gk == nil) != (wk == nil) || (gk != nil && wk != nil && !errors.Is(gk, wk)) {
		t.Fatalf("%s: error mismatch: real=%v (%v) oracle=%v (%v)", where, got, gk, want, wk)
	}
}

// runRandomScenario drives the real warden and the independent oracle through
// the same seeded operation script and requires exact agreement at every
// step: result fields, error class, stats and every actor health.
func runRandomScenario(t *testing.T, seed int64, cfg impl.LifestealConfig, ops int) {
	t.Helper()
	rng := rand.New(rand.NewSource(seed))
	w := impl.NewLifestealConversionWarden(cfg)
	o := NewOracle(cfg)

	actorIDs := []string{"hero", "mage", "rogue"}
	sourceIDs := []string{"blade", "staff", "bow"}
	targetPool := []string{"dummy", "warden", "boss", "shielded-target"}

	for _, id := range actorIDs {
		max := 1 + rng.Intn(400)
		if err := w.RegisterActor(id, max); err != nil {
			t.Fatalf("register actor %s: %v", id, err)
		}
		if err := o.RegisterActor(id, max); err != nil {
			t.Fatalf("oracle register actor %s: %v", id, err)
		}
	}
	for _, id := range sourceIDs {
		rate := rng.Intn(101)
		if err := w.RegisterSource(id, rate); err != nil {
			t.Fatalf("register source %s: %v", id, err)
		}
		if err := o.RegisterSource(id, rate); err != nil {
			t.Fatalf("oracle register source %s: %v", id, err)
		}
	}
	// Mark some targets immune (including an unregistered one).
	for _, id := range targetPool {
		if rng.Intn(3) == 0 {
			if err := w.SetTargetImmune(id, true); err != nil {
				t.Fatalf("immune %s: %v", id, err)
			}
			if err := o.SetTargetImmune(id, true); err != nil {
				t.Fatalf("oracle immune %s: %v", id, err)
			}
		}
	}

	highSeq := 0
	eventN := 0
	var previous []impl.DamageEvent

	for step := 0; step < ops; step++ {
		switch rng.Intn(100) {
		case 0: // set health
			id := actorIDs[rng.Intn(len(actorIDs))]
			a := o.Actors[id]
			switch rng.Intn(4) {
			case 0:
				cur := -1 - rng.Intn(5)
				assertSameErr(t, "SetHealth-neg", w.SetHealth(id, cur), o.SetHealth(id, cur))
			case 1:
				cur := a.MaxHealth + 1 + rng.Intn(10)
				assertSameErr(t, "SetHealth-over", w.SetHealth(id, cur), o.SetHealth(id, cur))
			default:
				cur := rng.Intn(a.MaxHealth + 1)
				if err := w.SetHealth(id, cur); err != nil {
					t.Fatalf("SetHealth(%s,%d): %v", id, cur, err)
				}
				if err := o.SetHealth(id, cur); err != nil {
					t.Fatalf("oracle SetHealth: %v", err)
				}
			}
		case 1: // heal reduction
			id := actorIDs[rng.Intn(len(actorIDs))]
			pct := rng.Intn(121) - 10 // include out-of-range
			assertSameErr(t, "SetHealReduction", w.SetHealReduction(id, pct), o.SetHealReduction(id, pct))
		case 2: // advance frame
			n := rng.Intn(6)
			if rng.Intn(20) == 0 {
				n = -1
			}
			rw, ew := w.AdvanceFrame(n)
			ro, eo := o.AdvanceFrame(n)
			assertSameErr(t, "AdvanceFrame", ew, eo)
			if ew == nil && rw != ro {
				t.Fatalf("AdvanceFrame(%d) rolled=%d oracle=%d", n, rw, ro)
			}
		case 3: // duplicate registration faults
			id := actorIDs[rng.Intn(len(actorIDs))]
			assertSameErr(t, "dup actor", w.RegisterActor(id, 10), o.RegisterActor(id, 10))
			sid := sourceIDs[rng.Intn(len(sourceIDs))]
			assertSameErr(t, "dup source", w.RegisterSource(sid, 10), o.RegisterSource(sid, 10))
		default: // settle one event
			mode := rng.Intn(100)
			var ev impl.DamageEvent
			where := fmt.Sprintf("seed=%d step=%d", seed, step)

			switch {
			case mode < 10 && len(previous) > 0: // exact duplicate replay
				ev = previous[rng.Intn(len(previous))]
			case mode < 20: // order violation with a fresh id and stale seq
				eventN++
				ev = impl.DamageEvent{
					EventID:    fmt.Sprintf("fault-order-%d", eventN),
					AttackerID: actorIDs[rng.Intn(len(actorIDs))],
					SourceID:   sourceIDs[rng.Intn(len(sourceIDs))],
					TargetID:   targetPool[rng.Intn(len(targetPool))],
					Amount:     1 + rng.Intn(200),
					Shielded:   rng.Intn(80),
					LifeBefore: rng.Intn(250),
					Sequence:   highSeq, // equal to last accepted -> order error
				}
			case mode < 28: // request validation fault
				eventN++
				ev = impl.DamageEvent{
					EventID:    fmt.Sprintf("fault-valid-%d", eventN),
					AttackerID: actorIDs[0], SourceID: sourceIDs[0], TargetID: "dummy",
					Amount:   []int{0, -1, -100}[rng.Intn(3)],
					Sequence: highSeq + 1,
				}
				if rng.Intn(2) == 0 {
					ev.EventID = ""
				}
			case mode < 36: // unknown source or attacker
				eventN++
				ev = impl.DamageEvent{
					EventID:    fmt.Sprintf("fault-entity-%d", eventN),
					AttackerID: actorIDs[rng.Intn(len(actorIDs))],
					SourceID:   sourceIDs[rng.Intn(len(sourceIDs))],
					TargetID:   "dummy", Amount: 100, Sequence: highSeq + 1,
				}
				if rng.Intn(2) == 0 {
					ev.SourceID = "ghost-source"
				} else {
					ev.AttackerID = "ghost-actor"
				}
			default: // happy path with adversarial base fields
				highSeq++
				eventN++
				amount := 1 + rng.Intn(400)
				shielded := rng.Intn(160)
				life := rng.Intn(320)
				if rng.Intn(5) == 0 {
					life = 100000 // no overflow
				}
				if rng.Intn(7) == 0 {
					shielded = amount + rng.Intn(50) // shield exceeds damage
				}
				ev = impl.DamageEvent{
					EventID:    fmt.Sprintf("ev-%d", eventN),
					AttackerID: actorIDs[rng.Intn(len(actorIDs))],
					SourceID:   sourceIDs[rng.Intn(len(sourceIDs))],
					TargetID:   targetPool[rng.Intn(len(targetPool))],
					Amount:     amount,
					Shielded:   shielded,
					LifeBefore: life,
					Sequence:   highSeq,
				}
				previous = append(previous, ev)
			}

			got, errGot := w.SettleDamage(ev)
			want, errWant := o.Settle(ev)
			assertSameErr(t, where+" settle "+ev.EventID, errGot, errWant)
			if errGot == nil && got != want {
				t.Fatalf("%s result mismatch for %s:\n real=%+v\n want=%+v", where, ev.EventID, got, want)
			}
			if errGot == nil {
				for _, id := range actorIDs {
					wh, _ := w.Health(id)
					oh, _ := o.Health(id)
					if wh != oh {
						t.Fatalf("%s health(%s)=%d oracle=%d after %s", where, id, wh, oh, ev.EventID)
					}
				}
			}
		}
	}

	if got := w.Stats(); got != o.Stats {
		t.Fatalf("final stats mismatch:\n real=%+v\n want=%+v", got, o.Stats)
	}
	for _, id := range actorIDs {
		wh, err := w.Health(id)
		if err != nil {
			t.Fatalf("health %s: %v", id, err)
		}
		if oh := o.Actors[id].Health; wh != oh {
			t.Fatalf("final health(%s)=%d oracle=%d", id, wh, oh)
		}
	}

	// Snapshot/restore must preserve the exact observable state and window.
	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	w2 := impl.NewLifestealConversionWarden(cfg)
	if err := w2.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if s2 := w2.Stats(); s2 != w.Stats() {
		t.Fatalf("restored stats=%+v != %+v", s2, w.Stats())
	}
	for _, id := range actorIDs {
		h1, _ := w.Health(id)
		h2, _ := w2.Health(id)
		if h1 != h2 {
			t.Fatalf("restored health(%s)=%d want %d", id, h2, h1)
		}
	}
	if c := w2.Config(); c != cfg {
		t.Fatalf("restored config=%+v want %+v", c, cfg)
	}
	// Continuation after restore must match the oracle stream.
	highSeq++
	next := impl.DamageEvent{
		EventID: fmt.Sprintf("post-restore-%d", seed), AttackerID: actorIDs[0],
		SourceID: sourceIDs[0], TargetID: "dummy", Amount: 123, Shielded: 7,
		LifeBefore: 500, Sequence: highSeq,
	}
	rg, eg := w2.SettleDamage(next)
	ro, eo := o.Settle(next)
	assertSameErr(t, "post-restore settle", eg, eo)
	if eg == nil && rg != ro {
		t.Fatalf("post-restore result real=%+v oracle=%+v", rg, ro)
	}
}

func TestGoal2DifferentialRandomMatrix(t *testing.T) {
	cfgs := []impl.LifestealConfig{
		testCfg(50, 60, 3, 90),    // task default
		testCfg(100, 1000, 3, 90), // caps loose (public-style)
		testCfg(10, 25, 2, 0),     // tight hit + window, no reduction
		testCfg(7, 13, 1, 95),     // reduction clamp + tiny window + roll every frame
		testCfg(0, 0, 3, 100),     // zero caps / max reduction ceiling
		testCfg(1000, 100000, 7, 50),
	}
	for ci, cfg := range cfgs {
		for seed := int64(1); seed <= 6; seed++ {
			name := fmt.Sprintf("cfg%d-seed%d", ci, seed)
			t.Run(name, func(t *testing.T) {
				runRandomScenario(t, seed*1009+int64(ci*7919), cfg, 320)
			})
		}
	}
}

// TestGoal2ExactRecomputeCrafted verifies hand-computed values end to end,
// including shield+overflow base exclusion, window truncation without carry,
// reduction floor clamp, immune, health ceiling and duplicate idempotency.
func TestGoal2ExactRecomputeCrafted(t *testing.T) {
	cfg := testCfg(100, 1000, 3, 90)
	w := impl.NewLifestealConversionWarden(cfg)
	mustReg := func(id string, max int) {
		t.Helper()
		if err := w.RegisterActor(id, max); err != nil {
			t.Fatal(err)
		}
	}
	mustSrc := func(id string, rate int) {
		t.Helper()
		if err := w.RegisterSource(id, rate); err != nil {
			t.Fatal(err)
		}
	}
	mustReg("hero", 200)
	if err := w.SetHealth("hero", 50); err != nil {
		t.Fatal(err)
	}
	mustSrc("blade", 50)
	if err := w.SetHealReduction("hero", 95); err != nil { // clamped to 90%
		t.Fatal(err)
	}
	if err := w.SetTargetImmune("warden", true); err != nil {
		t.Fatal(err)
	}

	// e1: Amount=100, Shielded=30, LifeBefore=40 -> base=min(70,40)=40.
	// rate50 -> converted=20; reduction eff90 -> reduced=2.
	r1, err := w.SettleDamage(impl.DamageEvent{
		EventID: "e1", AttackerID: "hero", SourceID: "blade", TargetID: "dummy",
		Amount: 100, Shielded: 30, LifeBefore: 40, Sequence: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	want1 := impl.LifestealResult{EventID: "e1", Base: 40, Converted: 20, Reduced: 2, Applied: 2, Dropped: 0, Healing: 2}
	if r1 != want1 {
		t.Fatalf("r1=%+v want %+v", r1, want1)
	}
	if h, _ := w.Health("hero"); h != 52 {
		t.Fatalf("health after e1=%d want 52", h)
	}

	// e2: full-shield + overkill extreme: Amount=50, Shielded=50 -> base 0.
	r2, err := w.SettleDamage(impl.DamageEvent{
		EventID: "e2", AttackerID: "hero", SourceID: "blade", TargetID: "dummy",
		Amount: 50, Shielded: 50, LifeBefore: 10, Sequence: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if r2.Base != 0 || r2.Converted != 0 || r2.Reduced != 0 || r2.Applied != 0 || r2.Dropped != 0 {
		t.Fatalf("r2=%+v want all-zero conversion", r2)
	}

	// e3: immune target -> flag + zero healing, health unchanged.
	r3, err := w.SettleDamage(impl.DamageEvent{
		EventID: "e3", AttackerID: "hero", SourceID: "blade", TargetID: "warden",
		Amount: 100, Sequence: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !r3.Immune || r3.Healing != 0 || r3.Applied != 0 {
		t.Fatalf("r3=%+v want immune zero", r3)
	}
	if h, _ := w.Health("hero"); h != 52 {
		t.Fatalf("health after immune=%d want 52", h)
	}

	// duplicate e1 replay -> exact first result, no extra healing.
	r1d, err := w.SettleDamage(impl.DamageEvent{
		EventID: "e1", AttackerID: "hero", SourceID: "blade", TargetID: "dummy",
		Amount: 999, Shielded: 999, LifeBefore: 0, Sequence: 1, // payload differs
	})
	if err != nil {
		t.Fatal(err)
	}
	if r1d != r1 {
		t.Fatalf("duplicate=%+v want first=%+v", r1d, r1)
	}
	if h, _ := w.Health("hero"); h != 52 {
		t.Fatalf("health after duplicate=%d want 52", h)
	}

	st := w.Stats()
	if st.Events != 3 || st.Duplicates != 1 || st.Immune != 1 || st.TotalHealing != 2 || st.Applied != 2 {
		t.Fatalf("stats=%+v", st)
	}
}

// TestGoal2WindowQuotaNoCarry builds a tight per-second budget and verifies
// incremental quota accounting, exact drop precision and no carryover after
// rollover.
func TestGoal2WindowQuotaNoCarry(t *testing.T) {
	cfg := testCfg(100, 10, 3, 0) // per-hit 100, window budget 10
	w := impl.NewLifestealConversionWarden(cfg)
	if err := w.RegisterActor("hero", 10000); err != nil {
		t.Fatal(err)
	}
	if err := w.RegisterSource("blade", 100); err != nil { // amount==converted
		t.Fatal(err)
	}
	settle := func(id string, seq, amount int) impl.LifestealResult {
		t.Helper()
		r, err := w.SettleDamage(impl.DamageEvent{
			EventID: id, AttackerID: "hero", SourceID: "blade", TargetID: "dummy",
			Amount: amount, LifeBefore: 100000, Sequence: seq,
		})
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		return r
	}
	// Each event converts 6; budget 10 -> e1 applied 6, e2 applied 4 (drop 2),
	// e3..e5 applied 0 (drops 6 each). Nothing is carried to later windows.
	r1 := settle("w-e1", 1, 6)
	r2 := settle("w-e2", 2, 6)
	r3 := settle("w-e3", 3, 6)
	r4 := settle("w-e4", 4, 6)
	if r1.Applied != 6 || r1.Dropped != 0 {
		t.Fatalf("r1=%+v", r1)
	}
	if r2.Applied != 4 || r2.Dropped != 2 {
		t.Fatalf("r2=%+v want applied4 dropped2", r2)
	}
	for i, r := range []impl.LifestealResult{r3, r4} {
		if r.Applied != 0 || r.Dropped != 6 {
			t.Fatalf("r%d=%+v want applied0 dropped6", i+3, r)
		}
	}
	if st := w.Stats(); st.WindowApplied != 10 || st.Applied != 10 || st.Dropped != 14 {
		t.Fatalf("stats=%+v want window10 applied10 dropped14", st)
	}
	// Advance two frames stays in window 0 (WindowFrames=3); budget held.
	if rolled, err := w.AdvanceFrame(2); err != nil || rolled != 0 {
		t.Fatalf("advance2 rolled=%d err=%v", rolled, err)
	}
	if st := w.Stats(); st.WindowApplied != 10 {
		t.Fatalf("window before rollover=%d want 10", st.WindowApplied)
	}
	// Crossing frame 3 rolls the window: quota resets, no deferred healing.
	if rolled, err := w.AdvanceFrame(1); err != nil || rolled != 1 {
		t.Fatalf("advance1 rolled=%d err=%v", rolled, err)
	}
	r5 := settle("w-e5", 5, 6)
	if r5.Applied != 6 || r5.Dropped != 0 {
		t.Fatalf("post-roll r5=%+v want full 6 (no carry)", r5)
	}
	if st := w.Stats(); st.WindowApplied != 6 || st.Applied != 16 || st.Dropped != 14 {
		t.Fatalf("post-roll stats=%+v", st)
	}
}

// TestConcurrencyDuplicateStorm verifies exactly-once settlement under a
// concurrent duplicate replay storm.
func TestConcurrencyDuplicateStorm(t *testing.T) {
	cfg := testCfg(100, 100000, 3, 0)
	w := impl.NewLifestealConversionWarden(cfg)
	if err := w.RegisterActor("hero", 1000); err != nil {
		t.Fatal(err)
	}
	if err := w.SetHealth("hero", 500); err != nil {
		t.Fatal(err)
	}
	if err := w.RegisterSource("blade", 20); err != nil {
		t.Fatal(err)
	}
	ev := impl.DamageEvent{
		EventID: "storm-dup", AttackerID: "hero", SourceID: "blade", TargetID: "dummy",
		Amount: 100, LifeBefore: 100000, Sequence: 1,
	}
	const workers = 64
	var wg sync.WaitGroup
	results := make(chan impl.LifestealResult, workers)
	errs := make(chan error, workers)
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			r, err := w.SettleDamage(ev)
			results <- r
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	close(errs)
	first := impl.LifestealResult{}
	for err := range errs {
		if err != nil {
			t.Fatalf("storm settle error: %v", err)
		}
	}
	count := 0
	for r := range results {
		if count == 0 {
			first = r
		} else if r != first {
			t.Fatalf("concurrent duplicate result differs: %+v vs %+v", r, first)
		}
		count++
	}
	if count != workers {
		t.Fatalf("collected %d results want %d", count, workers)
	}
	if first.Applied != 20 || first.Healing != 20 {
		t.Fatalf("first result=%+v want 20", first)
	}
	h, _ := w.Health("hero")
	if h != 520 {
		t.Fatalf("health after storm=%d want 520 (exactly once)", h)
	}
	st := w.Stats()
	if st.Events != 1 || st.Duplicates != workers-1 {
		t.Fatalf("stats=%+v want Events=1 Duplicates=%d", st, workers-1)
	}
}

// TestConcurrencyMixedLoad hammers one warden with an ordered settler plus
// concurrent readers, frame advancers and snapshots. It asserts stability
// invariants; run under -race for the memory model.
func TestConcurrencyMixedLoad(t *testing.T) {
	cfg := testCfg(50, 5000, 3, 90)
	w := impl.NewLifestealConversionWarden(cfg)
	if err := w.RegisterActor("hero", 100000); err != nil {
		t.Fatal(err)
	}
	if err := w.RegisterActor("mage", 50000); err != nil {
		t.Fatal(err)
	}
	if err := w.RegisterSource("blade", 20); err != nil {
		t.Fatal(err)
	}
	if err := w.RegisterSource("staff", 40); err != nil {
		t.Fatal(err)
	}
	if err := w.SetTargetImmune("warden", true); err != nil {
		t.Fatal(err)
	}

	const events = 4000
	var settlerWG sync.WaitGroup
	settlerWG.Add(1)
	go func() {
		defer settlerWG.Done()
		for i := 1; i <= events; i++ {
			target := "dummy"
			if i%17 == 0 {
				target = "warden"
			}
			source := "blade"
			if i%2 == 0 {
				source = "staff"
			}
			if _, err := w.SettleDamage(impl.DamageEvent{
				EventID: fmt.Sprintf("load-e%d", i), AttackerID: "hero",
				SourceID: source, TargetID: target, Amount: 50 + i%100,
				Shielded: i % 30, LifeBefore: 100000, Sequence: i,
			}); err != nil {
				t.Errorf("settle load-e%d: %v", i, err)
				return
			}
		}
	}()

	stop := make(chan struct{})
	var loadWG sync.WaitGroup
	for r := 0; r < 12; r++ {
		loadWG.Add(1)
		go func(id int) {
			defer loadWG.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				_ = w.Stats()
				_, _ = w.Health("hero")
				_, _ = w.Health("mage")
				_ = w.Config()
				if id%3 == 0 {
					if data, err := w.Snapshot(); err == nil {
						w2 := impl.NewLifestealConversionWarden(cfg)
						if err := w2.Restore(data); err != nil {
							t.Errorf("concurrent restore: %v", err)
							return
						}
						if s := w2.Stats(); s.WindowApplied > cfg.PerSecondCap {
							t.Errorf("restored window %d > cap %d", s.WindowApplied, cfg.PerSecondCap)
							return
						}
					}
				}
			}
		}(r)
	}
	for a := 0; a < 4; a++ {
		loadWG.Add(1)
		go func() {
			defer loadWG.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if _, err := w.AdvanceFrame(1); err != nil {
					t.Errorf("concurrent advance: %v", err)
					return
				}
			}
		}()
	}

	settlerWG.Wait()
	close(stop)
	loadWG.Wait()

	st := w.Stats()
	if st.Events != events {
		t.Fatalf("Events=%d want %d (immune subset=%d)", st.Events, events, st.Immune)
	}
	if st.WindowApplied > cfg.PerSecondCap {
		t.Fatalf("window applied %d exceeds cap %d", st.WindowApplied, cfg.PerSecondCap)
	}
	heroH, err := w.Health("hero")
	if err != nil {
		t.Fatal(err)
	}
	if heroH < 0 || heroH > 100000 {
		t.Fatalf("hero health=%d out of [0,100000]", heroH)
	}
	mageH, err := w.Health("mage")
	if err != nil {
		t.Fatal(err)
	}
	if mageH < 0 || mageH > 50000 {
		t.Fatalf("mage health=%d out of [0,50000]", mageH)
	}
}

// TestSnapshotCorruptBytesRejected checks the malformed-snapshot contract on
// a matrix of bad payloads while the live state stays usable.
func TestSnapshotCorruptBytesRejected(t *testing.T) {
	cfg := testCfg(100, 1000, 3, 90)
	w := impl.NewLifestealConversionWarden(cfg)
	if err := w.RegisterActor("hero", 100); err != nil {
		t.Fatal(err)
	}
	if err := w.SetHealth("hero", 50); err != nil {
		t.Fatal(err)
	}
	if err := w.RegisterSource("blade", 20); err != nil {
		t.Fatal(err)
	}
	if _, err := w.SettleDamage(impl.DamageEvent{
		EventID: "e1", AttackerID: "hero", SourceID: "blade", TargetID: "dummy",
		Amount: 100, LifeBefore: 1000, Sequence: 1,
	}); err != nil {
		t.Fatal(err)
	}
	bad := [][]byte{
		nil,
		{},
		[]byte("not-a-snapshot"),
		[]byte("{"),
		[]byte(`{"version":2}`),
		[]byte(`{"version":1,"stats":{"Events":-1}}`),
		[]byte(`{"version":1,"stats":{"Events":1},"results":{}}`),
		[]byte(`{"version":1,"actors":{"hero":{"max_health":100,"health":101,"reduction":0}}}`),
		[]byte(`{"version":1,"sources":{"blade":{"rate_percent":101}}}`),
		[]byte(`{"version":1,"results":{"e1":{"event_id":"other","reduced":10,"applied":5,"dropped":5}}}`),
	}
	for i, payload := range bad {
		if err := w.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("bad payload #%d (%q): err=%v want ErrBadSnapshot", i, string(payload), err)
		}
	}
	h, _ := w.Health("hero")
	if h != 70 {
		t.Fatalf("health after corrupt restores=%d want 70", h)
	}
	r, err := w.SettleDamage(impl.DamageEvent{
		EventID: "e2", AttackerID: "hero", SourceID: "blade", TargetID: "dummy",
		Amount: 100, LifeBefore: 1000, Sequence: 2,
	})
	if err != nil {
		t.Fatalf("settle after corrupt restores: %v", err)
	}
	if r.Applied != 20 {
		t.Fatalf("post-corrupt result=%+v want applied20", r)
	}
	h, _ = w.Health("hero")
	if h != 90 {
		t.Fatalf("health after follow-up=%d want 90", h)
	}
}

// TestGoroutineLeakBaseline ensures the warden spawns no background goroutines:
// a full mixed run leaves the runtime goroutine count at the test baseline.
func TestGoroutineLeakBaseline(t *testing.T) {
	before := runtime.NumGoroutine()
	cfg := testCfg(50, 5000, 3, 90)
	w := impl.NewLifestealConversionWarden(cfg)
	if err := w.RegisterActor("hero", 100000); err != nil {
		t.Fatal(err)
	}
	if err := w.RegisterSource("blade", 20); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 500; j++ {
				_, _ = w.SettleDamage(impl.DamageEvent{
					EventID: fmt.Sprintf("leak-%d-%d", i, j), AttackerID: "hero",
					SourceID: "blade", TargetID: "dummy", Amount: 100,
					LifeBefore: 100000, Sequence: i*1000 + j + 1,
				})
			}
		}()
	}
	wg.Wait()
	after := runtime.NumGoroutine()
	if after > before+2 {
		t.Fatalf("goroutines before=%d after=%d (possible leak)", before, after)
	}
}
