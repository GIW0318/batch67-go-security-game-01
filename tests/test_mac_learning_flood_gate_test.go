package task

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

	impl "gsb/batch67-go-safety-vuln-05"
)

func macFloodConfig() impl.FloodConfig {
	return impl.FloodConfig{
		PortCount:              4,
		UplinkPort:             4,
		MaxEntries:             16,
		MaxLearnPerPort:        3,
		TableHighWaterPermille: 800,
		FreezeBaseMs:           1000,
		FreezeMaxMs:            8000,
		ObservingMs:            500,
		MaxPenalties:           2,
	}
}

func newFloodGate(t *testing.T, cfg impl.FloodConfig) *impl.MacLearningFloodGate {
	t.Helper()
	gate, err := impl.NewMacLearningFloodGate(cfg)
	if err != nil {
		t.Fatalf("NewMacLearningFloodGate: %v", err)
	}
	if gate == nil {
		t.Fatal("NewMacLearningFloodGate returned nil")
	}
	return gate
}

func testMAC(value int) string {
	return fmt.Sprintf("aa:bb:cc:00:00:%02x", value)
}

func sendFrame(t *testing.T, gate *impl.MacLearningFloodGate, source, dest int, ingress int, tick int64) impl.FrameResult {
	t.Helper()
	result, err := gate.ProcessFrame(impl.Frame{SourceMAC: testMAC(source), DestMAC: testMAC(dest), IngressPort: ingress, TickMs: tick})
	if err != nil {
		t.Fatalf("ProcessFrame(%d->%d): %v", source, dest, err)
	}
	return result
}

func wantPorts(t *testing.T, got []int, want ...int) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("output ports = %v, want %v", got, want)
	}
}

func TestFloodConfigValidation(t *testing.T) {
	if _, err := impl.NewMacLearningFloodGate(macFloodConfig()); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	bad := macFloodConfig()
	bad.UplinkPort = 9
	if _, err := impl.NewMacLearningFloodGate(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("bad uplink error = %v, want ErrInvalidConfig", err)
	}
}

func TestStaticEntryBindingAndConflict(t *testing.T) {
	gate := newFloodGate(t, macFloodConfig())
	if err := gate.AddStaticEntry(testMAC(1), 1); err != nil {
		t.Fatalf("AddStaticEntry: %v", err)
	}
	entry, ok := gate.Lookup(testMAC(1))
	if !ok || entry.Port != 1 || entry.Kind != impl.KindStatic {
		t.Fatalf("static entry = %+v, ok=%v", entry, ok)
	}
	if gate.TableSize() != 1 {
		t.Fatalf("table size = %d, want 1", gate.TableSize())
	}
	if err := gate.AddStaticEntry(testMAC(1), 2); !errors.Is(err, impl.ErrMacConflict) {
		t.Fatalf("conflicting static entry error = %v, want ErrMacConflict", err)
	}
	if err := gate.AddStaticEntry("not-a-mac", 1); !errors.Is(err, impl.ErrInvalidMAC) {
		t.Fatalf("invalid mac error = %v, want ErrInvalidMAC", err)
	}
}

func TestDynamicLearningOfUnknownSource(t *testing.T) {
	gate := newFloodGate(t, macFloodConfig())
	result := sendFrame(t, gate, 1, 200, 1, 10)
	if result.Action != "learned" {
		t.Fatalf("action = %q, want learned", result.Action)
	}
	if result.TableSize != 1 {
		t.Fatalf("result table size = %d, want 1", result.TableSize)
	}
	wantPorts(t, result.OutputPorts, 2, 3, 4)
	entry, ok := gate.Lookup(testMAC(1))
	if !ok || entry.Kind != impl.KindDynamic || entry.Port != 1 {
		t.Fatalf("learned entry = %+v, ok=%v", entry, ok)
	}
}

