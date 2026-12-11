package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-batch-compress-budget"
)

func testCompressConfig() impl.CompressConfig {
	return impl.CompressConfig{
		MaxBatches:          4,
		MaxSegmentsPerBatch: 6,
		MaxSegmentBytes:     2000,
		ByteBudget:          5000,
		Permille:            500,
	}
}

func newTestCompressor(t *testing.T, cfg impl.CompressConfig) *impl.BatchCompressor {
	t.Helper()
	return impl.NewBatchCompressor(cfg)
}

func mustCreateBatch(t *testing.T, c *impl.BatchCompressor, id string) impl.Batch {
	t.Helper()
	b, err := c.CreateBatch(id)
	if err != nil {
		t.Fatalf("CreateBatch(%q) failed: %v", id, err)
	}
	return b
}

func mustAddSegment(t *testing.T, c *impl.BatchCompressor, id string, size int64) impl.Batch {
	t.Helper()
	b, err := c.AddSegment(id, size)
	if err != nil {
		t.Fatalf("AddSegment(%q, %d) failed: %v", id, size, err)
	}
	return b
}

func TestNewCompressorStartsEmpty(t *testing.T) {
	c := newTestCompressor(t, testCompressConfig())
	if got := c.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := c.BudgetUsed(); got != 0 {
		t.Fatalf("BudgetUsed() = %d, want 0", got)
	}
	if got := c.BudgetRemaining(); got != 5000 {
		t.Fatalf("BudgetRemaining() = %d, want 5000", got)
	}
	b := mustCreateBatch(t, c, "b1")
	if b.ID != "b1" || b.State != impl.BatchOpen || b.Generation != 1 || b.Segments != 0 {
		t.Fatalf("batch = %+v, want an open first-generation batch", b)
	}
	if got := c.Permille(); got != 500 {
		t.Fatalf("Permille() = %d, want 500", got)
	}
}

