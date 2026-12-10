package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-object-pool-generation"
)

func testPoolConfig() impl.PoolConfig {
	return impl.PoolConfig{
		MaxPools:    8,
		MaxObjects:  16,
		EvictBudget: 4,
	}
}

func newPoolBoard(t *testing.T, cfg impl.PoolConfig) *impl.PoolBoard {
	t.Helper()
	return impl.NewPoolBoard(cfg)
}

func loadPoolScene(t *testing.T, board *impl.PoolBoard, sceneID string) impl.SceneView {
	t.Helper()
	scene, err := board.LoadScene(sceneID)
	if err != nil {
		t.Fatalf("LoadScene(%s): %v", sceneID, err)
	}
	return scene
}

func createPool(t *testing.T, board *impl.PoolBoard, poolID string, capacity int) impl.PoolView {
	t.Helper()
	pool, err := board.CreatePool(poolID, capacity)
	if err != nil {
		t.Fatalf("CreatePool(%s, %d): %v", poolID, capacity, err)
	}
	return pool
}

func acquirePoolObject(t *testing.T, board *impl.PoolBoard, poolID string) impl.LeaseView {
	t.Helper()
	lease, err := board.Acquire(poolID, board.Generation())
	if err != nil {
		t.Fatalf("Acquire(%s): %v", poolID, err)
	}
	return lease
}

func releasePoolObject(t *testing.T, board *impl.PoolBoard, poolID, objectID string, generation uint64) {
	t.Helper()
	if err := board.Release(poolID, objectID, generation); err != nil {
		t.Fatalf("Release(%s, %s, %d): %v", poolID, objectID, generation, err)
	}
}

func poolStats(t *testing.T, board *impl.PoolBoard) impl.PoolStats {
	t.Helper()
	return board.Stats()
}

func TestNewPoolBoardStartsEmpty(t *testing.T) {
	cfg := testPoolConfig()
	board := newPoolBoard(t, cfg)
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh board", got)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh board", got)
	}
	if _, ok := board.Scene(); ok {
		t.Fatal("Scene reported a scene on a fresh board")
	}
	if got := board.Pools(); len(got) != 0 {
		t.Fatalf("Pools() = %+v, want no pools", got)
	}
	if got := board.Quarantined(); len(got) != 0 {
		t.Fatalf("Quarantined() = %+v, want none", got)
	}
	if got := board.EvictPending(); got != 0 {
		t.Fatalf("EvictPending() = %d, want 0", got)
	}
	if _, ok := board.Pool("pool-a"); ok {
		t.Fatal("Pool reported a pool that was never created")
	}
	if _, ok := board.Object("object-a"); ok {
		t.Fatal("Object reported an object that was never leased")
	}
	if _, ok := board.SceneOf("object-a"); ok {
		t.Fatal("SceneOf reported an object that was never leased")
	}
	stats := poolStats(t, board)
	if stats.Pools != 0 || stats.Objects != 0 || stats.Acquires != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty board at generation 1", stats)
	}
	scene := loadPoolScene(t, board, "scene-a")
	if scene.SceneID != "scene-a" || scene.Generation != 2 || scene.Pools != 0 || scene.Objects != 0 {
		t.Fatalf("LoadScene = %+v, want scene-a at generation 2", scene)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() after LoadScene = %d, want 2", got)
	}
	if got := board.Revision(); got != 1 {
		t.Fatalf("Revision() after LoadScene = %d, want 1", got)
	}
	if got, ok := board.Scene(); !ok || got.SceneID != "scene-a" {
		t.Fatalf("Scene() = %+v/%v, want scene-a", got, ok)
	}
}

