package task

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-game-dev-07"
)

func acceptRequest(frame int, spec impl.WallSpec, distance int) impl.KickRequest {
	return impl.KickRequest{
		Frame:    frame,
		WallID:   spec.ID,
		NormalX:  spec.NormalX,
		Distance: distance,
		InputX:   spec.NormalX,
	}
}

func assertAcceptImpulse(t *testing.T, result impl.KickResult, cfg impl.WallConfig, normalX int) {
	t.Helper()
	if wantX := -cfg.KickImpulse * normalX; result.ImpulseX != wantX {
		t.Fatalf("ImpulseX = %d, want %d", result.ImpulseX, wantX)
	}
	if result.ImpulseY != cfg.UpImpulse {
		t.Fatalf("ImpulseY = %d, want %d", result.ImpulseY, cfg.UpImpulse)
	}
	if result.Remaining != cfg.MaxSameWall-result.Used {
		t.Fatalf("Remaining = %d with Used=%d, want %d", result.Remaining, result.Used, cfg.MaxSameWall-result.Used)
	}
}

func TestAcceptanceGoal1SameWallTwentyBudget(t *testing.T) {
	cases := []struct {
		name           string
		maxSameWall    int
		expectedAccept int
	}{
		{name: "budget_three_through_twenty", maxSameWall: 3, expectedAccept: 3},
		{name: "budget_twenty_then_over_budget", maxSameWall: 20, expectedAccept: 20},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := wallCfg
			cfg.MaxSameWall = tc.maxSameWall
			a := impl.NewWallKickArbiter(cfg)
			registerWall(t, a, "A", 0, 1)
			mustAirborne(t, a, 0)

			postBudgetRequests := 0
			postBudgetRejections := 0
			for i := 0; i < 20; i++ {
				frame := i * cfg.WallLockFrames
				result, err := a.Kick(acceptRequest(frame, impl.WallSpec{ID: "A", NormalX: 1}, 20))
				if i < tc.expectedAccept {
					if err != nil {
						t.Fatalf("accepted sequence %d: %v", i, err)
					}
					if result.Used != i+1 || result.Remaining != tc.maxSameWall-i-1 {
						t.Fatalf("accepted sequence %d accounting = %+v", i, result)
					}
					assertAcceptImpulse(t, result, cfg, 1)
					if result.LockUntil != frame+cfg.WallLockFrames {
						t.Fatalf("LockUntil = %d, want %d", result.LockUntil, frame+cfg.WallLockFrames)
					}
					continue
				}

				postBudgetRequests++
				if !errors.Is(err, impl.ErrWallExhausted) {
					t.Fatalf("post-budget kick %d error = %v, want ErrWallExhausted", i, err)
				}
				postBudgetRejections++
				if result != (impl.KickResult{}) {
					t.Fatalf("post-budget kick %d returned nonzero result %+v", i, result)
				}
			}

			for i := 0; i < 20; i++ {
				frame := 200 + i*cfg.WallLockFrames
				result, err := a.Kick(acceptRequest(frame, impl.WallSpec{ID: "A", NormalX: 1}, 20))
				postBudgetRequests++
				if !errors.Is(err, impl.ErrWallExhausted) {
					t.Fatalf("extra spaced kick %d error = %v, want ErrWallExhausted", i, err)
				}
				postBudgetRejections++
				if result != (impl.KickResult{}) {
					t.Fatalf("extra spaced kick %d result = %+v", i, result)
				}
			}

			for frame := 400; frame < 420; frame++ {
				result, err := a.Kick(acceptRequest(frame, impl.WallSpec{ID: "A", NormalX: 1}, 20))
				postBudgetRequests++
				if !errors.Is(err, impl.ErrWallExhausted) {
					t.Fatalf("rapid post-budget frame %d error = %v, want ErrWallExhausted", frame, err)
				}
				postBudgetRejections++
				if result != (impl.KickResult{}) {
					t.Fatalf("rapid post-budget frame %d result = %+v", frame, result)
				}
			}

			if postBudgetRejections != postBudgetRequests || postBudgetRequests == 0 {
				t.Fatalf("rejection rate = %d/%d", postBudgetRejections, postBudgetRequests)
			}
			stats := a.Stats()
			if stats.Kicks != tc.expectedAccept {
				t.Fatalf("Kicks = %d, want %d", stats.Kicks, tc.expectedAccept)
			}
			wantExhaustions := postBudgetRequests
			if stats.Exhaustions != wantExhaustions {
				t.Fatalf("Exhaustions = %d, want %d", stats.Exhaustions, wantExhaustions)
			}
		})
	}
}

