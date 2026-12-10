package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-catalog-generation-rebuild"
)

func testCatalogConfig() impl.CatalogConfig {
	return impl.CatalogConfig{
		MaxTables:       8,
		MaxRowsPerTable: 16,
		MaxRowBytes:     64,
		SealBudget:      8,
	}
}

func newCatalog(t *testing.T, cfg impl.CatalogConfig) *impl.CatalogDirectory {
	t.Helper()
	catalog := impl.NewCatalogDirectory(cfg)
	if catalog == nil {
		t.Fatal("NewCatalogDirectory returned nil")
	}
	return catalog
}

func mustCreateTable(t *testing.T, catalog *impl.CatalogDirectory, name string) impl.TableHandle {
	t.Helper()
	handle, err := catalog.CreateTable(name)
	if err != nil {
		t.Fatalf("CreateTable(%s): %v", name, err)
	}
	return handle
}

func mustPutRow(t *testing.T, catalog *impl.CatalogDirectory, handle impl.TableHandle, key, value string) impl.RowRecord {
	t.Helper()
	record, err := catalog.Put(handle, key, []byte(value))
	if err != nil {
		t.Fatalf("Put(%s, %s): %v", handle.Name, key, err)
	}
	return record
}

func TestNewCatalogStartsEmpty(t *testing.T) {
	cfg := testCatalogConfig()
	catalog := newCatalog(t, cfg)
	if got := catalog.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := catalog.State(); got != impl.CatalogOpen {
		t.Fatalf("State() = %q, want %q", got, impl.CatalogOpen)
	}
	if got := catalog.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := catalog.SealedGeneration(); got != 0 {
		t.Fatalf("SealedGeneration() = %d, want 0", got)
	}
	if got := catalog.TableCount(); got != 0 {
		t.Fatalf("TableCount() = %d, want 0", got)
	}
	if got := catalog.Tombstones(); got != 0 {
		t.Fatalf("Tombstones() = %d, want 0", got)
	}
	if got := catalog.Names(); len(got) != 0 {
		t.Fatalf("Names() = %+v, want none", got)
	}
	if got := catalog.Tables(); len(got) != 0 {
		t.Fatalf("Tables() = %+v, want none", got)
	}
	if got := catalog.RowCount("orders"); got != 0 {
		t.Fatalf("RowCount(orders) = %d, want 0", got)
	}
	if _, ok := catalog.Handle("orders"); ok {
		t.Fatal("Handle reported a table that was never created")
	}
	if _, ok := catalog.Table("orders"); ok {
		t.Fatal("Table reported a table that was never created")
	}
	stats := catalog.Stats()
	if stats.Tables != 0 || stats.Rows != 0 || stats.Creates != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty directory at generation 1", stats)
	}
	report, err := catalog.Integrity()
	if err != nil {
		t.Fatalf("Integrity: %v", err)
	}
	if !report.Consistent || report.Tables != 0 || report.Tombstones != 0 {
		t.Fatalf("Integrity() = %+v, want a consistent empty directory", report)
	}
}

