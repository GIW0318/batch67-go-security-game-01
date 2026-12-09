package task_test

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-safety-sys-22"
)

func baseUIDMap() impl.IDMap {
	return impl.IDMap{Ranges: []impl.IDMapRange{
		{ContainerID: 0, HostID: 100000, Length: 65536},
		{ContainerID: 100000, HostID: 300000, Length: 32},
	}}
}

func baseGIDMap() impl.IDMap {
	return impl.IDMap{Ranges: []impl.IDMapRange{
		{ContainerID: 0, HostID: 200000, Length: 65536},
		{ContainerID: 100000, HostID: 400000, Length: 32},
	}}
}

func testMountConfig(target string) impl.MountConfig {
	return impl.MountConfig{
		Source:      "/dev/vda1",
		Target:      target,
		Mode:        0o640,
		OwnerUID:    0,
		OwnerGID:    0,
		UIDMap:      baseUIDMap(),
		GIDMap:      baseGIDMap(),
		Propagation: impl.PropagationPrivate,
	}
}

func newTestGate(t *testing.T) *impl.IdmappedMountGate {
	t.Helper()
	g := impl.NewIdmappedMountGate(impl.GateConfig{MaxMounts: 256, MaxIDMapRanges: 8})
	if g == nil {
		t.Fatal("NewIdmappedMountGate returned nil")
	}
	return g
}

func mustMount(t *testing.T, g *impl.IdmappedMountGate, cfg impl.MountConfig) impl.MountID {
	t.Helper()
	id, err := g.Mount(cfg)
	if err != nil {
		t.Fatalf("Mount(%q) failed: %v", cfg.Target, err)
	}
	return id
}

func mustMountInfo(t *testing.T, g *impl.IdmappedMountGate, id impl.MountID) impl.MountInfo {
	t.Helper()
	info, err := g.MountInfo(id)
	if err != nil {
		t.Fatalf("MountInfo(%d) failed: %v", id, err)
	}
	return info
}

func mustCheck(t *testing.T, g *impl.IdmappedMountGate, req impl.PermissionRequest) impl.PermissionDecision {
	t.Helper()
	d, err := g.CheckPermission(req)
	if err != nil {
		t.Fatalf("CheckPermission(%+v) failed: %v", req, err)
	}
	return d
}

func TestNewGateDefaults(t *testing.T) {
	g := impl.NewIdmappedMountGate(impl.GateConfig{})
	cfg := g.Config()
	if cfg.MaxMounts != impl.DefaultMaxMounts || cfg.MaxIDMapRanges != impl.DefaultMaxIDMapRanges {
		t.Fatalf("default bounds = %+v, want %d/%d", cfg, impl.DefaultMaxMounts, impl.DefaultMaxIDMapRanges)
	}
	id := mustMount(t, g, testMountConfig("/srv/default"))
	if id == 0 {
		t.Fatal("first mount id is zero")
	}
	if got := g.MountCount(); got != 1 {
		t.Fatalf("mount count = %d, want 1", got)
	}
}

func TestValidateIDMapAcceptsDisjointRanges(t *testing.T) {
	g := newTestGate(t)
	if err := g.ValidateIDMap(baseUIDMap()); err != nil {
		t.Fatalf("valid uid map rejected: %v", err)
	}
	if err := g.ValidateIDMap(baseGIDMap()); err != nil {
		t.Fatalf("valid gid map rejected: %v", err)
	}
	if err := g.ValidateIDMap(impl.IDMap{}); !errors.Is(err, impl.ErrInvalidIDMap) {
		t.Fatalf("empty map error = %v, want ErrInvalidIDMap", err)
	}
}

func TestValidateIDMapRejectsContainerOverlap(t *testing.T) {
	g := newTestGate(t)
	m := impl.IDMap{Ranges: []impl.IDMapRange{
		{ContainerID: 0, HostID: 1000, Length: 10},
		{ContainerID: 5, HostID: 2000, Length: 10},
	}}
	if err := g.ValidateIDMap(m); !errors.Is(err, impl.ErrIDMapOverlap) {
		t.Fatalf("container overlap error = %v, want ErrIDMapOverlap", err)
	}
}

func TestValidateIDMapRejectsHostOverlap(t *testing.T) {
	g := newTestGate(t)
	m := impl.IDMap{Ranges: []impl.IDMapRange{
		{ContainerID: 0, HostID: 1000, Length: 10},
		{ContainerID: 20, HostID: 1005, Length: 10},
	}}
	if err := g.ValidateIDMap(m); !errors.Is(err, impl.ErrIDMapOverlap) {
		t.Fatalf("host overlap error = %v, want ErrIDMapOverlap", err)
	}
}