func TestAcceptanceGoal2LockRemainingZeroDeviation(t *testing.T) {
	a := newArbiter()
	registerWall(t, a, "A", 0, 1)
	mustAirborne(t, a, 0)

	first := mustKick(t, a, 0, "A", 1, 10, 1)
	if first.LockUntil != 10 {
		t.Fatalf("first LockUntil = %d, want 10", first.LockUntil)
	}
	for frame := 0; frame <= 10; frame++ {
		want := 0
		if frame < 10 {
			want = 10 - frame
		}
		if got := a.LockRemaining("A", frame); got != want {
			t.Fatalf("LockRemaining frame %d = %d, want %d", frame, got, want)
		}
	}

	second := mustKick(t, a, 10, "A", 1, 10, 1)
	if second.Used != 2 || second.Remaining != 1 || second.LockUntil != 20 {
		t.Fatalf("second kick = %+v, want Used2 Remaining1 LockUntil20", second)
	}
	for frame := 10; frame <= 20; frame++ {
		want := 0
		if frame < 20 {
			want = 20 - frame
		}
		if got := a.LockRemaining("A", frame); got != want {
			t.Fatalf("extended LockRemaining frame %d = %d, want %d", frame, got, want)
		}
	}

	if _, err := a.Kick(impl.KickRequest{Frame: 15, WallID: "A", NormalX: 1, Distance: 10, InputX: 1}); !errors.Is(err, impl.ErrWallLocked) {
		t.Fatalf("locked sampling kick error = %v, want ErrWallLocked", err)
	}
	if a.Frame() != 15 {
		t.Fatalf("Frame = %d, want 15", a.Frame())
	}
	if got := a.LockRemaining("A", 15); got != 5 {
		t.Fatalf("LockRemaining at restored-clock frame 15 = %d, want 5", got)
	}

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	restored := newArbiter()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if restored.Frame() != 15 || !restored.Airborne() {
		t.Fatalf("restored clock/air = %d/%v, want 15/true", restored.Frame(), restored.Airborne())
	}
	for frame := 15; frame <= 25; frame++ {
		live := a.LockRemaining("A", frame)
		after := restored.LockRemaining("A", frame)
		if live != after {
			t.Fatalf("snapshot lock divergence at frame %d: live=%d restored=%d", frame, live, after)
		}
	}
	liveState, _ := a.WallState("A")
	restoredState, _ := restored.WallState("A")
	if !reflect.DeepEqual(liveState, restoredState) {
		t.Fatalf("restored WallState = %+v, want %+v", restoredState, liveState)
	}

	third := mustKick(t, restored, 20, "A", 1, 10, 1)
	if third.Used != 3 || third.Remaining != 0 || third.LockUntil != 30 {
		t.Fatalf("post-restore endpoint kick = %+v, want Used3 Remaining0 LockUntil30", third)
	}
}

func TestAcceptanceNearWallSharesBudgetWithoutReset(t *testing.T) {
	a := newArbiter()
	registerWall(t, a, "A", 0, 1)
	registerWall(t, a, "NEAR", 30, -1)
	registerWall(t, a, "FAR", 100, 1)
	mustAirborne(t, a, 0)

	first := mustKick(t, a, 0, "A", 1, 10, 1)
	if first.Used != 1 || first.Remaining != 2 || first.LockUntil != 10 {
		t.Fatalf("A first = %+v", first)
	}

	near, err := a.Kick(impl.KickRequest{Frame: 2, WallID: "NEAR", NormalX: -1, Distance: 10, InputX: -1})
	if err != nil {
		t.Fatalf("near wall switch must be accepted immediately: %v", err)
	}
	if near.Frame != 2 || near.ImpulseX != 200 || near.ImpulseY != 300 {
		t.Fatalf("near result = %+v, want frame2 and full opposite impulse (200,300)", near)
	}
	if near.Used != 2 || near.Remaining != 1 || near.LockUntil != 12 {
		t.Fatalf("near shared ledger = %+v, want group Used2 Remaining1 LockUntil12", near)
	}

	secondA := mustKick(t, a, 10, "A", 1, 10, 1)
	if secondA.Used != 3 || secondA.Remaining != 0 || secondA.LockUntil != 20 {
		t.Fatalf("A group-exhausting kick = %+v, want Used3 Remaining0 LockUntil20", secondA)
	}

	if _, err := a.Kick(impl.KickRequest{Frame: 12, WallID: "NEAR", NormalX: -1, Distance: 10, InputX: -1}); !errors.Is(err, impl.ErrWallExhausted) {
		t.Fatalf("near after shared budget error = %v, want ErrWallExhausted", err)
	}
	if _, err := a.Kick(impl.KickRequest{Frame: 15, WallID: "A", NormalX: 1, Distance: 10, InputX: 1}); !errors.Is(err, impl.ErrWallExhausted) {
		t.Fatalf("locked but exhausted A error = %v, want ErrWallExhausted", err)
	}

	nearState, _ := a.WallState("NEAR")
	aState, _ := a.WallState("A")
	if nearState.Used != 1 || aState.Used != 2 {
		t.Fatalf("per-wall states A=%+v NEAR=%+v", aState, nearState)
	}
	if stats := a.Stats(); stats.Kicks != 3 || stats.Alternations != 2 || stats.Exhaustions != 2 {
		t.Fatalf("stats = %+v, want 3 kicks, 2 alternations and 2 exhaustion rejections", stats)
	}
}

