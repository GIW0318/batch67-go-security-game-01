package task

import (
	"encoding/json"
	"errors"
	"math"
	"math/rand"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-game-other-01"
)

func stressConfig() impl.DropConfig {
	return impl.DropConfig{
		MaxIntervalMinutes: 3,
		ThresholdMinutes:   12,
		ClaimWindowMinutes: 5,
		RewardTiers:        5,
		RewardPool:         100,
	}
}

func TestStressSampledHeartbeatDedupAndTruncation(t *testing.T) {
	l := newLedger(stressConfig())
	first := mustHeartbeat(t, l, heartbeat("p1", "s1", 1, 0))
	if first.Minutes != 0 || first.Watermark != 1 {
		t.Fatalf("first heartbeat = %+v, want zero minutes at watermark 1", first)
	}

	rng := rand.New(rand.NewSource(74364))
	expectedMinutes := 0
	lastMinute := 0
	const acceptedReports = 200
	const duplicateReports = 3

	for seq := 2; seq <= acceptedReports; seq++ {
		for i := 0; i < duplicateReports; i++ {
			staleSeq := 1 + rng.Intn(seq-1)
			staleMinute := rng.Intn(lastMinute + 8)
			before := l.Minutes("p1")
			state := mustHeartbeat(t, l, heartbeat("p1", "s1", staleSeq, staleMinute))
			if got := l.Minutes("p1"); got != before || state.Minutes != before {
				t.Fatalf("stale heartbeat seq=%d minute=%d changed minutes %d -> %d", staleSeq, staleMinute, before, got)
			}
			if state.Watermark != seq-1 {
				t.Fatalf("stale heartbeat seq=%d moved watermark to %d, want %d", staleSeq, state.Watermark, seq-1)
			}
		}

		delta := rng.Intn(9)
		nextMinute := lastMinute + delta
		credit := delta
		if credit > stressConfig().MaxIntervalMinutes {
			credit = stressConfig().MaxIntervalMinutes
		}
		expectedMinutes += credit
		state := mustHeartbeat(t, l, heartbeat("p1", "s1", seq, nextMinute))
		if state.Minutes != expectedMinutes || state.Watermark != seq {
			t.Fatalf("accepted seq=%d minute=%d state=%+v, want minutes=%d watermark=%d", seq, nextMinute, state, expectedMinutes, seq)
		}
		lastMinute = nextMinute
	}

	stats := l.Stats()
	if stats.Accepted != acceptedReports || stats.Ignored != duplicateReports*(acceptedReports-1) {
		t.Fatalf("stats = %+v, want accepted=%d ignored=%d", stats, acceptedReports, duplicateReports*(acceptedReports-1))
	}
}

func TestStressOutOfOrderDoesNotAdvanceWatermark(t *testing.T) {
	l := newLedger(stressConfig())
	mustHeartbeat(t, l, heartbeat("p1", "s1", 1, 0))
	mustHeartbeat(t, l, heartbeat("p1", "s1", 2, 3))

	state := mustHeartbeat(t, l, heartbeat("p1", "s1", 5, 1))
	if state.Minutes != 3 || state.Watermark != 2 {
		t.Fatalf("future-seq stale-minute state = %+v, want minutes=3 watermark=2", state)
	}
	state = mustHeartbeat(t, l, heartbeat("p1", "s1", 2, 4))
	if state.Minutes != 3 || state.Watermark != 2 {
		t.Fatalf("duplicate-seq state = %+v, want unchanged minutes and watermark", state)
	}
	state = mustHeartbeat(t, l, heartbeat("p1", "s1", 5, 4))
	if state.Minutes != 4 || state.Watermark != 5 {
		t.Fatalf("corrected seq=5 state = %+v, want minutes=4 watermark=5", state)
	}
	state = mustHeartbeat(t, l, heartbeat("p1", "s1", 6, 4))
	if state.Minutes != 4 || state.Watermark != 6 {
		t.Fatalf("same-minute state = %+v, want minutes=4 watermark=6", state)
	}
}

