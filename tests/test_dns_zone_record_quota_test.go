package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-dns-zone-record-quota"
)

func testZoneConfig() impl.ZoneConfig {
	return impl.ZoneConfig{
		MaxRecords:    64,
		MaxLabelDepth: 8,
		SerialStep:    1,
	}
}

func newZone(t *testing.T, cfg impl.ZoneConfig) *impl.AuthoritativeZone {
	t.Helper()
	return impl.NewAuthoritativeZone(cfg)
}

func addZoneRecord(t *testing.T, zone *impl.AuthoritativeZone, name, rtype, value string) impl.ZoneRecord {
	t.Helper()
	record, err := zone.Add(name, rtype, value)
	if err != nil {
		t.Fatalf("Add(%s, %s, %s): %v", name, rtype, value, err)
	}
	return record
}

func addZoneRecordAt(t *testing.T, zone *impl.AuthoritativeZone, name, rtype, value string, expectedSerial uint64) impl.ZoneRecord {
	t.Helper()
	record, err := zone.AddAt(name, rtype, value, expectedSerial)
	if err != nil {
		t.Fatalf("AddAt(%s, %s, %s, %d): %v", name, rtype, value, expectedSerial, err)
	}
	return record
}

func beginZoneBatch(t *testing.T, zone *impl.AuthoritativeZone, changes []impl.RecordChange) impl.BatchPlan {
	t.Helper()
	plan, err := zone.BeginBatch(changes)
	if err != nil {
		t.Fatalf("BeginBatch(%d changes): %v", len(changes), err)
	}
	return plan
}

func commitZoneBatch(t *testing.T, zone *impl.AuthoritativeZone, planID string) impl.BatchReport {
	t.Helper()
	report, err := zone.CommitBatch(planID)
	if err != nil {
		t.Fatalf("CommitBatch(%s): %v", planID, err)
	}
	return report
}

func TestNewZoneStartsEmpty(t *testing.T) {
	cfg := testZoneConfig()
	zone := newZone(t, cfg)
	if got := zone.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := zone.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := zone.Serial(); got != 1 {
		t.Fatalf("Serial() = %d, want 1", got)
	}
	if got := zone.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0", got)
	}
	if got := zone.RecordCount(); got != 0 {
		t.Fatalf("RecordCount() = %d, want 0", got)
	}
	if got := zone.NameCount(); got != 0 {
		t.Fatalf("NameCount() = %d, want 0", got)
	}
	if got := zone.CountByType(impl.RecordA); got != 0 {
		t.Fatalf("CountByType(A) = %d, want 0", got)
	}
	if _, ok := zone.Record("www", impl.RecordA); ok {
		t.Fatal("Record(www, A) succeeded for an empty zone")
	}
	if got := zone.Records(); len(got) != 0 {
		t.Fatalf("Records() = %+v, want none", got)
	}
	if got := zone.NamesByType(impl.RecordA); len(got) != 0 {
		t.Fatalf("NamesByType(A) = %+v, want none", got)
	}
	if got := zone.PendingBatches(); got != 0 {
		t.Fatalf("PendingBatches() = %d, want 0", got)
	}
	if got := zone.JournalDepth(); got != 0 {
		t.Fatalf("JournalDepth() = %d, want 0", got)
	}
	stats := zone.Stats()
	if stats.Records != 0 || stats.Adds != 0 || stats.Serial != 1 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty zone at serial 1 and generation 1", stats)
	}
	addZoneRecord(t, zone, "www", impl.RecordA, "192.0.2.44")
}

func TestConfigureZoneBoundsAdvancesGeneration(t *testing.T) {
	cfg := testZoneConfig()
	zone := newZone(t, cfg)
	wider := cfg
	wider.MaxRecords = 80
	wider.MaxLabelDepth = 10
	wider.SerialStep = 2
	if err := zone.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := zone.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := zone.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
	if got := zone.Serial(); got != 1 {
		t.Fatalf("Serial() after Configure = %d, want the unchanged 1", got)
	}
	stats := zone.Stats()
	if stats.Generation != 2 || stats.Serial != 1 {
		t.Fatalf("Stats() = %+v, want generation 2 at serial 1", stats)
	}
}

