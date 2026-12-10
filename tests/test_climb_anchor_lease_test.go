package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-climb-anchor-lease"
)

func testClimbConfig() impl.ClimbConfig {
	return impl.ClimbConfig{
		MaxWalls:     4,
		MaxAnchors:   8,
		MaxPeople:    8,
		ExpireBudget: 4,
	}
}

func newClimbLedger(t *testing.T, cfg impl.ClimbConfig) *impl.ClimbAnchorLedger {
	t.Helper()
	return impl.NewClimbAnchorLedger(cfg)
}

func placeClimbWall(t *testing.T, ledger *impl.ClimbAnchorLedger, wallID string) impl.WallView {
	t.Helper()
	wall, err := ledger.PlaceWall(wallID)
	if err != nil {
		t.Fatalf("PlaceWall(%s): %v", wallID, err)
	}
	return wall
}

func placeClimbAnchor(t *testing.T, ledger *impl.ClimbAnchorLedger, anchorID, wallID string, level int) impl.AnchorView {
	t.Helper()
	anchor, err := ledger.PlaceAnchor(anchorID, wallID, level)
	if err != nil {
		t.Fatalf("PlaceAnchor(%s, %s, %d): %v", anchorID, wallID, level, err)
	}
	return anchor
}

func grabClimbAnchor(t *testing.T, ledger *impl.ClimbAnchorLedger, personID, anchorID, hand string) impl.LeaseView {
	t.Helper()
	lease, err := ledger.Grab(personID, anchorID, hand)
	if err != nil {
		t.Fatalf("Grab(%s, %s, %s): %v", personID, anchorID, hand, err)
	}
	return lease
}

func TestNewClimbLedgerStartsEmpty(t *testing.T) {
	cfg := testClimbConfig()
	ledger := newClimbLedger(t, cfg)
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if got := ledger.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh ledger", got)
	}
	if got := ledger.Walls(); len(got) != 0 {
		t.Fatalf("Walls() = %+v, want no walls", got)
	}
	if got := ledger.Leases(); len(got) != 0 {
		t.Fatalf("Leases() = %+v, want no leases", got)
	}
	if got := ledger.Hands("alice"); len(got) != 0 {
		t.Fatalf("Hands(alice) = %+v, want no hands", got)
	}
	if got := ledger.Occupied("anchor-a"); len(got) != 0 {
		t.Fatalf("Occupied(anchor-a) = %+v, want no climbers", got)
	}
	if _, ok := ledger.Wall("wall-a"); ok {
		t.Fatal("Wall reported a wall that was never registered")
	}
	if _, ok := ledger.Anchor("anchor-a"); ok {
		t.Fatal("Anchor reported an anchor that was never registered")
	}
	if _, ok := ledger.Hand("alice", impl.HandLeft); ok {
		t.Fatal("Hand reported a lease that was never granted")
	}
	stats := ledger.Stats()
	if stats.Walls != 0 || stats.Anchors != 0 || stats.People != 0 || stats.Leases != 0 || stats.Grabs != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty ledger at generation 1", stats)
	}
	wall := placeClimbWall(t, ledger, "wall-a")
	if wall.ID != "wall-a" || wall.Anchors != 0 {
		t.Fatalf("PlaceWall = %+v, want an empty wall", wall)
	}
	if got, ok := ledger.Wall("wall-a"); !ok || got.ID != "wall-a" {
		t.Fatalf("Wall(wall-a) = %+v/%v, want the registered wall", got, ok)
	}
	if got := ledger.Generation(); got < 2 {
		t.Fatalf("Generation() = %d, want an advanced generation after PlaceWall", got)
	}
}

