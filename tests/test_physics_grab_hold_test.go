package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-physics-grab-hold"
)

func testGrabConfig() impl.GrabConfig {
	return impl.GrabConfig{
		MaxBodies:   8,
		MaxHolders:  4,
		MaxHolds:    3,
		EvictBudget: 4,
	}
}

func newGrabBoard(t *testing.T, cfg impl.GrabConfig) *impl.PhysicsGrabBoard {
	t.Helper()
	return impl.NewPhysicsGrabBoard(cfg)
}

func spawnBody(t *testing.T, board *impl.PhysicsGrabBoard, bodyID string, mass int) impl.BodyView {
	t.Helper()
	body, err := board.Spawn(bodyID, mass)
	if err != nil {
		t.Fatalf("Spawn(%s, %d): %v", bodyID, mass, err)
	}
	return body
}

func grabBody(t *testing.T, board *impl.PhysicsGrabBoard, holderID, bodyID string) impl.HoldView {
	t.Helper()
	hold, err := board.Grab(holderID, bodyID)
	if err != nil {
		t.Fatalf("Grab(%s, %s): %v", holderID, bodyID, err)
	}
	return hold
}

func TestNewGrabBoardStartsEmpty(t *testing.T) {
	cfg := testGrabConfig()
	board := newGrabBoard(t, cfg)
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh board", got)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh board", got)
	}
	if got := board.Bodies(); len(got) != 0 {
		t.Fatalf("Bodies() = %+v, want none", got)
	}
	if got := board.Holders(); len(got) != 0 {
		t.Fatalf("Holders() = %+v, want none", got)
	}
	if got := board.Held("holder-a"); len(got) != 0 {
		t.Fatalf("Held(holder-a) = %+v, want none", got)
	}
	if got := board.Constraints(); len(got) != 0 {
		t.Fatalf("Constraints() = %+v, want none", got)
	}
	if _, ok := board.Body("body-a"); ok {
		t.Fatal("Body reported a body that was never spawned")
	}
	if _, ok := board.HeldView("holder-a", "body-a"); ok {
		t.Fatal("HeldView reported a hold that was never granted")
	}
	if _, ok := board.Constraint("body-a"); ok {
		t.Fatal("Constraint reported a constraint that was never created")
	}
	if _, ok := board.Holder("body-a"); ok {
		t.Fatal("Holder reported a holder for a body that is not held")
	}
	stats := board.Stats()
	if stats.Bodies != 0 || stats.Holds != 0 || stats.Holders != 0 || stats.Grabs != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty board at generation 1", stats)
	}
	body := spawnBody(t, board, "body-a", 5)
	if body.ID != "body-a" || body.Mass != 5 || body.Held || body.Epoch == 0 {
		t.Fatalf("Spawn = %+v, want a free body of mass 5", body)
	}
	if got := board.Bodies(); len(got) != 1 || got[0].ID != "body-a" {
		t.Fatalf("Bodies() = %+v, want body-a", got)
	}
	if got := board.Stats().Bodies; got != 1 {
		t.Fatalf("Stats().Bodies = %d, want 1", got)
	}
}

