package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-disk-quarantine-placement"
)

func testPlacementConfig() impl.PlacementConfig {
	return impl.PlacementConfig{
		Disks:        4,
		SlotsPerDisk: 8,
		MaxReplicas:  32,
		EvictBudget:  4,
	}
}

func newPlacer(t *testing.T, cfg impl.PlacementConfig) *impl.ReplicaPlacer {
	t.Helper()
	placer := impl.NewReplicaPlacer(cfg)
	if placer == nil {
		t.Fatal("NewReplicaPlacer returned nil")
	}
	return placer
}

func placeReplica(t *testing.T, placer *impl.ReplicaPlacer, replicaID string) impl.PlaceReport {
	t.Helper()
	report, err := placer.Place(replicaID)
	if err != nil {
		t.Fatalf("Place(%s): %v", replicaID, err)
	}
	return report
}

func beginPlacement(t *testing.T, placer *impl.ReplicaPlacer, replicaID, diskID string) impl.PlaceTicket {
	t.Helper()
	ticket, err := placer.BeginPlace(replicaID, diskID)
	if err != nil {
		t.Fatalf("BeginPlace(%s, %s): %v", replicaID, diskID, err)
	}
	return ticket
}

func commitPlacement(t *testing.T, placer *impl.ReplicaPlacer, ticket impl.PlaceTicket) impl.PlaceReport {
	t.Helper()
	report, err := placer.CommitPlace(ticket)
	if err != nil {
		t.Fatalf("CommitPlace(%+v): %v", ticket, err)
	}
	return report
}