func TestValidateIDMapRejectsOverflow(t *testing.T) {
	g := newTestGate(t)
	max := ^uint32(0)
	cases := []impl.IDMap{
		{Ranges: []impl.IDMapRange{{ContainerID: max - 3, HostID: 0, Length: 8}}},
		{Ranges: []impl.IDMapRange{{ContainerID: 0, HostID: max - 3, Length: 8}}},
	}
	for i, m := range cases {
		if err := g.ValidateIDMap(m); !errors.Is(err, impl.ErrIDMapOverflow) {
			t.Fatalf("overflow case %d error = %v, want ErrIDMapOverflow", i, err)
		}
	}
}

func TestValidateIDMapRejectsZeroLengthAndExcessRanges(t *testing.T) {
	g := newTestGate(t)
	zero := impl.IDMap{Ranges: []impl.IDMapRange{{ContainerID: 0, HostID: 0, Length: 0}}}
	if err := g.ValidateIDMap(zero); !errors.Is(err, impl.ErrInvalidIDMap) {
		t.Fatalf("zero length error = %v, want ErrInvalidIDMap", err)
	}
	many := impl.IDMap{Ranges: make([]impl.IDMapRange, 9)}
	for i := range many.Ranges {
		many.Ranges[i] = impl.IDMapRange{ContainerID: uint32(i * 10), HostID: uint32(1000 + i*10), Length: 1}
	}
	if err := g.ValidateIDMap(many); !errors.Is(err, impl.ErrInvalidIDMap) {
		t.Fatalf("excess ranges error = %v, want ErrInvalidIDMap", err)
	}
}

func TestTranslateRoundTripExact(t *testing.T) {
	g := newTestGate(t)
	m := impl.IDMap{Ranges: []impl.IDMapRange{
		{ContainerID: 0, HostID: 100000, Length: 4},
		{ContainerID: 10, HostID: 200000, Length: 4},
	}}
	for containerID := uint32(0); containerID < 4; containerID++ {
		hostID, err := g.TranslateToHost(m, containerID)
		if err != nil {
			t.Fatalf("TranslateToHost(%d) failed: %v", containerID, err)
		}
		if want := uint32(100000) + containerID; hostID != want {
			t.Fatalf("TranslateToHost(%d) = %d, want %d", containerID, hostID, want)
		}
		back, err := g.TranslateToContainer(m, hostID)
		if err != nil {
			t.Fatalf("TranslateToContainer(%d) failed: %v", hostID, err)
		}
		if back != containerID {
			t.Fatalf("round trip %d -> %d -> %d", containerID, hostID, back)
		}
	}
	for containerID := uint32(10); containerID < 14; containerID++ {
		hostID, err := g.TranslateToHost(m, containerID)
		if err != nil {
			t.Fatalf("TranslateToHost(%d) failed: %v", containerID, err)
		}
		if want := uint32(200000) + (containerID - 10); hostID != want {
			t.Fatalf("TranslateToHost(%d) = %d, want %d", containerID, hostID, want)
		}
		back, err := g.TranslateToContainer(m, hostID)
		if err != nil || back != containerID {
			t.Fatalf("round trip %d -> %d -> %d, err %v", containerID, hostID, back, err)
		}
	}
}

func TestTranslateUnmappedIDRejected(t *testing.T) {
	g := newTestGate(t)
	for _, id := range []uint32{4, 5, 999999} {
		if _, err := g.TranslateToHost(baseUIDMap(), id); !errors.Is(err, impl.ErrIDUnmapped) {
			t.Fatalf("TranslateToHost(%d) error = %v, want ErrIDUnmapped", id, err)
		}
	}
	for _, id := range []uint32{100004, 199999, 999999} {
		if _, err := g.TranslateToContainer(baseUIDMap(), id); !errors.Is(err, impl.ErrIDUnmapped) {
			t.Fatalf("TranslateToContainer(%d) error = %v, want ErrIDUnmapped", id, err)
		}
	}
}

