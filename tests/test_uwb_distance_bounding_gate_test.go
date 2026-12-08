package task

import (
	"errors"
	"math"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-other-01"
)

func baseDistanceConfig() impl.DistanceConfig {
	return impl.DistanceConfig{
		SpeedOfLightMperNS: 0.299792458,
		MaxDistanceM:       3,
		MinFlightNS:        1,
		DriftBudgetNS:      2,
		MaxFailures:        3,
		CooldownSeconds:    10,
		CooldownAttempts:   1,
		UnlockHoldSeconds:  2,
		MaxChallenges:      8,
		MaxOffsetNS:        100,
	}
}

func newUwbGate(cfg impl.DistanceConfig) *impl.UwbDistanceBoundingGate {
	return impl.NewUwbDistanceBoundingGate(cfg)
}

func mustRegisterKey(t *testing.T, g *impl.UwbDistanceBoundingGate, keyID string, offsetNS, driftNS float64) {
	t.Helper()
	if err := g.RegisterKey(keyID, offsetNS, driftNS); err != nil {
		t.Fatalf("RegisterKey(%q) failed: %v", keyID, err)
	}
}

func mustChallenge(t *testing.T, g *impl.UwbDistanceBoundingGate, door, keyID string) impl.RangeChallenge {
	t.Helper()
	challenge, err := g.BeginChallenge(door, keyID)
	if err != nil {
		t.Fatalf("BeginChallenge(%q, %q) failed: %v", door, keyID, err)
	}
	return challenge
}

func mustRespond(t *testing.T, g *impl.UwbDistanceBoundingGate, resp impl.RangeResponse) impl.RangeResult {
	t.Helper()
	result, err := g.SubmitResponse(resp)
	if err != nil {
		t.Fatalf("SubmitResponse(%+v) failed: %v", resp, err)
	}
	return result
}

func validResponse(challenge impl.RangeChallenge, replyAt int64) impl.RangeResponse {
	return impl.RangeResponse{
		ChallengeID:         challenge.ID,
		KeyID:               challenge.KeyID,
		Door:                challenge.Door,
		ReplyNS:             replyAt,
		ClaimedProcessingNS: 5,
		SignatureOK:         true,
	}
}

func nearlyMeters(a, b float64) bool {
	return math.Abs(a-b) <= 1e-6
}

func TestRegisterKeyValidation(t *testing.T) {
	g := newUwbGate(baseDistanceConfig())
	if err := g.RegisterKey("", 0, 0); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank key error = %v, want ErrInvalidRequest", err)
	}
	mustRegisterKey(t, g, "key-a", 0, 0)
	if err := g.RegisterKey("key-a", 0, 0); !errors.Is(err, impl.ErrKeyExists) {
		t.Fatalf("duplicate key error = %v, want ErrKeyExists", err)
	}
	state, ok := g.KeyState("key-a")
	if !ok {
		t.Fatal("registered key not found")
	}
	if state.OffsetNS != 0 || state.DriftNS != 0 || state.Failures != 0 {
		t.Fatalf("initial key state = %+v, want a clean calibration", state)
	}
	mustRegisterKey(t, g, "key-b", 1.5, 1)
	if state, ok := g.KeyState("key-b"); !ok || state.OffsetNS != 1.5 || state.DriftNS != 1 {
		t.Fatalf("second key state = %+v, want the registered calibration", state)
	}
}

