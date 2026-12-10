package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-scim-bulk-import"
)

func scimBulkTestConfig() impl.Config {
	return impl.Config{
		MaxBatches:           8,
		MaxEntriesPerBatch:   4,
		MaxEntries:           16,
		RetentionGenerations: 1,
	}
}

func mustCreateBatch(t *testing.T, l *impl.SCIMBulkImportLedger, batchID, source, target string, entries ...impl.EntrySpec) impl.BatchRecord {
	t.Helper()
	record, err := l.CreateBatch(impl.BatchSpec{
		BatchID: batchID,
		Source:  source,
		Target:  target,
		Entries: entries,
	})
	if err != nil {
		t.Fatalf("CreateBatch(%q): %v", batchID, err)
	}
	return record
}

func mustAddEntry(t *testing.T, l *impl.SCIMBulkImportLedger, batchID string, spec impl.EntrySpec) impl.BatchRecord {
	t.Helper()
	record, err := l.AddEntry(batchID, spec)
	if err != nil {
		t.Fatalf("AddEntry(%q, %q): %v", batchID, spec.EntryID, err)
	}
	return record
}

func mustImportBatch(t *testing.T, l *impl.SCIMBulkImportLedger, batchID string) impl.ImportReport {
	t.Helper()
	report, err := l.ImportBatch(batchID)
	if err != nil {
		t.Fatalf("ImportBatch(%q): %v", batchID, err)
	}
	return report
}

