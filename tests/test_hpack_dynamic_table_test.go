package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-hpack-dynamic-table"
)

func testHPACKConfig() impl.HPACKConfig {
	return impl.HPACKConfig{MaxSize: 200, MaxEntries: 5}
}

func newTestTable(t *testing.T, cfg impl.HPACKConfig) *impl.HPACKTable {
	t.Helper()
	return impl.NewHPACKTable(cfg)
}

func mustInsert(t *testing.T, tbl *impl.HPACKTable, name, value string) impl.HeaderField {
	t.Helper()
	f, err := tbl.Insert(name, value)
	if err != nil {
		t.Fatalf("Insert(%q, %q) failed: %v", name, value, err)
	}
	return f
}

func TestNewTableStartsEmpty(t *testing.T) {
	tbl := newTestTable(t, testHPACKConfig())
	if got := tbl.Len(); got != 0 {
		t.Fatalf("Len() = %d, want 0", got)
	}
	if got := tbl.Size(); got != 0 {
		t.Fatalf("Size() = %d, want 0", got)
	}
	if got := tbl.MaxSize(); got != 200 {
		t.Fatalf("MaxSize() = %d, want 200", got)
	}
	f := mustInsert(t, tbl, "a", "1")
	if f.Name != "a" || f.Value != "1" || f.Size != 34 || f.Index != 1 {
		t.Fatalf("field = %+v, want the newest field at index 1 with size 34", f)
	}
	if got := tbl.Stats().Entries; got != 1 {
		t.Fatalf("Stats().Entries = %d, want 1", got)
	}
	if got := tbl.Stats().Size; got != 34 {
		t.Fatalf("Stats().Size = %d, want 34", got)
	}
}