func TestConfigureAppliesBounds(t *testing.T) {
	board := newPoolBoard(t, testPoolConfig())
	loadPoolScene(t, board, "scene-a")
	createPool(t, board, "pool-a", 2)
	wider := impl.PoolConfig{MaxPools: 16, MaxObjects: 32, EvictBudget: 8}
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := board.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3 after a scene, a pool and a configuration", got)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 because configuration leaves the scene generation alone", got)
	}
	if got := board.Pools(); len(got) != 1 {
		t.Fatalf("Pools() = %+v, want the pool preserved", got)
	}
	narrow := wider
	narrow.MaxPools = 1
	narrow.MaxObjects = 1
	narrow.EvictBudget = 2
	if err := board.Configure(narrow); err != nil {
		t.Fatalf("Configure narrow: %v", err)
	}
	if got := board.Revision(); got != 4 {
		t.Fatalf("Revision() = %d, want 4 after the second configuration", got)
	}
	if _, err := board.CreatePool("pool-b", 1); !errors.Is(err, impl.ErrPoolLimit) {
		t.Fatalf("CreatePool beyond the narrowed pool bound = %v, want ErrPoolLimit", err)
	}
	if got := board.Pools(); len(got) != 1 {
		t.Fatalf("Pools() = %+v, want the accepted pool only", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testPoolConfig()
	board := newPoolBoard(t, cfg)
	cases := []struct {
		name string
		cfg  impl.PoolConfig
	}{
		{"zero pools", impl.PoolConfig{MaxPools: 0, MaxObjects: 4, EvictBudget: 2}},
		{"negative objects", impl.PoolConfig{MaxPools: 4, MaxObjects: -1, EvictBudget: 2}},
		{"zero budget", impl.PoolConfig{MaxPools: 4, MaxObjects: 4, EvictBudget: 0}},
		{"negative budget", impl.PoolConfig{MaxPools: 4, MaxObjects: 4, EvictBudget: -3}},
	}
	for _, testCase := range cases {
		if err := board.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.EvictBudget = 8
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted configuration", got)
	}
}

func TestLoadSceneAndCreatePool(t *testing.T) {
	board := newPoolBoard(t, testPoolConfig())
	if _, err := board.CreatePool("pool-a", 2); !errors.Is(err, impl.ErrNoScene) {
		t.Fatalf("CreatePool before a scene = %v, want ErrNoScene", err)
	}
	if _, err := board.LoadScene(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("LoadScene with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	first := loadPoolScene(t, board, "scene-a")
	if first.SceneID != "scene-a" || first.Generation != 2 || first.Pools != 0 || first.Objects != 0 {
		t.Fatalf("LoadScene = %+v, want scene-a at generation 2", first)
	}
	again := loadPoolScene(t, board, "scene-a")
	if again.Generation != 2 {
		t.Fatalf("repeated LoadScene = %+v, want generation 2 unchanged", again)
	}
	if got := board.Revision(); got != 1 {
		t.Fatalf("Revision() after the repeated load = %d, want 1", got)
	}
	pool := createPool(t, board, "pool-a", 4)
	if pool.PoolID != "pool-a" || pool.Capacity != 4 || pool.Generation != 2 || pool.Idle != 0 || pool.Leased != 0 {
		t.Fatalf("CreatePool = %+v, want an empty pool at generation 2", pool)
	}
	createPool(t, board, "pool-b", 2)
	if got := board.Pools(); len(got) != 2 || got[0].PoolID != "pool-a" || got[1].PoolID != "pool-b" {
		t.Fatalf("Pools() = %+v, want ascending identifiers", got)
	}
	scene, ok := board.Scene()
	if !ok || scene.SceneID != "scene-a" || scene.Pools != 2 || scene.Objects != 0 {
		t.Fatalf("Scene() = %+v/%v, want two pools and no objects", scene, ok)
	}
	if got := board.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
	second := loadPoolScene(t, board, "scene-b")
	if second.SceneID != "scene-b" || second.Generation != 3 || second.Pools != 2 || second.Objects != 0 {
		t.Fatalf("LoadScene = %+v, want scene-b at generation 3", second)
	}
	stats := poolStats(t, board)
	if stats.Pools != 2 || stats.SceneLoads != 2 || stats.Objects != 0 || stats.Generation != 3 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want two pools and two accepted scene loads", stats)
	}
}

func TestAcquireReleaseUse(t *testing.T) {
	board := newPoolBoard(t, testPoolConfig())
	loadPoolScene(t, board, "scene-a")
	createPool(t, board, "pool-a", 2)
	lease := acquirePoolObject(t, board, "pool-a")
	if lease.PoolID != "pool-a" || lease.SceneID != "scene-a" || lease.Generation != 2 || lease.Revision != 3 || lease.ObjectID == "" {
		t.Fatalf("Acquire = %+v, want a lease of scene-a at generation 2", lease)
	}
	used, err := board.Use(lease.ObjectID, board.Generation())
	if err != nil {
		t.Fatalf("Use: %v", err)
	}
	if used.ObjectID != lease.ObjectID || used.SceneID != "scene-a" || !used.Leased || used.Generation != 2 {
		t.Fatalf("Use = %+v, want the leased object", used)
	}
	if got := board.Revision(); got != 3 {
		t.Fatalf("Revision() after Use = %d, want 3 because use does not change the board", got)
	}
	releasePoolObject(t, board, "pool-a", lease.ObjectID, 2)
	stored, ok := board.Object(lease.ObjectID)
	if !ok || stored.Leased {
		t.Fatalf("Object after release = %+v/%v, want an idle object", stored, ok)
	}
	if _, err := board.Use(lease.ObjectID, board.Generation()); !errors.Is(err, impl.ErrNotLeased) {
		t.Fatalf("Use after release = %v, want ErrNotLeased", err)
	}
	second := acquirePoolObject(t, board, "pool-a")
	if second.ObjectID != lease.ObjectID {
		t.Fatalf("Acquire after release = %s, want the same idle object %s", second.ObjectID, lease.ObjectID)
	}
	releasePoolObject(t, board, "pool-a", second.ObjectID, 2)
	pool, ok := board.Pool("pool-a")
	if !ok || pool.Capacity != 2 || pool.Idle != 1 || pool.Leased != 0 || pool.Reserved != 0 || pool.Quarantined != 0 {
		t.Fatalf("Pool(pool-a) = %+v/%v, want one idle object", pool, ok)
	}
	stats := poolStats(t, board)
	if stats.Objects != 1 || stats.Acquires != 2 || stats.Releases != 2 || stats.Uses != 1 || stats.Creates != 1 || stats.Revision != 6 {
		t.Fatalf("Stats() = %+v, want two acquires, two releases and one object", stats)
	}
}

func TestReserveAndCommit(t *testing.T) {
	board := newPoolBoard(t, testPoolConfig())
	loadPoolScene(t, board, "scene-a")
	createPool(t, board, "pool-a", 1)
	reservation, err := board.Reserve("pool-a", board.Generation())
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if reservation.PoolID != "pool-a" || reservation.SceneID != "scene-a" || reservation.Generation != 2 || reservation.ObjectID == "" || reservation.Revision != 3 {
		t.Fatalf("Reserve = %+v, want a reservation of scene-a at generation 2", reservation)
	}
	lease, err := board.CommitAcquire(reservation)
	if err != nil {
		t.Fatalf("CommitAcquire: %v", err)
	}
	if lease.ObjectID != reservation.ObjectID || lease.SceneID != "scene-a" || lease.Revision != 4 {
		t.Fatalf("CommitAcquire = %+v, want the reserved object at revision 4", lease)
	}
	if _, err := board.Use(lease.ObjectID, board.Generation()); err != nil {
		t.Fatalf("Use: %v", err)
	}
	releasePoolObject(t, board, "pool-a", lease.ObjectID, 2)
	second, err := board.Reserve("pool-a", board.Generation())
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if err := board.AbortReservation(second); err != nil {
		t.Fatalf("AbortReservation: %v", err)
	}
	if _, err := board.CommitAcquire(second); !errors.Is(err, impl.ErrReservationUnknown) {
		t.Fatalf("CommitAcquire after abort = %v, want ErrReservationUnknown", err)
	}
	third, err := board.Reserve("pool-a", board.Generation())
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	loadPoolScene(t, board, "scene-b")
	if _, err := board.CommitAcquire(third); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("CommitAcquire after a scene change = %v, want ErrStaleGeneration", err)
	}
	if err := board.AbortReservation(third); err != nil {
		t.Fatalf("AbortReservation after the scene change: %v", err)
	}
	createPool(t, board, "pool-b", 1)
	freshLease := acquirePoolObject(t, board, "pool-b")
	if freshLease.SceneID != "scene-b" || freshLease.Generation != 3 {
		t.Fatalf("Acquire in the new scene = %+v, want scene-b at generation 3", freshLease)
	}
	stats := poolStats(t, board)
	if stats.Commits != 1 || stats.Acquires != 2 || stats.Releases != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one commit, two acquires and two rejections", stats)
	}
}

