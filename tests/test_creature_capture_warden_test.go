package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-dev-17"
)

func defaultCaptureConfig() impl.CaptureConfig {
	return impl.CaptureConfig{
		WeakenPercent:    30,
		MaxShakes:        3,
		CompensationStep: 5,
		CompensationCap:  20,
		CooldownFrames:   4,
		StatusBonus:      5,
		RankGapBonus:     2,
	}
}

func mustRegisterCreature(t *testing.T, w *impl.CreatureCaptureWarden, id string, rank int) {
	t.Helper()
	if err := w.RegisterCreature(id, rank); err != nil {
		t.Fatalf("RegisterCreature(%q, %d) failed: %v", id, rank, err)
	}
}

func mustRegisterPlayer(t *testing.T, w *impl.CreatureCaptureWarden, id string, rank int) {
	t.Helper()
	if err := w.RegisterPlayer(id, rank); err != nil {
		t.Fatalf("RegisterPlayer(%q, %d) failed: %v", id, rank, err)
	}
}

func mustRegisterTool(t *testing.T, w *impl.CreatureCaptureWarden, id string, multiplier, charges int) {
	t.Helper()
	if err := w.RegisterTool(id, multiplier, charges); err != nil {
		t.Fatalf("RegisterTool(%q, %d, %d) failed: %v", id, multiplier, charges, err)
	}
}

func mustSetCaptureHealth(t *testing.T, w *impl.CreatureCaptureWarden, id string, hp int) {
	t.Helper()
	if err := w.SetHealth(id, hp); err != nil {
		t.Fatalf("SetHealth(%q, %d) failed: %v", id, hp, err)
	}
}

func mustInitiateCapture(t *testing.T, w *impl.CreatureCaptureWarden, creatureID, playerID, toolID string) impl.CaptureSession {
	t.Helper()
	session, err := w.Initiate(creatureID, playerID, toolID)
	if err != nil {
		t.Fatalf("Initiate(%q, %q, %q) failed: %v", creatureID, playerID, toolID, err)
	}
	return session
}

func mustShake(t *testing.T, w *impl.CreatureCaptureWarden, creatureID, playerID string, index int) impl.ShakeResult {
	t.Helper()
	result, err := w.Shake(creatureID, playerID, index)
	if err != nil {
		t.Fatalf("Shake(%q, %q, %d) failed: %v", creatureID, playerID, index, err)
	}
	return result
}

func TestRegisterAndHealthValidation(t *testing.T) {
	w := impl.NewCreatureCaptureWarden(defaultCaptureConfig())
	if err := w.RegisterCreature("", 1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank creature error = %v, want ErrInvalidRequest", err)
	}
	if err := w.RegisterCreature("boar", -1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative rank error = %v, want ErrInvalidRequest", err)
	}
	mustRegisterCreature(t, w, "boar", 1)
	if err := w.RegisterCreature("boar", 2); !errors.Is(err, impl.ErrCreatureExists) {
		t.Fatalf("duplicate creature error = %v, want ErrCreatureExists", err)
	}
	if err := w.RegisterPlayer(" ", 1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank player error = %v, want ErrInvalidRequest", err)
	}
	mustRegisterPlayer(t, w, "scout", 1)
	if err := w.RegisterPlayer("scout", 1); !errors.Is(err, impl.ErrPlayerExists) {
		t.Fatalf("duplicate player error = %v, want ErrPlayerExists", err)
	}
	if err := w.RegisterTool("net", 10, 0); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero charge error = %v, want ErrInvalidRequest", err)
	}
	mustRegisterTool(t, w, "net", 10, 2)
	if err := w.RegisterTool("net", 10, 2); !errors.Is(err, impl.ErrToolExists) {
		t.Fatalf("duplicate tool error = %v, want ErrToolExists", err)
	}
	if err := w.SetHealth("ghost", 10); !errors.Is(err, impl.ErrCreatureUnknown) {
		t.Fatalf("unknown creature health error = %v, want ErrCreatureUnknown", err)
	}
	if err := w.SetHealth("boar", 101); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("out of range health error = %v, want ErrInvalidRequest", err)
	}
	mustSetCaptureHealth(t, w, "boar", 20)
	if err := w.SetStatus("ghost", "sleep"); !errors.Is(err, impl.ErrCreatureUnknown) {
		t.Fatalf("unknown creature status error = %v, want ErrCreatureUnknown", err)
	}
	if err := w.SetStatus("boar", ""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank status error = %v, want ErrInvalidRequest", err)
	}
	if err := w.SetStatus("boar", "sleep"); err != nil {
		t.Fatalf("SetStatus(sleep) failed: %v", err)
	}
}

