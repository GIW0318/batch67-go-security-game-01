package verify

import (
	"errors"
	"math"
	"testing"

	impl "gsb/batch67-go-game-dev-18"
)

// TestBoundaryZeroConfig exercises a fully zero-value config: every cap is
// zero and WindowFrames is zero (normalized to one frame per advance). The
// warden must never divide by zero, panic or produce negative values.
func TestBoundaryZeroConfig(t *testing.T) {
	w := impl.NewLifestealConversionWarden(impl.LifestealConfig{})
	if err := w.RegisterActor("hero", 10); err != nil {
		t.Fatal(err)
	}
	if err := w.RegisterSource("blade", 50); err != nil {
		t.Fatal(err)
	}
	r, err := w.SettleDamage(impl.DamageEvent{
		EventID: "z1", AttackerID: "hero", SourceID: "blade", TargetID: "dummy",
		Amount: 100, LifeBefore: 1000, Sequence: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.Converted != 50 || r.Reduced != 50 || r.Applied != 0 || r.Dropped != 50 {
		t.Fatalf("zero-cap result=%+v want converted50 dropped50 applied0", r)
	}
	if rolled, err := w.AdvanceFrame(1); err != nil || rolled != 1 {
		t.Fatalf("zero WindowFrames advance rolled=%d err=%v want 1", rolled, err)
	}
	if st := w.Stats(); st.Frames != 1 || st.WindowApplied != 0 {
		t.Fatalf("stats=%+v", st)
	}

	// Empty-state snapshot/restore round trip.
	empty := impl.NewLifestealConversionWarden(impl.LifestealConfig{WindowFrames: 3})
	data, err := empty.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := impl.NewLifestealConversionWarden(impl.LifestealConfig{WindowFrames: 99})
	if err := restored.Restore(data); err != nil {
		t.Fatal(err)
	}
	if restored.Stats() != (impl.LifestealStats{}) {
		t.Fatalf("restored empty stats=%+v want zero", restored.Stats())
	}
	if c := restored.Config(); c.WindowFrames != 3 {
		t.Fatalf("restored config=%+v want snapshot config WindowFrames=3 (snapshot config wins)", c)
	}

	// Empty immune target id is rejected.
	if err := w.SetTargetImmune("", true); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("SetTargetImmune(\"\") err=%v want ErrInvalidRequest", err)
	}
}

// TestBoundaryMaxIntHealthWrite proves the health write stays overflow-safe at
// integer extremes and clamps to the remaining room without going negative.
func TestBoundaryMaxIntHealthWrite(t *testing.T) {
	cfg := impl.LifestealConfig{
		PerHitCap: math.MaxInt, PerSecondCap: math.MaxInt,
		WindowFrames: 3, MaxReductionPercent: 0,
	}
	w := impl.NewLifestealConversionWarden(cfg)
	if err := w.RegisterActor("hero", math.MaxInt); err != nil {
		t.Fatal(err)
	}
	if err := w.SetHealth("hero", math.MaxInt-5); err != nil {
		t.Fatal(err)
	}
	if err := w.RegisterSource("blade", 100); err != nil {
		t.Fatal(err)
	}
	r, err := w.SettleDamage(impl.DamageEvent{
		EventID: "max1", AttackerID: "hero", SourceID: "blade", TargetID: "dummy",
		Amount: 10, LifeBefore: math.MaxInt, Sequence: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.Applied != 10 || r.Healing != 10 {
		t.Fatalf("result=%+v want grant 10", r)
	}
	h, err := w.Health("hero")
	if err != nil {
		t.Fatal(err)
	}
	if h != math.MaxInt {
		t.Fatalf("health=%d want MaxInt (room clamp, no overflow)", h)
	}
	if h < 0 {
		t.Fatalf("health went negative: %d", h)
	}
}

// TestBoundaryShieldExceedsAmountAndNegativeLife exercises out-of-range event
// fields that must collapse the base to zero rather than go negative.
func TestBoundaryShieldExceedsAmountAndNegativeLife(t *testing.T) {
	w := impl.NewLifestealConversionWarden(testCfg(100, 1000, 3, 0))
	if err := w.RegisterActor("hero", 1000); err != nil {
		t.Fatal(err)
	}
	if err := w.RegisterSource("blade", 50); err != nil {
		t.Fatal(err)
	}
	r, err := w.SettleDamage(impl.DamageEvent{
		EventID: "edge1", AttackerID: "hero", SourceID: "blade", TargetID: "dummy",
		Amount: 10, Shielded: 100, LifeBefore: -7, Sequence: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.Base != 0 || r.Converted != 0 || r.Applied != 0 || r.Dropped != 0 {
		t.Fatalf("edge result=%+v want all-zero", r)
	}
	h, _ := w.Health("hero")
	if h != 1000 {
		t.Fatalf("health changed to %d want 1000", h)
	}
}
