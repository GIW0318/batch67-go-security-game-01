package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-directional-shield-facing"
)

func testShieldConfig() impl.ShieldConfig {
	return impl.ShieldConfig{
		MaxShields:      8,
		MaxAbsorb:       1000,
		MaxReservations: 4,
		SealBudget:      2,
	}
}

func newShieldBoard(t *testing.T, cfg impl.ShieldConfig) *impl.DirectionalShieldBoard {
	t.Helper()
	return impl.NewDirectionalShieldBoard(cfg)
}

func addShield(t *testing.T, board *impl.DirectionalShieldBoard, shieldID string, arcWidth, capacity int) impl.ShieldView {
	t.Helper()
	view, err := board.AddShield(shieldID, arcWidth, capacity)
	if err != nil {
		t.Fatalf("AddShield(%s, %d, %d): %v", shieldID, arcWidth, capacity, err)
	}
	return view
}

func hitShield(t *testing.T, board *impl.DirectionalShieldBoard, shieldID string, angle, amount int) impl.HitView {
	t.Helper()
	view, err := board.Hit(shieldID, angle, amount)
	if err != nil {
		t.Fatalf("Hit(%s, %d, %d): %v", shieldID, angle, amount, err)
	}
	return view
}

func arcIndex(arcs []impl.ArcView) map[string]impl.ArcView {
	index := make(map[string]impl.ArcView, len(arcs))
	for _, arc := range arcs {
		index[arc.ArcID] = arc
	}
	return index
}

func TestNewShieldBoardStartsEmpty(t *testing.T) {
	cfg := testShieldConfig()
	board := newShieldBoard(t, cfg)
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh board", got)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh board", got)
	}
	if _, ok := board.Shield("shield-a"); ok {
		t.Fatal("Shield reported a shield that was never registered")
	}
	if got := board.Shields(); len(got) != 0 {
		t.Fatalf("Shields() = %+v, want none", got)
	}
	if got := board.Arcs("shield-a"); len(got) != 0 {
		t.Fatalf("Arcs(shield-a) = %+v, want none", got)
	}
	if got := board.Absorbed("shield-a"); got != 0 {
		t.Fatalf("Absorbed(shield-a) = %d, want 0", got)
	}
	if _, ok := board.AbsorbedByArc("shield-a", impl.ArcFront); ok {
		t.Fatal("AbsorbedByArc reported an arc on a shield that was never registered")
	}
	if got := board.Remaining("shield-a"); got != 0 {
		t.Fatalf("Remaining(shield-a) = %d, want 0", got)
	}
	if _, ok := board.ArcAt("shield-a", 0); ok {
		t.Fatal("ArcAt reported an arc on a shield that was never registered")
	}
	if got := board.HitLog("shield-a"); len(got) != 0 {
		t.Fatalf("HitLog(shield-a) = %+v, want none", got)
	}
	if got := board.ReservePending(); got != 0 {
		t.Fatalf("ReservePending() = %d, want 0", got)
	}
	view := addShield(t, board, "shield-a", 120, 500)
	if view.ShieldID != "shield-a" || view.Facing != 0 || view.ArcWidth != 120 || view.Capacity != 500 || view.Absorbed != 0 || view.Generation != 1 || view.Revision != 1 {
		t.Fatalf("AddShield = %+v, want a fresh first generation shield at revision 1", view)
	}
	arcs := board.Arcs("shield-a")
	if len(arcs) != 2 {
		t.Fatalf("Arcs(shield-a) = %+v, want a front and a back arc", arcs)
	}
	index := arcIndex(arcs)
	front, ok := index[impl.ArcFront]
	if !ok || front.Center != 0 || front.Width != 120 || front.Absorbed != 0 {
		t.Fatalf("front arc = %+v/%v, want centre 0 and width 120", front, ok)
	}
	back, ok := index[impl.ArcBack]
	if !ok || back.Center != 180 || back.Width != 120 || back.Absorbed != 0 {
		t.Fatalf("back arc = %+v/%v, want centre 180 and width 120", back, ok)
	}
	if got := board.Remaining("shield-a"); got != 500 {
		t.Fatalf("Remaining(shield-a) = %d, want 500", got)
	}
	stats := board.Stats()
	if stats.Shields != 1 || stats.Arcs != 2 || stats.Absorbed != 0 || stats.Capacity != 500 || stats.Generation != 1 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want one empty shield with two arcs", stats)
	}
}

