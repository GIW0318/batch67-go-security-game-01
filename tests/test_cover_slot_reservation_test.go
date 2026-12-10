package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-cover-slot-reservation"
)

func testCoverConfig() impl.CoverConfig {
	return impl.CoverConfig{
		MaxCovers:       8,
		MaxSlots:        16,
		MaxReservations: 4,
		SweepBudget:     2,
	}
}

func newCoverBoard(t *testing.T, cfg impl.CoverConfig) *impl.CoverSlotBoard {
	t.Helper()
	return impl.NewCoverSlotBoard(cfg)
}

func addCover(t *testing.T, board *impl.CoverSlotBoard, coverID string, slots int) impl.CoverView {
	t.Helper()
	view, err := board.AddCover(coverID, slots)
	if err != nil {
		t.Fatalf("AddCover(%s, %d): %v", coverID, slots, err)
	}
	return view
}

func reserveSlot(t *testing.T, board *impl.CoverSlotBoard, playerID, coverID, side string) impl.SlotView {
	t.Helper()
	view, err := board.Reserve(playerID, coverID, side)
	if err != nil {
		t.Fatalf("Reserve(%s, %s, %s): %v", playerID, coverID, side, err)
	}
	return view
}

func slotIndex(slots []impl.SlotView) map[string]impl.SlotView {
	index := make(map[string]impl.SlotView, len(slots))
	for _, slot := range slots {
		index[slot.SlotID] = slot
	}
	return index
}

func idSet(ids []string) map[string]struct{} {
	set := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
	}
	return set
}

func TestNewCoverBoardStartsEmpty(t *testing.T) {
	cfg := testCoverConfig()
	board := newCoverBoard(t, cfg)
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh board", got)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh board", got)
	}
	if _, ok := board.Cover("cover-a"); ok {
		t.Fatal("Cover reported a cover that was never registered")
	}
	if got := board.Covers(); len(got) != 0 {
		t.Fatalf("Covers() = %+v, want none", got)
	}
	if _, ok := board.Slot("cover-a", "cover-a#1"); ok {
		t.Fatal("Slot reported a slot that was never registered")
	}
	if got := board.Slots("cover-a"); len(got) != 0 {
		t.Fatalf("Slots(cover-a) = %+v, want none", got)
	}
	if got := board.AvailableSlots("cover-a"); len(got) != 0 {
		t.Fatalf("AvailableSlots(cover-a) = %+v, want none", got)
	}
	if got := board.SlotsBySide("cover-a", impl.SideLeft); len(got) != 0 {
		t.Fatalf("SlotsBySide(cover-a, left) = %+v, want none", got)
	}
	if _, ok := board.Occupant("cover-a", "cover-a#1"); ok {
		t.Fatal("Occupant reported a player on a slot that was never registered")
	}
	if got := board.ReservePending(); got != 0 {
		t.Fatalf("ReservePending() = %d, want 0", got)
	}
	view := addCover(t, board, "cover-a", 2)
	if view.CoverID != "cover-a" || view.Generation != 1 || view.Destroyed || view.Slots != 2 || view.Occupied != 0 || view.Reserved != 0 || view.Available != 2 || view.Revision != 1 {
		t.Fatalf("AddCover = %+v, want a fresh two slot cover at revision 1", view)
	}
	slots := board.Slots("cover-a")
	if len(slots) != 2 {
		t.Fatalf("Slots(cover-a) = %+v, want two slots", slots)
	}
	for _, slot := range slots {
		if slot.State != impl.SlotFree || slot.PlayerID != "" || slot.Generation != 1 || slot.CoverID != "cover-a" {
			t.Fatalf("slot = %+v, want a free slot of cover-a", slot)
		}
	}
	available := idSet(board.AvailableSlots("cover-a"))
	if len(available) != 2 {
		t.Fatalf("AvailableSlots(cover-a) = %+v, want both slots", available)
	}
	if _, ok := available["cover-a#1"]; !ok {
		t.Fatalf("AvailableSlots(cover-a) = %+v, want cover-a#1", available)
	}
	if _, ok := available["cover-a#2"]; !ok {
		t.Fatalf("AvailableSlots(cover-a) = %+v, want cover-a#2", available)
	}
	stats := board.Stats()
	if stats.Covers != 1 || stats.Slots != 2 || stats.Occupied != 0 || stats.Binds != 0 || stats.Generation != 1 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want one empty cover at revision 1", stats)
	}
}

