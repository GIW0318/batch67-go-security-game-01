package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-thin-provision-pool"
)

func testPoolConfig() impl.PoolConfig {
	return impl.PoolConfig{
		MaxVolumes:    4,
		PhysicalBytes: 4096,
		MaxOvercommit: 200,
		BlockBytes:    64,
	}
}

func mustCreateVolume(t *testing.T, p *impl.ThinPool, id string, virtualBytes int64) impl.Volume {
	t.Helper()
	vol, err := p.CreateVolume(id, virtualBytes)
	if err != nil {
		t.Fatalf("CreateVolume(%q) failed: %v", id, err)
	}
	return vol
}

func TestCreateVolumeRecordsVirtualCapacity(t *testing.T) {
	p := impl.NewThinPool(testPoolConfig())
	vol := mustCreateVolume(t, p, "vol-1", 1024)
	if vol.ID != "vol-1" || vol.VirtualBytes != 1024 || vol.MappedBytes != 0 || vol.State != impl.VolumeActive {
		t.Fatalf("volume = %+v, want an active volume of 1024 virtual bytes", vol)
	}
	stored, ok := p.Volume("vol-1")
	if !ok || stored.VirtualBytes != 1024 {
		t.Fatalf("stored volume = %+v/%v, want the 1024 virtual volume", stored, ok)
	}
	stats := p.Stats()
	if stats.Volumes != 1 || stats.Active != 1 || stats.MappedBytes != 0 {
		t.Fatalf("stats = %+v, want one active volume with nothing mapped", stats)
	}
}

func TestConfigureReplacesPoolLimits(t *testing.T) {
	p := impl.NewThinPool(testPoolConfig())
	cfg := impl.PoolConfig{
		MaxVolumes:    8,
		PhysicalBytes: 8192,
		MaxOvercommit: 300,
		BlockBytes:    64,
	}
	if err := p.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := p.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 8; i++ {
		mustCreateVolume(t, p, fmt.Sprintf("vol-cfg-%d", i), 512)
	}
	if stats := p.Stats(); stats.Volumes != 8 || stats.Active != 8 {
		t.Fatalf("stats = %+v, want eight active volumes under the new limits", stats)
	}
}

func TestCreateVolumeRejectsEmptyIdentity(t *testing.T) {
	p := impl.NewThinPool(testPoolConfig())
	if _, err := p.CreateVolume("", 1024); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty id error = %v, want ErrInvalidArgument", err)
	}
	if _, err := p.CreateVolume("vol-bad", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero virtual size error = %v, want ErrInvalidArgument", err)
	}
	if _, err := p.CreateVolume("vol-bad", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("negative virtual size error = %v, want ErrInvalidArgument", err)
	}
	if stats := p.Stats(); stats.Volumes != 0 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want no volumes after rejected creates", stats)
	}
}

func TestMapBlocksChargesPhysicalPool(t *testing.T) {
	p := impl.NewThinPool(testPoolConfig())
	mustCreateVolume(t, p, "vol-m1", 1024)
	mapped, err := p.MapBlocks("vol-m1", 10)
	if err != nil {
		t.Fatalf("MapBlocks failed: %v", err)
	}
	if mapped.MappedBytes != 640 || mapped.State != impl.VolumeActive {
		t.Fatalf("volume = %+v, want 640 mapped bytes on an active volume", mapped)
	}
	if got := p.MappedBytes("vol-m1"); got != 640 {
		t.Fatalf("MappedBytes = %d, want 640", got)
	}
	if got := p.PoolMappedBytes(); got != 640 {
		t.Fatalf("PoolMappedBytes = %d, want 640", got)
	}
	if stats := p.Stats(); stats.MappedBytes != 640 || stats.Allocations != 1 {
		t.Fatalf("stats = %+v, want one allocation of 640 bytes", stats)
	}
}

func TestUnmapBlocksReturnsPhysicalSpace(t *testing.T) {
	p := impl.NewThinPool(testPoolConfig())
	mustCreateVolume(t, p, "vol-u1", 2048)
	if _, err := p.MapBlocks("vol-u1", 10); err != nil {
		t.Fatalf("MapBlocks failed: %v", err)
	}
	unmapped, err := p.UnmapBlocks("vol-u1", 4)
	if err != nil {
		t.Fatalf("UnmapBlocks failed: %v", err)
	}
	if unmapped.MappedBytes != 384 {
		t.Fatalf("volume = %+v, want 384 mapped bytes after unmapping four blocks", unmapped)
	}
	if got := p.PoolMappedBytes(); got != 384 {
		t.Fatalf("PoolMappedBytes = %d, want 384", got)
	}
	if got := p.PoolVirtualBytes(); got != 2048 {
		t.Fatalf("PoolVirtualBytes = %d, want 2048", got)
	}
	stored, ok := p.Volume("vol-u1")
	if !ok || stored.MappedBytes != 384 {
		t.Fatalf("stored volume = %+v/%v, want 384 mapped bytes", stored, ok)
	}
}

