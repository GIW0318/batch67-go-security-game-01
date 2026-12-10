package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-uid-map-seal-gate"
)

func testMapConfig() impl.UIDMapConfig {
	return impl.UIDMapConfig{MaxRanges: 8, NamespaceCap: 16}
}

func newMapGate(t *testing.T) *impl.UIDMapGate {
	t.Helper()
	return impl.NewUIDMapGate(testMapConfig())
}

func createNS(t *testing.T, gate *impl.UIDMapGate, nsid string) impl.MapNamespace {
	t.Helper()
	namespace, err := gate.CreateNS(nsid)
	if err != nil {
		t.Fatalf("CreateNS(%s): %v", nsid, err)
	}
	return namespace
}

func writeMap(t *testing.T, gate *impl.UIDMapGate, nsid string, inside, outside, count uint32, epoch uint64) impl.MapReceipt {
	t.Helper()
	receipt, err := gate.WriteMap(nsid, inside, outside, count, epoch)
	if err != nil {
		t.Fatalf("WriteMap(%s, %d, %d, %d, %d): %v", nsid, inside, outside, count, epoch, err)
	}
	return receipt
}

func translate(t *testing.T, gate *impl.UIDMapGate, nsid string, inside uint32) impl.MapVerdict {
	t.Helper()
	verdict, err := gate.Translate(nsid, inside)
	if err != nil {
		t.Fatalf("Translate(%s, %d): %v", nsid, inside, err)
	}
	return verdict
}

func TestNewMapGateStartsEmpty(t *testing.T) {
	cfg := testMapConfig()
	gate := impl.NewUIDMapGate(cfg)
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh gate", got)
	}
	if got := gate.NamespaceCount(); got != 0 {
		t.Fatalf("NamespaceCount() = %d, want no namespaces", got)
	}
	if got := gate.SealedCount(); got != 0 {
		t.Fatalf("SealedCount() = %d, want no sealed namespaces", got)
	}
	if got := gate.TotalRanges(); got != 0 {
		t.Fatalf("TotalRanges() = %d, want no intervals", got)
	}
	if _, ok := gate.Namespace("ns-1"); ok {
		t.Fatal("Namespace reported a namespace that was never created")
	}
	if got := gate.Namespaces(); len(got) != 0 {
		t.Fatalf("Namespaces() = %+v, want none", got)
	}
	if got := gate.RangeCount("ns-1"); got != 0 {
		t.Fatalf("RangeCount() = %d, want 0", got)
	}
	if got := gate.Ranges("ns-1"); len(got) != 0 {
		t.Fatalf("Ranges() = %+v, want none", got)
	}
	if _, ok := gate.LookupRange("ns-1", 1000); ok {
		t.Fatal("LookupRange reported an interval that was never written")
	}
	stats := gate.Stats()
	if stats.Namespaces != 0 || stats.Ranges != 0 || stats.Writes != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty gate at generation 1", stats)
	}
	namespace := createNS(t, gate, "ns-1")
	if namespace.NSID != "ns-1" || namespace.Ranges != 0 || namespace.Sealed || namespace.Epoch != 1 || namespace.Generation != 1 {
		t.Fatalf("CreateNS = %+v, want an empty unsealed namespace at epoch 1", namespace)
	}
}