func TestConfigureAppliesAbsorbCeiling(t *testing.T) {
	board := newShieldBoard(t, testShieldConfig())
	wider := impl.ShieldConfig{MaxShields: 16, MaxAbsorb: 1000, MaxReservations: 8, SealBudget: 4}
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := board.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one configuration", got)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 because configuration leaves the facing generation alone", got)
	}
	narrow := wider
	narrow.MaxAbsorb = 300
	if err := board.Configure(narrow); err != nil {
		t.Fatalf("Configure narrow: %v", err)
	}
	if got := board.Revision(); got != 2 {
		t.Fatalf("Revision() = %d, want 2 after the second configuration", got)
	}
	view := addShield(t, board, "shield-a", 120, 500)
	if view.Capacity != 300 {
		t.Fatalf("AddShield under the narrowed ceiling = %+v, want capacity 300", view)
	}
	if got := board.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
	widerAgain := narrow
	widerAgain.MaxAbsorb = 800
	if err := board.Configure(widerAgain); err != nil {
		t.Fatalf("Configure wider again: %v", err)
	}
	updated, ok := board.Shield("shield-a")
	if !ok || updated.Capacity != 500 || updated.Absorbed != 0 {
		t.Fatalf("Shield after widening = %+v/%v, want the registered capacity 500", updated, ok)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testShieldConfig()
	board := newShieldBoard(t, cfg)
	cases := []struct {
		name string
		cfg  impl.ShieldConfig
	}{
		{"zero shields", impl.ShieldConfig{MaxShields: 0, MaxAbsorb: 100, MaxReservations: 2, SealBudget: 2}},
		{"zero absorb ceiling", impl.ShieldConfig{MaxShields: 4, MaxAbsorb: 0, MaxReservations: 2, SealBudget: 2}},
		{"zero reservations", impl.ShieldConfig{MaxShields: 4, MaxAbsorb: 100, MaxReservations: 0, SealBudget: 2}},
		{"negative seal budget", impl.ShieldConfig{MaxShields: 4, MaxAbsorb: 100, MaxReservations: 2, SealBudget: -3}},
	}
	for _, testCase := range cases {
		if err := board.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() after rejected configurations = %d, want 0", got)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxAbsorb = 2000
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted configuration", got)
	}
}

func TestHitFrontAndBackArcs(t *testing.T) {
	board := newShieldBoard(t, testShieldConfig())
	addShield(t, board, "shield-a", 120, 500)
	front := hitShield(t, board, "shield-a", 0, 200)
	if front.ArcID != impl.ArcFront || front.Angle != 0 || front.Amount != 200 || front.Absorbed != 200 || front.Generation != 1 || front.Revision != 2 {
		t.Fatalf("front Hit = %+v, want 200 absorbed by the front arc at revision 2", front)
	}
	back := hitShield(t, board, "shield-a", 180, 200)
	if back.ArcID != impl.ArcBack || back.Absorbed != 400 || back.Revision != 3 {
		t.Fatalf("back Hit = %+v, want 400 absorbed in total at revision 3", back)
	}
	if got := board.Absorbed("shield-a"); got != 400 {
		t.Fatalf("Absorbed(shield-a) = %d, want 400", got)
	}
	if got, ok := board.AbsorbedByArc("shield-a", impl.ArcFront); !ok || got != 200 {
		t.Fatalf("AbsorbedByArc(front) = %d/%v, want 200", got, ok)
	}
	if got, ok := board.AbsorbedByArc("shield-a", impl.ArcBack); !ok || got != 200 {
		t.Fatalf("AbsorbedByArc(back) = %d/%v, want 200", got, ok)
	}
	if got := board.Remaining("shield-a"); got != 100 {
		t.Fatalf("Remaining(shield-a) = %d, want 100", got)
	}
	if got := board.HitLog("shield-a"); len(got) != 2 || got[0].ArcID != impl.ArcFront || got[1].ArcID != impl.ArcBack {
		t.Fatalf("HitLog() = %+v, want the front hit and then the back hit", got)
	}
	stats := board.Stats()
	if stats.Hits != 2 || stats.Absorbed != 400 || stats.AbsorbedTotal != 400 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want two hits and 400 absorbed", stats)
	}
}