func TestStressConcurrentUnlockAndClaim(t *testing.T) {
	cfg := impl.DropConfig{
		MaxIntervalMinutes: 5,
		ThresholdMinutes:   10,
		ClaimWindowMinutes: 5,
		RewardTiers:        5,
		RewardPool:         13,
	}
	l := newLedger(cfg)

	const accounts = 80
	var wg sync.WaitGroup
	var wgErrMu sync.Mutex
	var wgErr error
	recordErr := func(err error) {
		if err == nil {
			return
		}
		wgErrMu.Lock()
		if wgErr == nil {
			wgErr = err
		}
		wgErrMu.Unlock()
	}

	for i := 0; i < accounts; i++ {
		account := "p" + strconv.Itoa(i)
		session := "s" + strconv.Itoa(i)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for seq, minute := range []int{0, 5, 10} {
				_, err := l.Heartbeat(heartbeat(account, session, seq+1, minute))
				recordErr(err)
			}
		}()
	}
	wg.Wait()
	if wgErr != nil {
		t.Fatalf("concurrent heartbeat failed: %v", wgErr)
	}

	unlocked := make([]string, 0, int(cfg.RewardPool))
	for i := 0; i < accounts; i++ {
		account := "p" + strconv.Itoa(i)
		if l.State(account).Unlocked {
			unlocked = append(unlocked, account)
		}
	}
	if len(unlocked) != cfg.RewardPool {
		t.Fatalf("unlocked accounts = %d, want pool size %d", len(unlocked), cfg.RewardPool)
	}
	if got := l.PoolLeft(); got != 0 {
		t.Fatalf("pool left = %d, want 0", got)
	}
	if stats := l.Stats(); stats.Accepted != accounts*3 || stats.Unlocks != cfg.RewardPool {
		t.Fatalf("stats after unlock = %+v, want accepted=%d unlocks=%d", stats, accounts*3, cfg.RewardPool)
	}
	if err := l.EndActivity(20); err != nil {
		t.Fatalf("EndActivity failed: %v", err)
	}

	type key struct {
		account string
		tier    int
	}
	var freshMu sync.Mutex
	fresh := make(map[key]int)
	rewardIDs := make(map[key]string)
	for _, account := range unlocked {
		account := account
		for tier := 1; tier <= cfg.RewardTiers; tier++ {
			tier := tier
			for repeat := 0; repeat < 8; repeat++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					result, err := l.Claim(account, tier, 25)
					if err != nil || !result.Granted {
						recordErr(errors.New("window claim failed: " + account + " tier " + strconv.Itoa(tier)))
						return
					}
					freshMu.Lock()
					if !result.AlreadyClaimed {
						fresh[key{account, tier}]++
					}
					rewardIDs[key{account, tier}] = result.RewardID
					freshMu.Unlock()
				}()
			}
		}
	}
	for i := 0; i < accounts; i++ {
		account := "p" + strconv.Itoa(i)
		if l.State(account).Unlocked {
			continue
		}
		result, err := l.Claim(account, 1, 25)
		if err == nil || result.Granted {
			t.Fatalf("non-pool account %s claim = %+v, err=%v, want ineligible", account, result, err)
		}
	}
	wg.Wait()
	if wgErr != nil {
		t.Fatalf("concurrent claim failed: %v", wgErr)
	}

	wantFresh := len(unlocked) * cfg.RewardTiers
	gotFresh := 0
	for _, count := range fresh {
		if count != 1 {
			t.Fatalf("tier was freshly granted %d times", count)
		}
		gotFresh += count
	}
	if gotFresh != wantFresh {
		t.Fatalf("fresh grants = %d, want %d", gotFresh, wantFresh)
	}
	for k, id := range rewardIDs {
		if id == "" {
			t.Fatalf("empty reward id for %+v", k)
		}
	}
	if stats := l.Stats(); stats.Claims != wantFresh || stats.Unlocks != cfg.RewardPool || stats.Expired != 0 {
		t.Fatalf("final stats = %+v, want claims=%d unlocks=%d expired=0", stats, wantFresh, cfg.RewardPool)
	}
	for _, account := range unlocked {
		if got := l.ClaimedTiers(account); !reflect.DeepEqual(got, []int{1, 2, 3, 4, 5}) {
			t.Fatalf("%s claimed tiers = %v", account, got)
		}
	}
}

