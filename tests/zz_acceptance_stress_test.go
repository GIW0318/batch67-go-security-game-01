package task_test

import (
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-sys-22"
)

func zzRandomValidMap(rng *rand.Rand, ranges int) impl.IDMap {
	result := impl.IDMap{Ranges: make([]impl.IDMapRange, 0, ranges)}
	containerCursor := uint32(0)
	hostCursor := uint32(1_000_000)
	for i := 0; i < ranges; i++ {
		length := uint32(1 + rng.Intn(24))
		containerStart := containerCursor + uint32(rng.Intn(7))
		hostStart := hostCursor + uint32(rng.Intn(7))
		result.Ranges = append(result.Ranges, impl.IDMapRange{
			ContainerID: containerStart,
			HostID:      hostStart,
			Length:      length,
		})
		containerCursor = containerStart + length + uint32(rng.Intn(5))
		hostCursor = hostStart + length + uint32(rng.Intn(5))
	}
	return result
}

func zzBadMaps() []impl.IDMap {
	rng := rand.New(rand.NewSource(77200))
	maps := []impl.IDMap{
		{},
		{Ranges: []impl.IDMapRange{{ContainerID: 0, HostID: 0, Length: 0}}},
		{Ranges: make([]impl.IDMapRange, 9)},
		{Ranges: []impl.IDMapRange{
			{ContainerID: 0, HostID: 1000, Length: 10},
			{ContainerID: 5, HostID: 2000, Length: 10},
		}},
		{Ranges: []impl.IDMapRange{
			{ContainerID: 0, HostID: 1000, Length: 10},
			{ContainerID: 20, HostID: 1005, Length: 10},
		}},
		{Ranges: []impl.IDMapRange{{ContainerID: ^uint32(0) - 3, HostID: 0, Length: 8}}},
		{Ranges: []impl.IDMapRange{{ContainerID: 0, HostID: ^uint32(0) - 3, Length: 8}}},
	}
	for i := 0; i < 120; i++ {
		valid := zzRandomValidMap(rng, 2+rng.Intn(6))
		switch i % 5 {
		case 0:
			valid.Ranges[1].ContainerID = valid.Ranges[0].ContainerID
		case 1:
			valid.Ranges[1].HostID = valid.Ranges[0].HostID
		case 2:
			valid.Ranges[0].Length = 0
		case 3:
			valid.Ranges[0].ContainerID = ^uint32(0) - 2
			valid.Ranges[0].Length = 8
		case 4:
			valid.Ranges = append(valid.Ranges, impl.IDMapRange{
				ContainerID: valid.Ranges[0].ContainerID,
				HostID:      valid.Ranges[0].HostID,
				Length:      1,
			})
		}
		maps = append(maps, valid)
	}
	return maps
}

func TestZZAcceptanceMappingRoundTripZeroOffset(t *testing.T) {
	g := newTestGate(t)
	rng := rand.New(rand.NewSource(2200))
	maps := []impl.IDMap{baseUIDMap(), baseGIDMap(), zzRandomValidMap(rng, 8), zzRandomValidMap(rng, 1)}
	checked := 0
	offsets := 0
	for _, m := range maps {
		if err := g.ValidateIDMap(m); err != nil {
			t.Fatalf("generated valid map rejected: %v: %+v", err, m)
		}
		for _, r := range m.Ranges {
			for offset := uint32(0); offset < r.Length; offset++ {
				containerID := r.ContainerID + offset
				hostID := r.HostID + offset
				gotHost, err := g.TranslateToHost(m, containerID)
				if err != nil {
					t.Fatalf("TranslateToHost(%d) failed: %v", containerID, err)
				}
				gotContainer, err := g.TranslateToContainer(m, hostID)
				if err != nil {
					t.Fatalf("TranslateToContainer(%d) failed: %v", hostID, err)
				}
				checked++
				if gotHost != hostID || gotContainer != containerID {
					offsets++
					t.Fatalf("round-trip offset at range %+v offset %d: host=%d want %d, container=%d want %d",
						r, offset, gotHost, hostID, gotContainer, containerID)
				}
			}
		}
	}
	t.Logf("mapping round trips checked=%d offsets=%d", checked, offsets)
	if offsets != 0 {
		t.Fatalf("mapping round-trip offsets = %d, want 0", offsets)
	}
}