func TestConfigureReplacesCompressorLimits(t *testing.T) {
	c := newTestCompressor(t, testCompressConfig())
	cfg := impl.CompressConfig{
		MaxBatches:          8,
		MaxSegmentsPerBatch: 10,
		MaxSegmentBytes:     4000,
		ByteBudget:          20000,
		Permille:            750,
	}
	if err := c.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := c.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		mustCreateBatch(t, c, fmt.Sprintf("b-%d", i))
	}
	if got := c.Usage(); got != 6 {
		t.Fatalf("Usage() = %d, want 6", got)
	}
	if got := c.Permille(); got != 750 {
		t.Fatalf("Permille() = %d, want 750", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	c := newTestCompressor(t, testCompressConfig())
	cases := []impl.CompressConfig{
		{MaxBatches: 0, MaxSegmentsPerBatch: 6, MaxSegmentBytes: 2000, ByteBudget: 5000, Permille: 500},
		{MaxBatches: 4, MaxSegmentsPerBatch: 0, MaxSegmentBytes: 2000, ByteBudget: 5000, Permille: 500},
		{MaxBatches: 4, MaxSegmentsPerBatch: 6, MaxSegmentBytes: 0, ByteBudget: 5000, Permille: 500},
		{MaxBatches: 4, MaxSegmentsPerBatch: 6, MaxSegmentBytes: 2000, ByteBudget: 0, Permille: 500},
		{MaxBatches: 4, MaxSegmentsPerBatch: 6, MaxSegmentBytes: 2000, ByteBudget: 5000, Permille: 1001},
	}
	for i, cfg := range cases {
		if err := c.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := c.Config(); got != testCompressConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestCreateBatchRecordsOpenBatch(t *testing.T) {
	c := newTestCompressor(t, testCompressConfig())
	b := mustCreateBatch(t, c, "b1")
	if b.ID != "b1" || b.State != impl.BatchOpen || b.Segments != 0 || b.RawBytes != 0 || b.StoredBytes != 0 {
		t.Fatalf("batch = %+v, want an empty open batch", b)
	}
	stored, ok := c.BatchOf("b1")
	if !ok || stored.State != impl.BatchOpen {
		t.Fatalf("stored batch = %+v/%v, want the open batch", stored, ok)
	}
	stats := c.Stats()
	if stats.Batches != 1 || stats.Open != 1 || stats.Sealed != 0 {
		t.Fatalf("stats = %+v, want one open batch", stats)
	}
	if got := c.OpenCount(); got != 1 {
		t.Fatalf("OpenCount() = %d, want 1", got)
	}
}

func TestAddSegmentAccruesRawBytes(t *testing.T) {
	c := newTestCompressor(t, testCompressConfig())
	mustCreateBatch(t, c, "b1")
	mustAddSegment(t, c, "b1", 300)
	mustAddSegment(t, c, "b1", 600)
	b := mustAddSegment(t, c, "b1", 100)
	if b.Segments != 3 || b.RawBytes != 1000 || b.StoredBytes != 0 {
		t.Fatalf("batch = %+v, want three segments and 1000 raw bytes", b)
	}
	if got := c.SegmentCount("b1"); got != 3 {
		t.Fatalf("SegmentCount() = %d, want 3", got)
	}
	if got := c.RawBytesOf("b1"); got != 1000 {
		t.Fatalf("RawBytesOf() = %d, want 1000", got)
	}
	stats := c.Stats()
	if stats.Segments != 3 || stats.RawBytes != 1000 || stats.StoredBytes != 0 {
		t.Fatalf("stats = %+v, want three raw segments and no stored bytes", stats)
	}
}

func TestSealBatchChargesStoredBudget(t *testing.T) {
	c := newTestCompressor(t, testCompressConfig())
	mustCreateBatch(t, c, "b1")
	mustAddSegment(t, c, "b1", 400)
	mustAddSegment(t, c, "b1", 500)
	sealed, err := c.SealBatch("b1")
	if err != nil {
		t.Fatalf("SealBatch failed: %v", err)
	}
	if sealed.State != impl.BatchSealed || sealed.RawBytes != 900 || sealed.StoredBytes != 450 {
		t.Fatalf("batch = %+v, want a sealed batch storing 450 bytes", sealed)
	}
	if got := c.BudgetUsed(); got != 450 {
		t.Fatalf("BudgetUsed() = %d, want 450", got)
	}
	if got := c.BudgetRemaining(); got != 4550 {
		t.Fatalf("BudgetRemaining() = %d, want 4550", got)
	}
	if got := c.StoredBytesOf("b1"); got != 450 {
		t.Fatalf("StoredBytesOf() = %d, want 450", got)
	}
	stats := c.Stats()
	if stats.Sealed != 1 || stats.Open != 0 || stats.StoredBytes != 450 {
		t.Fatalf("stats = %+v, want one sealed batch holding 450", stats)
	}
}

func TestReclaimReleasesStoredBytes(t *testing.T) {
	c := newTestCompressor(t, testCompressConfig())
	mustCreateBatch(t, c, "b1")
	mustAddSegment(t, c, "b1", 900)
	if _, err := c.SealBatch("b1"); err != nil {
		t.Fatalf("SealBatch failed: %v", err)
	}
	dropped, err := c.Reclaim("b1")
	if err != nil {
		t.Fatalf("Reclaim failed: %v", err)
	}
	if dropped.State != impl.BatchDropped || dropped.StoredBytes != 450 {
		t.Fatalf("batch = %+v, want the dropped batch", dropped)
	}
	if got := c.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := c.BudgetUsed(); got != 0 {
		t.Fatalf("BudgetUsed() = %d, want 0", got)
	}
	stats := c.Stats()
	if stats.Dropped != 1 || stats.Batches != 0 || stats.StoredBytes != 0 {
		t.Fatalf("stats = %+v, want one dropped batch and an empty budget", stats)
	}
}

func TestCreateRejectsDuplicateBatchID(t *testing.T) {
	c := newTestCompressor(t, testCompressConfig())
	mustCreateBatch(t, c, "b1")
	if _, err := c.CreateBatch("b1"); !errors.Is(err, impl.ErrDuplicateBatch) {
		t.Fatalf("duplicate batch error = %v, want ErrDuplicateBatch", err)
	}
	if got := c.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want the original batch only", got)
	}
	if got := c.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
}

func TestAddSegmentRejectsSealedBatch(t *testing.T) {
	c := newTestCompressor(t, testCompressConfig())
	mustCreateBatch(t, c, "b1")
	mustAddSegment(t, c, "b1", 100)
	if _, err := c.SealBatch("b1"); err != nil {
		t.Fatalf("SealBatch failed: %v", err)
	}
	if _, err := c.AddSegment("b1", 100); !errors.Is(err, impl.ErrBatchSealed) {
		t.Fatalf("AddSegment on sealed batch error = %v, want ErrBatchSealed", err)
	}
	if b, ok := c.BatchOf("b1"); !ok || b.Segments != 1 || b.RawBytes != 100 {
		t.Fatalf("batch = %+v/%v, want the sealed batch untouched", b, ok)
	}
}

func TestAddSegmentRejectsBadSize(t *testing.T) {
	c := newTestCompressor(t, testCompressConfig())
	mustCreateBatch(t, c, "b1")
	for _, size := range []int64{0, -5, 2001} {
		if _, err := c.AddSegment("b1", size); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("size %d error = %v, want ErrInvalidArgument", size, err)
		}
	}
	if b, ok := c.BatchOf("b1"); !ok || b.Segments != 0 || b.RawBytes != 0 {
		t.Fatalf("batch = %+v/%v, want no segments after rejected adds", b, ok)
	}
}

func TestSealRejectsEmptyBatch(t *testing.T) {
	c := newTestCompressor(t, testCompressConfig())
	mustCreateBatch(t, c, "b1")
	if _, err := c.SealBatch("b1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("seal empty batch error = %v, want ErrInvalidArgument", err)
	}
	if b, ok := c.BatchOf("b1"); !ok || b.State != impl.BatchOpen {
		t.Fatalf("batch = %+v/%v, want the batch still open", b, ok)
	}
	if got := c.BudgetUsed(); got != 0 {
		t.Fatalf("BudgetUsed() = %d, want 0", got)
	}
}

func TestBatchCapEnforcedAndReused(t *testing.T) {
	cfg := testCompressConfig()
	cfg.MaxBatches = 2
	c := newTestCompressor(t, cfg)
	mustCreateBatch(t, c, "b1")
	mustCreateBatch(t, c, "b2")
	if _, err := c.CreateBatch("b3"); !errors.Is(err, impl.ErrBatchFull) {
		t.Fatalf("create over cap error = %v, want ErrBatchFull", err)
	}
	mustAddSegment(t, c, "b1", 200)
	if _, err := c.SealBatch("b1"); err != nil {
		t.Fatalf("SealBatch failed: %v", err)
	}
	if _, err := c.Reclaim("b1"); err != nil {
		t.Fatalf("Reclaim failed: %v", err)
	}
	mustCreateBatch(t, c, "b3")
	if got := c.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want 2 after capacity was reused", got)
	}
}

