package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-dungeon-run-checkpoint"
)

func testRunConfig() impl.RunConfig {
	return impl.RunConfig{
		MaxRuns:       64,
		MaxFloors:     3,
		MaxParty:      4,
		MaxDifficulty: 3,
		CheckpointTTL: 2,
		ReclaimBudget: 4,
	}
}

func newRunLedger(t *testing.T) *impl.DungeonRunCheckpoint {
	t.Helper()
	return impl.NewDungeonRunCheckpoint(testRunConfig())
}

func startRun(t *testing.T, ledger *impl.DungeonRunCheckpoint, runID, partyID, leaderID string, difficulty, partySize, floors int) impl.Run {
	t.Helper()
	run, err := ledger.StartRun(impl.RunRequest{
		RunID:      runID,
		PartyID:    partyID,
		LeaderID:   leaderID,
		Difficulty: difficulty,
		PartySize:  partySize,
		Floors:     floors,
	})
	if err != nil {
		t.Fatalf("StartRun(%s, %s, %s, %d, %d, %d): %v", runID, partyID, leaderID, difficulty, partySize, floors, err)
	}
	return run
}

func advanceFloor(t *testing.T, ledger *impl.DungeonRunCheckpoint, runID string, day uint64) impl.Checkpoint {
	t.Helper()
	checkpoint, err := ledger.AdvanceFloor(runID, day)
	if err != nil {
		t.Fatalf("AdvanceFloor(%s, %d): %v", runID, day, err)
	}
	return checkpoint
}

func pauseRun(t *testing.T, ledger *impl.DungeonRunCheckpoint, runID string, day uint64) impl.Checkpoint {
	t.Helper()
	checkpoint, err := ledger.Pause(runID, day)
	if err != nil {
		t.Fatalf("Pause(%s, %d): %v", runID, day, err)
	}
	return checkpoint
}

func resumeRun(t *testing.T, ledger *impl.DungeonRunCheckpoint, runID string, day uint64) impl.Run {
	t.Helper()
	run, err := ledger.Resume(runID, day)
	if err != nil {
		t.Fatalf("Resume(%s, %d): %v", runID, day, err)
	}
	return run
}

