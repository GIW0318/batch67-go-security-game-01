package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-zipline-ride-reservation"
)

func testZiplineConfig() impl.ZiplineConfig {
	return impl.ZiplineConfig{
		MaxAnchors:    8,
		MaxLines:      8,
		MaxRiders:     8,
		MaxChairs:     8,
		RebuildBudget: 4,
	}
}

func newZiplineLedger(t *testing.T, cfg impl.ZiplineConfig) *impl.ZiplineReservationLedger {
	t.Helper()
	return impl.NewZiplineReservationLedger(cfg)
}

func addZiplineLine(t *testing.T, ledger *impl.ZiplineReservationLedger, lineID, from, to string, capacity int) impl.ZiplineLine {
	t.Helper()
	line, err := ledger.AddLine(impl.ZiplineLine{ID: lineID, From: from, To: to, Capacity: capacity})
	if err != nil {
		t.Fatalf("AddLine(%s, %s, %s, %d): %v", lineID, from, to, capacity, err)
	}
	return line
}

func placeZiplineRider(t *testing.T, ledger *impl.ZiplineReservationLedger, riderID, anchor string) impl.ZiplineRider {
	t.Helper()
	rider, err := ledger.Place(riderID, anchor)
	if err != nil {
		t.Fatalf("Place(%s, %s): %v", riderID, anchor, err)
	}
	return rider
}

func reserveZiplineChair(t *testing.T, ledger *impl.ZiplineReservationLedger, riderID, lineID string) impl.ZiplineChair {
	t.Helper()
	chair, err := ledger.Reserve(riderID, lineID)
	if err != nil {
		t.Fatalf("Reserve(%s, %s): %v", riderID, lineID, err)
	}
	return chair
}

func boardZiplineChair(t *testing.T, ledger *impl.ZiplineReservationLedger, chairID string) impl.ZiplineRide {
	t.Helper()
	ride, err := ledger.Board(chairID)
	if err != nil {
		t.Fatalf("Board(%s): %v", chairID, err)
	}
	return ride
}

func reachableSet(t *testing.T, ledger *impl.ZiplineReservationLedger, from string, want []string) {
	t.Helper()
	got := ledger.Reachable(from)
	if len(got) != len(want) {
		t.Fatalf("Reachable(%s) = %+v, want %+v", from, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Reachable(%s) = %+v, want %+v", from, got, want)
		}
	}
}

