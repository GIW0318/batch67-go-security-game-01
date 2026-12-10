package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-dns-zone-transfer-serial"
)

func testZoneConfig() impl.ZoneConfig {
	return impl.ZoneConfig{
		ZoneName:       "example.internal",
		InitialSerial:  41,
		MaxRecords:     16,
		MaxRecordBytes: 32,
		MaxBatchOps:    8,
		SnapshotBudget: 8,
	}
}

func newSlaveZone(t *testing.T, cfg impl.ZoneConfig) *impl.SlaveZone {
	t.Helper()
	zone := impl.NewSlaveZone(cfg)
	if zone == nil {
		t.Fatal("NewSlaveZone returned nil")
	}
	return zone
}

func addOp(name, recordType, value string) impl.RecordOp {
	return impl.RecordOp{Kind: impl.OpAdd, Name: name, Type: recordType, Value: value}
}

func deleteOp(name, recordType string) impl.RecordOp {
	return impl.RecordOp{Kind: impl.OpDelete, Name: name, Type: recordType}
}

func mustApply(t *testing.T, zone *impl.SlaveZone, from, to uint64, ops ...impl.RecordOp) impl.ApplyReport {
	t.Helper()
	report, err := zone.Apply(from, to, ops)
	if err != nil {
		t.Fatalf("Apply(%d, %d, %d ops): %v", from, to, len(ops), err)
	}
	return report
}

func mustLookup(t *testing.T, zone *impl.SlaveZone, name string) []impl.Record {
	t.Helper()
	records, ok := zone.Lookup(name)
	if !ok {
		t.Fatalf("Lookup(%s) reported no records", name)
	}
	return records
}

func TestNewZoneStartsEmpty(t *testing.T) {
	cfg := testZoneConfig()
	zone := newSlaveZone(t, cfg)
	if got := zone.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := zone.State(); got != impl.ZoneOpen {
		t.Fatalf("State() = %q, want %q", got, impl.ZoneOpen)
	}
	if got := zone.ZoneName(); got != "example.internal" {
		t.Fatalf("ZoneName() = %q, want example.internal", got)
	}
	if got := zone.Serial(); got != 41 {
		t.Fatalf("Serial() = %d, want 41", got)
	}
	if got := zone.SOASerial(); got != 41 {
		t.Fatalf("SOASerial() = %d, want 41", got)
	}
	if got := zone.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if zone.RequireFullTransfer() {
		t.Fatal("RequireFullTransfer() is true on a fresh zone")
	}
	if got := zone.BatchCount(); got != 0 {
		t.Fatalf("BatchCount() = %d, want 0", got)
	}
	if got := zone.PendingChanges(); got != 0 {
		t.Fatalf("PendingChanges() = %d, want 0", got)
	}
	if got := zone.RecordCount(); got != 0 {
		t.Fatalf("RecordCount() = %d, want 0", got)
	}
	if got := zone.RRSetCount(); got != 0 {
		t.Fatalf("RRSetCount() = %d, want 0", got)
	}
	if got := zone.Names(); len(got) != 0 {
		t.Fatalf("Names() = %+v, want none", got)
	}
	if _, ok := zone.Lookup("a"); ok {
		t.Fatal("Lookup(a) reported records that were never transferred")
	}
	if _, ok := zone.LastBatch(); ok {
		t.Fatal("LastBatch reported a transfer that never happened")
	}
	stats := zone.Stats()
	if stats.Serial != 41 || stats.Records != 0 || stats.Batches != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty zone at serial 41", stats)
	}
	report, err := zone.Integrity()
	if err != nil {
		t.Fatalf("Integrity: %v", err)
	}
	if !report.Consistent || report.Serial != 41 || report.SOASerial != 41 || report.Records != 0 {
		t.Fatalf("Integrity() = %+v, want a consistent empty zone", report)
	}
}