func TestConfigureAppliesBounds(t *testing.T) {
	board := newCoverBoard(t, testCoverConfig())
	wider := impl.CoverConfig{MaxCovers: 16, MaxSlots: 32, MaxReservations: 8, SweepBudget: 4}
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
		t.Fatalf("Generation() = %d, want 1 because configuration leaves the generation alone", got)
	}
	narrow := wider
	narrow.MaxSlots = 2
	narrow.MaxReservations = 1
	narrow.SweepBudget = 1
	if err := board.Configure(narrow); err != nil {
		t.Fatalf("Configure narrow: %v", err)
	}
	if got := board.Revision(); got != 2 {
		t.Fatalf("Revision() = %d, want 2 after the second configuration", got)
	}
	if _, err := board.AddCover("cover-a", 3); !errors.Is(err, impl.ErrSlotLimit) {
		t.Fatalf("AddCover beyond the narrowed slot bound = %v, want ErrSlotLimit", err)
	}
	addCover(t, board, "cover-a", 2)
	if got := board.Covers(); len(got) != 1 || got[0].Slots != 2 {
		t.Fatalf("Covers() = %+v, want the accepted cover with two slots", got)
	}
	if got := board.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testCoverConfig()
	board := newCoverBoard(t, cfg)
	cases := []struct {
		name string
		cfg  impl.CoverConfig
	}{
		{"zero covers", impl.CoverConfig{MaxCovers: 0, MaxSlots: 4, MaxReservations: 2, SweepBudget: 2}},
		{"negative slots", impl.CoverConfig{MaxCovers: 4, MaxSlots: -1, MaxReservations: 2, SweepBudget: 2}},
		{"zero reservations", impl.CoverConfig{MaxCovers: 4, MaxSlots: 4, MaxReservations: 0, SweepBudget: 2}},
		{"negative sweep budget", impl.CoverConfig{MaxCovers: 4, MaxSlots: 4, MaxReservations: 2, SweepBudget: -3}},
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
	wider.MaxCovers = 12
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted configuration", got)
	}
}

func TestAddCoverAndDestroyCover(t *testing.T) {
	board := newCoverBoard(t, testCoverConfig())
	added := addCover(t, board, "cover-a", 3)
	if added.Slots != 3 || added.Available != 3 || added.Generation != 1 || added.Revision != 1 {
		t.Fatalf("AddCover = %+v, want three free slots at revision 1", added)
	}
	destroyed, err := board.DestroyCover("cover-a")
	if err != nil {
		t.Fatalf("DestroyCover: %v", err)
	}
	if !destroyed.Destroyed || destroyed.Generation != 2 || destroyed.Slots != 3 || destroyed.Occupied != 0 || destroyed.Reserved != 0 || destroyed.Revision != 2 {
		t.Fatalf("DestroyCover = %+v, want a destroyed cover at generation 2", destroyed)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() after the destruction = %d, want 2", got)
	}
	if got := board.Revision(); got != 2 {
		t.Fatalf("Revision() after the destruction = %d, want 2", got)
	}
	slots := board.Slots("cover-a")
	if len(slots) != 3 {
		t.Fatalf("Slots(cover-a) = %+v, want the three stored slots", slots)
	}
	for _, slot := range slots {
		if slot.State != impl.SlotFree || slot.Generation != 2 {
			t.Fatalf("slot after the destruction = %+v, want a free slot of generation 2", slot)
		}
	}
	if _, err := board.DestroyCover("cover-a"); !errors.Is(err, impl.ErrCoverDestroyed) {
		t.Fatalf("repeated DestroyCover = %v, want ErrCoverDestroyed", err)
	}
	if _, err := board.Reserve("alice", "cover-a", impl.SideLeft); !errors.Is(err, impl.ErrCoverDestroyed) {
		t.Fatalf("Reserve on a destroyed cover = %v, want ErrCoverDestroyed", err)
	}
	if got := board.Revision(); got != 2 {
		t.Fatalf("Revision() after rejected operations = %d, want 2", got)
	}
	stats := board.Stats()
	if stats.Destroys != 1 || stats.Rejected != 2 || stats.Covers != 1 || stats.Slots != 3 {
		t.Fatalf("Stats() = %+v, want one destruction and two rejections", stats)
	}
}