func TestAcceptanceNearWallAlternatingTwentyBudget(t *testing.T) {
	cfg := wallCfg
	cfg.MaxSameWall = 20
	a := impl.NewWallKickArbiter(cfg)
	registerWall(t, a, "A", 0, 1)
	registerWall(t, a, "B", 30, -1)
	mustAirborne(t, a, 0)

	for i := 0; i < 60; i++ {
		wallID := "A"
		normalX := 1
		if i%2 == 1 {
			wallID = "B"
			normalX = -1
		}
		frame := i * cfg.WallLockFrames
		result, err := a.Kick(acceptRequest(frame, impl.WallSpec{ID: wallID, NormalX: normalX}, 10))
		if i < 20 {
			if err != nil {
				t.Fatalf("alternating near-wall accepted sequence %d: %v", i, err)
			}
			if result.Used != i+1 || result.Remaining != cfg.MaxSameWall-i-1 {
				t.Fatalf("sequence %d shared group accounting = %+v", i, result)
			}
			assertAcceptImpulse(t, result, cfg, normalX)
			if result.LockUntil != frame+cfg.WallLockFrames {
				t.Fatalf("sequence %d LockUntil = %d, want %d", i, result.LockUntil, frame+cfg.WallLockFrames)
			}
			continue
		}
		if !errors.Is(err, impl.ErrWallExhausted) {
			t.Fatalf("post-group-budget sequence %d error = %v, want ErrWallExhausted", i, err)
		}
		if result != (impl.KickResult{}) {
			t.Fatalf("post-group-budget sequence %d returned nonzero result %+v", i, result)
		}
	}

	stats := a.Stats()
	if stats.Kicks != 20 || stats.Rejected != 40 || stats.Exhaustions != 40 || stats.Alternations != 19 {
		t.Fatalf("alternating near-wall stats = %+v, want 20 kicks, 40 rejects/exhaustions and 19 alternations", stats)
	}
}

func TestAcceptanceGapBoundaryAndGenuineSwitchZeroDelay(t *testing.T) {
	t.Run("gap_at_threshold_groups", func(t *testing.T) {
		a := newArbiter()
		registerWall(t, a, "A", 0, 1)
		registerWall(t, a, "B", 40, -1)
		mustAirborne(t, a, 0)
		mustKick(t, a, 0, "A", 1, 10, 1)
		result, err := a.Kick(impl.KickRequest{Frame: 1, WallID: "B", NormalX: -1, Distance: 10, InputX: -1})
		if err != nil {
			t.Fatalf("boundary near switch: %v", err)
		}
		if result.Used != 2 || result.Remaining != 1 {
			t.Fatalf("boundary group result = %+v, want shared Used2 Remaining1", result)
		}
	})

	t.Run("gap_above_threshold_independent_immediate", func(t *testing.T) {
		a := newArbiter()
		registerWall(t, a, "A", 0, 1)
		registerWall(t, a, "B", 41, -1)
		mustAirborne(t, a, 0)
		mustKick(t, a, 0, "A", 1, 10, 1)
		result, err := a.Kick(impl.KickRequest{Frame: 1, WallID: "B", NormalX: -1, Distance: 10, InputX: -1})
		if err != nil {
			t.Fatalf("genuine switch must not wait for A lock: %v", err)
		}
		if result.Frame != 1 || result.Used != 1 || result.Remaining != 2 || result.LockUntil != 11 {
			t.Fatalf("immediate switch result = %+v, want frame1 fresh B ledger", result)
		}
		if stats := a.Stats(); stats.Alternations != 1 {
			t.Fatalf("Alternations = %d, want 1", stats.Alternations)
		}
	})
}