func TestNewPlacerStartsHealthyAndEmpty(t *testing.T) {
	cfg := testPlacementConfig()
	placer := newPlacer(t, cfg)
	if got := placer.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := placer.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := placer.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0", got)
	}
	if got := placer.DiskCount(); got != cfg.Disks {
		t.Fatalf("DiskCount() = %d, want %d", got, cfg.Disks)
	}
	if got := placer.ReplicaCount(); got != 0 {
		t.Fatalf("ReplicaCount() = %d, want 0", got)
	}
	disks := placer.Disks()
	if len(disks) != cfg.Disks {
		t.Fatalf("Disks() = %+v, want %d disks", disks, cfg.Disks)
	}
	for _, disk := range disks {
		if disk.Health != impl.DiskHealthy || disk.Slots != cfg.SlotsPerDisk || disk.Used != 0 {
			t.Fatalf("Disks() entry = %+v, want a healthy empty disk with %d slots", disk, cfg.SlotsPerDisk)
		}
	}
	if _, ok := placer.Placement("r1"); ok {
		t.Fatal("Placement reported a replica that was never placed")
	}
	if got := placer.Placements(); len(got) != 0 {
		t.Fatalf("Placements() = %+v, want no placements", got)
	}
	if got := placer.PlacementView(); len(got) != 0 {
		t.Fatalf("PlacementView() = %+v, want no placements", got)
	}
	stats := placer.Stats()
	if stats.Disks != cfg.Disks || stats.Replicas != 0 || stats.Quarantined != 0 || stats.Places != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty placer with %d healthy disks", stats, cfg.Disks)
	}
	audit, err := placer.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Disks != cfg.Disks || audit.Replicas != 0 || audit.Healthy != cfg.Disks {
		t.Fatalf("Audit() = %+v, want a consistent empty placer", audit)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testPlacementConfig()
	placer := newPlacer(t, cfg)
	wider := cfg
	wider.MaxReplicas = 64
	wider.EvictBudget = 8
	if err := placer.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := placer.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := placer.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	placeReplica(t, placer, "r1")
	if got := placer.ReplicaCount(); got != 1 {
		t.Fatalf("ReplicaCount() = %d, want 1", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testPlacementConfig()
	placer := newPlacer(t, cfg)
	cases := []struct {
		name string
		cfg  impl.PlacementConfig
	}{
		{"zero disks", impl.PlacementConfig{Disks: 0, SlotsPerDisk: 4, MaxReplicas: 4, EvictBudget: 2}},
		{"negative slots", impl.PlacementConfig{Disks: 2, SlotsPerDisk: -1, MaxReplicas: 4, EvictBudget: 2}},
		{"zero replicas", impl.PlacementConfig{Disks: 2, SlotsPerDisk: 4, MaxReplicas: 0, EvictBudget: 2}},
		{"zero evict budget", impl.PlacementConfig{Disks: 2, SlotsPerDisk: 4, MaxReplicas: 4, EvictBudget: 0}},
	}
	for _, testCase := range cases {
		if err := placer.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := placer.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := placer.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestPlaceReplicaOnHealthyDisk(t *testing.T) {
	cfg := testPlacementConfig()
	placer := newPlacer(t, cfg)
	report := placeReplica(t, placer, "r1")
	if report.Placement.ReplicaID != "r1" || report.Placement.DiskID != "d1" || report.Placement.Slot != 0 {
		t.Fatalf("Place(r1) = %+v, want r1 on d1 slot 0", report.Placement)
	}
	if report.Placement.Revision != 1 || report.Moved {
		t.Fatalf("Place(r1) = %+v, want revision 1 and no move", report)
	}
	if got := placer.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one placement", got)
	}
	stored, ok := placer.Placement("r1")
	if !ok || stored.DiskID != "d1" || stored.Slot != 0 {
		t.Fatalf("Placement(r1) = %+v/%v, want r1 on d1 slot 0", stored, ok)
	}
	disk, ok := placer.DiskState("d1")
	if !ok || disk.Used != 1 || disk.Health != impl.DiskHealthy {
		t.Fatalf("DiskState(d1) = %+v/%v, want one used slot", disk, ok)
	}
	stats := placer.Stats()
	if stats.Replicas != 1 || stats.Places != 1 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one placement", stats)
	}
}

func TestPlaceFillsLowestFreeSlot(t *testing.T) {
	placer := newPlacer(t, testPlacementConfig())
	first := placeReplica(t, placer, "r1")
	second := placeReplica(t, placer, "r2")
	if first.Placement.DiskID != "d1" || first.Placement.Slot != 0 {
		t.Fatalf("first Place = %+v, want d1 slot 0", first.Placement)
	}
	if second.Placement.DiskID != "d1" || second.Placement.Slot != 1 {
		t.Fatalf("second Place = %+v, want d1 slot 1", second.Placement)
	}
	if second.Placement.Revision != 2 {
		t.Fatalf("second Place revision = %d, want 2", second.Placement.Revision)
	}
	all := placer.Placements()
	if len(all) != 2 {
		t.Fatalf("Placements() = %+v, want two placements", all)
	}
	for _, placement := range all {
		if placement.ReplicaID != "r1" && placement.ReplicaID != "r2" {
			t.Fatalf("Placements() contains unexpected replica %+v", placement)
		}
	}
	if got := placer.ReplicaCount(); got != 2 {
		t.Fatalf("ReplicaCount() = %d, want 2", got)
	}
}

func TestMarkDegradedReportsHealth(t *testing.T) {
	placer := newPlacer(t, testPlacementConfig())
	placeReplica(t, placer, "r1")
	report, err := placer.MarkDegraded("d2")
	if err != nil {
		t.Fatalf("MarkDegraded: %v", err)
	}
	if report.DiskID != "d2" || report.Health != impl.DiskDegraded || report.Slots != 8 || report.Used != 0 {
		t.Fatalf("MarkDegraded(d2) = %+v, want a degraded empty disk", report)
	}
	health, err := placer.HealthOf("d2")
	if err != nil {
		t.Fatalf("HealthOf: %v", err)
	}
	if health.Health != impl.DiskDegraded || health.Placements != 0 {
		t.Fatalf("HealthOf(d2) = %+v, want degraded with no placements", health)
	}
	if _, err := placer.MarkDegraded("d9"); !errors.Is(err, impl.ErrDiskMissing) {
		t.Fatalf("MarkDegraded on an unknown disk = %v, want ErrDiskMissing", err)
	}
	stats := placer.Stats()
	if stats.Degraded != 1 || stats.Quarantined != 0 || stats.Replicas != 1 {
		t.Fatalf("Stats() = %+v, want one degraded disk and one replica", stats)
	}
}

func TestQuarantineKeepsExistingPlacements(t *testing.T) {
	placer := newPlacer(t, testPlacementConfig())
	ticket := beginPlacement(t, placer, "r1", "d2")
	commitPlacement(t, placer, ticket)
	report, err := placer.Quarantine("d2")
	if err != nil {
		t.Fatalf("Quarantine: %v", err)
	}
	if report.Health != impl.DiskQuarantined || report.Placements != 1 || report.Used != 1 {
		t.Fatalf("Quarantine(d2) = %+v, want the existing placement retained", report)
	}
	stored, ok := placer.Placement("r1")
	if !ok || stored.DiskID != "d2" {
		t.Fatalf("Placement(r1) = %+v/%v, want the placement on d2 kept until eviction", stored, ok)
	}
	if _, err := placer.Recover("d2"); !errors.Is(err, impl.ErrDiskBusy) {
		t.Fatalf("Recover on a disk that still holds a placement = %v, want ErrDiskBusy", err)
	}
	if _, err := placer.Quarantine("d2"); !errors.Is(err, impl.ErrDiskState) {
		t.Fatalf("repeated Quarantine = %v, want ErrDiskState", err)
	}
	stats := placer.Stats()
	if stats.Quarantined != 1 || stats.Replicas != 1 {
		t.Fatalf("Stats() = %+v, want one quarantined disk with one replica", stats)
	}
}

func TestPlaceRejectsInvalidReplica(t *testing.T) {
	placer := newPlacer(t, testPlacementConfig())
	if _, err := placer.Place(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Place with an empty replica = %v, want ErrInvalidArgument", err)
	}
	placeReplica(t, placer, "r1")
	if _, err := placer.Place("r1"); !errors.Is(err, impl.ErrReplicaExists) {
		t.Fatalf("repeated Place(r1) = %v, want ErrReplicaExists", err)
	}
	if got := placer.ReplicaCount(); got != 1 {
		t.Fatalf("ReplicaCount() = %d, want 1", got)
	}
	stats := placer.Stats()
	if stats.Rejected != 2 || stats.Places != 1 {
		t.Fatalf("Stats() = %+v, want one placement and two rejections", stats)
	}
}

func TestBeginPlaceRejectsUnknownDisk(t *testing.T) {
	placer := newPlacer(t, testPlacementConfig())
	if _, err := placer.BeginPlace("r1", "d9"); !errors.Is(err, impl.ErrDiskMissing) {
		t.Fatalf("BeginPlace on an unknown disk = %v, want ErrDiskMissing", err)
	}
	if _, err := placer.BeginPlace("", "d1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginPlace with an empty replica = %v, want ErrInvalidArgument", err)
	}
	ticket := beginPlacement(t, placer, "r1", "d1")
	if _, err := placer.BeginPlace("r1", "d1"); !errors.Is(err, impl.ErrReplicaExists) {
		t.Fatalf("second BeginPlace for the same replica = %v, want ErrReplicaExists", err)
	}
	if err := placer.AbortPlace(ticket); err != nil {
		t.Fatalf("AbortPlace: %v", err)
	}
	if got := placer.ReplicaCount(); got != 0 {
		t.Fatalf("ReplicaCount() after the abort = %d, want 0", got)
	}
}

func TestCommitRejectsUnknownTicket(t *testing.T) {
	placer := newPlacer(t, testPlacementConfig())
	if _, err := placer.CommitPlace(impl.PlaceTicket{Sequence: 99, ReplicaID: "r1", DiskID: "d1", Slot: 0}); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("CommitPlace with an unknown ticket = %v, want ErrTicketMissing", err)
	}
	if err := placer.AbortPlace(impl.PlaceTicket{Sequence: 99, ReplicaID: "r1", DiskID: "d1"}); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("AbortPlace with an unknown ticket = %v, want ErrTicketMissing", err)
	}
	if got := placer.ReplicaCount(); got != 0 {
		t.Fatalf("ReplicaCount() = %d, want no placement", got)
	}
	stats := placer.Stats()
	if stats.Rejected != 2 || stats.Places != 0 {
		t.Fatalf("Stats() = %+v, want two rejections", stats)
	}
}