func TestByteBudgetEnforced(t *testing.T) {
	cfg := testCompressConfig()
	cfg.ByteBudget = 1000
	c := newTestCompressor(t, cfg)
	mustCreateBatch(t, c, "b1")
	mustAddSegment(t, c, "b1", 1200)
	if _, err := c.SealBatch("b1"); err != nil {
		t.Fatalf("SealBatch failed: %v", err)
	}
	mustCreateBatch(t, c, "b2")
	mustAddSegment(t, c, "b2", 1200)
	if _, err := c.SealBatch("b2"); !errors.Is(err, impl.ErrByteBudget) {
		t.Fatalf("seal over budget error = %v, want ErrByteBudget", err)
	}
	if b, ok := c.BatchOf("b2"); !ok || b.State != impl.BatchOpen || b.StoredBytes != 0 {
		t.Fatalf("batch = %+v/%v, want b2 still open and uncharged", b, ok)
	}
	if got := c.BudgetUsed(); got != 600 {
		t.Fatalf("BudgetUsed() = %d, want 600", got)
	}
	if got := c.BudgetRemaining(); got != 400 {
		t.Fatalf("BudgetRemaining() = %d, want 400", got)
	}
}

func TestSnapshotRestoresBatchesAndBudget(t *testing.T) {
	c := newTestCompressor(t, testCompressConfig())
	mustCreateBatch(t, c, "sealed")
	mustAddSegment(t, c, "sealed", 900)
	if _, err := c.SealBatch("sealed"); err != nil {
		t.Fatalf("SealBatch failed: %v", err)
	}
	mustCreateBatch(t, c, "open")
	mustAddSegment(t, c, "open", 300)
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewBatchCompressor(testCompressConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	sealed, ok := restored.BatchOf("sealed")
	if !ok || sealed.State != impl.BatchSealed || sealed.RawBytes != 900 || sealed.StoredBytes != 450 {
		t.Fatalf("restored batch = %+v/%v, want the sealed 450-byte batch", sealed, ok)
	}
	open, ok := restored.BatchOf("open")
	if !ok || open.State != impl.BatchOpen || open.Segments != 1 || open.RawBytes != 300 {
		t.Fatalf("restored batch = %+v/%v, want the open batch with one segment", open, ok)
	}
	if got := restored.BudgetUsed(); got != 450 {
		t.Fatalf("BudgetUsed() = %d, want 450", got)
	}
	if got := restored.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want 2", got)
	}
	if got := restored.Stats().Segments; got != 2 {
		t.Fatalf("Stats().Segments = %d, want 2", got)
	}
}

func TestConcurrentAddSegmentsDifferentBatches(t *testing.T) {
	cfg := testCompressConfig()
	cfg.MaxBatches = 16
	cfg.MaxSegmentsPerBatch = 32
	c := newTestCompressor(t, cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		mustCreateBatch(t, c, fmt.Sprintf("con-%02d", i))
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("con-%02d", i)
			if _, err := c.AddSegment(id, 100); err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = c.AddSegment(id, 200)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("batch %d add failed: %v", i, err)
		}
	}
	if got := c.Usage(); got != workers {
		t.Fatalf("Usage() = %d, want %d", got, workers)
	}
	stats := c.Stats()
	if stats.Segments != workers*2 || stats.RawBytes != int64(workers*300) {
		t.Fatalf("stats = %+v, want %d segments and %d raw bytes", stats, workers*2, workers*300)
	}
	for i := 0; i < workers; i++ {
		if got := c.SegmentCount(fmt.Sprintf("con-%02d", i)); got != 2 {
			t.Fatalf("batch %d segments = %d, want 2", i, got)
		}
	}
}