func TestResizeVolumeKeepsMappedBlocks(t *testing.T) {
	p := impl.NewThinPool(testPoolConfig())
	mustCreateVolume(t, p, "vol-r1", 1024)
	if _, err := p.MapBlocks("vol-r1", 5); err != nil {
		t.Fatalf("MapBlocks failed: %v", err)
	}
	resized, err := p.ResizeVolume("vol-r1", 3072)
	if err != nil {
		t.Fatalf("ResizeVolume failed: %v", err)
	}
	if resized.VirtualBytes != 3072 || resized.MappedBytes != 320 {
		t.Fatalf("volume = %+v, want 3072 virtual and 320 mapped bytes", resized)
	}
	if stats := p.Stats(); stats.VirtualBytes != 3072 || stats.MappedBytes != 320 {
		t.Fatalf("stats = %+v, want 3072 virtual and 320 mapped bytes", stats)
	}
}

func TestDeleteVolumeReleasesMappedSpace(t *testing.T) {
	p := impl.NewThinPool(testPoolConfig())
	mustCreateVolume(t, p, "vol-d1", 1024)
	if _, err := p.MapBlocks("vol-d1", 6); err != nil {
		t.Fatalf("MapBlocks failed: %v", err)
	}
	if err := p.DeleteVolume("vol-d1"); err != nil {
		t.Fatalf("DeleteVolume failed: %v", err)
	}
	if _, ok := p.Volume("vol-d1"); ok {
		t.Fatalf("deleted volume is still visible")
	}
	if got := p.PoolMappedBytes(); got != 0 {
		t.Fatalf("PoolMappedBytes = %d, want 0 after delete", got)
	}
	if stats := p.Stats(); stats.Volumes != 0 || stats.Active != 0 || stats.MappedBytes != 0 {
		t.Fatalf("stats = %+v, want an empty pool", stats)
	}
}

func TestCreateVolumeRejectsDuplicateID(t *testing.T) {
	p := impl.NewThinPool(testPoolConfig())
	mustCreateVolume(t, p, "vol-x1", 1024)
	if _, err := p.CreateVolume("vol-x1", 2048); !errors.Is(err, impl.ErrDuplicateVolume) {
		t.Fatalf("duplicate volume error = %v, want ErrDuplicateVolume", err)
	}
	stored, ok := p.Volume("vol-x1")
	if !ok || stored.VirtualBytes != 1024 {
		t.Fatalf("stored volume = %+v/%v, want the original 1024 volume", stored, ok)
	}
	if stats := p.Stats(); stats.Volumes != 1 {
		t.Fatalf("stats = %+v, want the original volume only", stats)
	}
}

func TestMapBlocksRejectsUnknownVolume(t *testing.T) {
	p := impl.NewThinPool(testPoolConfig())
	if _, err := p.MapBlocks("vol-missing", 1); !errors.Is(err, impl.ErrVolumeNotFound) {
		t.Fatalf("unknown map error = %v, want ErrVolumeNotFound", err)
	}
	if _, err := p.UnmapBlocks("vol-missing", 1); !errors.Is(err, impl.ErrVolumeNotFound) {
		t.Fatalf("unknown unmap error = %v, want ErrVolumeNotFound", err)
	}
	if got := p.PoolMappedBytes(); got != 0 {
		t.Fatalf("PoolMappedBytes = %d, want 0", got)
	}
}

func TestMapBlocksRejectsOvercommit(t *testing.T) {
	cfg := testPoolConfig()
	cfg.MaxOvercommit = 100
	p := impl.NewThinPool(cfg)
	mustCreateVolume(t, p, "vol-o1", 512)
	if _, err := p.MapBlocks("vol-o1", 2); err != nil {
		t.Fatalf("MapBlocks within the limit failed: %v", err)
	}
	if _, err := p.MapBlocks("vol-o1", 9); !errors.Is(err, impl.ErrOvercommit) {
		t.Fatalf("overcommit error = %v, want ErrOvercommit", err)
	}
	if got := p.MappedBytes("vol-o1"); got != 128 {
		t.Fatalf("MappedBytes = %d, want the 128 bytes before the rejected mapping", got)
	}
	if stats := p.Stats(); stats.MappedBytes != 128 {
		t.Fatalf("stats = %+v, want 128 mapped bytes", stats)
	}
}