func TestInitiateRequiresWeakenedHealth(t *testing.T) {
	w := impl.NewCreatureCaptureWarden(defaultCaptureConfig())
	mustRegisterCreature(t, w, "boar", 1)
	mustRegisterPlayer(t, w, "scout", 1)
	mustRegisterTool(t, w, "net", 20, 3)
	if _, err := w.Initiate("boar", "scout", "net"); !errors.Is(err, impl.ErrNotWeakened) {
		t.Fatalf("full health initiate error = %v, want ErrNotWeakened", err)
	}
	mustSetCaptureHealth(t, w, "boar", 30)
	if _, err := w.Initiate("boar", "scout", "net"); !errors.Is(err, impl.ErrNotWeakened) {
		t.Fatalf("threshold health initiate error = %v, want ErrNotWeakened", err)
	}
	mustSetCaptureHealth(t, w, "boar", 29)
	mustInitiateCapture(t, w, "boar", "scout", "net")
}

func TestInitiateRejectsImmuneCreature(t *testing.T) {
	w := impl.NewCreatureCaptureWarden(defaultCaptureConfig())
	mustRegisterCreature(t, w, "boar", 1)
	mustRegisterPlayer(t, w, "scout", 1)
	mustRegisterTool(t, w, "net", 20, 3)
	mustSetCaptureHealth(t, w, "boar", 10)
	if err := w.SetStatus("boar", "immune"); err != nil {
		t.Fatalf("SetStatus(immune) failed: %v", err)
	}
	if _, err := w.Initiate("boar", "scout", "net"); !errors.Is(err, impl.ErrCreatureImmune) {
		t.Fatalf("immune initiate error = %v, want ErrCreatureImmune", err)
	}
	if _, ok := w.Session("boar"); ok {
		t.Fatalf("immune initiate left an occupation behind")
	}
}

func TestInitiateOccupiesTargetAndConsumesTool(t *testing.T) {
	w := impl.NewCreatureCaptureWarden(defaultCaptureConfig())
	mustRegisterCreature(t, w, "boar", 1)
	mustRegisterPlayer(t, w, "scout", 1)
	mustRegisterTool(t, w, "net", 20, 3)
	mustSetCaptureHealth(t, w, "boar", 10)
	value, err := w.CaptureValue("boar", "scout", "net")
	if err != nil {
		t.Fatalf("CaptureValue failed: %v", err)
	}
	if value != 30 {
		t.Fatalf("capture value = %d, want 30", value)
	}
	session := mustInitiateCapture(t, w, "boar", "scout", "net")
	if session.CreatureID != "boar" || session.PlayerID != "scout" || session.ToolID != "net" {
		t.Fatalf("session identities = %+v, want boar/scout/net", session)
	}
	if session.CaptureValue != 30 || session.NextShake != 1 {
		t.Fatalf("session = %+v, want value 30 and next shake 1", session)
	}
	if charges := w.ToolCharges("net"); charges != 2 {
		t.Fatalf("tool charges = %d, want 2", charges)
	}
	stored, ok := w.Session("boar")
	if !ok || stored.PlayerID != "scout" {
		t.Fatalf("stored session = %+v, %v, want the scout occupation", stored, ok)
	}
	if stats := w.Stats(); stats.Initiations != 1 {
		t.Fatalf("initiations = %d, want 1", stats.Initiations)
	}
}