func TestConfigureWidensAnchorBudget(t *testing.T) {
	cfg := testClimbConfig()
	cfg.MaxAnchors = 4
	ledger := newClimbLedger(t, cfg)
	placeClimbWall(t, ledger, "wall-a")
	placeClimbAnchor(t, ledger, "anchor-a", "wall-a", 1)
	placeClimbAnchor(t, ledger, "anchor-b", "wall-a", 2)
	wider := cfg
	wider.MaxAnchors = 8
	wider.ExpireBudget = 8
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := ledger.Generation(); got < 2 {
		t.Fatalf("Generation() = %d, want an advanced generation after Configure", got)
	}
	for i := 0; i < 6; i++ {
		placeClimbAnchor(t, ledger, fmt.Sprintf("anchor-%02d", i+2), "wall-a", i+3)
	}
	if got := ledger.Stats().Anchors; got != 8 {
		t.Fatalf("Stats().Anchors = %d, want 8", got)
	}
	generation := ledger.Generation()
	if _, err := ledger.PlaceAnchor("anchor-99", "wall-a", 9); !errors.Is(err, impl.ErrAnchorLimit) {
		t.Fatalf("PlaceAnchor beyond the budget = %v, want ErrAnchorLimit", err)
	}
	if got := ledger.Generation(); got != generation {
		t.Fatalf("Generation() after a rejected anchor = %d, want %d", got, generation)
	}
	if got := ledger.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
	if got := ledger.Anchors("wall-a"); len(got) != 8 {
		t.Fatalf("Anchors(wall-a) = %d anchors, want 8", len(got))
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testClimbConfig()
	ledger := newClimbLedger(t, cfg)
	cases := []struct {
		name string
		cfg  impl.ClimbConfig
	}{
		{"zero walls", impl.ClimbConfig{MaxWalls: 0, MaxAnchors: 2, MaxPeople: 2, ExpireBudget: 2}},
		{"negative anchors", impl.ClimbConfig{MaxWalls: 2, MaxAnchors: -1, MaxPeople: 2, ExpireBudget: 2}},
		{"zero people", impl.ClimbConfig{MaxWalls: 2, MaxAnchors: 2, MaxPeople: 0, ExpireBudget: 2}},
		{"zero expiry budget", impl.ClimbConfig{MaxWalls: 2, MaxAnchors: 2, MaxPeople: 2, ExpireBudget: 0}},
	}
	for _, testCase := range cases {
		if err := ledger.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxPeople = 12
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestPlaceAnchorAndGrabLease(t *testing.T) {
	ledger := newClimbLedger(t, testClimbConfig())
	placeClimbWall(t, ledger, "wall-a")
	anchor := placeClimbAnchor(t, ledger, "anchor-a", "wall-a", 3)
	if anchor.WallID != "wall-a" || anchor.Level != 3 || anchor.Retired || anchor.Held != 0 {
		t.Fatalf("PlaceAnchor = %+v, want a live anchor at level 3", anchor)
	}
	lease := grabClimbAnchor(t, ledger, "alice", "anchor-a", impl.HandLeft)
	if lease.PersonID != "alice" || lease.Hand != impl.HandLeft || lease.AnchorID != "anchor-a" {
		t.Fatalf("Grab = %+v, want alice holding anchor-a with the left hand", lease)
	}
	if lease.AnchorEpoch != anchor.Generation || lease.Sequence == 0 || lease.Renewals != 0 {
		t.Fatalf("Grab = %+v, want the current anchor generation and a fresh sequence", lease)
	}
	if stored, ok := ledger.Hand("alice", impl.HandLeft); !ok || stored.AnchorID != "anchor-a" {
		t.Fatalf("Hand(alice, left) = %+v/%v, want anchor-a", stored, ok)
	}
	if got := ledger.Hands("alice"); len(got) != 1 || got[0].Hand != impl.HandLeft {
		t.Fatalf("Hands(alice) = %+v, want the left hand only", got)
	}
	if got := ledger.Occupied("anchor-a"); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("Occupied(anchor-a) = %+v, want alice", got)
	}
	if stored, ok := ledger.Anchor("anchor-a"); !ok || stored.Held != 1 {
		t.Fatalf("Anchor(anchor-a) = %+v/%v, want one held lease", stored, ok)
	}
	grabClimbAnchor(t, ledger, "bob", "anchor-a", impl.HandRight)
	if got := ledger.Occupied("anchor-a"); len(got) != 2 {
		t.Fatalf("Occupied(anchor-a) = %+v, want two climbers", got)
	}
	stats := ledger.Stats()
	if stats.Walls != 1 || stats.Anchors != 1 || stats.People != 2 || stats.Leases != 2 || stats.Grabs != 2 {
		t.Fatalf("Stats() = %+v, want two climbers on one anchor", stats)
	}
}

func TestTransferBetweenAnchors(t *testing.T) {
	ledger := newClimbLedger(t, testClimbConfig())
	placeClimbWall(t, ledger, "wall-a")
	placeClimbAnchor(t, ledger, "anchor-a", "wall-a", 1)
	placeClimbAnchor(t, ledger, "anchor-b", "wall-a", 2)
	placeClimbAnchor(t, ledger, "anchor-c", "wall-a", 3)
	first := grabClimbAnchor(t, ledger, "alice", "anchor-a", impl.HandLeft)
	grabClimbAnchor(t, ledger, "alice", "anchor-b", impl.HandRight)
	moved, err := ledger.Transfer("alice", impl.HandLeft, "anchor-c")
	if err != nil {
		t.Fatalf("Transfer: %v", err)
	}
	if moved.AnchorID != "anchor-c" || moved.Sequence <= first.Sequence {
		t.Fatalf("Transfer = %+v, want anchor-c at a newer sequence", moved)
	}
	if stored, ok := ledger.Hand("alice", impl.HandLeft); !ok || stored.AnchorID != "anchor-c" {
		t.Fatalf("Hand(alice, left) = %+v/%v, want anchor-c", stored, ok)
	}
	if got := ledger.Occupied("anchor-a"); len(got) != 0 {
		t.Fatalf("Occupied(anchor-a) after the transfer = %+v, want nobody", got)
	}
	if got := ledger.Occupied("anchor-c"); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("Occupied(anchor-c) = %+v, want alice", got)
	}
	stats := ledger.Stats()
	if stats.Leases != 2 || stats.Transfers != 1 || stats.People != 1 {
		t.Fatalf("Stats() = %+v, want two leases and one transfer", stats)
	}
}

func TestRenewAndRelease(t *testing.T) {
	ledger := newClimbLedger(t, testClimbConfig())
	placeClimbWall(t, ledger, "wall-a")
	placeClimbAnchor(t, ledger, "anchor-a", "wall-a", 2)
	grabClimbAnchor(t, ledger, "alice", "anchor-a", impl.HandLeft)
	renewed, err := ledger.Renew("alice", impl.HandLeft)
	if err != nil {
		t.Fatalf("Renew: %v", err)
	}
	if renewed.Renewals != 1 || renewed.AnchorID != "anchor-a" {
		t.Fatalf("Renew = %+v, want one renewal on anchor-a", renewed)
	}
	second, err := ledger.Renew("alice", impl.HandLeft)
	if err != nil {
		t.Fatalf("second Renew: %v", err)
	}
	if second.Renewals != 2 {
		t.Fatalf("second Renew = %+v, want two renewals", second)
	}
	if err := ledger.Release("alice", impl.HandLeft); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if got := ledger.Hands("alice"); len(got) != 0 {
		t.Fatalf("Hands(alice) after release = %+v, want none", got)
	}
	if got := ledger.Occupied("anchor-a"); len(got) != 0 {
		t.Fatalf("Occupied(anchor-a) after release = %+v, want nobody", got)
	}
	if err := ledger.Release("alice", impl.HandLeft); !errors.Is(err, impl.ErrLeaseMissing) {
		t.Fatalf("repeated Release = %v, want ErrLeaseMissing", err)
	}
	stats := ledger.Stats()
	if stats.Renewals != 2 || stats.Releases != 1 || stats.Leases != 0 || stats.People != 0 {
		t.Fatalf("Stats() = %+v, want two renewals and one release", stats)
	}
}

func TestSwapHands(t *testing.T) {
	ledger := newClimbLedger(t, testClimbConfig())
	placeClimbWall(t, ledger, "wall-a")
	placeClimbAnchor(t, ledger, "anchor-a", "wall-a", 1)
	placeClimbAnchor(t, ledger, "anchor-b", "wall-a", 2)
	grabClimbAnchor(t, ledger, "alice", "anchor-a", impl.HandLeft)
	grabClimbAnchor(t, ledger, "alice", "anchor-b", impl.HandRight)
	report, err := ledger.SwapHands("alice")
	if err != nil {
		t.Fatalf("SwapHands: %v", err)
	}
	if report.LeftAnchor != "anchor-b" || report.RightAnchor != "anchor-a" {
		t.Fatalf("SwapHands = %+v, want the two anchors exchanged", report)
	}
	if stored, ok := ledger.Hand("alice", impl.HandLeft); !ok || stored.AnchorID != "anchor-b" {
		t.Fatalf("Hand(alice, left) = %+v/%v, want anchor-b", stored, ok)
	}
	if stored, ok := ledger.Hand("alice", impl.HandRight); !ok || stored.AnchorID != "anchor-a" {
		t.Fatalf("Hand(alice, right) = %+v/%v, want anchor-a", stored, ok)
	}
	if got := ledger.Stats().Swaps; got != 1 {
		t.Fatalf("Stats().Swaps = %d, want 1", got)
	}
	if got := ledger.Occupied("anchor-a"); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("Occupied(anchor-a) = %+v, want alice", got)
	}
}

