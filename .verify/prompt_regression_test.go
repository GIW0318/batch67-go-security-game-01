package verify

import (
	"bytes"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-game-quest-progress-compaction"
)

func promptCfg() impl.QuestConfig {
	return impl.QuestConfig{
		MaxPlayers:       16,
		MaxActiveQuests:  4,
		MaxSteps:         100,
		ProgressBudget:   32,
		CheckpointBudget: 32,
	}
}

func mustDefinePrompt(t *testing.T, q *impl.QuestCheckpointCompactor, id string, target, reward int) {
	t.Helper()
	if err := q.Define(impl.QuestDef{QuestID: id, Target: target, Reward: reward}); err != nil {
		t.Fatalf("Define(%s): %v", id, err)
	}
}

// The first symptom: after a quest is finished the reward must be paid once
// and the currency total must equal the sum of accepted receipts. The second
// symptom is the concurrent double submit of the same ready quest.
func TestPromptRegressionCurrencyLedgerAndConcurrentSubmit(t *testing.T) {
	q := impl.NewQuestCheckpointCompactor(promptCfg())
	type questSpec struct {
		id     string
		target int
		reward int
	}
	quests := []questSpec{{"q-a", 2, 100}, {"q-b", 3, 250}}
	for _, qd := range quests {
		mustDefinePrompt(t, q, qd.id, qd.target, qd.reward)
	}

	type receipt struct {
		player string
		quest  string
		amount int
	}
	var ledger []receipt
	for _, player := range []string{"alice", "bob"} {
		for _, qd := range quests {
			if _, err := q.Begin(player, qd.id); err != nil {
				t.Fatalf("Begin(%s,%s): %v", player, qd.id, err)
			}
			if _, err := q.Advance(player, qd.id, qd.target); err != nil {
				t.Fatalf("Advance(%s,%s): %v", player, qd.id, err)
			}
			rc, err := q.Claim(player, qd.id)
			if err != nil {
				t.Fatalf("Claim(%s,%s): %v", player, qd.id, err)
			}
			ledger = append(ledger, receipt{player, qd.id, rc.Amount})
			if _, err := q.Claim(player, qd.id); !errors.Is(err, impl.ErrQuestState) {
				t.Fatalf("repeat Claim(%s,%s)=%v, want ErrQuestState", player, qd.id, err)
			}
		}
	}
	var wantRewards int64
	for _, r := range ledger {
		wantRewards += int64(r.amount)
	}
	if st := q.Stats(); st.Claims != int64(len(ledger)) || st.Rewards != wantRewards {
		t.Fatalf("ledger stats Claims=%d Rewards=%d, want Claims=%d Rewards=%d",
			st.Claims, st.Rewards, len(ledger), wantRewards)
	}

	if _, err := q.Begin("carol", "q-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Advance("carol", "q-a", 2); err != nil {
		t.Fatal(err)
	}

	const goroutines = 64
	var wg sync.WaitGroup
	results := make(chan struct {
		rc  impl.ClaimReceipt
		err error
	}, goroutines)
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rc, err := q.Claim("carol", "q-a")
			results <- struct {
				rc  impl.ClaimReceipt
				err error
			}{rc, err}
		}()
	}
	wg.Wait()
	close(results)

	var successes atomic.Int64
	var paid int64
	for res := range results {
		if res.err == nil {
			successes.Add(1)
			paid += int64(res.rc.Amount)
			if res.rc.Amount != 100 {
				t.Fatalf("receipt amount=%d want 100", res.rc.Amount)
			}
			continue
		}
		if !errors.Is(res.err, impl.ErrQuestState) {
			t.Fatalf("concurrent Claim error=%v, want ErrQuestState", res.err)
		}
	}
	if successes.Load() != 1 {
		t.Fatalf("concurrent double submit accepted %d claims, want exactly 1", successes.Load())
	}
	if paid != 100 {
		t.Fatalf("concurrent payout=%d want exactly 100", paid)
	}
	st := q.Stats()
	if st.Claims != int64(len(ledger)+1) || st.Rewards != wantRewards+100 {
		t.Fatalf("final stats Claims=%d Rewards=%d, want Claims=%d Rewards=%d",
			st.Claims, st.Rewards, len(ledger)+1, wantRewards+100)
	}
	if got := q.ActiveCount("carol"); got != 0 {
		t.Fatalf("carol ActiveCount=%d want 0 after the single claim", got)
	}
}