func TestFreeReclaimsOwnGeneration(t *testing.T) {
	board := newPoolBoard(t, testPoolConfig())
	loadPoolScene(t, board, "scene-a")
	createPool(t, board, "pool-a", 2)
	lease := acquirePoolObject(t, board, "pool-a")
	releasePoolObject(t, board, "pool-a", lease.ObjectID, 2)
	loadPoolScene(t, board, "scene-b")
	if got := board.EvictPending(); got != 1 {
		t.Fatalf("EvictPending() = %d, want the released object quarantined", got)
	}
	report, err := board.Free("pool-a")
	if err != nil {
		t.Fatalf("Free: %v", err)
	}
	if report.SceneID != "scene-b" || report.Generation != 3 || report.Quarantined != 0 || len(report.Reclaimed) != 1 || report.Reclaimed[0] != lease.ObjectID {
		t.Fatalf("Free = %+v, want the released object reclaimed into scene-b", report)
	}
	relabelled, ok := board.SceneOf(lease.ObjectID)
	if !ok || relabelled.SceneID != "scene-b" || relabelled.Generation != 3 || relabelled.Leased {
		t.Fatalf("SceneOf after Free = %+v/%v, want the object relabelled to scene-b", relabelled, ok)
	}
	pool, ok := board.Pool("pool-a")
	if !ok || pool.Idle != 1 || pool.Quarantined != 0 || pool.Leased != 0 {
		t.Fatalf("Pool(pool-a) after Free = %+v/%v, want the reclaimed idle object", pool, ok)
	}
	reused := acquirePoolObject(t, board, "pool-a")
	if reused.ObjectID != lease.ObjectID || reused.SceneID != "scene-b" || reused.Generation != 3 {
		t.Fatalf("Acquire after Free = %+v, want the reclaimed object in scene-b", reused)
	}
	releasePoolObject(t, board, "pool-a", reused.ObjectID, 3)
	stats := poolStats(t, board)
	if stats.Reclaims != 1 || stats.Acquires != 2 || stats.Releases != 2 {
		t.Fatalf("Stats() = %+v, want one reclaim and two leases", stats)
	}
}

