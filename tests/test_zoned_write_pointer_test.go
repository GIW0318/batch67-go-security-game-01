package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-zoned-write-pointer"
)

func testZoneConfig() impl.ZoneConfig {
	return impl.ZoneConfig{
		MaxZones:       4,
		ZoneBlocks:     8,
		MaxAppendBlock: 4,
	}
}

func mustOpenZone(t *testing.T, w *impl.ZonedWriter, id int) impl.Zone {
	t.Helper()
	zone, err := w.OpenZone(id)
	if err != nil {
		t.Fatalf("OpenZone(%d) failed: %v", id, err)
	}
	return zone
}

func mustAppend(t *testing.T, w *impl.ZonedWriter, id int, payloads ...string) impl.AppendResult {
	t.Helper()
	result, err := w.Append(id, payloads)
	if err != nil {
		t.Fatalf("Append(%d) failed: %v", id, err)
	}
	return result
}

func TestNewWriterStartsEmpty(t *testing.T) {
	w := impl.NewZoneWriter(testZoneConfig())
	zone := mustOpenZone(t, w, 1)
	if zone.ID != 1 || zone.State != impl.ZoneEmpty || zone.WritePointer != 0 || zone.Capacity != 8 {
		t.Fatalf("zone = %+v, want a fresh eight-block zone", zone)
	}
	if stats := w.Stats(); stats.Zones != 1 || stats.Open != 0 {
		t.Fatalf("stats = %+v, want one empty zone", stats)
	}
}

func TestConfigureReplacesZoneLimits(t *testing.T) {
	w := impl.NewZoneWriter(testZoneConfig())
	cfg := impl.ZoneConfig{MaxZones: 8, ZoneBlocks: 16, MaxAppendBlock: 2}
	if err := w.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := w.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	zone := mustOpenZone(t, w, 2)
	if zone.Capacity != 16 {
		t.Fatalf("zone = %+v, want the new sixteen-block capacity", zone)
	}
}

func TestConfigureRejectsInvalidLimits(t *testing.T) {
	w := impl.NewZoneWriter(testZoneConfig())
	cases := []impl.ZoneConfig{
		{MaxZones: 0, ZoneBlocks: 8, MaxAppendBlock: 2},
		{MaxZones: 2, ZoneBlocks: 0, MaxAppendBlock: 2},
		{MaxZones: 2, ZoneBlocks: 8, MaxAppendBlock: 0},
	}
	for i, cfg := range cases {
		if err := w.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d error = %v, want ErrInvalidArgument", i, err)
		}
	}
}

func TestOpenZoneStartsAtWritePointerZero(t *testing.T) {
	w := impl.NewZoneWriter(testZoneConfig())
	zone := mustOpenZone(t, w, 3)
	if zone.State != impl.ZoneEmpty {
		t.Fatalf("zone = %+v, want an empty zone", zone)
	}
	stored, ok := w.Zone(3)
	if !ok || stored.WritePointer != 0 || stored.State != impl.ZoneEmpty {
		t.Fatalf("stored zone = %+v/%v, want the empty zone", stored, ok)
	}
	if got := w.OpenZones(); got != 0 {
		t.Fatalf("OpenZones = %d, want 0 before the first append", got)
	}
}

func TestAppendAdvancesWritePointer(t *testing.T) {
	w := impl.NewZoneWriter(testZoneConfig())
	mustOpenZone(t, w, 4)
	result := mustAppend(t, w, 4, "alpha", "beta")
	if result.ZoneID != 4 || result.Start != 0 || result.Blocks != 2 || result.Generation != 0 {
		t.Fatalf("append = %+v, want two blocks at offset zero", result)
	}
	zone, ok := w.Zone(4)
	if !ok || zone.WritePointer != 2 || zone.State != impl.ZoneOpen {
		t.Fatalf("zone = %+v/%v, want an open zone at pointer 2", zone, ok)
	}
	if block, ok := w.BlockAt(4, 1); !ok || block != "beta" {
		t.Fatalf("block 1 = %q/%v, want beta", block, ok)
	}
	if got := w.WritePointer(4); got != 2 {
		t.Fatalf("WritePointer = %d, want 2", got)
	}
	if stats := w.Stats(); stats.Open != 1 || stats.Appended != 1 || stats.Blocks != 2 {
		t.Fatalf("stats = %+v, want one append of two blocks", stats)
	}
}