func TestReserveAndRelease(t *testing.T) {
	board := newCoverBoard(t, testCoverConfig())
	addCover(t, board, "cover-a", 2)
	first := reserveSlot(t, board, "alice", "cover-a", impl.SideLeft)
	if first.State != impl.SlotBound || first.PlayerID != "alice" || first.Side != impl.SideLeft || first.CoverID != "cover-a" || first.Generation != 1 || first.Revision != 2 {
		t.Fatalf("Reserve = %+v, want a left binding at revision 2", first)
	}
	if occupant, ok := board.Occupant("cover-a", first.SlotID); !ok || occupant != "alice" {
		t.Fatalf("Occupant(%s) = %q/%v, want alice", first.SlotID, occupant, ok)
	}
	if got := board.SlotsBySide("cover-a", impl.SideLeft); len(got) != 1 || got[0] != first.SlotID {
		t.Fatalf("SlotsBySide(left) = %+v, want the bound slot", got)
	}
	second := reserveSlot(t, board, "bob", "cover-a", impl.SideRight)
	if second.State != impl.SlotBound || second.PlayerID != "bob" || second.Side != impl.SideRight || second.SlotID == first.SlotID || second.Revision != 3 {
		t.Fatalf("second Reserve = %+v, want another slot at revision 3", second)
	}
	if err := board.Release("alice", "cover-a"); err != nil {
		t.Fatalf("Release: %v", err)
	}
	freed, ok := board.Slot("cover-a", first.SlotID)
	if !ok || freed.State != impl.SlotFree || freed.PlayerID != "" || freed.Revision != 4 {
		t.Fatalf("Slot after Release = %+v/%v, want a free slot at revision 4", freed, ok)
	}
	again := reserveSlot(t, board, "alice", "cover-a", impl.SideLeft)
	if again.SlotID != first.SlotID || again.Revision != 5 {
		t.Fatalf("Reserve after Release = %+v, want the freed slot at revision 5", again)
	}
	stats := board.Stats()
	if stats.Covers != 1 || stats.Slots != 2 || stats.Occupied != 2 || stats.Binds != 3 || stats.Releases != 1 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want two occupied slots and one release", stats)
	}
}

func TestBeginCommitAndAbort(t *testing.T) {
	board := newCoverBoard(t, testCoverConfig())
	addCover(t, board, "cover-a", 2)
	prepared, err := board.BeginReserve("alice", "cover-a", impl.SideLeft)
	if err != nil {
		t.Fatalf("BeginReserve: %v", err)
	}
	if prepared.CoverID != "cover-a" || prepared.PlayerID != "alice" || prepared.Side != impl.SideLeft || prepared.Generation != 1 || prepared.SlotID == "" || prepared.Revision != 2 {
		t.Fatalf("BeginReserve = %+v, want a prepared left reservation at revision 2", prepared)
	}
	if got := board.ReservePending(); got != 1 {
		t.Fatalf("ReservePending() = %d, want 1", got)
	}
	reserved, ok := board.Slot("cover-a", prepared.SlotID)
	if !ok || reserved.State != impl.SlotReserved || reserved.PlayerID != "" {
		t.Fatalf("Slot after BeginReserve = %+v/%v, want a reserved slot without a player", reserved, ok)
	}
	bound, err := board.CommitReserve(prepared)
	if err != nil {
		t.Fatalf("CommitReserve: %v", err)
	}
	if bound.SlotID != prepared.SlotID || bound.State != impl.SlotBound || bound.PlayerID != "alice" || bound.Side != impl.SideLeft || bound.Revision != 3 {
		t.Fatalf("CommitReserve = %+v, want the reserved slot bound at revision 3", bound)
	}
	if got := board.ReservePending(); got != 0 {
		t.Fatalf("ReservePending() after the commit = %d, want 0", got)
	}
	second, err := board.BeginReserve("bob", "cover-a", impl.SideRight)
	if err != nil {
		t.Fatalf("BeginReserve: %v", err)
	}
	if second.Revision != 4 {
		t.Fatalf("second BeginReserve = %+v, want revision 4", second)
	}
	if err := board.AbortReserve(second); err != nil {
		t.Fatalf("AbortReserve: %v", err)
	}
	if got := board.ReservePending(); got != 0 {
		t.Fatalf("ReservePending() after the abort = %d, want 0", got)
	}
	if _, err := board.CommitReserve(second); !errors.Is(err, impl.ErrReservationUnknown) {
		t.Fatalf("CommitReserve after the abort = %v, want ErrReservationUnknown", err)
	}
	free, ok := board.Slot("cover-a", second.SlotID)
	if !ok || free.State != impl.SlotFree || free.Revision != 5 {
		t.Fatalf("Slot after the abort = %+v/%v, want a free slot at revision 5", free, ok)
	}
	third := reserveSlot(t, board, "carol", "cover-a", impl.SideLeft)
	if third.Revision != 6 || third.SlotID != second.SlotID {
		t.Fatalf("Reserve after the abort = %+v, want the freed slot at revision 6", third)
	}
	stats := board.Stats()
	if stats.Binds != 2 || stats.Reservations != 0 || stats.Occupied != 2 || stats.Rejected != 1 || stats.Revision != 6 {
		t.Fatalf("Stats() = %+v, want two bindings and one rejection", stats)
	}
}