func TestConfigureShrinksHoldBudget(t *testing.T) {
	cfg := testGrabConfig()
	board := newGrabBoard(t, cfg)
	for i := 0; i < 3; i++ {
		spawnBody(t, board, fmt.Sprintf("body-%d", i), i+1)
	}
	grabBody(t, board, "holder-a", "body-0")
	grabBody(t, board, "holder-a", "body-1")
	tighter := cfg
	tighter.MaxHolds = 2
	if err := board.Configure(tighter); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Config(); got != tighter {
		t.Fatalf("Config() = %+v, want %+v", got, tighter)
	}
	if got := board.Generation(); got < 2 {
		t.Fatalf("Generation() = %d, want an advanced generation after Configure", got)
	}
	if _, err := board.Grab("holder-a", "body-2"); !errors.Is(err, impl.ErrHoldLimit) {
		t.Fatalf("Grab beyond the hold limit = %v, want ErrHoldLimit", err)
	}
	thrown, err := board.Throw("holder-a", 5)
	if err != nil {
		t.Fatalf("Throw: %v", err)
	}
	if thrown.BodyID != "body-1" || thrown.Remaining != 1 {
		t.Fatalf("Throw = %+v, want the newest hold to leave one behind", thrown)
	}
	grabBody(t, board, "holder-a", "body-2")
	stats := board.Stats()
	if stats.Holds != 2 || stats.Held != 2 || stats.Throws != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two holds and one throw", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testGrabConfig()
	board := newGrabBoard(t, cfg)
	cases := []struct {
		name string
		cfg  impl.GrabConfig
	}{
		{"zero bodies", impl.GrabConfig{MaxBodies: 0, MaxHolders: 2, MaxHolds: 2, EvictBudget: 2}},
		{"negative holders", impl.GrabConfig{MaxBodies: 2, MaxHolders: -1, MaxHolds: 2, EvictBudget: 2}},
		{"zero holds", impl.GrabConfig{MaxBodies: 2, MaxHolders: 2, MaxHolds: 0, EvictBudget: 2}},
		{"zero evict budget", impl.GrabConfig{MaxBodies: 2, MaxHolders: 2, MaxHolds: 2, EvictBudget: 0}},
	}
	for _, testCase := range cases {
		if err := board.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxHolders = 6
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestSpawnAndGrabHold(t *testing.T) {
	board := newGrabBoard(t, testGrabConfig())
	spawnBody(t, board, "body-a", 5)
	spawnBody(t, board, "body-b", 7)
	hold := grabBody(t, board, "holder-a", "body-a")
	if hold.HolderID != "holder-a" || hold.BodyID != "body-a" || hold.Mass != 5 || hold.Sequence == 0 {
		t.Fatalf("Grab = %+v, want holder-a gripping body-a", hold)
	}
	if got := board.Held("holder-a"); len(got) != 1 || got[0].BodyID != "body-a" {
		t.Fatalf("Held(holder-a) = %+v, want body-a", got)
	}
	if got := board.BodiesHeld("holder-a"); len(got) != 1 || got[0] != "body-a" {
		t.Fatalf("BodiesHeld(holder-a) = %+v, want body-a", got)
	}
	if got, ok := board.Holder("body-a"); !ok || got != "holder-a" {
		t.Fatalf("Holder(body-a) = %s/%v, want holder-a", got, ok)
	}
	if got, ok := board.Body("body-a"); !ok || !got.Held {
		t.Fatalf("Body(body-a) = %+v/%v, want a held body", got, ok)
	}
	if got, ok := board.HeldView("holder-a", "body-a"); !ok || got.BodyID != "body-a" {
		t.Fatalf("HeldView(holder-a, body-a) = %+v/%v, want the hold", got, ok)
	}
	constraint, ok := board.Constraint("body-a")
	if !ok || constraint.HolderID != "holder-a" || constraint.Length != 5 {
		t.Fatalf("Constraint(body-a) = %+v/%v, want a five unit constraint", constraint, ok)
	}
	if got := board.Constraints(); len(got) != 1 || got[0].BodyID != "body-a" {
		t.Fatalf("Constraints() = %+v, want body-a", got)
	}
	grabBody(t, board, "holder-b", "body-b")
	stats := board.Stats()
	if stats.Bodies != 2 || stats.Held != 2 || stats.Holders != 2 || stats.Holds != 2 || stats.Grabs != 2 {
		t.Fatalf("Stats() = %+v, want two holders gripping two bodies", stats)
	}
	if got := board.Holders(); len(got) != 2 || got[0] != "holder-a" || got[1] != "holder-b" {
		t.Fatalf("Holders() = %+v, want both holders in order", got)
	}
}

func TestGrabBothBodiesAndThrow(t *testing.T) {
	board := newGrabBoard(t, testGrabConfig())
	for i := 0; i < 3; i++ {
		spawnBody(t, board, fmt.Sprintf("body-%d", i), i+1)
	}
	grabBody(t, board, "holder-a", "body-0")
	grabBody(t, board, "holder-a", "body-1")
	held := board.Held("holder-a")
	if len(held) != 2 || held[0].BodyID != "body-0" || held[1].BodyID != "body-1" {
		t.Fatalf("Held(holder-a) = %+v, want both bodies in grant order", held)
	}
	thrown, err := board.Throw("holder-a", 10)
	if err != nil {
		t.Fatalf("Throw: %v", err)
	}
	if thrown.BodyID != "body-1" || thrown.Power != 10 || thrown.DX != 10 || thrown.DY != 0 || thrown.Remaining != 1 {
		t.Fatalf("Throw = %+v, want the newest body launched with power 10", thrown)
	}
	if got, ok := board.Holder("body-1"); ok || got != "" {
		t.Fatalf("Holder(body-1) after the throw = %s/%v, want no holder", got, ok)
	}
	if _, ok := board.Constraint("body-1"); ok {
		t.Fatal("Constraint(body-1) after the throw succeeded, want the constraint removed")
	}
	if got, ok := board.Body("body-1"); !ok || got.Held {
		t.Fatalf("Body(body-1) = %+v/%v, want a free body", got, ok)
	}
	if got := board.Held("holder-a"); len(got) != 1 || got[0].BodyID != "body-0" {
		t.Fatalf("Held(holder-a) after the throw = %+v, want body-0", got)
	}
	grabBody(t, board, "holder-a", "body-1")
	if _, err := board.Throw("holder-a", 101); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Throw with too much power = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Throw("holder-z", 1); !errors.Is(err, impl.ErrHoldMissing) {
		t.Fatalf("Throw for an empty holder = %v, want ErrHoldMissing", err)
	}
	stats := board.Stats()
	if stats.Holds != 2 || stats.Throws != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want two holds, one throw and two rejections", stats)
	}
}

func TestBeginGrabCommitAndAbort(t *testing.T) {
	board := newGrabBoard(t, testGrabConfig())
	spawnBody(t, board, "body-a", 4)
	spawnBody(t, board, "body-b", 6)
	draft, err := board.BeginGrab("holder-a", "body-a")
	if err != nil {
		t.Fatalf("BeginGrab: %v", err)
	}
	body, _ := board.Body("body-a")
	if draft.HolderID != "holder-a" || draft.BodyID != "body-a" || draft.BodyEpoch != body.Epoch || draft.Sequence == 0 {
		t.Fatalf("BeginGrab = %+v, want a draft bound to the body generation", draft)
	}
	if got := board.Held("holder-a"); len(got) != 0 {
		t.Fatalf("Held(holder-a) before the commit = %+v, want none", got)
	}
	hold, err := board.CommitGrab(draft)
	if err != nil {
		t.Fatalf("CommitGrab: %v", err)
	}
	if hold.BodyID != "body-a" || hold.Mass != 4 {
		t.Fatalf("CommitGrab = %+v, want body-a held", hold)
	}
	if got := board.Held("holder-a"); len(got) != 1 || got[0].BodyID != "body-a" {
		t.Fatalf("Held(holder-a) after the commit = %+v, want body-a", got)
	}
	discarded, err := board.BeginGrab("holder-a", "body-b")
	if err != nil {
		t.Fatalf("second BeginGrab: %v", err)
	}
	if err := board.AbortGrab(discarded); err != nil {
		t.Fatalf("AbortGrab: %v", err)
	}
	if _, err := board.CommitGrab(discarded); !errors.Is(err, impl.ErrGrabAborted) {
		t.Fatalf("CommitGrab after abort = %v, want ErrGrabAborted", err)
	}
	if _, ok := board.Holder("body-b"); ok {
		t.Fatal("Holder(body-b) after the abort succeeded, want no hold")
	}
	stats := board.Stats()
	if stats.Begins != 2 || stats.Commits != 1 || stats.Aborts != 1 || stats.Holds != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one commit and one abort", stats)
	}
}