func TestConfigureRejectsInvalidZoneBounds(t *testing.T) {
	cfg := testZoneConfig()
	zone := newZone(t, cfg)
	cases := []struct {
		name string
		cfg  impl.ZoneConfig
	}{
		{"zero records", impl.ZoneConfig{MaxRecords: 0, MaxLabelDepth: 2, SerialStep: 1}},
		{"negative depth", impl.ZoneConfig{MaxRecords: 2, MaxLabelDepth: -1, SerialStep: 1}},
		{"zero step", impl.ZoneConfig{MaxRecords: 2, MaxLabelDepth: 2, SerialStep: 0}},
		{"negative records", impl.ZoneConfig{MaxRecords: -5, MaxLabelDepth: 2, SerialStep: 1}},
	}
	for _, testCase := range cases {
		if err := zone.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := zone.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := zone.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxLabelDepth = 12
	if err := zone.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := zone.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestAddZoneRecordsBuildsIndex(t *testing.T) {
	zone := newZone(t, testZoneConfig())
	first := addZoneRecord(t, zone, "www", impl.RecordA, "192.0.2.44")
	if first.Serial != 2 || first.Revision != 1 || first.Type != impl.RecordA || first.Value != "192.0.2.44" {
		t.Fatalf("Add(www) = %+v, want serial 2 at revision 1", first)
	}
	second := addZoneRecord(t, zone, "host-2", impl.RecordA, "192.0.2.45")
	if second.Serial != 3 || second.Revision != 2 {
		t.Fatalf("Add(host-2) = %+v, want serial 3 at revision 2", second)
	}
	stored, ok := zone.Record("www", impl.RecordA)
	if !ok || stored.Value != "192.0.2.44" || stored.Serial != 2 {
		t.Fatalf("Record(www) = %+v/%v, want the accepted record", stored, ok)
	}
	all := zone.Records()
	if len(all) != 2 || all[0].Name != "host-2" || all[1].Name != "www" {
		t.Fatalf("Records() = %+v, want host-2 before www", all)
	}
	names := zone.NamesByType(impl.RecordA)
	if len(names) != 2 || names[0] != "host-2" || names[1] != "www" {
		t.Fatalf("NamesByType(A) = %+v, want host-2 and www", names)
	}
	if got := zone.RecordCount(); got != 2 {
		t.Fatalf("RecordCount() = %d, want 2", got)
	}
	if got := zone.NameCount(); got != 2 {
		t.Fatalf("NameCount() = %d, want 2", got)
	}
	stats := zone.Stats()
	if stats.A != 2 || stats.Adds != 2 || stats.Serial != 3 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want two A records at serial 3", stats)
	}
}

func TestAddCNAMEChainResolves(t *testing.T) {
	zone := newZone(t, testZoneConfig())
	target := addZoneRecord(t, zone, "www", impl.RecordA, "192.0.2.44")
	alias := addZoneRecordAt(t, zone, "alias", impl.RecordCNAME, "www", zone.Serial())
	if alias.Serial != 3 {
		t.Fatalf("AddAt(alias) = %+v, want serial 3", alias)
	}
	second := addZoneRecordAt(t, zone, "alias-2", impl.RecordCNAME, "alias", zone.Serial())
	if second.Serial != 4 {
		t.Fatalf("AddAt(alias-2) = %+v, want serial 4", second)
	}
	resolved, err := zone.Resolve("alias-2")
	if err != nil {
		t.Fatalf("Resolve(alias-2): %v", err)
	}
	if resolved.Name != target.Name || resolved.Type != impl.RecordA || resolved.Value != target.Value {
		t.Fatalf("Resolve(alias-2) = %+v, want the terminal A record %+v", resolved, target)
	}
	names := zone.NamesByType(impl.RecordCNAME)
	if len(names) != 2 || names[0] != "alias" || names[1] != "alias-2" {
		t.Fatalf("NamesByType(CNAME) = %+v, want alias and alias-2", names)
	}
	if got := zone.CountByType(impl.RecordCNAME); got != 2 {
		t.Fatalf("CountByType(CNAME) = %d, want 2", got)
	}
}

func TestDeleteZoneRecordAdvancesSerial(t *testing.T) {
	zone := newZone(t, testZoneConfig())
	addZoneRecord(t, zone, "www", impl.RecordA, "192.0.2.44")
	addZoneRecord(t, zone, "host-2", impl.RecordA, "192.0.2.45")
	deleted, err := zone.Delete("host-2", impl.RecordA)
	if err != nil {
		t.Fatalf("Delete(host-2): %v", err)
	}
	if deleted.Name != "host-2" || deleted.Value != "192.0.2.45" {
		t.Fatalf("Delete = %+v, want the removed record", deleted)
	}
	if got := zone.Serial(); got != 4 {
		t.Fatalf("Serial() = %d, want 4", got)
	}
	if got := zone.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
	if _, ok := zone.Record("host-2", impl.RecordA); ok {
		t.Fatal("Record(host-2) survived the deletion")
	}
	if got := zone.RecordCount(); got != 1 {
		t.Fatalf("RecordCount() = %d, want 1", got)
	}
	if got := zone.NamesByType(impl.RecordA); len(got) != 1 || got[0] != "www" {
		t.Fatalf("NamesByType(A) = %+v, want www", got)
	}
	stats := zone.Stats()
	if stats.Deletes != 1 || stats.Records != 1 || stats.Serial != 4 {
		t.Fatalf("Stats() = %+v, want one deletion at serial 4", stats)
	}
}

func TestBatchZoneCommitAppliesEveryChange(t *testing.T) {
	zone := newZone(t, testZoneConfig())
	plan := beginZoneBatch(t, zone, []impl.RecordChange{
		{Action: impl.ChangeAdd, Name: "batch-1", Type: impl.RecordA, Value: "192.0.2.61"},
		{Action: impl.ChangeAdd, Name: "batch-2", Type: impl.RecordA, Value: "192.0.2.62"},
	})
	if plan.Changes != 2 || plan.Serial != 1 {
		t.Fatalf("BeginBatch = %+v, want two changes at serial 1", plan)
	}
	if got := zone.PendingBatches(); got != 1 {
		t.Fatalf("PendingBatches() = %d, want 1", got)
	}
	report := commitZoneBatch(t, zone, plan.PlanID)
	if report.Applied != 2 {
		t.Fatalf("CommitBatch = %+v, want two applied changes", report)
	}
	if got := zone.PendingBatches(); got != 0 {
		t.Fatalf("PendingBatches() after commit = %d, want 0", got)
	}
	if got := zone.JournalDepth(); got != 1 {
		t.Fatalf("JournalDepth() = %d, want 1", got)
	}
	if got := zone.RecordCount(); got != 2 {
		t.Fatalf("RecordCount() = %d, want 2", got)
	}
	if got := zone.Revision(); got != 2 {
		t.Fatalf("Revision() = %d, want 2", got)
	}
	if _, ok := zone.Record("batch-1", impl.RecordA); !ok {
		t.Fatal("batch-1 was not written by the committed batch")
	}
	if _, ok := zone.Record("batch-2", impl.RecordA); !ok {
		t.Fatal("batch-2 was not written by the committed batch")
	}
	stats := zone.Stats()
	if stats.Batches != 1 || stats.Adds != 2 || stats.Records != 2 {
		t.Fatalf("Stats() = %+v, want one batch committing two adds", stats)
	}
}

func TestAddZoneRejectsInvalidDuplicateAndDepth(t *testing.T) {
	cfg := testZoneConfig()
	cfg.MaxRecords = 8
	cfg.MaxLabelDepth = 2
	zone := newZone(t, cfg)
	if _, err := zone.Add("", impl.RecordA, "192.0.2.1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Add with an empty name = %v, want ErrInvalidArgument", err)
	}
	if _, err := zone.Add("www", "MX", "mail.example"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Add with an unknown type = %v, want ErrInvalidArgument", err)
	}
	if _, err := zone.Add("www", impl.RecordA, ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Add with an empty value = %v, want ErrInvalidArgument", err)
	}
	if _, err := zone.Add("a.b.c", impl.RecordA, "192.0.2.2"); !errors.Is(err, impl.ErrLabelDepth) {
		t.Fatalf("Add with three labels = %v, want ErrLabelDepth", err)
	}
	addZoneRecord(t, zone, "www", impl.RecordA, "192.0.2.44")
	if _, err := zone.Add("www", impl.RecordA, "192.0.2.45"); !errors.Is(err, impl.ErrRecordExists) {
		t.Fatalf("duplicate Add = %v, want ErrRecordExists", err)
	}
	if got := zone.RecordCount(); got != 1 {
		t.Fatalf("RecordCount() = %d, want 1", got)
	}
	if got := zone.Serial(); got != 2 {
		t.Fatalf("Serial() = %d, want 2 after the one accepted write", got)
	}
	if got := zone.Stats().Rejected; got != 5 {
		t.Fatalf("Stats().Rejected = %d, want 5", got)
	}
}