func TestSwitchSideReleasesTheOldSlot(t *testing.T) {
	board := newCoverBoard(t, testCoverConfig())
	addCover(t, board, "cover-a", 2)
	first := reserveSlot(t, board, "alice", "cover-a", impl.SideLeft)
	report, err := board.SwitchSide("alice", "cover-a", impl.SideRight)
	if err != nil {
		t.Fatalf("SwitchSide: %v", err)
	}
	if report.CoverID != "cover-a" || report.PlayerID != "alice" || report.FromSlot != first.SlotID || report.ToSlot == first.SlotID || report.FromSide != impl.SideLeft || report.ToSide != impl.SideRight || report.Revision != 3 {
		t.Fatalf("SwitchSide = %+v, want a move from the left slot to another right slot", report)
	}
	old, ok := board.Slot("cover-a", report.FromSlot)
	if !ok || old.State != impl.SlotFree || old.PlayerID != "" {
		t.Fatalf("old slot after SwitchSide = %+v/%v, want it released", old, ok)
	}
	moved, ok := board.Slot("cover-a", report.ToSlot)
	if !ok || moved.State != impl.SlotBound || moved.PlayerID != "alice" || moved.Side != impl.SideRight {
		t.Fatalf("new slot after SwitchSide = %+v/%v, want alice bound to the right", moved, ok)
	}
	if got := board.SlotsBySide("cover-a", impl.SideRight); len(got) != 1 || got[0] != report.ToSlot {
		t.Fatalf("SlotsBySide(right) = %+v, want the new slot", got)
	}
	if err := board.Release("alice", "cover-a"); err != nil {
		t.Fatalf("Release: %v", err)
	}
	stats := board.Stats()
	if stats.Switches != 1 || stats.Binds != 1 || stats.Releases != 1 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want one switch and one release", stats)
	}
}

func TestReserveRejectsInvalidInput(t *testing.T) {
	board := newCoverBoard(t, testCoverConfig())
	addCover(t, board, "cover-a", 1)
	if _, err := board.BeginReserve("", "cover-a", impl.SideLeft); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginReserve with an empty player = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.BeginReserve("alice", "", impl.SideLeft); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginReserve with an empty cover = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.BeginReserve("alice", "cover-a", "middle"); !errors.Is(err, impl.ErrSideInvalid) {
		t.Fatalf("BeginReserve with an unknown side = %v, want ErrSideInvalid", err)
	}
	if _, err := board.BeginReserve("alice", "cover-x", impl.SideLeft); !errors.Is(err, impl.ErrCoverUnknown) {
		t.Fatalf("BeginReserve on an unknown cover = %v, want ErrCoverUnknown", err)
	}
	bound := reserveSlot(t, board, "alice", "cover-a", impl.SideLeft)
	if bound.Revision != 2 {
		t.Fatalf("Reserve = %+v, want revision 2", bound)
	}
	if _, err := board.Reserve("bob", "cover-a", impl.SideLeft); !errors.Is(err, impl.ErrSlotOccupied) {
		t.Fatalf("Reserve on a full cover = %v, want ErrSlotOccupied", err)
	}
	if _, err := board.Reserve("alice", "cover-a", impl.SideRight); !errors.Is(err, impl.ErrPlayerBound) {
		t.Fatalf("Reserve for a player who already holds a slot = %v, want ErrPlayerBound", err)
	}
	if err := board.Release("bob", "cover-a"); !errors.Is(err, impl.ErrNotBound) {
		t.Fatalf("Release for a player without a slot = %v, want ErrNotBound", err)
	}
	if got := board.Revision(); got != 2 {
		t.Fatalf("Revision() after the rejections = %d, want 2", got)
	}
	stats := board.Stats()
	if stats.Rejected != 7 || stats.Occupied != 1 || stats.Binds != 1 {
		t.Fatalf("Stats() = %+v, want one binding and seven rejections", stats)
	}
}