// The third symptom: abandoned records and terminal entries linger and block
// new players. Bounded reconcile drops the records; compact removes the
// terminal entries and restores the player capacity.
func TestPromptRegressionCleanupRestoresCapacity(t *testing.T) {
	cfg := impl.QuestConfig{
		MaxPlayers:       3,
		MaxActiveQuests:  2,
		MaxSteps:         10,
		ProgressBudget:   2,
		CheckpointBudget: 2,
	}
	q := impl.NewQuestCheckpointCompactor(cfg)
	mustDefinePrompt(t, q, "q", 1, 5)
	for i := 0; i < 3; i++ {
		player := fmt.Sprintf("p%d", i)
		if _, err := q.Begin(player, "q"); err != nil {
			t.Fatalf("Begin(%s): %v", player, err)
		}
		if err := q.Abandon(player, "q"); err != nil {
			t.Fatalf("Abandon(%s): %v", player, err)
		}
	}
	if got := q.Uncheckpointed(); got != 3 {
		t.Fatalf("Uncheckpointed=%d want 3 abandoned begin records", got)
	}
	if _, err := q.Begin("newbie", "q"); !errors.Is(err, impl.ErrPlayerLimit) {
		t.Fatalf("new player before cleanup = %v, want ErrPlayerLimit", err)
	}

	dropped := 0
	rounds := 0
	for q.Uncheckpointed() > 0 {
		rep, err := q.Reconcile(0)
		if err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		if rep.Examined > cfg.ProgressBudget {
			t.Fatalf("Reconcile examined %d exceeds budget %d", rep.Examined, cfg.ProgressBudget)
		}
		if rep.Examined == 0 {
			t.Fatal("Reconcile stalled with records pending")
		}
		dropped += rep.Dropped
		rounds++
	}
	if dropped != 3 || rounds != 2 {
		t.Fatalf("reconcile dropped=%d rounds=%d, want 3 dropped in 2 rounds (2+1)", dropped, rounds)
	}
	if _, err := q.Begin("newbie", "q"); !errors.Is(err, impl.ErrPlayerLimit) {
		t.Fatalf("new player after reconcile = %v, want ErrPlayerLimit while terminal entries linger", err)
	}

	cr, err := q.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if cr.EntriesBefore != 3 || cr.Dropped != 3 || cr.EntriesAfter != 0 || cr.RecordsDropped != 0 {
		t.Fatalf("Compact=%+v want 3 terminal entries removed with no records left", cr)
	}
	if st := q.Stats(); st.Players != 0 || st.Abandoned != 0 {
		t.Fatalf("Stats after Compact=%+v want empty gauges", st)
	}
	for i := 0; i < 3; i++ {
		if _, err := q.Begin(fmt.Sprintf("fresh%d", i), "q"); err != nil {
			t.Fatalf("Begin(fresh%d) after cleanup: %v", i, err)
		}
	}
	if _, err := q.Begin("fresh3", "q"); !errors.Is(err, impl.ErrPlayerLimit) {
		t.Fatalf("fourth player after cleanup = %v, want ErrPlayerLimit", err)
	}
}