func TestZZAcceptanceInvalidMapsRejected100Percent(t *testing.T) {
	g := newTestGate(t)
	badMaps := zzBadMaps()
	for i, m := range badMaps {
		if err := g.ValidateIDMap(m); err == nil {
			t.Fatalf("bad map #%d accepted: %+v", i, m)
		}
	}

	mountGate := newTestGate(t)
	before := mountGate.Stats().MappingRejected
	for i, m := range badMaps[:80] {
		cfg := testMountConfig(fmt.Sprintf("/srv/zz-bad-uid-%03d", i))
		cfg.UIDMap = m
		cfg.GIDMap = baseGIDMap()
		if _, err := mountGate.Mount(cfg); err == nil {
			t.Fatalf("Mount accepted bad UID map #%d", i)
		}
		if count := mountGate.MountCount(); count != 0 {
			t.Fatalf("mount table changed after bad map #%d: count=%d", i, count)
		}

		cfg = testMountConfig(fmt.Sprintf("/srv/zz-bad-gid-%03d", i))
		cfg.UIDMap = baseUIDMap()
		cfg.GIDMap = m
		if _, err := mountGate.Mount(cfg); err == nil {
			t.Fatalf("Mount accepted bad GID map #%d", i)
		}
		if count := mountGate.MountCount(); count != 0 {
			t.Fatalf("mount table changed after bad GID map #%d: count=%d", i, count)
		}
	}
	stats := mountGate.Stats()
	wantRejections := before + uint64(len(badMaps[:80])*2)
	if stats.MappingRejected != wantRejections {
		t.Fatalf("MappingRejected=%d, want %d", stats.MappingRejected, wantRejections)
	}
}

func TestZZAcceptanceChownPermissionMisjudgmentsZero(t *testing.T) {
	rng := rand.New(rand.NewSource(7720022))
	misjudgments := 0
	checks := 0
	for iteration := 0; iteration < 80; iteration++ {
		g := newTestGate(t)
		cfg := testMountConfig(fmt.Sprintf("/srv/zz-chown-%03d", iteration))
		cfg.Mode = 0o600
		id := mustMount(t, g, cfg)

		newUID := uint32(1000 + rng.Intn(5000))
		newGID := uint32(2000 + rng.Intn(5000))
		if err := g.Chown(id, 0, newUID, newGID); err != nil {
			t.Fatalf("first chown failed: %v", err)
		}
		info := mustMountInfo(t, g, id)
		if info.OwnerUID != newUID || info.OwnerGID != newGID ||
			info.HostOwnerUID != 100000+newUID || info.HostOwnerGID != 200000+newGID {
			t.Fatalf("bad converted ownership: %+v", info)
		}

		if d := mustCheck(t, g, impl.PermissionRequest{Mount: id, UID: newUID, GID: newGID, Op: impl.OpWrite}); !d.Allowed {
			misjudgments++
		}
		if d := mustCheck(t, g, impl.PermissionRequest{Mount: id, UID: 0, GID: 0, Op: impl.OpWrite}); d.Allowed {
			misjudgments++
		}

		for sample := 0; sample < 100; sample++ {
			uid := uint32(rng.Intn(65536))
			gid := uint32(rng.Intn(65536))
			d, err := g.CheckPermission(impl.PermissionRequest{Mount: id, UID: uid, GID: gid, Op: impl.OpWrite})
			if err != nil {
				t.Fatalf("random mapped check failed: %v", err)
			}
			checks++
			want := uid == newUID && gid == newGID
			if d.Allowed != want {
				misjudgments++
				t.Errorf("permission mismatch uid=%d gid=%d got=%v want=%v decision=%+v", uid, gid, d.Allowed, want, d)
			}
		}

		nextUID := newUID + uint32(1+rng.Intn(100))
		nextGID := newGID + uint32(1+rng.Intn(100))
		if err := g.Chown(id, newUID, nextUID, nextGID); err != nil {
			t.Fatalf("second chown failed: %v", err)
		}
		if d := mustCheck(t, g, impl.PermissionRequest{Mount: id, UID: newUID, GID: newGID, Op: impl.OpWrite}); d.Allowed {
			misjudgments++
		}
		if d := mustCheck(t, g, impl.PermissionRequest{Mount: id, UID: nextUID, GID: nextGID, Op: impl.OpWrite}); !d.Allowed {
			misjudgments++
		}
	}
	t.Logf("ownership checks=%d misjudgments=%d", checks, misjudgments)
	if misjudgments != 0 {
		t.Fatalf("ownership permission misjudgments=%d, want 0", misjudgments)
	}
}