func TestHitRejectsOutsideArcAndBadInput(t *testing.T) {
	board := newShieldBoard(t, testShieldConfig())
	addShield(t, board, "shield-a", 120, 500)
	if _, err := board.Hit("shield-a", 90, 100); !errors.Is(err, impl.ErrArcOutside) {
		t.Fatalf("Hit outside both arcs = %v, want ErrArcOutside", err)
	}
	if _, err := board.Hit("shield-a", 0, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Hit with a zero amount = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Hit("shield-a", 0, -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Hit with a negative amount = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Hit("shield-a", 400, 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Hit with an angle of 400 = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Hit("shield-x", 0, 10); !errors.Is(err, impl.ErrShieldUnknown) {
		t.Fatalf("Hit on an unknown shield = %v, want ErrShieldUnknown", err)
	}
	if got := board.Absorbed("shield-a"); got != 0 {
		t.Fatalf("Absorbed(shield-a) = %d, want 0 after the rejections", got)
	}
	stats := board.Stats()
	if stats.Rejected != 5 || stats.Hits != 0 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want five rejections", stats)
	}
}

func TestBeginCommitAndAbortHit(t *testing.T) {
	board := newShieldBoard(t, testShieldConfig())
	addShield(t, board, "shield-a", 120, 500)
	hitShield(t, board, "shield-a", 0, 100)
	prepared, err := board.BeginHit("shield-a", 180, 200)
	if err != nil {
		t.Fatalf("BeginHit: %v", err)
	}
	if prepared.ShieldID != "shield-a" || prepared.Angle != 180 || prepared.Amount != 200 || prepared.ArcID != impl.ArcBack || prepared.Generation != 1 || prepared.Revision != 2 {
		t.Fatalf("BeginHit = %+v, want a prepared back hit at revision 2", prepared)
	}
	if got := board.ReservePending(); got != 1 {
		t.Fatalf("ReservePending() = %d, want 1", got)
	}
	if got := board.Revision(); got != 2 {
		t.Fatalf("Revision() after BeginHit = %d, want 2 because preparing absorbs nothing", got)
	}
	committed, err := board.CommitHit(prepared)
	if err != nil {
		t.Fatalf("CommitHit: %v", err)
	}
	if committed.ArcID != impl.ArcBack || committed.Absorbed != 300 || committed.Revision != 3 {
		t.Fatalf("CommitHit = %+v, want 300 absorbed at revision 3", committed)
	}
	if got := board.ReservePending(); got != 0 {
		t.Fatalf("ReservePending() after the commit = %d, want 0", got)
	}
	second, err := board.BeginHit("shield-a", 0, 50)
	if err != nil {
		t.Fatalf("BeginHit: %v", err)
	}
	if err := board.AbortHit(second); err != nil {
		t.Fatalf("AbortHit: %v", err)
	}
	if got := board.Revision(); got != 4 {
		t.Fatalf("Revision() after the abort = %d, want 4", got)
	}
	if _, err := board.CommitHit(second); !errors.Is(err, impl.ErrReservationUnknown) {
		t.Fatalf("CommitHit after the abort = %v, want ErrReservationUnknown", err)
	}
	if got := board.Absorbed("shield-a"); got != 300 {
		t.Fatalf("Absorbed(shield-a) = %d, want 300", got)
	}
	stats := board.Stats()
	if stats.Hits != 2 || stats.Rejected != 1 || stats.Absorbed != 300 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want two hits and one rejection", stats)
	}
}

func TestTurnRotatesArcs(t *testing.T) {
	board := newShieldBoard(t, testShieldConfig())
	addShield(t, board, "shield-a", 120, 500)
	turned, err := board.Turn("shield-a", 180)
	if err != nil {
		t.Fatalf("Turn: %v", err)
	}
	if turned.Facing != 180 || turned.Generation != 2 || turned.Revision != 2 {
		t.Fatalf("Turn = %+v, want facing 180 at generation 2", turned)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() after Turn = %d, want 2", got)
	}
	arcs := arcIndex(board.Arcs("shield-a"))
	if front, ok := arcs[impl.ArcFront]; !ok || front.Center != 180 {
		t.Fatalf("front arc after Turn = %+v/%v, want centre 180", front, ok)
	}
	if back, ok := arcs[impl.ArcBack]; !ok || back.Center != 0 {
		t.Fatalf("back arc after Turn = %+v/%v, want centre 0", back, ok)
	}
	if arc, ok := board.ArcAt("shield-a", 180); !ok || arc.ArcID != impl.ArcFront {
		t.Fatalf("ArcAt(180) = %+v/%v, want the front arc", arc, ok)
	}
	if arc, ok := board.ArcAt("shield-a", 0); !ok || arc.ArcID != impl.ArcBack {
		t.Fatalf("ArcAt(0) = %+v/%v, want the back arc", arc, ok)
	}
	hit := hitShield(t, board, "shield-a", 180, 100)
	if hit.ArcID != impl.ArcFront || hit.Absorbed != 100 || hit.Revision != 3 {
		t.Fatalf("Hit after Turn = %+v, want the front arc at revision 3", hit)
	}
	if _, err := board.Turn("shield-a", 180); !errors.Is(err, impl.ErrSameFacing) {
		t.Fatalf("Turn to the same facing = %v, want ErrSameFacing", err)
	}
	stats := board.Stats()
	if stats.Turns != 1 || stats.Hits != 1 || stats.Absorbed != 100 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one turn and one hit", stats)
	}
}