func TestMountCreatesIDMappedOwnership(t *testing.T) {
	g := newTestGate(t)
	cfg := testMountConfig("/srv/idm")
	id := mustMount(t, g, cfg)
	if id == 0 {
		t.Fatal("mount id is zero")
	}
	info := mustMountInfo(t, g, id)
	if info.Target != cfg.Target || info.Source != cfg.Source {
		t.Fatalf("mount identity = %+v, want target %q source %q", info, cfg.Target, cfg.Source)
	}
	if info.OwnerUID != 0 || info.OwnerGID != 0 {
		t.Fatalf("container owner = %d:%d, want 0:0", info.OwnerUID, info.OwnerGID)
	}
	if info.HostOwnerUID != 100000 || info.HostOwnerGID != 200000 {
		t.Fatalf("host owner = %d:%d, want 100000:200000", info.HostOwnerUID, info.HostOwnerGID)
	}
	if info.Propagation != impl.PropagationPrivate || info.Generation != 1 {
		t.Fatalf("mount state = %+v, want private generation one", info)
	}
}

func TestMountRejectsDuplicateTarget(t *testing.T) {
	g := newTestGate(t)
	mustMount(t, g, testMountConfig("/srv/dup"))
	if _, err := g.Mount(testMountConfig("/srv/dup")); !errors.Is(err, impl.ErrMountExists) {
		t.Fatalf("duplicate target error = %v, want ErrMountExists", err)
	}
	if got := g.MountCount(); got != 1 {
		t.Fatalf("mount count = %d, want 1", got)
	}
}

func TestMountTableLimit256(t *testing.T) {
	g := newTestGate(t)
	ids := make([]impl.MountID, 0, impl.DefaultMaxMounts)
	for i := 0; i < impl.DefaultMaxMounts; i++ {
		ids = append(ids, mustMount(t, g, testMountConfig(fmt.Sprintf("/srv/limit-%03d", i))))
	}
	if _, err := g.Mount(testMountConfig("/srv/limit-overflow")); !errors.Is(err, impl.ErrMountTableFull) {
		t.Fatalf("overflow mount error = %v, want ErrMountTableFull", err)
	}
	if got := g.MountCount(); got != impl.DefaultMaxMounts {
		t.Fatalf("mount count = %d, want %d", got, impl.DefaultMaxMounts)
	}
	if err := g.Unmount(ids[0]); err != nil {
		t.Fatalf("unmount after limit failed: %v", err)
	}
	if got := g.MountCount(); got != impl.DefaultMaxMounts-1 {
		t.Fatalf("mount count after unmount = %d, want %d", got, impl.DefaultMaxMounts-1)
	}
	fresh := mustMount(t, g, testMountConfig("/srv/limit-reused"))
	if fresh == 0 {
		t.Fatal("mount after freeing a slot returned zero id")
	}
}

func TestUnmountUnknownMount(t *testing.T) {
	g := newTestGate(t)
	if err := g.Unmount(impl.MountID(424242)); !errors.Is(err, impl.ErrMountNotFound) {
		t.Fatalf("unknown unmount error = %v, want ErrMountNotFound", err)
	}
}