func TestZZAcceptanceSameTarget64SingleWinnerRepeated(t *testing.T) {
	for round := 0; round < 20; round++ {
		g := newTestGate(t)
		const workers = 64
		start := make(chan struct{})
		var wg sync.WaitGroup
		var successes atomic.Int32
		var unexpected atomic.Int32
		var winner atomic.Uint64
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				id, err := g.Mount(testMountConfig(fmt.Sprintf("/srv/zz-same-%02d", round)))
				if err == nil {
					successes.Add(1)
					winner.Store(uint64(id))
					return
				}
				if !errors.Is(err, impl.ErrMountExists) {
					unexpected.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()
		if unexpected.Load() != 0 || successes.Load() != 1 {
			t.Fatalf("round %d: successes=%d unexpected=%d", round, successes.Load(), unexpected.Load())
		}
		if count := g.MountCount(); count != 1 {
			t.Fatalf("round %d count=%d want 1", round, count)
		}
		if err := g.Unmount(impl.MountID(winner.Load())); err != nil {
			t.Fatalf("round %d unmount winner: %v", round, err)
		}
		if count := g.MountCount(); count != 0 {
			t.Fatalf("round %d final count=%d want 0", round, count)
		}
	}
}

func TestZZAcceptanceDistinct64MountUnmountCycles(t *testing.T) {
	g := newTestGate(t)
	const workers = 64
	const cycles = 10
	var wg sync.WaitGroup
	var mu sync.Mutex
	ids := make(map[impl.MountID]struct{}, workers*cycles)
	errCh := make(chan error, workers*cycles)
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for cycle := 0; cycle < cycles; cycle++ {
				target := fmt.Sprintf("/srv/zz-cycle-%02d-%02d", worker, cycle)
				id, err := g.Mount(testMountConfig(target))
				if err != nil {
					errCh <- err
					return
				}
				mu.Lock()
				if _, exists := ids[id]; exists {
					mu.Unlock()
					errCh <- fmt.Errorf("duplicate mount id %d", id)
					return
				}
				ids[id] = struct{}{}
				mu.Unlock()
				if err := g.Unmount(id); err != nil {
					errCh <- err
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	if count := g.MountCount(); count != 0 {
		t.Fatalf("final count=%d want 0", count)
	}
	stats := g.Stats()
	want := uint64(workers * cycles)
	if stats.Mounted != want || stats.Unmounted != want {
		t.Fatalf("stats mounted/unmounted=%d/%d want %d/%d", stats.Mounted, stats.Unmounted, want, want)
	}
}

func TestZZAcceptanceMountTable256NeverExceededUnderConcurrency(t *testing.T) {
	g := newTestGate(t)
	initialIDs := make([]impl.MountID, 0, impl.DefaultMaxMounts)
	for i := 0; i < impl.DefaultMaxMounts; i++ {
		initialIDs = append(initialIDs, mustMount(t, g, testMountConfig(fmt.Sprintf("/srv/zz-cap-%03d", i))))
	}

	const workers = 64
	var wg sync.WaitGroup
	var fullRejections atomic.Int32
	var unexpected atomic.Int32
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, err := g.Mount(testMountConfig(fmt.Sprintf("/srv/zz-cap-concurrent-%02d", i)))
			if errors.Is(err, impl.ErrMountTableFull) {
				fullRejections.Add(1)
			} else if err != nil {
				unexpected.Add(1)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if fullRejections.Load() != workers || unexpected.Load() != 0 || g.MountCount() != 256 {
		t.Fatalf("full phase full=%d unexpected=%d count=%d", fullRejections.Load(), unexpected.Load(), g.MountCount())
	}

	for _, id := range initialIDs[:3] {
		if err := g.Unmount(id); err != nil {
			t.Fatal(err)
		}
	}
	var successes atomic.Int32
	var secondFull atomic.Int32
	start = make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, err := g.Mount(testMountConfig(fmt.Sprintf("/srv/zz-cap-refill-%02d", i)))
			if err == nil {
				successes.Add(1)
			} else if errors.Is(err, impl.ErrMountTableFull) {
				secondFull.Add(1)
			} else {
				unexpected.Add(1)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if successes.Load() != 3 || secondFull.Load() != workers-3 || unexpected.Load() != 0 {
		t.Fatalf("refill successes=%d full=%d unexpected=%d", successes.Load(), secondFull.Load(), unexpected.Load())
	}
	if count := g.MountCount(); count > impl.DefaultMaxMounts || count != 256 {
		t.Fatalf("count after concurrent refill=%d, must be exactly 256 and never exceed", count)
	}
}

func TestZZAcceptanceSharedCascadeConcurrentUnmount(t *testing.T) {
	g := newTestGate(t)
	const pairs = 32
	type pair struct{ a, b impl.MountID }
	pairsList := make([]pair, 0, pairs)
	for i := 0; i < pairs; i++ {
		a := mustMount(t, g, testMountConfig(fmt.Sprintf("/srv/zz-cascade-a-%02d", i)))
		b := mustMount(t, g, testMountConfig(fmt.Sprintf("/srv/zz-cascade-b-%02d", i)))
		if err := g.SetPropagation(a, impl.PropagationShared, b); err != nil {
			t.Fatal(err)
		}
		pairsList = append(pairsList, pair{a: a, b: b})
	}

	var wg sync.WaitGroup
	var nilResults atomic.Int32
	var notFoundResults atomic.Int32
	var unexpected atomic.Int32
	start := make(chan struct{})
	for _, p := range pairsList {
		for _, id := range []impl.MountID{p.a, p.b} {
			wg.Add(1)
			go func(id impl.MountID) {
				defer wg.Done()
				<-start
				err := g.Unmount(id)
				switch {
				case err == nil:
					nilResults.Add(1)
				case errors.Is(err, impl.ErrMountNotFound):
					notFoundResults.Add(1)
				default:
					unexpected.Add(1)
				}
			}(id)
		}
	}
	close(start)
	wg.Wait()

	if nilResults.Load() != int32(pairs) || notFoundResults.Load() != int32(pairs) || unexpected.Load() != 0 {
		t.Fatalf("cascade outcomes nil=%d notfound=%d unexpected=%d, want %d/%d/0",
			nilResults.Load(), notFoundResults.Load(), unexpected.Load(), pairs, pairs)
	}
	if count := g.MountCount(); count != 0 {
		t.Fatalf("count after cascade=%d want 0", count)
	}
	for _, p := range pairsList {
		if _, err := g.MountInfo(p.a); !errors.Is(err, impl.ErrMountNotFound) {
			t.Fatalf("peer a %d still visible: %v", p.a, err)
		}
		if _, err := g.MountInfo(p.b); !errors.Is(err, impl.ErrMountNotFound) {
			t.Fatalf("peer b %d still visible: %v", p.b, err)
		}
	}
}

func TestZZAcceptanceCorruptSnapshotsRollback100Percent(t *testing.T) {
	g := newTestGate(t)
	a := mustMount(t, g, testMountConfig("/srv/zz-snap-a"))
	bCfg := testMountConfig("/srv/zz-snap-b")
	bCfg.Mode = 0o600
	b := mustMount(t, g, bCfg)
	if err := g.Chown(b, 0, 2000, 2000); err != nil {
		t.Fatal(err)
	}
	if err := g.SetImmutable(b, 2000, true); err != nil {
		t.Fatal(err)
	}
	c := mustMount(t, g, testMountConfig("/srv/zz-snap-c"))
	if err := g.SetPropagation(a, impl.PropagationShared, c); err != nil {
		t.Fatal(err)
	}

	baseline := g.ListMounts()
	clean, err := g.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	corruptions := make([]impl.GateSnapshot, 0, 12)
	copySnapshot := func() impl.GateSnapshot {
		bad := clean
		bad.Mounts = append([]impl.MountInfo(nil), clean.Mounts...)
		return bad
	}
	bad := copySnapshot()
	bad.Mounts[1].ID = bad.Mounts[0].ID
	corruptions = append(corruptions, bad)

	bad = copySnapshot()
	bad.Mounts[0].UIDMap = impl.IDMap{}
	corruptions = append(corruptions, bad)

	bad = copySnapshot()
	bad.Mounts[1].GIDMap = impl.IDMap{Ranges: nil}
	corruptions = append(corruptions, bad)

	bad = copySnapshot()
	for i := 0; i < 254; i++ {
		extra := clean.Mounts[0]
		extra.ID = impl.MountID(1000 + i)
		extra.Target = fmt.Sprintf("/srv/zz-snap-extra-%d", i)
		extra.Peer = 0
		extra.Propagation = impl.PropagationPrivate
		bad.Mounts = append(bad.Mounts, extra)
	}
	corruptions = append(corruptions, bad)

	bad = copySnapshot()
	bad.Mounts[0].UIDMap.Ranges[0].ContainerID = ^uint32(0) - 2
	bad.Mounts[0].UIDMap.Ranges[0].Length = 8
	corruptions = append(corruptions, bad)

	bad = copySnapshot()
	bad.Mounts[0].UIDMap.Ranges = append([]impl.IDMapRange(nil), clean.Mounts[0].UIDMap.Ranges...)
	bad.Mounts[0].UIDMap.Ranges[1].HostID = bad.Mounts[0].UIDMap.Ranges[0].HostID
	corruptions = append(corruptions, bad)

	bad = copySnapshot()
	bad.Mounts[1].Target = clean.Mounts[0].Target
	corruptions = append(corruptions, bad)

	bad = copySnapshot()
	bad.Mounts[0].ID = 0
	corruptions = append(corruptions, bad)

	bad = copySnapshot()
	bad.Mounts[0].Peer = 999999
	corruptions = append(corruptions, bad)

	bad = copySnapshot()
	bad.Mounts[2].Peer = 0
	corruptions = append(corruptions, bad)

	bad = copySnapshot()
	bad.Mounts[1].HostOwnerUID = 123456
	corruptions = append(corruptions, bad)

	bad = copySnapshot()
	bad.Mounts[0].Propagation = impl.PropagationMode(99)
	corruptions = append(corruptions, bad)

	rollbacks := 0
	for round := 0; round < 5; round++ {
		for i, corrupted := range corruptions {
			if err := g.Restore(corrupted); !errors.Is(err, impl.ErrBadSnapshot) {
				t.Fatalf("corruption round %d case %d error=%v want ErrBadSnapshot", round, i, err)
			}
			rollbacks++
			if got := g.ListMounts(); !reflect.DeepEqual(got, baseline) {
				t.Fatalf("round %d case %d changed live table after failed restore", round, i)
			}
		}
	}
	if rollbacks != len(corruptions)*5 {
		t.Fatalf("rollbacks=%d want %d", rollbacks, len(corruptions)*5)
	}
}

func TestZZAcceptanceFlagsSurvivePropagationAndRestore(t *testing.T) {
	g := newTestGate(t)
	immutableCfg := testMountConfig("/srv/zz-flags-immutable")
	immutableCfg.Mode = 0o666
	a := mustMount(t, g, immutableCfg)
	appendCfg := testMountConfig("/srv/zz-flags-append")
	appendCfg.Mode = 0o666
	b := mustMount(t, g, appendCfg)

	if err := g.SetImmutable(a, 0, true); err != nil {
		t.Fatal(err)
	}
	if err := g.SetAppendOnly(b, 0, true); err != nil {
		t.Fatal(err)
	}
	if err := g.SetPropagation(a, impl.PropagationShared, b); err != nil {
		t.Fatal(err)
	}
	if info := mustMountInfo(t, g, a); !info.Immutable || info.Peer != b {
		t.Fatalf("immutable flag/link lost after propagation: %+v", info)
	}
	if info := mustMountInfo(t, g, b); !info.AppendOnly || info.Peer != a || info.Propagation != impl.PropagationShared {
		t.Fatalf("append flag/link lost after propagation: %+v", info)
	}
	if d := mustCheck(t, g, impl.PermissionRequest{Mount: a, UID: 0, GID: 0, Op: impl.OpWrite}); d.Allowed {
		t.Fatal("immutable write allowed after propagation")
	}
	if d := mustCheck(t, g, impl.PermissionRequest{Mount: b, UID: 0, GID: 0, Op: impl.OpAppend}); !d.Allowed {
		t.Fatal("append-only append denied after propagation")
	}
	if d := mustCheck(t, g, impl.PermissionRequest{Mount: b, UID: 0, GID: 0, Op: impl.OpWrite}); d.Allowed {
		t.Fatal("append-only write allowed after propagation")
	}

	snapshot, err := g.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Unmount(a); err != nil {
		t.Fatal(err)
	}
	if count := g.MountCount(); count != 0 {
		t.Fatalf("cascade unmount count=%d want 0", count)
	}
	if err := g.Restore(snapshot); err != nil {
		t.Fatal(err)
	}
	if info := mustMountInfo(t, g, a); !info.Immutable {
		t.Fatalf("immutable flag lost after restore: %+v", info)
	}
	if info := mustMountInfo(t, g, b); !info.AppendOnly {
		t.Fatalf("append flag lost after restore: %+v", info)
	}
	if d := mustCheck(t, g, impl.PermissionRequest{Mount: a, UID: 0, GID: 0, Op: impl.OpWrite}); d.Allowed {
		t.Fatal("immutable enforcement lost after restore")
	}
	if d := mustCheck(t, g, impl.PermissionRequest{Mount: b, UID: 0, GID: 0, Op: impl.OpAppend}); !d.Allowed {
		t.Fatal("append enforcement lost after restore")
	}
	if d := mustCheck(t, g, impl.PermissionRequest{Mount: b, UID: 0, GID: 0, Op: impl.OpWrite}); d.Allowed {
		t.Fatal("append-only write enforcement lost after restore")
	}
}

func TestZZAcceptanceConcurrentSnapshotCorruptionChaos(t *testing.T) {
	g := newTestGate(t)
	var wg sync.WaitGroup
	var unexpected atomic.Int64

	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				target := fmt.Sprintf("/srv/zz-chaos-mount-%d-%d", worker, i)
				id, err := g.Mount(testMountConfig(target))
				if err != nil {
					unexpected.Add(1)
					return
				}
				if err := g.Unmount(id); err != nil {
					unexpected.Add(1)
					return
				}
			}
		}(worker)
	}

	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				snapshot, err := g.Snapshot()
				if err != nil {
					unexpected.Add(1)
					return
				}
				bad := snapshot
				bad.Mounts = append(append([]impl.MountInfo(nil), snapshot.Mounts...), impl.MountInfo{ID: 0})
				if err := g.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
					unexpected.Add(1)
					return
				}
			}
		}()
	}
	wg.Wait()
	if unexpected.Load() != 0 {
		t.Fatalf("chaos unexpected errors=%d", unexpected.Load())
	}
	if count := g.MountCount(); count != 0 {
		t.Fatalf("chaos final count=%d want 0", count)
	}
	stats := g.Stats()
	if stats.Mounted != 1600 || stats.Unmounted != 1600 || stats.Restores != 0 {
		t.Fatalf("chaos stats mounted=%d unmounted=%d restores=%d", stats.Mounted, stats.Unmounted, stats.Restores)
	}
}