func TestAppendFillsZone(t *testing.T) {
	cfg := testZoneConfig()
	cfg.MaxAppendBlock = 8
	w := impl.NewZoneWriter(cfg)
	mustOpenZone(t, w, 5)
	mustAppend(t, w, 5, "a", "b", "c")
	result := mustAppend(t, w, 5, "d", "e", "f", "g", "h")
	if result.Blocks != 5 {
		t.Fatalf("append = %+v, want five blocks", result)
	}
	zone, ok := w.Zone(5)
	if !ok || zone.State != impl.ZoneFull || zone.WritePointer != 8 {
		t.Fatalf("zone = %+v/%v, want the full zone at capacity", zone, ok)
	}
	if _, err := w.Append(5, []string{"late"}); !errors.Is(err, impl.ErrZoneFull) {
		t.Fatalf("append to full zone error = %v, want ErrZoneFull", err)
	}
	if got := w.OpenZones(); got != 0 {
		t.Fatalf("OpenZones = %d, want 0", got)
	}
}

func TestResetFullZoneRestartsAtZero(t *testing.T) {
	w := impl.NewZoneWriter(testZoneConfig())
	mustOpenZone(t, w, 6)
	mustAppend(t, w, 6, "a", "b", "c", "d", "e", "f", "g", "h")
	reset, err := w.Reset(6)
	if err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	if reset.State != impl.ZoneEmpty || reset.WritePointer != 0 || reset.Generation != 1 {
		t.Fatalf("zone = %+v, want an empty zone at generation 1", reset)
	}
	if block, ok := w.BlockAt(6, 0); ok || block != "" {
		t.Fatalf("block after reset = %q/%v, want no block", block, ok)
	}
	if got := w.ZoneGeneration(6); got != 1 {
		t.Fatalf("ZoneGeneration = %d, want 1", got)
	}
	mustAppend(t, w, 6, "fresh")
	if stats := w.Stats(); stats.Resets != 1 || stats.Blocks != 1 {
		t.Fatalf("stats = %+v, want one reset and one block", stats)
	}
}

func TestOpenZoneRejectsDuplicateID(t *testing.T) {
	w := impl.NewZoneWriter(testZoneConfig())
	mustOpenZone(t, w, 7)
	if _, err := w.OpenZone(7); !errors.Is(err, impl.ErrZoneExists) {
		t.Fatalf("duplicate zone error = %v, want ErrZoneExists", err)
	}
	if got := w.Stats().Zones; got != 1 {
		t.Fatalf("Zones = %d, want the original zone only", got)
	}
}

func TestAppendRejectsUnknownZone(t *testing.T) {
	w := impl.NewZoneWriter(testZoneConfig())
	if _, err := w.Append(99, []string{"x"}); !errors.Is(err, impl.ErrZoneNotFound) {
		t.Fatalf("unknown append error = %v, want ErrZoneNotFound", err)
	}
	if _, err := w.WriteAt(99, 0, []string{"x"}); !errors.Is(err, impl.ErrZoneNotFound) {
		t.Fatalf("unknown write error = %v, want ErrZoneNotFound", err)
	}
	if stats := w.Stats(); stats.Appended != 0 || stats.Blocks != 0 {
		t.Fatalf("stats = %+v, want no appends", stats)
	}
}

func TestWriteAtRejectsRandomOffset(t *testing.T) {
	w := impl.NewZoneWriter(testZoneConfig())
	mustOpenZone(t, w, 8)
	if _, err := w.WriteAt(8, 1, []string{"skip"}); !errors.Is(err, impl.ErrRandomWrite) {
		t.Fatalf("random write error = %v, want ErrRandomWrite", err)
	}
	if got := w.WritePointer(8); got != 0 {
		t.Fatalf("WritePointer = %d, want 0 after the rejected write", got)
	}
	if _, err := w.WriteAt(8, 0, []string{"first"}); err != nil {
		t.Fatalf("write at the pointer failed: %v", err)
	}
	if got := w.WritePointer(8); got != 1 {
		t.Fatalf("WritePointer = %d, want 1", got)
	}
}

