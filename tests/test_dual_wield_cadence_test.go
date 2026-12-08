package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-game-dev-12"
)

func dualConfig() impl.DualWieldConfig {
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

func newCadence(t *testing.T) *impl.DualWieldCadence {
	t.Helper()
	cadence, err := impl.NewDualWieldCadence(dualConfig())
	if err != nil {
		t.Fatalf("new cadence: %v", err)
	}
	return cadence
}

func equipBothHands(t *testing.T, cadence *impl.DualWieldCadence) {
	t.Helper()
	if err := cadence.EquipMain(impl.WeaponSpec{ID: "sword", Exclusive: "cleave"}); err != nil {
		t.Fatalf("equip main: %v", err)
	}
	if err := cadence.EquipOffhand(impl.WeaponSpec{ID: "dagger"}); err != nil {
		t.Fatalf("equip offhand: %v", err)
	}
}

func hasEffect(effects []string, want string) bool {
	for _, effect := range effects {
		if effect == want {
			return true
		}
	}
	return false
}

func TestNewRejectsZeroMainDamage(t *testing.T) {
	cfg := dualConfig()
	cfg.MainDamage = 0
	if _, err := impl.NewDualWieldCadence(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig, got %v", err)
	}
}

func TestNewRejectsLowOffhandPercent(t *testing.T) {
	cfg := dualConfig()
	cfg.OffhandPercent = 5
	if _, err := impl.NewDualWieldCadence(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("want ErrInvalidConfig, got %v", err)
	}
}

func TestEquipBothHands(t *testing.T) {
	cadence := newCadence(t)
	equipBothHands(t, cadence)
	state := cadence.State()
	if state.MainWeapon != "sword" || state.OffhandWeapon != "dagger" || state.CurrentHand != impl.HandMain {
		t.Fatalf("unexpected state %+v", state)
	}
}

func TestEquipOccupiedHandRejected(t *testing.T) {
	cadence := newCadence(t)
	if err := cadence.EquipMain(impl.WeaponSpec{ID: "sword"}); err != nil {
		t.Fatalf("equip main: %v", err)
	}
	if err := cadence.EquipMain(impl.WeaponSpec{ID: "axe"}); !errors.Is(err, impl.ErrHandOccupied) {
		t.Fatalf("want ErrHandOccupied, got %v", err)
	}
}

func TestDuplicateWeaponRejected(t *testing.T) {
	cadence := newCadence(t)
	if err := cadence.EquipMain(impl.WeaponSpec{ID: "sword"}); err != nil {
		t.Fatalf("equip main: %v", err)
	}
	if err := cadence.EquipOffhand(impl.WeaponSpec{ID: "sword"}); !errors.Is(err, impl.ErrInvalidWeapon) {
		t.Fatalf("want ErrInvalidWeapon, got %v", err)
	}
}

func TestMainAttackDamageAndStamina(t *testing.T) {
	cadence := newCadence(t)
	equipBothHands(t, cadence)
	result := cadence.SubmitFrame([]impl.AttackInput{{Seq: 1, Hand: impl.HandMain}})
	if result.Accepted != 1 || result.StaminaSpent != 10 || len(result.Outcomes) != 1 {
		t.Fatalf("unexpected frame result %+v", result)
	}
	outcome := result.Outcomes[0]
	if !outcome.Accepted || outcome.Damage != 100 || outcome.Stamina != 10 {
		t.Fatalf("unexpected outcome %+v", outcome)
	}
}

func TestAttackStatsCountMainHand(t *testing.T) {
	cadence := newCadence(t)
	equipBothHands(t, cadence)
	cadence.SubmitFrame([]impl.AttackInput{{Seq: 1, Hand: impl.HandMain}})
	stats := cadence.Stats()
	if stats.Attacks != 1 || stats.OffhandAttacks != 0 {
		t.Fatalf("unexpected stats %+v", stats)
	}
}

func TestCurrentHandAlternatesAfterAdvance(t *testing.T) {
	cadence := newCadence(t)
	equipBothHands(t, cadence)
	cadence.SubmitFrame([]impl.AttackInput{{Seq: 1, Hand: impl.HandMain}})
	if got := cadence.State().CurrentHand; got != impl.HandMain {
		t.Fatalf("current hand during recovery %q, want main", got)
	}
	cadence.Advance(5)
	if got := cadence.State().CurrentHand; got != impl.HandOffhand {
		t.Fatalf("current hand after advance %q, want offhand", got)
	}
}

func TestOffhandDamageReduced(t *testing.T) {
	cadence := newCadence(t)
	equipBothHands(t, cadence)
	cadence.SubmitFrame([]impl.AttackInput{{Seq: 1, Hand: impl.HandMain}})
	cadence.Advance(5)
	result := cadence.SubmitFrame([]impl.AttackInput{{Seq: 2, Hand: impl.HandOffhand}})
	if result.Accepted != 1 {
		t.Fatalf("offhand not accepted: %+v", result)
	}
	if got := result.Outcomes[0].Damage; got != 60 {
		t.Fatalf("offhand damage %d, want 60", got)
	}
}

func TestMainAttackCarriesExclusiveEffect(t *testing.T) {
	cadence := newCadence(t)
	equipBothHands(t, cadence)
	result := cadence.SubmitFrame([]impl.AttackInput{{Seq: 1, Hand: impl.HandMain, GenericEffect: "burn"}})
	if result.Accepted != 1 {
		t.Fatalf("main attack not accepted: %+v", result)
	}
	effects := result.Outcomes[0].Effects
	if !hasEffect(effects, "cleave") || !hasEffect(effects, "burn") {
		t.Fatalf("effects %v, want cleave and burn", effects)
	}
}

func TestAttackDuringRecoveryRejected(t *testing.T) {
	cadence := newCadence(t)
	equipBothHands(t, cadence)
	cadence.SubmitFrame([]impl.AttackInput{{Seq: 1, Hand: impl.HandMain}})
	result := cadence.SubmitFrame([]impl.AttackInput{{Seq: 2, Hand: impl.HandMain}})
	if result.Accepted != 0 || result.StaminaSpent != 0 || result.Rejected != 1 {
		t.Fatalf("unexpected result %+v", result)
	}
	if result.Outcomes[0].Accepted || result.Outcomes[0].Reason != "recovering" {
		t.Fatalf("unexpected outcome %+v", result.Outcomes[0])
	}
}

func TestAdvanceAllowsOffhandAttack(t *testing.T) {
	cadence := newCadence(t)
	equipBothHands(t, cadence)
	cadence.SubmitFrame([]impl.AttackInput{{Seq: 1, Hand: impl.HandMain}})
	cadence.Advance(4)
	if got := cadence.State().CurrentHand; got != impl.HandMain {
		t.Fatalf("current hand too early %q", got)
	}
	cadence.Advance(1)
	result := cadence.SubmitFrame([]impl.AttackInput{{Seq: 2, Hand: impl.HandOffhand}})
	if result.Accepted != 1 {
		t.Fatalf("offhand attack rejected after recovery: %+v", result)
	}
}

func TestForceSwitchAddsStagger(t *testing.T) {
	cadence := newCadence(t)
	equipBothHands(t, cadence)
	cadence.SubmitFrame([]impl.AttackInput{{Seq: 1, Hand: impl.HandMain}})
	state, err := cadence.ForceSwitch()
	if err != nil {
		t.Fatalf("force switch: %v", err)
	}
	if state.Stagger != 4 || state.CurrentHand != impl.HandOffhand {
		t.Fatalf("unexpected state after force switch %+v", state)
	}
	result := cadence.SubmitFrame([]impl.AttackInput{{Seq: 2, Hand: impl.HandOffhand}})
	if result.Accepted != 0 || result.Outcomes[0].Reason != "stagger" {
		t.Fatalf("attack during stagger accepted: %+v", result)
	}
	cadence.Advance(4)
	result = cadence.SubmitFrame([]impl.AttackInput{{Seq: 3, Hand: impl.HandOffhand}})
	if result.Accepted != 1 {
		t.Fatalf("offhand attack after stagger rejected: %+v", result)
	}
}

func TestSnapshotRestoreKeepsRecovery(t *testing.T) {
	cadence := newCadence(t)
	equipBothHands(t, cadence)
	cadence.SubmitFrame([]impl.AttackInput{{Seq: 1, Hand: impl.HandMain}})
	snap, err := cadence.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	restored := newCadence(t)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("restore: %v", err)
	}
	state := restored.State()
	if state.MainRecovery != 5 || state.CurrentHand != impl.HandMain || state.MainWeapon != "sword" {
		t.Fatalf("restored state %+v", state)
	}
	restored.Advance(5)
	if got := restored.State().CurrentHand; got != impl.HandOffhand {
		t.Fatalf("current hand after restored advance %q, want offhand", got)
	}
}

func TestRestoreRejectsCorruptData(t *testing.T) {
	cadence := newCadence(t)
	equipBothHands(t, cadence)
	if err := cadence.Restore([]byte("not-json")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("want ErrBadSnapshot, got %v", err)
	}
	if got := cadence.State().MainWeapon; got != "sword" {
		t.Fatalf("state changed after bad restore: %q", got)
	}
}