func TestZZAcceptancePermissionP99UnderFiveMilliseconds(t *testing.T) {
	g := newTestGate(t)
	cfg := testMountConfig("/srv/zz-p99")
	cfg.Mode = 0o777
	id := mustMount(t, g, cfg)

	const checks = 20000
	latencies := make([]time.Duration, checks)
	for i := 0; i < checks; i++ {
		started := time.Now()
		decision, err := g.CheckPermission(impl.PermissionRequest{Mount: id, UID: 0, GID: 0, Op: impl.OpRead})
		latencies[i] = time.Since(started)
		if err != nil || !decision.Allowed {
			t.Fatalf("check %d failed decision=%+v err=%v", i, decision, err)
		}
	}
	sorted := append([]time.Duration(nil), latencies...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	externalP99 := sorted[(99*checks-1)/100]
	stats := g.Stats()
	t.Logf("external p99=%s gate stats p99=%dus max=%dus", externalP99, stats.P99Micros, stats.MaxMicros)
	if externalP99 > 5*time.Millisecond {
		t.Fatalf("external p99=%s exceeds 5ms", externalP99)
	}
	if stats.P99Micros > 5000 {
		t.Fatalf("stats p99=%dus exceeds 5000us", stats.P99Micros)
	}
}

func TestZZAcceptanceConcurrentPermissionP99UnderLoad(t *testing.T) {
	g := newTestGate(t)
	cfg := testMountConfig("/srv/zz-concurrent-p99")
	cfg.Mode = 0o777
	id := mustMount(t, g, cfg)

	const workers = 64
	const perWorker = 1000
	var wg sync.WaitGroup
	var mu sync.Mutex
	latencies := make([]time.Duration, 0, workers*perWorker)
	var failures atomic.Int64
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			local := make([]time.Duration, perWorker)
			for i := 0; i < perWorker; i++ {
				started := time.Now()
				decision, err := g.CheckPermission(impl.PermissionRequest{Mount: id, UID: 0, GID: 0, Op: impl.OpRead})
				local[i] = time.Since(started)
				if err != nil || !decision.Allowed {
					failures.Add(1)
				}
			}
			mu.Lock()
			latencies = append(latencies, local...)
			mu.Unlock()
		}()
	}
	wg.Wait()
	if failures.Load() != 0 {
		t.Fatalf("concurrent permission failures=%d", failures.Load())
	}
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	p99 := latencies[(99*len(latencies)-1)/100]
	stats := g.Stats()
	t.Logf("concurrent checks=%d external p99=%s stats p99=%dus max=%dus", len(latencies), p99, stats.P99Micros, stats.MaxMicros)
	if p99 > 5*time.Millisecond {
		t.Fatalf("concurrent external p99=%s exceeds 5ms", p99)
	}
	if stats.P99Micros > 5000 {
		t.Fatalf("concurrent stats p99=%dus exceeds 5000us", stats.P99Micros)
	}
}

