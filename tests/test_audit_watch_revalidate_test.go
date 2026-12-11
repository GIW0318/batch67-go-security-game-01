package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-audit-watch-revalidate"
)

func testWatchConfig() impl.WatchConfig {
	return impl.WatchConfig{
		MaxWatches:          8,
		MaxWatchesPerDevice: 4,
		MaxComparisons:      8,
		MaxMaskLength:       8,
	}
}

func registerTestWatch(t *testing.T, r *impl.WatchRevalidator, inode uint64, device, path, mask string) impl.Watch {
	t.Helper()
	watch, err := r.RegisterWatch(inode, device, path, mask)
	if err != nil {
		t.Fatalf("RegisterWatch(%d, %q, %q, %q) failed: %v", inode, device, path, mask, err)
	}
	return watch
}

func TestRegisterWatchBindsInodeAndPath(t *testing.T) {
	r := impl.NewWatchRevalidator(testWatchConfig())
	watch := registerTestWatch(t, r, 42, "sda", "/etc/passwd", "rw")
	if watch.ID == "" || watch.Inode != 42 || watch.Device != "sda" || watch.Path != "/etc/passwd" || watch.Mask != "rw" || watch.Generation != 1 || watch.State != impl.WatchActive {
		t.Fatalf("watch = %+v, want an active watch for inode 42", watch)
	}
	view, ok := r.WatchView(watch.ID)
	if !ok || view.Path != "/etc/passwd" {
		t.Fatalf("WatchView = %+v/%v, want the registered watch", view, ok)
	}
	watches, err := r.WatchesFor(42, "sda")
	if err != nil || len(watches) != 1 || watches[0].ID != watch.ID {
		t.Fatalf("WatchesFor = %+v/%v, want the registered watch", watches, err)
	}
	if stats := r.Stats(); stats.Watches != 1 || stats.Active != 1 {
		t.Fatalf("stats = %+v, want one active watch", stats)
	}
}

func TestConfigureReplacesWatchLimits(t *testing.T) {
	r := impl.NewWatchRevalidator(testWatchConfig())
	cfg := impl.WatchConfig{
		MaxWatches:          6,
		MaxWatchesPerDevice: 3,
		MaxComparisons:      10,
		MaxMaskLength:       6,
	}
	if err := r.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := r.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 5; i++ {
		registerTestWatch(t, r, uint64(100+i), fmt.Sprintf("dev-%d", i%2), fmt.Sprintf("/f%d", i), "r")
	}
	if count := r.WatchCount(); count != 5 {
		t.Fatalf("WatchCount = %d, want 5", count)
	}
}