func TestStressWindowBoundaryWithConcurrentLateCalls(t *testing.T) {
	cfg := impl.DropConfig{
		MaxIntervalMinutes: 5,
		ThresholdMinutes:   10,
		ClaimWindowMinutes: 5,
		RewardTiers:        3,
		RewardPool:         5,
	}
	l := newLedger(cfg)
	for i := 0; i < cfg.RewardPool; i++ {
		account := "w" + strconv.Itoa(i)
		session := "ws" + strconv.Itoa(i)
		mustHeartbeat(t, l, heartbeat(account, session, 1, 0))
		mustHeartbeat(t, l, heartbeat(account, session, 2, 5))
		mustHeartbeat(t, l, heartbeat(account, session, 3, 10))
	}
	if err := l.EndActivity(30); err != nil {
		t.Fatalf("EndActivity failed: %v", err)
	}

	const attempts = 32
	var wg sync.WaitGroup
	var lateGrants atomic.Int32
	var inWindowFailures atomic.Int32
	for i := 0; i < cfg.RewardPool; i++ {
		account := "w" + strconv.Itoa(i)
		for attempt := 0; attempt < attempts; attempt++ {
			wg.Add(2)
			go func() {
				defer wg.Done()
				result, err := l.Claim(account, 1, 35)
				if err != nil || !result.Granted {
					inWindowFailures.Add(1)
				}
			}()
			go func() {
				defer wg.Done()
				result, err := l.Claim(account, 2, 36)
				if err == nil || result.Granted {
					lateGrants.Add(1)
				}
			}()
		}
	}
	wg.Wait()
	if got := inWindowFailures.Load(); got != 0 {
		t.Fatalf("in-window claim failures = %d, want 0", got)
	}
	if got := lateGrants.Load(); got != 0 {
		t.Fatalf("late grants = %d, want 0", got)
	}
	if stats := l.Stats(); stats.Claims != cfg.RewardPool || stats.Expired != cfg.RewardPool {
		t.Fatalf("window stats = %+v, want claims=%d expired=%d", stats, cfg.RewardPool, cfg.RewardPool)
	}
}

func TestStressSnapshotRoundTripAndMalformedRejection(t *testing.T) {
	cfg := stressConfig()
	l := newLedger(cfg)
	for i := 0; i < 20; i++ {
		account := "r" + strconv.Itoa(i)
		session := "rs" + strconv.Itoa(i)
		mustHeartbeat(t, l, heartbeat(account, session, 1, 0))
		mustHeartbeat(t, l, heartbeat(account, session, 2, 3))
		mustHeartbeat(t, l, heartbeat(account, session, 3, 6))
		mustHeartbeat(t, l, heartbeat(account, session, 4, 9))
		mustHeartbeat(t, l, heartbeat(account, session, 5, 12))
	}
	if _, err := l.Claim("r0", 2, 13); err != nil {
		t.Fatalf("Claim failed: %v", err)
	}

	var snapshotMu sync.Mutex
	var validSnapshots int
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				data, err := l.Snapshot()
				if err != nil || !json.Valid(data) {
					t.Errorf("Snapshot failed: %v", err)
					return
				}
				snapshotMu.Lock()
				validSnapshots++
				snapshotMu.Unlock()
			}
		}()
	}
	wg.Wait()
	if validSnapshots != 8*50 {
		t.Fatalf("valid concurrent snapshots = %d, want %d", validSnapshots, 8*50)
	}

	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newLedger(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	restoredAgain, err := restored.Snapshot()
	if err != nil {
		t.Fatalf("restored Snapshot failed: %v", err)
	}
	if !reflect.DeepEqual(restoredAgain, data) {
		t.Fatalf("snapshot round trip changed state")
	}

	before := l.State("r0")
	for _, payload := range [][]byte{
		nil,
		[]byte("junk"),
		[]byte("null"),
		[]byte("{}"),
		append(append([]byte{}, data...), []byte("{}")...),
		append([]byte("{\"version\":1,"), data[1:]...),
	} {
		if err := l.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(%q) error = %v, want ErrBadSnapshot", payload, err)
		}
	}
	if after := l.State("r0"); !reflect.DeepEqual(after, before) {
		t.Fatalf("bad restore changed state %+v -> %+v", before, after)
	}

	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	doc["unknown"] = true
	malformed, _ := json.Marshal(doc)
	if err := l.Restore(malformed); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("unknown-field restore error = %v, want ErrBadSnapshot", err)
	}
}