func TestConfigureBoundsAccepted(t *testing.T) {
	cfg := testCatalogConfig()
	catalog := newCatalog(t, cfg)
	wider := cfg
	wider.MaxTables = 16
	wider.MaxRowsPerTable = 32
	wider.MaxRowBytes = 128
	wider.SealBudget = 16
	if err := catalog.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := catalog.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := catalog.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	handle := mustCreateTable(t, catalog, "orders")
	if handle.Name != "orders" || handle.Generation != 1 {
		t.Fatalf("CreateTable = %+v, want the first generation of orders", handle)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testCatalogConfig()
	catalog := newCatalog(t, cfg)
	cases := []struct {
		name string
		cfg  impl.CatalogConfig
	}{
		{"zero tables", impl.CatalogConfig{MaxTables: 0, MaxRowsPerTable: 4, MaxRowBytes: 8, SealBudget: 2}},
		{"zero rows", impl.CatalogConfig{MaxTables: 2, MaxRowsPerTable: 0, MaxRowBytes: 8, SealBudget: 2}},
		{"zero row bytes", impl.CatalogConfig{MaxTables: 2, MaxRowsPerTable: 4, MaxRowBytes: 0, SealBudget: 2}},
		{"zero seal budget", impl.CatalogConfig{MaxTables: 2, MaxRowsPerTable: 4, MaxRowBytes: 8, SealBudget: 0}},
		{"negative seal budget", impl.CatalogConfig{MaxTables: 2, MaxRowsPerTable: 4, MaxRowBytes: 8, SealBudget: -3}},
		{"negative tables", impl.CatalogConfig{MaxTables: -1, MaxRowsPerTable: 4, MaxRowBytes: 8, SealBudget: 2}},
	}
	for _, testCase := range cases {
		if err := catalog.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := catalog.Config(); got != cfg {
		t.Fatalf("Config() after rejected bounds = %+v, want %+v", got, cfg)
	}
	if got := catalog.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
	if err := catalog.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := catalog.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestCreatePutGetDeleteRows(t *testing.T) {
	catalog := newCatalog(t, testCatalogConfig())
	handle := mustCreateTable(t, catalog, "orders")
	if got := catalog.Generation(); got != 2 {
		t.Fatalf("Generation() after CreateTable = %d, want 2", got)
	}
	first := mustPutRow(t, catalog, handle, "k1", "v1")
	if first.Table != "orders" || first.Generation != 1 || first.Key != "k1" || string(first.Value) != "v1" || first.Revision != 1 {
		t.Fatalf("Put = %+v, want the first revision of k1", first)
	}
	mustPutRow(t, catalog, handle, "k2", "v2")
	overwritten := mustPutRow(t, catalog, handle, "k1", "v1b")
	if overwritten.Revision != 2 || string(overwritten.Value) != "v1b" {
		t.Fatalf("overwrite = %+v, want revision 2 of k1", overwritten)
	}
	stored, ok := catalog.Get(handle, "k1")
	if !ok || string(stored.Value) != "v1b" || stored.Revision != 2 {
		t.Fatalf("Get(k1) = %+v/%v, want the second revision", stored, ok)
	}
	if err := catalog.Delete(handle, "k2"); err != nil {
		t.Fatalf("Delete(k2): %v", err)
	}
	if got := catalog.RowCount("orders"); got != 1 {
		t.Fatalf("RowCount(orders) = %d, want 1", got)
	}
	keys, err := catalog.Keys(handle)
	if err != nil {
		t.Fatalf("Keys: %v", err)
	}
	if len(keys) != 1 || keys[0] != "k1" {
		t.Fatalf("Keys() = %+v, want [k1]", keys)
	}
	rows, err := catalog.Rows(handle)
	if err != nil {
		t.Fatalf("Rows: %v", err)
	}
	if len(rows) != 1 || rows[0].Key != "k1" || string(rows[0].Value) != "v1b" {
		t.Fatalf("Rows() = %+v, want the single k1 row", rows)
	}
	info, ok := catalog.Table("orders")
	if !ok || info.Generation != 1 || info.Rows != 1 || info.Bytes != 3 {
		t.Fatalf("Table(orders) = %+v/%v, want one row of three bytes", info, ok)
	}
	live, ok := catalog.Handle("orders")
	if !ok || live != handle {
		t.Fatalf("Handle(orders) = %+v/%v, want %+v", live, ok, handle)
	}
	stats := catalog.Stats()
	if stats.Tables != 1 || stats.Rows != 1 || stats.Puts != 3 || stats.Deletes != 1 || stats.Creates != 1 {
		t.Fatalf("Stats() = %+v, want one table with one row", stats)
	}
}

func TestRowsAndNamesAreSorted(t *testing.T) {
	catalog := newCatalog(t, testCatalogConfig())
	zeta := mustCreateTable(t, catalog, "zeta")
	alpha := mustCreateTable(t, catalog, "alpha")
	mustPutRow(t, catalog, zeta, "c", "3")
	mustPutRow(t, catalog, zeta, "a", "1")
	mustPutRow(t, catalog, zeta, "b", "2")
	keys, err := catalog.Keys(zeta)
	if err != nil {
		t.Fatalf("Keys: %v", err)
	}
	if len(keys) != 3 || keys[0] != "a" || keys[1] != "b" || keys[2] != "c" {
		t.Fatalf("Keys() = %+v, want ascending keys", keys)
	}
	rows, err := catalog.Rows(zeta)
	if err != nil {
		t.Fatalf("Rows: %v", err)
	}
	if len(rows) != 3 || rows[0].Key != "a" || rows[1].Key != "b" || rows[2].Key != "c" {
		t.Fatalf("Rows() = %+v, want ascending rows", rows)
	}
	names := catalog.Names()
	if len(names) != 2 || names[0] != "alpha" || names[1] != "zeta" {
		t.Fatalf("Names() = %+v, want alpha and zeta", names)
	}
	tables := catalog.Tables()
	if len(tables) != 2 || tables[0].Name != "alpha" || tables[1].Name != "zeta" {
		t.Fatalf("Tables() = %+v, want alpha and zeta", tables)
	}
	if got := catalog.TableCount(); got != 2 {
		t.Fatalf("TableCount() = %d, want 2", got)
	}
	if got := catalog.RowCount("alpha"); got != 0 {
		t.Fatalf("RowCount(alpha) = %d, want 0", got)
	}
	emptyRows, err := catalog.Rows(alpha)
	if err != nil {
		t.Fatalf("Rows(alpha): %v", err)
	}
	if len(emptyRows) != 0 {
		t.Fatalf("Rows(alpha) = %+v, want no rows", emptyRows)
	}
}

func TestDropReportsDroppedRows(t *testing.T) {
	catalog := newCatalog(t, testCatalogConfig())
	handle := mustCreateTable(t, catalog, "orders")
	mustPutRow(t, catalog, handle, "k1", "v1")
	mustPutRow(t, catalog, handle, "k2", "v2")
	report, err := catalog.DropTable("orders")
	if err != nil {
		t.Fatalf("DropTable: %v", err)
	}
	if report.Name != "orders" || report.Generation != 1 || report.Rows != 2 || !report.Tombstoned {
		t.Fatalf("DropTable = %+v, want two released rows of the first generation", report)
	}
	if report.Directory != 3 {
		t.Fatalf("DropTable directory generation = %d, want 3", report.Directory)
	}
	if _, err := catalog.DropTable("orders"); !errors.Is(err, impl.ErrTableMissing) {
		t.Fatalf("repeated DropTable = %v, want ErrTableMissing", err)
	}
	if _, err := catalog.DropTable("ghost"); !errors.Is(err, impl.ErrTableMissing) {
		t.Fatalf("DropTable of an unknown name = %v, want ErrTableMissing", err)
	}
	if got := catalog.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after one drop", got)
	}
	stats := catalog.Stats()
	if stats.Drops != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one drop and two rejections", stats)
	}
}

func TestSealReportsDirectoryTotals(t *testing.T) {
	catalog := newCatalog(t, testCatalogConfig())
	alpha := mustCreateTable(t, catalog, "alpha")
	beta := mustCreateTable(t, catalog, "beta")
	mustPutRow(t, catalog, alpha, "k1", "v1")
	mustPutRow(t, catalog, alpha, "k2", "v2")
	mustPutRow(t, catalog, beta, "k1", "v3")
	report, err := catalog.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if report.Tables != 2 || report.Rows != 3 || report.Tombstones != 0 || report.Examined != 2 {
		t.Fatalf("Seal = %+v, want two tables, three rows and two examined entries", report)
	}
	if report.BudgetLeft != 6 || report.Sealed != 4 {
		t.Fatalf("Seal = %+v, want the whole budget left minus two and generation 4", report)
	}
	if got := catalog.Generation(); got != report.Sealed {
		t.Fatalf("Generation() = %d, want the sealed generation %d", got, report.Sealed)
	}
	if got := catalog.SealedGeneration(); got != report.Sealed {
		t.Fatalf("SealedGeneration() = %d, want %d", got, report.Sealed)
	}
}

func TestPutRejectsBadHandleAndKey(t *testing.T) {
	catalog := newCatalog(t, testCatalogConfig())
	handle := mustCreateTable(t, catalog, "orders")
	if _, err := catalog.Put(impl.TableHandle{Name: "orders", Generation: 2}, "k1", []byte("v1")); !errors.Is(err, impl.ErrHandleStale) {
		t.Fatalf("Put through a future generation = %v, want ErrHandleStale", err)
	}
	if _, err := catalog.Put(impl.TableHandle{Name: "ghost", Generation: 1}, "k1", []byte("v1")); !errors.Is(err, impl.ErrTableMissing) {
		t.Fatalf("Put into an unknown table = %v, want ErrTableMissing", err)
	}
	if _, err := catalog.Put(handle, "", []byte("v1")); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Put with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, err := catalog.Put(handle, "k1", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Put with an empty value = %v, want ErrInvalidArgument", err)
	}
	mustPutRow(t, catalog, handle, "k1", "v1")
	if _, ok := catalog.Get(handle, "missing"); ok {
		t.Fatal("Get reported a row that was never stored")
	}
	if _, ok := catalog.Get(impl.TableHandle{Name: "orders", Generation: 9}, "k1"); ok {
		t.Fatal("Get through a stale handle returned a row")
	}
	if err := catalog.Delete(handle, "missing"); !errors.Is(err, impl.ErrRowMissing) {
		t.Fatalf("Delete of an unknown key = %v, want ErrRowMissing", err)
	}
	if err := catalog.Delete(impl.TableHandle{Name: "orders", Generation: 9}, "k1"); !errors.Is(err, impl.ErrHandleStale) {
		t.Fatalf("Delete through a stale handle = %v, want ErrHandleStale", err)
	}
	stats := catalog.Stats()
	if stats.Puts != 1 || stats.Deletes != 0 || stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want one write and six rejections", stats)
	}
}