func TestRejectsInvalidWatchConfigAndInput(t *testing.T) {
	r := impl.NewWatchRevalidator(testWatchConfig())
	if err := r.Configure(impl.WatchConfig{MaxWatches: 0, MaxWatchesPerDevice: 4, MaxComparisons: 8, MaxMaskLength: 8}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero watch limit error = %v, want ErrInvalidArgument", err)
	}
	if err := r.Configure(impl.WatchConfig{MaxWatches: 4, MaxWatchesPerDevice: 0, MaxComparisons: 8, MaxMaskLength: 8}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero device limit error = %v, want ErrInvalidArgument", err)
	}
	if _, err := r.RegisterWatch(0, "sda", "/f", "r"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero inode error = %v, want ErrInvalidArgument", err)
	}
	if _, err := r.RegisterWatch(1, "", "/f", "r"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty device error = %v, want ErrInvalidArgument", err)
	}
	if _, err := r.RegisterWatch(1, "sda", "", "r"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty path error = %v, want ErrInvalidArgument", err)
	}
	if _, err := r.RegisterWatch(1, "sda", "/f", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty mask error = %v, want ErrInvalidArgument", err)
	}
	if _, err := r.RegisterWatch(1, "sda", "/f", "rwxrwxrwx"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("long mask error = %v, want ErrInvalidArgument", err)
	}
	if got := r.Config(); got != testWatchConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestTwoMasksOnSameInodeStayDistinct(t *testing.T) {
	r := impl.NewWatchRevalidator(testWatchConfig())
	read := registerTestWatch(t, r, 7, "sdb", "/data", "r")
	write := registerTestWatch(t, r, 7, "sdb", "/data", "w")
	if read.ID == write.ID {
		t.Fatalf("two masks share watch ID %q", read.ID)
	}
	watches, err := r.WatchesFor(7, "sdb")
	if err != nil || len(watches) != 2 {
		t.Fatalf("WatchesFor = %+v/%v, want two watches", watches, err)
	}
	if stats := r.Stats(); stats.Active != 2 || stats.Watches != 2 {
		t.Fatalf("stats = %+v, want two active watches", stats)
	}
}

func TestRenameRevalidatesPathAndEventUsesInode(t *testing.T) {
	r := impl.NewWatchRevalidator(testWatchConfig())
	watch := registerTestWatch(t, r, 9, "sdc", "/old/name", "rw")
	renamed, err := r.RenamePath(watch.ID, "/new/name")
	if err != nil {
		t.Fatalf("RenamePath failed: %v", err)
	}
	if renamed.Path != "/new/name" || renamed.Generation != 2 {
		t.Fatalf("watch = %+v, want the new path and generation", renamed)
	}
	event, err := r.MatchEvent(9, "sdc", "/old/name", "r")
	if err != nil {
		t.Fatalf("MatchEvent failed: %v", err)
	}
	if !event.Matched || event.WatchID != watch.ID || event.Path != "/new/name" {
		t.Fatalf("event = %+v, want the event matched to the current path", event)
	}
	if stats := r.Stats(); stats.Matched != 1 || stats.Revalidated != 1 {
		t.Fatalf("stats = %+v, want one match and one revalidation", stats)
	}
}

func TestRevalidateChecksInodeIdentity(t *testing.T) {
	r := impl.NewWatchRevalidator(testWatchConfig())
	watch := registerTestWatch(t, r, 11, "sdd", "/var/log", "w")
	validated, err := r.Revalidate(watch.ID, 11)
	if err != nil {
		t.Fatalf("Revalidate failed: %v", err)
	}
	if validated.Generation != 2 {
		t.Fatalf("watch = %+v, want generation 2 after revalidation", validated)
	}
	if _, err := r.Revalidate(watch.ID, 12); !errors.Is(err, impl.ErrStaleInode) {
		t.Fatalf("stale inode error = %v, want ErrStaleInode", err)
	}
	if view, ok := r.WatchView(watch.ID); !ok || view.Generation != 2 {
		t.Fatalf("watch = %+v/%v, want the generation unchanged by the stale check", view, ok)
	}
}

func TestDeleteInodeRemovesEveryWatch(t *testing.T) {
	r := impl.NewWatchRevalidator(testWatchConfig())
	read := registerTestWatch(t, r, 20, "sde", "/tmp/a", "r")
	write := registerTestWatch(t, r, 20, "sde", "/tmp/a", "w")
	if removed, err := r.DeleteInode(20, "sde"); err != nil || removed != 2 {
		t.Fatalf("DeleteInode = %d/%v, want 2", removed, err)
	}
	watches, err := r.WatchesFor(20, "sde")
	if err != nil || len(watches) != 0 {
		t.Fatalf("WatchesFor = %+v/%v, want none", watches, err)
	}
	for _, id := range []string{read.ID, write.ID} {
		if view, ok := r.WatchView(id); !ok || view.State != impl.WatchRemoved {
			t.Fatalf("watch = %+v/%v, want the removed state", view, ok)
		}
	}
	event, err := r.MatchEvent(20, "sde", "/tmp/a", "r")
	if err != nil {
		t.Fatalf("MatchEvent failed: %v", err)
	}
	if event.Matched {
		t.Fatalf("event = %+v, want no match after the inode was deleted", event)
	}
	if stats := r.Stats(); stats.Missed != 1 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want one missed event and no active watch", stats)
	}
}