func TestNewZiplineLedgerStartsEmpty(t *testing.T) {
	cfg := testZiplineConfig()
	ledger := newZiplineLedger(t, cfg)
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if got := ledger.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh ledger", got)
	}
	stats := ledger.Stats()
	if stats.Anchors != 0 || stats.Lines != 0 || stats.Active != 0 || stats.Riders != 0 || stats.Chairs != 0 || stats.Rides != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty ledger at generation 1", stats)
	}
	if got := ledger.Lines(); len(got) != 0 {
		t.Fatalf("Lines() = %+v, want no lines", got)
	}
	if _, ok := ledger.Line("line-a"); ok {
		t.Fatal("Line reported a line that was never registered")
	}
	if got := ledger.Riders(); len(got) != 0 {
		t.Fatalf("Riders() = %+v, want no riders", got)
	}
	if _, ok := ledger.Rider("rider-a"); ok {
		t.Fatal("Rider reported a rider that was never tracked")
	}
	if got := ledger.Chairs(); len(got) != 0 {
		t.Fatalf("Chairs() = %+v, want no chairs", got)
	}
	if _, ok := ledger.Chair("chair-a"); ok {
		t.Fatal("Chair reported a chair that was never reserved")
	}
	reachableSet(t, ledger, "anchor-a", nil)
	if got := ledger.ReachPending(); got != 0 {
		t.Fatalf("ReachPending() = %d, want 0", got)
	}
	if got := ledger.LineRiders("line-a"); len(got) != 0 {
		t.Fatalf("LineRiders(line-a) = %+v, want none", got)
	}
	line := addZiplineLine(t, ledger, "line-a", "anchor-a", "anchor-b", 4)
	if line.ID != "line-a" || line.From != "anchor-a" || line.To != "anchor-b" || line.Capacity != 4 || line.Generation != 1 || !line.Active {
		t.Fatalf("AddLine = %+v, want an active first generation line", line)
	}
	if got := ledger.Revision(); got != 1 {
		t.Fatalf("Revision() after the first line = %d, want 1", got)
	}
	reachableSet(t, ledger, "anchor-a", []string{"anchor-b"})
	stats = ledger.Stats()
	if stats.Lines != 1 || stats.Active != 1 || stats.Anchors != 2 {
		t.Fatalf("Stats() = %+v, want one line over two anchors", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testZiplineConfig()
	ledger := newZiplineLedger(t, cfg)
	cases := []struct {
		name string
		cfg  impl.ZiplineConfig
	}{
		{"zero anchors", impl.ZiplineConfig{MaxAnchors: 0, MaxLines: 2, MaxRiders: 2, MaxChairs: 2, RebuildBudget: 2}},
		{"negative lines", impl.ZiplineConfig{MaxAnchors: 2, MaxLines: -1, MaxRiders: 2, MaxChairs: 2, RebuildBudget: 2}},
		{"zero riders", impl.ZiplineConfig{MaxAnchors: 2, MaxLines: 2, MaxRiders: 0, MaxChairs: 2, RebuildBudget: 2}},
		{"negative chairs", impl.ZiplineConfig{MaxAnchors: 2, MaxLines: 2, MaxRiders: 2, MaxChairs: -3, RebuildBudget: 2}},
		{"zero rebuild budget", impl.ZiplineConfig{MaxAnchors: 2, MaxLines: 2, MaxRiders: 2, MaxChairs: 2, RebuildBudget: 0}},
	}
	for _, testCase := range cases {
		if err := ledger.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxLines = 12
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() after one accepted configuration = %d, want 2", got)
	}
	if got := ledger.Revision(); got != 0 {
		t.Fatalf("Revision() after configuration = %d, want 0", got)
	}
}

func TestConfigureShrinkKeepsLines(t *testing.T) {
	cfg := testZiplineConfig()
	ledger := newZiplineLedger(t, cfg)
	addZiplineLine(t, ledger, "line-a", "anchor-a", "anchor-b", 4)
	addZiplineLine(t, ledger, "line-b", "anchor-b", "anchor-c", 4)
	addZiplineLine(t, ledger, "line-c", "anchor-c", "anchor-d", 4)
	placeZiplineRider(t, ledger, "rider-a", "anchor-a")
	tight := cfg
	tight.MaxAnchors = 3
	tight.MaxLines = 2
	tight.MaxRiders = 1
	tight.MaxChairs = 1
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Lines(); len(got) != 3 {
		t.Fatalf("Lines() after shrinking = %+v, want all three lines preserved", got)
	}
	if got := ledger.Riders(); len(got) != 1 {
		t.Fatalf("Riders() after shrinking = %+v, want the tracked rider preserved", got)
	}
	if _, err := ledger.AddLine(impl.ZiplineLine{ID: "line-d", From: "anchor-d", To: "anchor-e", Capacity: 4}); !errors.Is(err, impl.ErrLineLimit) {
		t.Fatalf("AddLine beyond the shrunk line bound = %v, want ErrLineLimit", err)
	}
	if _, err := ledger.Place("rider-b", "anchor-d"); !errors.Is(err, impl.ErrRiderLimit) {
		t.Fatalf("Place beyond the shrunk rider bound = %v, want ErrRiderLimit", err)
	}
	reachableSet(t, ledger, "anchor-a", []string{"anchor-b", "anchor-c", "anchor-d"})
	chair := reserveZiplineChair(t, ledger, "rider-a", "line-a")
	if chair.LineID != "line-a" || chair.Generation != 1 {
		t.Fatalf("Reserve after shrinking = %+v, want the preserved first generation line", chair)
	}
	stats := ledger.Stats()
	if stats.Lines != 3 || stats.Active != 3 || stats.Riders != 1 || stats.Chairs != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want the preserved lines and rider", stats)
	}
}