func TestAddCNAMERejectsCycles(t *testing.T) {
	zone := newZone(t, testZoneConfig())
	addZoneRecord(t, zone, "a", impl.RecordCNAME, "b")
	if _, err := zone.Add("b", impl.RecordCNAME, "a"); !errors.Is(err, impl.ErrCNAMECycle) {
		t.Fatalf("Add closing a two-name cycle = %v, want ErrCNAMECycle", err)
	}
	if _, err := zone.Add("self", impl.RecordCNAME, "self"); !errors.Is(err, impl.ErrCNAMECycle) {
		t.Fatalf("Add of a self cname = %v, want ErrCNAMECycle", err)
	}
	if got := zone.RecordCount(); got != 1 {
		t.Fatalf("RecordCount() = %d, want the one accepted cname", got)
	}
	if _, ok := zone.Record("b", impl.RecordCNAME); ok {
		t.Fatal("the cycle-closing record was written")
	}
	if got := zone.Serial(); got != 2 {
		t.Fatalf("Serial() = %d, want 2", got)
	}
	stats := zone.Stats()
	if stats.CNAME != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one cname and two rejections", stats)
	}
}

func TestDeleteAndResolveRejectUnknownAndReferenced(t *testing.T) {
	zone := newZone(t, testZoneConfig())
	addZoneRecord(t, zone, "www", impl.RecordA, "192.0.2.44")
	addZoneRecord(t, zone, "alias", impl.RecordCNAME, "www")
	if _, err := zone.Delete("www", impl.RecordA); !errors.Is(err, impl.ErrRecordReferenced) {
		t.Fatalf("Delete of a cname target = %v, want ErrRecordReferenced", err)
	}
	if _, err := zone.Delete("nope", impl.RecordA); !errors.Is(err, impl.ErrRecordUnknown) {
		t.Fatalf("Delete of an unknown record = %v, want ErrRecordUnknown", err)
	}
	if _, err := zone.Resolve("nope"); !errors.Is(err, impl.ErrRecordUnknown) {
		t.Fatalf("Resolve of an unknown name = %v, want ErrRecordUnknown", err)
	}
	if err := zone.AbortBatch("plan-x"); !errors.Is(err, impl.ErrPlanUnknown) {
		t.Fatalf("AbortBatch of an unknown plan = %v, want ErrPlanUnknown", err)
	}
	if _, err := zone.Delete("alias", impl.RecordCNAME); err != nil {
		t.Fatalf("Delete(alias): %v", err)
	}
	if _, err := zone.Delete("www", impl.RecordA); err != nil {
		t.Fatalf("Delete(www): %v", err)
	}
	if got := zone.RecordCount(); got != 0 {
		t.Fatalf("RecordCount() = %d, want 0", got)
	}
	if got := zone.Serial(); got != 5 {
		t.Fatalf("Serial() = %d, want 5 after two accepted deletions", got)
	}
	if got := zone.Stats().Rejected; got != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", got)
	}
}