func TestConfigureReplacesTableLimits(t *testing.T) {
	tbl := newTestTable(t, testHPACKConfig())
	cfg := impl.HPACKConfig{MaxSize: 500, MaxEntries: 8}
	if err := tbl.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := tbl.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 8; i++ {
		mustInsert(t, tbl, fmt.Sprintf("h%d", i), fmt.Sprintf("v%d", i))
	}
	if got := tbl.Len(); got != 8 {
		t.Fatalf("Len() = %d, want 8", got)
	}
	if got := tbl.MaxSize(); got != 500 {
		t.Fatalf("MaxSize() = %d, want 500", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	tbl := newTestTable(t, testHPACKConfig())
	cases := []impl.HPACKConfig{
		{MaxSize: 0, MaxEntries: 5},
		{MaxSize: 200, MaxEntries: 0},
		{MaxSize: -1, MaxEntries: 5},
	}
	for i, cfg := range cases {
		if err := tbl.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := tbl.Config(); got != testHPACKConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestInsertIndexesNewestFirst(t *testing.T) {
	tbl := newTestTable(t, testHPACKConfig())
	mustInsert(t, tbl, "a", "1")
	mustInsert(t, tbl, "b", "2")
	newest, ok := tbl.At(1)
	if !ok || newest.Name != "b" || newest.Index != 1 {
		t.Fatalf("At(1) = %+v/%v, want field b", newest, ok)
	}
	oldest, ok := tbl.At(2)
	if !ok || oldest.Name != "a" || oldest.Index != 2 {
		t.Fatalf("At(2) = %+v/%v, want field a", oldest, ok)
	}
	if f, ok := tbl.Newest(); !ok || f.Name != "b" {
		t.Fatalf("Newest() = %+v/%v, want field b", f, ok)
	}
	if f, ok := tbl.Oldest(); !ok || f.Name != "a" {
		t.Fatalf("Oldest() = %+v/%v, want field a", f, ok)
	}
	if idx, ok := tbl.Find("b", "2"); !ok || idx != 1 {
		t.Fatalf("Find(b, 2) = %d/%v, want index 1", idx, ok)
	}
	if _, ok := tbl.Find("b", "9"); ok {
		t.Fatalf("Find(b, 9) = true, want false")
	}
}

func TestInsertEvictsOldestOnSize(t *testing.T) {
	cfg := testHPACKConfig()
	cfg.MaxSize = 100
	tbl := newTestTable(t, cfg)
	mustInsert(t, tbl, "aaaa", "1111")
	mustInsert(t, tbl, "bbbb", "2222")
	mustInsert(t, tbl, "cccc", "3333")
	if got := tbl.Len(); got != 2 {
		t.Fatalf("Len() = %d, want 2", got)
	}
	if got := tbl.Size(); got != 80 {
		t.Fatalf("Size() = %d, want 80", got)
	}
	if _, ok := tbl.At(3); ok {
		t.Fatalf("At(3) found a field, want only two fields")
	}
	if f, _ := tbl.At(1); f.Name != "cccc" {
		t.Fatalf("At(1) = %+v, want the newest field cccc", f)
	}
	if f, _ := tbl.At(2); f.Name != "bbbb" {
		t.Fatalf("At(2) = %+v, want the older field bbbb", f)
	}
	if got := tbl.Stats().Evicted; got != 1 {
		t.Fatalf("Stats().Evicted = %d, want 1", got)
	}
}

func TestInsertEvictsOldestOnEntryCount(t *testing.T) {
	cfg := testHPACKConfig()
	cfg.MaxEntries = 2
	cfg.MaxSize = 1000
	tbl := newTestTable(t, cfg)
	mustInsert(t, tbl, "a", "1")
	mustInsert(t, tbl, "b", "2")
	mustInsert(t, tbl, "c", "3")
	if got := tbl.Len(); got != 2 {
		t.Fatalf("Len() = %d, want 2", got)
	}
	if _, ok := tbl.Find("a", "1"); ok {
		t.Fatalf("field a still present after entry eviction")
	}
	if idx, ok := tbl.Find("c", "3"); !ok || idx != 1 {
		t.Fatalf("Find(c, 3) = %d/%v, want the newest index 1", idx, ok)
	}
	if got := tbl.Stats().Evicted; got != 1 {
		t.Fatalf("Stats().Evicted = %d, want 1", got)
	}
}

func TestSetMaxSizeShrinksTable(t *testing.T) {
	tbl := newTestTable(t, testHPACKConfig())
	for i := 0; i < 4; i++ {
		mustInsert(t, tbl, fmt.Sprintf("h%03d", i), "vvvv")
	}
	if got := tbl.Size(); got != 160 {
		t.Fatalf("Size() = %d, want 160", got)
	}
	if err := tbl.SetMaxSize(80); err != nil {
		t.Fatalf("SetMaxSize failed: %v", err)
	}
	if got := tbl.MaxSize(); got != 80 {
		t.Fatalf("MaxSize() = %d, want 80", got)
	}
	if got := tbl.Len(); got != 2 {
		t.Fatalf("Len() = %d, want 2", got)
	}
	if got := tbl.Size(); got != 80 {
		t.Fatalf("Size() = %d, want 80", got)
	}
	if f, _ := tbl.At(1); f.Name != "h003" {
		t.Fatalf("At(1) = %+v, want the newest field h003", f)
	}
}

func TestInsertRejectsOversizedEntry(t *testing.T) {
	tbl := newTestTable(t, testHPACKConfig())
	long := make([]byte, 100)
	for i := range long {
		long[i] = 'x'
	}
	if _, err := tbl.Insert(string(long), string(long)); !errors.Is(err, impl.ErrEntryTooLarge) {
		t.Fatalf("oversized insert error = %v, want ErrEntryTooLarge", err)
	}
	if got := tbl.Len(); got != 0 {
		t.Fatalf("Len() = %d, want 0", got)
	}
	if got := tbl.Size(); got != 0 {
		t.Fatalf("Size() = %d, want 0", got)
	}
}

func TestInsertRejectsEmptyName(t *testing.T) {
	tbl := newTestTable(t, testHPACKConfig())
	if _, err := tbl.Insert("", "value"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty name error = %v, want ErrInvalidArgument", err)
	}
	if got := tbl.Len(); got != 0 {
		t.Fatalf("Len() = %d, want 0", got)
	}
	f := mustInsert(t, tbl, "a", "")
	if f.Size != 33 || f.Name != "a" {
		t.Fatalf("field = %+v, want an empty value to be accepted with size 33", f)
	}
}

func TestRemoveRejectsOutOfRangeIndex(t *testing.T) {
	tbl := newTestTable(t, testHPACKConfig())
	if err := tbl.Remove(1); !errors.Is(err, impl.ErrIndexOutOfRange) {
		t.Fatalf("Remove on empty table error = %v, want ErrIndexOutOfRange", err)
	}
	mustInsert(t, tbl, "a", "1")
	mustInsert(t, tbl, "b", "2")
	for _, index := range []int{0, -1, 3} {
		if err := tbl.Remove(index); !errors.Is(err, impl.ErrIndexOutOfRange) {
			t.Fatalf("Remove(%d) error = %v, want ErrIndexOutOfRange", index, err)
		}
	}
	if _, ok := tbl.At(0); ok {
		t.Fatalf("At(0) found a field, want none")
	}
	if err := tbl.Remove(1); err != nil {
		t.Fatalf("Remove(1) failed: %v", err)
	}
	if f, ok := tbl.At(1); !ok || f.Name != "a" || f.Index != 1 {
		t.Fatalf("At(1) = %+v/%v, want field a after removal", f, ok)
	}
	if got := tbl.Stats().Removals; got != 1 {
		t.Fatalf("Stats().Removals = %d, want 1", got)
	}
}

func TestSearchReturnsMatchesNewestFirst(t *testing.T) {
	tbl := newTestTable(t, testHPACKConfig())
	mustInsert(t, tbl, "a", "1")
	mustInsert(t, tbl, "b", "2")
	mustInsert(t, tbl, "a", "3")
	matches := tbl.Search("a")
	if len(matches) != 2 || matches[0].Value != "3" || matches[1].Value != "1" {
		t.Fatalf("Search(a) = %+v, want values 3 then 1", matches)
	}
	if got := tbl.Search("missing"); len(got) != 0 {
		t.Fatalf("Search(missing) = %+v, want no matches", got)
	}
	if got := tbl.Stats().Searches; got != 2 {
		t.Fatalf("Stats().Searches = %d, want 2", got)
	}
	if got := tbl.FieldSize("aaaa", "1111"); got != 40 {
		t.Fatalf("FieldSize() = %d, want 40", got)
	}
}

func TestExactSizeBudgetAccepted(t *testing.T) {
	cfg := testHPACKConfig()
	cfg.MaxSize = 81
	tbl := newTestTable(t, cfg)
	mustInsert(t, tbl, "aaaa", "1111")
	mustInsert(t, tbl, "bbbb", "22222")
	if got := tbl.Size(); got != 81 {
		t.Fatalf("Size() = %d, want the exact budget of 81", got)
	}
	if got := tbl.Len(); got != 2 {
		t.Fatalf("Len() = %d, want 2", got)
	}
	if got := tbl.Stats().Evicted; got != 0 {
		t.Fatalf("Stats().Evicted = %d, want 0", got)
	}
	mustInsert(t, tbl, "cccc", "3333")
	if got := tbl.Size(); got > 81 {
		t.Fatalf("Size() = %d, want at most 81 after the next insert", got)
	}
	if got := tbl.Stats().Evicted; got != 1 {
		t.Fatalf("Stats().Evicted = %d, want 1", got)
	}
}

func TestEntryCapReleasedByRemoval(t *testing.T) {
	cfg := testHPACKConfig()
	cfg.MaxEntries = 2
	tbl := newTestTable(t, cfg)
	mustInsert(t, tbl, "a", "1")
	mustInsert(t, tbl, "b", "2")
	mustInsert(t, tbl, "c", "3")
	if got := tbl.Len(); got != 2 {
		t.Fatalf("Len() = %d, want 2", got)
	}
	if err := tbl.Remove(2); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}
	mustInsert(t, tbl, "d", "4")
	if got := tbl.Len(); got != 2 {
		t.Fatalf("Len() = %d, want the entry cap respected", got)
	}
	if idx, ok := tbl.Find("d", "4"); !ok || idx != 1 {
		t.Fatalf("Find(d, 4) = %d/%v, want the newest entry", idx, ok)
	}
}

func TestSnapshotRestoresFields(t *testing.T) {
	tbl := newTestTable(t, testHPACKConfig())
	mustInsert(t, tbl, "a", "1")
	mustInsert(t, tbl, "b", "2")
	mustInsert(t, tbl, "c", "3")
	data, err := tbl.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewHPACKTable(testHPACKConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.Len(); got != 3 {
		t.Fatalf("Len() = %d, want 3", got)
	}
	if f, ok := restored.At(1); !ok || f.Name != "c" || f.Index != 1 {
		t.Fatalf("At(1) = %+v/%v, want field c", f, ok)
	}
	if f, ok := restored.At(3); !ok || f.Name != "a" {
		t.Fatalf("At(3) = %+v/%v, want field a", f, ok)
	}
	if got := restored.Size(); got != 102 {
		t.Fatalf("Size() = %d, want 102", got)
	}
	if got := restored.Stats().Inserts; got != 3 {
		t.Fatalf("Stats().Inserts = %d, want 3", got)
	}
}

func TestConcurrentInsertDifferentNames(t *testing.T) {
	cfg := impl.HPACKConfig{MaxSize: 2000, MaxEntries: 16}
	tbl := newTestTable(t, cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = tbl.Insert(fmt.Sprintf("h-%02d", i), "v")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Insert %d failed: %v", i, err)
		}
	}
	if got := tbl.Len(); got != workers {
		t.Fatalf("Len() = %d, want %d", got, workers)
	}
	if got := tbl.Stats().Inserts; got != workers {
		t.Fatalf("Stats().Inserts = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		if _, ok := tbl.Find(fmt.Sprintf("h-%02d", i), "v"); !ok {
			t.Fatalf("field %d missing after concurrent inserts", i)
		}
	}
}