func TestAddLineAndReachability(t *testing.T) {
	ledger := newZiplineLedger(t, testZiplineConfig())
	first := addZiplineLine(t, ledger, "line-a", "anchor-a", "anchor-b", 4)
	second := addZiplineLine(t, ledger, "line-b", "anchor-b", "anchor-c", 4)
	third := addZiplineLine(t, ledger, "line-c", "anchor-c", "anchor-d", 4)
	if first.Generation != 1 || second.Generation != 1 || third.Generation != 1 {
		t.Fatalf("new lines = %d/%d/%d, want first generation for each", first.Generation, second.Generation, third.Generation)
	}
	lines := ledger.Lines()
	if len(lines) != 3 || lines[0].ID != "line-a" || lines[1].ID != "line-b" || lines[2].ID != "line-c" {
		t.Fatalf("Lines() = %+v, want the three lines in identifier order", lines)
	}
	reachableSet(t, ledger, "anchor-a", []string{"anchor-b", "anchor-c", "anchor-d"})
	reachableSet(t, ledger, "anchor-b", []string{"anchor-c", "anchor-d"})
	reachableSet(t, ledger, "anchor-c", []string{"anchor-d"})
	reachableSet(t, ledger, "anchor-d", nil)
	reachableSet(t, ledger, "anchor-x", nil)
	stats := ledger.Stats()
	if stats.Lines != 3 || stats.Active != 3 || stats.Anchors != 4 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want three active lines at revision 3", stats)
	}
}

func TestReserveAndBoard(t *testing.T) {
	ledger := newZiplineLedger(t, testZiplineConfig())
	addZiplineLine(t, ledger, "line-a", "anchor-a", "anchor-b", 4)
	addZiplineLine(t, ledger, "line-b", "anchor-b", "anchor-c", 4)
	placeZiplineRider(t, ledger, "rider-a", "anchor-a")
	chair := reserveZiplineChair(t, ledger, "rider-a", "line-a")
	if chair.ChairID == "" || chair.RiderID != "rider-a" || chair.LineID != "line-a" || chair.Generation != 1 || !chair.Active {
		t.Fatalf("Reserve = %+v, want an active first generation chair", chair)
	}
	stored, ok := ledger.Rider("rider-a")
	if !ok || stored.Chair != chair.ChairID || stored.Anchor != "anchor-a" {
		t.Fatalf("Rider after the reservation = %+v/%v, want the chair reference", stored, ok)
	}
	line, ok := ledger.Line("line-a")
	if !ok || line.Riders != 1 {
		t.Fatalf("Line after the reservation = %+v/%v, want one rider", line, ok)
	}
	ride := boardZiplineChair(t, ledger, chair.ChairID)
	if ride.From != "anchor-a" || ride.To != "anchor-b" || ride.Generation != 1 || ride.RiderID != "rider-a" {
		t.Fatalf("Board = %+v, want a ride from anchor-a to anchor-b", ride)
	}
	stored, ok = ledger.Rider("rider-a")
	if !ok || stored.Anchor != "anchor-b" || stored.Chair != "" || stored.Rides != 1 {
		t.Fatalf("Rider after the ride = %+v/%v, want anchor-b and no chair", stored, ok)
	}
	released, ok := ledger.Chair(chair.ChairID)
	if !ok || released.Active {
		t.Fatalf("Chair after the ride = %+v/%v, want a released chair", released, ok)
	}
	line, ok = ledger.Line("line-a")
	if !ok || line.Riders != 0 {
		t.Fatalf("Line after the ride = %+v/%v, want no riders", line, ok)
	}
	second := reserveZiplineChair(t, ledger, "rider-a", "line-b")
	if second.LineID != "line-b" || second.Generation != 1 {
		t.Fatalf("second Reserve = %+v, want the connecting line", second)
	}
	boardZiplineChair(t, ledger, second.ChairID)
	stats := ledger.Stats()
	if stats.Rides != 2 || stats.Chairs != 0 || stats.Riders != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want two rides", stats)
	}
}