func TestZZAcceptanceDualSpaceHostOverlapCountsOneRejection(t *testing.T) {
	g := newTestGate(t)
	before := g.Stats().MappingRejected
	m := impl.IDMap{Ranges: []impl.IDMapRange{
		{ContainerID: 0, HostID: 1000, Length: 10},
		{ContainerID: 20, HostID: 1005, Length: 10},
	}}
	if err := g.ValidateIDMap(m); !errors.Is(err, impl.ErrIDMapOverlap) {
		t.Fatalf("dual-space overlap error=%v want ErrIDMapOverlap", err)
	}
	if got := g.Stats().MappingRejected; got != before+1 {
		t.Fatalf("MappingRejected delta=%d, want exactly 1", got-before)
	}
}

func TestZZAcceptancePropagationRelinkLeavesNoStalePeers(t *testing.T) {
	g := newTestGate(t)
	a := mustMount(t, g, testMountConfig("/srv/zz-relink-a"))
	b := mustMount(t, g, testMountConfig("/srv/zz-relink-b"))
	c := mustMount(t, g, testMountConfig("/srv/zz-relink-c"))

	if err := g.SetPropagation(a, impl.PropagationShared, b); err != nil {
		t.Fatal(err)
	}
	if err := g.SetPropagation(a, impl.PropagationShared, c); err != nil {
		t.Fatal(err)
	}
	if info := mustMountInfo(t, g, a); info.Peer != c || info.Propagation != impl.PropagationShared {
		t.Fatalf("a after relink = %+v", info)
	}
	if info := mustMountInfo(t, g, c); info.Peer != a || info.Propagation != impl.PropagationShared {
		t.Fatalf("c after relink = %+v", info)
	}
	if info := mustMountInfo(t, g, b); info.Peer != 0 || info.Propagation != impl.PropagationPrivate {
		t.Fatalf("old peer b not detached: %+v", info)
	}

	if err := g.SetPropagation(b, impl.PropagationShared, c); err != nil {
		t.Fatal(err)
	}
	if info := mustMountInfo(t, g, b); info.Peer != c || info.Propagation != impl.PropagationShared {
		t.Fatalf("b after second relink = %+v", info)
	}
	if info := mustMountInfo(t, g, c); info.Peer != b || info.Propagation != impl.PropagationShared {
		t.Fatalf("c after second relink = %+v", info)
	}
	if info := mustMountInfo(t, g, a); info.Peer != 0 || info.Propagation != impl.PropagationPrivate {
		t.Fatalf("old peer a not detached: %+v", info)
	}

	if err := g.Unmount(b); err != nil {
		t.Fatal(err)
	}
	if count := g.MountCount(); count != 1 {
		t.Fatalf("cascade after relink count=%d want 1", count)
	}
	if _, err := g.MountInfo(c); !errors.Is(err, impl.ErrMountNotFound) {
		t.Fatalf("relinked peer c remains: %v", err)
	}
	if info := mustMountInfo(t, g, a); info.Peer != 0 {
		t.Fatalf("unrelated a got stale peer: %+v", info)
	}
	if err := g.Unmount(a); err != nil {
		t.Fatal(err)
	}
}