func TestCommitAndAbortRejectUnknownHandles(t *testing.T) {
	board := newCoverBoard(t, testCoverConfig())
	addCover(t, board, "cover-a", 1)
	if _, err := board.CommitReserve(impl.Reservation{}); !errors.Is(err, impl.ErrReservationUnknown) {
		t.Fatalf("CommitReserve with an empty handle = %v, want ErrReservationUnknown", err)
	}
	first, err := board.BeginReserve("alice", "cover-a", impl.SideLeft)
	if err != nil {
		t.Fatalf("BeginReserve: %v", err)
	}
	if err := board.AbortReserve(first); err != nil {
		t.Fatalf("AbortReserve: %v", err)
	}
	if _, err := board.CommitReserve(first); !errors.Is(err, impl.ErrReservationUnknown) {
		t.Fatalf("CommitReserve after abort = %v, want ErrReservationUnknown", err)
	}
	second, err := board.BeginReserve("alice", "cover-a", impl.SideLeft)
	if err != nil {
		t.Fatalf("BeginReserve: %v", err)
	}
	if _, err := board.CommitReserve(second); err != nil {
		t.Fatalf("CommitReserve: %v", err)
	}
	if _, err := board.CommitReserve(second); !errors.Is(err, impl.ErrReservationUnknown) {
		t.Fatalf("repeated CommitReserve = %v, want ErrReservationUnknown", err)
	}
	if _, err := board.BeginReserve("alice", "cover-a", impl.SideLeft); !errors.Is(err, impl.ErrSlotOccupied) {
		t.Fatalf("BeginReserve on a full cover = %v, want ErrSlotOccupied", err)
	}
	stats := board.Stats()
	if stats.Rejected != 3 || stats.Binds != 1 || stats.Occupied != 1 {
		t.Fatalf("Stats() = %+v, want one binding and three rejections", stats)
	}
}