func TestAcceptanceLandingClearsStaleLockAndBudget(t *testing.T) {
	a := newArbiter()
	registerWall(t, a, "A", 0, 1)
	mustAirborne(t, a, 0)
	mustKick(t, a, 0, "A", 1, 20, 1)
	mustKick(t, a, 10, "A", 1, 20, 1)

	if err := a.SetAirborne(false, 20); err != nil {
		t.Fatalf("landing: %v", err)
	}
	state, ok := a.WallState("A")
	if !ok || state.Used != 0 || state.Remaining != 3 || state.LockUntil != 0 || state.LockRemaining != 0 {
		t.Fatalf("state after landing = %+v/%v, want cleared ledger and absolute lock", state, ok)
	}
	if a.Airborne() {
		t.Fatal("arbiter remains airborne after landing")
	}
	if err := a.SetAirborne(true, 21); err != nil {
		t.Fatalf("re-airborne: %v", err)
	}
	result := mustKick(t, a, 21, "A", 1, 20, 1)
	if result.Used != 1 || result.Remaining != 2 || result.LockUntil != 31 {
		t.Fatalf("post-landing kick = %+v, want fresh Used1 and lock until31", result)
	}
	assertAcceptImpulse(t, result, wallCfg, 1)
	if stats := a.Stats(); stats.Landings != 1 || stats.Kicks != 3 {
		t.Fatalf("stats = %+v, want 3 kicks and 1 landing", stats)
	}
}

func TestAcceptanceSnapshotOwnershipAndMalformedAtomicity(t *testing.T) {
	a := newArbiter()
	registerWall(t, a, "A", 0, 1)
	registerWall(t, a, "NEAR", 30, -1)
	mustAirborne(t, a, 0)
	mustKick(t, a, 0, "A", 1, 10, 1)
	mustKick(t, a, 2, "NEAR", -1, 10, -1)

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	restored := newArbiter()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if !reflect.DeepEqual(a.Stats(), restored.Stats()) {
		t.Fatalf("restored stats = %+v, live = %+v", restored.Stats(), a.Stats())
	}
	for _, id := range []string{"A", "NEAR"} {
		live, _ := a.WallState(id)
		after, ok := restored.WallState(id)
		if !ok || !reflect.DeepEqual(live, after) {
			t.Fatalf("restored %s = %+v ok=%v, live=%+v", id, after, ok, live)
		}
	}
	if got := restored.LockRemaining("A", 3); got != 7 {
		t.Fatalf("restored A remaining at frame3 = %d, want absolute 7", got)
	}
	if got := restored.LockRemaining("NEAR", 3); got != 9 {
		t.Fatalf("restored NEAR remaining at frame3 = %d, want absolute 9", got)
	}
	if _, err := restored.Kick(impl.KickRequest{Frame: 3, WallID: "A", NormalX: 1, Distance: 10, InputX: 1}); !errors.Is(err, impl.ErrWallLocked) {
		t.Fatalf("restored ownership/lock kick error = %v, want ErrWallLocked", err)
	}

	badSnapshots := [][]byte{
		nil,
		{},
		[]byte("not-a-snapshot"),
		[]byte(`{"magic":"wrong","version":1}`),
		[]byte(`{"magic":"gsb-batch67-go-game-dev-07-wall-kick","version":1,"frame":-1}`),
		[]byte(`{"magic":"gsb-batch67-go-game-dev-07-wall-kick","version":1,"walls":[{"ID":"A","NormalX":2}]}`),
		[]byte(`{"magic":"gsb-batch67-go-game-dev-07-wall-kick","version":1,"walls":[{"ID":"A","NormalX":1},{"ID":"A","NormalX":1}]}`),
	}
	for index, bad := range badSnapshots {
		beforeStats := restored.Stats()
		beforeA, _ := restored.WallState("A")
		err := restored.Restore(bad)
		if !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("bad snapshot %d error = %v, want ErrBadSnapshot", index, err)
		}
		afterStats := restored.Stats()
		afterA, _ := restored.WallState("A")
		if !reflect.DeepEqual(beforeStats, afterStats) || !reflect.DeepEqual(beforeA, afterA) {
			t.Fatalf("bad snapshot %d mutated restored state", index)
		}
	}

	secondSnapshot, err := restored.Snapshot()
	if err != nil {
		t.Fatalf("second Snapshot: %v", err)
	}
	if !bytes.Contains(secondSnapshot, []byte(`"last_wall":"NEAR"`)) {
		t.Fatalf("snapshot does not preserve restored wall ownership: %s", secondSnapshot)
	}
}