func TestNewRunLedgerReportsEmptyState(t *testing.T) {
	ledger := newRunLedger(t)
	if got := ledger.Config(); got != testRunConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, testRunConfig())
	}
	if got := ledger.Day(); got != 0 {
		t.Fatalf("Day() = %d, want 0 before any advance", got)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if _, ok := ledger.Run("run-1"); ok {
		t.Fatal("Run reported a run that was never started")
	}
	if _, ok := ledger.ActiveRun("party-a"); ok {
		t.Fatal("ActiveRun reported a party that never started a run")
	}
	if got := ledger.PartyRuns("party-a"); len(got) != 0 {
		t.Fatalf("PartyRuns(party-a) = %+v, want no runs", got)
	}
	if _, ok := ledger.Checkpoint("run-1"); ok {
		t.Fatal("Checkpoint reported a run that never committed a floor")
	}
	if got := ledger.Checkpoints("run-1"); len(got) != 0 {
		t.Fatalf("Checkpoints(run-1) = %+v, want no checkpoints", got)
	}
	stats := ledger.Stats()
	if stats.Runs != 0 || stats.Active != 0 || stats.Paused != 0 || stats.Completed != 0 || stats.Abandoned != 0 {
		t.Fatalf("Stats() = %+v, want an empty ledger", stats)
	}
	if stats.Checkpoints != 0 || stats.Leases != 0 || stats.FloorsCleared != 0 {
		t.Fatalf("Stats() = %+v, want no checkpoints or leases", stats)
	}
	if stats.Started != 0 || stats.Advanced != 0 || stats.PausedTotal != 0 || stats.Resumed != 0 {
		t.Fatalf("Stats() = %+v, want zero counters", stats)
	}
	if stats.CompletedTotal != 0 || stats.AbandonedTotal != 0 || stats.ExpiredLeases != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want zero activity", stats)
	}
	if stats.Generation != 1 {
		t.Fatalf("Stats().Generation = %d, want 1", stats.Generation)
	}
	first := startRun(t, ledger, "run-1", "party-a", "alice", 0, 2, 3)
	if first.RunID != "run-1" || first.PartyID != "party-a" || first.LeaderID != "alice" {
		t.Fatalf("first run = %+v, want run-1 led by alice", first)
	}
	if first.Difficulty != 0 || first.PartySize != 2 || first.Floors != 3 || first.Floor != 0 {
		t.Fatalf("first run = %+v, want an empty three-floor run", first)
	}
	if first.State != impl.RunActive || first.Sequence != 1 || first.Generation != 1 {
		t.Fatalf("first run = %+v, want an active run at sequence 1", first)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	ledger := newRunLedger(t)
	tight := testRunConfig()
	tight.MaxRuns = 2
	tight.MaxFloors = 1
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	startRun(t, ledger, "run-1", "party-a", "alice", 0, 2, 1)
	startRun(t, ledger, "run-2", "party-b", "bob", 0, 2, 1)
	if _, err := ledger.StartRun(impl.RunRequest{RunID: "run-3", PartyID: "party-c", LeaderID: "carol", Difficulty: 0, PartySize: 2, Floors: 1}); !errors.Is(err, impl.ErrRunLimit) {
		t.Fatalf("StartRun past the configured headroom = %v, want ErrRunLimit", err)
	}
	advanceFloor(t, ledger, "run-1", 0)
	if _, err := ledger.AdvanceFloor("run-1", 0); !errors.Is(err, impl.ErrFloorsComplete) {
		t.Fatalf("AdvanceFloor past the configured floors = %v, want ErrFloorsComplete", err)
	}
	stats := ledger.Stats()
	if stats.Runs != 2 || stats.Active != 2 || stats.Started != 2 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want two runs and two rejections", stats)
	}
	if stats.FloorsCleared != 1 || stats.Advanced != 1 {
		t.Fatalf("Stats() = %+v, want one cleared floor", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	ledger := newRunLedger(t)
	base := ledger.Config()
	invalid := []impl.RunConfig{
		{MaxRuns: 0, MaxFloors: 3, MaxParty: 4, MaxDifficulty: 3, CheckpointTTL: 2, ReclaimBudget: 4},
		{MaxRuns: 64, MaxFloors: 0, MaxParty: 4, MaxDifficulty: 3, CheckpointTTL: 2, ReclaimBudget: 4},
		{MaxRuns: 64, MaxFloors: 3, MaxParty: 0, MaxDifficulty: 3, CheckpointTTL: 2, ReclaimBudget: 4},
		{MaxRuns: 64, MaxFloors: 3, MaxParty: 4, MaxDifficulty: 0, CheckpointTTL: 2, ReclaimBudget: 4},
		{MaxRuns: 64, MaxFloors: 3, MaxParty: 4, MaxDifficulty: 3, CheckpointTTL: 0, ReclaimBudget: 4},
		{MaxRuns: 64, MaxFloors: 3, MaxParty: 4, MaxDifficulty: 3, CheckpointTTL: 2, ReclaimBudget: 0},
	}
	for i, cfg := range invalid {
		if err := ledger.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := ledger.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
	if err := ledger.AdvanceDay(1); err != nil {
		t.Fatalf("AdvanceDay(1): %v", err)
	}
	if got := ledger.Day(); got != 1 {
		t.Fatalf("Day() = %d, want 1", got)
	}
	if err := ledger.AdvanceDay(0); !errors.Is(err, impl.ErrDayBackwards) {
		t.Fatalf("AdvanceDay(0) = %v, want ErrDayBackwards", err)
	}
	if got := ledger.Day(); got != 1 {
		t.Fatalf("Day() after a backwards advance = %d, want 1", got)
	}
}

func TestStartRunCreatesActiveRun(t *testing.T) {
	ledger := newRunLedger(t)
	first := startRun(t, ledger, "run-1", "party-a", "alice", 1, 3, 3)
	if first.RunID != "run-1" || first.PartyID != "party-a" || first.LeaderID != "alice" {
		t.Fatalf("first run = %+v, want run-1 led by alice", first)
	}
	if first.Difficulty != 1 || first.PartySize != 3 || first.Floors != 3 || first.Floor != 0 {
		t.Fatalf("first run = %+v, want a three-floor run on difficulty 1", first)
	}
	if first.State != impl.RunActive || first.Sequence != 1 || first.Generation != 1 {
		t.Fatalf("first run = %+v, want an active run at sequence 1", first)
	}
	if _, err := ledger.StartRun(impl.RunRequest{RunID: "run-1", PartyID: "party-b", LeaderID: "bob", Difficulty: 0, PartySize: 2, Floors: 3}); !errors.Is(err, impl.ErrRunExists) {
		t.Fatalf("duplicate StartRun = %v, want ErrRunExists", err)
	}
	if _, err := ledger.StartRun(impl.RunRequest{RunID: "run-2", PartyID: "party-a", LeaderID: "bob", Difficulty: 0, PartySize: 2, Floors: 3}); !errors.Is(err, impl.ErrPartyBusy) {
		t.Fatalf("StartRun for a busy party = %v, want ErrPartyBusy", err)
	}
	second := startRun(t, ledger, "run-2", "party-b", "bob", 2, 2, 3)
	if second.Sequence != 2 || second.Difficulty != 2 {
		t.Fatalf("second run = %+v, want sequence 2 on difficulty 2", second)
	}
	if got := ledger.PartyRuns("party-a"); len(got) != 1 || got[0].RunID != "run-1" {
		t.Fatalf("PartyRuns(party-a) = %+v, want only run-1", got)
	}
	if got := ledger.PartyRuns("party-b"); len(got) != 1 || got[0].RunID != "run-2" {
		t.Fatalf("PartyRuns(party-b) = %+v, want only run-2", got)
	}
	active, ok := ledger.ActiveRun("party-a")
	if !ok || active.RunID != "run-1" {
		t.Fatalf("ActiveRun(party-a) = %+v/%v, want run-1", active, ok)
	}
	if _, ok := ledger.ActiveRun("party-c"); ok {
		t.Fatal("ActiveRun reported a party without a run")
	}
	stats := ledger.Stats()
	if stats.Runs != 2 || stats.Active != 2 || stats.Started != 2 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want two active runs and two rejections", stats)
	}
	if stats.Checkpoints != 0 || stats.FloorsCleared != 0 || stats.Leases != 0 {
		t.Fatalf("Stats() = %+v, want no checkpoints yet", stats)
	}
}

func TestAdvanceFloorCommitsCheckpoint(t *testing.T) {
	ledger := newRunLedger(t)
	startRun(t, ledger, "run-1", "party-a", "alice", 0, 2, 3)
	first := advanceFloor(t, ledger, "run-1", 0)
	if first.RunID != "run-1" || first.Floor != 1 || first.State != impl.CheckpointReady {
		t.Fatalf("first checkpoint = %+v, want a ready checkpoint at floor 1", first)
	}
	if first.Expires != 2 || first.Sequence != 1 || first.Generation != 1 {
		t.Fatalf("first checkpoint = %+v, want expiry 2 at sequence 1", first)
	}
	stored, ok := ledger.Run("run-1")
	if !ok || stored.Floor != 1 || stored.State != impl.RunActive {
		t.Fatalf("Run(run-1) = %+v/%v, want an active run at floor 1", stored, ok)
	}
	second := advanceFloor(t, ledger, "run-1", 1)
	if second.Floor != 2 || second.Expires != 3 || second.Sequence != 2 {
		t.Fatalf("second checkpoint = %+v, want floor 2 expiring at day 3", second)
	}
	latest, ok := ledger.Checkpoint("run-1")
	if !ok || latest.Floor != 2 {
		t.Fatalf("Checkpoint(run-1) = %+v/%v, want floor 2", latest, ok)
	}
	third := advanceFloor(t, ledger, "run-1", 1)
	if third.Floor != 3 || third.Sequence != 3 {
		t.Fatalf("third checkpoint = %+v, want floor 3 at sequence 3", third)
	}
	if _, err := ledger.AdvanceFloor("run-1", 1); !errors.Is(err, impl.ErrFloorsComplete) {
		t.Fatalf("AdvanceFloor past the last floor = %v, want ErrFloorsComplete", err)
	}
	if got := ledger.Checkpoints("run-1"); len(got) != 3 || got[0].Floor != 1 || got[2].Floor != 3 {
		t.Fatalf("Checkpoints(run-1) = %+v, want the three committed floors", got)
	}
	stats := ledger.Stats()
	if stats.Checkpoints != 3 || stats.FloorsCleared != 3 || stats.Advanced != 3 {
		t.Fatalf("Stats() = %+v, want three committed floors", stats)
	}
	if stats.Active != 1 || stats.Completed != 0 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one active run and one rejection", stats)
	}
}

