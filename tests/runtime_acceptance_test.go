package task

import (
	"errors"
	"math/rand"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-dev-12"
)

func agentDWConfig() impl.DualWieldConfig {
	return impl.DualWieldConfig{
		MainDamage:       100,
		OffhandPercent:   60,
		WindupFrames:     2,
		RecoveryFrames:   3,
		StaggerFrames:    4,
		MaxStaggerFrames: 10,
		StaminaPerAttack: 10,
	}
}

func agentDWNewCadence(t testing.TB) *impl.DualWieldCadence {
	t.Helper()
	cadence, err := impl.NewDualWieldCadence(agentDWConfig())
	if err != nil {
		t.Fatalf("new cadence: %v", err)
	}
	return cadence
}

func agentDWEquipBoth(t testing.TB, cadence *impl.DualWieldCadence) {
	t.Helper()
	if err := cadence.EquipMain(impl.WeaponSpec{ID: "sword", Exclusive: "cleave"}); err != nil {
		t.Fatalf("equip main: %v", err)
	}
	if err := cadence.EquipOffhand(impl.WeaponSpec{ID: "dagger", Exclusive: "quick"}); err != nil {
		t.Fatalf("equip offhand: %v", err)
	}
}

func agentDWShuffledEight(seed int64, hand string) []impl.AttackInput {
	inputs := make([]impl.AttackInput, 8)
	for i := range inputs {
		inputs[i] = impl.AttackInput{Seq: i + 1, Hand: hand}
	}
	r := rand.New(rand.NewSource(seed))
	r.Shuffle(len(inputs), func(i, j int) { inputs[i], inputs[j] = inputs[j], inputs[i] })
	return inputs
}

func TestAgentDualWieldGoalOneEightInputsSettleOnce(t *testing.T) {
	cadence := agentDWNewCadence(t)
	agentDWEquipBoth(t, cadence)

	result := cadence.SubmitFrame(agentDWShuffledEight(11, impl.HandMain))
	if result.Accepted != 1 || result.Rejected != 7 || result.StaminaSpent != agentDWConfig().StaminaPerAttack {
		t.Fatalf("same-frame settlement = %+v", result)
	}
	accepted := 0
	for _, outcome := range result.Outcomes {
		if outcome.Accepted {
			accepted++
			if outcome.Seq != 1 || outcome.Hand != impl.HandMain || outcome.Damage != 100 {
				t.Fatalf("selected outcome = %+v, want minimum current-hand sequence 1", outcome)
			}
			continue
		}
		if outcome.Stamina != 0 || outcome.Damage != 0 {
			t.Fatalf("rejected input charged resources: %+v", outcome)
		}
	}
	if accepted != 1 {
		t.Fatalf("accepted outcomes = %d", accepted)
	}

	state := cadence.State()
	if state.MainRecovery != agentDWConfig().WindupFrames+agentDWConfig().RecoveryFrames {
		t.Fatalf("main recovery = %d, want exact total", state.MainRecovery)
	}
	if state.CurrentHand != impl.HandMain || state.Alternation != 1 {
		t.Fatalf("state after first frame = %+v", state)
	}
	if stats := cadence.Stats(); stats.Attacks != 1 || stats.Rejected != 7 {
		t.Fatalf("stats after first frame = %+v", stats)
	}

	result = cadence.SubmitFrame(agentDWShuffledEight(12, impl.HandMain))
	if result.Accepted != 0 || result.StaminaSpent != 0 || result.Rejected != 8 {
		t.Fatalf("recovery frame settlement = %+v", result)
	}
	for _, outcome := range result.Outcomes {
		if outcome.Accepted || outcome.Reason != "recovering" {
			t.Fatalf("recovery rejection = %+v", outcome)
		}
	}
	if stats := cadence.Stats(); stats.Rejected != 15 {
		t.Fatalf("recovery rejection stats = %+v", stats)
	}
}

