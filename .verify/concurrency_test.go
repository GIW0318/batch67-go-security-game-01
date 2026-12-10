package verify

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-quest-progress-compaction"
)

func wideCfg() impl.QuestConfig {
	return impl.QuestConfig{MaxPlayers: 100000, MaxActiveQuests: 1000, MaxSteps: 100000, ProgressBudget: 32, CheckpointBudget: 32}
}

// Many goroutines claim the same ready quest: exactly one reward is paid.
func TestConcurrentSamePlayerClaimExactlyOnce(t *testing.T) {
	q := impl.NewQuestCheckpointCompactor(wideCfg())
	if err := q.Define(impl.QuestDef{QuestID: "q", Target: 1, Reward: 250}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Begin("alice", "q"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Advance("alice", "q", 1); err != nil {
		t.Fatal(err)
	}
	const n = 64
	var wg sync.WaitGroup
	var mu sync.Mutex
	successes, stateRejects, otherErrors := 0, 0, 0
	var amounts []int
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			receipt, err := q.Claim("alice", "q")
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				successes++
				amounts = append(amounts, receipt.Amount)
			case errors.Is(err, impl.ErrQuestState):
				stateRejects++
			default:
				otherErrors++
				t.Errorf("unexpected claim error: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if successes != 1 || stateRejects != n-1 || otherErrors != 0 {
		t.Fatalf("claim outcomes success=%d stateRejects=%d other=%d", successes, stateRejects, otherErrors)
	}
	if len(amounts) != 1 || amounts[0] != 250 {
		t.Fatalf("paid amounts=%v, want exactly one 250", amounts)
	}
	st, ok := q.Lookup("alice", "q")
	if !ok || st.State != impl.QuestClaimed {
		t.Fatalf("final entry=%+v ok=%v", st, ok)
	}
	stats := q.Stats()
	if stats.Claims != 1 || stats.Rewards != 250 || stats.Claimed != 1 || stats.Rejected != int64(n-1) {
		t.Fatalf("stats=%+v", stats)
	}
	if got := q.Uncheckpointed(); got != 2 {
		t.Fatalf("Uncheckpointed=%d want 2 (begin+advance; claim adds none)", got)
	}
}

// Many goroutines begin the same quest for the same player: exactly one entry.
func TestConcurrentSamePlayerBeginExactlyOnce(t *testing.T) {
	q := impl.NewQuestCheckpointCompactor(wideCfg())
	if err := q.Define(impl.QuestDef{QuestID: "q", Target: 5, Reward: 10}); err != nil {
		t.Fatal(err)
	}
	const n = 48
	var wg sync.WaitGroup
	var mu sync.Mutex
	successes, existsRejects := 0, 0
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := q.Begin("bob", "q")
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				successes++
			case errors.Is(err, impl.ErrQuestExists):
				existsRejects++
			default:
				t.Errorf("unexpected begin error: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if successes != 1 || existsRejects != n-1 {
		t.Fatalf("begin outcomes success=%d exists=%d", successes, existsRejects)
	}
	if got := q.ActiveCount("bob"); got != 1 {
		t.Fatalf("ActiveCount(bob)=%d want 1", got)
	}
	if got := q.Uncheckpointed(); got != 1 {
		t.Fatalf("Uncheckpointed=%d want 1", got)
	}
	stats := q.Stats()
	if stats.Players != 1 || stats.Active != 1 || stats.Rejected != int64(n-1) {
		t.Fatalf("stats=%+v", stats)
	}
}

// Concurrent Claim vs Abandon on one ready quest: exactly one terminal
// transition wins and reward/abandon counters stay coherent.
func TestConcurrentClaimVsAbandonLinearizable(t *testing.T) {
	for round := 0; round < 32; round++ {
		q := impl.NewQuestCheckpointCompactor(wideCfg())
		if err := q.Define(impl.QuestDef{QuestID: "q", Target: 1, Reward: 7}); err != nil {
			t.Fatal(err)
		}
		if _, err := q.Begin("p", "q"); err != nil {
			t.Fatal(err)
		}
		if _, err := q.Advance("p", "q", 1); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var claimOK, abandonOK, claimRej, abandonRej int64
		var mu sync.Mutex
		start := make(chan struct{})
		for i := 0; i < 16; i++ {
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				_, err := q.Claim("p", "q")
				mu.Lock()
				defer mu.Unlock()
				if err == nil {
					claimOK++
				} else if errors.Is(err, impl.ErrQuestState) {
					claimRej++
				}
			}()
			go func() {
				defer wg.Done()
				<-start
				err := q.Abandon("p", "q")
				mu.Lock()
				defer mu.Unlock()
				if err == nil {
					abandonOK++
				} else if errors.Is(err, impl.ErrQuestState) {
					abandonRej++
				}
			}()
		}
		close(start)
		wg.Wait()
		if claimOK+abandonOK != 1 {
			t.Fatalf("round %d: winning transitions claim=%d abandon=%d", round, claimOK, abandonOK)
		}
		st, _ := q.Lookup("p", "q")
		stats := q.Stats()
		switch st.State {
		case impl.QuestClaimed:
			if claimOK != 1 || stats.Claims != 1 || stats.Rewards != 7 || stats.Claimed != 1 || stats.Abandoned != 0 {
				t.Fatalf("round %d claimed but counters=%+v claimOK=%d", round, stats, claimOK)
			}
		case impl.QuestAbandoned:
			if abandonOK != 1 || stats.Claims != 0 || stats.Rewards != 0 || stats.Claimed != 0 || stats.Abandoned != 1 {
				t.Fatalf("round %d abandoned but counters=%+v abandonOK=%d", round, stats, abandonOK)
			}
		default:
			t.Fatalf("round %d final state=%s", round, st.State)
		}
		_ = claimRej
		_ = abandonRej
	}
}

// Distinct players hammering mixed operations must stay consistent under race.
func TestConcurrentMixedPlayers(t *testing.T) {
	cfg := wideCfg()
	cfg.MaxPlayers = 64
	cfg.MaxActiveQuests = 8
	q := impl.NewQuestCheckpointCompactor(cfg)
	for i := 0; i < 4; i++ {
		if err := q.Define(impl.QuestDef{QuestID: fmt.Sprintf("q%d", i), Target: 6, Reward: i + 1}); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for p := 0; p < 16; p++ {
		wg.Add(1)
		go func(pid int) {
			defer wg.Done()
			player := fmt.Sprintf("player-%02d", pid)
			for qi := 0; qi < 4; qi++ {
				qid := fmt.Sprintf("q%d", qi)
				if _, err := q.Begin(player, qid); err != nil {
					t.Errorf("Begin(%s,%s): %v", player, qid, err)
					return
				}
				for step := 0; step < 6; step++ {
					if _, err := q.Advance(player, qid, 1); err != nil {
						t.Errorf("Advance(%s,%s): %v", player, qid, err)
						return
					}
				}
				if _, err := q.Claim(player, qid); err != nil {
					t.Errorf("Claim(%s,%s): %v", player, qid, err)
					return
				}
			}
		}(p)
	}
	wg.Wait()
	stats := q.Stats()
	if stats.Players != 16 || stats.Claimed != 64 || stats.Claims != 64 {
		t.Fatalf("stats=%+v want 16 players / 64 claimed", stats)
	}
	wantRewards := int64(0)
	for i := 0; i < 4; i++ {
		wantRewards += int64(i+1) * 16
	}
	if stats.Rewards != wantRewards {
		t.Fatalf("Rewards=%d want %d", stats.Rewards, wantRewards)
	}
	if got := q.Uncheckpointed(); got != 64*7 {
		t.Fatalf("Uncheckpointed=%d want %d (begin + 6 advances per quest)", got, 64*7)
	}
}