func TestPauseAndResumeRun(t *testing.T) {
	ledger := newRunLedger(t)
	startRun(t, ledger, "run-1", "party-a", "alice", 0, 2, 3)
	advanceFloor(t, ledger, "run-1", 0)
	paused := pauseRun(t, ledger, "run-1", 0)
	if paused.State != impl.CheckpointLeased || paused.Floor != 1 || paused.Expires != 2 {
		t.Fatalf("Pause = %+v, want a lease on floor 1 until day 2", paused)
	}
	stored, ok := ledger.Run("run-1")
	if !ok || stored.State != impl.RunPaused {
		t.Fatalf("Run(run-1) after Pause = %+v/%v, want a paused run", stored, ok)
	}
	resumed := resumeRun(t, ledger, "run-1", 1)
	if resumed.State != impl.RunActive || resumed.Floor != 1 {
		t.Fatalf("Resume = %+v, want the run active at floor 1", resumed)
	}
	checkpoint, ok := ledger.Checkpoint("run-1")
	if !ok || checkpoint.State != impl.CheckpointConsumed {
		t.Fatalf("Checkpoint(run-1) after Resume = %+v/%v, want the lease consumed", checkpoint, ok)
	}
	if _, err := ledger.Resume("run-1", 1); !errors.Is(err, impl.ErrRunState) {
		t.Fatalf("Resume of an active run = %v, want ErrRunState", err)
	}
	renewed := pauseRun(t, ledger, "run-1", 1)
	if renewed.State != impl.CheckpointLeased || renewed.Expires != 3 {
		t.Fatalf("second Pause = %+v, want a fresh lease until day 3", renewed)
	}
	resumed = resumeRun(t, ledger, "run-1", 2)
	if resumed.State != impl.RunActive {
		t.Fatalf("second Resume = %+v, want the run active", resumed)
	}
	stats := ledger.Stats()
	if stats.Resumed != 2 || stats.PausedTotal != 2 || stats.Leases != 0 {
		t.Fatalf("Stats() = %+v, want two completed resume cycles", stats)
	}
	if stats.Active != 1 || stats.Paused != 0 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one active run and one rejection", stats)
	}
}