func TestGrabRejectsInvalidInput(t *testing.T) {
	ledger := newClimbLedger(t, testClimbConfig())
	if _, err := ledger.PlaceWall(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("PlaceWall with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	placeClimbWall(t, ledger, "wall-a")
	if _, err := ledger.PlaceWall("wall-a"); !errors.Is(err, impl.ErrWallExists) {
		t.Fatalf("duplicate PlaceWall = %v, want ErrWallExists", err)
	}
	if _, err := ledger.PlaceAnchor("", "wall-a", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("PlaceAnchor with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.PlaceAnchor("anchor-a", "wall-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("PlaceAnchor at level zero = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.PlaceAnchor("anchor-a", "wall-a", -2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("PlaceAnchor at a negative level = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.PlaceAnchor("anchor-a", "wall-z", 1); !errors.Is(err, impl.ErrWallMissing) {
		t.Fatalf("PlaceAnchor on an unknown wall = %v, want ErrWallMissing", err)
	}
	placeClimbAnchor(t, ledger, "anchor-a", "wall-a", 1)
	placeClimbAnchor(t, ledger, "anchor-b", "wall-a", 2)
	if _, err := ledger.PlaceAnchor("anchor-a", "wall-a", 3); !errors.Is(err, impl.ErrAnchorExists) {
		t.Fatalf("duplicate PlaceAnchor = %v, want ErrAnchorExists", err)
	}
	if _, err := ledger.Grab("", "anchor-a", impl.HandLeft); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Grab with an empty climber = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Grab("alice", "", impl.HandLeft); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Grab with an empty anchor = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Grab("alice", "anchor-a", "middle"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Grab with an unknown hand = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Grab("alice", "anchor-z", impl.HandLeft); !errors.Is(err, impl.ErrAnchorMissing) {
		t.Fatalf("Grab on an unknown anchor = %v, want ErrAnchorMissing", err)
	}
	grabClimbAnchor(t, ledger, "alice", "anchor-a", impl.HandLeft)
	if _, err := ledger.Grab("alice", "anchor-b", impl.HandLeft); !errors.Is(err, impl.ErrHandBusy) {
		t.Fatalf("Grab with a busy hand = %v, want ErrHandBusy", err)
	}
	if _, err := ledger.RetireAnchor("anchor-b"); err != nil {
		t.Fatalf("RetireAnchor: %v", err)
	}
	if _, err := ledger.Grab("alice", "anchor-b", impl.HandRight); !errors.Is(err, impl.ErrAnchorRetired) {
		t.Fatalf("Grab on a retired anchor = %v, want ErrAnchorRetired", err)
	}
	if got := ledger.Stats().Rejected; got != 13 {
		t.Fatalf("Stats().Rejected = %d, want 13", got)
	}
}

func TestTransferAndRenewRejections(t *testing.T) {
	ledger := newClimbLedger(t, testClimbConfig())
	placeClimbWall(t, ledger, "wall-a")
	placeClimbAnchor(t, ledger, "anchor-a", "wall-a", 1)
	placeClimbAnchor(t, ledger, "anchor-b", "wall-a", 2)
	grabClimbAnchor(t, ledger, "alice", "anchor-a", impl.HandLeft)
	if _, err := ledger.Transfer("alice", impl.HandRight, "anchor-b"); !errors.Is(err, impl.ErrLeaseMissing) {
		t.Fatalf("Transfer from an empty hand = %v, want ErrLeaseMissing", err)
	}
	if _, err := ledger.Transfer("alice", impl.HandLeft, "anchor-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Transfer to the same anchor = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Transfer("alice", impl.HandLeft, "anchor-z"); !errors.Is(err, impl.ErrAnchorMissing) {
		t.Fatalf("Transfer to an unknown anchor = %v, want ErrAnchorMissing", err)
	}
	if _, err := ledger.Transfer("alice", "middle", "anchor-b"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Transfer with an unknown hand = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Transfer("alice", impl.HandLeft, "anchor-b"); err != nil {
		t.Fatalf("Transfer: %v", err)
	}
	if _, err := ledger.Renew("alice", impl.HandRight); !errors.Is(err, impl.ErrLeaseMissing) {
		t.Fatalf("Renew from an empty hand = %v, want ErrLeaseMissing", err)
	}
	if err := ledger.Release("alice", impl.HandRight); !errors.Is(err, impl.ErrLeaseMissing) {
		t.Fatalf("Release from an empty hand = %v, want ErrLeaseMissing", err)
	}
	if err := ledger.Release("", impl.HandLeft); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Release with an empty climber = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.RetireAnchor("anchor-b"); err != nil {
		t.Fatalf("RetireAnchor: %v", err)
	}
	if _, err := ledger.Renew("alice", impl.HandLeft); !errors.Is(err, impl.ErrAnchorRetired) {
		t.Fatalf("Renew on a retired anchor = %v, want ErrAnchorRetired", err)
	}
	if got := ledger.Stats().Rejected; got != 8 {
		t.Fatalf("Stats().Rejected = %d, want 8", got)
	}
}

func TestAnchorAndWallBoundaries(t *testing.T) {
	cfg := testClimbConfig()
	cfg.MaxWalls = 1
	ledger := newClimbLedger(t, cfg)
	placeClimbWall(t, ledger, "wall-a")
	if _, err := ledger.PlaceWall("wall-b"); !errors.Is(err, impl.ErrWallLimit) {
		t.Fatalf("PlaceWall beyond the budget = %v, want ErrWallLimit", err)
	}
	if _, ok := ledger.Wall("wall-z"); ok {
		t.Fatal("Wall reported an unknown wall")
	}
	if got := ledger.Anchors("wall-z"); len(got) != 0 {
		t.Fatalf("Anchors(wall-z) = %+v, want none", got)
	}
	placeClimbAnchor(t, ledger, "anchor-a", "wall-a", 1)
	if _, err := ledger.RetireAnchor("anchor-z"); !errors.Is(err, impl.ErrAnchorMissing) {
		t.Fatalf("RetireAnchor for an unknown anchor = %v, want ErrAnchorMissing", err)
	}
	retired, err := ledger.RetireAnchor("anchor-a")
	if err != nil {
		t.Fatalf("RetireAnchor: %v", err)
	}
	if !retired.Retired {
		t.Fatalf("RetireAnchor = %+v, want a retired anchor", retired)
	}
	if _, err := ledger.RetireAnchor("anchor-a"); !errors.Is(err, impl.ErrAnchorRetired) {
		t.Fatalf("repeated RetireAnchor = %v, want ErrAnchorRetired", err)
	}
	if got := ledger.Anchors("wall-a"); len(got) != 0 {
		t.Fatalf("Anchors(wall-a) after retirement = %+v, want none", got)
	}
	stored, ok := ledger.Anchor("anchor-a")
	if !ok || !stored.Retired {
		t.Fatalf("Anchor(anchor-a) = %+v/%v, want the retired record", stored, ok)
	}
	if got, _ := ledger.Wall("wall-a"); got.Anchors != 0 {
		t.Fatalf("Wall(wall-a) = %+v, want no live anchor", got)
	}
	if got := ledger.Stats().Retired; got != 1 {
		t.Fatalf("Stats().Retired = %d, want 1", got)
	}
}

func TestPersonCapacityEnforced(t *testing.T) {
	cfg := testClimbConfig()
	cfg.MaxPeople = 2
	ledger := newClimbLedger(t, cfg)
	placeClimbWall(t, ledger, "wall-a")
	placeClimbAnchor(t, ledger, "anchor-a", "wall-a", 1)
	grabClimbAnchor(t, ledger, "alice", "anchor-a", impl.HandLeft)
	grabClimbAnchor(t, ledger, "bob", "anchor-a", impl.HandRight)
	if _, err := ledger.Grab("carol", "anchor-a", impl.HandLeft); !errors.Is(err, impl.ErrPersonLimit) {
		t.Fatalf("Grab beyond the climber capacity = %v, want ErrPersonLimit", err)
	}
	if got := ledger.Stats().People; got != 2 {
		t.Fatalf("Stats().People = %d, want 2", got)
	}
	if err := ledger.Release("alice", impl.HandLeft); err != nil {
		t.Fatalf("Release: %v", err)
	}
	grabClimbAnchor(t, ledger, "carol", "anchor-a", impl.HandLeft)
	if got := ledger.Stats().People; got != 2 {
		t.Fatalf("Stats().People after the swap = %d, want 2", got)
	}
	if got := ledger.Occupied("anchor-a"); len(got) != 2 {
		t.Fatalf("Occupied(anchor-a) = %+v, want two climbers", got)
	}
}

func TestExpireStaysWithinBudget(t *testing.T) {
	cfg := testClimbConfig()
	cfg.MaxAnchors = 16
	cfg.ExpireBudget = 4
	ledger := newClimbLedger(t, cfg)
	placeClimbWall(t, ledger, "wall-a")
	for i := 0; i < 8; i++ {
		placeClimbAnchor(t, ledger, fmt.Sprintf("anchor-%02d", i), "wall-a", i+1)
		grabClimbAnchor(t, ledger, fmt.Sprintf("person-%02d", i), fmt.Sprintf("anchor-%02d", i), impl.HandLeft)
	}
	for i := 0; i < 6; i++ {
		if _, err := ledger.RetireAnchor(fmt.Sprintf("anchor-%02d", i)); err != nil {
			t.Fatalf("RetireAnchor(anchor-%02d): %v", i, err)
		}
	}
	generation := ledger.Generation()
	first, err := ledger.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if first.Examined != 4 || first.Expired != 4 || first.BudgetLeft != 0 {
		t.Fatalf("first Expire = %+v, want four examined and four released", first)
	}
	if first.Generation != generation+1 {
		t.Fatalf("first Expire generation = %d, want %d", first.Generation, generation+1)
	}
	second, err := ledger.Expire()
	if err != nil {
		t.Fatalf("second Expire: %v", err)
	}
	if second.Examined != 4 || second.Expired != 2 || second.BudgetLeft != 0 {
		t.Fatalf("second Expire = %+v, want four examined and two released", second)
	}
	if second.Generation != generation+2 {
		t.Fatalf("second Expire generation = %d, want %d", second.Generation, generation+2)
	}
	third, err := ledger.Expire()
	if err != nil {
		t.Fatalf("third Expire: %v", err)
	}
	if third.Examined != 0 || third.Expired != 0 || third.BudgetLeft != 4 || third.Generation != generation+2 {
		t.Fatalf("third Expire = %+v, want a completed pass without change", third)
	}
	stats := ledger.Stats()
	if stats.Expired != 6 || stats.Leases != 2 || stats.People != 2 {
		t.Fatalf("Stats() = %+v, want six released leases and two remaining", stats)
	}
	if got := ledger.Occupied("anchor-00"); len(got) != 0 {
		t.Fatalf("Occupied(anchor-00) = %+v, want nobody", got)
	}
	if got := ledger.Hands("person-00"); len(got) != 0 {
		t.Fatalf("Hands(person-00) = %+v, want none", got)
	}
	if got := ledger.Hands("person-07"); len(got) != 1 {
		t.Fatalf("Hands(person-07) = %+v, want the surviving lease", got)
	}
}

func TestSnapshotRoundTripKeepsLeases(t *testing.T) {
	cfg := testClimbConfig()
	ledger := newClimbLedger(t, cfg)
	placeClimbWall(t, ledger, "wall-a")
	placeClimbAnchor(t, ledger, "anchor-a", "wall-a", 1)
	placeClimbAnchor(t, ledger, "anchor-b", "wall-a", 2)
	grabClimbAnchor(t, ledger, "alice", "anchor-a", impl.HandLeft)
	grabClimbAnchor(t, ledger, "bob", "anchor-b", impl.HandRight)
	if _, err := ledger.Renew("alice", impl.HandLeft); err != nil {
		t.Fatalf("Renew: %v", err)
	}
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewClimbAnchorLedger(impl.ClimbConfig{MaxWalls: 2, MaxAnchors: 2, MaxPeople: 2, ExpireBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != ledger.Generation() {
		t.Fatalf("Generation() after restore = %d, want %d", got, ledger.Generation())
	}
	if got := fresh.Revision(); got != ledger.Revision() {
		t.Fatalf("Revision() after restore = %d, want %d", got, ledger.Revision())
	}
	if got := fresh.Anchors("wall-a"); len(got) != 2 {
		t.Fatalf("Anchors(wall-a) after restore = %+v, want two anchors", got)
	}
	if got := fresh.Hands("alice"); len(got) != 1 || got[0].AnchorID != "anchor-a" || got[0].Renewals != 1 {
		t.Fatalf("Hands(alice) after restore = %+v, want the renewed anchor-a lease", got)
	}
	if got := fresh.Occupied("anchor-a"); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("Occupied(anchor-a) after restore = %+v, want alice", got)
	}
	if got := fresh.Leases(); len(got) != 2 {
		t.Fatalf("Leases() after restore = %+v, want two leases", got)
	}
	grabClimbAnchor(t, fresh, "carol", "anchor-a", impl.HandLeft)
	if _, err := fresh.Transfer("bob", impl.HandRight, "anchor-a"); err != nil {
		t.Fatalf("Transfer after restore: %v", err)
	}
	if err := fresh.Release("alice", impl.HandLeft); err != nil {
		t.Fatalf("Release after restore: %v", err)
	}
	if _, err := fresh.Renew("bob", impl.HandRight); err != nil {
		t.Fatalf("Renew after restore: %v", err)
	}
	stats := fresh.Stats()
	if stats.Walls != 1 || stats.Anchors != 2 || stats.People != 2 || stats.Leases != 2 || stats.Renewals != 2 {
		t.Fatalf("Stats() after restore = %+v, want two climbers and two renewals", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	ledger := newClimbLedger(t, testClimbConfig())
	placeClimbWall(t, ledger, "wall-a")
	placeClimbAnchor(t, ledger, "anchor-a", "wall-a", 1)
	grabClimbAnchor(t, ledger, "alice", "anchor-a", impl.HandLeft)
	good, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	generation := ledger.Generation()
	payloads := [][]byte{
		nil,
		[]byte("not-a-climbing-ledger"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := ledger.Hands("alice"); len(got) != 1 || got[0].AnchorID != "anchor-a" {
			t.Fatalf("Hands(alice) after rejected payload %d = %+v, want the live lease", i, got)
		}
		if got := ledger.Generation(); got != generation {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, generation)
		}
	}
	grabClimbAnchor(t, ledger, "bob", "anchor-a", impl.HandRight)
	if got := ledger.Stats().Leases; got != 2 {
		t.Fatalf("Stats().Leases = %d, want 2", got)
	}
	if got := ledger.Stats().Rejected; got != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", got)
	}
}

func TestParallelGrabSeparateAnchors(t *testing.T) {
	cfg := testClimbConfig()
	cfg.MaxAnchors = 8
	cfg.MaxPeople = 8
	ledger := newClimbLedger(t, cfg)
	placeClimbWall(t, ledger, "wall-a")
	for i := 0; i < 6; i++ {
		placeClimbAnchor(t, ledger, fmt.Sprintf("anchor-%d", i), "wall-a", i+1)
	}
	var group sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			personID := fmt.Sprintf("person-%d", index)
			anchorID := fmt.Sprintf("anchor-%d", index)
			if _, err := ledger.Grab(personID, anchorID, impl.HandLeft); err != nil {
				failures <- fmt.Errorf("Grab(%s, %s): %w", personID, anchorID, err)
			}
		}(i)
	}
	group.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel grab: %v", err)
	}
	stats := ledger.Stats()
	if stats.People != 6 || stats.Leases != 6 || stats.Grabs != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent leases", stats)
	}
	for i := 0; i < 6; i++ {
		personID := fmt.Sprintf("person-%d", i)
		crowd := ledger.Occupied(fmt.Sprintf("anchor-%d", i))
		if len(crowd) != 1 || crowd[0] != personID {
			t.Fatalf("Occupied(anchor-%d) = %+v, want %s", i, crowd, personID)
		}
	}
}