func TestStressHugeLogicalValues(t *testing.T) {
	cfg := impl.DropConfig{
		MaxIntervalMinutes: 5,
		ThresholdMinutes:   5,
		ClaimWindowMinutes: 5,
		RewardTiers:        2,
		RewardPool:         1,
	}
	l := newLedger(cfg)
	mustHeartbeat(t, l, heartbeat("h1", "hs1", 1, 0))
	state := mustHeartbeat(t, l, heartbeat("h1", "hs1", 2, math.MaxInt))
	if state.Minutes != cfg.MaxIntervalMinutes || !state.Unlocked {
		t.Fatalf("huge interval state = %+v, want capped minutes and unlock", state)
	}
	if _, err := l.Claim("h1", 1, math.MaxInt); err != nil {
		t.Fatalf("huge-minute claim failed: %v", err)
	}
	if err := l.EndActivity(math.MaxInt); err != nil {
		t.Fatalf("EndActivity(MaxInt) failed: %v", err)
	}
	if _, err := l.Claim("h1", 2, math.MaxInt); err != nil {
		t.Fatalf("claim on clamped deadline failed: %v", err)
	}

	bad := newLedger(cfg)
	mustHeartbeat(t, bad, heartbeat("h2", "hs2", 1, 10))
	if err := bad.EndActivity(9); !errors.Is(err, impl.ErrBadActivityEnd) {
		t.Fatalf("early EndActivity error = %v, want ErrBadActivityEnd", err)
	}
	if _, err := bad.Claim("h2", 1, math.MaxInt); !errors.Is(err, impl.ErrNotEligible) {
		t.Fatalf("unlocked=false claim error = %v, want ErrNotEligible", err)
	}
}

func TestStressBoundaryQueriesAndEnding(t *testing.T) {
	cfg := stressConfig()
	l := newLedger(cfg)
	if got := l.Minutes("ghost"); got != 0 {
		t.Fatalf("unknown minutes = %d, want 0", got)
	}
	if l.Eligible("ghost", 0) {
		t.Fatal("unknown account became eligible")
	}
	if err := l.EndActivity(-1); !errors.Is(err, impl.ErrBadActivityEnd) {
		t.Fatalf("negative EndActivity error = %v, want ErrBadActivityEnd", err)
	}

	for i := 0; i < 4; i++ {
		account := "b" + strconv.Itoa(i)
		session := "bs" + strconv.Itoa(i)
		mustHeartbeat(t, l, heartbeat(account, session, 1, 0))
		mustHeartbeat(t, l, heartbeat(account, session, 2, 3))
		mustHeartbeat(t, l, heartbeat(account, session, 3, 6))
		mustHeartbeat(t, l, heartbeat(account, session, 4, 9))
		mustHeartbeat(t, l, heartbeat(account, session, 5, 12))
	}
	if _, err := l.Claim("b0", 1, -1); !errors.Is(err, impl.ErrNotEligible) {
		t.Fatalf("negative claim error = %v, want ErrNotEligible", err)
	}
	tiers := l.ClaimedTiers("b0")
	if tiers != nil {
		t.Fatalf("unexpected claimed tiers before grant: %v", tiers)
	}
	if _, err := l.Claim("b0", 2, 13); err != nil {
		t.Fatalf("claim failed: %v", err)
	}
	tiers = l.ClaimedTiers("b0")
	tiers[0] = 99
	state := l.State("b0")
	if !reflect.DeepEqual(state.ClaimedTiers, []int{2}) || !reflect.DeepEqual(l.ClaimedTiers("b0"), []int{2}) {
		t.Fatalf("claim slices escaped internal state: state=%v fetched=%v", state.ClaimedTiers, l.ClaimedTiers("b0"))
	}

	if err := l.EndActivity(20); err != nil {
		t.Fatalf("EndActivity failed: %v", err)
	}
	before := l.Minutes("b1")
	statsBefore := l.Stats()
	state, err := l.Heartbeat(heartbeat("b1", "bs1", 6, 25))
	if !errors.Is(err, impl.ErrActivityEnded) || state.Minutes != before {
		t.Fatalf("post-end heartbeat state=%+v err=%v, want unchanged minutes and ErrActivityEnded", state, err)
	}
	if got := l.Stats(); got != statsBefore {
		t.Fatalf("post-end rejection changed stats %+v -> %+v", statsBefore, got)
	}

	badCfg := cfg
	badCfg.MaxIntervalMinutes = 0
	if _, err := newLedger(badCfg).Snapshot(); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("invalid-config Snapshot error = %v, want ErrInvalidConfig", err)
	}
	if _, err := l.Claim("b0", 3, 25); err != nil {
		t.Fatalf("claim at inclusive deadline failed: %v", err)
	}
}

