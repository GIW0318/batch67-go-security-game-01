package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-dungeon-keyring-door"
)

func testDungeonConfig() impl.DungeonConfig {
	return impl.DungeonConfig{
		MaxDoors:   8,
		MaxKeys:    8,
		MaxKeyUses: 3,
	}
}

func newTestKeyring(t *testing.T, cfg impl.DungeonConfig) *impl.DungeonKeyring {
	t.Helper()
	return impl.NewDungeonKeyring(cfg)
}

func addDoor(t *testing.T, k *impl.DungeonKeyring, id, floor, lock string, sealed bool) impl.Door {
	t.Helper()
	door, err := k.AddDoor(id, floor, lock, sealed)
	if err != nil {
		t.Fatalf("AddDoor(%q) failed: %v", id, err)
	}
	return door
}

func addKey(t *testing.T, k *impl.DungeonKeyring, id, kind string, uses int) impl.Key {
	t.Helper()
	key, err := k.AddKey(id, kind, uses)
	if err != nil {
		t.Fatalf("AddKey(%q) failed: %v", id, err)
	}
	return key
}

func TestNewKeyringStartsEmpty(t *testing.T) {
	k := newTestKeyring(t, testDungeonConfig())
	if got := k.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := len(k.Keys()); got != 0 {
		t.Fatalf("len(Keys()) = %d, want 0", got)
	}
	door := addDoor(t, k, "door-1", "floor-1", "iron", false)
	if door.ID != "door-1" || door.Floor != "floor-1" || door.Lock != "iron" || door.State != impl.DoorLocked || door.Generation == 0 {
		t.Fatalf("door = %+v, want a locked iron door on floor-1", door)
	}
	if stats := k.Stats(); stats.Doors != 1 || stats.Locked != 1 || stats.Keys != 0 {
		t.Fatalf("stats = %+v, want one locked door and no keys", stats)
	}
}