func TestAddShieldRejectsInvalid(t *testing.T) {
	cfg := testShieldConfig()
	cfg.MaxShields = 2
	board := newShieldBoard(t, cfg)
	addShield(t, board, "shield-a", 120, 500)
	addShield(t, board, "shield-b", 90, 300)
	if _, err := board.AddShield("shield-a", 120, 500); !errors.Is(err, impl.ErrShieldExists) {
		t.Fatalf("duplicate AddShield = %v, want ErrShieldExists", err)
	}
	if _, err := board.AddShield("", 120, 500); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddShield with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddShield("shield-c", 0, 500); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddShield with zero width = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddShield("shield-c", 181, 500); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddShield with width 181 = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddShield("shield-c", -1, 500); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddShield with negative width = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddShield("shield-c", 120, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddShield with zero capacity = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddShield("shield-c", 120, 500); !errors.Is(err, impl.ErrShieldLimit) {
		t.Fatalf("AddShield beyond the bound = %v, want ErrShieldLimit", err)
	}
	stats := board.Stats()
	if stats.Shields != 2 || stats.Rejected != 7 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want two shields and seven rejections", stats)
	}
}

func TestConfigureNarrowsCeilingAndKeepsAbsorbed(t *testing.T) {
	board := newShieldBoard(t, testShieldConfig())
	addShield(t, board, "shield-a", 120, 500)
	hitShield(t, board, "shield-a", 0, 200)
	narrow := testShieldConfig()
	narrow.MaxAbsorb = 300
	if err := board.Configure(narrow); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Revision(); got != 3 {
		t.Fatalf("Revision() after the narrowed ceiling = %d, want 3", got)
	}
	view, ok := board.Shield("shield-a")
	if !ok || view.Capacity != 300 || view.Absorbed != 200 || view.Facing != 0 {
		t.Fatalf("Shield after the narrowed ceiling = %+v/%v, want 200 absorbed under capacity 300", view, ok)
	}
	next := hitShield(t, board, "shield-a", 0, 50)
	if next.Absorbed != 250 || next.Revision != 4 {
		t.Fatalf("Hit under the narrowed ceiling = %+v, want 250 absorbed at revision 4", next)
	}
	if _, err := board.Hit("shield-a", 0, 100); !errors.Is(err, impl.ErrCapacity) {
		t.Fatalf("Hit beyond the narrowed ceiling = %v, want ErrCapacity", err)
	}
	if got := board.Absorbed("shield-a"); got != 250 {
		t.Fatalf("Absorbed(shield-a) = %d, want the existing 250 preserved", got)
	}
	if got := board.Remaining("shield-a"); got != 50 {
		t.Fatalf("Remaining(shield-a) = %d, want 50", got)
	}
	stats := board.Stats()
	if stats.Hits != 2 || stats.Absorbed != 250 || stats.Rejected != 1 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want two hits and one rejection", stats)
	}
}