func TestDestroyCoverReleasesBindings(t *testing.T) {
	board := newCoverBoard(t, testCoverConfig())
	addCover(t, board, "cover-a", 2)
	left := reserveSlot(t, board, "alice", "cover-a", impl.SideLeft)
	right := reserveSlot(t, board, "bob", "cover-a", impl.SideRight)
	if left.SlotID == right.SlotID {
		t.Fatal("two reservations returned the same slot")
	}
	destroyed, err := board.DestroyCover("cover-a")
	if err != nil {
		t.Fatalf("DestroyCover: %v", err)
	}
	if !destroyed.Destroyed || destroyed.Generation != 2 || destroyed.Occupied != 0 || destroyed.Reserved != 0 || destroyed.Revision != 4 {
		t.Fatalf("DestroyCover = %+v, want all bindings released at revision 4", destroyed)
	}
	if err := board.Release("alice", "cover-a"); !errors.Is(err, impl.ErrNotBound) {
		t.Fatalf("Release after the destruction = %v, want ErrNotBound", err)
	}
	if _, err := board.Reserve("carol", "cover-a", impl.SideLeft); !errors.Is(err, impl.ErrCoverDestroyed) {
		t.Fatalf("Reserve after the destruction = %v, want ErrCoverDestroyed", err)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
	stats := board.Stats()
	if stats.Destroys != 1 || stats.Rejected != 2 || stats.Releases != 0 {
		t.Fatalf("Stats() = %+v, want one destruction and two rejections", stats)
	}
}

func TestCoverAndSlotCapacity(t *testing.T) {
	cfg := testCoverConfig()
	cfg.MaxCovers = 2
	cfg.MaxSlots = 3
	board := newCoverBoard(t, cfg)
	addCover(t, board, "cover-a", 2)
	if _, err := board.AddCover("cover-b", 2); !errors.Is(err, impl.ErrSlotLimit) {
		t.Fatalf("AddCover beyond the slot bound = %v, want ErrSlotLimit", err)
	}
	addCover(t, board, "cover-b", 1)
	if _, err := board.AddCover("cover-c", 1); !errors.Is(err, impl.ErrCoverLimit) {
		t.Fatalf("AddCover beyond the cover bound = %v, want ErrCoverLimit", err)
	}
	if _, err := board.AddCover("cover-a", 1); !errors.Is(err, impl.ErrCoverExists) {
		t.Fatalf("duplicate AddCover = %v, want ErrCoverExists", err)
	}
	if _, err := board.AddCover("", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddCover with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddCover("cover-c", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddCover with no slots = %v, want ErrInvalidArgument", err)
	}
	if got := board.Covers(); len(got) != 2 {
		t.Fatalf("Covers() = %+v, want the two accepted covers", got)
	}
	stats := board.Stats()
	if stats.Covers != 2 || stats.Slots != 3 || stats.Rejected != 5 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want two covers, three slots and five rejections", stats)
	}
}

func TestSweepRespectsBudget(t *testing.T) {
	cfg := testCoverConfig()
	cfg.MaxCovers = 8
	cfg.SweepBudget = 2
	board := newCoverBoard(t, cfg)
	for index := 0; index < 5; index++ {
		addCover(t, board, fmt.Sprintf("cover-%d", index), 1)
	}
	if got := board.Revision(); got != 5 {
		t.Fatalf("Revision() = %d, want 5", got)
	}
	first, err := board.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if first.Examined != 2 || first.Refreshed != 0 || first.Destroyed != 0 || first.Remaining != 3 || first.BudgetLeft != 0 || first.Generation != 1 {
		t.Fatalf("first Sweep = %+v, want two of five covers at generation 1", first)
	}
	second, err := board.Sweep()
	if err != nil {
		t.Fatalf("second Sweep: %v", err)
	}
	if second.Examined != 2 || second.Remaining != 1 || second.BudgetLeft != 0 {
		t.Fatalf("second Sweep = %+v, want the next two covers", second)
	}
	third, err := board.Sweep()
	if err != nil {
		t.Fatalf("third Sweep: %v", err)
	}
	if third.Examined != 1 || third.Remaining != 0 || third.BudgetLeft != 1 {
		t.Fatalf("third Sweep = %+v, want the last cover and one unused inspection", third)
	}
	fourth, err := board.Sweep()
	if err != nil {
		t.Fatalf("fourth Sweep: %v", err)
	}
	if fourth.Examined != 2 || fourth.Remaining != 3 || fourth.BudgetLeft != 0 {
		t.Fatalf("fourth Sweep = %+v, want the cycle to wrap", fourth)
	}
	if got := board.Revision(); got != 5 {
		t.Fatalf("Revision() after the sweeps = %d, want 5", got)
	}
	stats := board.Stats()
	if stats.Sweeps != 4 || stats.Covers != 5 {
		t.Fatalf("Stats() = %+v, want four sweeps over five covers", stats)
	}
}

func TestSnapshotRoundTripKeepsBindings(t *testing.T) {
	cfg := testCoverConfig()
	board := newCoverBoard(t, cfg)
	addCover(t, board, "cover-a", 2)
	addCover(t, board, "cover-b", 1)
	bound := reserveSlot(t, board, "alice", "cover-a", impl.SideLeft)
	if bound.Revision != 3 {
		t.Fatalf("Reserve = %+v, want revision 3", bound)
	}
	payload, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(payload) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewCoverSlotBoard(impl.CoverConfig{MaxCovers: 1, MaxSlots: 1, MaxReservations: 1, SweepBudget: 1})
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
	if got := fresh.Covers(); len(got) != 2 {
		t.Fatalf("Covers() after Restore = %+v, want two covers", got)
	}
	restored, ok := fresh.Slot("cover-a", bound.SlotID)
	if !ok || restored.State != impl.SlotBound || restored.PlayerID != "alice" || restored.Side != impl.SideLeft || restored.Revision != 3 {
		t.Fatalf("Slot after Restore = %+v/%v, want alice's restored binding", restored, ok)
	}
	if occupant, ok := fresh.Occupant("cover-a", bound.SlotID); !ok || occupant != "alice" {
		t.Fatalf("Occupant after Restore = %q/%v, want alice", occupant, ok)
	}
	second := reserveSlot(t, fresh, "bob", "cover-b", impl.SideRight)
	if second.Revision != 4 || second.State != impl.SlotBound {
		t.Fatalf("Reserve after Restore = %+v, want a new binding at revision 4", second)
	}
	third := reserveSlot(t, fresh, "carol", "cover-a", impl.SideRight)
	if third.Revision != 5 || third.SlotID == bound.SlotID {
		t.Fatalf("Reserve on the restored cover = %+v, want the free slot at revision 5", third)
	}
	stats := fresh.Stats()
	if stats.Covers != 2 || stats.Slots != 3 || stats.Occupied != 3 || stats.Binds != 3 || stats.Revision != 5 {
		t.Fatalf("Stats() after Restore = %+v, want three occupied slots", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	board := newCoverBoard(t, testCoverConfig())
	addCover(t, board, "cover-a", 2)
	bound := reserveSlot(t, board, "alice", "cover-a", impl.SideLeft)
	if bound.Revision != 2 {
		t.Fatalf("Reserve = %+v, want revision 2", bound)
	}
	payload, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(payload) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(payload))
	}
	bad := [][]byte{
		nil,
		[]byte("not-a-cover-slot-snapshot"),
		payload[:len(payload)/2],
		payload[:len(payload)-1],
	}
	for index, data := range bad {
		if err := board.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(data), err)
		}
		if got := board.Covers(); len(got) != 1 {
			t.Fatalf("Covers() after rejected payload %d = %+v, want the live cover", index, got)
		}
		if got := board.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", index, got)
		}
		if got := board.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", index, got)
		}
		stored, ok := board.Slot("cover-a", bound.SlotID)
		if !ok || stored.State != impl.SlotBound || stored.PlayerID != "alice" {
			t.Fatalf("Slot after rejected payload %d = %+v/%v, want the live binding", index, stored, ok)
		}
	}
	second := reserveSlot(t, board, "bob", "cover-a", impl.SideRight)
	if second.Revision != 3 || second.State != impl.SlotBound {
		t.Fatalf("Reserve after rejected payloads = %+v, want a new binding at revision 3", second)
	}
	stats := board.Stats()
	if stats.Covers != 1 || stats.Occupied != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live board untouched", stats)
	}
}