func TestReleaseAndHeldView(t *testing.T) {
	board := newGrabBoard(t, testGrabConfig())
	spawnBody(t, board, "body-a", 3)
	grabBody(t, board, "holder-a", "body-a")
	if _, ok := board.HeldView("holder-a", "body-a"); !ok {
		t.Fatal("HeldView before release reported no hold")
	}
	if err := board.Release("holder-a", "body-a"); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if _, ok := board.HeldView("holder-a", "body-a"); ok {
		t.Fatal("HeldView after release reported a hold")
	}
	if got := board.Held("holder-a"); len(got) != 0 {
		t.Fatalf("Held(holder-a) after release = %+v, want none", got)
	}
	if _, ok := board.Holder("body-a"); ok {
		t.Fatal("Holder(body-a) after release reported a holder")
	}
	if _, ok := board.Constraint("body-a"); ok {
		t.Fatal("Constraint(body-a) after release reported a constraint")
	}
	if got := board.Constraints(); len(got) != 0 {
		t.Fatalf("Constraints() after release = %+v, want none", got)
	}
	if got, ok := board.Body("body-a"); !ok || got.Held {
		t.Fatalf("Body(body-a) after release = %+v/%v, want a free body", got, ok)
	}
	if err := board.Release("holder-a", "body-a"); !errors.Is(err, impl.ErrHoldMissing) {
		t.Fatalf("repeated Release = %v, want ErrHoldMissing", err)
	}
	stats := board.Stats()
	if stats.Holds != 0 || stats.Releases != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one release and one rejection", stats)
	}
}