func TestHitReservationRejectsWrongState(t *testing.T) {
	board := newShieldBoard(t, testShieldConfig())
	addShield(t, board, "shield-a", 120, 100)
	if _, err := board.BeginHit("shield-a", 90, 10); !errors.Is(err, impl.ErrArcOutside) {
		t.Fatalf("BeginHit outside both arcs = %v, want ErrArcOutside", err)
	}
	if _, err := board.BeginHit("shield-a", 0, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginHit with a zero amount = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.BeginHit("shield-a", 0, -5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginHit with a negative amount = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.CommitHit(impl.HitReservation{}); !errors.Is(err, impl.ErrReservationUnknown) {
		t.Fatalf("CommitHit with an empty handle = %v, want ErrReservationUnknown", err)
	}
	first, err := board.BeginHit("shield-a", 0, 60)
	if err != nil {
		t.Fatalf("BeginHit: %v", err)
	}
	if _, err := board.CommitHit(first); err != nil {
		t.Fatalf("CommitHit: %v", err)
	}
	second, err := board.BeginHit("shield-a", 180, 60)
	if err != nil {
		t.Fatalf("BeginHit: %v", err)
	}
	if err := board.AbortHit(second); err != nil {
		t.Fatalf("AbortHit: %v", err)
	}
	if _, err := board.CommitHit(second); !errors.Is(err, impl.ErrReservationUnknown) {
		t.Fatalf("CommitHit after the abort = %v, want ErrReservationUnknown", err)
	}
	third, err := board.BeginHit("shield-a", 180, 50)
	if err != nil {
		t.Fatalf("BeginHit: %v", err)
	}
	if _, err := board.CommitHit(third); !errors.Is(err, impl.ErrCapacity) {
		t.Fatalf("CommitHit beyond the capacity = %v, want ErrCapacity", err)
	}
	if err := board.AbortHit(third); err != nil {
		t.Fatalf("AbortHit: %v", err)
	}
	if got := board.Absorbed("shield-a"); got != 60 {
		t.Fatalf("Absorbed(shield-a) = %d, want 60", got)
	}
	stats := board.Stats()
	if stats.Hits != 1 || stats.Rejected != 6 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want one hit and six rejections", stats)
	}
}

func TestShieldAndReservationCapacity(t *testing.T) {
	cfg := testShieldConfig()
	cfg.MaxShields = 2
	cfg.MaxReservations = 1
	board := newShieldBoard(t, cfg)
	addShield(t, board, "shield-a", 120, 500)
	addShield(t, board, "shield-b", 120, 500)
	if _, err := board.AddShield("shield-c", 120, 500); !errors.Is(err, impl.ErrShieldLimit) {
		t.Fatalf("AddShield beyond the bound = %v, want ErrShieldLimit", err)
	}
	first, err := board.BeginHit("shield-a", 0, 100)
	if err != nil {
		t.Fatalf("BeginHit: %v", err)
	}
	if _, err := board.BeginHit("shield-a", 180, 100); !errors.Is(err, impl.ErrReservationLimit) {
		t.Fatalf("BeginHit beyond the reservation bound = %v, want ErrReservationLimit", err)
	}
	if err := board.AbortHit(first); err != nil {
		t.Fatalf("AbortHit: %v", err)
	}
	if _, err := board.BeginHit("shield-a", 0, 100); err != nil {
		t.Fatalf("BeginHit after the abort: %v", err)
	}
	stats := board.Stats()
	if stats.Shields != 2 || stats.Rejected != 2 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want two shields and two rejections", stats)
	}
}

