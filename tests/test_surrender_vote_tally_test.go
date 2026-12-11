package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-surrender-vote-tally"
)

func testVoteConfig() impl.VoteConfig {
	return impl.VoteConfig{
		MaxMatches:  8,
		MaxVoters:   8,
		Threshold:   3,
		WindowTicks: 100,
	}
}

func openTestRound(t *testing.T, v *impl.SurrenderVoteTally, matchID, team string) impl.VoteRound {
	t.Helper()
	round, err := v.OpenRound(matchID, team, 1100)
	if err != nil {
		t.Fatalf("OpenRound(%q) failed: %v", matchID, err)
	}
	return round
}

func newTestTally(t *testing.T) *impl.SurrenderVoteTally {
	t.Helper()
	v := impl.NewSurrenderVoteTally(testVoteConfig())
	if err := v.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	return v
}

func TestOpenRoundStartsOpen(t *testing.T) {
	v := newTestTally(t)
	round := openTestRound(t, v, "match-1", "red")
	if round.MatchID != "match-1" || round.Team != "red" || round.Yes != 0 || round.No != 0 ||
		round.Required != 3 || round.State != impl.VoteOpen || round.Deadline != 1100 {
		t.Fatalf("round = %+v, want a fresh three-vote round at deadline 1100", round)
	}
	stored, ok := v.Round("match-1")
	if !ok || stored.State != impl.VoteOpen || stored.Required != 3 {
		t.Fatalf("stored round = %+v/%v, want the open round", stored, ok)
	}
	if threshold := v.Threshold(); threshold != 3 {
		t.Fatalf("threshold = %d, want 3", threshold)
	}
	if needed := v.Needed("match-1"); needed != 3 {
		t.Fatalf("needed = %d, want 3", needed)
	}
	if deadline := v.Deadline("match-1"); deadline != 1100 {
		t.Fatalf("deadline = %d, want 1100", deadline)
	}
	if stats := v.Stats(); stats.Rounds != 1 || stats.Open != 1 {
		t.Fatalf("stats = %+v, want one open round", stats)
	}
}

func TestConfigureReplacesVoteBounds(t *testing.T) {
	v := newTestTally(t)
	cfg := impl.VoteConfig{
		MaxMatches:  12,
		MaxVoters:   12,
		Threshold:   2,
		WindowTicks: 200,
	}
	if err := v.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := v.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 12; i++ {
		openTestRound(t, v, fmt.Sprintf("match-cfg-%02d", i), "red")
	}
	if stats := v.Stats(); stats.Rounds != 12 || stats.Open != 12 {
		t.Fatalf("stats = %+v, want twelve open rounds under the new bound", stats)
	}
}

func TestOpenRoundRejectsEmptyAndDuplicate(t *testing.T) {
	v := newTestTally(t)
	if _, err := v.OpenRound("", "red", 1100); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty match error = %v, want ErrInvalidArgument", err)
	}
	if _, err := v.OpenRound("match-1", "", 1100); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty team error = %v, want ErrInvalidArgument", err)
	}
	if _, err := v.OpenRound("match-1", "red", 1000); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("expired deadline error = %v, want ErrInvalidArgument", err)
	}
	openTestRound(t, v, "match-1", "red")
	if _, err := v.OpenRound("match-1", "blue", 1200); !errors.Is(err, impl.ErrRoundExists) {
		t.Fatalf("duplicate round error = %v, want ErrRoundExists", err)
	}
	if stats := v.Stats(); stats.Rounds != 1 {
		t.Fatalf("stats = %+v, want one round after rejected opens", stats)
	}
}

func TestCastRecordsYesAndNo(t *testing.T) {
	v := newTestTally(t)
	openTestRound(t, v, "match-1", "red")
	result, err := v.Cast("match-1", "alice", true)
	if err != nil {
		t.Fatalf("Cast yes failed: %v", err)
	}
	if result.Yes != 1 || result.No != 0 || result.Passed || result.State != impl.VoteOpen {
		t.Fatalf("result = %+v, want one yes and still open", result)
	}
	result, err = v.Cast("match-1", "bob", false)
	if err != nil {
		t.Fatalf("Cast no failed: %v", err)
	}
	if result.Yes != 1 || result.No != 1 || result.Passed {
		t.Fatalf("result = %+v, want one yes and one no", result)
	}
	if count := v.VoterCount("match-1"); count != 2 {
		t.Fatalf("voter count = %d, want 2", count)
	}
	if !v.HasVoted("match-1", "alice") || !v.HasVoted("match-1", "bob") {
		t.Fatalf("both voters must be recorded")
	}
	if votes := v.Votes("match-1"); len(votes) != 2 || votes[0].Voter != "alice" || !votes[0].Choice {
		t.Fatalf("votes = %+v, want alice yes then bob no", votes)
	}
}