func TestAcquireRejectsInvalid(t *testing.T) {
	board := newPoolBoard(t, testPoolConfig())
	loadPoolScene(t, board, "scene-a")
	if _, err := board.Acquire("", board.Generation()); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Acquire with an empty pool = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Acquire("pool-x", board.Generation()); !errors.Is(err, impl.ErrPoolUnknown) {
		t.Fatalf("Acquire on an unknown pool = %v, want ErrPoolUnknown", err)
	}
	createPool(t, board, "pool-a", 1)
	lease := acquirePoolObject(t, board, "pool-a")
	if _, err := board.Acquire("pool-a", board.Generation()); !errors.Is(err, impl.ErrPoolExhausted) {
		t.Fatalf("Acquire from a full pool = %v, want ErrPoolExhausted", err)
	}
	if err := board.Release("pool-x", lease.ObjectID, 2); !errors.Is(err, impl.ErrPoolUnknown) {
		t.Fatalf("Release on an unknown pool = %v, want ErrPoolUnknown", err)
	}
	if err := board.Release("pool-a", "object-x", 2); !errors.Is(err, impl.ErrObjectUnknown) {
		t.Fatalf("Release of an unknown object = %v, want ErrObjectUnknown", err)
	}
	if err := board.Release("pool-a", lease.ObjectID, 1); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("Release under the wrong generation = %v, want ErrStaleGeneration", err)
	}
	if _, err := board.Use("object-x", board.Generation()); !errors.Is(err, impl.ErrObjectUnknown) {
		t.Fatalf("Use of an unknown object = %v, want ErrObjectUnknown", err)
	}
	if _, err := board.Use(lease.ObjectID, 1); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("Use under the wrong generation = %v, want ErrStaleGeneration", err)
	}
	releasePoolObject(t, board, "pool-a", lease.ObjectID, 2)
	if _, err := board.Use(lease.ObjectID, board.Generation()); !errors.Is(err, impl.ErrNotLeased) {
		t.Fatalf("Use of a released object = %v, want ErrNotLeased", err)
	}
	stats := poolStats(t, board)
	if stats.Acquires != 1 || stats.Releases != 1 || stats.Rejected != 9 {
		t.Fatalf("Stats() = %+v, want one acquire, one release and nine rejections", stats)
	}
}