func TestAutoPlaceOnReserve(t *testing.T) {
	ledger := newZiplineLedger(t, testZiplineConfig())
	addZiplineLine(t, ledger, "line-a", "anchor-a", "anchor-b", 4)
	addZiplineLine(t, ledger, "line-b", "anchor-b", "anchor-c", 4)
	chair := reserveZiplineChair(t, ledger, "rider-a", "line-b")
	if chair.RiderID != "rider-a" || chair.LineID != "line-b" {
		t.Fatalf("Reserve for an unknown rider = %+v, want the chair on line-b", chair)
	}
	rider, ok := ledger.Rider("rider-a")
	if !ok || rider.Anchor != "anchor-b" || rider.Chair != chair.ChairID {
		t.Fatalf("Rider after the reservation = %+v/%v, want the body placed on the departure anchor", rider, ok)
	}
	ride := boardZiplineChair(t, ledger, chair.ChairID)
	if ride.From != "anchor-b" || ride.To != "anchor-c" {
		t.Fatalf("Board = %+v, want the ride from anchor-b to anchor-c", ride)
	}
	if got := ledger.Riders(); len(got) != 1 || got[0].ID != "rider-a" || got[0].Rides != 1 {
		t.Fatalf("Riders() = %+v, want rider-a with one ride", got)
	}
	stats := ledger.Stats()
	if stats.Riders != 1 || stats.Rides != 1 || stats.Anchors != 3 {
		t.Fatalf("Stats() = %+v, want one rider over three anchors", stats)
	}
}

func TestChairQueriesAndLineRiders(t *testing.T) {
	ledger := newZiplineLedger(t, testZiplineConfig())
	addZiplineLine(t, ledger, "line-a", "anchor-a", "anchor-b", 4)
	placeZiplineRider(t, ledger, "rider-a", "anchor-a")
	placeZiplineRider(t, ledger, "rider-b", "anchor-a")
	first := reserveZiplineChair(t, ledger, "rider-a", "line-a")
	second := reserveZiplineChair(t, ledger, "rider-b", "line-a")
	if first.ChairID == second.ChairID {
		t.Fatalf("two reservations share the chair identifier %q", first.ChairID)
	}
	riders := ledger.LineRiders("line-a")
	if len(riders) != 2 || riders[0] != "rider-a" || riders[1] != "rider-b" {
		t.Fatalf("LineRiders(line-a) = %+v, want rider-a then rider-b", riders)
	}
	chairs := ledger.Chairs()
	if len(chairs) != 2 {
		t.Fatalf("Chairs() = %+v, want both reservations", chairs)
	}
	seenFirst := false
	seenSecond := false
	for _, stored := range chairs {
		if stored.ChairID == first.ChairID {
			seenFirst = true
		}
		if stored.ChairID == second.ChairID {
			seenSecond = true
		}
	}
	if !seenFirst || !seenSecond {
		t.Fatalf("Chairs() = %+v, want %q and %q", chairs, first.ChairID, second.ChairID)
	}
	released, err := ledger.Cancel(first.ChairID)
	if err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if released.Active {
		t.Fatalf("Cancel = %+v, want a released chair", released)
	}
	riders = ledger.LineRiders("line-a")
	if len(riders) != 1 || riders[0] != "rider-b" {
		t.Fatalf("LineRiders(line-a) after the cancellation = %+v, want rider-b only", riders)
	}
	rider, ok := ledger.Rider("rider-a")
	if !ok || rider.Chair != "" {
		t.Fatalf("Rider after the cancellation = %+v/%v, want no chair", rider, ok)
	}
	again := reserveZiplineChair(t, ledger, "rider-a", "line-a")
	if again.ChairID == first.ChairID {
		t.Fatalf("Reserve after a cancellation reused the released chair %q", again.ChairID)
	}
	line, ok := ledger.Line("line-a")
	if !ok || line.Riders != 2 {
		t.Fatalf("Line after the second reservation = %+v/%v, want two riders", line, ok)
	}
	stats := ledger.Stats()
	if stats.Chairs != 2 || stats.Cancels != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want two chairs and one cancellation", stats)
	}
}