func TestRejectDuplicateWatch(t *testing.T) {
	r := impl.NewWatchRevalidator(testWatchConfig())
	registerTestWatch(t, r, 30, "sdf", "/one", "rw")
	if _, err := r.RegisterWatch(30, "sdf", "/two", "rw"); !errors.Is(err, impl.ErrWatchExists) {
		t.Fatalf("duplicate watch error = %v, want ErrWatchExists", err)
	}
	if count := r.ActiveCount(); count != 1 {
		t.Fatalf("ActiveCount = %d, want 1", count)
	}
}

func TestRejectUnknownAndInactiveWatches(t *testing.T) {
	r := impl.NewWatchRevalidator(testWatchConfig())
	if _, ok := r.WatchView("ghost"); ok {
		t.Fatalf("WatchView(ghost) found a watch, want none")
	}
	if err := r.RemoveWatch("ghost"); !errors.Is(err, impl.ErrWatchNotFound) {
		t.Fatalf("unknown remove error = %v, want ErrWatchNotFound", err)
	}
	watch := registerTestWatch(t, r, 31, "sdg", "/f", "r")
	if err := r.RemoveWatch(watch.ID); err != nil {
		t.Fatalf("RemoveWatch failed: %v", err)
	}
	if err := r.RemoveWatch(watch.ID); !errors.Is(err, impl.ErrWatchInactive) {
		t.Fatalf("second remove error = %v, want ErrWatchInactive", err)
	}
	if _, err := r.RenamePath(watch.ID, "/g"); !errors.Is(err, impl.ErrWatchInactive) {
		t.Fatalf("rename of removed watch error = %v, want ErrWatchInactive", err)
	}
	if _, err := r.SetMask(watch.ID, "w"); !errors.Is(err, impl.ErrWatchInactive) {
		t.Fatalf("mask of removed watch error = %v, want ErrWatchInactive", err)
	}
}

func TestRejectInvalidRenameAndMask(t *testing.T) {
	r := impl.NewWatchRevalidator(testWatchConfig())
	watch := registerTestWatch(t, r, 32, "sdh", "/f", "r")
	if _, err := r.RenamePath(watch.ID, ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty rename error = %v, want ErrInvalidArgument", err)
	}
	if _, err := r.SetMask(watch.ID, ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty mask error = %v, want ErrInvalidArgument", err)
	}
	if _, err := r.SetMask(watch.ID, "rwxrwxrwx"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("long mask error = %v, want ErrInvalidArgument", err)
	}
	if view, ok := r.WatchView(watch.ID); !ok || view.Path != "/f" || view.Mask != "r" {
		t.Fatalf("watch = %+v/%v, want the original path and mask", view, ok)
	}
}

func TestGlobalWatchCapacityIsEnforced(t *testing.T) {
	cfg := testWatchConfig()
	cfg.MaxWatches = 2
	r := impl.NewWatchRevalidator(cfg)
	first := registerTestWatch(t, r, 40, "sdi", "/a", "r")
	registerTestWatch(t, r, 41, "sdi", "/b", "r")
	if _, err := r.RegisterWatch(42, "sdi", "/c", "r"); !errors.Is(err, impl.ErrWatchCap) {
		t.Fatalf("watch over capacity error = %v, want ErrWatchCap", err)
	}
	if err := r.RemoveWatch(first.ID); err != nil {
		t.Fatalf("RemoveWatch failed: %v", err)
	}
	registerTestWatch(t, r, 42, "sdi", "/c", "r")
	if count := r.ActiveCount(); count != 2 {
		t.Fatalf("ActiveCount = %d, want the released slot reused", count)
	}
}