func TestSpawnRejectsInvalidBodies(t *testing.T) {
	board := newGrabBoard(t, testGrabConfig())
	if _, err := board.Spawn("", 5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Spawn with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Spawn("body-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Spawn with zero mass = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Spawn("body-a", -2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Spawn with negative mass = %v, want ErrInvalidArgument", err)
	}
	spawnBody(t, board, "body-a", 5)
	if _, err := board.Spawn("body-a", 6); !errors.Is(err, impl.ErrBodyExists) {
		t.Fatalf("duplicate Spawn = %v, want ErrBodyExists", err)
	}
	if _, err := board.Despawn("body-z"); !errors.Is(err, impl.ErrBodyMissing) {
		t.Fatalf("Despawn for an unknown body = %v, want ErrBodyMissing", err)
	}
	if _, err := board.Despawn("body-a"); err != nil {
		t.Fatalf("Despawn: %v", err)
	}
	if got := board.Bodies(); len(got) != 0 {
		t.Fatalf("Bodies() after despawn = %+v, want none", got)
	}
	if got := board.Stats().Rejected; got != 5 {
		t.Fatalf("Stats().Rejected = %d, want 5", got)
	}
}

func TestGrabRejectsInvalidInput(t *testing.T) {
	cfg := testGrabConfig()
	cfg.MaxHolders = 1
	board := newGrabBoard(t, cfg)
	spawnBody(t, board, "body-a", 3)
	spawnBody(t, board, "body-b", 4)
	grabBody(t, board, "holder-a", "body-a")
	if _, err := board.Grab("", "body-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Grab with an empty holder = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Grab("holder-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Grab with an empty body = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Grab("holder-a", "body-z"); !errors.Is(err, impl.ErrBodyMissing) {
		t.Fatalf("Grab on an unknown body = %v, want ErrBodyMissing", err)
	}
	if _, err := board.Grab("holder-a", "body-a"); !errors.Is(err, impl.ErrBodyHeld) {
		t.Fatalf("Grab on a held body = %v, want ErrBodyHeld", err)
	}
	if _, err := board.Grab("holder-b", "body-b"); !errors.Is(err, impl.ErrHolderLimit) {
		t.Fatalf("Grab beyond the holder capacity = %v, want ErrHolderLimit", err)
	}
	if err := board.Release("holder-a", "body-a"); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if err := board.Release("holder-a", "body-a"); !errors.Is(err, impl.ErrHoldMissing) {
		t.Fatalf("repeated Release = %v, want ErrHoldMissing", err)
	}
	if got := board.Stats().Rejected; got != 6 {
		t.Fatalf("Stats().Rejected = %d, want 6", got)
	}
}

func TestBeginCommitRejections(t *testing.T) {
	board := newGrabBoard(t, testGrabConfig())
	spawnBody(t, board, "body-a", 3)
	spawnBody(t, board, "body-b", 4)
	if _, err := board.CommitGrab(impl.GrabDraft{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CommitGrab with an empty draft = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.CommitGrab(impl.GrabDraft{Sequence: 99}); !errors.Is(err, impl.ErrGrabMissing) {
		t.Fatalf("CommitGrab with an unknown draft = %v, want ErrGrabMissing", err)
	}
	if _, err := board.BeginGrab("holder-a", "body-z"); !errors.Is(err, impl.ErrBodyMissing) {
		t.Fatalf("BeginGrab on an unknown body = %v, want ErrBodyMissing", err)
	}
	if err := board.AbortGrab(impl.GrabDraft{Sequence: 42}); !errors.Is(err, impl.ErrGrabMissing) {
		t.Fatalf("AbortGrab with an unknown draft = %v, want ErrGrabMissing", err)
	}
	draft, err := board.BeginGrab("holder-a", "body-a")
	if err != nil {
		t.Fatalf("BeginGrab: %v", err)
	}
	if _, err := board.CommitGrab(draft); err != nil {
		t.Fatalf("CommitGrab: %v", err)
	}
	if _, err := board.CommitGrab(draft); !errors.Is(err, impl.ErrGrabCommitted) {
		t.Fatalf("repeated CommitGrab = %v, want ErrGrabCommitted", err)
	}
	discarded, err := board.BeginGrab("holder-a", "body-b")
	if err != nil {
		t.Fatalf("second BeginGrab: %v", err)
	}
	if err := board.AbortGrab(discarded); err != nil {
		t.Fatalf("AbortGrab: %v", err)
	}
	if err := board.AbortGrab(discarded); !errors.Is(err, impl.ErrGrabAborted) {
		t.Fatalf("repeated AbortGrab = %v, want ErrGrabAborted", err)
	}
	if got := board.Stats().Rejected; got != 6 {
		t.Fatalf("Stats().Rejected = %d, want 6", got)
	}
	if got := board.Stats().Holds; got != 1 {
		t.Fatalf("Stats().Holds = %d, want 1", got)
	}
}

func TestBodyAndHoldQuotas(t *testing.T) {
	cfg := testGrabConfig()
	cfg.MaxBodies = 4
	cfg.MaxHolders = 2
	cfg.MaxHolds = 2
	board := newGrabBoard(t, cfg)
	for i := 0; i < 4; i++ {
		spawnBody(t, board, fmt.Sprintf("body-%d", i), i+1)
	}
	if _, err := board.Spawn("body-4", 5); !errors.Is(err, impl.ErrBodyLimit) {
		t.Fatalf("Spawn beyond the body quota = %v, want ErrBodyLimit", err)
	}
	grabBody(t, board, "holder-a", "body-0")
	grabBody(t, board, "holder-a", "body-1")
	if _, err := board.Grab("holder-a", "body-2"); !errors.Is(err, impl.ErrHoldLimit) {
		t.Fatalf("Grab beyond the hold quota = %v, want ErrHoldLimit", err)
	}
	grabBody(t, board, "holder-b", "body-2")
	if _, err := board.Grab("holder-c", "body-3"); !errors.Is(err, impl.ErrHolderLimit) {
		t.Fatalf("Grab beyond the holder quota = %v, want ErrHolderLimit", err)
	}
	stats := board.Stats()
	if stats.Bodies != 4 || stats.Holds != 3 || stats.Holders != 2 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want three holds across two holders", stats)
	}
	if _, ok := board.Body("body-4"); ok {
		t.Fatal("Body reported a body that was rejected")
	}
}

func TestSweepStaysWithinBudget(t *testing.T) {
	cfg := testGrabConfig()
	cfg.MaxHolds = 3
	cfg.EvictBudget = 1
	board := newGrabBoard(t, cfg)
	for i := 0; i < 3; i++ {
		spawnBody(t, board, fmt.Sprintf("body-%d", i), i+1)
	}
	for i := 0; i < 3; i++ {
		grabBody(t, board, "holder-a", fmt.Sprintf("body-%d", i))
	}
	generation := board.Generation()
	tighter := cfg
	tighter.MaxHolds = 1
	if err := board.Configure(tighter); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Held("holder-a"); len(got) != 2 {
		t.Fatalf("Held(holder-a) after narrowing = %+v, want the excess to wait for a sweep", got)
	}
	if got := board.Stats().Pending; got != 1 {
		t.Fatalf("Stats().Pending after narrowing = %d, want 1", got)
	}
	if got := board.Generation(); got <= generation {
		t.Fatalf("Generation() after narrowing = %d, want more than %d", got, generation)
	}
	report, err := board.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if report.Examined != 1 || report.Evicted != 1 || report.Pending != 0 || report.BudgetLeft != 0 {
		t.Fatalf("Sweep = %+v, want one eviction and no pending hold", report)
	}
	if got := board.Held("holder-a"); len(got) != 1 || got[0].BodyID != "body-2" {
		t.Fatalf("Held(holder-a) after the sweep = %+v, want the newest body only", got)
	}
	generation = board.Generation()
	empty, err := board.Sweep()
	if err != nil {
		t.Fatalf("empty Sweep: %v", err)
	}
	if empty.Examined != 0 || empty.Evicted != 0 || empty.BudgetLeft != 1 || empty.Generation != generation {
		t.Fatalf("empty Sweep = %+v, want a pass without change", empty)
	}
	stats := board.Stats()
	if stats.Holds != 1 || stats.Pending != 0 || stats.Swept != 1 {
		t.Fatalf("Stats() = %+v, want one surviving hold and one sweep", stats)
	}
}

func TestSnapshotRoundTripKeepsHolds(t *testing.T) {
	cfg := testGrabConfig()
	board := newGrabBoard(t, cfg)
	spawnBody(t, board, "body-a", 4)
	spawnBody(t, board, "body-b", 6)
	spawnBody(t, board, "body-c", 8)
	grabBody(t, board, "holder-a", "body-a")
	grabBody(t, board, "holder-a", "body-b")
	grabBody(t, board, "holder-b", "body-c")
	data, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewPhysicsGrabBoard(impl.GrabConfig{MaxBodies: 2, MaxHolders: 2, MaxHolds: 1, EvictBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != board.Generation() {
		t.Fatalf("Generation() after restore = %d, want %d", got, board.Generation())
	}
	if got := fresh.Revision(); got != board.Revision() {
		t.Fatalf("Revision() after restore = %d, want %d", got, board.Revision())
	}
	if got := fresh.Bodies(); len(got) != 3 {
		t.Fatalf("Bodies() after restore = %+v, want three bodies", got)
	}
	if got := fresh.Held("holder-a"); len(got) != 2 || got[0].BodyID != "body-a" || got[1].BodyID != "body-b" {
		t.Fatalf("Held(holder-a) after restore = %+v, want both holds in order", got)
	}
	if got := fresh.Holders(); len(got) != 2 {
		t.Fatalf("Holders() after restore = %+v, want two holders", got)
	}
	constraint, ok := fresh.Constraint("body-b")
	if !ok || constraint.Length != 6 || constraint.HolderID != "holder-a" {
		t.Fatalf("Constraint(body-b) after restore = %+v/%v, want a six unit hold", constraint, ok)
	}
	if err := fresh.Release("holder-a", "body-a"); err != nil {
		t.Fatalf("Release after restore: %v", err)
	}
	grabBody(t, fresh, "holder-c", "body-a")
	thrown, err := fresh.Throw("holder-a", 7)
	if err != nil {
		t.Fatalf("Throw after restore: %v", err)
	}
	if thrown.BodyID != "body-b" || thrown.Remaining != 0 {
		t.Fatalf("Throw after restore = %+v, want body-b leaving nothing", thrown)
	}
	next, err := fresh.BeginGrab("holder-a", "body-b")
	if err != nil {
		t.Fatalf("BeginGrab after restore: %v", err)
	}
	if _, err := fresh.CommitGrab(next); err != nil {
		t.Fatalf("CommitGrab after restore: %v", err)
	}
	stats := fresh.Stats()
	if stats.Bodies != 3 || stats.Holds != 3 || stats.Holders != 3 || stats.Throws != 1 || stats.Commits != 1 {
		t.Fatalf("Stats() after restore = %+v, want the restored board plus the new actions", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	board := newGrabBoard(t, testGrabConfig())
	spawnBody(t, board, "body-a", 5)
	grabBody(t, board, "holder-a", "body-a")
	good, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	generation := board.Generation()
	payloads := [][]byte{
		nil,
		[]byte("not-a-grab-board"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := board.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := board.Held("holder-a"); len(got) != 1 || got[0].BodyID != "body-a" {
			t.Fatalf("Held(holder-a) after rejected payload %d = %+v, want the live hold", i, got)
		}
		if got := board.Generation(); got != generation {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, generation)
		}
	}
	if got := board.Stats().Rejected; got != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", got)
	}
	spawnBody(t, board, "body-b", 6)
	if got := board.Bodies(); len(got) != 2 {
		t.Fatalf("Bodies() after the rejected payloads = %+v, want the live bodies", got)
	}
}

func TestParallelGrabSeparateBodies(t *testing.T) {
	cfg := testGrabConfig()
	cfg.MaxBodies = 8
	cfg.MaxHolders = 8
	board := newGrabBoard(t, cfg)
	for i := 0; i < 6; i++ {
		spawnBody(t, board, fmt.Sprintf("body-%d", i), i+1)
	}
	var group sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		group.Add(1)
		go func(position int) {
			defer group.Done()
			holderID := fmt.Sprintf("holder-%d", position)
			bodyID := fmt.Sprintf("body-%d", position)
			if _, err := board.Grab(holderID, bodyID); err != nil {
				failures <- fmt.Errorf("Grab(%s, %s): %w", holderID, bodyID, err)
			}
		}(i)
	}
	group.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel grab: %v", err)
	}
	stats := board.Stats()
	if stats.Bodies != 6 || stats.Holds != 6 || stats.Holders != 6 || stats.Held != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent holds", stats)
	}
	for i := 0; i < 6; i++ {
		holderID := fmt.Sprintf("holder-%d", i)
		held := board.Held(holderID)
		if len(held) != 1 || held[0].BodyID != fmt.Sprintf("body-%d", i) {
			t.Fatalf("Held(%s) = %+v, want its own body", holderID, held)
		}
	}
}