func TestConfigureAdoptsNewBounds(t *testing.T) {
	gate := newMapGate(t)
	wider := testMapConfig()
	wider.MaxRanges = 16
	wider.NamespaceCap = 32
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	namespace := createNS(t, gate, "ns-1")
	if namespace.Epoch != 1 || namespace.Sealed {
		t.Fatalf("CreateNS after configuration = %+v, want an unsealed namespace", namespace)
	}
	stats := gate.Stats()
	if stats.Generation != 2 || stats.Namespaces != 1 {
		t.Fatalf("Stats() = %+v, want generation 2 and one namespace", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testMapConfig()
	gate := impl.NewUIDMapGate(cfg)
	cases := []struct {
		name string
		cfg  impl.UIDMapConfig
	}{
		{"zero ranges", impl.UIDMapConfig{MaxRanges: 0, NamespaceCap: 4}},
		{"negative ranges", impl.UIDMapConfig{MaxRanges: -2, NamespaceCap: 4}},
		{"zero namespaces", impl.UIDMapConfig{MaxRanges: 4, NamespaceCap: 0}},
		{"negative namespaces", impl.UIDMapConfig{MaxRanges: 4, NamespaceCap: -3}},
	}
	for _, testCase := range cases {
		if err := gate.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestCreateAndWriteMapping(t *testing.T) {
	gate := newMapGate(t)
	createNS(t, gate, "ns-1")
	receipt := writeMap(t, gate, "ns-1", 1000, 2000, 4, 1)
	if receipt.NSID != "ns-1" || receipt.Inside != 1000 || receipt.Outside != 2000 || receipt.Count != 4 {
		t.Fatalf("WriteMap = %+v, want the interval 1000..2003 to 2000..2003", receipt)
	}
	if receipt.Ranges != 1 || receipt.Sealed || receipt.Epoch != 2 {
		t.Fatalf("WriteMap = %+v, want one interval at epoch 2", receipt)
	}
	first := translate(t, gate, "ns-1", 1000)
	if !first.Mapped || first.Outside != 2000 || first.Epoch != 2 {
		t.Fatalf("Translate(1000) = %+v, want outside 2000", first)
	}
	last := translate(t, gate, "ns-1", 1003)
	if !last.Mapped || last.Outside != 2003 {
		t.Fatalf("Translate(1003) = %+v, want the last identifier of the interval", last)
	}
	miss := translate(t, gate, "ns-1", 1004)
	if miss.Mapped || miss.Outside != 0 {
		t.Fatalf("Translate(1004) = %+v, want an unmapped identifier", miss)
	}
	interval, ok := gate.LookupRange("ns-1", 1002)
	if !ok || interval.Inside != 1000 || interval.Outside != 2002 || interval.Count != 4 {
		t.Fatalf("LookupRange = %+v/%v, want the covering interval", interval, ok)
	}
	if got := gate.RangeCount("ns-1"); got != 1 {
		t.Fatalf("RangeCount() = %d, want 1", got)
	}
	if got := gate.TotalRanges(); got != 1 {
		t.Fatalf("TotalRanges() = %d, want 1", got)
	}
	stats := gate.Stats()
	if stats.Namespaces != 1 || stats.Ranges != 1 || stats.Writes != 1 || stats.Translations != 3 || stats.Hits != 2 || stats.Misses != 1 {
		t.Fatalf("Stats() = %+v, want one write and two of three translations mapped", stats)
	}
}

func TestWriteBatchIsAtomic(t *testing.T) {
	gate := newMapGate(t)
	createNS(t, gate, "ns-1")
	inputs := []impl.MapInput{
		{Inside: 1000, Outside: 2000, Count: 4},
		{Inside: 2000, Outside: 3000, Count: 2},
		{Inside: 4000, Outside: 5000, Count: 1},
	}
	receipts, err := gate.WriteBatch("ns-1", inputs, 1)
	if err != nil {
		t.Fatalf("WriteBatch: %v", err)
	}
	if len(receipts) != 3 {
		t.Fatalf("WriteBatch returned %d receipts, want 3", len(receipts))
	}
	for i, receipt := range receipts {
		if receipt.Ranges != i+1 || receipt.Epoch != uint64(i+2) {
			t.Fatalf("WriteBatch receipt %d = %+v, want range count %d at epoch %d", i, receipt, i+1, i+2)
		}
	}
	if got := gate.RangeCount("ns-1"); got != 3 {
		t.Fatalf("RangeCount() = %d, want 3", got)
	}
	if verdict := translate(t, gate, "ns-1", 2001); !verdict.Mapped || verdict.Outside != 3001 {
		t.Fatalf("Translate(2001) = %+v, want outside 3001", verdict)
	}
	invalid := []impl.MapInput{
		{Inside: 6000, Outside: 7000, Count: 2},
		{Inside: 7000, Outside: 8000, Count: 0},
	}
	if _, err := gate.WriteBatch("ns-1", invalid, 4); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("WriteBatch with an empty interval = %v, want ErrInvalidArgument", err)
	}
	if got := gate.RangeCount("ns-1"); got != 3 {
		t.Fatalf("RangeCount() after the rejected batch = %d, want the batch to be atomic", got)
	}
	if _, ok := gate.LookupRange("ns-1", 6000); ok {
		t.Fatal("LookupRange reported an interval from a rejected batch")
	}
	stats := gate.Stats()
	if stats.Writes != 3 || stats.Ranges != 3 {
		t.Fatalf("Stats() = %+v, want three writes and three intervals", stats)
	}
}

func TestSealReportsState(t *testing.T) {
	gate := newMapGate(t)
	createNS(t, gate, "ns-1")
	writeMap(t, gate, "ns-1", 1000, 2000, 4, 1)
	writeMap(t, gate, "ns-1", 2000, 3000, 2, 2)
	report, err := gate.Seal("ns-1", 3)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if report.NSID != "ns-1" || report.Ranges != 2 || !report.Sealed || report.Epoch != 4 {
		t.Fatalf("Seal = %+v, want two intervals sealed at epoch 4", report)
	}
	if report.Generation != 4 {
		t.Fatalf("Seal generation = %d, want 4", report.Generation)
	}
	sealed, err := gate.Sealed("ns-1")
	if err != nil || !sealed {
		t.Fatalf("Sealed() = %v/%v, want true", sealed, err)
	}
	namespace, ok := gate.Namespace("ns-1")
	if !ok || !namespace.Sealed || namespace.Ranges != 2 || namespace.Epoch != 4 {
		t.Fatalf("Namespace = %+v/%v, want the sealed namespace at epoch 4", namespace, ok)
	}
	if got := gate.SealedCount(); got != 1 {
		t.Fatalf("SealedCount() = %d, want 1", got)
	}
	if verdict := translate(t, gate, "ns-1", 2001); !verdict.Mapped || verdict.Outside != 3001 {
		t.Fatalf("Translate after sealing = %+v, want the mapping still readable", verdict)
	}
	stats := gate.Stats()
	if stats.Seals != 1 || stats.Sealed != 1 || stats.Ranges != 2 {
		t.Fatalf("Stats() = %+v, want one seal over two intervals", stats)
	}
}

func TestDestroyNamespaceReclaimsCapacity(t *testing.T) {
	gate := newMapGate(t)
	createNS(t, gate, "ns-1")
	createNS(t, gate, "ns-2")
	writeMap(t, gate, "ns-1", 1000, 2000, 4, 1)
	removed, err := gate.DestroyNS("ns-1")
	if err != nil {
		t.Fatalf("DestroyNS: %v", err)
	}
	if !removed {
		t.Fatal("DestroyNS reported that a present namespace was absent")
	}
	if got := gate.NamespaceCount(); got != 1 {
		t.Fatalf("NamespaceCount() = %d, want one remaining namespace", got)
	}
	if got := gate.TotalRanges(); got != 0 {
		t.Fatalf("TotalRanges() = %d, want the intervals removed with the namespace", got)
	}
	if _, ok := gate.Namespace("ns-1"); ok {
		t.Fatal("Namespace still reports the destroyed namespace")
	}
	if _, err := gate.Translate("ns-1", 1000); !errors.Is(err, impl.ErrNSUnknown) {
		t.Fatalf("Translate on the destroyed namespace = %v, want ErrNSUnknown", err)
	}
	again, err := gate.DestroyNS("ns-1")
	if err != nil || again {
		t.Fatalf("repeated DestroyNS = %v/%v, want a no-op", again, err)
	}
	createNS(t, gate, "ns-3")
	if got := gate.NamespaceCount(); got != 2 {
		t.Fatalf("NamespaceCount() = %d, want the reclaimed capacity reused", got)
	}
}

func TestCreateRejectsInvalidNamespace(t *testing.T) {
	gate := newMapGate(t)
	createNS(t, gate, "ns-1")
	if _, err := gate.CreateNS(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CreateNS with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.CreateNS("ns-1"); !errors.Is(err, impl.ErrNSExists) {
		t.Fatalf("duplicate CreateNS = %v, want ErrNSExists", err)
	}
	if got := gate.NamespaceCount(); got != 1 {
		t.Fatalf("NamespaceCount() = %d, want the single accepted namespace", got)
	}
	stored, ok := gate.Namespace("ns-1")
	if !ok || stored.Ranges != 0 || stored.Sealed || stored.Epoch != 1 {
		t.Fatalf("Namespace = %+v/%v, want the untouched namespace", stored, ok)
	}
}

func TestWriteRejectsInvalidIntervals(t *testing.T) {
	gate := newMapGate(t)
	createNS(t, gate, "ns-1")
	if _, err := gate.WriteMap("ns-1", 1000, 2000, 0, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("WriteMap with an empty interval = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.WriteMap("ns-1", 4294967295, 2000, 2, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("WriteMap with an overflowing inside interval = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.WriteMap("ns-1", 1000, 4294967295, 2, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("WriteMap with an overflowing outside interval = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.WriteMap("", 1000, 2000, 1, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("WriteMap with an empty namespace = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.WriteMap("ns-9", 1000, 2000, 1, 1); !errors.Is(err, impl.ErrNSUnknown) {
		t.Fatalf("WriteMap on an unknown namespace = %v, want ErrNSUnknown", err)
	}
	if got := gate.RangeCount("ns-1"); got != 0 {
		t.Fatalf("RangeCount() = %d, want no interval from a rejected write", got)
	}
	stats := gate.Stats()
	if stats.Writes != 0 || stats.Unknown != 1 || stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want five rejections and no writes", stats)
	}
}

func TestTranslateRejectsUnknownNamespace(t *testing.T) {
	gate := newMapGate(t)
	createNS(t, gate, "ns-1")
	writeMap(t, gate, "ns-1", 1000, 2000, 4, 1)
	if _, err := gate.Translate("ns-9", 1000); !errors.Is(err, impl.ErrNSUnknown) {
		t.Fatalf("Translate on an unknown namespace = %v, want ErrNSUnknown", err)
	}
	if _, err := gate.Translate("", 1000); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Translate with an empty namespace = %v, want ErrInvalidArgument", err)
	}
	verdicts, err := gate.TranslateBatch("ns-1", []uint32{1000, 9999})
	if err != nil {
		t.Fatalf("TranslateBatch: %v", err)
	}
	if len(verdicts) != 2 {
		t.Fatalf("TranslateBatch returned %d verdicts, want 2", len(verdicts))
	}
	if !verdicts[0].Mapped || verdicts[0].Outside != 2000 {
		t.Fatalf("TranslateBatch verdict 0 = %+v, want outside 2000", verdicts[0])
	}
	if verdicts[1].Mapped {
		t.Fatalf("TranslateBatch verdict 1 = %+v, want an unmapped identifier", verdicts[1])
	}
	stats := gate.Stats()
	if stats.Translations != 2 || stats.Hits != 1 || stats.Misses != 1 {
		t.Fatalf("Stats() = %+v, want one hit and one miss", stats)
	}
}

func TestRangeCapacityRejectsOverflow(t *testing.T) {
	cfg := testMapConfig()
	cfg.MaxRanges = 3
	gate := impl.NewUIDMapGate(cfg)
	createNS(t, gate, "ns-1")
	for i := 0; i < 3; i++ {
		writeMap(t, gate, "ns-1", uint32(i*10), uint32(1000+i*10), 1, uint64(i+1))
	}
	if got := gate.RangeCount("ns-1"); got != 3 {
		t.Fatalf("RangeCount() = %d, want 3", got)
	}
	if _, err := gate.WriteMap("ns-1", 40, 4000, 1, 4); !errors.Is(err, impl.ErrRangeLimit) {
		t.Fatalf("WriteMap beyond the range capacity = %v, want ErrRangeLimit", err)
	}
	if got := gate.RangeCount("ns-1"); got != 3 {
		t.Fatalf("RangeCount() after the rejected write = %d, want 3", got)
	}
	if verdict := translate(t, gate, "ns-1", 20); !verdict.Mapped || verdict.Outside != 1020 {
		t.Fatalf("Translate after the rejected write = %+v, want the existing interval", verdict)
	}
}

func TestNamespaceCapacityRejectsOverflow(t *testing.T) {
	cfg := testMapConfig()
	cfg.NamespaceCap = 3
	gate := impl.NewUIDMapGate(cfg)
	for i := 0; i < 3; i++ {
		createNS(t, gate, fmt.Sprintf("ns-%d", i+1))
	}
	if got := gate.NamespaceCount(); got != 3 {
		t.Fatalf("NamespaceCount() = %d, want 3", got)
	}
	if _, err := gate.CreateNS("ns-4"); !errors.Is(err, impl.ErrNSLimit) {
		t.Fatalf("CreateNS beyond the capacity = %v, want ErrNSLimit", err)
	}
	if got := gate.NamespaceCount(); got != 3 {
		t.Fatalf("NamespaceCount() after the rejected creation = %d, want 3", got)
	}
	if got := gate.Namespaces(); len(got) != 3 {
		t.Fatalf("Namespaces() = %+v, want three namespaces", got)
	}
	stats := gate.Stats()
	if stats.Namespaces != 3 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want three namespaces and one rejection", stats)
	}
}

func TestSnapshotRoundTripKeepsNamespaces(t *testing.T) {
	cfg := testMapConfig()
	gate := impl.NewUIDMapGate(cfg)
	createNS(t, gate, "ns-1")
	createNS(t, gate, "ns-2")
	writeMap(t, gate, "ns-1", 1000, 2000, 4, 1)
	writeMap(t, gate, "ns-1", 2000, 3000, 2, 2)
	if _, err := gate.Seal("ns-1", 3); err != nil {
		t.Fatalf("Seal: %v", err)
	}
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewUIDMapGate(impl.UIDMapConfig{MaxRanges: 1, NamespaceCap: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.NamespaceCount(); got != 2 {
		t.Fatalf("NamespaceCount() after restore = %d, want 2", got)
	}
	if got := fresh.TotalRanges(); got != 2 {
		t.Fatalf("TotalRanges() after restore = %d, want 2", got)
	}
	namespace, ok := fresh.Namespace("ns-1")
	if !ok || namespace.Ranges != 2 {
		t.Fatalf("Namespace(ns-1) after restore = %+v/%v, want two intervals", namespace, ok)
	}
	if verdict := translate(t, fresh, "ns-1", 2001); !verdict.Mapped || verdict.Outside != 3001 {
		t.Fatalf("Translate after restore = %+v, want outside 3001", verdict)
	}
	createNS(t, fresh, "ns-3")
	writeMap(t, fresh, "ns-2", 5000, 6000, 1, 1)
	if verdict := translate(t, fresh, "ns-2", 5000); !verdict.Mapped || verdict.Outside != 6000 {
		t.Fatalf("Translate on the restored namespace = %+v, want outside 6000", verdict)
	}
	stats := fresh.Stats()
	if stats.Namespaces != 3 || stats.Ranges != 3 || stats.Seals != 1 {
		t.Fatalf("Stats() after restore = %+v, want two restored intervals, one new interval and one seal", stats)
	}
}

func TestParallelNamespacesWriteSeparateRanges(t *testing.T) {
	cfg := testMapConfig()
	cfg.NamespaceCap = 16
	gate := impl.NewUIDMapGate(cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			nsid := fmt.Sprintf("ns-%d", index+1)
			if _, err := gate.CreateNS(nsid); err != nil {
				failures <- fmt.Errorf("CreateNS(%s): %w", nsid, err)
				return
			}
			inside := uint32(1000 + index*100)
			outside := uint32(2000 + index*100)
			if _, err := gate.WriteMap(nsid, inside, outside, 4, 1); err != nil {
				failures <- fmt.Errorf("WriteMap(%s): %w", nsid, err)
				return
			}
			verdict, err := gate.Translate(nsid, inside)
			if err != nil {
				failures <- fmt.Errorf("Translate(%s): %w", nsid, err)
				return
			}
			if !verdict.Mapped || verdict.Outside != outside {
				failures <- fmt.Errorf("Translate(%s) = %+v, want outside %d", nsid, verdict, outside)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel namespace: %v", err)
	}
	if got := gate.NamespaceCount(); got != 6 {
		t.Fatalf("NamespaceCount() = %d, want six independent namespaces", got)
	}
	if got := gate.TotalRanges(); got != 6 {
		t.Fatalf("TotalRanges() = %d, want six independent intervals", got)
	}
	stats := gate.Stats()
	if stats.Namespaces != 6 || stats.Ranges != 6 || stats.Writes != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six namespaces with one interval each", stats)
	}
}

func TestWritesAdvanceEpochAndKeepOrder(t *testing.T) {
	gate := newMapGate(t)
	createNS(t, gate, "ns-1")
	first := writeMap(t, gate, "ns-1", 3000, 4000, 1, 1)
	second := writeMap(t, gate, "ns-1", 1000, 2000, 1, first.Epoch)
	third := writeMap(t, gate, "ns-1", 2000, 3000, 1, second.Epoch)
	if first.Epoch != 2 || second.Epoch != 3 || third.Epoch != 4 {
		t.Fatalf("epochs = %d, %d, %d, want 2, 3, 4", first.Epoch, second.Epoch, third.Epoch)
	}
	if third.Ranges != 3 || third.Sealed {
		t.Fatalf("third write = %+v, want three intervals unsealed", third)
	}
	namespace, ok := gate.Namespace("ns-1")
	if !ok || namespace.Epoch != 4 || namespace.Ranges != 3 || namespace.Generation != 4 {
		t.Fatalf("Namespace = %+v/%v, want epoch 4 with three intervals", namespace, ok)
	}
	ranges := gate.Ranges("ns-1")
	if len(ranges) != 3 {
		t.Fatalf("Ranges() = %+v, want three intervals", ranges)
	}
	for i, expected := range []uint32{1000, 2000, 3000} {
		if ranges[i].Inside != expected {
			t.Fatalf("Ranges()[%d] = %+v, want inside %d in ascending order", i, ranges[i], expected)
		}
	}
	if got := gate.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after three writes", got)
	}
	audit, err := gate.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Namespaces != 1 || audit.Ranges != 3 || audit.Sealed != 0 || audit.Inconsistent != 0 {
		t.Fatalf("Audit = %+v, want one consistent namespace with three intervals", audit)
	}
}