func TestCreateVolumeEnforcesVolumeCap(t *testing.T) {
	cfg := testPoolConfig()
	cfg.MaxVolumes = 2
	p := impl.NewThinPool(cfg)
	mustCreateVolume(t, p, "vol-cap-1", 256)
	mustCreateVolume(t, p, "vol-cap-2", 256)
	if _, err := p.CreateVolume("vol-cap-3", 256); !errors.Is(err, impl.ErrVolumeCap) {
		t.Fatalf("volume cap error = %v, want ErrVolumeCap", err)
	}
	if stats := p.Stats(); stats.Volumes != 2 || stats.Active != 2 {
		t.Fatalf("stats = %+v, want two active volumes", stats)
	}
	if err := p.DeleteVolume("vol-cap-1"); err != nil {
		t.Fatalf("DeleteVolume failed: %v", err)
	}
	mustCreateVolume(t, p, "vol-cap-3", 256)
	if stats := p.Stats(); stats.Volumes != 2 || stats.Active != 2 {
		t.Fatalf("stats = %+v, want two volumes after the slot was released", stats)
	}
}

func TestMapBlocksRejectsExhaustedPool(t *testing.T) {
	cfg := testPoolConfig()
	cfg.PhysicalBytes = 768
	p := impl.NewThinPool(cfg)
	mustCreateVolume(t, p, "vol-e1", 4096)
	if _, err := p.MapBlocks("vol-e1", 12); err != nil {
		t.Fatalf("MapBlocks to the pool limit failed: %v", err)
	}
	if _, err := p.MapBlocks("vol-e1", 1); !errors.Is(err, impl.ErrPoolExhausted) {
		t.Fatalf("exhausted pool error = %v, want ErrPoolExhausted", err)
	}
	if got := p.PoolMappedBytes(); got != 768 {
		t.Fatalf("PoolMappedBytes = %d, want the 768 bytes already mapped", got)
	}
	if stats := p.Stats(); stats.MappedBytes != 768 || stats.Allocations != 1 {
		t.Fatalf("stats = %+v, want one allocation of 768 bytes", stats)
	}
}

func TestSnapshotRestoresMappedVolumes(t *testing.T) {
	p := impl.NewThinPool(testPoolConfig())
	mustCreateVolume(t, p, "vol-s1", 1024)
	mustCreateVolume(t, p, "vol-s2", 512)
	if _, err := p.MapBlocks("vol-s1", 5); err != nil {
		t.Fatalf("MapBlocks failed: %v", err)
	}
	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewThinPool(testPoolConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	first, ok := restored.Volume("vol-s1")
	if !ok || first.MappedBytes != 320 || first.VirtualBytes != 1024 || first.State != impl.VolumeActive {
		t.Fatalf("restored volume = %+v/%v, want the mapped 1024 volume", first, ok)
	}
	second, ok := restored.Volume("vol-s2")
	if !ok || second.MappedBytes != 0 || second.VirtualBytes != 512 {
		t.Fatalf("restored volume = %+v/%v, want the untouched 512 volume", second, ok)
	}
	if stats := restored.Stats(); stats.Volumes != 2 || stats.Active != 2 || stats.MappedBytes != 320 {
		t.Fatalf("stats = %+v, want two volumes and 320 mapped bytes", stats)
	}
	if _, err := restored.MapBlocks("vol-s2", 2); err != nil {
		t.Fatalf("MapBlocks after restore failed: %v", err)
	}
	if stats := restored.Stats(); stats.MappedBytes != 448 || stats.Allocations != 2 {
		t.Fatalf("stats after restore and map = %+v, want 448 mapped bytes from two allocations", stats)
	}
	if got := restored.MappedBytes("vol-s2"); got != 128 {
		t.Fatalf("restored vol-s2 mapped bytes = %d, want 128", got)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	p := impl.NewThinPool(testPoolConfig())
	mustCreateVolume(t, p, "vol-v1", 1024)
	if _, err := p.MapBlocks("vol-v1", 3); err != nil {
		t.Fatalf("MapBlocks failed: %v", err)
	}
	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := p.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := p.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := p.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	stored, ok := p.Volume("vol-v1")
	if !ok || stored.MappedBytes != 192 {
		t.Fatalf("volume after rejected restore = %+v/%v, want the untouched volume", stored, ok)
	}
	if stats := p.Stats(); stats.MappedBytes != 192 || stats.Volumes != 1 {
		t.Fatalf("stats = %+v, want the untouched pool", stats)
	}
}

func TestConcurrentMapsOnDifferentVolumesAreRecorded(t *testing.T) {
	cfg := testPoolConfig()
	cfg.MaxVolumes = 16
	cfg.PhysicalBytes = 8192
	p := impl.NewThinPool(cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		mustCreateVolume(t, p, fmt.Sprintf("vol-c%02d", i), 512)
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = p.MapBlocks(fmt.Sprintf("vol-c%02d", i), 2)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent map %d failed: %v", i, err)
		}
	}
	if stats := p.Stats(); stats.Volumes != workers || stats.MappedBytes != workers*128 {
		t.Fatalf("stats = %+v, want %d volumes and %d mapped bytes", stats, workers, workers*128)
	}
	for i := 0; i < workers; i++ {
		if got := p.MappedBytes(fmt.Sprintf("vol-c%02d", i)); got != 128 {
			t.Fatalf("volume %d mapped bytes = %d, want 128", i, got)
		}
	}
}