func TestSealRespectsBudget(t *testing.T) {
	cfg := testShieldConfig()
	cfg.MaxShields = 8
	cfg.SealBudget = 2
	board := newShieldBoard(t, cfg)
	for index := 0; index < 5; index++ {
		addShield(t, board, fmt.Sprintf("shield-%d", index), 120, 500)
	}
	if got := board.Revision(); got != 5 {
		t.Fatalf("Revision() = %d, want 5", got)
	}
	first, err := board.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if first.Examined != 2 || first.Reconciled != 0 || first.Mismatched != 0 || first.Remaining != 3 || first.BudgetLeft != 0 || first.Generation != 1 {
		t.Fatalf("first Seal = %+v, want two of five shields at facing generation 1", first)
	}
	second, err := board.Seal()
	if err != nil {
		t.Fatalf("second Seal: %v", err)
	}
	if second.Examined != 2 || second.Remaining != 1 || second.BudgetLeft != 0 {
		t.Fatalf("second Seal = %+v, want the next two shields", second)
	}
	third, err := board.Seal()
	if err != nil {
		t.Fatalf("third Seal: %v", err)
	}
	if third.Examined != 1 || third.Remaining != 0 || third.BudgetLeft != 1 {
		t.Fatalf("third Seal = %+v, want the last shield and one unused inspection", third)
	}
	fourth, err := board.Seal()
	if err != nil {
		t.Fatalf("fourth Seal: %v", err)
	}
	if fourth.Examined != 2 || fourth.Remaining != 3 || fourth.BudgetLeft != 0 {
		t.Fatalf("fourth Seal = %+v, want the cycle to wrap", fourth)
	}
	if got := board.Revision(); got != 5 {
		t.Fatalf("Revision() after the seals = %d, want 5 because nothing was corrected", got)
	}
	stats := board.Stats()
	if stats.Seals != 4 || stats.Shields != 5 || stats.Reconciled != 0 {
		t.Fatalf("Stats() = %+v, want four seals over five shields", stats)
	}
}