func TestConfigureRejectsDegenerateLimits(t *testing.T) {
	l := impl.NewSCIMBulkImportLedger(scimBulkTestConfig())
	if err := l.Configure(impl.Config{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	if got := l.Config(); got != scimBulkTestConfig() {
		t.Fatalf("Config after rejected configure = %+v, want the original bounds", got)
	}
}

func TestConfigureAppliesTighterBatchLimits(t *testing.T) {
	cfg := impl.Config{
		MaxBatches:           2,
		MaxEntriesPerBatch:   1,
		MaxEntries:           3,
		RetentionGenerations: 1,
	}
	l := impl.NewSCIMBulkImportLedger(scimBulkTestConfig())
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config after configure = %+v, want %+v", got, cfg)
	}
	mustCreateBatch(t, l, "batch-a", "okta", "prod", impl.EntrySpec{EntryID: "entry-a", ExternalID: "ext-a", UserName: "Alice", Active: true})
	mustCreateBatch(t, l, "batch-b", "okta", "dev")
	if _, err := l.CreateBatch(impl.BatchSpec{BatchID: "batch-c", Source: "azure", Target: "prod"}); !errors.Is(err, impl.ErrBatchCapacity) {
		t.Fatalf("over-capacity batch error = %v, want ErrBatchCapacity", err)
	}
	mustAddEntry(t, l, "batch-b", impl.EntrySpec{EntryID: "entry-b", ExternalID: "ext-b", UserName: "Bob", Active: true})
	if _, err := l.AddEntry("batch-b", impl.EntrySpec{EntryID: "entry-b2", ExternalID: "ext-b2", UserName: "Bob Two", Active: true}); !errors.Is(err, impl.ErrBatchEntryCapacity) {
		t.Fatalf("over-capacity batch entry error = %v, want ErrBatchEntryCapacity", err)
	}
	if _, err := l.AddEntry("batch-a", impl.EntrySpec{EntryID: "entry-a2", ExternalID: "ext-a2", UserName: "Alice Two", Active: true}); !errors.Is(err, impl.ErrBatchEntryCapacity) {
		t.Fatalf("over-capacity batch entry error = %v, want ErrBatchEntryCapacity", err)
	}
	mustImportBatch(t, l, "batch-a")
	if err := l.CancelBatch("batch-b"); err != nil {
		t.Fatalf("CancelBatch: %v", err)
	}
	mustCreateBatch(t, l, "batch-c", "azure", "prod")
	if got := l.BatchCount(); got != 2 {
		t.Fatalf("BatchCount = %d, want 2", got)
	}
	if got := l.EntryCount(); got != 1 {
		t.Fatalf("EntryCount = %d, want 1", got)
	}
	if got := l.ImportedCount(); got != 1 {
		t.Fatalf("ImportedCount = %d, want 1", got)
	}
	if got := l.PendingCount(); got != 0 {
		t.Fatalf("PendingCount = %d, want 0", got)
	}
	stats := l.Stats()
	if stats.Batches != 2 || stats.OpenBatches != 1 || stats.ImportedBatches != 1 || stats.Sources != 2 {
		t.Fatalf("stats = %+v, want two batches over two sources", stats)
	}
	if stats.Entries != 1 || stats.StagedEntries != 0 || stats.ImportedEntries != 1 {
		t.Fatalf("stats = %+v, want one imported entry", stats)
	}
	if stats.Created != 3 || stats.Canceled != 1 || stats.Imports != 1 || stats.EntriesAdded != 2 || stats.EntriesRemoved != 1 || stats.Revision != 6 {
		t.Fatalf("stats = %+v, want three batches created and one canceled at revision 6", stats)
	}
}

func TestRotateGenerationStampsBatchesAndEntries(t *testing.T) {
	l := impl.NewSCIMBulkImportLedger(scimBulkTestConfig())
	first := mustCreateBatch(t, l, "batch-first", "okta", "prod", impl.EntrySpec{EntryID: "entry-first", ExternalID: "ext-first", UserName: "First", Active: true})
	if first.State != impl.BatchOpen || first.StagedCount != 1 || first.Revision != 1 || first.Generation != 1 {
		t.Fatalf("first batch = %+v, want an open batch at revision 1 generation 1", first)
	}
	report := mustImportBatch(t, l, "batch-first")
	if report.State != impl.BatchImported || report.Imported != 1 || report.Revision != 2 {
		t.Fatalf("import report = %+v, want one imported entry at revision 2", report)
	}
	storedEntry, ok := l.Entry("entry-first")
	if !ok || storedEntry.State != impl.EntryImported || storedEntry.Revision != 2 || storedEntry.Generation != 1 {
		t.Fatalf("entry after import = %+v/%v, want an imported entry at revision 2 generation 1", storedEntry, ok)
	}
	if got := l.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	if got := l.Generation(); got != 2 {
		t.Fatalf("Generation = %d, want 2", got)
	}
	second := mustCreateBatch(t, l, "batch-second", "okta", "prod", impl.EntrySpec{EntryID: "entry-second", ExternalID: "ext-second", UserName: "Second", Active: true})
	if second.Revision != 3 || second.Generation != 2 || second.StagedCount != 1 {
		t.Fatalf("second batch = %+v, want a staged batch at revision 3 generation 2", second)
	}
	storedBatch, ok := l.Batch("batch-first")
	if !ok || storedBatch.Revision != 2 || storedBatch.Generation != 1 || storedBatch.ImportedCount != 1 {
		t.Fatalf("first batch after rotation = %+v/%v, want generation 1", storedBatch, ok)
	}
	if got := l.Revision(); got != 3 {
		t.Fatalf("Revision = %d, want 3", got)
	}
	stats := l.Stats()
	if stats.Batches != 2 || stats.OpenBatches != 1 || stats.ImportedBatches != 1 || stats.Entries != 2 || stats.StagedEntries != 1 || stats.ImportedEntries != 1 {
		t.Fatalf("stats = %+v, want one open and one imported batch", stats)
	}
	if stats.Generation != 2 || stats.Revision != 3 || stats.Created != 2 || stats.Imports != 1 {
		t.Fatalf("stats = %+v, want two creates and one import at generation 2", stats)
	}
}

func TestCreateBatchStagesEntries(t *testing.T) {
	l := impl.NewSCIMBulkImportLedger(scimBulkTestConfig())
	record := mustCreateBatch(t, l, "batch-main", "okta", "prod",
		impl.EntrySpec{EntryID: "entry-a", ExternalID: "ext-a", UserName: "Alice", Active: true},
		impl.EntrySpec{EntryID: "entry-b", ExternalID: "ext-b", UserName: "Bob", Active: false},
	)
	if record.BatchID != "batch-main" || record.Source != "okta" || record.Target != "prod" || record.State != impl.BatchOpen {
		t.Fatalf("batch = %+v, want the submitted identity in the open state", record)
	}
	if record.StagedCount != 2 || record.ImportedCount != 0 || record.Revision != 1 || record.Generation != 1 {
		t.Fatalf("batch = %+v, want two staged entries at revision 1 generation 1", record)
	}
	entry, ok := l.Entry("entry-a")
	if !ok || entry.BatchID != "batch-main" || entry.ExternalID != "ext-a" || entry.UserName != "Alice" || !entry.Active {
		t.Fatalf("entry = %+v/%v, want the staged entry", entry, ok)
	}
	if entry.State != impl.EntryStaged || entry.Revision != 1 || entry.Generation != 1 {
		t.Fatalf("entry = %+v, want a staged entry at revision 1 generation 1", entry)
	}
	looked, ok := l.EntryByExternalID("ext-b")
	if !ok || looked.EntryID != "entry-b" {
		t.Fatalf("EntryByExternalID = %+v/%v, want entry-b", looked, ok)
	}
	entries := l.Entries("batch-main")
	if len(entries) != 2 || entries[0].EntryID != "entry-a" || entries[1].EntryID != "entry-b" {
		t.Fatalf("Entries = %+v, want both entries ordered by identifier", entries)
	}
	bySource := l.BatchesBySource("okta")
	if len(bySource) != 1 || bySource[0].BatchID != "batch-main" {
		t.Fatalf("BatchesBySource = %+v, want batch-main", bySource)
	}
	if got := l.BatchCountBySource("okta"); got != 1 {
		t.Fatalf("BatchCountBySource = %d, want 1", got)
	}
	if open := l.BatchesByState(impl.BatchOpen); len(open) != 1 || open[0].BatchID != "batch-main" {
		t.Fatalf("BatchesByState(open) = %+v, want batch-main", open)
	}
	if imported := l.BatchesByState(impl.BatchImported); len(imported) != 0 {
		t.Fatalf("BatchesByState(imported) = %+v, want none", imported)
	}
	if got := l.BatchCount(); got != 1 {
		t.Fatalf("BatchCount = %d, want 1", got)
	}
	if got := l.EntryCount(); got != 2 {
		t.Fatalf("EntryCount = %d, want 2", got)
	}
	if got := l.PendingCount(); got != 2 {
		t.Fatalf("PendingCount = %d, want 2", got)
	}
	if got := l.ImportedCount(); got != 0 {
		t.Fatalf("ImportedCount = %d, want 0", got)
	}
	stats := l.Stats()
	if stats.Batches != 1 || stats.OpenBatches != 1 || stats.Sources != 1 || stats.Entries != 2 || stats.StagedEntries != 2 {
		t.Fatalf("stats = %+v, want one batch with two staged entries", stats)
	}
	if stats.Created != 1 || stats.EntriesAdded != 2 || stats.Revision != 1 {
		t.Fatalf("stats = %+v, want one create and two added entries at revision 1", stats)
	}
}

func TestAddAndRemoveStagedEntry(t *testing.T) {
	l := impl.NewSCIMBulkImportLedger(scimBulkTestConfig())
	mustCreateBatch(t, l, "batch-edit", "okta", "prod")
	added := mustAddEntry(t, l, "batch-edit", impl.EntrySpec{EntryID: "entry-one", ExternalID: "ext-one", UserName: "One", Active: true})
	if added.StagedCount != 1 || added.Revision != 2 {
		t.Fatalf("batch after first add = %+v, want one staged entry at revision 2", added)
	}
	added = mustAddEntry(t, l, "batch-edit", impl.EntrySpec{EntryID: "entry-two", ExternalID: "ext-two", UserName: "Two", Active: true})
	if added.StagedCount != 2 || added.Revision != 3 {
		t.Fatalf("batch after second add = %+v, want two staged entries at revision 3", added)
	}
	removed := mustRemoveEntry(t, l, "batch-edit", "entry-one")
	if removed.StagedCount != 1 || removed.Revision != 4 {
		t.Fatalf("batch after remove = %+v, want one staged entry at revision 4", removed)
	}
	if _, ok := l.Entry("entry-one"); ok {
		t.Fatal("removed entry is still reported as live")
	}
	if _, ok := l.EntryByExternalID("ext-one"); ok {
		t.Fatal("removed entry still occupies its external identifier")
	}
	reused := mustAddEntry(t, l, "batch-edit", impl.EntrySpec{EntryID: "entry-three", ExternalID: "ext-one", UserName: "Three", Active: false})
	if reused.StagedCount != 2 || reused.Revision != 5 {
		t.Fatalf("batch after reusing the external id = %+v, want two staged entries at revision 5", reused)
	}
	if got := l.EntryCount(); got != 2 {
		t.Fatalf("EntryCount = %d, want 2", got)
	}
	if got := l.PendingCount(); got != 2 {
		t.Fatalf("PendingCount = %d, want 2", got)
	}
	stats := l.Stats()
	if stats.EntriesAdded != 3 || stats.EntriesRemoved != 1 || stats.Entries != 2 || stats.StagedEntries != 2 || stats.Revision != 5 {
		t.Fatalf("stats = %+v, want three additions and one removal at revision 5", stats)
	}
}

func TestImportBatchSealsAndIndexesEntries(t *testing.T) {
	l := impl.NewSCIMBulkImportLedger(scimBulkTestConfig())
	mustCreateBatch(t, l, "batch-import", "okta", "prod",
		impl.EntrySpec{EntryID: "entry-one", ExternalID: "ext-one", UserName: "One", Active: true},
		impl.EntrySpec{EntryID: "entry-two", ExternalID: "ext-two", UserName: "Two", Active: true},
	)
	report := mustImportBatch(t, l, "batch-import")
	if report.BatchID != "batch-import" || report.State != impl.BatchImported || report.Imported != 2 || report.Revision != 2 {
		t.Fatalf("import report = %+v, want two imported entries at revision 2", report)
	}
	batch, ok := l.Batch("batch-import")
	if !ok || batch.State != impl.BatchImported || batch.ImportedCount != 2 || batch.StagedCount != 0 || batch.Revision != 2 {
		t.Fatalf("batch after import = %+v/%v, want an imported batch at revision 2", batch, ok)
	}
	for _, entryID := range []string{"entry-one", "entry-two"} {
		entry, ok := l.Entry(entryID)
		if !ok || entry.State != impl.EntryImported || entry.Revision != 2 {
			t.Fatalf("entry %q = %+v/%v, want an imported entry at revision 2", entryID, entry, ok)
		}
	}
	if looked, ok := l.EntryByExternalID("ext-two"); !ok || looked.EntryID != "entry-two" {
		t.Fatalf("EntryByExternalID = %+v/%v, want entry-two", looked, ok)
	}
	if imported := l.BatchesByState(impl.BatchImported); len(imported) != 1 || imported[0].BatchID != "batch-import" {
		t.Fatalf("BatchesByState(imported) = %+v, want batch-import", imported)
	}
	if open := l.BatchesByState(impl.BatchOpen); len(open) != 0 {
		t.Fatalf("BatchesByState(open) = %+v, want none", open)
	}
	if _, err := l.AddEntry("batch-import", impl.EntrySpec{EntryID: "entry-three", ExternalID: "ext-three", UserName: "Three", Active: true}); !errors.Is(err, impl.ErrBatchNotOpen) {
		t.Fatalf("add to imported batch error = %v, want ErrBatchNotOpen", err)
	}
	if err := l.CancelBatch("batch-import"); !errors.Is(err, impl.ErrBatchNotOpen) {
		t.Fatalf("cancel imported batch error = %v, want ErrBatchNotOpen", err)
	}
	if got := l.BatchCount(); got != 1 {
		t.Fatalf("BatchCount = %d, want 1", got)
	}
	if got := l.EntryCount(); got != 2 {
		t.Fatalf("EntryCount = %d, want 2", got)
	}
	if got := l.ImportedCount(); got != 2 {
		t.Fatalf("ImportedCount = %d, want 2", got)
	}
	if got := l.PendingCount(); got != 0 {
		t.Fatalf("PendingCount = %d, want 0", got)
	}
	stats := l.Stats()
	if stats.Imports != 1 || stats.ImportedEntries != 2 || stats.StagedEntries != 0 || stats.Revision != 2 {
		t.Fatalf("stats = %+v, want one import of two entries at revision 2", stats)
	}
}

func TestCancelBatchReleasesEntries(t *testing.T) {
	l := impl.NewSCIMBulkImportLedger(scimBulkTestConfig())
	mustCreateBatch(t, l, "batch-drop", "okta", "prod", impl.EntrySpec{EntryID: "entry-drop", ExternalID: "ext-drop", UserName: "Drop", Active: true})
	if err := l.CancelBatch("batch-drop"); err != nil {
		t.Fatalf("CancelBatch: %v", err)
	}
	if _, ok := l.Batch("batch-drop"); ok {
		t.Fatal("canceled batch is still reported as live")
	}
	if _, ok := l.Entry("entry-drop"); ok {
		t.Fatal("canceled batch kept its entry")
	}
	if _, ok := l.EntryByExternalID("ext-drop"); ok {
		t.Fatal("canceled batch kept its external identifier")
	}
	if _, err := l.CreateBatch(impl.BatchSpec{BatchID: "batch-drop", Source: "okta", Target: "prod"}); !errors.Is(err, impl.ErrBatchExists) {
		t.Fatalf("re-create over a tombstone error = %v, want ErrBatchExists", err)
	}
	replacement := mustCreateBatch(t, l, "batch-replacement", "azure", "prod", impl.EntrySpec{EntryID: "entry-new", ExternalID: "ext-drop", UserName: "New", Active: true})
	if replacement.Revision != 3 || replacement.StagedCount != 1 {
		t.Fatalf("replacement batch = %+v, want a staged batch at revision 3", replacement)
	}
	if got := l.BatchCount(); got != 1 {
		t.Fatalf("BatchCount = %d, want 1", got)
	}
	if got := l.EntryCount(); got != 1 {
		t.Fatalf("EntryCount = %d, want 1", got)
	}
	if got := l.BatchesBySource("okta"); len(got) != 0 {
		t.Fatalf("BatchesBySource(canceled source) = %+v, want none", got)
	}
	if got := l.BatchCountBySource("azure"); got != 1 {
		t.Fatalf("BatchCountBySource(azure) = %d, want 1", got)
	}
	stats := l.Stats()
	if stats.Created != 2 || stats.Canceled != 1 || stats.EntriesAdded != 2 || stats.EntriesRemoved != 1 || stats.Batches != 1 || stats.Entries != 1 || stats.Revision != 3 {
		t.Fatalf("stats = %+v, want two creates and one cancel at revision 3", stats)
	}
}

func TestRejectEmptyAndDuplicateIdentifiers(t *testing.T) {
	l := impl.NewSCIMBulkImportLedger(scimBulkTestConfig())
	if _, err := l.CreateBatch(impl.BatchSpec{Source: "okta", Target: "prod"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty batch id error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.CreateBatch(impl.BatchSpec{BatchID: "batch-no-source", Target: "prod"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty source error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.CreateBatch(impl.BatchSpec{BatchID: "batch-no-target", Source: "okta"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty target error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.CreateBatch(impl.BatchSpec{BatchID: "batch-bad-entry", Source: "okta", Target: "prod", Entries: []impl.EntrySpec{{ExternalID: "ext-x", UserName: "X"}}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty entry id error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.CreateBatch(impl.BatchSpec{BatchID: "batch-bad-external", Source: "okta", Target: "prod", Entries: []impl.EntrySpec{{EntryID: "entry-x", UserName: "X"}}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty external id error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.CreateBatch(impl.BatchSpec{BatchID: "batch-bad-name", Source: "okta", Target: "prod", Entries: []impl.EntrySpec{{EntryID: "entry-x", ExternalID: "ext-x"}}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty user name error = %v, want ErrInvalidArgument", err)
	}
	mustCreateBatch(t, l, "batch-dup", "okta", "prod", impl.EntrySpec{EntryID: "entry-dup", ExternalID: "ext-dup", UserName: "Dup", Active: true})
	if _, err := l.CreateBatch(impl.BatchSpec{BatchID: "batch-dup", Source: "azure", Target: "dev"}); !errors.Is(err, impl.ErrBatchExists) {
		t.Fatalf("duplicate batch error = %v, want ErrBatchExists", err)
	}
	if _, err := l.AddEntry("batch-dup", impl.EntrySpec{EntryID: "entry-dup", ExternalID: "ext-other", UserName: "Again", Active: true}); !errors.Is(err, impl.ErrEntryExists) {
		t.Fatalf("duplicate entry error = %v, want ErrEntryExists", err)
	}
	if _, err := l.AddEntry("batch-dup", impl.EntrySpec{EntryID: "entry-other", ExternalID: "ext-dup", UserName: "Other", Active: true}); !errors.Is(err, impl.ErrExternalIDExists) {
		t.Fatalf("duplicate external id error = %v, want ErrExternalIDExists", err)
	}
	if _, err := l.AddEntry("batch-missing", impl.EntrySpec{EntryID: "entry-x", ExternalID: "ext-x", UserName: "X", Active: true}); !errors.Is(err, impl.ErrBatchNotFound) {
		t.Fatalf("unknown batch add error = %v, want ErrBatchNotFound", err)
	}
	if _, err := l.ImportBatch("batch-missing"); !errors.Is(err, impl.ErrBatchNotFound) {
		t.Fatalf("unknown batch import error = %v, want ErrBatchNotFound", err)
	}
	if err := l.CancelBatch("batch-missing"); !errors.Is(err, impl.ErrBatchNotFound) {
		t.Fatalf("unknown batch cancel error = %v, want ErrBatchNotFound", err)
	}
	if _, err := l.RemoveEntry("batch-missing", "entry-x"); !errors.Is(err, impl.ErrBatchNotFound) {
		t.Fatalf("unknown batch remove error = %v, want ErrBatchNotFound", err)
	}
	if _, err := l.RemoveEntry("batch-dup", "entry-missing"); !errors.Is(err, impl.ErrEntryNotFound) {
		t.Fatalf("unknown entry remove error = %v, want ErrEntryNotFound", err)
	}
	if _, err := l.AddEntry("batch-dup", impl.EntrySpec{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty staged entry error = %v, want ErrInvalidArgument", err)
	}
	if got := l.BatchCount(); got != 1 {
		t.Fatalf("BatchCount after rejected inputs = %d, want 1", got)
	}
	if got := l.EntryCount(); got != 1 {
		t.Fatalf("EntryCount after rejected inputs = %d, want 1", got)
	}
	stats := l.Stats()
	if stats.Created != 1 || stats.EntriesAdded != 1 || stats.Revision != 1 {
		t.Fatalf("stats = %+v, want one batch and one entry at revision 1", stats)
	}
}

func TestBatchCapacityStopsAtLimit(t *testing.T) {
	cfg := scimBulkTestConfig()
	cfg.MaxBatches = 2
	l := impl.NewSCIMBulkImportLedger(cfg)
	mustCreateBatch(t, l, "batch-cap-one", "okta", "prod", impl.EntrySpec{EntryID: "entry-cap-one", ExternalID: "ext-cap-one", UserName: "One", Active: true})
	mustCreateBatch(t, l, "batch-cap-two", "okta", "prod", impl.EntrySpec{EntryID: "entry-cap-two", ExternalID: "ext-cap-two", UserName: "Two", Active: true})
	if _, err := l.CreateBatch(impl.BatchSpec{BatchID: "batch-cap-three", Source: "okta", Target: "prod"}); !errors.Is(err, impl.ErrBatchCapacity) {
		t.Fatalf("over-capacity batch error = %v, want ErrBatchCapacity", err)
	}
	if err := l.CancelBatch("batch-cap-one"); err != nil {
		t.Fatalf("CancelBatch: %v", err)
	}
	mustCreateBatch(t, l, "batch-cap-three", "okta", "prod", impl.EntrySpec{EntryID: "entry-cap-three", ExternalID: "ext-cap-three", UserName: "Three", Active: true})
	if got := l.BatchCount(); got != 2 {
		t.Fatalf("BatchCount after replacement = %d, want 2", got)
	}
	if got := l.EntryCount(); got != 2 {
		t.Fatalf("EntryCount after replacement = %d, want 2", got)
	}
	if _, err := l.CreateBatch(impl.BatchSpec{BatchID: "batch-cap-one", Source: "okta", Target: "prod"}); !errors.Is(err, impl.ErrBatchExists) {
		t.Fatalf("reuse before compaction error = %v, want ErrBatchExists", err)
	}
	stats := l.Stats()
	if stats.Created != 3 || stats.Canceled != 1 || stats.Batches != 2 || stats.Entries != 2 || stats.EntriesRemoved != 1 || stats.Revision != 4 {
		t.Fatalf("stats = %+v, want three creates and one cancel at revision 4", stats)
	}
}

func TestEntryCapacityStopsAtLimit(t *testing.T) {
	cfg := scimBulkTestConfig()
	cfg.MaxEntries = 2
	l := impl.NewSCIMBulkImportLedger(cfg)
	mustCreateBatch(t, l, "batch-entry-one", "okta", "prod",
		impl.EntrySpec{EntryID: "entry-one", ExternalID: "ext-one", UserName: "One", Active: true},
		impl.EntrySpec{EntryID: "entry-two", ExternalID: "ext-two", UserName: "Two", Active: true},
	)
	mustCreateBatch(t, l, "batch-entry-two", "okta", "prod")
	if _, err := l.AddEntry("batch-entry-two", impl.EntrySpec{EntryID: "entry-three", ExternalID: "ext-three", UserName: "Three", Active: true}); !errors.Is(err, impl.ErrEntryCapacity) {
		t.Fatalf("over-capacity entry error = %v, want ErrEntryCapacity", err)
	}
	if _, err := l.RemoveEntry("batch-entry-one", "entry-one"); err != nil {
		t.Fatalf("RemoveEntry: %v", err)
	}
	mustAddEntry(t, l, "batch-entry-two", impl.EntrySpec{EntryID: "entry-three", ExternalID: "ext-three", UserName: "Three", Active: true})
	if got := l.EntryCount(); got != 2 {
		t.Fatalf("EntryCount after reuse = %d, want 2", got)
	}
	stats := l.Stats()
	if stats.EntriesAdded != 3 || stats.EntriesRemoved != 1 || stats.Entries != 2 || stats.Revision != 4 {
		t.Fatalf("stats = %+v, want three additions and one removal at revision 4", stats)
	}
}

func TestBatchEntryCapacityStopsAtLimit(t *testing.T) {
	cfg := scimBulkTestConfig()
	cfg.MaxEntriesPerBatch = 2
	l := impl.NewSCIMBulkImportLedger(cfg)
	mustCreateBatch(t, l, "batch-limit", "okta", "prod")
	mustAddEntry(t, l, "batch-limit", impl.EntrySpec{EntryID: "entry-one", ExternalID: "ext-one", UserName: "One", Active: true})
	mustAddEntry(t, l, "batch-limit", impl.EntrySpec{EntryID: "entry-two", ExternalID: "ext-two", UserName: "Two", Active: true})
	if _, err := l.AddEntry("batch-limit", impl.EntrySpec{EntryID: "entry-three", ExternalID: "ext-three", UserName: "Three", Active: true}); !errors.Is(err, impl.ErrBatchEntryCapacity) {
		t.Fatalf("over-capacity batch entry error = %v, want ErrBatchEntryCapacity", err)
	}
	if _, err := l.RemoveEntry("batch-limit", "entry-one"); err != nil {
		t.Fatalf("RemoveEntry: %v", err)
	}
	added := mustAddEntry(t, l, "batch-limit", impl.EntrySpec{EntryID: "entry-three", ExternalID: "ext-three", UserName: "Three", Active: true})
	if added.StagedCount != 2 || added.Revision != 5 {
		t.Fatalf("batch after replacement = %+v, want two staged entries at revision 5", added)
	}
	if got := l.EntryCount(); got != 2 {
		t.Fatalf("EntryCount = %d, want 2", got)
	}
	stats := l.Stats()
	if stats.EntriesAdded != 3 || stats.EntriesRemoved != 1 || stats.StagedEntries != 2 || stats.Revision != 5 {
		t.Fatalf("stats = %+v, want three additions and one removal at revision 5", stats)
	}
}

func TestBatchIndexesBySourceAndState(t *testing.T) {
	l := impl.NewSCIMBulkImportLedger(scimBulkTestConfig())
	mustCreateBatch(t, l, "batch-one", "okta", "prod", impl.EntrySpec{EntryID: "entry-one", ExternalID: "ext-one", UserName: "One", Active: true})
	mustCreateBatch(t, l, "batch-two", "okta", "dev", impl.EntrySpec{EntryID: "entry-two", ExternalID: "ext-two", UserName: "Two", Active: true})
	mustCreateBatch(t, l, "batch-three", "azure", "prod", impl.EntrySpec{EntryID: "entry-three", ExternalID: "ext-three", UserName: "Three", Active: true})
	mustImportBatch(t, l, "batch-two")
	byOkta := l.BatchesBySource("okta")
	if len(byOkta) != 2 || byOkta[0].BatchID != "batch-one" || byOkta[1].BatchID != "batch-two" {
		t.Fatalf("BatchesBySource(okta) = %+v, want batch-one and batch-two ordered", byOkta)
	}
	if got := l.BatchCountBySource("okta"); got != 2 {
		t.Fatalf("BatchCountBySource(okta) = %d, want 2", got)
	}
	byAzure := l.BatchesBySource("azure")
	if len(byAzure) != 1 || byAzure[0].BatchID != "batch-three" {
		t.Fatalf("BatchesBySource(azure) = %+v, want batch-three", byAzure)
	}
	if got := l.BatchesBySource("missing"); len(got) != 0 {
		t.Fatalf("BatchesBySource(missing) = %+v, want none", got)
	}
	if got := l.BatchCountBySource("missing"); got != 0 {
		t.Fatalf("BatchCountBySource(missing) = %d, want 0", got)
	}
	open := l.BatchesByState(impl.BatchOpen)
	if len(open) != 2 || open[0].BatchID != "batch-one" || open[1].BatchID != "batch-three" {
		t.Fatalf("BatchesByState(open) = %+v, want batch-one and batch-three", open)
	}
	imported := l.BatchesByState(impl.BatchImported)
	if len(imported) != 1 || imported[0].BatchID != "batch-two" {
		t.Fatalf("BatchesByState(imported) = %+v, want batch-two", imported)
	}
	if got := l.BatchCount(); got != 3 {
		t.Fatalf("BatchCount = %d, want 3", got)
	}
	if err := l.CancelBatch("batch-one"); err != nil {
		t.Fatalf("CancelBatch: %v", err)
	}
	if got := l.BatchesBySource("okta"); len(got) != 1 || got[0].BatchID != "batch-two" {
		t.Fatalf("BatchesBySource(okta) after cancel = %+v, want batch-two", got)
	}
	if got := l.BatchCountBySource("okta"); got != 1 {
		t.Fatalf("BatchCountBySource(okta) after cancel = %d, want 1", got)
	}
	stats := l.Stats()
	if stats.Sources != 2 || stats.Batches != 2 || stats.OpenBatches != 1 || stats.ImportedBatches != 1 {
		t.Fatalf("stats = %+v, want two live batches over two sources", stats)
	}
	if stats.Canceled != 1 || stats.EntriesRemoved != 1 || stats.Revision != 5 {
		t.Fatalf("stats = %+v, want one cancel at revision 5", stats)
	}
}

func TestCompactReclaimsCanceledBatches(t *testing.T) {
	l := impl.NewSCIMBulkImportLedger(scimBulkTestConfig())
	mustCreateBatch(t, l, "batch-compact", "okta", "prod", impl.EntrySpec{EntryID: "entry-compact", ExternalID: "ext-compact", UserName: "Compact", Active: true})
	mustCreateBatch(t, l, "batch-keep", "okta", "prod", impl.EntrySpec{EntryID: "entry-keep", ExternalID: "ext-keep", UserName: "Keep", Active: true})
	if err := l.CancelBatch("batch-compact"); err != nil {
		t.Fatalf("CancelBatch: %v", err)
	}
	if got := l.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	report, err := l.Compact()
	if err != nil {
		t.Fatalf("Compact at the retention boundary: %v", err)
	}
	if report.ReclaimedBatches != 0 || report.RemainingBatches != 1 || report.RemainingSources != 1 || report.Generation != 2 {
		t.Fatalf("compaction report at the boundary = %+v, want nothing reclaimed", report)
	}
	if got := l.RotateGeneration(); got != 3 {
		t.Fatalf("second RotateGeneration = %d, want 3", got)
	}
	report, err = l.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if report.ReclaimedBatches != 1 || report.RemainingBatches != 1 || report.RemainingSources != 1 || report.Generation != 3 {
		t.Fatalf("compaction report past the window = %+v, want one batch reclaimed", report)
	}
	if _, ok := l.Batch("batch-compact"); ok {
		t.Fatal("reclaimed batch is still reported as live")
	}
	reinstalled := mustCreateBatch(t, l, "batch-compact", "okta", "prod", impl.EntrySpec{EntryID: "entry-reinstalled", ExternalID: "ext-reinstalled", UserName: "Reinstalled", Active: true})
	if reinstalled.Revision != 4 || reinstalled.Generation != 3 {
		t.Fatalf("reinstalled batch = %+v, want revision 4 at generation 3", reinstalled)
	}
	if got := l.BatchCount(); got != 2 {
		t.Fatalf("BatchCount after reinstall = %d, want 2", got)
	}
	if got := l.EntryCount(); got != 2 {
		t.Fatalf("EntryCount after reinstall = %d, want 2", got)
	}
	stats := l.Stats()
	if stats.Compactions != 2 || stats.ReclaimedBatches != 1 || stats.Batches != 2 || stats.Revision != 4 {
		t.Fatalf("stats = %+v, want two compactions and two live batches", stats)
	}
	if last := l.LastCompaction(); last.ReclaimedBatches != 1 || last.Generation != 3 {
		t.Fatalf("LastCompaction = %+v, want the latest pass", last)
	}
}

func TestSnapshotRestorePreservesLedger(t *testing.T) {
	l := impl.NewSCIMBulkImportLedger(scimBulkTestConfig())
	mustCreateBatch(t, l, "batch-snap-one", "okta", "prod",
		impl.EntrySpec{EntryID: "entry-snap-one", ExternalID: "ext-snap-one", UserName: "One", Active: true},
		impl.EntrySpec{EntryID: "entry-snap-two", ExternalID: "ext-snap-two", UserName: "Two", Active: false},
	)
	mustImportBatch(t, l, "batch-snap-one")
	mustCreateBatch(t, l, "batch-snap-two", "azure", "prod", impl.EntrySpec{EntryID: "entry-snap-three", ExternalID: "ext-snap-three", UserName: "Three", Active: true})
	if err := l.CancelBatch("batch-snap-two"); err != nil {
		t.Fatalf("CancelBatch: %v", err)
	}
	if got := l.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	restored := impl.NewSCIMBulkImportLedger(scimBulkTestConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.BatchCount(); got != 1 {
		t.Fatalf("restored BatchCount = %d, want 1", got)
	}
	if got := restored.EntryCount(); got != 2 {
		t.Fatalf("restored EntryCount = %d, want 2", got)
	}
	if got := restored.ImportedCount(); got != 2 {
		t.Fatalf("restored ImportedCount = %d, want 2", got)
	}
	if got := restored.PendingCount(); got != 0 {
		t.Fatalf("restored PendingCount = %d, want 0", got)
	}
	if got := restored.Revision(); got != 4 {
		t.Fatalf("restored Revision = %d, want 4", got)
	}
	if got := restored.Generation(); got != 2 {
		t.Fatalf("restored Generation = %d, want 2", got)
	}
	batch, ok := restored.Batch("batch-snap-one")
	if !ok || batch.State != impl.BatchImported || batch.ImportedCount != 2 || batch.Revision != 2 || batch.Generation != 1 {
		t.Fatalf("restored batch = %+v/%v, want the snapshotted imported batch", batch, ok)
	}
	entry, ok := restored.Entry("entry-snap-two")
	if !ok || entry.State != impl.EntryImported || entry.Active || entry.Revision != 2 || entry.Generation != 1 {
		t.Fatalf("restored entry = %+v/%v, want the snapshotted inactive entry", entry, ok)
	}
	if looked, ok := restored.EntryByExternalID("ext-snap-one"); !ok || looked.EntryID != "entry-snap-one" {
		t.Fatalf("restored external lookup = %+v/%v, want entry-snap-one", looked, ok)
	}
	if got := restored.BatchesBySource("okta"); len(got) != 1 {
		t.Fatalf("restored BatchesBySource = %+v, want one batch", got)
	}
	if got := restored.BatchesBySource("azure"); len(got) != 0 {
		t.Fatalf("restored BatchesBySource(azure) = %+v, want none", got)
	}
	added := mustCreateBatch(t, restored, "batch-snap-three", "okta", "prod", impl.EntrySpec{EntryID: "entry-snap-four", ExternalID: "ext-snap-four", UserName: "Four", Active: true})
	if added.Revision != 5 || added.Generation != 2 {
		t.Fatalf("batch after restore = %+v, want revision 5 at generation 2", added)
	}
	report := mustImportBatch(t, restored, "batch-snap-three")
	if report.Revision != 6 || report.Imported != 1 {
		t.Fatalf("import after restore = %+v, want revision 6", report)
	}
	if _, err := restored.CreateBatch(impl.BatchSpec{BatchID: "batch-snap-two", Source: "azure", Target: "prod"}); !errors.Is(err, impl.ErrBatchExists) {
		t.Fatalf("restored tombstone error = %v, want ErrBatchExists", err)
	}
	stats := restored.Stats()
	if stats.Created != 3 || stats.Imports != 2 || stats.Canceled != 1 || stats.EntriesAdded != 4 || stats.EntriesRemoved != 1 {
		t.Fatalf("restored stats = %+v, want the snapshotted counters plus one batch and one import", stats)
	}
	if stats.Batches != 2 || stats.OpenBatches != 0 || stats.ImportedBatches != 2 || stats.Entries != 3 || stats.ImportedEntries != 3 || stats.Revision != 6 {
		t.Fatalf("restored stats = %+v, want two imported batches and three entries at revision 6", stats)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(garbage) error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.BatchCount(); got != 2 {
		t.Fatalf("BatchCount after rejected restore = %d, want 2", got)
	}
	if got := restored.Revision(); got != 6 {
		t.Fatalf("Revision after rejected restore = %d, want 6", got)
	}
	if got := restored.EntryCount(); got != 3 {
		t.Fatalf("EntryCount after rejected restore = %d, want 3", got)
	}
}

func TestConcurrentImportDistinctBatches(t *testing.T) {
	l := impl.NewSCIMBulkImportLedger(scimBulkTestConfig())
	const workerCount = 8
	for i := 0; i < workerCount; i++ {
		mustCreateBatch(t, l, fmt.Sprintf("batch-concurrent-%02d", i), "okta", "prod", impl.EntrySpec{
			EntryID:    fmt.Sprintf("entry-concurrent-%02d", i),
			ExternalID: fmt.Sprintf("ext-concurrent-%02d", i),
			UserName:   fmt.Sprintf("User %02d", i),
			Active:     true,
		})
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	failures := make(chan error, workerCount)
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			report, err := l.ImportBatch(fmt.Sprintf("batch-concurrent-%02d", index))
			if err != nil {
				failures <- fmt.Errorf("ImportBatch(%d): %w", index, err)
				return
			}
			if report.Imported != 1 || report.State != impl.BatchImported || report.Revision < 9 || report.Revision > 16 {
				failures <- fmt.Errorf("import report %d = %+v", index, report)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent import: %v", err)
	}
	if got := l.BatchCount(); got != workerCount {
		t.Fatalf("BatchCount = %d, want %d", got, workerCount)
	}
	if got := l.ImportedCount(); got != workerCount {
		t.Fatalf("ImportedCount = %d, want %d", got, workerCount)
	}
	if got := l.EntryCount(); got != workerCount {
		t.Fatalf("EntryCount = %d, want %d", got, workerCount)
	}
	if got := l.PendingCount(); got != 0 {
		t.Fatalf("PendingCount = %d, want 0", got)
	}
	for i := 0; i < workerCount; i++ {
		batch, ok := l.Batch(fmt.Sprintf("batch-concurrent-%02d", i))
		if !ok || batch.State != impl.BatchImported || batch.ImportedCount != 1 {
			t.Fatalf("batch %d = %+v/%v, want an imported batch", i, batch, ok)
		}
		entry, ok := l.Entry(fmt.Sprintf("entry-concurrent-%02d", i))
		if !ok || entry.State != impl.EntryImported {
			t.Fatalf("entry %d = %+v/%v, want an imported entry", i, entry, ok)
		}
	}
	stats := l.Stats()
	if stats.Imports != workerCount || stats.Batches != workerCount || stats.ImportedBatches != workerCount || stats.OpenBatches != 0 {
		t.Fatalf("stats = %+v, want %d imported batches", stats, workerCount)
	}
	if stats.Revision != 16 || stats.Entries != workerCount || stats.ImportedEntries != workerCount {
		t.Fatalf("stats = %+v, want revision 16 and %d imported entries", stats, workerCount)
	}
}

func mustRemoveEntry(t *testing.T, l *impl.SCIMBulkImportLedger, batchID, entryID string) impl.BatchRecord {
	t.Helper()
	record, err := l.RemoveEntry(batchID, entryID)
	if err != nil {
		t.Fatalf("RemoveEntry(%q, %q): %v", batchID, entryID, err)
	}
	return record
}