func TestBeginChallengeValidationAndBudget(t *testing.T) {
	cfg := baseDistanceConfig()
	cfg.MaxChallenges = 3
	g := newUwbGate(cfg)
	mustRegisterKey(t, g, "key-a", 0, 0)
	if _, err := g.BeginChallenge("", "key-a"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank door error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.BeginChallenge("door-1", "ghost"); !errors.Is(err, impl.ErrKeyNotFound) {
		t.Fatalf("unknown key error = %v, want ErrKeyNotFound", err)
	}
	for i := 0; i < 3; i++ {
		mustChallenge(t, g, "door-1", "key-a")
	}
	if _, err := g.BeginChallenge("door-1", "key-a"); !errors.Is(err, impl.ErrChallengeBudget) {
		t.Fatalf("challenge over budget error = %v, want ErrChallengeBudget", err)
	}
}

func TestLargeProcessingDelayStillUnlocks(t *testing.T) {
	g := newUwbGate(baseDistanceConfig())
	g.SetNow(1000)
	mustRegisterKey(t, g, "key-a", 0, 0)
	challenge := mustChallenge(t, g, "door-1", "key-a")
	resp := impl.RangeResponse{
		ChallengeID:         challenge.ID,
		KeyID:               challenge.KeyID,
		Door:                challenge.Door,
		ReplyNS:             1400,
		ClaimedProcessingNS: 395,
		SignatureOK:         true,
	}
	result := mustRespond(t, g, resp)
	if !result.Allowed {
		t.Fatalf("large processing delay result = %+v, want unlocked after subtracting the declared delay", result)
	}
	if result.FlightNS != 5 || !nearlyMeters(result.DistanceM, 5*0.299792458) {
		t.Fatalf("flight/distance = %d/%v, want 5ns and about 1.5m", result.FlightNS, result.DistanceM)
	}
	if _, ok := g.UnlockRecordFor("door-1"); !ok {
		t.Fatal("door not unlocked")
	}
}

func TestRelayedRoundTripRejected(t *testing.T) {
	g := newUwbGate(baseDistanceConfig())
	g.SetNow(1000)
	mustRegisterKey(t, g, "key-a", 0, 0)
	challenge := mustChallenge(t, g, "door-1", "key-a")
	result := mustRespond(t, g, validResponse(challenge, 1050))
	if result.Allowed || result.Reason != "too-far" {
		t.Fatalf("relayed result = %+v, want rejected as too far", result)
	}
	state, ok := g.KeyState("key-a")
	if !ok || state.Failures != 1 {
		t.Fatalf("key state after relay = %+v, want one failure", state)
	}
	if stats := g.Stats(); stats.Denied != 1 {
		t.Fatalf("denied = %d, want 1", stats.Denied)
	}
}

func TestBadSignatureAndUnknownChallenge(t *testing.T) {
	g := newUwbGate(baseDistanceConfig())
	g.SetNow(1000)
	mustRegisterKey(t, g, "key-a", 0, 0)
	challenge := mustChallenge(t, g, "door-1", "key-a")
	resp := validResponse(challenge, 1010)
	resp.SignatureOK = false
	result := mustRespond(t, g, resp)
	if result.Allowed || result.Reason != "signature" {
		t.Fatalf("bad signature result = %+v, want rejected by the signature", result)
	}
	if _, err := g.SubmitResponse(impl.RangeResponse{ChallengeID: "ghost", KeyID: "key-a", Door: "door-1"}); !errors.Is(err, impl.ErrChallengeNotFound) {
		t.Fatalf("unknown challenge error = %v, want ErrChallengeNotFound", err)
	}
}

func TestChallengeCannotBeReused(t *testing.T) {
	g := newUwbGate(baseDistanceConfig())
	g.SetNow(1000)
	mustRegisterKey(t, g, "key-a", 0, 0)
	challenge := mustChallenge(t, g, "door-1", "key-a")
	if result := mustRespond(t, g, validResponse(challenge, 1010)); !result.Allowed {
		t.Fatalf("first response result = %+v, want allowed", result)
	}
	if _, err := g.SubmitResponse(validResponse(challenge, 1011)); !errors.Is(err, impl.ErrChallengeUsed) {
		t.Fatalf("reused challenge error = %v, want ErrChallengeUsed", err)
	}
	if stats := g.Stats(); stats.Replays != 1 {
		t.Fatalf("replays = %d, want 1", stats.Replays)
	}
}

func TestDriftOverBudgetDemandsCalibration(t *testing.T) {
	cfg := baseDistanceConfig()
	cfg.DriftBudgetNS = 2
	g := newUwbGate(cfg)
	g.SetNow(1000)
	mustRegisterKey(t, g, "key-a", 0, 5)
	challenge := mustChallenge(t, g, "door-1", "key-a")
	result := mustRespond(t, g, validResponse(challenge, 1010))
	if result.Allowed || !result.CalibrationRequired || result.Reason != "calibration-drift" {
		t.Fatalf("drifted key result = %+v, want a calibration requirement without widening the range", result)
	}
	if err := g.CalibrateKey("key-a", 0); err != nil {
		t.Fatalf("CalibrateKey failed: %v", err)
	}
	challenge = mustChallenge(t, g, "door-1", "key-a")
	if result := mustRespond(t, g, validResponse(challenge, 1010)); !result.Allowed {
		t.Fatalf("result after calibration = %+v, want allowed", result)
	}
	if stats := g.Stats(); stats.Calibrations != 1 {
		t.Fatalf("calibrations = %d, want 1", stats.Calibrations)
	}
}

func TestFailuresTriggerCooldownWithOneAttempt(t *testing.T) {
	g := newUwbGate(baseDistanceConfig())
	g.SetNow(1000)
	mustRegisterKey(t, g, "key-a", 0, 0)
	fail := func() impl.RangeResult {
		challenge := mustChallenge(t, g, "door-1", "key-a")
		return mustRespond(t, g, validResponse(challenge, 1050))
	}
	for i := 0; i < 3; i++ {
		if result := fail(); result.Allowed {
			t.Fatalf("failure attempt %d allowed unexpectedly: %+v", i+1, result)
		}
	}
	state, ok := g.KeyState("key-a")
	if !ok || state.Failures != 3 || state.CooldownUntil != 1010 {
		t.Fatalf("key state after failures = %+v, want three failures and cooldown until 1010", state)
	}
	inside := fail()
	if inside.Cooldown != true {
		t.Fatalf("first attempt inside cooldown = %+v, want it evaluated once", inside)
	}
	blocked := fail()
	if blocked.Allowed || blocked.Reason != "cooldown" {
		t.Fatalf("second attempt inside cooldown = %+v, want rejected by the cooldown", blocked)
	}
	if stats := g.Stats(); stats.CooldownHits != 1 {
		t.Fatalf("cooldown hits = %d, want 1", stats.CooldownHits)
	}
}

func TestCooldownExpiryAllowsAgain(t *testing.T) {
	g := newUwbGate(baseDistanceConfig())
	g.SetNow(1000)
	mustRegisterKey(t, g, "key-a", 0, 0)
	for i := 0; i < 3; i++ {
		challenge := mustChallenge(t, g, "door-1", "key-a")
		mustRespond(t, g, validResponse(challenge, 1050))
	}
	g.SetNow(1011)
	challenge := mustChallenge(t, g, "door-1", "key-a")
	result := mustRespond(t, g, validResponse(challenge, 1021))
	if !result.Allowed {
		t.Fatalf("result after cooldown = %+v, want allowed", result)
	}
	state, ok := g.KeyState("key-a")
	if !ok || state.Failures != 0 || state.CooldownUntil != 0 {
		t.Fatalf("key state after recovery = %+v, want failures and cooldown cleared", state)
	}
}

func TestDoorLeaseBlocksSecondUnlock(t *testing.T) {
	g := newUwbGate(baseDistanceConfig())
	g.SetNow(1000)
	mustRegisterKey(t, g, "key-a", 0, 0)
	challenge := mustChallenge(t, g, "door-1", "key-a")
	if result := mustRespond(t, g, validResponse(challenge, 1010)); !result.Allowed {
		t.Fatalf("first unlock = %+v, want allowed", result)
	}
	g.SetNow(1001)
	challenge = mustChallenge(t, g, "door-1", "key-a")
	if _, err := g.SubmitResponse(validResponse(challenge, 1011)); !errors.Is(err, impl.ErrDoorBusy) {
		t.Fatalf("second unlock error = %v, want ErrDoorBusy", err)
	}
	g.SetNow(1003)
	challenge = mustChallenge(t, g, "door-1", "key-a")
	if result := mustRespond(t, g, validResponse(challenge, 1013)); !result.Allowed {
		t.Fatalf("unlock after lease = %+v, want allowed", result)
	}
}

func TestConcurrentResponsesUnlockOnce(t *testing.T) {
	g := newUwbGate(baseDistanceConfig())
	g.SetNow(1000)
	mustRegisterKey(t, g, "key-a", 0, 0)
	first := mustChallenge(t, g, "door-1", "key-a")
	second := mustChallenge(t, g, "door-1", "key-a")
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i, challenge := range []impl.RangeChallenge{first, second} {
		wg.Add(1)
		go func(slot int, ch impl.RangeChallenge) {
			defer wg.Done()
			_, errs[slot] = g.SubmitResponse(validResponse(ch, 1010))
		}(i, challenge)
	}
	wg.Wait()
	success := 0
	for i, err := range errs {
		switch {
		case err == nil:
			success++
		case errors.Is(err, impl.ErrDoorBusy):
		default:
			t.Fatalf("worker %d unexpected error: %v", i, err)
		}
	}
	if success != 1 {
		t.Fatalf("successful unlocks = %d, want exactly one", success)
	}
	if unlocks := g.Unlocks(); len(unlocks) != 1 {
		t.Fatalf("unlock records = %d, want 1", len(unlocks))
	}
}

func TestSnapshotRestoreKeepsFailureCount(t *testing.T) {
	g := newUwbGate(baseDistanceConfig())
	g.SetNow(1000)
	mustRegisterKey(t, g, "key-a", 0, 0)
	for i := 0; i < 2; i++ {
		challenge := mustChallenge(t, g, "door-1", "key-a")
		mustRespond(t, g, validResponse(challenge, 1050))
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newUwbGate(baseDistanceConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	restored.SetNow(1001)
	challenge := mustChallenge(t, restored, "door-1", "key-a")
	result := mustRespond(t, restored, validResponse(challenge, 1051))
	if result.Allowed || !result.Cooldown {
		t.Fatalf("third failure after restore = %+v, want the retained count to trigger cooldown", result)
	}
	state, ok := restored.KeyState("key-a")
	if !ok || state.Failures != 3 || state.CooldownUntil != 1011 {
		t.Fatalf("restored key state = %+v, want three failures and cooldown until 1011", state)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	g := newUwbGate(baseDistanceConfig())
	g.SetNow(1000)
	mustRegisterKey(t, g, "key-a", 0, 0)
	challenge := mustChallenge(t, g, "door-1", "key-a")
	mustRespond(t, g, validResponse(challenge, 1010))
	before := g.Unlocks()
	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage restore error = %v, want ErrBadSnapshot", err)
	}
	if len(g.Unlocks()) != len(before) {
		t.Fatal("unlock records changed after a rejected restore")
	}
	g.SetNow(1003)
	challenge = mustChallenge(t, g, "door-1", "key-a")
	if result := mustRespond(t, g, validResponse(challenge, 1013)); !result.Allowed {
		t.Fatalf("gate after rejected restore = %+v, want it to keep working", result)
	}
}

func TestCalibrationOffsetIsSubtracted(t *testing.T) {
	g := newUwbGate(baseDistanceConfig())
	g.SetNow(1000)
	mustRegisterKey(t, g, "key-a", 2, 0)
	challenge := mustChallenge(t, g, "door-1", "key-a")
	result := mustRespond(t, g, validResponse(challenge, 1012))
	if !result.Allowed {
		t.Fatalf("result with a positive offset = %+v, want allowed", result)
	}
	if result.FlightNS != 5 || !nearlyMeters(result.DistanceM, 5*0.299792458) {
		t.Fatalf("flight/distance = %d/%v, want the offset subtracted before the conversion", result.FlightNS, result.DistanceM)
	}
}

func TestStatsAndUnlockRecords(t *testing.T) {
	g := newUwbGate(baseDistanceConfig())
	g.SetNow(1000)
	mustRegisterKey(t, g, "key-a", 0, 0)
	mustRegisterKey(t, g, "key-b", 0, 0)
	challenge := mustChallenge(t, g, "door-1", "key-a")
	result := mustRespond(t, g, validResponse(challenge, 1010))
	if !result.Allowed || !nearlyMeters(result.DistanceM, 5*0.299792458) {
		t.Fatalf("unlock result = %+v, want an allowed measurement of about 1.5m", result)
	}
	record, ok := g.UnlockRecordFor("door-1")
	if !ok || record.KeyID != "key-a" || record.AtNS != 1000 || !nearlyMeters(record.DistanceM, result.DistanceM) {
		t.Fatalf("unlock record = %+v, want the decision paired with the distance", record)
	}
	badChallenge := mustChallenge(t, g, "door-2", "key-b")
	bad := validResponse(badChallenge, 1010)
	bad.SignatureOK = false
	mustRespond(t, g, bad)
	stats := g.Stats()
	if stats.Keys != 2 || stats.Challenges != 2 || stats.Ranges != 2 || stats.Unlocked != 1 || stats.Denied != 1 {
		t.Fatalf("stats = %+v, want two keys, two ranges, one unlock and one denial", stats)
	}
	state, ok := g.KeyState("key-b")
	if !ok || state.Ranges != 1 || state.Unlocks != 0 || state.Failures != 1 {
		t.Fatalf("key-b state = %+v, want one failed range", state)
	}
}