func TestReserveRejectsUnreachableAndDuplicate(t *testing.T) {
	ledger := newZiplineLedger(t, testZiplineConfig())
	addZiplineLine(t, ledger, "line-a", "anchor-a", "anchor-b", 4)
	addZiplineLine(t, ledger, "line-b", "anchor-b", "anchor-c", 1)
	addZiplineLine(t, ledger, "line-c", "anchor-c", "anchor-d", 4)
	addZiplineLine(t, ledger, "line-x", "anchor-x", "anchor-y", 4)
	placeZiplineRider(t, ledger, "rider-a", "anchor-a")
	if _, err := ledger.Reserve("rider-a", "line-x"); !errors.Is(err, impl.ErrUnreachable) {
		t.Fatalf("Reserve on an unreachable line = %v, want ErrUnreachable", err)
	}
	first := reserveZiplineChair(t, ledger, "rider-a", "line-a")
	if _, err := ledger.Reserve("rider-a", "line-b"); !errors.Is(err, impl.ErrRiderBusy) {
		t.Fatalf("second Reserve for the same rider = %v, want ErrRiderBusy", err)
	}
	placeZiplineRider(t, ledger, "rider-b", "anchor-b")
	placeZiplineRider(t, ledger, "rider-c", "anchor-b")
	reserveZiplineChair(t, ledger, "rider-b", "line-b")
	if _, err := ledger.Reserve("rider-c", "line-b"); !errors.Is(err, impl.ErrLineFull) {
		t.Fatalf("Reserve on a full line = %v, want ErrLineFull", err)
	}
	if _, err := ledger.Reserve("rider-c", "line-z"); !errors.Is(err, impl.ErrLineUnknown) {
		t.Fatalf("Reserve on an unknown line = %v, want ErrLineUnknown", err)
	}
	ride := boardZiplineChair(t, ledger, first.ChairID)
	if ride.To != "anchor-b" {
		t.Fatalf("Board with the valid chair = %+v, want anchor-b", ride)
	}
	stats := ledger.Stats()
	if stats.Rejected != 4 || stats.Rides != 1 || stats.Chairs != 1 {
		t.Fatalf("Stats() = %+v, want four rejections and one held chair", stats)
	}
}