func TestCreatePoolRejectsInvalid(t *testing.T) {
	cfg := testPoolConfig()
	cfg.MaxPools = 2
	board := newPoolBoard(t, cfg)
	if _, err := board.CreatePool("pool-a", 2); !errors.Is(err, impl.ErrNoScene) {
		t.Fatalf("CreatePool before a scene = %v, want ErrNoScene", err)
	}
	loadPoolScene(t, board, "scene-a")
	if _, err := board.CreatePool("", 2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CreatePool with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.CreatePool("pool-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CreatePool with a zero capacity = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.CreatePool("pool-a", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CreatePool with a negative capacity = %v, want ErrInvalidArgument", err)
	}
	createPool(t, board, "pool-a", 2)
	if _, err := board.CreatePool("pool-a", 2); !errors.Is(err, impl.ErrPoolExists) {
		t.Fatalf("CreatePool with a used identifier = %v, want ErrPoolExists", err)
	}
	createPool(t, board, "pool-b", 2)
	if _, err := board.CreatePool("pool-c", 2); !errors.Is(err, impl.ErrPoolLimit) {
		t.Fatalf("CreatePool beyond the pool bound = %v, want ErrPoolLimit", err)
	}
	stats := poolStats(t, board)
	if stats.Pools != 2 || stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want two pools and six rejections", stats)
	}
}

func TestRemovePool(t *testing.T) {
	board := newPoolBoard(t, testPoolConfig())
	loadPoolScene(t, board, "scene-a")
	createPool(t, board, "pool-a", 2)
	lease := acquirePoolObject(t, board, "pool-a")
	releasePoolObject(t, board, "pool-a", lease.ObjectID, 2)
	createPool(t, board, "pool-b", 1)
	if err := board.RemovePool("pool-x"); !errors.Is(err, impl.ErrPoolUnknown) {
		t.Fatalf("RemovePool on an unknown pool = %v, want ErrPoolUnknown", err)
	}
	if err := board.RemovePool("pool-a"); err != nil {
		t.Fatalf("RemovePool: %v", err)
	}
	if _, ok := board.Pool("pool-a"); ok {
		t.Fatal("Pool(pool-a) survived its removal")
	}
	if _, ok := board.Object(lease.ObjectID); ok {
		t.Fatal("Object survived the removal of its pool")
	}
	if got := board.Pools(); len(got) != 1 || got[0].PoolID != "pool-b" {
		t.Fatalf("Pools() after removal = %+v, want pool-b only", got)
	}
	createPool(t, board, "pool-a", 1)
	stats := poolStats(t, board)
	if stats.Pools != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two pools and one rejection", stats)
	}
}

func TestPoolAndObjectCapacity(t *testing.T) {
	cfg := testPoolConfig()
	cfg.MaxPools = 3
	cfg.MaxObjects = 2
	board := newPoolBoard(t, cfg)
	loadPoolScene(t, board, "scene-a")
	createPool(t, board, "pool-a", 2)
	createPool(t, board, "pool-b", 2)
	first := acquirePoolObject(t, board, "pool-a")
	second := acquirePoolObject(t, board, "pool-a")
	if first.ObjectID == second.ObjectID {
		t.Fatal("two acquires returned the same object")
	}
	if _, err := board.Acquire("pool-a", board.Generation()); !errors.Is(err, impl.ErrPoolExhausted) {
		t.Fatalf("Acquire beyond the pool capacity = %v, want ErrPoolExhausted", err)
	}
	if _, err := board.Acquire("pool-b", board.Generation()); !errors.Is(err, impl.ErrObjectLimit) {
		t.Fatalf("Acquire beyond the object bound = %v, want ErrObjectLimit", err)
	}
	if err := board.RemovePool("pool-a"); err != nil {
		t.Fatalf("RemovePool: %v", err)
	}
	third := acquirePoolObject(t, board, "pool-b")
	if third.ObjectID == first.ObjectID || third.ObjectID == second.ObjectID {
		t.Fatal("the new pool reused an object from the removed pool")
	}
	createPool(t, board, "pool-c", 1)
	createPool(t, board, "pool-d", 1)
	if _, err := board.CreatePool("pool-e", 1); !errors.Is(err, impl.ErrPoolLimit) {
		t.Fatalf("CreatePool beyond the pool bound = %v, want ErrPoolLimit", err)
	}
	stats := poolStats(t, board)
	if stats.Pools != 3 || stats.Objects != 1 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want three pools, one object and three rejections", stats)
	}
}