func TestOccupiedTargetRejectsRival(t *testing.T) {
	w := impl.NewCreatureCaptureWarden(defaultCaptureConfig())
	mustRegisterCreature(t, w, "boar", 1)
	mustRegisterPlayer(t, w, "scout", 1)
	mustRegisterPlayer(t, w, "ranger", 1)
	mustRegisterTool(t, w, "net-a", 20, 3)
	mustRegisterTool(t, w, "net-b", 20, 3)
	mustSetCaptureHealth(t, w, "boar", 10)
	mustInitiateCapture(t, w, "boar", "scout", "net-a")
	if _, err := w.Initiate("boar", "ranger", "net-b"); !errors.Is(err, impl.ErrTargetOccupied) {
		t.Fatalf("rival initiate error = %v, want ErrTargetOccupied", err)
	}
	if _, err := w.Shake("boar", "ranger", 1); !errors.Is(err, impl.ErrNotOccupant) {
		t.Fatalf("rival shake error = %v, want ErrNotOccupant", err)
	}
}

func TestInitiateRejectsExhaustedTool(t *testing.T) {
	w := impl.NewCreatureCaptureWarden(defaultCaptureConfig())
	mustRegisterCreature(t, w, "boar", 1)
	mustRegisterCreature(t, w, "wolf", 1)
	mustRegisterPlayer(t, w, "scout", 1)
	mustRegisterTool(t, w, "net", 20, 1)
	mustSetCaptureHealth(t, w, "boar", 10)
	mustSetCaptureHealth(t, w, "wolf", 10)
	mustInitiateCapture(t, w, "boar", "scout", "net")
	if _, err := w.Initiate("wolf", "scout", "net"); !errors.Is(err, impl.ErrToolExhausted) {
		t.Fatalf("exhausted tool error = %v, want ErrToolExhausted", err)
	}
	if charges := w.ToolCharges("net"); charges != 0 {
		t.Fatalf("tool charges = %d, want 0", charges)
	}
}

func TestShakeIndexMustFollowSessionOrder(t *testing.T) {
	cfg := defaultCaptureConfig()
	cfg.MaxShakes = 2
	w := impl.NewCreatureCaptureWarden(cfg)
	mustRegisterCreature(t, w, "boar", 1)
	mustRegisterPlayer(t, w, "scout", 1)
	mustRegisterTool(t, w, "net", 75, 2)
	mustSetCaptureHealth(t, w, "boar", 20)
	if err := w.SetStatus("boar", "sleep"); err != nil {
		t.Fatalf("SetStatus failed: %v", err)
	}
	mustInitiateCapture(t, w, "boar", "scout", "net")
	if _, err := w.Shake("boar", "scout", 2); !errors.Is(err, impl.ErrShakeOrder) {
		t.Fatalf("out of order shake error = %v, want ErrShakeOrder", err)
	}
	first := mustShake(t, w, "boar", "scout", 1)
	if !first.Passed || first.NextShake != 2 {
		t.Fatalf("first shake = %+v, want a pass with next shake 2", first)
	}
	if _, err := w.Shake("boar", "scout", 1); !errors.Is(err, impl.ErrShakeOrder) {
		t.Fatalf("repeated shake error = %v, want ErrShakeOrder", err)
	}
}

func TestCaptureValueComposition(t *testing.T) {
	w := impl.NewCreatureCaptureWarden(defaultCaptureConfig())
	mustRegisterCreature(t, w, "boar", 1)
	mustRegisterPlayer(t, w, "scout", 1)
	mustRegisterTool(t, w, "net", 30, 2)
	mustSetCaptureHealth(t, w, "boar", 20)
	if err := w.SetStatus("boar", "sleep"); err != nil {
		t.Fatalf("SetStatus failed: %v", err)
	}
	value, err := w.CaptureValue("boar", "scout", "net")
	if err != nil {
		t.Fatalf("CaptureValue failed: %v", err)
	}
	if value != 55 {
		t.Fatalf("capture value = %d, want 55 (20 health + 5 status + 30 tool)", value)
	}
	session := mustInitiateCapture(t, w, "boar", "scout", "net")
	if session.CaptureValue != 55 {
		t.Fatalf("session value = %d, want 55", session.CaptureValue)
	}
}