func TestSlotCapacityQuota(t *testing.T) {
	cfg := testPlacementConfig()
	cfg.Disks = 2
	cfg.SlotsPerDisk = 2
	placer := newPlacer(t, cfg)
	for _, replicaID := range []string{"r1", "r2", "r3", "r4"} {
		placeReplica(t, placer, replicaID)
	}
	if _, err := placer.Place("r5"); !errors.Is(err, impl.ErrNoCapacity) {
		t.Fatalf("Place with every slot used = %v, want ErrNoCapacity", err)
	}
	if got := placer.ReplicaCount(); got != 4 {
		t.Fatalf("ReplicaCount() = %d, want 4", got)
	}
	if err := placer.Release("r1"); err != nil {
		t.Fatalf("Release: %v", err)
	}
	report := placeReplica(t, placer, "r5")
	if report.Placement.DiskID != "d1" || report.Placement.Slot != 0 {
		t.Fatalf("Place after Release = %+v, want the freed d1 slot 0", report.Placement)
	}
	stats := placer.Stats()
	if stats.Rejected != 1 || stats.Releases != 1 || stats.Places != 5 {
		t.Fatalf("Stats() = %+v, want five placements, one release and one rejection", stats)
	}
}

func TestEvictStaysWithinBudget(t *testing.T) {
	cfg := testPlacementConfig()
	cfg.EvictBudget = 1
	placer := newPlacer(t, cfg)
	first := beginPlacement(t, placer, "r1", "d2")
	commitPlacement(t, placer, first)
	second := beginPlacement(t, placer, "r2", "d2")
	commitPlacement(t, placer, second)
	if _, err := placer.Quarantine("d2"); err != nil {
		t.Fatalf("Quarantine: %v", err)
	}
	report, err := placer.Evict()
	if err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if report.Examined != 1 || report.Moved != 1 || report.Skipped != 0 || report.Quarantined != 1 || report.BudgetLeft != 0 {
		t.Fatalf("first Evict = %+v, want one placement moved", report)
	}
	secondPass, err := placer.Evict()
	if err != nil {
		t.Fatalf("second Evict: %v", err)
	}
	if secondPass.Moved != 1 || secondPass.Quarantined != 0 {
		t.Fatalf("second Evict = %+v, want the last quarantined placement moved", secondPass)
	}
	empty, err := placer.Evict()
	if err != nil {
		t.Fatalf("empty Evict: %v", err)
	}
	if empty.Examined != 0 || empty.Moved != 0 || empty.BudgetLeft != cfg.EvictBudget || empty.Generation != secondPass.Generation {
		t.Fatalf("empty Evict = %+v, want no change", empty)
	}
	for _, replicaID := range []string{"r1", "r2"} {
		stored, ok := placer.Placement(replicaID)
		if !ok || stored.DiskID == "d2" {
			t.Fatalf("Placement(%s) = %+v/%v, want a placement off the quarantined disk", replicaID, stored, ok)
		}
	}
}