func TestAbandonAndCompleteRun(t *testing.T) {
	ledger := newRunLedger(t)
	startRun(t, ledger, "run-1", "party-a", "alice", 0, 2, 3)
	advanceFloor(t, ledger, "run-1", 0)
	advanceFloor(t, ledger, "run-1", 0)
	advanceFloor(t, ledger, "run-1", 0)
	completed, err := ledger.Complete("run-1")
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if completed.State != impl.RunCompleted || completed.Floor != 3 {
		t.Fatalf("Complete = %+v, want a completed three-floor run", completed)
	}
	if _, err := ledger.Complete("run-1"); !errors.Is(err, impl.ErrRunState) {
		t.Fatalf("repeated Complete = %v, want ErrRunState", err)
	}
	if _, err := ledger.Resume("run-1", 0); !errors.Is(err, impl.ErrRunState) {
		t.Fatalf("Resume of a completed run = %v, want ErrRunState", err)
	}
	if err := ledger.Abandon("run-1"); !errors.Is(err, impl.ErrRunState) {
		t.Fatalf("Abandon of a completed run = %v, want ErrRunState", err)
	}
	if _, err := ledger.AdvanceFloor("run-1", 0); !errors.Is(err, impl.ErrRunState) {
		t.Fatalf("AdvanceFloor of a completed run = %v, want ErrRunState", err)
	}
	startRun(t, ledger, "run-2", "party-b", "bob", 0, 2, 3)
	advanceFloor(t, ledger, "run-2", 0)
	if err := ledger.Abandon("run-2"); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	abandoned, ok := ledger.Run("run-2")
	if !ok || abandoned.State != impl.RunAbandoned {
		t.Fatalf("Run(run-2) after Abandon = %+v/%v, want an abandoned run", abandoned, ok)
	}
	if _, err := ledger.Complete("run-2"); !errors.Is(err, impl.ErrRunState) {
		t.Fatalf("Complete of an abandoned run = %v, want ErrRunState", err)
	}
	if _, err := ledger.Resume("run-2", 0); !errors.Is(err, impl.ErrRunState) {
		t.Fatalf("Resume of an abandoned run = %v, want ErrRunState", err)
	}
	if _, err := ledger.Pause("run-2", 0); !errors.Is(err, impl.ErrRunState) {
		t.Fatalf("Pause of an abandoned run = %v, want ErrRunState", err)
	}
	startRun(t, ledger, "run-3", "party-a", "alice", 0, 2, 3)
	startRun(t, ledger, "run-4", "party-c", "carol", 0, 2, 3)
	if _, err := ledger.Complete("run-4"); !errors.Is(err, impl.ErrFloorsIncomplete) {
		t.Fatalf("Complete before the last floor = %v, want ErrFloorsIncomplete", err)
	}
	stats := ledger.Stats()
	if stats.CompletedTotal != 1 || stats.AbandonedTotal != 1 || stats.Started != 4 {
		t.Fatalf("Stats() = %+v, want one completion and one abandonment of four runs", stats)
	}
	if stats.Runs != 4 || stats.Active != 2 || stats.Completed != 1 || stats.Abandoned != 1 {
		t.Fatalf("Stats() = %+v, want two active, one completed and one abandoned run", stats)
	}
	if stats.FloorsCleared != 4 || stats.Checkpoints != 4 {
		t.Fatalf("Stats() = %+v, want four cleared floors and four checkpoints", stats)
	}
	if stats.Rejected != 8 {
		t.Fatalf("Stats().Rejected = %d, want 8", stats.Rejected)
	}
}