func TestAddLineRejectsBadInput(t *testing.T) {
	ledger := newZiplineLedger(t, testZiplineConfig())
	bad := []impl.ZiplineLine{
		{ID: "", From: "anchor-a", To: "anchor-b", Capacity: 2},
		{ID: "line-a", From: "", To: "anchor-b", Capacity: 2},
		{ID: "line-a", From: "anchor-a", To: "", Capacity: 2},
		{ID: "line-a", From: "anchor-a", To: "anchor-a", Capacity: 2},
		{ID: "line-a", From: "anchor-a", To: "anchor-b", Capacity: 0},
	}
	for i, line := range bad {
		if _, err := ledger.AddLine(line); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("AddLine(case %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	addZiplineLine(t, ledger, "line-a", "anchor-a", "anchor-b", 2)
	if _, err := ledger.AddLine(impl.ZiplineLine{ID: "line-a", From: "anchor-c", To: "anchor-d", Capacity: 2}); !errors.Is(err, impl.ErrLineExists) {
		t.Fatalf("duplicate AddLine = %v, want ErrLineExists", err)
	}
	if _, err := ledger.Rewire("line-x", "anchor-c", "anchor-d"); !errors.Is(err, impl.ErrLineUnknown) {
		t.Fatalf("Rewire on an unknown line = %v, want ErrLineUnknown", err)
	}
	if _, err := ledger.Rewire("line-a", "anchor-a", "anchor-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Rewire onto the same anchor = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Remove("line-x"); !errors.Is(err, impl.ErrLineUnknown) {
		t.Fatalf("Remove on an unknown line = %v, want ErrLineUnknown", err)
	}
	removed, err := ledger.Remove("line-a")
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if removed.Active {
		t.Fatalf("Remove = %+v, want a retired line", removed)
	}
	if _, err := ledger.Remove("line-a"); !errors.Is(err, impl.ErrLineRetired) {
		t.Fatalf("repeated Remove = %v, want ErrLineRetired", err)
	}
	if _, err := ledger.Rewire("line-a", "anchor-c", "anchor-d"); !errors.Is(err, impl.ErrLineRetired) {
		t.Fatalf("Rewire on a retired line = %v, want ErrLineRetired", err)
	}
	if _, err := ledger.AddLine(impl.ZiplineLine{ID: "line-a", From: "anchor-c", To: "anchor-d", Capacity: 2}); !errors.Is(err, impl.ErrLineExists) {
		t.Fatalf("AddLine over a retired identifier = %v, want ErrLineExists", err)
	}
	stats := ledger.Stats()
	if stats.Rejected != 12 || stats.Lines != 1 || stats.Active != 0 {
		t.Fatalf("Stats() = %+v, want twelve rejections and one retired line", stats)
	}
}

func TestPlaceAndRewireRejectBadState(t *testing.T) {
	ledger := newZiplineLedger(t, testZiplineConfig())
	if _, err := ledger.Place("", "anchor-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Place with an empty rider = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Place("rider-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Place with an empty anchor = %v, want ErrInvalidArgument", err)
	}
	placeZiplineRider(t, ledger, "rider-a", "anchor-a")
	line := addZiplineLine(t, ledger, "line-a", "anchor-a", "anchor-b", 2)
	if line.Generation != 1 {
		t.Fatalf("AddLine = %+v, want the first generation", line)
	}
	chair := reserveZiplineChair(t, ledger, "rider-a", "line-a")
	if _, err := ledger.Place("rider-a", "anchor-b"); !errors.Is(err, impl.ErrRiderBusy) {
		t.Fatalf("Place while holding a chair = %v, want ErrRiderBusy", err)
	}
	if _, err := ledger.Rewire("line-a", "anchor-c", "anchor-d"); !errors.Is(err, impl.ErrLineBusy) {
		t.Fatalf("Rewire while carrying riders = %v, want ErrLineBusy", err)
	}
	if _, err := ledger.Cancel(chair.ChairID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	moved := placeZiplineRider(t, ledger, "rider-a", "anchor-b")
	if moved.Anchor != "anchor-b" || moved.Chair != "" {
		t.Fatalf("Place after the cancellation = %+v, want the rider moved", moved)
	}
	rewired, err := ledger.Rewire("line-a", "anchor-c", "anchor-d")
	if err != nil {
		t.Fatalf("Rewire: %v", err)
	}
	if rewired.Generation != 2 || rewired.From != "anchor-c" || rewired.To != "anchor-d" || !rewired.Active {
		t.Fatalf("Rewire = %+v, want the second generation over the new anchors", rewired)
	}
	stats := ledger.Stats()
	if stats.Rejected != 4 || stats.Cancels != 1 || stats.Active != 1 {
		t.Fatalf("Stats() = %+v, want four rejections and one cancellation", stats)
	}
}

func TestLineAndChairCapacity(t *testing.T) {
	cfg := testZiplineConfig()
	cfg.MaxAnchors = 4
	cfg.MaxLines = 2
	cfg.MaxRiders = 2
	cfg.MaxChairs = 1
	ledger := newZiplineLedger(t, cfg)
	addZiplineLine(t, ledger, "line-a", "anchor-a", "anchor-b", 4)
	addZiplineLine(t, ledger, "line-b", "anchor-b", "anchor-c", 4)
	if _, err := ledger.AddLine(impl.ZiplineLine{ID: "line-c", From: "anchor-c", To: "anchor-d", Capacity: 4}); !errors.Is(err, impl.ErrLineLimit) {
		t.Fatalf("AddLine at the line bound = %v, want ErrLineLimit", err)
	}
	placeZiplineRider(t, ledger, "rider-a", "anchor-a")
	placeZiplineRider(t, ledger, "rider-b", "anchor-b")
	if _, err := ledger.Place("rider-c", "anchor-c"); !errors.Is(err, impl.ErrRiderLimit) {
		t.Fatalf("Place at the rider bound = %v, want ErrRiderLimit", err)
	}
	reserveZiplineChair(t, ledger, "rider-a", "line-a")
	if _, err := ledger.Reserve("rider-b", "line-b"); !errors.Is(err, impl.ErrChairLimit) {
		t.Fatalf("Reserve at the chair bound = %v, want ErrChairLimit", err)
	}
	stats := ledger.Stats()
	if stats.Lines != 2 || stats.Riders != 2 || stats.Chairs != 1 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want two riders and one chair", stats)
	}
}

func TestRebuildReachabilityRespectsBudget(t *testing.T) {
	cfg := testZiplineConfig()
	cfg.MaxAnchors = 32
	cfg.MaxLines = 16
	cfg.MaxChairs = 16
	cfg.RebuildBudget = 4
	ledger := newZiplineLedger(t, cfg)
	for i := 0; i < 12; i++ {
		addZiplineLine(t, ledger, fmt.Sprintf("line-%02d", i), fmt.Sprintf("anchor-%02d", i), fmt.Sprintf("anchor-%02d", i+1), 4)
	}
	if got := ledger.ReachPending(); got != 13 {
		t.Fatalf("ReachPending() = %d, want the thirteen anchors touched by twelve lines", got)
	}
	priorGeneration := ledger.Generation()
	expectedRemaining := []int{9, 5, 1, 0}
	expectedExamined := []int{4, 4, 4, 1}
	for round := 0; round < 4; round++ {
		report, err := ledger.RebuildReachability()
		if err != nil {
			t.Fatalf("RebuildReachability round %d: %v", round, err)
		}
		if report.Examined != expectedExamined[round] || report.Rebuilt != expectedExamined[round] {
			t.Fatalf("round %d = %+v, want %d anchors rebuilt", round, report, expectedExamined[round])
		}
		if report.Remaining != expectedRemaining[round] {
			t.Fatalf("round %d remaining = %d, want %d", round, report.Remaining, expectedRemaining[round])
		}
		if report.BudgetLeft != cfg.RebuildBudget-report.Examined {
			t.Fatalf("round %d budget left = %d, want %d", round, report.BudgetLeft, cfg.RebuildBudget-report.Examined)
		}
		if report.Generation != ledger.Generation() {
			t.Fatalf("round %d generation = %d, want the current %d", round, report.Generation, ledger.Generation())
		}
	}
	if got := ledger.Generation(); got != priorGeneration+4 {
		t.Fatalf("Generation() after four changing rebuild passes = %d, want %d", got, priorGeneration+4)
	}
	if got := ledger.ReachPending(); got != 0 {
		t.Fatalf("ReachPending() after the passes = %d, want 0", got)
	}
	reachableSet(t, ledger, "anchor-00", []string{"anchor-01", "anchor-02", "anchor-03", "anchor-04", "anchor-05", "anchor-06", "anchor-07", "anchor-08", "anchor-09", "anchor-10", "anchor-11", "anchor-12"})
	idle, err := ledger.RebuildReachability()
	if err != nil {
		t.Fatalf("idle RebuildReachability: %v", err)
	}
	if idle.Examined != 0 || idle.Rebuilt != 0 || idle.Remaining != 0 || idle.BudgetLeft != cfg.RebuildBudget {
		t.Fatalf("idle RebuildReachability = %+v, want an empty pass within budget", idle)
	}
	if idle.Generation != ledger.Generation() {
		t.Fatalf("idle RebuildReachability generation = %d, want it unchanged at %d", idle.Generation, ledger.Generation())
	}
	stats := ledger.Stats()
	if stats.Rebuilds != 13 || stats.Lines != 12 {
		t.Fatalf("Stats() = %+v, want thirteen rebuilt anchors over twelve lines", stats)
	}
}

func TestSnapshotRoundTripKeepsReservations(t *testing.T) {
	cfg := testZiplineConfig()
	ledger := newZiplineLedger(t, cfg)
	addZiplineLine(t, ledger, "line-a", "anchor-a", "anchor-b", 4)
	addZiplineLine(t, ledger, "line-b", "anchor-b", "anchor-c", 4)
	placeZiplineRider(t, ledger, "rider-a", "anchor-a")
	placeZiplineRider(t, ledger, "rider-b", "anchor-b")
	first := reserveZiplineChair(t, ledger, "rider-a", "line-a")
	second := reserveZiplineChair(t, ledger, "rider-b", "line-b")
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewZiplineReservationLedger(impl.ZiplineConfig{
		MaxAnchors:    2,
		MaxLines:      2,
		MaxRiders:     2,
		MaxChairs:     2,
		RebuildBudget: 1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Lines(); len(got) != 2 || got[0].Riders != 1 || got[1].Riders != 1 {
		t.Fatalf("Lines() after restore = %+v, want both lines with one rider each", got)
	}
	reachableSet(t, fresh, "anchor-a", []string{"anchor-b", "anchor-c"})
	if got := fresh.Riders(); len(got) != 2 {
		t.Fatalf("Riders() after restore = %+v, want both riders", got)
	}
	if got := fresh.Chairs(); len(got) != 2 {
		t.Fatalf("Chairs() after restore = %+v, want both chairs", got)
	}
	held, ok := fresh.Chair(first.ChairID)
	if !ok || !held.Active || held.Generation != 1 {
		t.Fatalf("Chair(first) after restore = %+v/%v, want the live reservation", held, ok)
	}
	ride := boardZiplineChair(t, fresh, first.ChairID)
	if ride.To != "anchor-b" {
		t.Fatalf("Board after restore = %+v, want the ride to anchor-b", ride)
	}
	boardZiplineChair(t, fresh, second.ChairID)
	stats := fresh.Stats()
	if stats.Rides != 2 || stats.Chairs != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() after restore = %+v, want two completed rides", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	ledger := newZiplineLedger(t, testZiplineConfig())
	addZiplineLine(t, ledger, "line-a", "anchor-a", "anchor-b", 4)
	placeZiplineRider(t, ledger, "rider-a", "anchor-a")
	chair := reserveZiplineChair(t, ledger, "rider-a", "line-a")
	good, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	revision := ledger.Revision()
	generation := ledger.Generation()
	payloads := [][]byte{
		nil,
		[]byte("not-a-zipline-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := ledger.Lines(); len(got) != 1 || !got[0].Active {
			t.Fatalf("Lines() after rejected payload %d = %+v, want the live line", i, got)
		}
		if got := ledger.ReachPending(); got != 2 {
			t.Fatalf("ReachPending() after rejected payload %d = %d, want the two anchors marked by the live line", i, got)
		}
		stored, ok := ledger.Chair(chair.ChairID)
		if !ok || !stored.Active || stored.Generation != 1 {
			t.Fatalf("Chair after rejected payload %d = %+v/%v, want the live reservation", i, stored, ok)
		}
		if got := ledger.Revision(); got != revision {
			t.Fatalf("Revision() after rejected payload %d = %d, want %d", i, got, revision)
		}
		if got := ledger.Generation(); got != generation {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, generation)
		}
	}
	second := addZiplineLine(t, ledger, "line-b", "anchor-b", "anchor-c", 4)
	if second.ID != "line-b" || second.Generation != 1 {
		t.Fatalf("AddLine after rejected payloads = %+v, want a fresh line", second)
	}
	stats := ledger.Stats()
	if stats.Rejected != 0 || stats.Lines != 2 || stats.Chairs != 1 {
		t.Fatalf("Stats() = %+v, want the live records untouched", stats)
	}
}

func TestParallelRidersReserveSeparateLines(t *testing.T) {
	cfg := testZiplineConfig()
	cfg.MaxAnchors = 12
	cfg.MaxLines = 6
	cfg.MaxRiders = 6
	cfg.MaxChairs = 6
	ledger := newZiplineLedger(t, cfg)
	for i := 0; i < 6; i++ {
		addZiplineLine(t, ledger, fmt.Sprintf("line-%d", i), fmt.Sprintf("anchor-%da", i), fmt.Sprintf("anchor-%db", i), 4)
		placeZiplineRider(t, ledger, fmt.Sprintf("rider-%d", i), fmt.Sprintf("anchor-%da", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			riderID := fmt.Sprintf("rider-%d", index)
			lineID := fmt.Sprintf("line-%d", index)
			chair, err := ledger.Reserve(riderID, lineID)
			if err != nil {
				failures <- fmt.Errorf("Reserve(%s): %w", riderID, err)
				return
			}
			if _, err := ledger.Board(chair.ChairID); err != nil {
				failures <- fmt.Errorf("Board(%s): %w", chair.ChairID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel ride: %v", err)
	}
	for i := 0; i < 6; i++ {
		riderID := fmt.Sprintf("rider-%d", i)
		want := fmt.Sprintf("anchor-%db", i)
		rider, ok := ledger.Rider(riderID)
		if !ok || rider.Anchor != want || rider.Rides != 1 || rider.Chair != "" {
			t.Fatalf("Rider(%s) = %+v/%v, want one completed ride to %s", riderID, rider, ok, want)
		}
	}
	stats := ledger.Stats()
	if stats.Lines != 6 || stats.Riders != 6 || stats.Rides != 6 || stats.Chairs != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent rides", stats)
	}
}