func TestAcceptanceRandomizedSamplingInvariants(t *testing.T) {
	rng := rand.New(rand.NewSource(74333))
	for trial := 0; trial < 120; trial++ {
		cfg := impl.WallConfig{
			MaxSameWall:      1 + rng.Intn(5),
			WallLockFrames:   rng.Intn(12),
			GapThreshold:     rng.Intn(61),
			KickImpulse:      100 + rng.Intn(200),
			UpImpulse:        200 + rng.Intn(200),
			ContactRange:     10 + rng.Intn(31),
			MaxKicksPerFrame: 1 + rng.Intn(3),
		}
		a := impl.NewWallKickArbiter(cfg)
		wallCount := 2 + rng.Intn(5)
		specs := make([]impl.WallSpec, wallCount)
		usedIDs := map[string]bool{}
		for i := range specs {
			id := fmt.Sprintf("W%02d", i)
			usedIDs[id] = true
			normal := 1
			if rng.Intn(2) == 0 {
				normal = -1
			}
			specs[i] = impl.WallSpec{ID: id, PosX: rng.Intn(121), NormalX: normal}
			if err := a.RegisterWall(specs[i]); err != nil {
				t.Fatalf("trial %d register %s: %v", trial, id, err)
			}
		}
		if err := a.SetAirborne(true, 0); err != nil {
			t.Fatalf("trial %d airborne: %v", trial, err)
		}

		frame := 0
		for step := 0; step < 240; step++ {
			frame += rng.Intn(4) + 1
			if step == 120 && trial%3 == 0 {
				data, err := a.Snapshot()
				if err != nil {
					t.Fatalf("trial %d snapshot: %v", trial, err)
				}
				restored := impl.NewWallKickArbiter(cfg)
				if err := restored.Restore(data); err != nil {
					t.Fatalf("trial %d restore: %v", trial, err)
				}
				if restored.Frame() != a.Frame() {
					t.Fatalf("trial %d restored frame %d != snapshot frame %d", trial, restored.Frame(), a.Frame())
				}
				a = restored
				continue
			}
			if rng.Intn(25) == 0 {
				if err := a.SetAirborne(false, frame); err == nil {
					if state, ok := a.WallState(specs[0].ID); !ok || state.Used != 0 || state.LockUntil != 0 {
						t.Fatalf("trial %d landing did not clear state: %+v", trial, state)
					}
					frame++
					if err := a.SetAirborne(true, frame); err != nil {
						t.Fatalf("trial %d re-airborne: %v", trial, err)
					}
				}
				continue
			}

			spec := specs[rng.Intn(len(specs))]
			req := acceptRequest(frame, spec, rng.Intn(cfg.ContactRange+5))
			switch rng.Intn(10) {
			case 0:
				req.NormalX = -spec.NormalX
			case 1:
				req.InputX = -spec.NormalX
			case 2:
				req.Distance = -1
			case 3:
				req.WallID = "MISSING"
			}
			result, err := a.Kick(req)
			if err != nil {
				if result != (impl.KickResult{}) {
					t.Fatalf("trial %d step %d error result nonzero: %+v", trial, step, result)
				}
				continue
			}
			if req.NormalX != spec.NormalX || req.Distance < 0 || req.Distance > cfg.ContactRange || req.InputX != spec.NormalX {
				t.Fatalf("trial %d accepted invalid request %+v", trial, req)
			}
			assertAcceptImpulse(t, result, cfg, spec.NormalX)
			wantLockUntil := frame + cfg.WallLockFrames
			if cfg.WallLockFrames < 0 {
				wantLockUntil = frame
			}
			if result.LockUntil != wantLockUntil {
				t.Fatalf("trial %d lock until %d want %d", trial, result.LockUntil, wantLockUntil)
			}
			if got := a.LockRemaining(spec.ID, frame); got != lockRemainingAtTest(result.LockUntil, frame) {
				t.Fatalf("trial %d lock sample %d want %d", trial, got, lockRemainingAtTest(result.LockUntil, frame))
			}
		}
	}
}