func TestConfigureBoundsAccepted(t *testing.T) {
	cfg := testZoneConfig()
	zone := newSlaveZone(t, cfg)
	wider := cfg
	wider.MaxRecords = 32
	wider.MaxRecordBytes = 64
	wider.MaxBatchOps = 16
	wider.SnapshotBudget = 16
	if err := zone.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := zone.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := zone.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := zone.Serial(); got != 41 {
		t.Fatalf("Serial() = %d, want the configuration not to move the serial", got)
	}
	report := mustApply(t, zone, 41, 42, addOp("a", "A", "1.1.1.1"))
	if report.ToSerial != 42 || report.Added != 1 || report.Generation != 3 {
		t.Fatalf("Apply = %+v, want the first transfer at generation 3", report)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testZoneConfig()
	zone := newSlaveZone(t, cfg)
	cases := []struct {
		name string
		cfg  impl.ZoneConfig
	}{
		{"empty zone name", impl.ZoneConfig{ZoneName: "", InitialSerial: 1, MaxRecords: 4, MaxRecordBytes: 8, MaxBatchOps: 2, SnapshotBudget: 2}},
		{"zero initial serial", impl.ZoneConfig{ZoneName: "z", InitialSerial: 0, MaxRecords: 4, MaxRecordBytes: 8, MaxBatchOps: 2, SnapshotBudget: 2}},
		{"zero records", impl.ZoneConfig{ZoneName: "z", InitialSerial: 1, MaxRecords: 0, MaxRecordBytes: 8, MaxBatchOps: 2, SnapshotBudget: 2}},
		{"zero record bytes", impl.ZoneConfig{ZoneName: "z", InitialSerial: 1, MaxRecords: 4, MaxRecordBytes: 0, MaxBatchOps: 2, SnapshotBudget: 2}},
		{"zero batch ops", impl.ZoneConfig{ZoneName: "z", InitialSerial: 1, MaxRecords: 4, MaxRecordBytes: 8, MaxBatchOps: 0, SnapshotBudget: 2}},
		{"negative snapshot budget", impl.ZoneConfig{ZoneName: "z", InitialSerial: 1, MaxRecords: 4, MaxRecordBytes: 8, MaxBatchOps: 2, SnapshotBudget: -1}},
	}
	for _, testCase := range cases {
		if err := zone.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := zone.Config(); got != cfg {
		t.Fatalf("Config() after rejected bounds = %+v, want %+v", got, cfg)
	}
	if got := zone.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
	if err := zone.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := zone.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestApplyIncrementUpdatesZone(t *testing.T) {
	zone := newSlaveZone(t, testZoneConfig())
	first, err := zone.Apply(41, 42, []impl.RecordOp{addOp("a", "A", "1.1.1.1")})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if first.FromSerial != 41 || first.ToSerial != 42 || first.Applied != 1 || first.Added != 1 || first.Removed != 0 || first.Generation != 2 {
		t.Fatalf("Apply = %+v, want one added record at generation 2", first)
	}
	if got := zone.Serial(); got != 42 {
		t.Fatalf("Serial() = %d, want 42", got)
	}
	if got := zone.SOASerial(); got != 42 {
		t.Fatalf("SOASerial() = %d, want 42", got)
	}
	records := mustLookup(t, zone, "a")
	if len(records) != 1 || records[0].Name != "a" || records[0].Type != "A" || records[0].Value != "1.1.1.1" {
		t.Fatalf("Lookup(a) = %+v, want the single A record", records)
	}
	if !zone.Exists("a") {
		t.Fatal("Exists(a) is false after an accepted transfer")
	}
	if got := zone.Names(); len(got) != 1 || got[0] != "a" {
		t.Fatalf("Names() = %+v, want [a]", got)
	}
	if got := zone.RecordCount(); got != 1 {
		t.Fatalf("RecordCount() = %d, want 1", got)
	}
	if got := zone.RRSetCount(); got != 1 {
		t.Fatalf("RRSetCount() = %d, want 1", got)
	}
	if got := zone.BatchCount(); got != 1 {
		t.Fatalf("BatchCount() = %d, want 1", got)
	}
	batch, ok := zone.LastBatch()
	if !ok || batch.FromSerial != 41 || batch.ToSerial != 42 || batch.Applied != 1 || batch.Records != 1 || batch.Generation != 2 {
		t.Fatalf("LastBatch() = %+v/%v, want the first transfer", batch, ok)
	}
	second := mustApply(t, zone, 42, 43, addOp("b", "A", "2.2.2.2"))
	if second.Generation != 3 {
		t.Fatalf("second Apply = %+v, want generation 3", second)
	}
	if got := zone.RecordCount(); got != 2 {
		t.Fatalf("RecordCount() = %d, want 2", got)
	}
	if got := zone.Names(); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("Names() = %+v, want a and b", got)
	}
	if got := zone.Stats().Batches; got != 2 {
		t.Fatalf("Stats().Batches = %d, want 2", got)
	}
}

func TestApplyDeletesRRSet(t *testing.T) {
	zone := newSlaveZone(t, testZoneConfig())
	report := mustApply(t, zone, 41, 42,
		addOp("a", "A", "1.1.1.1"),
		addOp("a", "TXT", "hello"),
		addOp("b", "A", "2.2.2.2"),
	)
	if report.Added != 3 || report.Applied != 3 {
		t.Fatalf("seed Apply = %+v, want three added records", report)
	}
	removed := mustApply(t, zone, 42, 43, deleteOp("a", "A"))
	if removed.Added != 0 || removed.Removed != 1 || removed.Applied != 1 {
		t.Fatalf("delete Apply = %+v, want one removed record", removed)
	}
	records := mustLookup(t, zone, "a")
	if len(records) != 1 || records[0].Type != "TXT" || records[0].Value != "hello" {
		t.Fatalf("Lookup(a) = %+v, want the TXT record only", records)
	}
	if _, ok := zone.RRSet("a", "A"); ok {
		t.Fatal("RRSet(a, A) still reports the deleted record set")
	}
	if got := zone.RecordCount(); got != 2 {
		t.Fatalf("RecordCount() = %d, want 2", got)
	}
	if got := zone.RRSetCount(); got != 2 {
		t.Fatalf("RRSetCount() = %d, want 2", got)
	}
	mustApply(t, zone, 43, 44, deleteOp("a", "TXT"))
	if zone.Exists("a") {
		t.Fatal("Exists(a) is true after every record of the name was deleted")
	}
	if got := zone.Names(); len(got) != 1 || got[0] != "b" {
		t.Fatalf("Names() = %+v, want [b]", got)
	}
	if got := zone.RecordCount(); got != 1 {
		t.Fatalf("RecordCount() = %d, want 1", got)
	}
	if got := zone.Serial(); got != 44 {
		t.Fatalf("Serial() = %d, want 44", got)
	}
	if got := zone.SOASerial(); got != 44 {
		t.Fatalf("SOASerial() = %d, want 44", got)
	}
}

func TestApplyFullReplacesZone(t *testing.T) {
	zone := newSlaveZone(t, testZoneConfig())
	mustApply(t, zone, 41, 42, addOp("a", "A", "1.1.1.1"), addOp("b", "A", "2.2.2.2"))
	full, err := zone.ApplyFull(50, []impl.Record{{Name: "c", Type: "A", Value: "3.3.3.3"}})
	if err != nil {
		t.Fatalf("ApplyFull: %v", err)
	}
	if full.Serial != 50 || full.Records != 1 || full.Generation != 3 {
		t.Fatalf("ApplyFull = %+v, want one record at serial 50 and generation 3", full)
	}
	if got := zone.Serial(); got != 50 {
		t.Fatalf("Serial() = %d, want 50", got)
	}
	if got := zone.RecordCount(); got != 1 {
		t.Fatalf("RecordCount() = %d, want 1", got)
	}
	if got := zone.Names(); len(got) != 1 || got[0] != "c" {
		t.Fatalf("Names() = %+v, want [c]", got)
	}
	if _, ok := zone.Lookup("a"); ok {
		t.Fatal("Lookup(a) found a record that the full transfer replaced")
	}
	if got := zone.Stats().FullTransfers; got != 1 {
		t.Fatalf("Stats().FullTransfers = %d, want 1", got)
	}
	next := mustApply(t, zone, 50, 51, addOp("d", "A", "4.4.4.4"))
	if next.ToSerial != 51 || next.Generation != 4 {
		t.Fatalf("Apply after the full transfer = %+v, want serial 51 at generation 4", next)
	}
	if got := zone.SOASerial(); got != 51 {
		t.Fatalf("SOASerial() = %d, want 51", got)
	}
	if got := zone.RecordCount(); got != 2 {
		t.Fatalf("RecordCount() = %d, want 2", got)
	}
}

func TestApplyRejectsSerialOrder(t *testing.T) {
	zone := newSlaveZone(t, testZoneConfig())
	mustApply(t, zone, 41, 42, addOp("a", "A", "1.1.1.1"))
	cases := []struct {
		name string
		from uint64
		to   uint64
	}{
		{"same serial", 42, 42},
		{"backwards", 42, 41},
		{"stale start", 41, 43},
	}
	for _, testCase := range cases {
		if _, err := zone.Apply(testCase.from, testCase.to, []impl.RecordOp{addOp("b", "A", "2.2.2.2")}); !errors.Is(err, impl.ErrSerialOrder) {
			t.Fatalf("Apply(%s) = %v, want ErrSerialOrder", testCase.name, err)
		}
	}
	if got := zone.Serial(); got != 42 {
		t.Fatalf("Serial() = %d, want 42 after the rejected transfers", got)
	}
	if got := zone.RecordCount(); got != 1 {
		t.Fatalf("RecordCount() = %d, want 1", got)
	}
	if got := zone.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
	if got := zone.Stats().Rejected; got != 3 {
		t.Fatalf("Stats().Rejected = %d, want 3", got)
	}
	if zone.RequireFullTransfer() {
		t.Fatal("RequireFullTransfer() is true after stale batches")
	}
}

func TestApplyRejectsInvalidOps(t *testing.T) {
	cfg := testZoneConfig()
	cfg.MaxRecords = 2
	zone := newSlaveZone(t, cfg)
	mustApply(t, zone, 41, 42, addOp("a", "A", "1"))
	cases := []struct {
		name string
		ops  []impl.RecordOp
		want error
	}{
		{"empty kind", []impl.RecordOp{{Kind: "", Name: "b", Type: "A", Value: "2"}}, impl.ErrInvalidArgument},
		{"unknown kind", []impl.RecordOp{{Kind: "upsert", Name: "b", Type: "A", Value: "2"}}, impl.ErrInvalidArgument},
		{"empty name", []impl.RecordOp{addOp("", "A", "2")}, impl.ErrInvalidArgument},
		{"empty type", []impl.RecordOp{addOp("b", "", "2")}, impl.ErrInvalidArgument},
		{"empty value", []impl.RecordOp{addOp("b", "A", "")}, impl.ErrInvalidArgument},
		{"empty batch", nil, impl.ErrInvalidArgument},
		{"batch limit", []impl.RecordOp{addOp("b", "A", "2"), addOp("c", "A", "3"), addOp("d", "A", "4"), addOp("e", "A", "5"), addOp("f", "A", "6"), addOp("g", "A", "7"), addOp("h", "A", "8"), addOp("i", "A", "9"), addOp("j", "A", "10")}, impl.ErrBatchLimit},
		{"record bytes", []impl.RecordOp{addOp("b", "A", "123456789012345678901234567890123")}, impl.ErrRecordBytes},
		{"record limit", []impl.RecordOp{addOp("b", "A", "2"), addOp("c", "A", "3")}, impl.ErrRecordLimit},
	}
	for _, testCase := range cases {
		if _, err := zone.Apply(42, 43, testCase.ops); !errors.Is(err, testCase.want) {
			t.Fatalf("Apply(%s) = %v, want %v", testCase.name, err, testCase.want)
		}
	}
	if got := zone.Serial(); got != 42 {
		t.Fatalf("Serial() = %d, want 42", got)
	}
	if got := zone.RecordCount(); got != 1 {
		t.Fatalf("RecordCount() = %d, want 1", got)
	}
	if got := zone.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
	if got := zone.Stats().Rejected; got != int64(len(cases)) {
		t.Fatalf("Stats().Rejected = %d, want %d", got, len(cases))
	}
	mustApply(t, zone, 42, 43, addOp("b", "A", "2"))
	if got := zone.RecordCount(); got != 2 {
		t.Fatalf("RecordCount() = %d, want 2 after the accepted transfer", got)
	}
}

func TestLookupAndRRSetIndex(t *testing.T) {
	zone := newSlaveZone(t, testZoneConfig())
	mustApply(t, zone, 41, 42,
		addOp("a", "A", "1"),
		addOp("a", "A", "2"),
		addOp("a", "TXT", "x"),
		addOp("b", "A", "3"),
	)
	records := mustLookup(t, zone, "a")
	if len(records) != 3 {
		t.Fatalf("Lookup(a) = %+v, want three records", records)
	}
	if records[0].Type != "A" || records[0].Value != "1" || records[1].Type != "A" || records[1].Value != "2" || records[2].Type != "TXT" {
		t.Fatalf("Lookup(a) = %+v, want A/1, A/2, TXT", records)
	}
	rrset, ok := zone.RRSet("a", "A")
	if !ok || len(rrset) != 2 || rrset[0].Value != "1" || rrset[1].Value != "2" {
		t.Fatalf("RRSet(a, A) = %+v/%v, want the two A values", rrset, ok)
	}
	if _, ok := zone.RRSet("a", "MX"); ok {
		t.Fatal("RRSet(a, MX) reported a record set that was never transferred")
	}
	if _, ok := zone.Lookup("c"); ok {
		t.Fatal("Lookup(c) reported a name that was never transferred")
	}
	if zone.Exists("c") {
		t.Fatal("Exists(c) is true for a name that was never transferred")
	}
	if got := zone.RecordCount(); got != 4 {
		t.Fatalf("RecordCount() = %d, want 4", got)
	}
	if got := zone.RRSetCount(); got != 3 {
		t.Fatalf("RRSetCount() = %d, want 3", got)
	}
	if got := zone.Names(); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("Names() = %+v, want a and b", got)
	}
}

func TestRecordAndBatchLimits(t *testing.T) {
	cfg := testZoneConfig()
	cfg.MaxRecords = 2
	cfg.MaxRecordBytes = 4
	cfg.MaxBatchOps = 1
	zone := newSlaveZone(t, cfg)
	mustApply(t, zone, 41, 42, addOp("a", "A", "1234"))
	mustApply(t, zone, 42, 43, addOp("b", "A", "1234"))
	if _, err := zone.Apply(43, 44, []impl.RecordOp{addOp("c", "A", "1234")}); !errors.Is(err, impl.ErrRecordLimit) {
		t.Fatalf("Apply at the record limit = %v, want ErrRecordLimit", err)
	}
	if _, err := zone.Apply(43, 44, []impl.RecordOp{addOp("c", "A", "1"), addOp("d", "A", "2")}); !errors.Is(err, impl.ErrBatchLimit) {
		t.Fatalf("Apply above the batch limit = %v, want ErrBatchLimit", err)
	}
	if _, err := zone.Apply(43, 44, []impl.RecordOp{addOp("c", "A", "12345")}); !errors.Is(err, impl.ErrRecordBytes) {
		t.Fatalf("Apply above the record size limit = %v, want ErrRecordBytes", err)
	}
	if got := zone.Serial(); got != 43 {
		t.Fatalf("Serial() = %d, want 43", got)
	}
	if got := zone.RecordCount(); got != 2 {
		t.Fatalf("RecordCount() = %d, want 2", got)
	}
	if got := zone.Stats().Rejected; got != 3 {
		t.Fatalf("Stats().Rejected = %d, want 3", got)
	}
}

func TestSnapshotDeltaStaysWithinBudget(t *testing.T) {
	cfg := testZoneConfig()
	cfg.SnapshotBudget = 2
	zone := newSlaveZone(t, cfg)
	mustApply(t, zone, 41, 42, addOp("a", "A", "1"))
	mustApply(t, zone, 42, 43, addOp("b", "A", "2"))
	mustApply(t, zone, 43, 44, addOp("c", "A", "3"))
	if got := zone.PendingChanges(); got != 3 {
		t.Fatalf("PendingChanges() = %d, want 3", got)
	}
	first, err := zone.SnapshotDelta()
	if err != nil {
		t.Fatalf("SnapshotDelta: %v", err)
	}
	if first.Examined != 2 || first.BudgetLeft != 0 || first.Complete || first.Records != 2 {
		t.Fatalf("first SnapshotDelta = %+v, want two examined names and two records", first)
	}
	if first.FromSerial != 41 || first.ToSerial != 44 || first.Generation != 4 {
		t.Fatalf("first SnapshotDelta = %+v, want the whole serial range at generation 4", first)
	}
	second, err := zone.SnapshotDelta()
	if err != nil {
		t.Fatalf("second SnapshotDelta: %v", err)
	}
	if second.Examined != 1 || second.BudgetLeft != 1 || !second.Complete || second.Records != 1 {
		t.Fatalf("second SnapshotDelta = %+v, want the last name drained", second)
	}
	if got := zone.PendingChanges(); got != 0 {
		t.Fatalf("PendingChanges() = %d, want 0", got)
	}
	empty, err := zone.SnapshotDelta()
	if err != nil {
		t.Fatalf("empty SnapshotDelta: %v", err)
	}
	if empty.Examined != 0 || !empty.Complete || empty.BudgetLeft != 2 || empty.Records != 0 {
		t.Fatalf("empty SnapshotDelta = %+v, want an empty drained pass", empty)
	}
	if got := zone.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after the export passes", got)
	}
	if got := zone.Stats().Deltas; got != 3 {
		t.Fatalf("Stats().Deltas = %d, want 3", got)
	}
}