func TestConfigureReplacesDungeonLimits(t *testing.T) {
	k := newTestKeyring(t, testDungeonConfig())
	cfg := impl.DungeonConfig{MaxDoors: 12, MaxKeys: 16, MaxKeyUses: 6}
	if err := k.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := k.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 10; i++ {
		addDoor(t, k, fmt.Sprintf("door-cfg-%d", i), "floor-1", "iron", false)
	}
	if got := k.Usage(); got != 10 {
		t.Fatalf("Usage() = %d, want 10 doors under the new limits", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	k := newTestKeyring(t, testDungeonConfig())
	cases := []impl.DungeonConfig{
		{MaxDoors: 0, MaxKeys: 8, MaxKeyUses: 3},
		{MaxDoors: 8, MaxKeys: 0, MaxKeyUses: 3},
		{MaxDoors: 8, MaxKeys: 8, MaxKeyUses: 0},
	}
	for i, cfg := range cases {
		if err := k.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := k.Config(); got != testDungeonConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestAddDoorRecordsLockAndFloor(t *testing.T) {
	k := newTestKeyring(t, testDungeonConfig())
	addDoor(t, k, "door-a", "floor-1", "iron", false)
	addDoor(t, k, "door-b", "floor-2", "rune", true)
	door, ok := k.Door("door-b")
	if !ok || door.State != impl.DoorSealed || door.Lock != "rune" || door.Floor != "floor-2" {
		t.Fatalf("door = %+v/%v, want the sealed rune door on floor-2", door, ok)
	}
	doors := k.DoorsOn("floor-1")
	if len(doors) != 1 || doors[0] != "door-a" {
		t.Fatalf("DoorsOn(floor-1) = %v, want [door-a]", doors)
	}
	if got := k.DoorState("door-a"); got != impl.DoorLocked {
		t.Fatalf("DoorState(door-a) = %q, want locked", got)
	}
}

func TestUseKeyOpensDoorAndSpendsUse(t *testing.T) {
	k := newTestKeyring(t, testDungeonConfig())
	addDoor(t, k, "door-a", "floor-1", "iron", false)
	addKey(t, k, "key-a", "iron", 2)
	door, err := k.UseKey("door-a", "key-a")
	if err != nil {
		t.Fatalf("UseKey failed: %v", err)
	}
	if door.State != impl.DoorOpen {
		t.Fatalf("door = %+v, want the open state", door)
	}
	if got := k.KeyUses("key-a"); got != 1 {
		t.Fatalf("KeyUses(key-a) = %d, want 1", got)
	}
	if !k.IsOpen("door-a") {
		t.Fatalf("IsOpen(door-a) = false, want true")
	}
	if stats := k.Stats(); stats.Unlocks != 1 || stats.Open != 1 || stats.Locked != 0 || stats.KeyUses != 1 {
		t.Fatalf("stats = %+v, want one unlock and one spent use", stats)
	}
}

func TestSealDoorBlocksKeys(t *testing.T) {
	k := newTestKeyring(t, testDungeonConfig())
	addDoor(t, k, "door-a", "floor-1", "iron", false)
	addKey(t, k, "key-a", "iron", 1)
	sealed, err := k.SealDoor("door-a")
	if err != nil {
		t.Fatalf("SealDoor failed: %v", err)
	}
	if sealed.State != impl.DoorSealed {
		t.Fatalf("door = %+v, want the sealed state", sealed)
	}
	if _, err := k.UseKey("door-a", "key-a"); !errors.Is(err, impl.ErrDoorSealed) {
		t.Fatalf("sealed door error = %v, want ErrDoorSealed", err)
	}
	if got := k.KeyUses("key-a"); got != 1 {
		t.Fatalf("KeyUses(key-a) = %d, want the use untouched", got)
	}
}

func TestResetFloorRelocksDoors(t *testing.T) {
	k := newTestKeyring(t, testDungeonConfig())
	addDoor(t, k, "door-a", "floor-1", "iron", false)
	addDoor(t, k, "door-b", "floor-1", "iron", false)
	addDoor(t, k, "door-c", "floor-2", "iron", false)
	addKey(t, k, "key-a", "iron", 3)
	first, err := k.UseKey("door-a", "key-a")
	if err != nil {
		t.Fatalf("UseKey door-a failed: %v", err)
	}
	if _, err := k.UseKey("door-b", "key-a"); err != nil {
		t.Fatalf("UseKey door-b failed: %v", err)
	}
	if got := k.ResetFloor("floor-1"); got != 2 {
		t.Fatalf("ResetFloor(floor-1) = %d, want 2", got)
	}
	relocked, ok := k.Door("door-a")
	if !ok || relocked.State != impl.DoorLocked || relocked.Generation <= first.Generation {
		t.Fatalf("door-a = %+v/%v, want a locked door with a newer generation", relocked, ok)
	}
	if got := k.DoorState("door-c"); got != impl.DoorLocked {
		t.Fatalf("door-c state = %q, want the other floor untouched", got)
	}
	if stats := k.Stats(); stats.Resets != 1 || stats.Locked != 3 || stats.Open != 0 {
		t.Fatalf("stats = %+v, want two doors relocked by one reset", stats)
	}
}

func TestAddDoorRejectsDuplicateIdentity(t *testing.T) {
	k := newTestKeyring(t, testDungeonConfig())
	addDoor(t, k, "door-a", "floor-1", "iron", false)
	if _, err := k.AddDoor("door-a", "floor-2", "rune", false); !errors.Is(err, impl.ErrDoorExists) {
		t.Fatalf("duplicate door error = %v, want ErrDoorExists", err)
	}
	addKey(t, k, "key-a", "iron", 1)
	if _, err := k.AddKey("key-a", "rune", 2); !errors.Is(err, impl.ErrKeyExists) {
		t.Fatalf("duplicate key error = %v, want ErrKeyExists", err)
	}
	if got := k.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want 1", got)
	}
}

func TestUseKeyRejectsWrongKind(t *testing.T) {
	k := newTestKeyring(t, testDungeonConfig())
	addDoor(t, k, "door-a", "floor-1", "iron", false)
	addKey(t, k, "key-a", "rune", 2)
	if _, err := k.UseKey("door-a", "key-a"); !errors.Is(err, impl.ErrWrongKey) {
		t.Fatalf("wrong key error = %v, want ErrWrongKey", err)
	}
	if got := k.KeyUses("key-a"); got != 2 {
		t.Fatalf("KeyUses(key-a) = %d, want the key untouched", got)
	}
	if got := k.DoorState("door-a"); got != impl.DoorLocked {
		t.Fatalf("door state = %q, want locked", got)
	}
}

func TestUseKeyRejectsUnknownAndExhausted(t *testing.T) {
	k := newTestKeyring(t, testDungeonConfig())
	addDoor(t, k, "door-a", "floor-1", "iron", false)
	addKey(t, k, "key-a", "iron", 1)
	if _, err := k.UseKey("door-missing", "key-a"); !errors.Is(err, impl.ErrDoorNotFound) {
		t.Fatalf("unknown door error = %v, want ErrDoorNotFound", err)
	}
	if _, err := k.UseKey("door-a", "key-missing"); !errors.Is(err, impl.ErrKeyNotFound) {
		t.Fatalf("unknown key error = %v, want ErrKeyNotFound", err)
	}
	if _, err := k.UseKey("door-a", "key-a"); err != nil {
		t.Fatalf("UseKey failed: %v", err)
	}
	if _, err := k.UseKey("door-a", "key-a"); !errors.Is(err, impl.ErrDoorOpen) {
		t.Fatalf("open door error = %v, want ErrDoorOpen", err)
	}
	addDoor(t, k, "door-b", "floor-1", "iron", false)
	if _, err := k.UseKey("door-b", "key-a"); !errors.Is(err, impl.ErrKeyExhausted) {
		t.Fatalf("exhausted key error = %v, want ErrKeyExhausted", err)
	}
}

func TestDoorCapacityEnforcedAndReleased(t *testing.T) {
	cfg := testDungeonConfig()
	cfg.MaxDoors = 2
	k := newTestKeyring(t, cfg)
	addDoor(t, k, "door-a", "floor-1", "iron", false)
	addDoor(t, k, "door-b", "floor-1", "iron", false)
	if _, err := k.AddDoor("door-c", "floor-1", "iron", false); !errors.Is(err, impl.ErrDoorCap) {
		t.Fatalf("door over capacity error = %v, want ErrDoorCap", err)
	}
	if err := k.RemoveDoor("door-a"); err != nil {
		t.Fatalf("RemoveDoor failed: %v", err)
	}
	addDoor(t, k, "door-c", "floor-1", "iron", false)
	if got := k.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want 2 after the slot was released", got)
	}
}

func TestKeyCapacityAndUsesEnforced(t *testing.T) {
	cfg := testDungeonConfig()
	cfg.MaxKeys = 1
	cfg.MaxKeyUses = 2
	k := newTestKeyring(t, cfg)
	if _, err := k.AddKey("key-a", "iron", 3); !errors.Is(err, impl.ErrKeyUses) {
		t.Fatalf("oversized key error = %v, want ErrKeyUses", err)
	}
	addKey(t, k, "key-a", "iron", 2)
	if _, err := k.AddKey("key-b", "iron", 1); !errors.Is(err, impl.ErrKeyCap) {
		t.Fatalf("key over capacity error = %v, want ErrKeyCap", err)
	}
	if err := k.RemoveKey("key-a"); err != nil {
		t.Fatalf("RemoveKey failed: %v", err)
	}
	addKey(t, k, "key-b", "iron", 1)
	if got := len(k.Keys()); got != 1 {
		t.Fatalf("len(Keys()) = %d, want 1 after the slot was released", got)
	}
}

func TestSnapshotRestoresDoorsAndKeys(t *testing.T) {
	k := newTestKeyring(t, testDungeonConfig())
	addDoor(t, k, "door-a", "floor-1", "iron", false)
	addDoor(t, k, "door-b", "floor-2", "rune", true)
	addKey(t, k, "key-a", "iron", 3)
	if _, err := k.UseKey("door-a", "key-a"); err != nil {
		t.Fatalf("UseKey failed: %v", err)
	}
	data, err := k.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewDungeonKeyring(testDungeonConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	door, ok := restored.Door("door-a")
	if !ok || door.State != impl.DoorOpen || door.Generation == 0 {
		t.Fatalf("restored door = %+v/%v, want the open door", door, ok)
	}
	if got := restored.KeyUses("key-a"); got != 2 {
		t.Fatalf("restored KeyUses(key-a) = %d, want 2", got)
	}
	if got := restored.DoorState("door-b"); got != impl.DoorSealed {
		t.Fatalf("restored door-b state = %q, want sealed", got)
	}
	if got := restored.Stats().Unlocks; got != 1 {
		t.Fatalf("restored unlocks = %d, want 1", got)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	k := newTestKeyring(t, testDungeonConfig())
	addDoor(t, k, "door-a", "floor-1", "iron", false)
	addKey(t, k, "key-a", "iron", 2)
	data, err := k.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := k.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := k.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := k.Restore([]byte("{not-dungeon")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if got := k.KeyUses("key-a"); got != 2 {
		t.Fatalf("KeyUses(key-a) = %d, want the original 2", got)
	}
	if got := k.DoorState("door-a"); got != impl.DoorLocked {
		t.Fatalf("door state after rejected restore = %q, want locked", got)
	}
}

func TestConcurrentUseKeyDifferentDoors(t *testing.T) {
	cfg := testDungeonConfig()
	cfg.MaxDoors = 16
	cfg.MaxKeys = 16
	k := newTestKeyring(t, cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		addDoor(t, k, fmt.Sprintf("door-c%02d", i), "floor-1", "iron", false)
		addKey(t, k, fmt.Sprintf("key-c%02d", i), "iron", 1)
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = k.UseKey(fmt.Sprintf("door-c%02d", i), fmt.Sprintf("key-c%02d", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("unlock %d failed: %v", i, err)
		}
	}
	if got := k.Stats().Unlocks; got != workers {
		t.Fatalf("Stats().Unlocks = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		if !k.IsOpen(fmt.Sprintf("door-c%02d", i)) {
			t.Fatalf("door %d not open after concurrent unlocks", i)
		}
		if got := k.KeyUses(fmt.Sprintf("key-c%02d", i)); got != 0 {
			t.Fatalf("key %d uses = %d, want 0", i, got)
		}
	}
}