func TestExistingSourceRefreshedWithoutGrowth(t *testing.T) {
	gate := newFloodGate(t, macFloodConfig())
	sendFrame(t, gate, 1, 200, 1, 10)
	result := sendFrame(t, gate, 1, 201, 1, 20)
	if result.Action != "refreshed" {
		t.Fatalf("action = %q, want refreshed", result.Action)
	}
	stats := gate.Stats()
	if stats.Learned != 1 || stats.Refreshed != 1 || stats.TableSize != 1 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestUnknownDestinationFloodsAllOtherPorts(t *testing.T) {
	gate := newFloodGate(t, macFloodConfig())
	result := sendFrame(t, gate, 1, 2, 1, 10)
	if result.Protected {
		t.Fatal("empty table should not be under flood protection")
	}
	wantPorts(t, result.OutputPorts, 2, 3, 4)
}

func TestPerPortLearnQuotaFreezesPort(t *testing.T) {
	gate := newFloodGate(t, macFloodConfig())
	sendFrame(t, gate, 1, 201, 1, 100)
	sendFrame(t, gate, 2, 202, 1, 110)
	sendFrame(t, gate, 3, 203, 1, 120)
	result := sendFrame(t, gate, 4, 204, 1, 130)
	if result.Action != "blocked" || result.Reason != "port_limit" {
		t.Fatalf("result = %+v, want blocked by port_limit", result)
	}
	status, ok := gate.PortState(1)
	if !ok || status.State != impl.PortFrozen || status.Penalties != 1 {
		t.Fatalf("port status = %+v, ok=%v", status, ok)
	}
	if status.FrozenUntil != 1130 {
		t.Fatalf("frozen until = %d, want 1130", status.FrozenUntil)
	}
	if gate.TableSize() != 3 {
		t.Fatalf("table size = %d, want 3", gate.TableSize())
	}
}

func TestFrozenPortStopsNewLearningButKeepsEntries(t *testing.T) {
	gate := newFloodGate(t, macFloodConfig())
	sendFrame(t, gate, 1, 201, 1, 100)
	sendFrame(t, gate, 2, 202, 1, 110)
	sendFrame(t, gate, 3, 203, 1, 120)
	sendFrame(t, gate, 4, 204, 1, 130)
	result := sendFrame(t, gate, 5, 205, 1, 140)
	if result.Action != "blocked" || result.Reason != "port_frozen" {
		t.Fatalf("result = %+v, want blocked by port_frozen", result)
	}
	if _, ok := gate.Lookup(testMAC(5)); ok {
		t.Fatal("frozen port learned a new address")
	}
	refreshed := sendFrame(t, gate, 1, 206, 1, 150)
	if refreshed.Action != "refreshed" {
		t.Fatalf("existing entry action = %q, want refreshed", refreshed.Action)
	}
}

func TestFrozenPortRestrictsUnknownDestinationFlood(t *testing.T) {
	cfg := macFloodConfig()
	cfg.AuthenticatedPorts = []int{2}
	gate := newFloodGate(t, cfg)
	sendFrame(t, gate, 1, 201, 1, 100)
	sendFrame(t, gate, 2, 202, 1, 110)
	sendFrame(t, gate, 3, 203, 1, 120)
	result := sendFrame(t, gate, 4, 204, 1, 130)
	if !result.Protected {
		t.Fatal("frozen port did not mark frame as protected")
	}
	wantPorts(t, result.OutputPorts, 2, 4)
}

func TestStaticEntriesSurviveTableFullEviction(t *testing.T) {
	cfg := macFloodConfig()
	cfg.MaxEntries = 2
	cfg.TableHighWaterPermille = 1000
	cfg.MaxLearnPerPort = 5
	gate := newFloodGate(t, cfg)
	if err := gate.AddStaticEntry(testMAC(1), 1); err != nil {
		t.Fatalf("AddStaticEntry: %v", err)
	}
	sendFrame(t, gate, 2, 201, 2, 10)
	sendFrame(t, gate, 3, 202, 3, 20)
	if _, ok := gate.Lookup(testMAC(1)); !ok {
		t.Fatal("static entry was evicted")
	}
	if _, ok := gate.Lookup(testMAC(2)); ok {
		t.Fatal("oldest dynamic entry survived eviction")
	}
	if _, ok := gate.Lookup(testMAC(3)); !ok {
		t.Fatal("new dynamic entry missing")
	}
	if stats := gate.Stats(); stats.Evictions != 1 {
		t.Fatalf("evictions = %d, want 1", stats.Evictions)
	}
}

func TestTableFullWithoutEvictableEntryBlocksLearning(t *testing.T) {
	cfg := macFloodConfig()
	cfg.MaxEntries = 1
	cfg.TableHighWaterPermille = 1000
	gate := newFloodGate(t, cfg)
	if err := gate.AddStaticEntry(testMAC(1), 1); err != nil {
		t.Fatalf("AddStaticEntry: %v", err)
	}
	result := sendFrame(t, gate, 2, 201, 2, 10)
	if result.Action != "blocked" || result.Reason != "table_full" {
		t.Fatalf("result = %+v, want blocked by table_full", result)
	}
	if stats := gate.Stats(); stats.TableFull != 1 || stats.TableSize != 1 {
		t.Fatalf("stats = %+v", stats)
	}
	if _, ok := gate.Lookup(testMAC(2)); ok {
		t.Fatal("full protected table accepted a dynamic entry")
	}
}

func TestRepeatedPenaltyDoublesFreezeDuration(t *testing.T) {
	cfg := macFloodConfig()
	cfg.MaxLearnPerPort = 1
	cfg.MaxPenalties = 2
	gate := newFloodGate(t, cfg)
	sendFrame(t, gate, 1, 201, 1, 100)
	sendFrame(t, gate, 2, 202, 1, 200)
	first, _ := gate.PortState(1)
	if first.FrozenUntil != 1200 {
		t.Fatalf("first frozen until = %d, want 1200", first.FrozenUntil)
	}
	gate.EvaluatePorts(1300)
	gate.EvaluatePorts(1900)
	sendFrame(t, gate, 3, 203, 1, 2000)
	sendFrame(t, gate, 4, 204, 1, 2100)
	second, _ := gate.PortState(1)
	if second.Penalties != 2 || second.FrozenUntil != 4100 {
		t.Fatalf("second freeze = %+v, want penalty 2 until 4100", second)
	}
	if second.FrozenUntil-first.FrozenUntil != 2900 {
		t.Fatalf("unexpected freeze growth: %+v", second)
	}
}

func TestPortMovesFromFrozenToObservingToNormal(t *testing.T) {
	cfg := macFloodConfig()
	cfg.MaxLearnPerPort = 1
	gate := newFloodGate(t, cfg)
	sendFrame(t, gate, 1, 201, 1, 100)
	sendFrame(t, gate, 2, 202, 1, 200)
	gate.EvaluatePorts(1199)
	if status, _ := gate.PortState(1); status.State != impl.PortFrozen {
		t.Fatalf("state before deadline = %q, want frozen", status.State)
	}
	gate.EvaluatePorts(1200)
	if status, _ := gate.PortState(1); status.State != impl.PortObserving || status.ObservingUntil != 1700 {
		t.Fatalf("observing status = %+v", status)
	}
	gate.EvaluatePorts(1700)
	status, _ := gate.PortState(1)
	if status.State != impl.PortNormal || status.LearnedCount != 0 {
		t.Fatalf("normal status = %+v", status)
	}
}

func TestPenaltyCapKeepsPortFrozenPermanently(t *testing.T) {
	cfg := macFloodConfig()
	cfg.MaxLearnPerPort = 1
	cfg.MaxPenalties = 1
	gate := newFloodGate(t, cfg)
	sendFrame(t, gate, 1, 201, 1, 100)
	sendFrame(t, gate, 2, 202, 1, 200)
	gate.EvaluatePorts(1300)
	gate.EvaluatePorts(1800)
	sendFrame(t, gate, 3, 203, 1, 2000)
	sendFrame(t, gate, 4, 204, 1, 2100)
	status, _ := gate.PortState(1)
	if !status.Permanent || !status.Alert {
		t.Fatalf("status = %+v, want permanent with alert", status)
	}
	gate.EvaluatePorts(1 << 50)
	if again, _ := gate.PortState(1); again.State != impl.PortFrozen {
		t.Fatalf("permanent freeze released at large tick: %+v", again)
	}
}

func TestGlobalWatermarkFreezesOffendingPort(t *testing.T) {
	cfg := macFloodConfig()
	cfg.MaxEntries = 10
	cfg.TableHighWaterPermille = 500
	cfg.MaxLearnPerPort = 10
	cfg.AuthenticatedPorts = []int{2}
	gate := newFloodGate(t, cfg)
	for i := 1; i <= 5; i++ {
		sendFrame(t, gate, i, 200+i, 1, int64(i*10))
	}
	result := sendFrame(t, gate, 6, 206, 3, 60)
	if result.Action != "blocked" || result.Reason != "table_watermark" {
		t.Fatalf("result = %+v, want blocked by table_watermark", result)
	}
	if gate.TableSize() != 5 {
		t.Fatalf("table size = %d, want 5", gate.TableSize())
	}
	if status, _ := gate.PortState(3); status.State != impl.PortFrozen {
		t.Fatalf("port 3 state = %q, want frozen", status.State)
	}
	if !result.Protected {
		t.Fatal("watermark frame not protected")
	}
	wantPorts(t, result.OutputPorts, 2, 4)
}

func TestSnapshotRestoreKeepsTableAndPenalties(t *testing.T) {
	cfg := macFloodConfig()
	cfg.MaxLearnPerPort = 1
	gate := newFloodGate(t, cfg)
	sendFrame(t, gate, 1, 201, 1, 50)
	sendFrame(t, gate, 2, 202, 1, 60)
	snapshot, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if err := gate.AddStaticEntry(testMAC(9), 2); err != nil {
		t.Fatalf("AddStaticEntry after snapshot: %v", err)
	}
	if err := gate.Restore(snapshot); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if _, ok := gate.Lookup(testMAC(9)); ok {
		t.Fatal("entry added after snapshot survived restore")
	}
	if _, ok := gate.Lookup(testMAC(1)); !ok {
		t.Fatal("snapshot entry missing after restore")
	}
	status, _ := gate.PortState(1)
	if status.State != impl.PortFrozen || status.FrozenUntil != 1060 {
		t.Fatalf("restored port status = %+v", status)
	}
	gate.EvaluatePorts(200)
	if again, _ := gate.PortState(1); again.State != impl.PortFrozen {
		t.Fatalf("restored frozen port learned early: %+v", again)
	}
	if err := gate.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("empty restore error = %v, want ErrBadSnapshot", err)
	}
}