func lockRemainingAtTest(deadline, frame int) int {
	if frame >= deadline {
		return 0
	}
	return deadline - frame
}

func TestAcceptanceConcurrentMixedOperationsRace(t *testing.T) {
	cfg := impl.WallConfig{
		MaxSameWall:      100000,
		WallLockFrames:   4,
		GapThreshold:     40,
		KickImpulse:      200,
		UpImpulse:        300,
		ContactRange:     30,
		MaxKicksPerFrame: 1000,
	}
	a := impl.NewWallKickArbiter(cfg)
	const wallCount = 24
	specs := make([]impl.WallSpec, wallCount)
	for i := range specs {
		normal := 1
		if i%2 == 1 {
			normal = -1
		}
		specs[i] = impl.WallSpec{ID: fmt.Sprintf("W%02d", i), PosX: i * 100, NormalX: normal}
		if err := a.RegisterWall(specs[i]); err != nil {
			t.Fatalf("register %s: %v", specs[i].ID, err)
		}
	}
	if err := a.SetAirborne(true, 0); err != nil {
		t.Fatalf("airborne: %v", err)
	}

	var frameCounter int64
	var successes, rejections, snapshots, restores, badResults, panics int64
	var wg sync.WaitGroup
	for goroutine := 0; goroutine < 16; goroutine++ {
		wg.Add(1)
		go func(goroutine int) {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					atomic.AddInt64(&panics, 1)
					t.Errorf("goroutine %d panic: %v", goroutine, recovered)
				}
			}()
			for iteration := 0; iteration < 2000; iteration++ {
				frame := int(atomic.AddInt64(&frameCounter, 1))
				spec := specs[(goroutine+iteration)%wallCount]
				result, err := a.Kick(acceptRequest(frame, spec, 1+(iteration%29)))
				if err == nil {
					atomic.AddInt64(&successes, 1)
					if result.ImpulseX != -cfg.KickImpulse*spec.NormalX || result.ImpulseY != cfg.UpImpulse {
						atomic.AddInt64(&badResults, 1)
					}
				} else {
					atomic.AddInt64(&rejections, 1)
				}

				if iteration%100 == 0 {
					_, _ = a.WallState(spec.ID)
					_ = a.WallStates()
					_ = a.Stats()
					_ = a.Frame()
					_ = a.Airborne()
					_ = a.LockRemaining(spec.ID, frame)
				}
				if iteration%250 == 0 {
					data, snapshotErr := a.Snapshot()
					if snapshotErr != nil {
						atomic.AddInt64(&badResults, 1)
						continue
					}
					atomic.AddInt64(&snapshots, 1)
					restored := impl.NewWallKickArbiter(cfg)
					if restoreErr := restored.Restore(data); restoreErr == nil {
						atomic.AddInt64(&restores, 1)
						if len(restored.WallStates()) != wallCount {
							atomic.AddInt64(&badResults, 1)
						}
					} else {
						atomic.AddInt64(&badResults, 1)
					}
				}
			}
		}(goroutine)
	}
	wg.Wait()

	if atomic.LoadInt64(&panics) != 0 || atomic.LoadInt64(&badResults) != 0 {
		t.Fatalf("concurrency failures panics=%d badResults=%d", atomic.LoadInt64(&panics), atomic.LoadInt64(&badResults))
	}
	if got := atomic.LoadInt64(&successes) + atomic.LoadInt64(&rejections); got != 32000 {
		t.Fatalf("kick operations = %d, want 32000", got)
	}
	if atomic.LoadInt64(&snapshots) != 128 || atomic.LoadInt64(&restores) != 128 {
		t.Fatalf("snapshots/restores = %d/%d, want 128/128", snapshots, restores)
	}
	stats := a.Stats()
	if stats.Kicks != int(atomic.LoadInt64(&successes)) || stats.Rejected != int(atomic.LoadInt64(&rejections)) {
		t.Fatalf("stats ledger = %+v, want Kicks=%d Rejected=%d", stats, successes, rejections)
	}
	if len(a.WallStates()) != wallCount {
		t.Fatalf("WallStates length = %d, want %d", len(a.WallStates()), wallCount)
	}
}