func TestAgentDualWieldSameFrameFiltersCurrentHandFirst(t *testing.T) {
	cadence := agentDWNewCadence(t)
	agentDWEquipBoth(t, cadence)
	cadence.SubmitFrame([]impl.AttackInput{{Seq: 1, Hand: impl.HandMain}})
	cadence.Advance(5)
	if state := cadence.State(); state.CurrentHand != impl.HandOffhand {
		t.Fatalf("current hand = %q, want offhand", state.CurrentHand)
	}

	inputs := []impl.AttackInput{
		{Seq: 1, Hand: impl.HandMain},
		{Seq: 2, Hand: impl.HandMain},
		{Seq: 3, Hand: impl.HandMain},
		{Seq: 4, Hand: impl.HandMain},
		{Seq: 5, Hand: impl.HandMain},
		{Seq: 6, Hand: impl.HandMain},
		{Seq: 7, Hand: impl.HandOffhand},
		{Seq: 8, Hand: impl.HandOffhand},
	}
	result := cadence.SubmitFrame(inputs)
	if result.Accepted != 1 || result.Rejected != 7 || result.StaminaSpent != 10 {
		t.Fatalf("current-hand-first result = %+v", result)
	}
	for _, outcome := range result.Outcomes {
		if outcome.Accepted {
			if outcome.Seq != 7 || outcome.Hand != impl.HandOffhand {
				t.Fatalf("selected current-hand minimum = %+v", outcome)
			}
			if outcome.Damage != 60 {
				t.Fatalf("offhand damage = %d, want 60", outcome.Damage)
			}
			if agentDWHasEffect(outcome.Effects, "cleave") || !agentDWHasEffect(outcome.Effects, "quick") {
				t.Fatalf("offhand effects = %v, want its own exclusive only", outcome.Effects)
			}
		}
	}

	duplicate := cadence.SubmitFrame([]impl.AttackInput{{Seq: 9, Hand: impl.HandOffhand}, {Seq: 9, Hand: impl.HandOffhand}, {Seq: 10, Hand: impl.HandOffhand}})
	if duplicate.Accepted != 0 || duplicate.StaminaSpent != 0 {
		t.Fatalf("duplicate during recovery = %+v", duplicate)
	}
}

func agentDWHasEffect(effects []string, want string) bool {
	for _, effect := range effects {
		if effect == want {
			return true
		}
	}
	return false
}

func TestAgentDualWieldGoalTwoAlternationExactCadence(t *testing.T) {
	cadence := agentDWNewCadence(t)
	agentDWEquipBoth(t, cadence)
	cfg := agentDWConfig()
	total := cfg.WindupFrames + cfg.RecoveryFrames

	for attack := 1; attack <= 200; attack++ {
		state := cadence.State()
		wantHand := impl.HandMain
		if attack%2 == 0 {
			wantHand = impl.HandOffhand
		}
		if state.CurrentHand != wantHand {
			t.Fatalf("attack %d current hand = %q, want %q (state %+v)", attack, state.CurrentHand, wantHand, state)
		}
		if state.MainRecovery != 0 || state.OffhandRecovery != 0 || state.Stagger != 0 {
			t.Fatalf("attack %d started busy: %+v", attack, state)
		}

		result := cadence.SubmitFrame([]impl.AttackInput{{Seq: attack, Hand: wantHand}})
		if result.Accepted != 1 || result.StaminaSpent != cfg.StaminaPerAttack {
			t.Fatalf("attack %d = %+v", attack, result)
		}
		after := cadence.State()
		if wantHand == impl.HandMain {
			if after.MainRecovery != total || after.OffhandRecovery != 0 {
				t.Fatalf("attack %d recovery = %+v, want main=%d offhand=0", attack, after, total)
			}
		} else if after.OffhandRecovery != total || after.MainRecovery != 0 {
			t.Fatalf("attack %d recovery = %+v, want offhand=%d main=0", attack, after, total)
		}

		for tick := 1; tick < total; tick++ {
			cadence.Advance(1)
			mid := cadence.State()
			if mid.CurrentHand != wantHand {
				t.Fatalf("attack %d switched after only %d/%d frames", attack, tick, total)
			}
			early := cadence.SubmitFrame([]impl.AttackInput{{Seq: 1000 + attack, Hand: wantHand}})
			if early.Accepted != 0 || early.StaminaSpent != 0 || early.Outcomes[0].Reason != "recovering" {
				t.Fatalf("attack %d accepted early at %d/%d: %+v", attack, tick, total, early)
			}
		}

		cadence.Advance(1)
		ready := cadence.State()
		if ready.CurrentHand == wantHand || ready.MainRecovery != 0 || ready.OffhandRecovery != 0 {
			t.Fatalf("attack %d did not hand off at exact frame %d: %+v", attack, total, ready)
		}
	}
}