func TestReclaimExpiresLeases(t *testing.T) {
	ledger := newRunLedger(t)
	startRun(t, ledger, "run-1", "party-a", "alice", 0, 2, 3)
	advanceFloor(t, ledger, "run-1", 0)
	pauseRun(t, ledger, "run-1", 0)
	report, err := ledger.Reclaim(1)
	if err != nil {
		t.Fatalf("Reclaim(1): %v", err)
	}
	if report.Examined != 1 || report.Reclaimed != 0 || report.Retained != 1 {
		t.Fatalf("Reclaim(1) = %+v, want the lease inspected and retained", report)
	}
	if report.BudgetLeft != 3 {
		t.Fatalf("Reclaim(1).BudgetLeft = %d, want 3", report.BudgetLeft)
	}
	if stored, ok := ledger.Run("run-1"); !ok || stored.State != impl.RunPaused {
		t.Fatalf("Run(run-1) after Reclaim(1) = %+v/%v, want the run still paused", stored, ok)
	}
	report, err = ledger.Reclaim(2)
	if err != nil {
		t.Fatalf("Reclaim(2): %v", err)
	}
	if report.Day != 2 || report.Examined != 1 || report.Reclaimed != 1 || report.Retained != 0 {
		t.Fatalf("Reclaim(2) = %+v, want the expired lease reclaimed", report)
	}
	checkpoint, ok := ledger.Checkpoint("run-1")
	if !ok || checkpoint.State != impl.CheckpointExpired {
		t.Fatalf("Checkpoint(run-1) after Reclaim = %+v/%v, want an expired lease", checkpoint, ok)
	}
	stored, ok := ledger.Run("run-1")
	if !ok || stored.State != impl.RunAbandoned {
		t.Fatalf("Run(run-1) after Reclaim = %+v/%v, want the run abandoned", stored, ok)
	}
	if _, ok := ledger.ActiveRun("party-a"); ok {
		t.Fatal("ActiveRun still reports a party whose lease expired")
	}
	stats := ledger.Stats()
	if stats.ExpiredLeases != 1 || stats.AbandonedTotal != 1 || stats.Leases != 0 {
		t.Fatalf("Stats() = %+v, want one expired lease and one abandonment", stats)
	}
	if got := ledger.PartyRuns("party-a"); len(got) != 1 || got[0].State != impl.RunAbandoned {
		t.Fatalf("PartyRuns(party-a) = %+v, want the abandoned run retained", got)
	}
}

