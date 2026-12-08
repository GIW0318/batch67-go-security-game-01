package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-game-dev-15"
)

func acceptanceWarden(t *testing.T) *impl.FinisherSyncWarden {
	t.Helper()
	warden, err := impl.NewFinisherSyncWarden(impl.FinisherConfig{
		ThresholdPercent: 25,
		InterruptBudget:  100,
		MaxFrames:        30,
		CooldownFrames:   8,
		MaxSessions:      3,
	})
	if err != nil {
		t.Fatalf("new warden: %v", err)
	}
	return warden
}

func acceptanceRequest(id, attacker, target string, hp, maxHP int) impl.FinisherRequest {
	return impl.FinisherRequest{
		SessionID:   id,
		AttackerID:  attacker,
		TargetID:    target,
		TargetHP:    hp,
		TargetMaxHP: maxHP,
		TargetState: "finishable",
	}
}

func TestAcceptanceThresholdAndAtomicLocks(t *testing.T) {
	warden := acceptanceWarden(t)
	if _, _, err := warden.Begin(acceptanceRequest("edge", "a-edge", "t-edge", 25, 100)); !errors.Is(err, impl.ErrNotFinishable) {
		t.Fatalf("exact threshold should not finish: %v", err)
	}

	first, existing, err := warden.Begin(acceptanceRequest("first", "a1", "t1", 24, 100))
	if err != nil || existing {
		t.Fatalf("first begin: session=%+v existing=%v err=%v", first, existing, err)
	}
	reused, existing, err := warden.Begin(acceptanceRequest("second", "a2", "t1", 24, 100))
	if err != nil || !existing || reused.ID != "first" {
		t.Fatalf("same target should reuse: session=%+v existing=%v err=%v", reused, existing, err)
	}
	if _, _, err := warden.Begin(acceptanceRequest("third", "a1", "t2", 24, 100)); !errors.Is(err, impl.ErrCombatantLocked) {
		t.Fatalf("locked attacker should reject: %v", err)
	}
	if reusedAgain, existing, err := warden.Begin(acceptanceRequest("fourth", "a4", "t1", 24, 100)); err != nil || !existing || reusedAgain.ID != "first" {
		t.Fatalf("locked target should reuse its session: session=%+v existing=%v err=%v", reusedAgain, existing, err)
	}
	if _, _, err := warden.Begin(acceptanceRequest("fifth", "t1", "t2", 24, 100)); !errors.Is(err, impl.ErrCombatantLocked) {
		t.Fatalf("combatant used as attacker should reject: %v", err)
	}
	stats := warden.Stats()
	if stats.Begins != 1 || stats.Reused != 2 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestAcceptanceDamageAccountingInterruptsInSameCall(t *testing.T) {
	warden := acceptanceWarden(t)
	if _, _, err := warden.Begin(acceptanceRequest("f1", "a1", "t1", 20, 100)); err != nil {
		t.Fatalf("begin: %v", err)
	}

	for _, damage := range []int{7, 13, 30, 50} {
		session, err := warden.ExternalDamage("f1", damage)
		if err != nil {
			t.Fatalf("damage %d: %v", damage, err)
		}
		if session.State != "locked" || session.BudgetRemaining != 100-session.BudgetUsed {
			t.Fatalf("damage %d violated budget invariant: %+v", damage, session)
		}
	}
	session, ok := warden.Session("f1")
	if !ok {
		t.Fatal("session missing")
	}
	if session.State != "locked" || session.BudgetUsed != 100 || session.BudgetRemaining != 0 || session.ElapsedFrames != 0 {
		t.Fatalf("exact budget should remain locked at frame zero: %+v", session)
	}

	interrupted, err := warden.ExternalDamage("f1", 1)
	if err != nil {
		t.Fatalf("over-budget damage: %v", err)
	}
	if interrupted.State != "interrupted" || interrupted.BudgetUsed != 101 ||
		interrupted.BudgetRemaining != -1 || interrupted.ElapsedFrames != 0 {
		t.Fatalf("over-budget damage did not interrupt in the same call: %+v", interrupted)
	}
	if stats := warden.Stats(); stats.ExternalDamage != 101 || stats.Interrupted != 1 {
		t.Fatalf("damage was not fully counted: %+v", stats)
	}
	if again, damageErr := warden.ExternalDamage("f1", 1); damageErr == nil || again.BudgetUsed != 101 {
		t.Fatalf("closed session accepted damage: session=%+v err=%v", again, damageErr)
	}
}

func TestAcceptanceMaxFrameEndsExactly(t *testing.T) {
	warden := acceptanceWarden(t)
	if _, _, err := warden.Begin(acceptanceRequest("f1", "a1", "t1", 20, 100)); err != nil {
		t.Fatalf("begin: %v", err)
	}
	if events := warden.Advance(29); len(events) != 0 {
		t.Fatalf("interrupted before max frame: %+v", events)
	}
	events := warden.Advance(1)
	session, ok := warden.Session("f1")
	if !ok || session.State != "interrupted" || session.ElapsedFrames != 30 {
		t.Fatalf("max frame did not end session: %+v ok=%v", session, ok)
	}
	if len(events) != 1 || events[0].Frame != 30 || events[0].Kind != "interrupted" {
		t.Fatalf("unexpected max-frame events: %+v", events)
	}
}

func TestAcceptanceConcurrentDuplicateBeginIsIdempotent(t *testing.T) {
	warden := acceptanceWarden(t)
	const workers = 256
	type result struct {
		session  impl.FinisherSession
		existing bool
		err      error
	}
	results := make(chan result, workers)
	var start sync.WaitGroup
	start.Add(1)
	var done sync.WaitGroup
	done.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer done.Done()
			start.Wait()
			session, existing, err := warden.Begin(acceptanceRequest(
				"f"+string(rune('a'+i%26))+string(rune('a'+i/26)),
				"a"+string(rune('a'+i%26))+string(rune('a'+i/26)),
				"target",
				20,
				100,
			))
			results <- result{session: session, existing: existing, err: err}
		}(i)
	}
	start.Done()
	done.Wait()
	close(results)

	winnerID := ""
	newBegins := 0
	reused := 0
	for result := range results {
		if result.err != nil {
			t.Fatalf("concurrent begin: %v", result.err)
		}
		if result.existing {
			reused++
		} else {
			newBegins++
			winnerID = result.session.ID
		}
	}
	if newBegins != 1 || reused != workers-1 || winnerID == "" {
		t.Fatalf("new=%d reused=%d winner=%q", newBegins, reused, winnerID)
	}
	stats := warden.Stats()
	if stats.Begins != 1 || stats.Reused != workers-1 {
		t.Fatalf("unexpected concurrent stats: %+v", stats)
	}
	if len(warden.Advance(0)) != 0 {
		t.Fatal("unexpected zero-frame events")
	}
}