func TestEvictRespectsBudget(t *testing.T) {
	cfg := testPoolConfig()
	cfg.MaxObjects = 8
	cfg.EvictBudget = 2
	board := newPoolBoard(t, cfg)
	loadPoolScene(t, board, "scene-a")
	createPool(t, board, "pool-a", 4)
	objectIDs := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		lease := acquirePoolObject(t, board, "pool-a")
		objectIDs = append(objectIDs, lease.ObjectID)
		releasePoolObject(t, board, "pool-a", lease.ObjectID, 2)
	}
	loadPoolScene(t, board, "scene-b")
	if got := board.EvictPending(); got != 3 {
		t.Fatalf("EvictPending() = %d, want 3", got)
	}
	generation := board.Generation()
	first, err := board.Evict("pool-a")
	if err != nil {
		t.Fatalf("Evict pass 1: %v", err)
	}
	if first.Examined != 2 || first.Evicted != 2 || first.Remaining != 1 || first.BudgetLeft != 0 || first.Generation != generation {
		t.Fatalf("Evict pass 1 = %+v, want two evicted and one remaining", first)
	}
	second, err := board.Evict("pool-a")
	if err != nil {
		t.Fatalf("Evict pass 2: %v", err)
	}
	if second.Examined != 1 || second.Evicted != 1 || second.Remaining != 0 || second.BudgetLeft != 1 {
		t.Fatalf("Evict pass 2 = %+v, want the last object evicted", second)
	}
	if got := board.EvictPending(); got != 0 {
		t.Fatalf("EvictPending() after the passes = %d, want 0", got)
	}
	pool, ok := board.Pool("pool-a")
	if !ok || pool.Idle != 3 || pool.Quarantined != 0 {
		t.Fatalf("Pool(pool-a) = %+v/%v, want three idle objects in the current scene", pool, ok)
	}
	for _, objectID := range objectIDs {
		stored, ok := board.SceneOf(objectID)
		if !ok || stored.SceneID != "scene-b" || stored.Generation != generation {
			t.Fatalf("SceneOf(%s) = %+v/%v, want the current scene", objectID, stored, ok)
		}
	}
	revision := board.Revision()
	empty, err := board.Evict("pool-a")
	if err != nil {
		t.Fatalf("empty Evict: %v", err)
	}
	if empty.Examined != 0 || empty.Evicted != 0 || empty.Remaining != 0 || empty.BudgetLeft != cfg.EvictBudget {
		t.Fatalf("empty Evict = %+v, want no work", empty)
	}
	if got := board.Revision(); got != revision {
		t.Fatalf("Revision() after the empty pass = %d, want %d", got, revision)
	}
	stats := poolStats(t, board)
	if stats.Evictions != 2 || stats.Reclaims != 0 || stats.Objects != 3 {
		t.Fatalf("Stats() = %+v, want two eviction passes over three objects", stats)
	}
}