func TestCreateRejectsDuplicateAndInvalid(t *testing.T) {
	catalog := newCatalog(t, testCatalogConfig())
	if _, err := catalog.CreateTable(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CreateTable with an empty name = %v, want ErrInvalidArgument", err)
	}
	handle := mustCreateTable(t, catalog, "orders")
	if _, err := catalog.CreateTable("orders"); !errors.Is(err, impl.ErrTableExists) {
		t.Fatalf("repeated CreateTable = %v, want ErrTableExists", err)
	}
	if got := catalog.TableCount(); got != 1 {
		t.Fatalf("TableCount() = %d, want 1", got)
	}
	if got := catalog.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one create", got)
	}
	if handle.Generation != 1 {
		t.Fatalf("CreateTable = %+v, want generation 1", handle)
	}
	stats := catalog.Stats()
	if stats.Creates != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one create and two rejections", stats)
	}
}

func TestTableAndRowLimits(t *testing.T) {
	cfg := testCatalogConfig()
	cfg.MaxTables = 2
	cfg.MaxRowsPerTable = 2
	cfg.MaxRowBytes = 4
	catalog := newCatalog(t, cfg)
	first := mustCreateTable(t, catalog, "first")
	second := mustCreateTable(t, catalog, "second")
	if _, err := catalog.CreateTable("third"); !errors.Is(err, impl.ErrTableLimit) {
		t.Fatalf("CreateTable at the table limit = %v, want ErrTableLimit", err)
	}
	mustPutRow(t, catalog, first, "k1", "1234")
	mustPutRow(t, catalog, first, "k2", "1234")
	if _, err := catalog.Put(first, "k3", []byte("1234")); !errors.Is(err, impl.ErrRowLimit) {
		t.Fatalf("Put at the row limit = %v, want ErrRowLimit", err)
	}
	if _, err := catalog.Put(second, "k1", []byte("12345")); !errors.Is(err, impl.ErrRowBytes) {
		t.Fatalf("Put above the row size limit = %v, want ErrRowBytes", err)
	}
	if got := catalog.RowCount("first"); got != 2 {
		t.Fatalf("RowCount(first) = %d, want 2", got)
	}
	if got := catalog.RowCount("second"); got != 0 {
		t.Fatalf("RowCount(second) = %d, want 0", got)
	}
	if got := catalog.Stats().Rejected; got != 3 {
		t.Fatalf("Stats().Rejected = %d, want 3", got)
	}
}