func TestAgentDualWieldSamplingEightInputSelection(t *testing.T) {
	cadence := agentDWNewCadence(t)
	agentDWEquipBoth(t, cadence)
	cfg := agentDWConfig()
	total := cfg.WindupFrames + cfg.RecoveryFrames
	r := rand.New(rand.NewSource(20261209))

	const samples = 10000
	for sample := 0; sample < samples; sample++ {
		state := cadence.State()
		if state.MainRecovery != 0 || state.OffhandRecovery != 0 || state.Stagger != 0 {
			t.Fatalf("sample %d began busy: %+v", sample, state)
		}
		current := state.CurrentHand
		other := impl.HandMain
		if current == impl.HandMain {
			other = impl.HandOffhand
		}

		var inputs []impl.AttackInput
		switch sample % 3 {
		case 0:
			inputs = make([]impl.AttackInput, 8)
			for i := range inputs {
				inputs[i] = impl.AttackInput{Seq: i + 1, Hand: current}
			}
		case 1:
			inputs = make([]impl.AttackInput, 8)
			for i := 0; i < 4; i++ {
				inputs[i] = impl.AttackInput{Seq: i + 1, Hand: current}
				inputs[i+4] = impl.AttackInput{Seq: i + 1, Hand: other}
			}
		case 2:
			inputs = make([]impl.AttackInput, 8)
			inputs[0] = impl.AttackInput{Seq: 1, Hand: current}
			inputs[1] = impl.AttackInput{Seq: 1, Hand: current}
			for i := 2; i < 8; i++ {
				inputs[i] = impl.AttackInput{Seq: i, Hand: current}
			}
		}
		r.Shuffle(len(inputs), func(i, j int) { inputs[i], inputs[j] = inputs[j], inputs[i] })

		result := cadence.SubmitFrame(inputs)
		if result.Accepted != 1 || result.Rejected != 7 || result.StaminaSpent != cfg.StaminaPerAttack {
			t.Fatalf("sample %d result = %+v", sample, result)
		}
		accepted := 0
		for _, outcome := range result.Outcomes {
			if outcome.Accepted {
				accepted++
				if outcome.Hand != current || outcome.Seq != 1 {
					t.Fatalf("sample %d selected = %+v, want current hand min sequence", sample, outcome)
				}
				continue
			}
			if outcome.Damage != 0 || outcome.Stamina != 0 {
				t.Fatalf("sample %d rejected outcome charged resources: %+v", sample, outcome)
			}
		}
		if accepted != 1 {
			t.Fatalf("sample %d accepted outcomes = %d", sample, accepted)
		}
		cadence.Advance(total)
	}

	if stats := cadence.Stats(); stats.Attacks != samples || stats.Rejected != samples*7 || stats.OffhandAttacks != samples/2 {
		t.Fatalf("sampling stats = %+v", stats)
	}

	state := cadence.State()
	mismatched := cadence.SubmitFrame([]impl.AttackInput{
		{Seq: 1, Hand: agentDWOtherHand(state.CurrentHand)},
		{Seq: 2, Hand: agentDWOtherHand(state.CurrentHand)},
		{Seq: 3, Hand: agentDWOtherHand(state.CurrentHand)},
		{Seq: 4, Hand: agentDWOtherHand(state.CurrentHand)},
		{Seq: 5, Hand: agentDWOtherHand(state.CurrentHand)},
		{Seq: 6, Hand: agentDWOtherHand(state.CurrentHand)},
		{Seq: 7, Hand: agentDWOtherHand(state.CurrentHand)},
		{Seq: 8, Hand: agentDWOtherHand(state.CurrentHand)},
	})
	if mismatched.Accepted != 0 || mismatched.StaminaSpent != 0 || mismatched.Rejected != 8 {
		t.Fatalf("no current-hand match = %+v", mismatched)
	}
}