func TestSnapshotRoundTripKeepsPool(t *testing.T) {
	cfg := testPoolConfig()
	board := newPoolBoard(t, cfg)
	loadPoolScene(t, board, "scene-a")
	createPool(t, board, "pool-a", 3)
	first := acquirePoolObject(t, board, "pool-a")
	second := acquirePoolObject(t, board, "pool-a")
	releasePoolObject(t, board, "pool-a", first.ObjectID, 2)
	createPool(t, board, "pool-b", 2)
	third := acquirePoolObject(t, board, "pool-b")
	if third.SceneID != "scene-a" || third.Generation != 2 {
		t.Fatalf("Acquire from the second pool = %+v, want scene-a at generation 2", third)
	}
	data, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewPoolBoard(impl.PoolConfig{MaxPools: 1, MaxObjects: 1, EvictBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 2 {
		t.Fatalf("Generation() after restore = %d, want 2", got)
	}
	if got := fresh.Revision(); got != 7 {
		t.Fatalf("Revision() after restore = %d, want 7", got)
	}
	scene, ok := fresh.Scene()
	if !ok || scene.SceneID != "scene-a" || scene.Pools != 2 || scene.Objects != 3 {
		t.Fatalf("Scene() after restore = %+v/%v, want scene-a with two pools", scene, ok)
	}
	if got := fresh.Pools(); len(got) != 2 {
		t.Fatalf("Pools() after restore = %+v, want two pools", got)
	}
	idle, ok := fresh.Object(first.ObjectID)
	if !ok || idle.Leased {
		t.Fatalf("Object(first) after restore = %+v/%v, want an idle object", idle, ok)
	}
	leased, ok := fresh.Object(second.ObjectID)
	if !ok || !leased.Leased {
		t.Fatalf("Object(second) after restore = %+v/%v, want a leased object", leased, ok)
	}
	if _, err := fresh.Use(second.ObjectID, fresh.Generation()); err != nil {
		t.Fatalf("Use after restore: %v", err)
	}
	if err := fresh.Release("pool-a", second.ObjectID, 2); err != nil {
		t.Fatalf("Release after restore: %v", err)
	}
	reused := acquirePoolObject(t, fresh, "pool-a")
	if reused.ObjectID != first.ObjectID && reused.ObjectID != second.ObjectID {
		t.Fatalf("Acquire after restore = %s, want an object of the restored pool", reused.ObjectID)
	}
	if reused.SceneID != "scene-a" || reused.Generation != 2 {
		t.Fatalf("Acquire after restore = %+v, want scene-a at generation 2", reused)
	}
	stats := fresh.Stats()
	if stats.Pools != 2 || stats.Objects != 3 || stats.Acquires != 4 || stats.Releases != 2 || stats.Uses != 1 {
		t.Fatalf("Stats() after restore = %+v, want the restored board with four acquires", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	board := newPoolBoard(t, testPoolConfig())
	loadPoolScene(t, board, "scene-a")
	createPool(t, board, "pool-a", 2)
	lease := acquirePoolObject(t, board, "pool-a")
	good, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-pool-board-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := board.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := board.Pools(); len(got) != 1 {
			t.Fatalf("Pools() after rejected payload %d = %+v, want the live pool", i, got)
		}
		if got := board.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
		if got := board.Revision(); got != 3 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 3", i, got)
		}
		if stored, ok := board.Object(lease.ObjectID); !ok || !stored.Leased {
			t.Fatalf("Object after rejected payload %d = %+v/%v, want the live lease", i, stored, ok)
		}
	}
	createPool(t, board, "pool-b", 1)
	stats := poolStats(t, board)
	if stats.Pools != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live board untouched", stats)
	}
}

func TestParallelAcquireSeparatePools(t *testing.T) {
	cfg := testPoolConfig()
	cfg.MaxPools = 8
	cfg.MaxObjects = 8
	board := newPoolBoard(t, cfg)
	loadPoolScene(t, board, "scene-a")
	for i := 0; i < 6; i++ {
		createPool(t, board, fmt.Sprintf("pool-%d", i), 1)
	}
	generation := board.Generation()
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	leases := make(chan impl.LeaseView, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			poolID := fmt.Sprintf("pool-%d", index)
			lease, err := board.Acquire(poolID, generation)
			if err != nil {
				failures <- fmt.Errorf("Acquire(%s): %w", poolID, err)
				return
			}
			leases <- lease
		}(i)
	}
	wg.Wait()
	close(failures)
	close(leases)
	for err := range failures {
		t.Fatalf("parallel acquire: %v", err)
	}
	seen := make(map[string]struct{})
	for lease := range leases {
		if lease.SceneID != "scene-a" || lease.Generation != generation {
			t.Fatalf("lease = %+v, want scene-a at generation %d", lease, generation)
		}
		if _, ok := seen[lease.ObjectID]; ok {
			t.Fatalf("object %s was leased twice", lease.ObjectID)
		}
		seen[lease.ObjectID] = struct{}{}
	}
	if len(seen) != 6 {
		t.Fatalf("leased %d distinct objects, want 6", len(seen))
	}
	stats := poolStats(t, board)
	if stats.Acquires != 6 || stats.Creates != 6 || stats.Objects != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent leases", stats)
	}
}