func TestStartRunRejectsInvalidRequest(t *testing.T) {
	cfg := testRunConfig()
	cfg.MaxRuns = 2
	cfg.MaxParty = 2
	cfg.MaxFloors = 2
	cfg.MaxDifficulty = 2
	ledger := impl.NewDungeonRunCheckpoint(cfg)
	cases := []impl.RunRequest{
		{RunID: "", PartyID: "party-a", LeaderID: "alice", Difficulty: 0, PartySize: 2, Floors: 2},
		{RunID: "run-1", PartyID: "", LeaderID: "alice", Difficulty: 0, PartySize: 2, Floors: 2},
		{RunID: "run-1", PartyID: "party-a", LeaderID: "", Difficulty: 0, PartySize: 2, Floors: 2},
		{RunID: "run-1", PartyID: "party-a", LeaderID: "alice", Difficulty: 0, PartySize: 0, Floors: 2},
		{RunID: "run-1", PartyID: "party-a", LeaderID: "alice", Difficulty: 0, PartySize: 3, Floors: 2},
		{RunID: "run-1", PartyID: "party-a", LeaderID: "alice", Difficulty: 0, PartySize: 2, Floors: 0},
		{RunID: "run-1", PartyID: "party-a", LeaderID: "alice", Difficulty: 0, PartySize: 2, Floors: 3},
		{RunID: "run-1", PartyID: "party-a", LeaderID: "alice", Difficulty: -1, PartySize: 2, Floors: 2},
		{RunID: "run-1", PartyID: "party-a", LeaderID: "alice", Difficulty: 2, PartySize: 2, Floors: 2},
	}
	for i, req := range cases {
		if _, err := ledger.StartRun(req); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("StartRun(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	startRun(t, ledger, "run-1", "party-a", "alice", 0, 2, 2)
	if _, err := ledger.StartRun(impl.RunRequest{RunID: "run-1", PartyID: "party-b", LeaderID: "bob", Difficulty: 0, PartySize: 2, Floors: 2}); !errors.Is(err, impl.ErrRunExists) {
		t.Fatalf("duplicate StartRun = %v, want ErrRunExists", err)
	}
	startRun(t, ledger, "run-2", "party-b", "bob", 0, 2, 2)
	if _, err := ledger.StartRun(impl.RunRequest{RunID: "run-3", PartyID: "party-c", LeaderID: "carol", Difficulty: 0, PartySize: 2, Floors: 2}); !errors.Is(err, impl.ErrRunLimit) {
		t.Fatalf("StartRun past the run headroom = %v, want ErrRunLimit", err)
	}
	stats := ledger.Stats()
	if stats.Runs != 2 || stats.Started != 2 || stats.Rejected != 11 {
		t.Fatalf("Stats() = %+v, want two runs and eleven rejections", stats)
	}
}

func TestAdvanceFloorRejectsMissingAndInactiveRun(t *testing.T) {
	ledger := newRunLedger(t)
	if _, err := ledger.AdvanceFloor("run-9", 0); !errors.Is(err, impl.ErrRunMissing) {
		t.Fatalf("AdvanceFloor of an unknown run = %v, want ErrRunMissing", err)
	}
	startRun(t, ledger, "run-1", "party-a", "alice", 0, 2, 3)
	if _, err := ledger.Pause("run-1", 0); !errors.Is(err, impl.ErrCheckpointMissing) {
		t.Fatalf("Pause before the first floor = %v, want ErrCheckpointMissing", err)
	}
	advanceFloor(t, ledger, "run-1", 0)
	pauseRun(t, ledger, "run-1", 0)
	if _, err := ledger.AdvanceFloor("run-1", 0); !errors.Is(err, impl.ErrRunState) {
		t.Fatalf("AdvanceFloor of a paused run = %v, want ErrRunState", err)
	}
	resumeRun(t, ledger, "run-1", 0)
	if err := ledger.Abandon("run-1"); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	if _, err := ledger.AdvanceFloor("run-1", 0); !errors.Is(err, impl.ErrRunState) {
		t.Fatalf("AdvanceFloor of an abandoned run = %v, want ErrRunState", err)
	}
	startRun(t, ledger, "run-2", "party-b", "bob", 0, 2, 1)
	advanceFloor(t, ledger, "run-2", 0)
	if _, err := ledger.AdvanceFloor("run-2", 0); !errors.Is(err, impl.ErrFloorsComplete) {
		t.Fatalf("AdvanceFloor past the last floor = %v, want ErrFloorsComplete", err)
	}
	if got := ledger.Checkpoints("run-1"); len(got) != 1 {
		t.Fatalf("Checkpoints(run-1) has %d records, want the rejected advances to add nothing", len(got))
	}
	if got := ledger.Checkpoints("run-2"); len(got) != 1 {
		t.Fatalf("Checkpoints(run-2) has %d records, want 1", len(got))
	}
	stats := ledger.Stats()
	if stats.Rejected != 5 {
		t.Fatalf("Stats().Rejected = %d, want 5", stats.Rejected)
	}
}

func TestPauseAndResumeRejections(t *testing.T) {
	ledger := newRunLedger(t)
	if _, err := ledger.Pause("run-9", 0); !errors.Is(err, impl.ErrRunMissing) {
		t.Fatalf("Pause of an unknown run = %v, want ErrRunMissing", err)
	}
	if _, err := ledger.Resume("run-9", 0); !errors.Is(err, impl.ErrRunMissing) {
		t.Fatalf("Resume of an unknown run = %v, want ErrRunMissing", err)
	}
	startRun(t, ledger, "run-1", "party-a", "alice", 0, 2, 3)
	if _, err := ledger.Pause("run-1", 0); !errors.Is(err, impl.ErrCheckpointMissing) {
		t.Fatalf("Pause before the first floor = %v, want ErrCheckpointMissing", err)
	}
	if _, err := ledger.Resume("run-1", 0); !errors.Is(err, impl.ErrRunState) {
		t.Fatalf("Resume of an active run = %v, want ErrRunState", err)
	}
	advanceFloor(t, ledger, "run-1", 0)
	pauseRun(t, ledger, "run-1", 0)
	if err := ledger.AdvanceDay(3); err != nil {
		t.Fatalf("AdvanceDay(3): %v", err)
	}
	if _, err := ledger.Resume("run-1", 3); !errors.Is(err, impl.ErrCheckpointExpired) {
		t.Fatalf("Resume at the lease expiry = %v, want ErrCheckpointExpired", err)
	}
	checkpoint, ok := ledger.Checkpoint("run-1")
	if !ok || checkpoint.State != impl.CheckpointExpired {
		t.Fatalf("Checkpoint(run-1) after an expired Resume = %+v/%v, want an expired lease", checkpoint, ok)
	}
	stored, ok := ledger.Run("run-1")
	if !ok || stored.State != impl.RunAbandoned {
		t.Fatalf("Run(run-1) after an expired Resume = %+v/%v, want the run abandoned", stored, ok)
	}
	if _, err := ledger.Resume("run-1", 3); !errors.Is(err, impl.ErrRunState) {
		t.Fatalf("Resume after the lease expired = %v, want ErrRunState", err)
	}
	if _, err := ledger.Pause("run-1", 3); !errors.Is(err, impl.ErrRunState) {
		t.Fatalf("Pause of an abandoned run = %v, want ErrRunState", err)
	}
	stats := ledger.Stats()
	if stats.Rejected != 7 || stats.ExpiredLeases != 1 || stats.AbandonedTotal != 1 {
		t.Fatalf("Stats() = %+v, want seven rejections and one expired lease", stats)
	}
}

func TestReclaimStaysWithinBudget(t *testing.T) {
	cfg := testRunConfig()
	cfg.MaxRuns = 100
	cfg.CheckpointTTL = 1
	cfg.ReclaimBudget = 16
	ledger := impl.NewDungeonRunCheckpoint(cfg)
	for i := 0; i < 40; i++ {
		runID := fmt.Sprintf("run-%02d", i)
		partyID := fmt.Sprintf("party-%02d", i)
		startRun(t, ledger, runID, partyID, "leader", 0, 2, 3)
		advanceFloor(t, ledger, runID, 0)
		pauseRun(t, ledger, runID, 0)
	}
	reclaimed := 0
	rounds := 0
	for reclaimed < 40 && rounds < 8 {
		report, err := ledger.Reclaim(1)
		if err != nil {
			t.Fatalf("Reclaim round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.ReclaimBudget {
			t.Fatalf("Reclaim round %d examined %d checkpoints, want at most %d", rounds, report.Examined, cfg.ReclaimBudget)
		}
		if report.Reclaimed > report.Examined || report.Retained != report.Examined-report.Reclaimed {
			t.Fatalf("Reclaim round %d = %+v, want consistent counts", rounds, report)
		}
		if report.BudgetLeft != cfg.ReclaimBudget-report.Examined {
			t.Fatalf("Reclaim round %d left %d records of budget, want %d", rounds, report.BudgetLeft, cfg.ReclaimBudget-report.Examined)
		}
		reclaimed += report.Reclaimed
		rounds++
	}
	if reclaimed != 40 {
		t.Fatalf("reclaimed %d leases over %d passes, want 40", reclaimed, rounds)
	}
	if rounds < 3 {
		t.Fatalf("40 expired leases were reclaimed in %d passes, want at least 3 bounded passes", rounds)
	}
	if got := ledger.PartyRuns("party-00"); len(got) != 1 || got[0].State != impl.RunAbandoned {
		t.Fatalf("PartyRuns(party-00) = %+v, want the abandoned run retained", got)
	}
	if _, ok := ledger.ActiveRun("party-00"); ok {
		t.Fatal("ActiveRun still reports a party whose lease expired")
	}
	stats := ledger.Stats()
	if stats.ExpiredLeases != 40 || stats.AbandonedTotal != 40 || stats.Leases != 0 {
		t.Fatalf("Stats() = %+v, want 40 expired leases", stats)
	}
	if stats.Abandoned != 40 || stats.Active != 0 || stats.Paused != 0 {
		t.Fatalf("Stats() = %+v, want 40 abandoned runs", stats)
	}
}

func TestCompactDropsTerminalRuns(t *testing.T) {
	ledger := newRunLedger(t)
	startRun(t, ledger, "run-1", "party-a", "alice", 0, 2, 3)
	advanceFloor(t, ledger, "run-1", 0)
	advanceFloor(t, ledger, "run-1", 0)
	advanceFloor(t, ledger, "run-1", 0)
	if _, err := ledger.Complete("run-1"); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	startRun(t, ledger, "run-2", "party-b", "bob", 0, 2, 3)
	advanceFloor(t, ledger, "run-2", 0)
	if err := ledger.Abandon("run-2"); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	startRun(t, ledger, "run-3", "party-c", "carol", 0, 2, 3)
	advanceFloor(t, ledger, "run-3", 0)
	report, err := ledger.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.RunsBefore != 3 || report.RunsAfter != 1 || report.RunsDropped != 2 {
		t.Fatalf("Compact = %+v, want two terminal runs dropped of three", report)
	}
	if report.CheckpointsBefore != 5 || report.CheckpointsAfter != 1 || report.CheckpointsDropped != 4 {
		t.Fatalf("Compact = %+v, want four checkpoints dropped of five", report)
	}
	if report.Generation != 1 {
		t.Fatalf("Compact.Generation = %d, want 1", report.Generation)
	}
	if _, ok := ledger.Run("run-1"); ok {
		t.Fatal("Run(run-1) still reports a completed run after compaction")
	}
	if _, ok := ledger.Run("run-2"); ok {
		t.Fatal("Run(run-2) still reports an abandoned run after compaction")
	}
	stored, ok := ledger.Run("run-3")
	if !ok || stored.State != impl.RunActive || stored.Floor != 1 {
		t.Fatalf("Run(run-3) after compaction = %+v/%v, want the active run preserved", stored, ok)
	}
	if got := ledger.PartyRuns("party-a"); len(got) != 0 {
		t.Fatalf("PartyRuns(party-a) = %+v, want the completed run removed", got)
	}
	if got := ledger.PartyRuns("party-b"); len(got) != 0 {
		t.Fatalf("PartyRuns(party-b) = %+v, want the abandoned run removed", got)
	}
	if got := ledger.PartyRuns("party-c"); len(got) != 1 || got[0].RunID != "run-3" {
		t.Fatalf("PartyRuns(party-c) = %+v, want only run-3", got)
	}
	if got := ledger.Checkpoints("run-3"); len(got) != 1 || got[0].Floor != 1 {
		t.Fatalf("Checkpoints(run-3) = %+v, want the single committed floor", got)
	}
	stats := ledger.Stats()
	if stats.Runs != 1 || stats.Active != 1 || stats.Checkpoints != 1 || stats.FloorsCleared != 1 {
		t.Fatalf("Stats() = %+v, want one active run with one checkpoint", stats)
	}
	if stats.Completed != 0 || stats.Abandoned != 0 {
		t.Fatalf("Stats() = %+v, want no terminal runs after compaction", stats)
	}
}

func TestCheckpointRestoresLedger(t *testing.T) {
	ledger := newRunLedger(t)
	startRun(t, ledger, "run-1", "party-a", "alice", 1, 2, 3)
	advanceFloor(t, ledger, "run-1", 0)
	advanceFloor(t, ledger, "run-1", 0)
	pauseRun(t, ledger, "run-1", 0)
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewDungeonRunCheckpoint(impl.RunConfig{
		MaxRuns:       2,
		MaxFloors:     1,
		MaxParty:      1,
		MaxDifficulty: 1,
		CheckpointTTL: 9,
		ReclaimBudget: 1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != testRunConfig() {
		t.Fatalf("Config() after restore = %+v, want the checkpointed bounds", got)
	}
	if got := fresh.Day(); got != 0 {
		t.Fatalf("Day() after restore = %d, want 0", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	run, ok := fresh.Run("run-1")
	if !ok || run.Floor != 2 || run.State != impl.RunPaused || run.Difficulty != 1 {
		t.Fatalf("Run(run-1) after restore = %+v/%v, want the paused run at floor 2", run, ok)
	}
	checkpoint, ok := fresh.Checkpoint("run-1")
	if !ok || checkpoint.Floor != 2 || checkpoint.State != impl.CheckpointLeased || checkpoint.Expires != 2 {
		t.Fatalf("Checkpoint(run-1) after restore = %+v/%v, want the leased floor 2", checkpoint, ok)
	}
	if got := fresh.Checkpoints("run-1"); len(got) != 2 || got[0].Floor != 1 || got[1].Floor != 2 {
		t.Fatalf("Checkpoints(run-1) after restore = %+v, want the two committed floors", got)
	}
	active, ok := fresh.ActiveRun("party-a")
	if !ok || active.RunID != "run-1" {
		t.Fatalf("ActiveRun(party-a) after restore = %+v/%v, want run-1", active, ok)
	}
	stats := fresh.Stats()
	if stats.Runs != 1 || stats.Paused != 1 || stats.Checkpoints != 2 || stats.Leases != 1 {
		t.Fatalf("Stats() after restore = %+v, want one paused run with a live lease", stats)
	}
	if stats.FloorsCleared != 2 {
		t.Fatalf("Stats().FloorsCleared = %d, want 2", stats.FloorsCleared)
	}
	continued := resumeRun(t, fresh, "run-1", 1)
	if continued.State != impl.RunActive || continued.Floor != 2 {
		t.Fatalf("Resume after restore = %+v, want the run to continue", continued)
	}
}

func TestParallelStartsForSeparateParties(t *testing.T) {
	ledger := newRunLedger(t)
	const runs = 6
	var wg sync.WaitGroup
	results := make(chan impl.Run, runs)
	failures := make(chan error, runs)
	for i := 0; i < runs; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			run, err := ledger.StartRun(impl.RunRequest{
				RunID:      fmt.Sprintf("run-%d", index),
				PartyID:    fmt.Sprintf("party-%d", index),
				LeaderID:   fmt.Sprintf("leader-%d", index),
				Difficulty: 0,
				PartySize:  2,
				Floors:     3,
			})
			if err != nil {
				failures <- err
				return
			}
			results <- run
		}(i)
	}
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Fatalf("StartRun: %v", err)
	}
	seen := make(map[string]bool)
	for run := range results {
		if run.State != impl.RunActive || run.Floor != 0 {
			t.Fatalf("parallel run = %+v, want an active run at floor zero", run)
		}
		if seen[run.RunID] {
			t.Fatalf("duplicate run identifier %s", run.RunID)
		}
		seen[run.RunID] = true
	}
	if len(seen) != runs {
		t.Fatalf("collected %d runs, want %d", len(seen), runs)
	}
	for i := 0; i < runs; i++ {
		active, ok := ledger.ActiveRun(fmt.Sprintf("party-%d", i))
		if !ok || active.RunID != fmt.Sprintf("run-%d", i) {
			t.Fatalf("ActiveRun(party-%d) = %+v/%v, want run-%d", i, active, ok, i)
		}
	}
	stats := ledger.Stats()
	if stats.Runs != runs || stats.Active != runs || stats.Started != runs {
		t.Fatalf("Stats() = %+v, want %d active runs", stats, runs)
	}
	if stats.Rejected != 0 || stats.Checkpoints != 0 || stats.FloorsCleared != 0 {
		t.Fatalf("Stats() = %+v, want no rejections or checkpoints", stats)
	}
}