func TestAcceptanceConcurrentQueriesAndMutationsDoNotStall(t *testing.T) {
	warden := acceptanceWarden(t)
	if _, _, err := warden.Begin(acceptanceRequest("f1", "a1", "t1", 20, 100)); err != nil {
		t.Fatalf("begin: %v", err)
	}
	var done sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		done.Add(1)
		go func(worker int) {
			defer done.Done()
			for i := 0; i < 2000; i++ {
				switch (worker + i) % 6 {
				case 0:
					_, _, _ = warden.Begin(acceptanceRequest("f1", "a1", "t1", 20, 100))
				case 1:
					_, _ = warden.ExternalDamage("f1", 1)
				case 2:
					_, _ = warden.ControlInitiator("f1")
				case 3:
					_ = warden.Advance(1)
				case 4:
					_, _ = warden.Session("f1")
				case 5:
					_, _ = warden.Snapshot()
				}
			}
		}(worker)
	}
	completed := make(chan struct{})
	go func() {
		done.Wait()
		close(completed)
	}()
	select {
	case <-completed:
	case <-time.After(15 * time.Second):
		t.Fatal("concurrent mutation/query stalled")
	}
}

func TestAcceptanceSnapshotRestoreRoundTripAndLockRelease(t *testing.T) {
	warden := acceptanceWarden(t)
	if _, _, err := warden.Begin(acceptanceRequest("f1", "a1", "t1", 20, 100)); err != nil {
		t.Fatalf("begin f1: %v", err)
	}
	if _, err := warden.ExternalDamage("f1", 30); err != nil {
		t.Fatalf("damage f1: %v", err)
	}
	if result, err := warden.Complete("f1"); err != nil || !result.Completed {
		t.Fatalf("complete f1: result=%+v err=%v", result, err)
	}
	if _, _, err := warden.Begin(acceptanceRequest("f2", "a2", "t2", 20, 100)); err != nil {
		t.Fatalf("begin f2 after lock release: %v", err)
	}
	warden.Advance(5)
	if cooldown := warden.Cooldown("a1"); cooldown != 3 {
		t.Fatalf("cooldown after advance = %d, want 3", cooldown)
	}

	snapshot, err := warden.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	restored := acceptanceWarden(t)
	if err := restored.Restore(snapshot); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if cooldown := restored.Cooldown("a1"); cooldown != 3 {
		t.Fatalf("restored cooldown = %d, want 3", cooldown)
	}
	if stats := restored.Stats(); stats.Begins != 2 || stats.Completed != 1 ||
		stats.ExternalDamage != 30 || stats.Kills != 1 {
		t.Fatalf("restored stats: %+v", stats)
	}
	if session, ok := restored.Session("f2"); !ok || session.State != "locked" || session.ElapsedFrames != 5 {
		t.Fatalf("restored locked session: %+v ok=%v", session, ok)
	}
	roundTrip, err := restored.Snapshot()
	if err != nil {
		t.Fatalf("snapshot after restore: %v", err)
	}
	if !bytes.Equal(snapshot, roundTrip) {
		t.Fatalf("snapshot round trip changed state\nfirst: %s\nsecond: %s", snapshot, roundTrip)
	}
}