func TestConcurrentMountUnmount64Linearized(t *testing.T) {
	g := newTestGate(t)
	const workers = 64
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	idCh := make(chan impl.MountID, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id, err := g.Mount(testMountConfig(fmt.Sprintf("/srv/concurrent-%02d", i)))
			if err != nil {
				errCh <- err
				return
			}
			idCh <- id
			if err := g.Unmount(id); err != nil {
				errCh <- err
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	close(idCh)
	for err := range errCh {
		t.Fatalf("concurrent mount cycle failed: %v", err)
	}
	seen := make(map[impl.MountID]bool, workers)
	for id := range idCh {
		if seen[id] {
			t.Fatalf("duplicate mount id %d", id)
		}
		seen[id] = true
	}
	if len(seen) != workers {
		t.Fatalf("successful mounts = %d, want %d", len(seen), workers)
	}
	if got := g.MountCount(); got != 0 {
		t.Fatalf("mount count = %d, want 0", got)
	}
	stats := g.Stats()
	if stats.Mounted != workers || stats.Unmounted != workers {
		t.Fatalf("mount stats = %d/%d, want %d/%d", stats.Mounted, stats.Unmounted, workers, workers)
	}
}

func TestConcurrentSameTargetSingleWinner(t *testing.T) {
	g := newTestGate(t)
	const workers = 64
	var wg sync.WaitGroup
	var success atomic.Int32
	var winner atomic.Uint64
	errCh := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, err := g.Mount(testMountConfig("/srv/contended"))
			if err == nil {
				success.Add(1)
				winner.Store(uint64(id))
				return
			}
			if !errors.Is(err, impl.ErrMountExists) {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("unexpected contended mount error: %v", err)
	}
	if got := success.Load(); got != 1 {
		t.Fatalf("successful mounts = %d, want 1", got)
	}
	if got := g.MountCount(); got != 1 {
		t.Fatalf("mount count = %d, want 1", got)
	}
	if err := g.Unmount(impl.MountID(winner.Load())); err != nil {
		t.Fatalf("unmount winner failed: %v", err)
	}
}

func TestPermissionOwnerBitsAfterMapping(t *testing.T) {
	g := newTestGate(t)
	cfg := testMountConfig("/srv/owner")
	cfg.Mode = 0o600
	id := mustMount(t, g, cfg)
	cases := []struct {
		uid  uint32
		gid  uint32
		op   impl.MountOp
		want bool
	}{
		{0, 0, impl.OpRead, true},
		{0, 0, impl.OpWrite, true},
		{0, 0, impl.OpExecute, false},
		{1000, 1000, impl.OpRead, false},
		{1000, 1000, impl.OpWrite, false},
	}
	for _, tc := range cases {
		d := mustCheck(t, g, impl.PermissionRequest{Mount: id, UID: tc.uid, GID: tc.gid, Op: tc.op})
		if d.Allowed != tc.want {
			t.Fatalf("uid %d op %d allowed = %v, want %v", tc.uid, tc.op, d.Allowed, tc.want)
		}
	}
}

func TestPermissionGroupAndOtherBits(t *testing.T) {
	g := newTestGate(t)
	groupCfg := testMountConfig("/srv/group")
	groupCfg.Mode = 0o640
	groupID := mustMount(t, g, groupCfg)
	if d := mustCheck(t, g, impl.PermissionRequest{Mount: groupID, UID: 1000, GID: 0, Op: impl.OpRead}); !d.Allowed {
		t.Fatal("group read denied")
	}
	if d := mustCheck(t, g, impl.PermissionRequest{Mount: groupID, UID: 1000, GID: 0, Op: impl.OpWrite}); d.Allowed {
		t.Fatal("group write allowed")
	}
	if d := mustCheck(t, g, impl.PermissionRequest{Mount: groupID, UID: 2000, GID: 2000, Op: impl.OpRead}); d.Allowed {
		t.Fatal("other read allowed on 0640 mount")
	}
	otherCfg := testMountConfig("/srv/other")
	otherCfg.Mode = 0o604
	otherID := mustMount(t, g, otherCfg)
	if d := mustCheck(t, g, impl.PermissionRequest{Mount: otherID, UID: 2000, GID: 2000, Op: impl.OpRead}); !d.Allowed {
		t.Fatal("other read denied on 0604 mount")
	}
	if d := mustCheck(t, g, impl.PermissionRequest{Mount: otherID, UID: 2000, GID: 2000, Op: impl.OpWrite}); d.Allowed {
		t.Fatal("other write allowed on 0604 mount")
	}
}

func TestPermissionUnmappedCallerDenied(t *testing.T) {
	g := newTestGate(t)
	cfg := testMountConfig("/srv/unmapped")
	cfg.Mode = 0o777
	id := mustMount(t, g, cfg)
	if _, err := g.CheckPermission(impl.PermissionRequest{Mount: id, UID: 70000, GID: 0, Op: impl.OpRead}); !errors.Is(err, impl.ErrIDUnmapped) {
		t.Fatalf("unmapped uid error = %v, want ErrIDUnmapped", err)
	}
	if _, err := g.CheckPermission(impl.PermissionRequest{Mount: id, UID: 0, GID: 70000, Op: impl.OpRead}); !errors.Is(err, impl.ErrIDUnmapped) {
		t.Fatalf("unmapped gid error = %v, want ErrIDUnmapped", err)
	}
}

func TestChownConvertsOwnershipAndPermission(t *testing.T) {
	g := newTestGate(t)
	cfg := testMountConfig("/srv/chown")
	cfg.Mode = 0o600
	id := mustMount(t, g, cfg)
	if err := g.Chown(id, 0, 1000, 1000); err != nil {
		t.Fatalf("chown failed: %v", err)
	}
	info := mustMountInfo(t, g, id)
	if info.OwnerUID != 1000 || info.OwnerGID != 1000 {
		t.Fatalf("container owner = %d:%d, want 1000:1000", info.OwnerUID, info.OwnerGID)
	}
	if info.HostOwnerUID != 101000 || info.HostOwnerGID != 201000 {
		t.Fatalf("host owner = %d:%d, want 101000:201000", info.HostOwnerUID, info.HostOwnerGID)
	}
	if d := mustCheck(t, g, impl.PermissionRequest{Mount: id, UID: 1000, GID: 1000, Op: impl.OpWrite}); !d.Allowed {
		t.Fatal("new owner write denied")
	}
	if d := mustCheck(t, g, impl.PermissionRequest{Mount: id, UID: 0, GID: 0, Op: impl.OpWrite}); d.Allowed {
		t.Fatal("old owner write allowed after chown")
	}
}

func TestChownRejectsUnmappedAndNonOwnerAtomically(t *testing.T) {
	g := newTestGate(t)
	id := mustMount(t, g, testMountConfig("/srv/chown-atomic"))
	if err := g.Chown(id, 1000, 1000, 1000); !errors.Is(err, impl.ErrNotOwner) {
		t.Fatalf("non-owner chown error = %v, want ErrNotOwner", err)
	}
	if err := g.Chown(id, 0, 70000, 0); !errors.Is(err, impl.ErrIDUnmapped) {
		t.Fatalf("unmapped uid chown error = %v, want ErrIDUnmapped", err)
	}
	if err := g.Chown(id, 0, 0, 70000); !errors.Is(err, impl.ErrIDUnmapped) {
		t.Fatalf("unmapped gid chown error = %v, want ErrIDUnmapped", err)
	}
	info := mustMountInfo(t, g, id)
	if info.OwnerUID != 0 || info.OwnerGID != 0 || info.HostOwnerUID != 100000 || info.HostOwnerGID != 200000 {
		t.Fatalf("ownership changed after rejected chown: %+v", info)
	}
}

func TestImmutableDeniesModification(t *testing.T) {
	g := newTestGate(t)
	cfg := testMountConfig("/srv/immutable")
	cfg.Mode = 0o666
	id := mustMount(t, g, cfg)
	if err := g.SetImmutable(id, 0, true); err != nil {
		t.Fatalf("set immutable failed: %v", err)
	}
	if info := mustMountInfo(t, g, id); !info.Immutable {
		t.Fatal("immutable flag not stored")
	}
	if d := mustCheck(t, g, impl.PermissionRequest{Mount: id, UID: 0, GID: 0, Op: impl.OpRead}); !d.Allowed {
		t.Fatal("immutable read denied")
	}
	for _, op := range []impl.MountOp{impl.OpWrite, impl.OpAppend, impl.OpChmod, impl.OpUnlink} {
		if d := mustCheck(t, g, impl.PermissionRequest{Mount: id, UID: 0, GID: 0, Op: op}); d.Allowed {
			t.Fatalf("immutable allowed op %d", op)
		}
	}
	if err := g.SetImmutable(id, 0, false); err != nil {
		t.Fatalf("clear immutable failed: %v", err)
	}
	if d := mustCheck(t, g, impl.PermissionRequest{Mount: id, UID: 0, GID: 0, Op: impl.OpWrite}); !d.Allowed {
		t.Fatal("write denied after clearing immutable")
	}
}

func TestAppendOnlyAllowsAppendOnly(t *testing.T) {
	g := newTestGate(t)
	cfg := testMountConfig("/srv/append")
	cfg.Mode = 0o666
	id := mustMount(t, g, cfg)
	if err := g.SetAppendOnly(id, 0, true); err != nil {
		t.Fatalf("set append-only failed: %v", err)
	}
	if info := mustMountInfo(t, g, id); !info.AppendOnly {
		t.Fatal("append-only flag not stored")
	}
	if d := mustCheck(t, g, impl.PermissionRequest{Mount: id, UID: 0, GID: 0, Op: impl.OpAppend}); !d.Allowed {
		t.Fatal("append denied on append-only mount")
	}
	for _, op := range []impl.MountOp{impl.OpWrite, impl.OpTruncate, impl.OpUnlink, impl.OpRename} {
		if d := mustCheck(t, g, impl.PermissionRequest{Mount: id, UID: 0, GID: 0, Op: op}); d.Allowed {
			t.Fatalf("append-only allowed op %d", op)
		}
	}
	if err := g.SetAppendOnly(id, 0, false); err != nil {
		t.Fatalf("clear append-only failed: %v", err)
	}
	if d := mustCheck(t, g, impl.PermissionRequest{Mount: id, UID: 0, GID: 0, Op: impl.OpWrite}); !d.Allowed {
		t.Fatal("write denied after clearing append-only")
	}
}

func TestImmutableRequiresOwner(t *testing.T) {
	g := newTestGate(t)
	id := mustMount(t, g, testMountConfig("/srv/flags-owner"))
	if err := g.SetImmutable(id, 1000, true); !errors.Is(err, impl.ErrNotOwner) {
		t.Fatalf("non-owner immutable error = %v, want ErrNotOwner", err)
	}
	if err := g.SetAppendOnly(id, 1000, true); !errors.Is(err, impl.ErrNotOwner) {
		t.Fatalf("non-owner append error = %v, want ErrNotOwner", err)
	}
	if err := g.SetImmutable(impl.MountID(9999), 0, true); !errors.Is(err, impl.ErrMountNotFound) {
		t.Fatalf("unknown mount immutable error = %v, want ErrMountNotFound", err)
	}
	if info := mustMountInfo(t, g, id); info.Immutable || info.AppendOnly {
		t.Fatalf("flags changed after rejected calls: %+v", info)
	}
}

func TestPropagationPrivateAndShared(t *testing.T) {
	g := newTestGate(t)
	a := mustMount(t, g, testMountConfig("/srv/prop-a"))
	b := mustMount(t, g, testMountConfig("/srv/prop-b"))
	if err := g.SetPropagation(a, impl.PropagationShared, b); err != nil {
		t.Fatalf("link shared peers failed: %v", err)
	}
	infoA := mustMountInfo(t, g, a)
	infoB := mustMountInfo(t, g, b)
	if infoA.Propagation != impl.PropagationShared || infoA.Peer != b {
		t.Fatalf("peer a = %+v, want shared peer %d", infoA, b)
	}
	if infoB.Propagation != impl.PropagationShared || infoB.Peer != a {
		t.Fatalf("peer b = %+v, want shared peer %d", infoB, a)
	}
	if err := g.SetPropagation(a, impl.PropagationShared, 0); !errors.Is(err, impl.ErrPropagationPeer) {
		t.Fatalf("missing peer error = %v, want ErrPropagationPeer", err)
	}
	if err := g.SetPropagation(a, impl.PropagationPrivate, b); !errors.Is(err, impl.ErrPropagationPeer) {
		t.Fatalf("private with peer error = %v, want ErrPropagationPeer", err)
	}
	if err := g.SetPropagation(a, impl.PropagationShared, impl.MountID(9999)); !errors.Is(err, impl.ErrMountNotFound) {
		t.Fatalf("unknown peer error = %v, want ErrMountNotFound", err)
	}
	if err := g.SetPropagation(a, impl.PropagationMode(99), 0); !errors.Is(err, impl.ErrInvalidPropagation) {
		t.Fatalf("invalid mode error = %v, want ErrInvalidPropagation", err)
	}
	if err := g.SetPropagation(a, impl.PropagationPrivate, 0); err != nil {
		t.Fatalf("unlink peers failed: %v", err)
	}
	if mustMountInfo(t, g, a).Peer != 0 || mustMountInfo(t, g, b).Peer != 0 {
		t.Fatal("peer link not cleared")
	}
}

func TestPropagationSharedUnmountCascades(t *testing.T) {
	g := newTestGate(t)
	a := mustMount(t, g, testMountConfig("/srv/cascade-a"))
	b := mustMount(t, g, testMountConfig("/srv/cascade-b"))
	if err := g.SetPropagation(a, impl.PropagationShared, b); err != nil {
		t.Fatalf("link shared peers failed: %v", err)
	}
	if err := g.Unmount(a); err != nil {
		t.Fatalf("unmount shared mount failed: %v", err)
	}
	if got := g.MountCount(); got != 0 {
		t.Fatalf("mount count = %d, want 0 after cascade", got)
	}
	if _, err := g.MountInfo(b); !errors.Is(err, impl.ErrMountNotFound) {
		t.Fatalf("peer lookup error = %v, want ErrMountNotFound", err)
	}
	if err := g.Unmount(b); !errors.Is(err, impl.ErrMountNotFound) {
		t.Fatalf("second unmount error = %v, want ErrMountNotFound", err)
	}
}

func TestSnapshotRoundTripPreservesState(t *testing.T) {
	g := newTestGate(t)
	a := mustMount(t, g, testMountConfig("/srv/snap-a"))
	bCfg := testMountConfig("/srv/snap-b")
	bCfg.Mode = 0o600
	b := mustMount(t, g, bCfg)
	if err := g.Chown(b, 0, 1000, 1000); err != nil {
		t.Fatalf("chown before snapshot failed: %v", err)
	}
	if err := g.SetImmutable(b, 1000, true); err != nil {
		t.Fatalf("immutable before snapshot failed: %v", err)
	}
	snap, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snap.Mounts) != 2 {
		t.Fatalf("snapshot mounts = %d, want 2", len(snap.Mounts))
	}
	if err := g.Unmount(a); err != nil {
		t.Fatalf("unmount a failed: %v", err)
	}
	if err := g.Unmount(b); err != nil {
		t.Fatalf("unmount b failed: %v", err)
	}
	if err := g.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := g.MountCount(); got != 2 {
		t.Fatalf("mount count after restore = %d, want 2", got)
	}
	infoB := mustMountInfo(t, g, b)
	if infoB.OwnerUID != 1000 || infoB.HostOwnerUID != 101000 || !infoB.Immutable {
		t.Fatalf("restored mount b = %+v", infoB)
	}
	if d := mustCheck(t, g, impl.PermissionRequest{Mount: b, UID: 1000, GID: 1000, Op: impl.OpWrite}); !d.Allowed {
		t.Fatal("restored owner write denied")
	}
}

func TestRestoreInvalidSnapshotAtomicRollback(t *testing.T) {
	g := newTestGate(t)
	a := mustMount(t, g, testMountConfig("/srv/restore-a"))
	b := mustMount(t, g, testMountConfig("/srv/restore-b"))
	if err := g.Chown(b, 0, 1000, 1000); err != nil {
		t.Fatalf("chown failed: %v", err)
	}
	snap, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	bad := snap
	bad.Mounts = append([]impl.MountInfo(nil), snap.Mounts...)
	bad.Mounts[0].ID = bad.Mounts[1].ID
	if err := g.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("duplicate id restore error = %v, want ErrBadSnapshot", err)
	}
	if got := g.MountCount(); got != 2 {
		t.Fatalf("mount count after failed restore = %d, want 2", got)
	}
	if info := mustMountInfo(t, g, b); info.OwnerUID != 1000 {
		t.Fatalf("owner changed after failed restore: %+v", info)
	}
	bad2 := snap
	bad2.Mounts = append([]impl.MountInfo(nil), snap.Mounts...)
	bad2.Mounts[0].UIDMap = impl.IDMap{}
	if err := g.Restore(bad2); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad map restore error = %v, want ErrBadSnapshot", err)
	}
	if got := g.MountCount(); got != 2 {
		t.Fatalf("mount count after second failed restore = %d, want 2", got)
	}
	if info := mustMountInfo(t, g, a); info.Target != "/srv/restore-a" {
		t.Fatalf("mount a changed after failed restore: %+v", info)
	}
}