func TestSealBudgetBounds(t *testing.T) {
	cfg := testCatalogConfig()
	cfg.SealBudget = 2
	catalog := newCatalog(t, cfg)
	mustCreateTable(t, catalog, "alpha")
	mustCreateTable(t, catalog, "beta")
	mustCreateTable(t, catalog, "gamma")
	if got := catalog.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after three creates", got)
	}
	first, err := catalog.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if first.Examined != 2 || first.BudgetLeft != 0 || first.Tables != 3 || first.Sealed != 5 {
		t.Fatalf("first Seal = %+v, want two of three tables at generation 5", first)
	}
	second, err := catalog.Seal()
	if err != nil {
		t.Fatalf("second Seal: %v", err)
	}
	if second.Examined != 1 || second.BudgetLeft != 1 || second.Tables != 3 || second.Sealed != 6 {
		t.Fatalf("second Seal = %+v, want the last table at generation 6", second)
	}
	if got := catalog.SealedGeneration(); got != 6 {
		t.Fatalf("SealedGeneration() = %d, want 6", got)
	}
}

func TestSnapshotRoundTripLiveTables(t *testing.T) {
	cfg := testCatalogConfig()
	catalog := newCatalog(t, cfg)
	first := mustCreateTable(t, catalog, "live1")
	second := mustCreateTable(t, catalog, "live2")
	mustPutRow(t, catalog, first, "k1", "alpha")
	mustPutRow(t, catalog, second, "k1", "bravo")
	if _, err := catalog.Seal(); err != nil {
		t.Fatalf("Seal: %v", err)
	}
	data, err := catalog.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewCatalogDirectory(impl.CatalogConfig{
		MaxTables:       2,
		MaxRowsPerTable: 2,
		MaxRowBytes:     8,
		SealBudget:      1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 4 {
		t.Fatalf("Generation() after restore = %d, want 4", got)
	}
	if got := fresh.SealedGeneration(); got != 4 {
		t.Fatalf("SealedGeneration() after restore = %d, want 4", got)
	}
	if got := fresh.TableCount(); got != 2 {
		t.Fatalf("TableCount() after restore = %d, want 2", got)
	}
	names := fresh.Names()
	if len(names) != 2 || names[0] != "live1" || names[1] != "live2" {
		t.Fatalf("Names() after restore = %+v, want live1 and live2", names)
	}
	info, ok := fresh.Table("live1")
	if !ok || info.Generation != 1 || info.Rows != 1 {
		t.Fatalf("Table(live1) after restore = %+v/%v, want the first generation", info, ok)
	}
	stored, ok := fresh.Get(first, "k1")
	if !ok || string(stored.Value) != "alpha" {
		t.Fatalf("Get(live1, k1) after restore = %+v/%v, want alpha", stored, ok)
	}
	mustPutRow(t, fresh, first, "k2", "charlie")
	sealed, err := fresh.Seal()
	if err != nil {
		t.Fatalf("Seal after restore: %v", err)
	}
	if sealed.Examined != 1 || sealed.Sealed != 5 || sealed.Tables != 2 || sealed.Rows != 3 {
		t.Fatalf("Seal after restore = %+v, want one examined table at generation 5", sealed)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	catalog := newCatalog(t, testCatalogConfig())
	handle := mustCreateTable(t, catalog, "orders")
	mustPutRow(t, catalog, handle, "k1", "v1")
	good, err := catalog.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-catalog-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := catalog.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := catalog.TableCount(); got != 1 {
			t.Fatalf("TableCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := catalog.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
		stored, ok := catalog.Get(handle, "k1")
		if !ok || string(stored.Value) != "v1" {
			t.Fatalf("Get after rejected payload %d = %+v/%v, want v1", i, stored, ok)
		}
	}
	mustPutRow(t, catalog, handle, "k2", "v2")
	if got := catalog.RowCount("orders"); got != 2 {
		t.Fatalf("RowCount(orders) = %d, want 2", got)
	}
}

func TestParallelPutsToSeparateTables(t *testing.T) {
	cfg := testCatalogConfig()
	cfg.MaxTables = 8
	catalog := newCatalog(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			name := fmt.Sprintf("table-%d", index)
			handle, err := catalog.CreateTable(name)
			if err != nil {
				failures <- fmt.Errorf("CreateTable(%s): %w", name, err)
				return
			}
			value := fmt.Sprintf("value-%d", index)
			if _, err := catalog.Put(handle, "k1", []byte(value)); err != nil {
				failures <- fmt.Errorf("Put(%s): %w", name, err)
				return
			}
			stored, ok := catalog.Get(handle, "k1")
			if !ok || string(stored.Value) != value {
				failures <- fmt.Errorf("Get(%s) = %+v/%v, want %s", name, stored, ok, value)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel table: %v", err)
	}
	if got := catalog.TableCount(); got != workers {
		t.Fatalf("TableCount() = %d, want %d", got, workers)
	}
	if got := catalog.Generation(); got != 1+workers {
		t.Fatalf("Generation() = %d, want %d", got, 1+workers)
	}
	for i := 0; i < workers; i++ {
		name := fmt.Sprintf("table-%d", i)
		if got := catalog.RowCount(name); got != 1 {
			t.Fatalf("RowCount(%s) = %d, want 1", name, got)
		}
		handle, ok := catalog.Handle(name)
		if !ok || handle.Generation != 1 {
			t.Fatalf("Handle(%s) = %+v/%v, want the first generation", name, handle, ok)
		}
	}
}

func TestSealWithoutChangesKeepsSealedGeneration(t *testing.T) {
	catalog := newCatalog(t, testCatalogConfig())
	mustCreateTable(t, catalog, "alpha")
	mustCreateTable(t, catalog, "beta")
	first, err := catalog.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if first.Examined != 2 || first.Sealed != 4 {
		t.Fatalf("first Seal = %+v, want two examined tables at generation 4", first)
	}
	second, err := catalog.Seal()
	if err != nil {
		t.Fatalf("second Seal: %v", err)
	}
	if second.Examined != 0 || second.BudgetLeft != 8 {
		t.Fatalf("second Seal = %+v, want an empty pass with the whole budget left", second)
	}
	if second.Sealed != 4 || second.Tables != 2 || second.Rows != 0 {
		t.Fatalf("second Seal = %+v, want the totals of generation 4", second)
	}
	if got := catalog.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after an empty seal", got)
	}
	if got := catalog.SealedGeneration(); got != 4 {
		t.Fatalf("SealedGeneration() = %d, want 4", got)
	}
}