func TestStressSnapshotTamperingIsAtomic(t *testing.T) {
	cfg := impl.DropConfig{
		MaxIntervalMinutes: 5,
		ThresholdMinutes:   10,
		ClaimWindowMinutes: 5,
		RewardTiers:        3,
		RewardPool:         2,
	}
	l := newLedger(cfg)
	mustHeartbeat(t, l, heartbeat("t1", "ts1", 1, 0))
	mustHeartbeat(t, l, heartbeat("t1", "ts1", 2, 5))
	mustHeartbeat(t, l, heartbeat("t1", "ts1", 3, 10))
	if _, err := l.Claim("t1", 1, 11); err != nil {
		t.Fatalf("claim failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("snapshot failed: %v", err)
	}
	before := l.State("t1")
	beforePool := l.PoolLeft()
	beforeStats := l.Stats()

	var base map[string]any
	if err := json.Unmarshal(data, &base); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	clone := func() map[string]any {
		raw, _ := json.Marshal(base)
		var doc map[string]any
		_ = json.Unmarshal(raw, &doc)
		return doc
	}

	mutations := []func(map[string]any){
		func(doc map[string]any) { doc["version"] = float64(2) },
		func(doc map[string]any) { doc["activity"] = "other" },
		func(doc map[string]any) { doc["pool_left"] = float64(0) },
		func(doc map[string]any) {
			stats := doc["stats"].(map[string]any)
			stats["expired"] = float64(1)
		},
		func(doc map[string]any) {
			accounts := doc["accounts"].([]any)
			account := accounts[0].(map[string]any)
			claims := account["claims"].([]any)
			claim := claims[0].(map[string]any)
			claim["tier"] = float64(0)
		},
		func(doc map[string]any) {
			accounts := doc["accounts"].([]any)
			account := accounts[0].(map[string]any)
			claims := account["claims"].([]any)
			claim := claims[0].(map[string]any)
			claim["reward_id"] = "forged"
		},
		func(doc map[string]any) {
			accounts := doc["accounts"].([]any)
			doc["accounts"] = append(accounts, accounts[0])
		},
	}
	for i, mutate := range mutations {
		doc := clone()
		mutate(doc)
		payload, err := json.Marshal(doc)
		if err != nil {
			t.Fatalf("marshal mutation %d: %v", i, err)
		}
		if err := l.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("mutation %d restore error = %v, want ErrBadSnapshot", i, err)
		}
	}
	if got := l.State("t1"); !reflect.DeepEqual(got, before) {
		t.Fatalf("tampered restore changed state: %+v -> %+v", before, got)
	}
	if l.PoolLeft() != beforePool || l.Stats() != beforeStats {
		t.Fatalf("tampered restore changed pool/stats")
	}
}