func TestSnapshotRestorePreservesMappingAndNextID(t *testing.T) {
	g := newTestGate(t)
	id := mustMount(t, g, testMountConfig("/srv/snap-map"))
	clean, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(clean.Mounts) != 1 {
		t.Fatalf("snapshot mounts = %d, want 1", len(clean.Mounts))
	}
	maxID := clean.Mounts[0].ID
	mutated := clean
	mutated.Mounts = append([]impl.MountInfo(nil), clean.Mounts...)
	mutated.Mounts[0].UIDMap = impl.IDMap{Ranges: append([]impl.IDMapRange(nil), clean.Mounts[0].UIDMap.Ranges...)}
	mutated.Mounts[0].UIDMap.Ranges[0].HostID = 42
	mutated.Mounts[0].Target = "/srv/mutated"
	if info := mustMountInfo(t, g, id); info.Target != "/srv/snap-map" || info.UIDMap.Ranges[0].HostID != 100000 {
		t.Fatalf("snapshot aliases live mount: %+v", info)
	}
	again, err := g.Snapshot()
	if err != nil {
		t.Fatalf("second Snapshot failed: %v", err)
	}
	if again.Mounts[0].Target != "/srv/snap-map" || again.Mounts[0].UIDMap.Ranges[0].HostID != 100000 {
		t.Fatalf("second snapshot mutated through first copy: %+v", again.Mounts[0])
	}
	if err := g.Unmount(id); err != nil {
		t.Fatalf("unmount failed: %v", err)
	}
	if err := g.Restore(clean); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	restored := mustMountInfo(t, g, id)
	hostID, err := g.TranslateToHost(restored.UIDMap, 0)
	if err != nil {
		t.Fatalf("TranslateToHost after restore failed: %v", err)
	}
	if hostID != 100000 {
		t.Fatalf("mapping after restore = %d, want 100000", hostID)
	}
	fresh := mustMount(t, g, testMountConfig("/srv/snap-next"))
	if fresh <= maxID {
		t.Fatalf("fresh id = %d, want greater than %d", fresh, maxID)
	}
}