// Abandoning one quest releases its active slot immediately so a different
// new quest can start; the same quest stays blocked by the terminal entry
// until CompactPlayer removes it.
func TestPromptRegressionAbandonFreesActiveSlotForOtherQuest(t *testing.T) {
	cfg := promptCfg()
	cfg.MaxActiveQuests = 2
	q := impl.NewQuestCheckpointCompactor(cfg)
	mustDefinePrompt(t, q, "qa", 5, 10)
	mustDefinePrompt(t, q, "qb", 5, 20)
	mustDefinePrompt(t, q, "qc", 5, 30)
	if _, err := q.Begin("alice", "qa"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Begin("alice", "qb"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Begin("alice", "qc"); !errors.Is(err, impl.ErrQuestLimit) {
		t.Fatalf("third active quest = %v want ErrQuestLimit", err)
	}
	if err := q.Abandon("alice", "qa"); err != nil {
		t.Fatal(err)
	}
	if got := q.ActiveCount("alice"); got != 1 {
		t.Fatalf("ActiveCount after abandon=%d want 1", got)
	}
	if _, err := q.Begin("alice", "qc"); err != nil {
		t.Fatalf("Begin qc after freeing slot: %v", err)
	}
	if got := q.ActiveCount("alice"); got != 2 {
		t.Fatalf("ActiveCount after new begin=%d want 2", got)
	}
	if _, err := q.Begin("alice", "qa"); !errors.Is(err, impl.ErrQuestExists) {
		t.Fatalf("re-Begin abandoned qa before compact = %v want ErrQuestExists", err)
	}
	cr, err := q.CompactPlayer("alice")
	if err != nil {
		t.Fatal(err)
	}
	if cr.EntriesBefore != 3 || cr.Dropped != 1 || cr.EntriesAfter != 2 || cr.RecordsDropped != 1 {
		t.Fatalf("CompactPlayer=%+v want only qa removed with its begin record", cr)
	}
	// qb and qc now occupy both active slots; release qc before restarting qa.
	if err := q.Abandon("alice", "qc"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Begin("alice", "qa"); err != nil {
		t.Fatalf("re-Begin qa after CompactPlayer: %v", err)
	}
	if got := q.PlayerProgress("alice"); len(got) != 3 ||
		got[0].QuestID != "qa" || got[1].QuestID != "qb" || got[2].QuestID != "qc" {
		t.Fatalf("PlayerProgress after restart=%+v want qa(new),qb(active),qc(abandoned) ordered", got)
	}
}

// The fifth symptom: interleaved per-quest records and bounded checkpoint /
// reconcile passes must never skip a live quest or desync its next advance.
func TestPromptRegressionInterleavedProgressSurvivesBoundedPasses(t *testing.T) {
	cfg := impl.QuestConfig{
		MaxPlayers:       4,
		MaxActiveQuests:  4,
		MaxSteps:         100,
		ProgressBudget:   2,
		CheckpointBudget: 2,
	}
	q := impl.NewQuestCheckpointCompactor(cfg)
	mustDefinePrompt(t, q, "qa", 6, 10)
	mustDefinePrompt(t, q, "qb", 3, 20)
	const player = "alice"

	begin := func(quest string) impl.QuestProgress {
		t.Helper()
		pr, err := q.Begin(player, quest)
		if err != nil {
			t.Fatalf("Begin(%s): %v", quest, err)
		}
		return pr
	}
	advance := func(quest string, steps int) impl.QuestProgress {
		t.Helper()
		pr, err := q.Advance(player, quest, steps)
		if err != nil {
			t.Fatalf("Advance(%s,%d): %v", quest, steps, err)
		}
		return pr
	}

	begin("qa")      // revision 1, record 1
	begin("qb")      // revision 2, record 2
	advance("qa", 1) // revision 3, qa progress 1, record 3
	advance("qb", 1) // revision 4, qb progress 1, record 4
	advance("qa", 1) // revision 5, qa progress 2, record 5

	cp, err := q.Checkpoint(player)
	if err != nil {
		t.Fatal(err)
	}
	if cp.Folded != 2 || cp.Retained != 3 || cp.Checkpoints != 1 || cp.Generation != 2 {
		t.Fatalf("Checkpoint=%+v want Folded2 Retained3 Checkpoints1 Gen2", cp)
	}

	advance("qb", 1)            // revision 6, qb progress 2, record 6
	readyQB := advance("qb", 1) // revision 7, qb progress 3 ready, record 7
	if readyQB.State != impl.QuestReady || readyQB.Progress != 3 || readyQB.Revision != 7 {
		t.Fatalf("qb final advance=%+v want ready progress3 revision7", readyQB)
	}

	rounds := 0
	for q.Uncheckpointed() > 0 {
		rep, err := q.Reconcile(0)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Examined > cfg.ProgressBudget {
			t.Fatalf("Reconcile examined %d exceeds %d", rep.Examined, cfg.ProgressBudget)
		}
		if rep.Examined == 0 {
			t.Fatal("Reconcile stalled")
		}
		rounds++
	}
	if rounds != 3 {
		t.Fatalf("Reconcile rounds=%d want 3 for 5 remaining records at budget 2", rounds)
	}

	qa, ok := q.Lookup(player, "qa")
	if !ok || qa.Progress != 2 || qa.State != impl.QuestActive || qa.Revision != 5 {
		t.Fatalf("qa after passes=%+v/%v want active progress2 revision5", qa, ok)
	}
	qb, ok := q.Lookup(player, "qb")
	if !ok || qb.Progress != 3 || qb.State != impl.QuestReady || qb.Revision != 7 {
		t.Fatalf("qb after passes=%+v/%v want ready progress3 revision7", qb, ok)
	}
	entries := q.PlayerProgress(player)
	if len(entries) != 2 || entries[0].QuestID != "qa" || entries[1].QuestID != "qb" {
		t.Fatalf("PlayerProgress=%+v want [qa qb]", entries)
	}

	// The live qa was never skipped: its next advance continues from 2 and
	// caps at the target 6, moving it to ready.
	readyQA := advance("qa", 4)
	if readyQA.Progress != 6 || readyQA.State != impl.QuestReady || readyQA.Revision != 8 {
		t.Fatalf("qa next advance=%+v want capped ready progress6 revision8", readyQA)
	}
	receiptQA, err := q.Claim(player, "qa")
	if err != nil || receiptQA.Amount != 10 || receiptQA.Revision != 9 {
		t.Fatalf("Claim qa=%+v err=%v want 10 at revision9", receiptQA, err)
	}
	receiptQB, err := q.Claim(player, "qb")
	if err != nil || receiptQB.Amount != 20 || receiptQB.Revision != 10 {
		t.Fatalf("Claim qb=%+v err=%v want 20 at revision10", receiptQB, err)
	}
	if st := q.Stats(); st.Claims != 2 || st.Rewards != 30 {
		t.Fatalf("claims ledger=%+v want Claims2 Rewards30", st)
	}

	cr, err := q.Compact()
	if err != nil {
		t.Fatal(err)
	}
	// The final advance that moved qa to ready still had one pending record;
	// compaction drops it together with the two claimed entries.
	if cr.Dropped != 2 || cr.EntriesAfter != 0 || cr.RecordsDropped != 1 {
		t.Fatalf("Compact=%+v want both claimed entries and qa's trailing record removed", cr)
	}
	if got := q.Uncheckpointed(); got != 0 {
		t.Fatalf("Uncheckpointed after Compact=%d want 0", got)
	}
	fresh := begin("qa")
	if fresh.Progress != 0 || fresh.State != impl.QuestActive || fresh.Revision != 11 {
		t.Fatalf("re-Begin qa after compact=%+v want active progress0 revision11", fresh)
	}
}

// CompactPlayer must drop only the terminal quest's interleaved records and
// preserve the live quest's journal tail, order and next advance.
func TestPromptRegressionCompactPlayerKeepsLiveJournal(t *testing.T) {
	q := impl.NewQuestCheckpointCompactor(promptCfg())
	mustDefinePrompt(t, q, "qa", 2, 10)
	mustDefinePrompt(t, q, "qb", 5, 20)
	const player = "bob"
	if _, err := q.Begin(player, "qa"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Begin(player, "qb"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Advance(player, "qa", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Claim(player, "qa"); err != nil {
		t.Fatal(err)
	}
	if got := q.Uncheckpointed(); got != 3 {
		t.Fatalf("pending before CompactPlayer=%d want 3", got)
	}
	cr, err := q.CompactPlayer(player)
	if err != nil {
		t.Fatal(err)
	}
	if cr.EntriesBefore != 2 || cr.EntriesAfter != 1 || cr.Dropped != 1 || cr.RecordsDropped != 2 {
		t.Fatalf("CompactPlayer=%+v want before2 after1 dropped1 records2", cr)
	}
	if got := q.Uncheckpointed(); got != 1 {
		t.Fatalf("pending after CompactPlayer=%d want only qb begin record", got)
	}
	pr, err := q.Advance(player, "qb", 2)
	if err != nil || pr.Progress != 2 || pr.State != impl.QuestActive {
		t.Fatalf("Advance qb after compact=%+v err=%v want active progress2", pr, err)
	}
	if got := q.ActiveCount(player); got != 1 {
		t.Fatalf("ActiveCount=%d want 1", got)
	}
	if entries := q.PlayerProgress(player); len(entries) != 1 || entries[0].QuestID != "qb" {
		t.Fatalf("PlayerProgress=%+v want only qb", entries)
	}
	if _, err := q.Advance(player, "qb", 3); err != nil {
		t.Fatal(err)
	}
	rc, err := q.Claim(player, "qb")
	if err != nil || rc.Amount != 20 {
		t.Fatalf("Claim qb=%+v err=%v want reward20", rc, err)
	}
}

// Rejections must not touch the authoritative progress or append records.
func TestPromptRegressionRejectionsLeaveProgressUntouched(t *testing.T) {
	q := impl.NewQuestCheckpointCompactor(promptCfg())
	mustDefinePrompt(t, q, "qa", 3, 10)
	const player = "alice"
	if _, err := q.Begin(player, "qa"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Advance(player, "qa", 1); err != nil {
		t.Fatal(err)
	}
	before, ok := q.Lookup(player, "qa")
	if !ok {
		t.Fatal("Lookup missing")
	}

	if _, err := q.Claim(player, "qa"); !errors.Is(err, impl.ErrQuestState) {
		t.Fatalf("claim before ready=%v want ErrQuestState", err)
	}
	if _, err := q.Claim(player, "missing-quest"); !errors.Is(err, impl.ErrQuestMissing) {
		t.Fatalf("claim unknown quest=%v want ErrQuestMissing", err)
	}
	if _, err := q.Claim("ghost", "qa"); !errors.Is(err, impl.ErrQuestMissing) {
		t.Fatalf("claim unknown player=%v want ErrQuestMissing", err)
	}
	if _, err := q.Advance(player, "qa", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("advance zero=%v want ErrInvalidArgument", err)
	}

	after, ok := q.Lookup(player, "qa")
	if !ok || after != before {
		t.Fatalf("progress changed after rejections: before=%+v after=%+v ok=%v", before, after, ok)
	}
	if got := q.Uncheckpointed(); got != 2 {
		t.Fatalf("Uncheckpointed=%d want 2 (begin + one accepted advance)", got)
	}
	if st := q.Stats(); st.Rejected != 4 {
		t.Fatalf("Rejected=%d want 4", st.Rejected)
	}

	if _, err := q.Advance(player, "qa", 2); err != nil {
		t.Fatal(err)
	}
	rc, err := q.Claim(player, "qa")
	if err != nil || rc.Amount != 10 || rc.Revision != 4 {
		t.Fatalf("final Claim=%+v err=%v want amount10 revision4", rc, err)
	}
	if st := q.Stats(); st.Claims != 1 || st.Rewards != 10 {
		t.Fatalf("stats=%+v want one claim paid 10", st)
	}
}

// Each bounded pass may settle at most the configured record count even when
// a player holds far more records.
func TestPromptRegressionSingleRoundBudgetCap(t *testing.T) {
	cfg := impl.QuestConfig{
		MaxPlayers:       2,
		MaxActiveQuests:  4,
		MaxSteps:         100,
		ProgressBudget:   32,
		CheckpointBudget: 32,
	}
	q := impl.NewQuestCheckpointCompactor(cfg)
	mustDefinePrompt(t, q, "q", 100, 1)
	if _, err := q.Begin("alice", "q"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 39; i++ {
		if _, err := q.Advance("alice", "q", 1); err != nil {
			t.Fatal(err)
		}
	}
	if got := q.Uncheckpointed(); got != 40 {
		t.Fatalf("Uncheckpointed=%d want 40", got)
	}
	cr, err := q.Checkpoint("alice")
	if err != nil {
		t.Fatal(err)
	}
	if cr.Folded != 32 || cr.Retained != 8 || cr.Checkpoints != 1 {
		t.Fatalf("Checkpoint=%+v want Folded32 Retained8 Checkpoints1", cr)
	}
	rep, err := q.Reconcile(0)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Examined != 8 || rep.Folded != 8 || rep.BudgetLeft != 24 {
		t.Fatalf("Reconcile=%+v want examined8 folded8 budgetLeft24", rep)
	}
}

// The Snapshot payload cache is only a latency optimization: every mutation
// (including rejected calls that bump the rejection counter) must make the
// next snapshot observable through Restore.
func TestPromptRegressionSnapshotCacheAlwaysFresh(t *testing.T) {
	cfg := promptCfg()
	q := impl.NewQuestCheckpointCompactor(cfg)
	mustDefinePrompt(t, q, "qa", 2, 10)

	first, err := q.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	again, err := q.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, again) {
		t.Fatal("two snapshots without mutations differ")
	}

	if _, err := q.Claim("nobody", "qa"); !errors.Is(err, impl.ErrQuestMissing) {
		t.Fatalf("rejected claim setup=%v want ErrQuestMissing", err)
	}
	afterReject, err := q.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(again, afterReject) {
		t.Fatal("snapshot after a rejected call did not change (Rejected counter)")
	}
	q2 := impl.NewQuestCheckpointCompactor(cfg)
	if err := q2.Restore(afterReject); err != nil {
		t.Fatalf("Restore after-reject snapshot: %v", err)
	}
	if st := q2.Stats(); st.Rejected != 1 {
		t.Fatalf("restored Rejected=%d want 1", st.Rejected)
	}

	if _, err := q.Begin("alice", "qa"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Advance("alice", "qa", 2); err != nil {
		t.Fatal(err)
	}
	fresh, err := q.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	q3 := impl.NewQuestCheckpointCompactor(cfg)
	if err := q3.Restore(fresh); err != nil {
		t.Fatalf("Restore fresh snapshot: %v", err)
	}
	pr, ok := q3.Lookup("alice", "qa")
	if !ok || pr.State != impl.QuestReady || pr.Progress != 2 || pr.Revision != 2 {
		t.Fatalf("restored quest=%+v ok=%v want ready progress2 revision2", pr, ok)
	}
	rc, err := q3.Claim("alice", "qa")
	if err != nil || rc.Amount != 10 || rc.Revision != 3 {
		t.Fatalf("claim on restored=%+v err=%v want 10 revision3", rc, err)
	}
	if _, err := q3.Claim("alice", "qa"); !errors.Is(err, impl.ErrQuestState) {
		t.Fatalf("repeat claim on restored=%v want ErrQuestState", err)
	}
	if st := q3.Stats(); st.Claims != 1 || st.Rewards != 10 {
		t.Fatalf("restored ledger=%+v want Claims1 Rewards10", st)
	}

	if err := q.Configure(cfg); err != nil {
		t.Fatal(err)
	}
	postConfigure, err := q.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	q4 := impl.NewQuestCheckpointCompactor(cfg)
	if err := q4.Restore(postConfigure); err != nil {
		t.Fatalf("Restore post-configure snapshot: %v", err)
	}
	if got, want := q4.Uncheckpointed(), q.Uncheckpointed(); got != want {
		t.Fatalf("post-configure restored pending=%d want %d", got, want)
	}
}

// Concurrent Snapshot callers share the immutable cached payload while
// writers invalidate and rebuild it; every observed payload must restore.
func TestPromptRegressionConcurrentSnapshotCache(t *testing.T) {
	cfg := wideCfg()
	q := impl.NewQuestCheckpointCompactor(cfg)
	mustDefinePrompt(t, q, "q", 1000, 1)
	if _, err := q.Begin("seed", "q"); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				data, err := q.Snapshot()
				if err != nil {
					t.Errorf("Snapshot: %v", err)
					return
				}
				if len(data) < 9 {
					t.Errorf("Snapshot returned %d bytes", len(data))
					return
				}
				restored := impl.NewQuestCheckpointCompactor(cfg)
				if err := restored.Restore(data); err != nil {
					t.Errorf("Restore concurrent snapshot: %v", err)
					return
				}
			}
		}()
	}
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 120; i++ {
				player := fmt.Sprintf("worker-%d-player-%d", worker, i)
				if _, err := q.Begin(player, "q"); err != nil {
					t.Errorf("Begin(%s): %v", player, err)
					return
				}
			}
		}(w)
	}
	wg.Wait()
	if got := q.Stats().Players; got != 4*120+1 {
		t.Fatalf("Players=%d want 481", got)
	}
}