func TestSnapshotRoundTripKeepsPlacements(t *testing.T) {
	cfg := testPlacementConfig()
	placer := newPlacer(t, cfg)
	placeReplica(t, placer, "r1")
	ticket := beginPlacement(t, placer, "r2", "d2")
	commitPlacement(t, placer, ticket)
	if _, err := placer.MarkDegraded("d3"); err != nil {
		t.Fatalf("MarkDegraded: %v", err)
	}
	data, err := placer.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewReplicaPlacer(impl.PlacementConfig{Disks: 2, SlotsPerDisk: 2, MaxReplicas: 2, EvictBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.ReplicaCount(); got != 2 {
		t.Fatalf("ReplicaCount() after restore = %d, want 2", got)
	}
	if stored, ok := fresh.Placement("r2"); !ok || stored.DiskID != "d2" || stored.Slot != 0 {
		t.Fatalf("Placement(r2) after restore = %+v/%v, want the d2 slot 0 placement", stored, ok)
	}
	if disk, ok := fresh.DiskState("d3"); !ok || disk.Health != impl.DiskDegraded {
		t.Fatalf("DiskState(d3) after restore = %+v/%v, want the degraded disk", disk, ok)
	}
	next := placeReplica(t, fresh, "r3")
	if next.Placement.Revision != 3 {
		t.Fatalf("Place after restore = %+v, want revision 3", next.Placement)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	cfg := testPlacementConfig()
	placer := newPlacer(t, cfg)
	placeReplica(t, placer, "r1")
	good, err := placer.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-placer-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := placer.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := placer.ReplicaCount(); got != 1 {
			t.Fatalf("ReplicaCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := placer.Revision(); got != 1 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 1", i, got)
		}
		if got := placer.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
	}
	placeReplica(t, placer, "r2")
	if got := placer.ReplicaCount(); got != 2 {
		t.Fatalf("ReplicaCount() after the rejected payloads = %d, want 2", got)
	}
}

func TestParallelPlaceDistinctReplicas(t *testing.T) {
	cfg := testPlacementConfig()
	cfg.Disks = 4
	cfg.SlotsPerDisk = 4
	placer := newPlacer(t, cfg)
	const replicas = 6
	var wg sync.WaitGroup
	failures := make(chan error, replicas)
	for i := 0; i < replicas; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			replicaID := fmt.Sprintf("r%d", index)
			if _, err := placer.Place(replicaID); err != nil {
				failures <- fmt.Errorf("Place(%s): %w", replicaID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel place: %v", err)
	}
	if got := placer.ReplicaCount(); got != replicas {
		t.Fatalf("ReplicaCount() = %d, want %d", got, replicas)
	}
	seen := make(map[string]int, replicas)
	for i := 0; i < replicas; i++ {
		replicaID := fmt.Sprintf("r%d", i)
		stored, ok := placer.Placement(replicaID)
		if !ok {
			t.Fatalf("Placement(%s) missing after parallel placement", replicaID)
		}
		slotKey := fmt.Sprintf("%s/%d", stored.DiskID, stored.Slot)
		if previous, exists := seen[slotKey]; exists {
			t.Fatalf("replicas %d and %d share slot %s", previous, i, slotKey)
		}
		seen[slotKey] = i
	}
	stats := placer.Stats()
	if stats.Replicas != replicas || stats.Places != replicas || stats.Generation != 1+replicas {
		t.Fatalf("Stats() = %+v, want %d placements at generation %d", stats, replicas, 1+replicas)
	}
}