func TestPermissionLatencyP99Under5ms(t *testing.T) {
	g := newTestGate(t)
	cfg := testMountConfig("/srv/latency")
	cfg.Mode = 0o777
	id := mustMount(t, g, cfg)
	const checks = 2000
	for i := 0; i < checks; i++ {
		d := mustCheck(t, g, impl.PermissionRequest{Mount: id, UID: 0, GID: 0, Op: impl.OpRead})
		if !d.Allowed {
			t.Fatalf("read denied at iteration %d", i)
		}
	}
	stats := g.Stats()
	if stats.Checks < checks || stats.Allowed < checks {
		t.Fatalf("check stats = %d/%d, want at least %d", stats.Checks, stats.Allowed, checks)
	}
	if stats.P99Micros > 5000 {
		t.Fatalf("permission p99 = %dus, want <= 5000us", stats.P99Micros)
	}
}

func TestStatsCountersMatchDecisions(t *testing.T) {
	g := newTestGate(t)
	bad := impl.IDMap{Ranges: []impl.IDMapRange{
		{ContainerID: 0, HostID: 1000, Length: 10},
		{ContainerID: 5, HostID: 2000, Length: 10},
	}}
	if err := g.ValidateIDMap(bad); !errors.Is(err, impl.ErrIDMapOverlap) {
		t.Fatalf("overlap validation error = %v, want ErrIDMapOverlap", err)
	}
	cfg := testMountConfig("/srv/stats")
	cfg.Mode = 0o600
	id := mustMount(t, g, cfg)
	for _, op := range []impl.MountOp{impl.OpRead, impl.OpWrite, impl.OpAppend} {
		if d := mustCheck(t, g, impl.PermissionRequest{Mount: id, UID: 0, GID: 0, Op: op}); !d.Allowed {
			t.Fatalf("owner op %d denied", op)
		}
	}
	for i := 0; i < 2; i++ {
		if d := mustCheck(t, g, impl.PermissionRequest{Mount: id, UID: 1000, GID: 1000, Op: impl.OpWrite}); d.Allowed {
			t.Fatalf("non-owner write allowed at iteration %d", i)
		}
	}
	stats := g.Stats()
	if stats.Mounts != 1 || stats.Mounted != 1 {
		t.Fatalf("mount stats = %d/%d, want 1/1", stats.Mounts, stats.Mounted)
	}
	if stats.Checks != 5 || stats.Allowed != 3 || stats.Denied != 2 {
		t.Fatalf("decision stats = checks %d allowed %d denied %d, want 5/3/2", stats.Checks, stats.Allowed, stats.Denied)
	}
	if stats.MappingRejected != 1 {
		t.Fatalf("mapping rejected = %d, want 1", stats.MappingRejected)
	}
}