func TestCastReachesThresholdAndPasses(t *testing.T) {
	cfg := testVoteConfig()
	cfg.Threshold = 2
	v := impl.NewSurrenderVoteTally(cfg)
	if err := v.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	openTestRound(t, v, "match-1", "red")
	if _, err := v.Cast("match-1", "alice", true); err != nil {
		t.Fatalf("first yes failed: %v", err)
	}
	result, err := v.Cast("match-1", "bob", true)
	if err != nil {
		t.Fatalf("second yes failed: %v", err)
	}
	if !result.Passed || result.State != impl.VotePassed || result.Yes != 2 {
		t.Fatalf("result = %+v, want the round passed at two yes", result)
	}
	if _, err := v.Cast("match-1", "carol", true); !errors.Is(err, impl.ErrRoundClosed) {
		t.Fatalf("cast after pass error = %v, want ErrRoundClosed", err)
	}
	if needed := v.Needed("match-1"); needed != 0 {
		t.Fatalf("needed = %d, want 0", needed)
	}
	if stats := v.Stats(); stats.Passed != 1 || stats.Open != 0 {
		t.Fatalf("stats = %+v, want one passed round", stats)
	}
}

func TestWithdrawRemovesBallot(t *testing.T) {
	v := newTestTally(t)
	openTestRound(t, v, "match-1", "red")
	if _, err := v.Cast("match-1", "alice", true); err != nil {
		t.Fatalf("Cast yes failed: %v", err)
	}
	if _, err := v.Cast("match-1", "bob", false); err != nil {
		t.Fatalf("Cast no failed: %v", err)
	}
	result, err := v.Withdraw("match-1", "alice")
	if err != nil {
		t.Fatalf("Withdraw failed: %v", err)
	}
	if result.Yes != 0 || result.No != 1 || result.State != impl.VoteOpen {
		t.Fatalf("result = %+v, want alice's yes removed", result)
	}
	if v.HasVoted("match-1", "alice") {
		t.Fatalf("alice must not have a ballot after withdrawal")
	}
	if _, err := v.Cast("match-1", "alice", true); err != nil {
		t.Fatalf("alice re-vote failed: %v", err)
	}
	if result, err := v.Tally("match-1"); err != nil || result.Yes != 1 || result.No != 1 {
		t.Fatalf("tally = %+v/%v, want one yes and one no", result, err)
	}
}

func TestCloseFailsWithoutThreshold(t *testing.T) {
	v := newTestTally(t)
	openTestRound(t, v, "match-1", "red")
	if _, err := v.Cast("match-1", "alice", true); err != nil {
		t.Fatalf("Cast yes failed: %v", err)
	}
	if _, err := v.Cast("match-1", "bob", false); err != nil {
		t.Fatalf("Cast no failed: %v", err)
	}
	result, err := v.Close("match-1")
	if err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if result.Passed || result.State != impl.VoteFailed || result.Yes != 1 || result.No != 1 {
		t.Fatalf("result = %+v, want the round failed at one yes", result)
	}
	if stats := v.Stats(); stats.Failed != 1 || stats.Open != 0 {
		t.Fatalf("stats = %+v, want one failed round", stats)
	}
}

func TestCastRejectsDuplicateVoter(t *testing.T) {
	v := newTestTally(t)
	openTestRound(t, v, "match-1", "red")
	if _, err := v.Cast("match-1", "alice", true); err != nil {
		t.Fatalf("first cast failed: %v", err)
	}
	if _, err := v.Cast("match-1", "alice", false); !errors.Is(err, impl.ErrDuplicateVote) {
		t.Fatalf("duplicate vote error = %v, want ErrDuplicateVote", err)
	}
	if result, err := v.Tally("match-1"); err != nil || result.Yes != 1 || result.No != 0 {
		t.Fatalf("tally = %+v/%v, want only the first yes", result, err)
	}
}

func TestCastRejectsExpiredWindow(t *testing.T) {
	v := newTestTally(t)
	openTestRound(t, v, "match-1", "red")
	if err := v.SetClock(1101); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	if _, err := v.Cast("match-1", "alice", true); !errors.Is(err, impl.ErrVoteExpired) {
		t.Fatalf("expired cast error = %v, want ErrVoteExpired", err)
	}
	result, err := v.Tally("match-1")
	if err != nil {
		t.Fatalf("Tally failed: %v", err)
	}
	if result.State != impl.VoteFailed || result.Passed {
		t.Fatalf("result = %+v, want the expired round failed", result)
	}
}

func TestCastRejectsUnknownRound(t *testing.T) {
	v := newTestTally(t)
	if _, err := v.Cast("match-missing", "alice", true); !errors.Is(err, impl.ErrRoundNotFound) {
		t.Fatalf("unknown cast error = %v, want ErrRoundNotFound", err)
	}
	if _, err := v.Withdraw("match-missing", "alice"); !errors.Is(err, impl.ErrRoundNotFound) {
		t.Fatalf("unknown withdraw error = %v, want ErrRoundNotFound", err)
	}
	if _, err := v.Tally("match-missing"); !errors.Is(err, impl.ErrRoundNotFound) {
		t.Fatalf("unknown tally error = %v, want ErrRoundNotFound", err)
	}
	if stats := v.Stats(); stats.Votes != 0 || stats.Rejections != 3 {
		t.Fatalf("stats = %+v, want three rejections and no votes", stats)
	}
}