func agentDWOtherHand(hand string) string {
	if hand == impl.HandMain {
		return impl.HandOffhand
	}
	return impl.HandMain
}

func TestAgentDualWieldUnequipResetsAlternationAndPromotesOffhand(t *testing.T) {
	cadence := agentDWNewCadence(t)
	agentDWEquipBoth(t, cadence)
	cadence.SubmitFrame([]impl.AttackInput{{Seq: 1, Hand: impl.HandMain}})
	cadence.Advance(5)
	cadence.SubmitFrame([]impl.AttackInput{{Seq: 2, Hand: impl.HandOffhand}})

	state, err := cadence.UnequipMain()
	if err != nil {
		t.Fatalf("unequip main: %v", err)
	}
	if state.MainWeapon != "dagger" || state.OffhandWeapon != "" || state.CurrentHand != impl.HandMain || state.Alternation != 0 {
		t.Fatalf("state after unequip = %+v", state)
	}
	if state.OffhandRecovery != 0 || state.MainRecovery != 5 {
		t.Fatalf("promoted recovery was not preserved: %+v", state)
	}

	cadence.Advance(5)
	result := cadence.SubmitFrame([]impl.AttackInput{{Seq: 3, Hand: impl.HandMain}})
	if result.Accepted != 1 || result.Outcomes[0].Damage != 100 {
		t.Fatalf("promoted offhand should attack as main after its recovery: %+v", result)
	}
	if agentDWHasEffect(result.Outcomes[0].Effects, "cleave") || !agentDWHasEffect(result.Outcomes[0].Effects, "quick") {
		t.Fatalf("promoted weapon effects = %v", result.Outcomes[0].Effects)
	}
}

func TestAgentDualWieldSnapshotAndEdgeAtomicity(t *testing.T) {
	cadence := agentDWNewCadence(t)
	agentDWEquipBoth(t, cadence)
	cadence.SubmitFrame([]impl.AttackInput{{Seq: 1, Hand: impl.HandMain}})
	before := cadence.State()
	beforeStats := cadence.Stats()

	snapshot, err := cadence.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	restored := agentDWNewCadence(t)
	if err := restored.Restore(snapshot); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got := restored.State(); !reflect.DeepEqual(got, before) {
		t.Fatalf("restored state = %+v, want %+v", got, before)
	}
	if got := restored.Stats(); !reflect.DeepEqual(got, beforeStats) {
		t.Fatalf("restored stats = %+v, want %+v", got, beforeStats)
	}

	for _, data := range [][]byte{
		nil,
		{},
		[]byte("not-json"),
		[]byte("{}"),
		[]byte(`{"version":1,"main_recovery":-1}`),
		[]byte(`{"version":1,"current_hand":"main","unknown":true}`),
	} {
		if err := restored.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(%q) = %v, want ErrBadSnapshot", data, err)
		}
		if got := restored.State(); !reflect.DeepEqual(got, before) {
			t.Fatalf("bad restore mutated state: %+v", got)
		}
	}

	if result := cadence.SubmitFrame(nil); result.Accepted != 0 || result.Rejected != 0 || len(result.Outcomes) != 0 {
		t.Fatalf("nil frame = %+v", result)
	}
	if result := cadence.SubmitFrame([]impl.AttackInput{{Seq: 0, Hand: impl.HandMain}, {Seq: -1, Hand: impl.HandMain}, {Seq: 2, Hand: ""}}); result.Accepted != 0 || result.StaminaSpent != 0 {
		t.Fatalf("invalid frame = %+v", result)
	}
}