func TestSnapshotRoundTripKeepsAbsorbed(t *testing.T) {
	cfg := testShieldConfig()
	board := newShieldBoard(t, cfg)
	addShield(t, board, "shield-a", 120, 500)
	hitShield(t, board, "shield-a", 0, 200)
	hitShield(t, board, "shield-a", 180, 200)
	if got := board.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
	payload, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(payload) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewDirectionalShieldBoard(impl.ShieldConfig{MaxShields: 1, MaxAbsorb: 1, MaxReservations: 1, SealBudget: 1})
	if err := fresh.Restore(payload); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after Restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after Restore = %d, want 1", got)
	}
	if got := fresh.Revision(); got != 3 {
		t.Fatalf("Revision() after Restore = %d, want 3", got)
	}
	restored, ok := fresh.Shield("shield-a")
	if !ok || restored.Facing != 0 || restored.ArcWidth != 120 || restored.Capacity != 500 || restored.Absorbed != 400 || restored.Generation != 1 {
		t.Fatalf("Shield after Restore = %+v/%v, want the saved 400 absorbed under the saved ceiling", restored, ok)
	}
	if got, ok := fresh.AbsorbedByArc("shield-a", impl.ArcFront); !ok || got != 200 {
		t.Fatalf("front arc after Restore = %d/%v, want 200", got, ok)
	}
	if got, ok := fresh.AbsorbedByArc("shield-a", impl.ArcBack); !ok || got != 200 {
		t.Fatalf("back arc after Restore = %d/%v, want 200", got, ok)
	}
	if got := fresh.HitLog("shield-a"); len(got) != 2 {
		t.Fatalf("HitLog after Restore = %+v, want two hits", got)
	}
	if got := fresh.Remaining("shield-a"); got != 100 {
		t.Fatalf("Remaining(shield-a) after Restore = %d, want 100", got)
	}
	next := hitShield(t, fresh, "shield-a", 0, 50)
	if next.Absorbed != 450 || next.Revision != 4 {
		t.Fatalf("Hit after Restore = %+v, want 450 absorbed at revision 4", next)
	}
	stats := fresh.Stats()
	if stats.Shields != 1 || stats.Hits != 3 || stats.Absorbed != 450 || stats.AbsorbedTotal != 450 {
		t.Fatalf("Stats() after Restore = %+v, want the saved hits plus one", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	board := newShieldBoard(t, testShieldConfig())
	addShield(t, board, "shield-a", 120, 500)
	hitShield(t, board, "shield-a", 0, 100)
	payload, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(payload) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(payload))
	}
	bad := [][]byte{
		nil,
		[]byte("not-a-shield-facing-snapshot"),
		payload[:len(payload)/2],
		payload[:len(payload)-1],
	}
	for index, data := range bad {
		if err := board.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(data), err)
		}
		if got := board.Shields(); len(got) != 1 {
			t.Fatalf("Shields() after rejected payload %d = %+v, want the live shield", index, got)
		}
		if got := board.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", index, got)
		}
		if got := board.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", index, got)
		}
		if got := board.Absorbed("shield-a"); got != 100 {
			t.Fatalf("Absorbed(shield-a) after rejected payload %d = %d, want 100", index, got)
		}
	}
	next := hitShield(t, board, "shield-a", 180, 50)
	if next.Absorbed != 150 || next.Revision != 3 {
		t.Fatalf("Hit after rejected payloads = %+v, want 150 absorbed at revision 3", next)
	}
}

func TestParallelHitsOnSeparateShields(t *testing.T) {
	cfg := testShieldConfig()
	cfg.MaxShields = 8
	board := newShieldBoard(t, cfg)
	for index := 0; index < 6; index++ {
		addShield(t, board, fmt.Sprintf("shield-%d", index), 120, 500)
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			shieldID := fmt.Sprintf("shield-%d", slot)
			view, err := board.Hit(shieldID, 0, 10)
			if err != nil {
				failures <- fmt.Errorf("Hit(%s): %w", shieldID, err)
				return
			}
			if view.ArcID != impl.ArcFront || view.Absorbed != 10 {
				failures <- fmt.Errorf("Hit(%s) = %+v, want 10 absorbed by the front arc", shieldID, view)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel hit: %v", err)
	}
	for index := 0; index < 6; index++ {
		shieldID := fmt.Sprintf("shield-%d", index)
		if got := board.Absorbed(shieldID); got != 10 {
			t.Fatalf("Absorbed(%s) = %d, want 10", shieldID, got)
		}
	}
	stats := board.Stats()
	if stats.Shields != 6 || stats.Hits != 6 || stats.Absorbed != 60 || stats.Rejected != 0 || stats.Revision != 12 {
		t.Fatalf("Stats() = %+v, want six independent hits at revision 12", stats)
	}
}