func TestOpenRoundEnforcesMatchCap(t *testing.T) {
	cfg := testVoteConfig()
	cfg.MaxMatches = 2
	v := impl.NewSurrenderVoteTally(cfg)
	if err := v.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	openTestRound(t, v, "match-1", "red")
	openTestRound(t, v, "match-2", "blue")
	if _, err := v.OpenRound("match-3", "red", 1100); !errors.Is(err, impl.ErrMatchCap) {
		t.Fatalf("match cap error = %v, want ErrMatchCap", err)
	}
	if stats := v.Stats(); stats.Rounds != 2 {
		t.Fatalf("stats = %+v, want two rounds", stats)
	}
}

func TestCastEnforcesVoterLimit(t *testing.T) {
	cfg := testVoteConfig()
	cfg.MaxVoters = 2
	v := impl.NewSurrenderVoteTally(cfg)
	if err := v.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	openTestRound(t, v, "match-1", "red")
	if _, err := v.Cast("match-1", "alice", true); err != nil {
		t.Fatalf("first vote failed: %v", err)
	}
	if _, err := v.Cast("match-1", "bob", false); err != nil {
		t.Fatalf("second vote failed: %v", err)
	}
	if _, err := v.Cast("match-1", "carol", true); !errors.Is(err, impl.ErrVoterLimit) {
		t.Fatalf("voter limit error = %v, want ErrVoterLimit", err)
	}
	if count := v.VoterCount("match-1"); count != 2 {
		t.Fatalf("voter count = %d, want 2", count)
	}
	if v.HasVoted("match-1", "carol") {
		t.Fatalf("carol must not have a ballot")
	}
}

func TestSnapshotRestoresVotesAndDeadline(t *testing.T) {
	v := newTestTally(t)
	openTestRound(t, v, "match-1", "red")
	for i, yes := range []bool{true, true, false} {
		if _, err := v.Cast("match-1", fmt.Sprintf("voter-%d", i), yes); err != nil {
			t.Fatalf("cast %d failed: %v", i, err)
		}
	}
	data, err := v.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewSurrenderVoteTally(testVoteConfig())
	if err := restored.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	round, ok := restored.Round("match-1")
	if !ok || round.Yes != 2 || round.No != 1 || round.State != impl.VoteOpen || round.Deadline != 1100 {
		t.Fatalf("restored round = %+v/%v, want two yes and one no still open", round, ok)
	}
	if needed := restored.Needed("match-1"); needed != 1 {
		t.Fatalf("needed after restore = %d, want 1", needed)
	}
	if !restored.HasVoted("match-1", "voter-0") || restored.HasVoted("match-1", "voter-9") {
		t.Fatalf("restored ballot index is wrong")
	}
	result, err := restored.Cast("match-1", "voter-9", true)
	if err != nil {
		t.Fatalf("Cast after restore failed: %v", err)
	}
	if !result.Passed || result.Yes != 3 {
		t.Fatalf("result = %+v, want the restored round passed at three yes", result)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	v := newTestTally(t)
	openTestRound(t, v, "match-1", "red")
	if _, err := v.Cast("match-1", "alice", true); err != nil {
		t.Fatalf("Cast failed: %v", err)
	}
	data, err := v.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := v.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := v.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := v.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken snapshot error = %v, want ErrBadSnapshot", err)
	}
	if result, err := v.Tally("match-1"); err != nil || result.Yes != 1 || result.No != 0 {
		t.Fatalf("tally after rejected restore = %+v/%v, want the untouched yes", result, err)
	}
	if deadline := v.Deadline("match-1"); deadline != 1100 {
		t.Fatalf("deadline after rejected restore = %d, want 1100", deadline)
	}
}

func TestConcurrentDistinctMatchesAreIsolated(t *testing.T) {
	cfg := testVoteConfig()
	cfg.MaxMatches = 16
	v := impl.NewSurrenderVoteTally(cfg)
	if err := v.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	const workers = 8
	for i := 0; i < workers; i++ {
		openTestRound(t, v, fmt.Sprintf("match-%02d", i), "red")
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = v.Cast(fmt.Sprintf("match-%02d", i), fmt.Sprintf("voter-%02d", i), true)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("match %d failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		round, ok := v.Round(fmt.Sprintf("match-%02d", i))
		if !ok || round.Yes != 1 || round.No != 0 {
			t.Fatalf("match %d round = %+v/%v, want one yes", i, round, ok)
		}
	}
	if stats := v.Stats(); stats.Votes != workers || stats.Open != workers {
		t.Fatalf("stats = %+v, want %d votes across %d open rounds", stats, workers, workers)
	}
}