func TestSnapshotRoundTripKeepsSerial(t *testing.T) {
	cfg := testZoneConfig()
	zone := newSlaveZone(t, cfg)
	mustApply(t, zone, 41, 42, addOp("a", "A", "1.1.1.1"))
	mustApply(t, zone, 42, 43, addOp("b", "A", "2.2.2.2"))
	data, err := zone.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewSlaveZone(impl.ZoneConfig{
		ZoneName:       "example.internal",
		InitialSerial:  41,
		MaxRecords:     2,
		MaxRecordBytes: 16,
		MaxBatchOps:    2,
		SnapshotBudget: 1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Serial(); got != 43 {
		t.Fatalf("Serial() after restore = %d, want 43", got)
	}
	if got := fresh.SOASerial(); got != 43 {
		t.Fatalf("SOASerial() after restore = %d, want 43", got)
	}
	if got := fresh.Generation(); got != 3 {
		t.Fatalf("Generation() after restore = %d, want 3", got)
	}
	if got := fresh.BatchCount(); got != 2 {
		t.Fatalf("BatchCount() after restore = %d, want 2", got)
	}
	if got := fresh.RecordCount(); got != 2 {
		t.Fatalf("RecordCount() after restore = %d, want 2", got)
	}
	records := mustLookup(t, fresh, "a")
	if len(records) != 1 || records[0].Value != "1.1.1.1" {
		t.Fatalf("Lookup(a) after restore = %+v, want the stored value", records)
	}
	if got := fresh.Names(); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("Names() after restore = %+v, want a and b", got)
	}
	next := mustApply(t, fresh, 43, 44, addOp("c", "A", "3.3.3.3"))
	if next.ToSerial != 44 || next.Generation != 4 {
		t.Fatalf("Apply after restore = %+v, want serial 44 at generation 4", next)
	}
	if got := fresh.RecordCount(); got != 3 {
		t.Fatalf("RecordCount() after the resumed transfer = %d, want 3", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	zone := newSlaveZone(t, testZoneConfig())
	mustApply(t, zone, 41, 42, addOp("a", "A", "1.1.1.1"))
	good, err := zone.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-zone-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := zone.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := zone.Serial(); got != 42 {
			t.Fatalf("Serial() after rejected payload %d = %d, want 42", i, got)
		}
		if got := zone.RecordCount(); got != 1 {
			t.Fatalf("RecordCount() after rejected payload %d = %d, want 1", i, got)
		}
		records := mustLookup(t, zone, "a")
		if len(records) != 1 || records[0].Value != "1.1.1.1" {
			t.Fatalf("Lookup(a) after rejected payload %d = %+v, want the live record", i, records)
		}
	}
	mustApply(t, zone, 42, 43, addOp("b", "A", "2.2.2.2"))
	if got := zone.Serial(); got != 43 {
		t.Fatalf("Serial() = %d, want 43", got)
	}
}

func TestParallelLookupsOnSeparateNames(t *testing.T) {
	cfg := testZoneConfig()
	cfg.MaxBatchOps = 8
	zone := newSlaveZone(t, cfg)
	ops := make([]impl.RecordOp, 0, 6)
	want := make(map[string]string, 6)
	for i := 0; i < 6; i++ {
		name := fmt.Sprintf("host-%d", i)
		value := fmt.Sprintf("10.0.0.%d", i+1)
		ops = append(ops, addOp(name, "A", value))
		want[name] = value
	}
	mustApply(t, zone, 41, 42, ops...)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			name := fmt.Sprintf("host-%d", index)
			records, ok := zone.Lookup(name)
			if !ok || len(records) != 1 {
				failures <- fmt.Errorf("Lookup(%s) = %+v/%v, want one record", name, records, ok)
				return
			}
			if records[0].Value != want[name] {
				failures <- fmt.Errorf("Lookup(%s) = %q, want %q", name, records[0].Value, want[name])
				return
			}
			if !zone.Exists(name) {
				failures <- fmt.Errorf("Exists(%s) is false", name)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel lookup: %v", err)
	}
	if got := zone.RecordCount(); got != 6 {
		t.Fatalf("RecordCount() = %d, want 6", got)
	}
	if got := zone.Serial(); got != 42 {
		t.Fatalf("Serial() = %d, want 42 after the reads", got)
	}
	if got := zone.RRSetCount(); got != 6 {
		t.Fatalf("RRSetCount() = %d, want 6", got)
	}
	if got := len(zone.Names()); got != 6 {
		t.Fatalf("Names() has %d entries, want 6", got)
	}
}

func TestBatchHistoryAndStats(t *testing.T) {
	zone := newSlaveZone(t, testZoneConfig())
	mustApply(t, zone, 41, 42, addOp("a", "A", "1"))
	mustApply(t, zone, 42, 43, addOp("b", "A", "2"))
	mustApply(t, zone, 43, 44, addOp("c", "A", "3"))
	if got := zone.BatchCount(); got != 3 {
		t.Fatalf("BatchCount() = %d, want 3", got)
	}
	last, ok := zone.LastBatch()
	if !ok || last.FromSerial != 43 || last.ToSerial != 44 || last.Applied != 1 || last.Records != 3 || last.Generation != 4 {
		t.Fatalf("LastBatch() = %+v/%v, want the third transfer", last, ok)
	}
	if _, err := zone.Apply(44, 44, []impl.RecordOp{addOp("d", "A", "4")}); !errors.Is(err, impl.ErrSerialOrder) {
		t.Fatalf("Apply at the same serial = %v, want ErrSerialOrder", err)
	}
	stats := zone.Stats()
	if stats.Serial != 44 || stats.SOASerial != 44 || stats.Records != 3 || stats.Names != 3 || stats.Batches != 3 || stats.Rejected != 1 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want three batches and one rejection", stats)
	}
}