func TestZZAcceptanceBoundaryInputsDoNotPanic(t *testing.T) {
	g := newTestGate(t)
	if _, err := g.Mount(MountConfigForBoundary("")); !errors.Is(err, impl.ErrInvalidMount) {
		t.Fatalf("empty target error=%v want ErrInvalidMount", err)
	}
	cfg := testMountConfig("/srv/zz-empty-source")
	cfg.Source = ""
	if _, err := g.Mount(cfg); !errors.Is(err, impl.ErrInvalidMount) {
		t.Fatalf("empty source error=%v want ErrInvalidMount", err)
	}
	cfg = testMountConfig("/srv/zz-bad-prop")
	cfg.Propagation = impl.PropagationMode(99)
	if _, err := g.Mount(cfg); !errors.Is(err, impl.ErrInvalidPropagation) {
		t.Fatalf("bad mount propagation error=%v want ErrInvalidPropagation", err)
	}
	cfg = testMountConfig("/srv/zz-empty-map")
	cfg.UIDMap = impl.IDMap{}
	if _, err := g.Mount(cfg); !errors.Is(err, impl.ErrInvalidIDMap) {
		t.Fatalf("empty map mount error=%v want ErrInvalidIDMap", err)
	}

	id := mustMount(t, g, testMountConfig("/srv/zz-boundary"))
	for _, op := range []impl.MountOp{0, 99} {
		decision, err := g.CheckPermission(impl.PermissionRequest{Mount: id, UID: 0, GID: 0, Op: op})
		if err != nil || decision.Allowed {
			t.Fatalf("invalid op %d decision=%+v err=%v", op, decision, err)
		}
	}
	if _, err := g.CheckPermission(impl.PermissionRequest{Mount: 0, UID: 0, GID: 0, Op: impl.OpRead}); !errors.Is(err, impl.ErrMountNotFound) {
		t.Fatalf("zero mount check error=%v want ErrMountNotFound", err)
	}
	if err := g.SetPropagation(id, impl.PropagationShared, id); !errors.Is(err, impl.ErrPropagationPeer) {
		t.Fatalf("self peer error=%v want ErrPropagationPeer", err)
	}
	if err := g.SetImmutable(id, 1, true); !errors.Is(err, impl.ErrNotOwner) {
		t.Fatalf("non-owner flag error=%v want ErrNotOwner", err)
	}
}

func MountConfigForBoundary(target string) impl.MountConfig {
	cfg := testMountConfig(target)
	cfg.Target = target
	return cfg
}