func TestCloseRejectsFurtherOperations(t *testing.T) {
	g := newTestGate(t)
	id := mustMount(t, g, testMountConfig("/srv/close"))
	if err := g.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if err := g.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
	if _, err := g.Mount(testMountConfig("/srv/closed")); !errors.Is(err, impl.ErrGateClosed) {
		t.Fatalf("mount after close error = %v, want ErrGateClosed", err)
	}
	if err := g.Unmount(id); !errors.Is(err, impl.ErrGateClosed) {
		t.Fatalf("unmount after close error = %v, want ErrGateClosed", err)
	}
	if _, err := g.CheckPermission(impl.PermissionRequest{Mount: id, UID: 0, GID: 0, Op: impl.OpRead}); !errors.Is(err, impl.ErrGateClosed) {
		t.Fatalf("check after close error = %v, want ErrGateClosed", err)
	}
	if _, err := g.Snapshot(); !errors.Is(err, impl.ErrGateClosed) {
		t.Fatalf("snapshot after close error = %v, want ErrGateClosed", err)
	}
	if err := g.Restore(impl.GateSnapshot{}); !errors.Is(err, impl.ErrGateClosed) {
		t.Fatalf("restore after close error = %v, want ErrGateClosed", err)
	}
	if got := g.MountCount(); got != 1 {
		t.Fatalf("mount count after close = %d, want 1", got)
	}
}