func TestAgentDualWieldBoundaryMatrix(t *testing.T) {
	maxInt := int(^uint(0) >> 1)
	invalids := []func(*impl.DualWieldConfig){
		func(cfg *impl.DualWieldConfig) { cfg.MainDamage = 0 },
		func(cfg *impl.DualWieldConfig) { cfg.MainDamage = -1 },
		func(cfg *impl.DualWieldConfig) { cfg.OffhandPercent = 0 },
		func(cfg *impl.DualWieldConfig) { cfg.OffhandPercent = 5 },
		func(cfg *impl.DualWieldConfig) { cfg.OffhandPercent = 101 },
		func(cfg *impl.DualWieldConfig) { cfg.WindupFrames = 0 },
		func(cfg *impl.DualWieldConfig) { cfg.WindupFrames = -1 },
		func(cfg *impl.DualWieldConfig) { cfg.RecoveryFrames = -1 },
		func(cfg *impl.DualWieldConfig) { cfg.StaggerFrames = -1 },
		func(cfg *impl.DualWieldConfig) { cfg.MaxStaggerFrames = cfg.StaggerFrames - 1 },
		func(cfg *impl.DualWieldConfig) { cfg.StaminaPerAttack = 0 },
		func(cfg *impl.DualWieldConfig) { cfg.StaminaPerAttack = -1 },
		func(cfg *impl.DualWieldConfig) { cfg.WindupFrames = maxInt; cfg.RecoveryFrames = 1 },
	}
	for index, mutate := range invalids {
		cfg := agentDWConfig()
		mutate(&cfg)
		if _, err := impl.NewDualWieldCadence(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("invalid config %d accepted: %+v err=%v", index, cfg, err)
		}
	}

	cadence := agentDWNewCadence(t)
	if _, err := cadence.UnequipMain(); !errors.Is(err, impl.ErrNoWeapon) {
		t.Fatalf("unequip empty = %v", err)
	}
	if _, err := cadence.ForceSwitch(); !errors.Is(err, impl.ErrNoWeapon) {
		t.Fatalf("force switch empty = %v", err)
	}
	if err := cadence.EquipMain(impl.WeaponSpec{ID: "   "}); !errors.Is(err, impl.ErrInvalidWeapon) {
		t.Fatalf("blank main = %v", err)
	}
	if err := cadence.EquipOffhand(impl.WeaponSpec{ID: "   "}); !errors.Is(err, impl.ErrInvalidWeapon) {
		t.Fatalf("blank offhand = %v", err)
	}
	if err := cadence.EquipMain(impl.WeaponSpec{ID: "sword", Exclusive: "cleave"}); err != nil {
		t.Fatalf("equip main: %v", err)
	}
	if err := cadence.EquipMain(impl.WeaponSpec{ID: "axe"}); !errors.Is(err, impl.ErrHandOccupied) {
		t.Fatalf("occupied main = %v", err)
	}
	if err := cadence.EquipOffhand(impl.WeaponSpec{ID: " sword "}); !errors.Is(err, impl.ErrInvalidWeapon) {
		t.Fatalf("duplicate normalized weapon = %v", err)
	}
	if _, err := cadence.ForceSwitch(); !errors.Is(err, impl.ErrNoWeapon) {
		t.Fatalf("force switch without offhand = %v", err)
	}
	if err := cadence.EquipOffhand(impl.WeaponSpec{ID: "dagger", Exclusive: "quick"}); err != nil {
		t.Fatalf("equip offhand: %v", err)
	}
	state, err := cadence.ForceSwitch()
	if err != nil || state.CurrentHand != impl.HandOffhand || state.Stagger != 0 {
		t.Fatalf("clean force switch = %+v err=%v", state, err)
	}

	cadence2 := agentDWNewCadence(t)
	agentDWEquipBoth(t, cadence2)
	cadence2.SubmitFrame([]impl.AttackInput{{Seq: 1, Hand: impl.HandMain}})
	if _, err := cadence2.ForceSwitch(); err != nil {
		t.Fatalf("recovery force switch: %v", err)
	}
	before := cadence2.State()
	if _, err := cadence2.ForceSwitch(); !errors.Is(err, impl.ErrStaggered) {
		t.Fatalf("second force switch = %v", err)
	}
	if after := cadence2.State(); !reflect.DeepEqual(after, before) {
		t.Fatalf("staggered force switch mutated state: before %+v after %+v", before, after)
	}

	advanced := cadence2.Advance(maxInt)
	if advanced.MainRecovery != 0 || advanced.OffhandRecovery != 0 || advanced.Stagger != 0 {
		t.Fatalf("huge advance left negative/out-of-bounds state: %+v", advanced)
	}
	if stats := cadence2.Stats(); stats.StaggerTicks != agentDWConfig().StaggerFrames {
		t.Fatalf("huge advance stagger ticks = %+v", stats)
	}
}