func TestZoneCapEnforced(t *testing.T) {
	cfg := testZoneConfig()
	cfg.MaxZones = 2
	w := impl.NewZoneWriter(cfg)
	mustOpenZone(t, w, 1)
	mustOpenZone(t, w, 2)
	if _, err := w.OpenZone(3); !errors.Is(err, impl.ErrZoneCap) {
		t.Fatalf("zone cap error = %v, want ErrZoneCap", err)
	}
	if got := w.Stats().Zones; got != 2 {
		t.Fatalf("Zones = %d, want 2", got)
	}
}

func TestAppendBlockLimitEnforced(t *testing.T) {
	cfg := testZoneConfig()
	cfg.MaxAppendBlock = 2
	w := impl.NewZoneWriter(cfg)
	mustOpenZone(t, w, 9)
	if _, err := w.Append(9, []string{"a", "b", "c"}); !errors.Is(err, impl.ErrAppendTooLarge) {
		t.Fatalf("append limit error = %v, want ErrAppendTooLarge", err)
	}
	if got := w.WritePointer(9); got != 0 {
		t.Fatalf("WritePointer = %d, want 0 after the rejected append", got)
	}
	mustAppend(t, w, 9, "a", "b")
	if got := w.WritePointer(9); got != 2 {
		t.Fatalf("WritePointer = %d, want 2", got)
	}
}

func TestSnapshotRestoresZonePointers(t *testing.T) {
	w := impl.NewZoneWriter(testZoneConfig())
	mustOpenZone(t, w, 10)
	mustAppend(t, w, 10, "one", "two", "three")
	mustOpenZone(t, w, 11)
	mustAppend(t, w, 11, "x", "y", "z", "w", "v", "u", "t", "s")
	if _, err := w.Reset(11); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	mustAppend(t, w, 11, "after-reset")
	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewZoneWriter(testZoneConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	zone, ok := restored.Zone(10)
	if !ok || zone.WritePointer != 3 || zone.State != impl.ZoneOpen {
		t.Fatalf("restored zone 10 = %+v/%v, want pointer 3", zone, ok)
	}
	if block, ok := restored.BlockAt(10, 2); !ok || block != "three" {
		t.Fatalf("restored block = %q/%v, want three", block, ok)
	}
	other, ok := restored.Zone(11)
	if !ok || other.Generation != 1 || other.WritePointer != 1 {
		t.Fatalf("restored zone 11 = %+v/%v, want generation 1 at pointer 1", other, ok)
	}
	if got := restored.Generation(); got != 1 {
		t.Fatalf("Generation = %d, want 1 after restore", got)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	w := impl.NewZoneWriter(testZoneConfig())
	mustOpenZone(t, w, 12)
	mustAppend(t, w, 12, "keep")
	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := w.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := w.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := w.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if got := w.WritePointer(12); got != 1 {
		t.Fatalf("WritePointer after rejected restore = %d, want 1", got)
	}
}

func TestConcurrentAppendsOnDifferentZones(t *testing.T) {
	cfg := testZoneConfig()
	cfg.MaxZones = 16
	w := impl.NewZoneWriter(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			id := i + 1
			if _, err := w.OpenZone(id); err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = w.Append(id, []string{fmt.Sprintf("payload-%d", i)})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("zone %d failed: %v", i, err)
		}
	}
	if got := w.OpenZones(); got != workers {
		t.Fatalf("OpenZones = %d, want %d", got, workers)
	}
	if stats := w.Stats(); stats.Zones != workers || stats.Blocks != workers {
		t.Fatalf("stats = %+v, want %d zones with one block each", stats, workers)
	}
}