func TestRecordLimitRejectsExtraWrites(t *testing.T) {
	cfg := testZoneConfig()
	cfg.MaxRecords = 4
	zone := newZone(t, cfg)
	for i := 0; i < 4; i++ {
		addZoneRecord(t, zone, fmt.Sprintf("host-%d", i), impl.RecordA, fmt.Sprintf("192.0.2.%d", i+10))
	}
	if _, err := zone.Add("host-4", impl.RecordA, "192.0.2.90"); !errors.Is(err, impl.ErrRecordLimit) {
		t.Fatalf("Add beyond MaxRecords = %v, want ErrRecordLimit", err)
	}
	if got := zone.RecordCount(); got != 4 {
		t.Fatalf("RecordCount() = %d, want 4", got)
	}
	if _, err := zone.Delete("host-0", impl.RecordA); err != nil {
		t.Fatalf("Delete(host-0): %v", err)
	}
	addZoneRecord(t, zone, "host-4", impl.RecordA, "192.0.2.90")
	if got := zone.RecordCount(); got != 4 {
		t.Fatalf("RecordCount() after delete and add = %d, want 4", got)
	}
	stats := zone.Stats()
	if stats.Adds != 5 || stats.Deletes != 1 || stats.Rejected != 1 || stats.Serial != 7 {
		t.Fatalf("Stats() = %+v, want five adds and one deletion at serial 7", stats)
	}
}