func TestDeviceWatchCapacityIsEnforced(t *testing.T) {
	cfg := testWatchConfig()
	cfg.MaxWatchesPerDevice = 2
	r := impl.NewWatchRevalidator(cfg)
	registerTestWatch(t, r, 50, "sdj", "/a", "r")
	registerTestWatch(t, r, 51, "sdj", "/b", "r")
	if _, err := r.RegisterWatch(52, "sdj", "/c", "r"); !errors.Is(err, impl.ErrDeviceWatchCap) {
		t.Fatalf("device over capacity error = %v, want ErrDeviceWatchCap", err)
	}
	registerTestWatch(t, r, 52, "sdk", "/c", "r")
	if count := r.DeviceCount(); count != 2 {
		t.Fatalf("DeviceCount = %d, want 2", count)
	}
}

func TestPurgeDeviceRemovesOnlyThatDevice(t *testing.T) {
	r := impl.NewWatchRevalidator(testWatchConfig())
	first := registerTestWatch(t, r, 60, "sdl", "/a", "r")
	second := registerTestWatch(t, r, 61, "sdl", "/b", "r")
	keep := registerTestWatch(t, r, 62, "sdm", "/c", "r")
	if removed, err := r.PurgeDevice("sdl"); err != nil || removed != 2 {
		t.Fatalf("PurgeDevice = %d/%v, want 2", removed, err)
	}
	for _, id := range []string{first.ID, second.ID} {
		if view, ok := r.WatchView(id); !ok || view.State != impl.WatchRemoved {
			t.Fatalf("watch = %+v/%v, want the removed state", view, ok)
		}
	}
	if view, ok := r.WatchView(keep.ID); !ok || view.State != impl.WatchActive {
		t.Fatalf("watch = %+v/%v, want the other device's watch intact", view, ok)
	}
	if watches, err := r.WatchesFor(62, "sdm"); err != nil || len(watches) != 1 {
		t.Fatalf("WatchesFor = %+v/%v, want the other device's watch", watches, err)
	}
}

func TestSnapshotRestoresWatchesAndGenerations(t *testing.T) {
	r := impl.NewWatchRevalidator(testWatchConfig())
	active := registerTestWatch(t, r, 70, "sdn", "/old", "rw")
	removed := registerTestWatch(t, r, 71, "sdn", "/gone", "r")
	if _, err := r.RenamePath(active.ID, "/new"); err != nil {
		t.Fatalf("RenamePath failed: %v", err)
	}
	if err := r.RemoveWatch(removed.ID); err != nil {
		t.Fatalf("RemoveWatch failed: %v", err)
	}
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewWatchRevalidator(testWatchConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if view, ok := restored.WatchView(active.ID); !ok || view.State != impl.WatchActive || view.Path != "/new" || view.Generation != 2 {
		t.Fatalf("watch = %+v/%v, want the renamed active watch", view, ok)
	}
	if view, ok := restored.WatchView(removed.ID); !ok || view.State != impl.WatchRemoved {
		t.Fatalf("watch = %+v/%v, want the removed watch", view, ok)
	}
	event, err := restored.MatchEvent(70, "sdn", "/old", "r")
	if err != nil || !event.Matched || event.Path != "/new" {
		t.Fatalf("MatchEvent = %+v/%v, want a match against the restored watch", event, err)
	}
	if err := restored.Restore([]byte("{bad")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if view, ok := restored.WatchView(active.ID); !ok || view.Path != "/new" {
		t.Fatalf("watch after rejected restore = %+v/%v, want it intact", view, ok)
	}
}

func TestConcurrentDistinctInodes(t *testing.T) {
	cfg := testWatchConfig()
	cfg.MaxWatchesPerDevice = 8
	r := impl.NewWatchRevalidator(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = r.RegisterWatch(uint64(100+i), "sdo", fmt.Sprintf("/f%d", i), "r")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("register %d failed: %v", i, err)
		}
	}
	if count := r.ActiveCount(); count != workers {
		t.Fatalf("ActiveCount = %d, want %d", count, workers)
	}
	for i := 0; i < workers; i++ {
		watches, err := r.WatchesFor(uint64(100+i), "sdo")
		if err != nil || len(watches) != 1 {
			t.Fatalf("watches for %d = %+v/%v, want one", i, watches, err)
		}
	}
}