func TestAllShakesPassCaptureCreature(t *testing.T) {
	cfg := defaultCaptureConfig()
	cfg.MaxShakes = 2
	w := impl.NewCreatureCaptureWarden(cfg)
	mustRegisterCreature(t, w, "boar", 1)
	mustRegisterPlayer(t, w, "scout", 1)
	mustRegisterTool(t, w, "net", 80, 2)
	mustSetCaptureHealth(t, w, "boar", 20)
	mustInitiateCapture(t, w, "boar", "scout", "net")
	first := mustShake(t, w, "boar", "scout", 1)
	if !first.Passed || first.Captured || first.NextShake != 2 {
		t.Fatalf("first shake = %+v, want a pass without capture", first)
	}
	second := mustShake(t, w, "boar", "scout", 2)
	if !second.Passed || !second.Captured {
		t.Fatalf("second shake = %+v, want a capture", second)
	}
	if _, ok := w.Session("boar"); ok {
		t.Fatalf("capture left the occupation behind")
	}
	if stats := w.Stats(); stats.Captures != 1 || stats.Shakes != 2 {
		t.Fatalf("stats after capture = %+v, want one capture and two shakes", stats)
	}
	if _, err := w.Initiate("boar", "scout", "net"); !errors.Is(err, impl.ErrAlreadyCaptured) {
		t.Fatalf("captured creature initiate error = %v, want ErrAlreadyCaptured", err)
	}
}

func TestFailedShakeEscapesAndStartsCooldown(t *testing.T) {
	w := impl.NewCreatureCaptureWarden(defaultCaptureConfig())
	mustRegisterCreature(t, w, "boar", 1)
	mustRegisterPlayer(t, w, "scout", 1)
	mustRegisterTool(t, w, "net", 0, 2)
	mustSetCaptureHealth(t, w, "boar", 0)
	mustInitiateCapture(t, w, "boar", "scout", "net")
	result := mustShake(t, w, "boar", "scout", 1)
	if result.Passed || !result.Escaped {
		t.Fatalf("first shake = %+v, want an escape", result)
	}
	if result.Cooldown != 4 {
		t.Fatalf("escape cooldown = %d, want 4", result.Cooldown)
	}
	if _, ok := w.Session("boar"); ok {
		t.Fatalf("escape left the occupation behind")
	}
	if _, err := w.Initiate("boar", "scout", "net"); !errors.Is(err, impl.ErrCooldown) {
		t.Fatalf("cooldown initiate error = %v, want ErrCooldown", err)
	}
	if stats := w.Stats(); stats.Escapes != 1 {
		t.Fatalf("escapes = %d, want 1", stats.Escapes)
	}
}

func TestAdvanceFrameEndsCooldown(t *testing.T) {
	w := impl.NewCreatureCaptureWarden(defaultCaptureConfig())
	mustRegisterCreature(t, w, "boar", 1)
	mustRegisterPlayer(t, w, "scout", 1)
	mustRegisterTool(t, w, "net", 0, 3)
	mustSetCaptureHealth(t, w, "boar", 0)
	mustInitiateCapture(t, w, "boar", "scout", "net")
	mustShake(t, w, "boar", "scout", 1)
	ended, err := w.AdvanceFrame(4)
	if err != nil {
		t.Fatalf("AdvanceFrame failed: %v", err)
	}
	if ended != 1 {
		t.Fatalf("ended cooldowns = %d, want 1", ended)
	}
	mustInitiateCapture(t, w, "boar", "scout", "net")
	if stats := w.Stats(); stats.Frames != 4 {
		t.Fatalf("frames = %d, want 4", stats.Frames)
	}
}