func TestAgentDualWieldConcurrentStability(t *testing.T) {
	cadence := agentDWNewCadence(t)
	agentDWEquipBoth(t, cadence)
	snapshot, err := cadence.Snapshot()
	if err != nil {
		t.Fatalf("seed snapshot: %v", err)
	}

	const workers = 24
	const iterations = 400
	var group sync.WaitGroup
	group.Add(workers)
	for worker := 0; worker < workers; worker++ {
		go func(id int) {
			defer group.Done()
			for i := 0; i < iterations; i++ {
				_ = cadence.Config()
				_ = cadence.State()
				_ = cadence.Stats()
				cadence.SubmitFrame([]impl.AttackInput{
					{Seq: 1, Hand: impl.HandMain},
					{Seq: 2, Hand: impl.HandOffhand},
					{Seq: 3, Hand: impl.HandMain},
					{Seq: 4, Hand: impl.HandOffhand},
				})
				cadence.Advance((id + i) % 6)
				if i%97 == 0 {
					_, _ = cadence.Snapshot()
					_ = cadence.Restore(snapshot)
				}
			}
		}(worker)
	}
	group.Wait()

	state := cadence.State()
	if state.MainRecovery < 0 || state.MainRecovery > 5 || state.OffhandRecovery < 0 || state.OffhandRecovery > 5 ||
		state.Stagger < 0 || state.Stagger > 10 || state.Alternation < 0 {
		t.Fatalf("state out of bounds after concurrency: %+v", state)
	}
	stats := cadence.Stats()
	if stats.Attacks < 0 || stats.OffhandAttacks < 0 || stats.StaggerTicks < 0 || stats.Rejected < 0 {
		t.Fatalf("stats out of bounds after concurrency: %+v", stats)
	}
}

func BenchmarkAgentDualWieldEightInputFrame(b *testing.B) {
	cadence := agentDWNewCadence(b)
	agentDWEquipBoth(b, cadence)
	total := agentDWConfig().WindupFrames + agentDWConfig().RecoveryFrames
	inputs := map[string][]impl.AttackInput{
		impl.HandMain:    agentDWShuffledEight(21, impl.HandMain),
		impl.HandOffhand: agentDWShuffledEight(22, impl.HandOffhand),
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		hand := cadence.State().CurrentHand
		result := cadence.SubmitFrame(inputs[hand])
		if result.Accepted != 1 || result.Rejected != 7 {
			b.Fatalf("frame %d = %+v", i, result)
		}
		cadence.Advance(total)
	}
}