func TestSweepZoneJournalWithinBudget(t *testing.T) {
	cfg := testZoneConfig()
	cfg.MaxRecords = 8
	zone := newZone(t, cfg)
	for i := 0; i < 3; i++ {
		plan := beginZoneBatch(t, zone, []impl.RecordChange{
			{Action: impl.ChangeAdd, Name: fmt.Sprintf("batch-%d", i), Type: impl.RecordA, Value: fmt.Sprintf("192.0.2.%d", i+30)},
		})
		commitZoneBatch(t, zone, plan.PlanID)
	}
	if got := zone.JournalDepth(); got != 3 {
		t.Fatalf("JournalDepth() = %d, want 3", got)
	}
	report, err := zone.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if report.Examined < 1 || report.Examined > cfg.MaxRecords {
		t.Fatalf("Sweep examined %d entries, want between 1 and %d", report.Examined, cfg.MaxRecords)
	}
	if report.Removed != 3 || report.BudgetLeft != cfg.MaxRecords-report.Examined {
		t.Fatalf("Sweep = %+v, want three removed and the exact budget left", report)
	}
	if report.Generation != 2 {
		t.Fatalf("Sweep generation = %d, want 2", report.Generation)
	}
	if got := zone.JournalDepth(); got != 0 {
		t.Fatalf("JournalDepth() after sweep = %d, want 0", got)
	}
	empty, err := zone.Sweep()
	if err != nil {
		t.Fatalf("empty Sweep: %v", err)
	}
	if empty.Removed != 0 || empty.Generation != 2 {
		t.Fatalf("empty Sweep = %+v, want no change at generation 2", empty)
	}
	if got := zone.RecordCount(); got != 3 {
		t.Fatalf("RecordCount() after sweep = %d, want the three committed records", got)
	}
}

