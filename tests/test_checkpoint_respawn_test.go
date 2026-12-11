package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-checkpoint-respawn"
)

func testCheckpointConfig() impl.CheckpointConfig {
	return impl.CheckpointConfig{
		MaxCheckpoints: 8,
		MaxPlayers:     8,
		MaxDeaths:      5,
		MaxCost:        30,
	}
}

func registerTestCheckpoint(t *testing.T, l *impl.CheckpointRespawnLedger, id, zone string) impl.Checkpoint {
	t.Helper()
	checkpoint, err := l.RegisterCheckpoint(id, zone, 1)
	if err != nil {
		t.Fatalf("RegisterCheckpoint(%q) failed: %v", id, err)
	}
	return checkpoint
}

func newTestRespawnLedger(t *testing.T) *impl.CheckpointRespawnLedger {
	t.Helper()
	l := impl.NewCheckpointRespawnLedger(testCheckpointConfig())
	if err := l.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	return l
}

func TestRegisterCheckpointStartsInactive(t *testing.T) {
	l := impl.NewCheckpointRespawnLedger(testCheckpointConfig())
	checkpoint := registerTestCheckpoint(t, l, "cp-1", "forest")
	if checkpoint.ID != "cp-1" || checkpoint.Zone != "forest" || checkpoint.Index != 1 || checkpoint.Active {
		t.Fatalf("checkpoint = %+v, want an inactive forest checkpoint at index 1", checkpoint)
	}
	stored, ok := l.Checkpoint("cp-1")
	if !ok || stored.Active || stored.Zone != "forest" {
		t.Fatalf("stored checkpoint = %+v/%v, want the inactive checkpoint", stored, ok)
	}
	if checkpoints := l.Checkpoints("forest"); len(checkpoints) != 1 || checkpoints[0].ID != "cp-1" {
		t.Fatalf("forest checkpoints = %+v, want only cp-1", checkpoints)
	}
	if zones := l.Zones(); len(zones) != 1 || zones[0] != "forest" {
		t.Fatalf("zones = %v, want only forest", zones)
	}
	if stats := l.Stats(); stats.Checkpoints != 1 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want one inactive checkpoint", stats)
	}
}

func TestConfigureReplacesRespawnBounds(t *testing.T) {
	l := impl.NewCheckpointRespawnLedger(testCheckpointConfig())
	cfg := impl.CheckpointConfig{
		MaxCheckpoints: 12,
		MaxPlayers:     12,
		MaxDeaths:      8,
		MaxCost:        50,
	}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 12; i++ {
		registerTestCheckpoint(t, l, fmt.Sprintf("cp-cfg-%02d", i), "forest")
	}
	if stats := l.Stats(); stats.Checkpoints != 12 {
		t.Fatalf("stats = %+v, want twelve checkpoints under the new bounds", stats)
	}
}