func TestParallelReservationsOnSeparateCovers(t *testing.T) {
	cfg := testCoverConfig()
	cfg.MaxCovers = 8
	cfg.MaxSlots = 8
	board := newCoverBoard(t, cfg)
	for index := 0; index < 6; index++ {
		addCover(t, board, fmt.Sprintf("cover-%d", index), 1)
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			coverID := fmt.Sprintf("cover-%d", slot)
			playerID := fmt.Sprintf("player-%d", slot)
			view, err := board.Reserve(playerID, coverID, impl.SideLeft)
			if err != nil {
				failures <- fmt.Errorf("Reserve(%s, %s): %w", playerID, coverID, err)
				return
			}
			if view.State != impl.SlotBound || view.PlayerID != playerID {
				failures <- fmt.Errorf("Reserve(%s, %s) = %+v, want a bound slot", playerID, coverID, view)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel reservation: %v", err)
	}
	for index := 0; index < 6; index++ {
		coverID := fmt.Sprintf("cover-%d", index)
		playerID := fmt.Sprintf("player-%d", index)
		view, ok := board.Cover(coverID)
		if !ok || view.Occupied != 1 {
			t.Fatalf("Cover(%s) = %+v/%v, want one occupied slot", coverID, view, ok)
		}
		slots := board.Slots(coverID)
		if len(slots) != 1 || slots[0].PlayerID != playerID || slots[0].Side != impl.SideLeft {
			t.Fatalf("Slots(%s) = %+v, want the single player binding", coverID, slots)
		}
	}
	stats := board.Stats()
	if stats.Covers != 6 || stats.Slots != 6 || stats.Occupied != 6 || stats.Binds != 6 || stats.Rejected != 0 || stats.Revision != 12 {
		t.Fatalf("Stats() = %+v, want six independent bindings at revision 12", stats)
	}
}