func TestReleaseDropsOccupation(t *testing.T) {
	w := impl.NewCreatureCaptureWarden(defaultCaptureConfig())
	mustRegisterCreature(t, w, "boar", 1)
	mustRegisterPlayer(t, w, "scout", 1)
	mustRegisterTool(t, w, "net", 20, 3)
	mustSetCaptureHealth(t, w, "boar", 10)
	mustInitiateCapture(t, w, "boar", "scout", "net")
	if err := w.Release("boar", "scout"); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if _, ok := w.Session("boar"); ok {
		t.Fatalf("release left the occupation behind")
	}
	if err := w.Release("boar", "scout"); !errors.Is(err, impl.ErrTargetOccupied) {
		t.Fatalf("second release error = %v, want ErrTargetOccupied", err)
	}
	if stats := w.Stats(); stats.Releases != 1 {
		t.Fatalf("releases = %d, want 1", stats.Releases)
	}
}

func TestSnapshotRestorePreservesSession(t *testing.T) {
	cfg := defaultCaptureConfig()
	cfg.MaxShakes = 3
	w := impl.NewCreatureCaptureWarden(cfg)
	mustRegisterCreature(t, w, "boar", 1)
	mustRegisterPlayer(t, w, "scout", 1)
	mustRegisterTool(t, w, "net", 80, 2)
	mustSetCaptureHealth(t, w, "boar", 20)
	mustInitiateCapture(t, w, "boar", "scout", "net")
	mustShake(t, w, "boar", "scout", 1)
	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewCreatureCaptureWarden(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	session, ok := restored.Session("boar")
	if !ok || session.NextShake != 2 || session.CaptureValue != 100 {
		t.Fatalf("restored session = %+v, %v, want next shake 2 and value 100", session, ok)
	}
	if charges := restored.ToolCharges("net"); charges != 1 {
		t.Fatalf("restored tool charges = %d, want 1", charges)
	}
	if restored.Stats() != w.Stats() {
		t.Fatalf("restored stats = %+v, want %+v", restored.Stats(), w.Stats())
	}
	mustShake(t, restored, "boar", "scout", 2)
	final := mustShake(t, restored, "boar", "scout", 3)
	if !final.Captured {
		t.Fatalf("final shake = %+v, want the capture to continue after restore", final)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	w := impl.NewCreatureCaptureWarden(defaultCaptureConfig())
	mustRegisterCreature(t, w, "boar", 1)
	mustRegisterPlayer(t, w, "scout", 1)
	mustRegisterTool(t, w, "net", 20, 3)
	mustSetCaptureHealth(t, w, "boar", 10)
	mustInitiateCapture(t, w, "boar", "scout", "net")
	if err := w.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := w.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := w.Session("boar"); !ok {
		t.Fatalf("bad restore dropped the live occupation")
	}
}

func TestConcurrentInitiateOnlyOneWins(t *testing.T) {
	w := impl.NewCreatureCaptureWarden(defaultCaptureConfig())
	mustRegisterCreature(t, w, "boar", 1)
	const players = 16
	for i := 0; i < players; i++ {
		mustRegisterPlayer(t, w, fmt.Sprintf("scout-%02d", i), 1)
	}
	mustRegisterTool(t, w, "net", 20, players)
	mustSetCaptureHealth(t, w, "boar", 10)
	var wg sync.WaitGroup
	errs := make(chan error, players)
	for i := 0; i < players; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			_, err := w.Initiate("boar", fmt.Sprintf("scout-%02d", index), "net")
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	wins := 0
	for err := range errs {
		if err == nil {
			wins++
			continue
		}
		if !errors.Is(err, impl.ErrTargetOccupied) {
			t.Fatalf("concurrent initiate error = %v, want ErrTargetOccupied", err)
		}
	}
	if wins != 1 {
		t.Fatalf("winning initiates = %d, want exactly 1", wins)
	}
	if charges := w.ToolCharges("net"); charges != players-1 {
		t.Fatalf("tool charges = %d, want %d", charges, players-1)
	}
}