func TestSnapshotRoundTripKeepsZoneSerial(t *testing.T) {
	cfg := testZoneConfig()
	cfg.MaxRecords = 16
	cfg.SerialStep = 2
	zone := newZone(t, cfg)
	addZoneRecord(t, zone, "www", impl.RecordA, "192.0.2.44")
	addZoneRecordAt(t, zone, "alias", impl.RecordCNAME, "www", zone.Serial())
	plan := beginZoneBatch(t, zone, []impl.RecordChange{
		{Action: impl.ChangeAdd, Name: "host-2", Type: impl.RecordA, Value: "192.0.2.45"},
	})
	commitZoneBatch(t, zone, plan.PlanID)
	if got := zone.Serial(); got != 7 {
		t.Fatalf("Serial() before snapshot = %d, want 7", got)
	}
	data, err := zone.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewAuthoritativeZone(impl.ZoneConfig{MaxRecords: 4, MaxLabelDepth: 2, SerialStep: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.Serial(); got != 7 {
		t.Fatalf("Serial() after restore = %d, want 7", got)
	}
	if got := fresh.Revision(); got != 3 {
		t.Fatalf("Revision() after restore = %d, want 3", got)
	}
	if got := fresh.RecordCount(); got != 3 {
		t.Fatalf("RecordCount() after restore = %d, want 3", got)
	}
	resolved, err := fresh.Resolve("alias")
	if err != nil {
		t.Fatalf("Resolve(alias) after restore: %v", err)
	}
	if resolved.Name != "www" || resolved.Value != "192.0.2.44" {
		t.Fatalf("Resolve(alias) after restore = %+v, want the www A record", resolved)
	}
	next := addZoneRecordAt(t, fresh, "host-3", impl.RecordA, "192.0.2.46", fresh.Serial())
	if next.Serial != 9 {
		t.Fatalf("AddAt after restore = %+v, want serial 9", next)
	}
	if got := fresh.RecordCount(); got != 4 {
		t.Fatalf("RecordCount() after the post-restore write = %d, want 4", got)
	}
}

func TestRestoreRejectsUnreadableZonePayload(t *testing.T) {
	zone := newZone(t, testZoneConfig())
	addZoneRecord(t, zone, "www", impl.RecordA, "192.0.2.44")
	good, err := zone.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-zone-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := zone.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d) = %v, want ErrBadSnapshot", i, err)
		}
		if got := zone.Serial(); got != 2 {
			t.Fatalf("Serial() after payload %d = %d, want 2", i, got)
		}
		if got := zone.RecordCount(); got != 1 {
			t.Fatalf("RecordCount() after payload %d = %d, want 1", i, got)
		}
		if _, ok := zone.Record("www", impl.RecordA); !ok {
			t.Fatalf("Record(www) disappeared after payload %d", i)
		}
	}
	addZoneRecord(t, zone, "host-2", impl.RecordA, "192.0.2.45")
	if got := zone.Serial(); got != 3 {
		t.Fatalf("Serial() after the rejected payloads = %d, want 3", got)
	}
}

func TestParallelZoneWritesUseDistinctNames(t *testing.T) {
	cfg := testZoneConfig()
	cfg.MaxRecords = 16
	zone := newZone(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			name := fmt.Sprintf("host-%d", index)
			if _, err := zone.Add(name, impl.RecordA, fmt.Sprintf("192.0.2.%d", index+50)); err != nil {
				failures <- fmt.Errorf("Add(%s): %w", name, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel write: %v", err)
	}
	if got := zone.RecordCount(); got != 6 {
		t.Fatalf("RecordCount() = %d, want 6", got)
	}
	if got := zone.NameCount(); got != 6 {
		t.Fatalf("NameCount() = %d, want 6", got)
	}
	if got := zone.Serial(); got != 7 {
		t.Fatalf("Serial() = %d, want 7 after six single-step writes", got)
	}
	if got := zone.Revision(); got != 6 {
		t.Fatalf("Revision() = %d, want 6", got)
	}
	names := zone.NamesByType(impl.RecordA)
	if len(names) != 6 {
		t.Fatalf("NamesByType(A) has %d entries, want 6", len(names))
	}
	for i := 1; i < len(names); i++ {
		if names[i-1] >= names[i] {
			t.Fatalf("NamesByType(A) is not sorted: %+v", names)
		}
	}
	stats := zone.Stats()
	if stats.Adds != 6 || stats.Rejected != 0 || stats.Records != 6 {
		t.Fatalf("Stats() = %+v, want six accepted writes", stats)
	}
}