func TestAcceptanceSessionChurnCapacityAndLockRelease(t *testing.T) {
	warden := acceptanceWarden(t)
	const churn = 2000
	for i := 0; i < churn; i++ {
		id := "churn-" + string(rune('a'+i%26)) + "-" + string(rune('a'+i/26%26)) + "-" + string(rune('a'+i/(26*26)))
		session, existing, err := warden.Begin(acceptanceRequest(id, "a-"+id, "t-"+id, 20, 100))
		if err != nil || existing || session.State != "locked" {
			t.Fatalf("churn begin %d: session=%+v existing=%v err=%v", i, session, existing, err)
		}
		if _, err := warden.ExternalDamage(id, 101); err != nil {
			t.Fatalf("churn damage %d: %v", i, err)
		}
	}
	stats := warden.Stats()
	if stats.Begins != churn || stats.Interrupted != churn || stats.ExternalDamage != churn*101 {
		t.Fatalf("churn stats: %+v", stats)
	}

	for i := 0; i < 3; i++ {
		id := "cap-" + string(rune('a'+i))
		if _, _, err := warden.Begin(acceptanceRequest(id, "cap-a-"+id, "cap-t-"+id, 20, 100)); err != nil {
			t.Fatalf("capacity fill %d: %v", i, err)
		}
	}
	if _, _, err := warden.Begin(acceptanceRequest("overflow", "cap-a-overflow", "cap-t-overflow", 20, 100)); !errors.Is(err, impl.ErrSessionBudget) {
		t.Fatalf("capacity overflow returned %v", err)
	}
	if session, existing, err := warden.Begin(acceptanceRequest("cap-reuse", "cap-a-new", "cap-t-cap-a", 20, 100)); err != nil || !existing || session.ID != "cap-a" {
		t.Fatalf("capacity reuse: session=%+v existing=%v err=%v", session, existing, err)
	}
	if _, err := warden.ControlInitiator("cap-a"); err != nil {
		t.Fatalf("close capacity session: %v", err)
	}
	if _, _, err := warden.Begin(acceptanceRequest("after-free", "cap-a-after", "cap-t-after", 20, 100)); err != nil {
		t.Fatalf("capacity was not released: %v", err)
	}
}

func TestAcceptanceInvalidInputsAndBadSnapshotDoNotMutateState(t *testing.T) {
	warden := acceptanceWarden(t)
	for _, request := range []impl.FinisherRequest{
		{},
		acceptanceRequest("", "a1", "t1", 20, 100),
		acceptanceRequest("f1", "", "t1", 20, 100),
		acceptanceRequest("f1", "a1", "", 20, 100),
		acceptanceRequest("f1", "a1", "t1", -1, 100),
		acceptanceRequest("f1", "a1", "t1", 101, 100),
	} {
		if _, _, err := warden.Begin(request); !errors.Is(err, impl.ErrInvalidRequest) && !errors.Is(err, impl.ErrNotFinishable) {
			t.Fatalf("invalid request %+v returned %v", request, err)
		}
	}
	if stats := warden.Stats(); stats.Begins != 0 || stats.Reused != 0 {
		t.Fatalf("invalid requests changed stats: %+v", stats)
	}

	if _, _, err := warden.Begin(acceptanceRequest("f1", "a1", "t1", 20, 100)); err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := warden.ExternalDamage("f1", -1); !errors.Is(err, impl.ErrInvalidDamage) {
		t.Fatalf("negative damage returned %v", err)
	}
	session, _ := warden.Session("f1")
	if session.BudgetUsed != 0 || session.BudgetRemaining != 100 || session.State != "locked" {
		t.Fatalf("negative damage mutated state: %+v", session)
	}
	if _, err := warden.ControlInitiator("f1"); err != nil {
		t.Fatalf("control: %v", err)
	}
	if _, err := warden.ControlInitiator("f1"); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("repeat control returned %v", err)
	}
	if _, err := warden.ExternalDamage("f1", 1); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("damage after close returned %v", err)
	}
	if _, err := warden.Complete("f1"); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("complete after close returned %v", err)
	}

	good, err := warden.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	var broken map[string]any
	if err := json.Unmarshal(good, &broken); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	broken["locked"] = map[string]any{"ghost": "f1"}
	bad, err := json.Marshal(broken)
	if err != nil {
		t.Fatalf("encode broken snapshot: %v", err)
	}
	if err := warden.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("inconsistent snapshot returned %v", err)
	}
	if session, ok := warden.Session("f1"); !ok || session.State != "interrupted" {
		t.Fatalf("bad restore mutated state: %+v ok=%v", session, ok)
	}
}