func TestRegisterCheckpointRejectsEmptyAndDuplicate(t *testing.T) {
	l := impl.NewCheckpointRespawnLedger(testCheckpointConfig())
	if _, err := l.RegisterCheckpoint("", "forest", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty identifier error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.RegisterCheckpoint("cp-bad", "", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty zone error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.RegisterCheckpoint("cp-bad", "forest", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("negative index error = %v, want ErrInvalidArgument", err)
	}
	registerTestCheckpoint(t, l, "cp-1", "forest")
	if _, err := l.RegisterCheckpoint("cp-1", "cave", 2); !errors.Is(err, impl.ErrCheckpointExists) {
		t.Fatalf("duplicate checkpoint error = %v, want ErrCheckpointExists", err)
	}
	if stats := l.Stats(); stats.Checkpoints != 1 {
		t.Fatalf("stats = %+v, want one checkpoint after rejected additions", stats)
	}
}

func TestActivateBindsPlayerToCheckpoint(t *testing.T) {
	l := newTestRespawnLedger(t)
	registerTestCheckpoint(t, l, "cp-1", "forest")
	checkpoint, err := l.Activate("cp-1", "alice")
	if err != nil {
		t.Fatalf("Activate failed: %v", err)
	}
	if !checkpoint.Active {
		t.Fatalf("checkpoint = %+v, want active after binding alice", checkpoint)
	}
	point, ok := l.RespawnPoint("alice")
	if !ok || point.Checkpoint != "cp-1" || point.Deaths != 0 || point.Balance != 0 {
		t.Fatalf("respawn point = %+v/%v, want alice bound to cp-1", point, ok)
	}
	if id, ok := l.ActiveCheckpoint("alice"); !ok || id != "cp-1" {
		t.Fatalf("active checkpoint = %q/%v, want cp-1", id, ok)
	}
	if count := l.Activations("cp-1"); count != 1 {
		t.Fatalf("activations = %d, want 1", count)
	}
	if stats := l.Stats(); stats.Active != 1 || stats.Activations != 1 {
		t.Fatalf("stats = %+v, want one activation", stats)
	}
}

func TestRespawnDeductsCostAndCountsDeath(t *testing.T) {
	l := newTestRespawnLedger(t)
	registerTestCheckpoint(t, l, "cp-1", "forest")
	if err := l.Credit("alice", 100); err != nil {
		t.Fatalf("Credit failed: %v", err)
	}
	if _, err := l.Activate("cp-1", "alice"); err != nil {
		t.Fatalf("Activate failed: %v", err)
	}
	respawn, err := l.Respawn("alice", "cp-1")
	if err != nil {
		t.Fatalf("Respawn failed: %v", err)
	}
	if respawn.Player != "alice" || respawn.Checkpoint != "cp-1" || respawn.Deaths != 1 || respawn.Cost != 30 {
		t.Fatalf("respawn = %+v, want the first respawn costing 30", respawn)
	}
	if balance := l.Balance("alice"); balance != 70 {
		t.Fatalf("balance = %d, want 70", balance)
	}
	if deaths := l.PlayerDeaths("alice"); deaths != 1 {
		t.Fatalf("deaths = %d, want 1", deaths)
	}
	if stats := l.Stats(); stats.Respawns != 1 || stats.TotalCost != 30 {
		t.Fatalf("stats = %+v, want one respawn costing 30", stats)
	}
}

func TestDieUsesBoundCheckpoint(t *testing.T) {
	l := newTestRespawnLedger(t)
	registerTestCheckpoint(t, l, "cp-1", "forest")
	if err := l.Credit("alice", 100); err != nil {
		t.Fatalf("Credit failed: %v", err)
	}
	if _, err := l.Activate("cp-1", "alice"); err != nil {
		t.Fatalf("Activate failed: %v", err)
	}
	respawn, err := l.Die("alice")
	if err != nil {
		t.Fatalf("Die failed: %v", err)
	}
	if respawn.Checkpoint != "cp-1" || respawn.Deaths != 1 || respawn.Cost != 30 {
		t.Fatalf("respawn = %+v, want alice respawning at cp-1", respawn)
	}
	if balance := l.Balance("alice"); balance != 70 {
		t.Fatalf("balance = %d, want 70", balance)
	}
}

func TestResetPlayerClearsDeathsAndBinding(t *testing.T) {
	l := newTestRespawnLedger(t)
	registerTestCheckpoint(t, l, "cp-1", "forest")
	if err := l.Credit("alice", 100); err != nil {
		t.Fatalf("Credit failed: %v", err)
	}
	if _, err := l.Activate("cp-1", "alice"); err != nil {
		t.Fatalf("Activate failed: %v", err)
	}
	if _, err := l.Die("alice"); err != nil {
		t.Fatalf("Die failed: %v", err)
	}
	point, err := l.ResetPlayer("alice")
	if err != nil {
		t.Fatalf("ResetPlayer failed: %v", err)
	}
	if point.Deaths != 0 || point.Checkpoint != "" || point.Balance != 70 {
		t.Fatalf("point = %+v, want cleared deaths and binding with the balance kept", point)
	}
	if _, ok := l.ActiveCheckpoint("alice"); ok {
		t.Fatalf("alice must have no active checkpoint after reset")
	}
	if checkpoint, ok := l.Checkpoint("cp-1"); !ok || checkpoint.Active {
		t.Fatalf("checkpoint = %+v/%v, want inactive after the only player reset", checkpoint, ok)
	}
}

func TestRespawnRejectsMismatchedCheckpoint(t *testing.T) {
	l := newTestRespawnLedger(t)
	registerTestCheckpoint(t, l, "cp-1", "forest")
	registerTestCheckpoint(t, l, "cp-2", "cave")
	if err := l.Credit("alice", 100); err != nil {
		t.Fatalf("Credit failed: %v", err)
	}
	if _, err := l.Activate("cp-1", "alice"); err != nil {
		t.Fatalf("Activate failed: %v", err)
	}
	if _, err := l.Respawn("alice", "cp-2"); !errors.Is(err, impl.ErrCheckpointMismatch) {
		t.Fatalf("mismatch error = %v, want ErrCheckpointMismatch", err)
	}
	if balance := l.Balance("alice"); balance != 100 {
		t.Fatalf("balance = %d, want the original 100", balance)
	}
	if deaths := l.PlayerDeaths("alice"); deaths != 0 {
		t.Fatalf("deaths = %d, want 0", deaths)
	}
	if id, ok := l.ActiveCheckpoint("alice"); !ok || id != "cp-1" {
		t.Fatalf("active checkpoint = %q/%v, want cp-1", id, ok)
	}
}

func TestRespawnRejectsInsufficientBalance(t *testing.T) {
	l := newTestRespawnLedger(t)
	registerTestCheckpoint(t, l, "cp-1", "forest")
	if _, err := l.Activate("cp-1", "alice"); err != nil {
		t.Fatalf("Activate failed: %v", err)
	}
	if _, err := l.Respawn("alice", "cp-1"); !errors.Is(err, impl.ErrBalanceShort) {
		t.Fatalf("short balance error = %v, want ErrBalanceShort", err)
	}
	if deaths := l.PlayerDeaths("alice"); deaths != 0 {
		t.Fatalf("deaths = %d, want 0", deaths)
	}
	if stats := l.Stats(); stats.Respawns != 0 || stats.TotalCost != 0 {
		t.Fatalf("stats = %+v, want no respawn", stats)
	}
}

func TestActivateRejectsUnknownCheckpointAndRespawnRejectsUnbound(t *testing.T) {
	l := newTestRespawnLedger(t)
	if _, err := l.Activate("cp-missing", "alice"); !errors.Is(err, impl.ErrCheckpointNotFound) {
		t.Fatalf("unknown checkpoint error = %v, want ErrCheckpointNotFound", err)
	}
	if _, err := l.Respawn("alice", "cp-1"); !errors.Is(err, impl.ErrPlayerUnbound) {
		t.Fatalf("unbound player error = %v, want ErrPlayerUnbound", err)
	}
	if stats := l.Stats(); stats.Respawns != 0 || stats.Rejections != 2 {
		t.Fatalf("stats = %+v, want two rejections and no respawn", stats)
	}
}

func TestRegisterCheckpointEnforcesCheckpointCap(t *testing.T) {
	cfg := testCheckpointConfig()
	cfg.MaxCheckpoints = 2
	l := impl.NewCheckpointRespawnLedger(cfg)
	registerTestCheckpoint(t, l, "cp-1", "forest")
	registerTestCheckpoint(t, l, "cp-2", "cave")
	if _, err := l.RegisterCheckpoint("cp-3", "desert", 1); !errors.Is(err, impl.ErrCheckpointCap) {
		t.Fatalf("checkpoint cap error = %v, want ErrCheckpointCap", err)
	}
	if stats := l.Stats(); stats.Checkpoints != 2 {
		t.Fatalf("stats = %+v, want two checkpoints", stats)
	}
	if _, err := l.RemoveCheckpoint("cp-1"); err != nil {
		t.Fatalf("RemoveCheckpoint failed: %v", err)
	}
	registerTestCheckpoint(t, l, "cp-3", "desert")
	if stats := l.Stats(); stats.Checkpoints != 2 {
		t.Fatalf("stats after capacity was released = %+v, want two checkpoints", stats)
	}
}

func TestActivateEnforcesPlayerCap(t *testing.T) {
	cfg := testCheckpointConfig()
	cfg.MaxPlayers = 2
	l := impl.NewCheckpointRespawnLedger(cfg)
	registerTestCheckpoint(t, l, "cp-1", "forest")
	registerTestCheckpoint(t, l, "cp-2", "cave")
	registerTestCheckpoint(t, l, "cp-3", "desert")
	if _, err := l.Activate("cp-1", "alice"); err != nil {
		t.Fatalf("first activate failed: %v", err)
	}
	if _, err := l.Activate("cp-2", "bob"); err != nil {
		t.Fatalf("second activate failed: %v", err)
	}
	if _, err := l.Activate("cp-3", "carol"); !errors.Is(err, impl.ErrPlayerCap) {
		t.Fatalf("player cap error = %v, want ErrPlayerCap", err)
	}
	if _, ok := l.RespawnPoint("carol"); ok {
		t.Fatalf("carol must not be bound after the rejected activation")
	}
	if activations := l.Activations("cp-3"); activations != 0 {
		t.Fatalf("cp-3 activations = %d, want 0", activations)
	}
}

func TestSnapshotRestoresBindingBalanceAndDeaths(t *testing.T) {
	l := newTestRespawnLedger(t)
	registerTestCheckpoint(t, l, "cp-1", "forest")
	if err := l.Credit("alice", 100); err != nil {
		t.Fatalf("Credit failed: %v", err)
	}
	if _, err := l.Activate("cp-1", "alice"); err != nil {
		t.Fatalf("Activate failed: %v", err)
	}
	if _, err := l.Die("alice"); err != nil {
		t.Fatalf("first death failed: %v", err)
	}
	if _, err := l.Die("alice"); err != nil {
		t.Fatalf("second death failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewCheckpointRespawnLedger(testCheckpointConfig())
	if err := restored.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	point, ok := restored.RespawnPoint("alice")
	if !ok || point.Checkpoint != "cp-1" || point.Deaths != 2 || point.Balance != 40 {
		t.Fatalf("restored point = %+v/%v, want two deaths and balance 40", point, ok)
	}
	if id, ok := restored.ActiveCheckpoint("alice"); !ok || id != "cp-1" {
		t.Fatalf("restored active checkpoint = %q/%v, want cp-1", id, ok)
	}
	if _, err := restored.Die("alice"); err != nil {
		t.Fatalf("Die after restore failed: %v", err)
	}
	if balance := restored.Balance("alice"); balance != 10 {
		t.Fatalf("balance after restore and death = %d, want 10", balance)
	}
	if deaths := restored.PlayerDeaths("alice"); deaths != 3 {
		t.Fatalf("deaths after restore = %d, want 3", deaths)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	l := newTestRespawnLedger(t)
	registerTestCheckpoint(t, l, "cp-1", "forest")
	if err := l.Credit("alice", 100); err != nil {
		t.Fatalf("Credit failed: %v", err)
	}
	if _, err := l.Activate("cp-1", "alice"); err != nil {
		t.Fatalf("Activate failed: %v", err)
	}
	if _, err := l.Die("alice"); err != nil {
		t.Fatalf("Die failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := l.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken snapshot error = %v, want ErrBadSnapshot", err)
	}
	if balance := l.Balance("alice"); balance != 70 {
		t.Fatalf("balance after rejected restore = %d, want 70", balance)
	}
	if id, ok := l.ActiveCheckpoint("alice"); !ok || id != "cp-1" {
		t.Fatalf("binding after rejected restore = %q/%v, want cp-1", id, ok)
	}
}

func TestConcurrentDistinctPlayersAreIsolated(t *testing.T) {
	cfg := testCheckpointConfig()
	cfg.MaxCheckpoints = 16
	cfg.MaxPlayers = 16
	l := impl.NewCheckpointRespawnLedger(cfg)
	if err := l.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	const workers = 8
	for i := 0; i < workers; i++ {
		registerTestCheckpoint(t, l, fmt.Sprintf("cp-%02d", i), "forest")
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			player := fmt.Sprintf("player-%02d", i)
			if err := l.Credit(player, 100); err != nil {
				errs[i] = err
				return
			}
			if _, err := l.Activate(fmt.Sprintf("cp-%02d", i), player); err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = l.Die(player)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("player %d failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		player := fmt.Sprintf("player-%02d", i)
		if balance := l.Balance(player); balance != 70 {
			t.Fatalf("%s balance = %d, want 70", player, balance)
		}
		if deaths := l.PlayerDeaths(player); deaths != 1 {
			t.Fatalf("%s deaths = %d, want 1", player, deaths)
		}
		if id, ok := l.ActiveCheckpoint(player); !ok || id != fmt.Sprintf("cp-%02d", i) {
			t.Fatalf("%s checkpoint = %q/%v, want cp-%02d", player, id, ok, i)
		}
	}
	if stats := l.Stats(); stats.Respawns != workers || stats.TotalCost != int64(workers*30) {
		t.Fatalf("stats = %+v, want %d respawns costing %d", stats, workers, workers*30)
	}
}
