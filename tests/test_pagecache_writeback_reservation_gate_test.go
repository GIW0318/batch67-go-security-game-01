package task

import (
	"errors"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-pagecache-writeback-01"
)

func page(file string, index uint64) impl.PageID {
	return impl.PageID{File: file, Index: index}
}

func baseConfig() impl.GateConfig {
	return impl.GateConfig{
		MaxReservations: impl.MaxReservationTable,
		MaxPages:        impl.MaxPageTable,
		MaxBatchPages:   impl.MaxBatchPages,
	}
}

func newGate(t *testing.T, cfg impl.GateConfig) *impl.PageWritebackReservationGate {
	t.Helper()
	g, err := impl.NewPageWritebackReservationGate(cfg)
	if err != nil {
		t.Fatalf("new gate: %v", err)
	}
	if g == nil {
		t.Fatal("new gate returned nil")
	}
	return g
}

func mustAdvance(t *testing.T, g *impl.PageWritebackReservationGate, now int64) {
	t.Helper()
	if err := g.Advance(now); err != nil {
		t.Fatalf("advance to %d: %v", now, err)
	}
}

func mustDirty(t *testing.T, g *impl.PageWritebackReservationGate, p impl.PageID, size int64) impl.PageRecord {
	t.Helper()
	rec, err := g.MarkDirty(p, size)
	if err != nil {
		t.Fatalf("mark dirty %v: %v", p, err)
	}
	return rec
}

func mustReserve(t *testing.T, g *impl.PageWritebackReservationGate, p impl.PageID, generation uint64) impl.Reservation {
	t.Helper()
	r, err := g.Reserve(p, generation)
	if err != nil {
		t.Fatalf("reserve %v generation %d: %v", p, generation, err)
	}
	return r
}

func mustRelease(t *testing.T, g *impl.PageWritebackReservationGate, r impl.Reservation) {
	t.Helper()
	if err := g.ReleaseReservation(r); err != nil {
		t.Fatalf("release reservation %d: %v", r.ID, err)
	}
}

func mustStartBatch(t *testing.T, g *impl.PageWritebackReservationGate, handles ...impl.Reservation) impl.WritebackBatch {
	t.Helper()
	b, err := g.StartBatch(handles)
	if err != nil {
		t.Fatalf("start batch: %v", err)
	}
	return b
}

func mustComplete(t *testing.T, g *impl.PageWritebackReservationGate, b impl.WritebackBatch, success bool) impl.BatchOutcome {
	t.Helper()
	out, err := g.CompleteBatch(b, success)
	if err != nil {
		t.Fatalf("complete batch %d success=%v: %v", b.ID, success, err)
	}
	return out
}

func mustSnapshot(t *testing.T, g *impl.PageWritebackReservationGate) impl.GateSnapshot {
	t.Helper()
	snap, err := g.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	return snap
}

func cloneSnapshot(s impl.GateSnapshot) impl.GateSnapshot {
	out := s
	out.Pages = append([]impl.PageRecord(nil), s.Pages...)
	out.Reservations = append([]impl.Reservation(nil), s.Reservations...)
	out.Batches = append([]impl.WritebackBatch(nil), s.Batches...)
	for i := range out.Batches {
		out.Batches[i].Pages = append([]impl.PageID(nil), s.Batches[i].Pages...)
		out.Batches[i].ReservationIDs = append([]uint64(nil), s.Batches[i].ReservationIDs...)
	}
	return out
}

// p99Of returns the 99th percentile of the sample after sorting it.
func p99Of(durations []time.Duration) time.Duration {
	sorted := append([]time.Duration(nil), durations...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	idx := (len(sorted)*99+99)/100 - 1
	if idx < 0 {
		idx = 0
	}
	return sorted[idx]
}

func runConcurrently(t *testing.T, n int, fn func(int)) {
	t.Helper()
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			fn(i)
		}(i)
	}
	close(start)
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("concurrent workload did not finish")
	}
}

// 1. Configuration: zero fields select the hard ceilings, fields above a
// ceiling or below zero are refused, and an in-range configuration is kept.
func TestConfigDefaultsAndHardCaps(t *testing.T) {
	g := newGate(t, impl.GateConfig{})
	cfg := g.Config()
	if cfg.MaxReservations != impl.MaxReservationTable {
		t.Fatalf("default reservations = %d, want %d", cfg.MaxReservations, impl.MaxReservationTable)
	}
	if cfg.MaxPages != impl.MaxPageTable {
		t.Fatalf("default pages = %d, want %d", cfg.MaxPages, impl.MaxPageTable)
	}
	if cfg.MaxBatchPages != impl.MaxBatchPages {
		t.Fatalf("default batch pages = %d, want %d", cfg.MaxBatchPages, impl.MaxBatchPages)
	}

	bad := []struct {
		name   string
		mutate func(*impl.GateConfig)
	}{
		{"reservations-above-ceiling", func(c *impl.GateConfig) { c.MaxReservations = impl.MaxReservationTable + 1 }},
		{"reservations-negative", func(c *impl.GateConfig) { c.MaxReservations = -1 }},
		{"pages-above-ceiling", func(c *impl.GateConfig) { c.MaxPages = impl.MaxPageTable + 1 }},
		{"pages-negative", func(c *impl.GateConfig) { c.MaxPages = -3 }},
		{"batch-pages-above-ceiling", func(c *impl.GateConfig) { c.MaxBatchPages = impl.MaxBatchPages + 1 }},
		{"batch-pages-negative", func(c *impl.GateConfig) { c.MaxBatchPages = -2 }},
	}
	for _, tc := range bad {
		c := baseConfig()
		tc.mutate(&c)
		gate, err := impl.NewPageWritebackReservationGate(c)
		if !errors.Is(err, impl.ErrBadConfig) {
			t.Fatalf("%s: err = %v, want ErrBadConfig", tc.name, err)
		}
		if gate != nil {
			t.Fatalf("%s: gate = %v, want nil", tc.name, gate)
		}
	}

	custom := impl.GateConfig{MaxReservations: 8, MaxPages: 16, MaxBatchPages: 4}
	g = newGate(t, custom)
	if got := g.Config(); got != custom {
		t.Fatalf("config = %+v, want %+v", got, custom)
	}
}

// 2. The first dirtying creates the page at generation one, records the dirty
// size and clock, and is visible through every lookup.
func TestMarkDirtyStartsPageAtGenerationOne(t *testing.T) {
	g := newGate(t, baseConfig())
	mustAdvance(t, g, 100)
	p := page("orders.db", 7)
	rec := mustDirty(t, g, p, 4096)
	if rec.Page != p {
		t.Fatalf("record page = %v, want %v", rec.Page, p)
	}
	if rec.State != impl.PageDirty {
		t.Fatalf("state = %v, want dirty", rec.State)
	}
	if rec.Generation != 1 {
		t.Fatalf("generation = %d, want 1", rec.Generation)
	}
	if rec.DirtyBytes != 4096 {
		t.Fatalf("dirty bytes = %d, want 4096", rec.DirtyBytes)
	}
	if rec.ReservationID != 0 {
		t.Fatalf("reservation id = %d, want 0", rec.ReservationID)
	}
	if rec.LastDirtyAt != 100 {
		t.Fatalf("last dirty at = %d, want 100", rec.LastDirtyAt)
	}
	got, ok := g.PageFor(p)
	if !ok || got != rec {
		t.Fatalf("page lookup = %+v/%v, want %+v/true", got, ok, rec)
	}
	stats := g.Stats()
	if stats.Pages != 1 || stats.DirtyPages != 1 {
		t.Fatalf("stats = %+v, want one dirty page", stats)
	}
	dirty := g.DirtyPages()
	if len(dirty) != 1 || dirty[0].Page != p {
		t.Fatalf("dirty pages = %+v, want the one page", dirty)
	}
}

// 3. Repeated dirtying advances the generation and refreshes size and clock,
// while malformed page identities and sizes are refused without side effects.
func TestMarkDirtyAdvancesGenerationAndRejectsBadInput(t *testing.T) {
	g := newGate(t, baseConfig())
	mustAdvance(t, g, 10)
	p := page("wal.db", 1)
	first := mustDirty(t, g, p, 100)
	if first.Generation != 1 {
		t.Fatalf("first generation = %d, want 1", first.Generation)
	}
	mustAdvance(t, g, 20)
	second := mustDirty(t, g, p, 200)
	if second.Generation != 2 {
		t.Fatalf("second generation = %d, want 2", second.Generation)
	}
	if second.DirtyBytes != 200 || second.LastDirtyAt != 20 {
		t.Fatalf("second record = %+v, want size 200 at 20", second)
	}
	if stats := g.Stats(); stats.Pages != 1 || stats.DirtyPages != 1 {
		t.Fatalf("stats = %+v, want one dirty page", stats)
	}

	if _, err := g.MarkDirty(page("   ", 1), 100); !errors.Is(err, impl.ErrBadPage) {
		t.Fatalf("blank file error = %v, want ErrBadPage", err)
	}
	if _, err := g.MarkDirty(p, 0); !errors.Is(err, impl.ErrBadSize) {
		t.Fatalf("zero size error = %v, want ErrBadSize", err)
	}
	if _, err := g.MarkDirty(p, -5); !errors.Is(err, impl.ErrBadSize) {
		t.Fatalf("negative size error = %v, want ErrBadSize", err)
	}
	if stats := g.Stats(); stats.Pages != 1 {
		t.Fatalf("pages = %d, want 1 after rejected writes", stats.Pages)
	}
	if got, ok := g.PageFor(p); !ok || got.Generation != 2 || got.DirtyBytes != 200 {
		t.Fatalf("page = %+v/%v, want generation 2 size 200", got, ok)
	}
}

// 4. The page table cap refuses new pages but never blocks a re-dirty of a
// page that is already tracked.
func TestPageTableCapRejectsNewPages(t *testing.T) {
	cfg := baseConfig()
	cfg.MaxPages = 2
	g := newGate(t, cfg)
	first := page("a.db", 1)
	second := page("a.db", 2)
	third := page("a.db", 3)
	mustDirty(t, g, first, 10)
	mustDirty(t, g, second, 10)
	if _, err := g.MarkDirty(third, 10); !errors.Is(err, impl.ErrPageLimit) {
		t.Fatalf("third page error = %v, want ErrPageLimit", err)
	}
	if stats := g.Stats(); stats.Pages != 2 {
		t.Fatalf("pages = %d, want 2", stats.Pages)
	}
	if _, ok := g.PageFor(third); ok {
		t.Fatal("rejected page must not be tracked")
	}
	rec := mustDirty(t, g, first, 20)
	if rec.Generation != 2 {
		t.Fatalf("generation = %d, want 2", rec.Generation)
	}
}

// 5. Reservation validation order and the resulting page state: a tracked
// dirty page at the current generation yields one held reservation.
func TestReserveRequiresDirtyPageAndCurrentGeneration(t *testing.T) {
	g := newGate(t, baseConfig())
	mustAdvance(t, g, 5)
	p := page("index.db", 3)
	if _, err := g.Reserve(p, 1); !errors.Is(err, impl.ErrPageNotFound) {
		t.Fatalf("unknown page error = %v, want ErrPageNotFound", err)
	}
	mustDirty(t, g, p, 512)
	if _, err := g.Reserve(p, 0); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("zero generation error = %v, want ErrStaleGeneration", err)
	}
	if _, err := g.Reserve(p, 2); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("future generation error = %v, want ErrStaleGeneration", err)
	}
	r, err := g.Reserve(p, 1)
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	if r.ID == 0 || r.Page != p || r.Generation != 1 || r.State != impl.ReservationHeld {
		t.Fatalf("reservation = %+v, want id, page, generation 1 held", r)
	}
	if r.Epoch != g.Epoch() {
		t.Fatalf("epoch = %d, want %d", r.Epoch, g.Epoch())
	}
	if r.ReservedAt != 5 {
		t.Fatalf("reserved at = %d, want 5", r.ReservedAt)
	}
	rec, ok := g.PageFor(p)
	if !ok || rec.State != impl.PageReserved || rec.ReservationID != r.ID {
		t.Fatalf("page = %+v/%v, want reserved by %d", rec, ok, r.ID)
	}
	used, capacity := g.Usage()
	if used != 1 || capacity != impl.MaxReservationTable {
		t.Fatalf("usage = %d/%d, want 1/%d", used, capacity, impl.MaxReservationTable)
	}
}

// 6. One page carries at most one live reservation; a second request is
// refused and the first record is untouched.
func TestReserveDuplicateRejected(t *testing.T) {
	g := newGate(t, baseConfig())
	p := page("index.db", 4)
	mustDirty(t, g, p, 512)
	first := mustReserve(t, g, p, 1)
	if _, err := g.Reserve(p, 1); !errors.Is(err, impl.ErrAlreadyReserved) {
		t.Fatalf("duplicate error = %v, want ErrAlreadyReserved", err)
	}
	if used, _ := g.Usage(); used != 1 {
		t.Fatalf("usage = %d, want 1", used)
	}
	stats := g.Stats()
	if stats.Reserved != 1 || stats.Reservations != 1 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want 1 reserved, 1 live, 1 rejected", stats)
	}
	if got, ok := g.ReservationFor(first.ID); !ok || got != first {
		t.Fatalf("reservation = %+v/%v, want %+v/true", got, ok, first)
	}
}

// 7. A reservation is released exactly once; the page stays dirty at the same
// generation and can be reserved again afterwards.
func TestReservationReleaseIsExactlyOnce(t *testing.T) {
	g := newGate(t, baseConfig())
	p := page("data.db", 9)
	mustDirty(t, g, p, 1024)
	r := mustReserve(t, g, p, 1)
	mustRelease(t, g, r)
	if used, _ := g.Usage(); used != 0 {
		t.Fatalf("usage = %d, want 0", used)
	}
	rec, ok := g.PageFor(p)
	if !ok || rec.State != impl.PageDirty || rec.Generation != 1 || rec.ReservationID != 0 {
		t.Fatalf("page = %+v/%v, want dirty generation 1 without reservation", rec, ok)
	}
	released, ok := g.ReservationFor(r.ID)
	if !ok || released.State != impl.ReservationReleased {
		t.Fatalf("reservation = %+v/%v, want released", released, ok)
	}
	if err := g.ReleaseReservation(r); !errors.Is(err, impl.ErrReservationState) {
		t.Fatalf("second release error = %v, want ErrReservationState", err)
	}
	unknown := r
	unknown.ID = 9999
	if err := g.ReleaseReservation(unknown); !errors.Is(err, impl.ErrReservationNotFound) {
		t.Fatalf("unknown release error = %v, want ErrReservationNotFound", err)
	}
	if _, err := g.StartBatch([]impl.Reservation{r}); !errors.Is(err, impl.ErrReservationState) {
		t.Fatalf("batch with released reservation error = %v, want ErrReservationState", err)
	}
	again := mustReserve(t, g, p, 1)
	if again.ID == r.ID {
		t.Fatalf("reservation id %d was reused", again.ID)
	}
	if used, _ := g.Usage(); used != 1 {
		t.Fatalf("usage = %d, want 1", used)
	}
	stats := g.Stats()
	if stats.Released != 1 || stats.Reclaimed != 0 {
		t.Fatalf("stats = %+v, want one explicit release and no reclaim", stats)
	}
}

// 8. Re-dirtying a page advances its generation, reclaims the held reservation
// for the old generation exactly once, and refuses the stale generation.
func TestMarkDirtyInvalidatesHeldReservation(t *testing.T) {
	g := newGate(t, baseConfig())
	mustAdvance(t, g, 1)
	p := page("data.db", 1)
	mustDirty(t, g, p, 100)
	r := mustReserve(t, g, p, 1)
	mustAdvance(t, g, 2)
	rec := mustDirty(t, g, p, 300)
	if rec.Generation != 2 || rec.State != impl.PageDirty || rec.ReservationID != 0 {
		t.Fatalf("page = %+v, want dirty generation 2 without reservation", rec)
	}
	old, ok := g.ReservationFor(r.ID)
	if !ok || old.State != impl.ReservationReleased {
		t.Fatalf("old reservation = %+v/%v, want released", old, ok)
	}
	if used, _ := g.Usage(); used != 0 {
		t.Fatalf("usage = %d, want 0", used)
	}
	if err := g.ReleaseReservation(r); !errors.Is(err, impl.ErrReservationState) {
		t.Fatalf("release reclaimed error = %v, want ErrReservationState", err)
	}
	if _, err := g.Reserve(p, 1); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("stale reserve error = %v, want ErrStaleGeneration", err)
	}
	if _, err := g.Reserve(p, 2); err != nil {
		t.Fatalf("current reserve: %v", err)
	}
	stats := g.Stats()
	if stats.Reclaimed != 1 || stats.DirtyPages != 1 {
		t.Fatalf("stats = %+v, want one reclaim and one dirty page", stats)
	}
}

// 9. Batch start validates every handle before moving anything: empty batches,
// unknown identifiers, duplicates, stale generations and released slots are
// refused with the state untouched.
func TestStartBatchValidatesReservationHandles(t *testing.T) {
	g := newGate(t, baseConfig())
	p1 := page("batch.db", 1)
	p2 := page("batch.db", 2)
	mustDirty(t, g, p1, 100)
	mustDirty(t, g, p2, 200)
	r1 := mustReserve(t, g, p1, 1)
	r2 := mustReserve(t, g, p2, 1)

	if _, err := g.StartBatch(nil); !errors.Is(err, impl.ErrBadBatch) {
		t.Fatalf("nil batch error = %v, want ErrBadBatch", err)
	}
	if _, err := g.StartBatch([]impl.Reservation{}); !errors.Is(err, impl.ErrBadBatch) {
		t.Fatalf("empty batch error = %v, want ErrBadBatch", err)
	}
	ghost := impl.Reservation{ID: 4242, Page: p1, Generation: 1, State: impl.ReservationHeld, Epoch: g.Epoch()}
	if _, err := g.StartBatch([]impl.Reservation{ghost}); !errors.Is(err, impl.ErrReservationNotFound) {
		t.Fatalf("ghost batch error = %v, want ErrReservationNotFound", err)
	}
	if _, err := g.StartBatch([]impl.Reservation{r1, r1}); !errors.Is(err, impl.ErrDuplicateReservation) {
		t.Fatalf("duplicate batch error = %v, want ErrDuplicateReservation", err)
	}
	stale := r1
	stale.Generation = 2
	if _, err := g.StartBatch([]impl.Reservation{stale}); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("stale generation batch error = %v, want ErrStaleGeneration", err)
	}
	mustRelease(t, g, r2)
	if _, err := g.StartBatch([]impl.Reservation{r2}); !errors.Is(err, impl.ErrReservationState) {
		t.Fatalf("released batch error = %v, want ErrReservationState", err)
	}
	if used, _ := g.Usage(); used != 1 {
		t.Fatalf("usage = %d, want 1", used)
	}
	if got, ok := g.ReservationFor(r1.ID); !ok || got.State != impl.ReservationHeld {
		t.Fatalf("reservation = %+v/%v, want held", got, ok)
	}
	if got, ok := g.PageFor(p1); !ok || got.State != impl.PageReserved {
		t.Fatalf("page = %+v/%v, want reserved", got, ok)
	}
	if got, ok := g.PageFor(p2); !ok || got.State != impl.PageDirty || got.ReservationID != 0 {
		t.Fatalf("page = %+v/%v, want dirty after release", got, ok)
	}
}

// 10. A started batch moves its reservations to writing and its pages to
// in-flight while keeping the live count unchanged.
func TestStartBatchMarksPagesWriting(t *testing.T) {
	g := newGate(t, baseConfig())
	mustAdvance(t, g, 50)
	p1 := page("batch.db", 1)
	p2 := page("batch.db", 2)
	mustDirty(t, g, p1, 100)
	mustDirty(t, g, p2, 200)
	r1 := mustReserve(t, g, p1, 1)
	r2 := mustReserve(t, g, p2, 1)
	b := mustStartBatch(t, g, r1, r2)
	if b.ID == 0 || b.State != impl.BatchOpen || b.Generation != 1 {
		t.Fatalf("batch = %+v, want open generation 1", b)
	}
	if b.Epoch != g.Epoch() || b.StartedAt != 50 {
		t.Fatalf("batch epoch/time = %d/%d, want %d/50", b.Epoch, b.StartedAt, g.Epoch())
	}
	if len(b.Pages) != 2 || b.Pages[0] != p1 || b.Pages[1] != p2 {
		t.Fatalf("batch pages = %+v, want [%v %v]", b.Pages, p1, p2)
	}
	if len(b.ReservationIDs) != 2 || b.ReservationIDs[0] != r1.ID || b.ReservationIDs[1] != r2.ID {
		t.Fatalf("batch reservations = %+v, want [%d %d]", b.ReservationIDs, r1.ID, r2.ID)
	}
	for _, id := range []uint64{r1.ID, r2.ID} {
		if got, ok := g.ReservationFor(id); !ok || got.State != impl.ReservationWriting {
			t.Fatalf("reservation %d = %+v/%v, want writing", id, got, ok)
		}
	}
	for _, p := range []impl.PageID{p1, p2} {
		if got, ok := g.PageFor(p); !ok || got.State != impl.PageWriting {
			t.Fatalf("page %v = %+v/%v, want writing", p, got, ok)
		}
	}
	stored, ok := g.BatchFor(b.ID)
	if !ok || stored.ID != b.ID || stored.State != impl.BatchOpen {
		t.Fatalf("batch lookup = %+v/%v, want open %d", stored, ok, b.ID)
	}
	if used, _ := g.Usage(); used != 2 {
		t.Fatalf("usage = %d, want 2", used)
	}
	if _, err := g.StartBatch([]impl.Reservation{r1}); !errors.Is(err, impl.ErrReservationState) {
		t.Fatalf("second start error = %v, want ErrReservationState", err)
	}
}

// 11. A successful batch cleans every member page exactly once, consumes its
// reservations, and a duplicate completion cannot clean or count again.
func TestCompleteBatchSuccessCleansEachPageOnce(t *testing.T) {
	g := newGate(t, baseConfig())
	p1 := page("done.db", 1)
	p2 := page("done.db", 2)
	mustDirty(t, g, p1, 100)
	mustDirty(t, g, p2, 200)
	r1 := mustReserve(t, g, p1, 1)
	r2 := mustReserve(t, g, p2, 1)
	b := mustStartBatch(t, g, r1, r2)

	out := mustComplete(t, g, b, true)
	if out.State != impl.BatchCompleted || out.Cleaned != 2 || out.Returned != 0 || out.Pages != 2 {
		t.Fatalf("outcome = %+v, want completed 2/2", out)
	}
	for _, p := range []impl.PageID{p1, p2} {
		rec, ok := g.PageFor(p)
		if !ok || rec.State != impl.PageClean || rec.Generation != 1 || rec.DirtyBytes != 0 || rec.ReservationID != 0 {
			t.Fatalf("page %v = %+v/%v, want clean generation 1", p, rec, ok)
		}
	}
	for _, id := range []uint64{r1.ID, r2.ID} {
		if got, ok := g.ReservationFor(id); !ok || got.State != impl.ReservationReleased {
			t.Fatalf("reservation %d = %+v/%v, want released", id, got, ok)
		}
	}
	if used, _ := g.Usage(); used != 0 {
		t.Fatalf("usage = %d, want 0", used)
	}
	stats := g.Stats()
	if stats.Completed != 1 || stats.CleanedPages != 2 || stats.Failed != 0 || stats.DirtyPages != 0 {
		t.Fatalf("stats = %+v, want one completion with two cleaned pages", stats)
	}
	if out, err := g.CompleteBatch(b, true); !errors.Is(err, impl.ErrBatchClosed) {
		t.Fatalf("duplicate completion error = %v, want ErrBatchClosed (outcome %+v)", err, out)
	}
	stats = g.Stats()
	if stats.Completed != 1 || stats.CleanedPages != 2 {
		t.Fatalf("stats after duplicate = %+v, want unchanged completion counts", stats)
	}
	if _, err := g.Reserve(p1, 1); !errors.Is(err, impl.ErrPageClean) {
		t.Fatalf("clean reserve error = %v, want ErrPageClean", err)
	}
	if stored, ok := g.BatchFor(b.ID); !ok || stored.State != impl.BatchCompleted {
		t.Fatalf("batch = %+v/%v, want completed", stored, ok)
	}
}

// 12. A failed batch returns every reservation as held, keeps pages dirty with
// their generation and dirty bytes, refuses duplicate completion, and can be
// retried to success.
func TestCompleteBatchFailureReturnsReservationsAndKeepsDirty(t *testing.T) {
	g := newGate(t, baseConfig())
	mustAdvance(t, g, 7)
	p1 := page("retry.db", 1)
	p2 := page("retry.db", 2)
	mustDirty(t, g, p1, 100)
	mustDirty(t, g, p2, 200)
	r1 := mustReserve(t, g, p1, 1)
	r2 := mustReserve(t, g, p2, 1)
	before1, _ := g.PageFor(p1)
	before2, _ := g.PageFor(p2)
	b := mustStartBatch(t, g, r1, r2)

	out := mustComplete(t, g, b, false)
	if out.State != impl.BatchFailed || out.Returned != 2 || out.Cleaned != 0 {
		t.Fatalf("outcome = %+v, want failed with two returned", out)
	}
	after1, _ := g.PageFor(p1)
	after2, _ := g.PageFor(p2)
	if after1 != before1 || after2 != before2 {
		t.Fatalf("pages changed on failure: %+v/%+v vs %+v/%+v", after1, after2, before1, before2)
	}
	for _, id := range []uint64{r1.ID, r2.ID} {
		got, ok := g.ReservationFor(id)
		if !ok || got.State != impl.ReservationHeld || got.Epoch != g.Epoch() {
			t.Fatalf("reservation %d = %+v/%v, want held", id, got, ok)
		}
	}
	if used, _ := g.Usage(); used != 2 {
		t.Fatalf("usage = %d, want 2", used)
	}
	stats := g.Stats()
	if stats.Failed != 1 || stats.CleanedPages != 0 || stats.DirtyPages != 2 {
		t.Fatalf("stats = %+v, want one failure and two dirty pages", stats)
	}
	if _, err := g.CompleteBatch(b, false); !errors.Is(err, impl.ErrBatchClosed) {
		t.Fatalf("duplicate failure error = %v, want ErrBatchClosed", err)
	}
	if stats := g.Stats(); stats.Failed != 1 {
		t.Fatalf("failed = %d, want 1 after duplicate", stats.Failed)
	}

	held1, _ := g.ReservationFor(r1.ID)
	held2, _ := g.ReservationFor(r2.ID)
	retry := mustStartBatch(t, g, held1, held2)
	retryOut := mustComplete(t, g, retry, true)
	if retryOut.Cleaned != 2 {
		t.Fatalf("retry cleaned = %d, want 2", retryOut.Cleaned)
	}
	if got, _ := g.PageFor(p1); got.State != impl.PageClean {
		t.Fatalf("page = %+v, want clean after retry", got)
	}
}

// 13. A page dirtied while its batch is in flight turns the batch stale; the
// late completion is refused, nothing is cleaned, and the reservations are
// reclaimed exactly once.
func TestLateCompletionAfterRedirtyRejected(t *testing.T) {
	g := newGate(t, baseConfig())
	p1 := page("late.db", 1)
	p2 := page("late.db", 2)
	mustDirty(t, g, p1, 100)
	mustDirty(t, g, p2, 200)
	r1 := mustReserve(t, g, p1, 1)
	r2 := mustReserve(t, g, p2, 1)
	b := mustStartBatch(t, g, r1, r2)

	mustAdvance(t, g, 3)
	mustDirty(t, g, p1, 400)

	if stored, ok := g.BatchFor(b.ID); !ok || stored.State != impl.BatchStale {
		t.Fatalf("batch = %+v/%v, want stale", stored, ok)
	}
	for _, id := range []uint64{r1.ID, r2.ID} {
		if got, ok := g.ReservationFor(id); !ok || got.State != impl.ReservationReleased {
			t.Fatalf("reservation %d = %+v/%v, want reclaimed", id, got, ok)
		}
	}
	if used, _ := g.Usage(); used != 0 {
		t.Fatalf("usage = %d, want 0", used)
	}
	got1, _ := g.PageFor(p1)
	got2, _ := g.PageFor(p2)
	if got1.State != impl.PageDirty || got1.Generation != 2 || got1.DirtyBytes != 400 || got1.ReservationID != 0 {
		t.Fatalf("p1 = %+v, want dirty generation 2 size 400", got1)
	}
	if got2.State != impl.PageDirty || got2.Generation != 1 || got2.ReservationID != 0 {
		t.Fatalf("p2 = %+v, want dirty generation 1 without reservation", got2)
	}
	out, err := g.CompleteBatch(b, true)
	if !errors.Is(err, impl.ErrBatchStale) {
		t.Fatalf("late completion error = %v, want ErrBatchStale (outcome %+v)", err, out)
	}
	if out != (impl.BatchOutcome{}) {
		t.Fatalf("outcome = %+v, want zero", out)
	}
	if _, err := g.CompleteBatch(b, true); !errors.Is(err, impl.ErrBatchStale) {
		t.Fatalf("second late completion error = %v, want ErrBatchStale", err)
	}
	stats := g.Stats()
	if stats.Completed != 0 || stats.CleanedPages != 0 || stats.LateRejected != 2 || stats.Reclaimed != 2 {
		t.Fatalf("stats = %+v, want no completion, two late rejections and two reclaims", stats)
	}
	if got, _ := g.PageFor(p1); got.State != impl.PageDirty || got.Generation != 2 {
		t.Fatalf("p1 after late completion = %+v, want unchanged", got)
	}
	if _, err := g.Reserve(p1, 2); err != nil {
		t.Fatalf("new generation reserve: %v", err)
	}
	if _, err := g.Reserve(p2, 1); err != nil {
		t.Fatalf("p2 reserve: %v", err)
	}
}

// 14. Two hundred and fifty-six writers racing for the same page generation
// produce exactly one reservation and two hundred and fifty-five conflicts.
func TestConcurrent256SamePageSingleWinner(t *testing.T) {
	g := newGate(t, baseConfig())
	p := page("hot.db", 42)
	mustDirty(t, g, p, 8192)
	type result struct {
		r   impl.Reservation
		err error
	}
	results := make(chan result, 256)
	runConcurrently(t, 256, func(int) {
		r, err := g.Reserve(p, 1)
		results <- result{r: r, err: err}
	})
	close(results)
	successes, conflicts, others := 0, 0, 0
	var winner impl.Reservation
	for res := range results {
		switch {
		case res.err == nil:
			successes++
			winner = res.r
		case errors.Is(res.err, impl.ErrAlreadyReserved):
			conflicts++
		default:
			others++
		}
	}
	if successes != 1 || conflicts != 255 || others != 0 {
		t.Fatalf("success/conflict/other = %d/%d/%d, want 1/255/0", successes, conflicts, others)
	}
	if winner.ID == 0 {
		t.Fatal("winner id is zero")
	}
	if used, _ := g.Usage(); used != 1 {
		t.Fatalf("usage = %d, want 1", used)
	}
	stats := g.Stats()
	if stats.Reserved != 1 || stats.Reservations != 1 || stats.Rejected != 255 {
		t.Fatalf("stats = %+v, want 1 reserved, 1 live, 255 rejected", stats)
	}
	if got, ok := g.ReservationFor(winner.ID); !ok || got.State != impl.ReservationHeld {
		t.Fatalf("winner = %+v/%v, want held", got, ok)
	}
}

// 15. The reservation table accepts exactly 4096 live slots, refuses the next
// reservation, and admits one more only after a slot is released.
func TestReservationTableCap4096(t *testing.T) {
	g := newGate(t, baseConfig())
	for i := 0; i < impl.MaxReservationTable; i++ {
		p := page("cap.db", uint64(i))
		mustDirty(t, g, p, 4096)
		mustReserve(t, g, p, 1)
	}
	used, capacity := g.Usage()
	if used != impl.MaxReservationTable || capacity != impl.MaxReservationTable {
		t.Fatalf("usage = %d/%d, want %d/%d", used, capacity, impl.MaxReservationTable, impl.MaxReservationTable)
	}
	extra := page("cap.db", uint64(impl.MaxReservationTable))
	mustDirty(t, g, extra, 4096)
	if _, err := g.Reserve(extra, 1); !errors.Is(err, impl.ErrReservationLimit) {
		t.Fatalf("over-cap error = %v, want ErrReservationLimit", err)
	}
	if used, _ := g.Usage(); used != impl.MaxReservationTable {
		t.Fatalf("usage = %d, want %d", used, impl.MaxReservationTable)
	}
	stats := g.Stats()
	if stats.Reserved != impl.MaxReservationTable || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want %d reserved and one rejection", stats, impl.MaxReservationTable)
	}
	first, ok := g.ReservationFor(1)
	if !ok {
		t.Fatal("first reservation missing")
	}
	mustRelease(t, g, first)
	if _, err := g.Reserve(extra, 1); err != nil {
		t.Fatalf("reserve after release: %v", err)
	}
	if used, _ := g.Usage(); used != impl.MaxReservationTable {
		t.Fatalf("usage = %d, want %d", used, impl.MaxReservationTable)
	}
}

// 16. A gate configured below the hard ceiling enforces its own smaller cap.
func TestConfiguredReservationCapBelowHardLimit(t *testing.T) {
	cfg := baseConfig()
	cfg.MaxReservations = 4
	g := newGate(t, cfg)
	for i := 0; i < 4; i++ {
		p := page("small.db", uint64(i))
		mustDirty(t, g, p, 10)
		mustReserve(t, g, p, 1)
	}
	if used, capacity := g.Usage(); used != 4 || capacity != 4 {
		t.Fatalf("usage = %d/%d, want 4/4", used, capacity)
	}
	extra := page("small.db", 4)
	mustDirty(t, g, extra, 10)
	if _, err := g.Reserve(extra, 1); !errors.Is(err, impl.ErrReservationLimit) {
		t.Fatalf("over-cap error = %v, want ErrReservationLimit", err)
	}
}

// 17. Unknown identifiers and an untouched gate report zero values: no pages,
// no reservations, no batches, zero counters and epoch zero.
func TestLookupsForUnknownIdentifiersReturnZero(t *testing.T) {
	g := newGate(t, baseConfig())
	if got, ok := g.PageFor(page("ghost.db", 0)); ok || got != (impl.PageRecord{}) {
		t.Fatalf("page lookup = %+v/%v, want zero/false", got, ok)
	}
	if got, ok := g.ReservationFor(1); ok || got != (impl.Reservation{}) {
		t.Fatalf("reservation lookup = %+v/%v, want zero/false", got, ok)
	}
	if got, ok := g.BatchFor(1); ok || got.ID != 0 || got.State != impl.BatchUnknown || len(got.Pages) != 0 || len(got.ReservationIDs) != 0 {
		t.Fatalf("batch lookup = %+v/%v, want zero/false", got, ok)
	}
	if used, capacity := g.Usage(); used != 0 || capacity != impl.MaxReservationTable {
		t.Fatalf("usage = %d/%d, want 0/%d", used, capacity, impl.MaxReservationTable)
	}
	if len(g.Pages()) != 0 || len(g.DirtyPages()) != 0 || len(g.Reservations()) != 0 || len(g.Batches()) != 0 {
		t.Fatal("an untouched gate must expose no records")
	}
	if got := g.Stats(); got != (impl.GateStats{}) {
		t.Fatalf("stats = %+v, want zero", got)
	}
	if g.Epoch() != 0 || g.Now() != 0 {
		t.Fatalf("epoch/now = %d/%d, want 0/0", g.Epoch(), g.Now())
	}
}

// 18. A snapshot round trip restores pages, reservations, batches and counters
// exactly, advances the epoch once and refuses the handles issued before it.
func TestSnapshotRoundTripPreservesPagesReservationsAndStats(t *testing.T) {
	g := newGate(t, baseConfig())
	mustAdvance(t, g, 50)
	p1 := page("snap.db", 1)
	p2 := page("snap.db", 2)
	p3 := page("snap.db", 3)
	mustDirty(t, g, p1, 100)
	mustDirty(t, g, p2, 200)
	mustDirty(t, g, p3, 300)
	r1 := mustReserve(t, g, p1, 1)
	_ = mustReserve(t, g, p2, 1)
	r3 := mustReserve(t, g, p3, 1)
	done := mustStartBatch(t, g, r3)
	mustComplete(t, g, done, true)

	before := mustSnapshot(t, g)
	mustAdvance(t, g, 90)
	mustDirty(t, g, p1, 999)
	mustDirty(t, g, page("snap.db", 4), 400)

	if err := g.Restore(before); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got, want := g.Epoch(), before.Epoch+1; got != want {
		t.Fatalf("epoch = %d, want %d", got, want)
	}
	after := mustSnapshot(t, g)
	if after.Epoch != before.Epoch+1 {
		t.Fatalf("snapshot epoch = %d, want %d", after.Epoch, before.Epoch+1)
	}
	if after.Now != before.Now {
		t.Fatalf("now = %d, want %d", after.Now, before.Now)
	}
	if !reflect.DeepEqual(after.Pages, before.Pages) {
		t.Fatalf("pages = %+v, want %+v", after.Pages, before.Pages)
	}
	if !reflect.DeepEqual(after.Stats, before.Stats) {
		t.Fatalf("stats = %+v, want %+v", after.Stats, before.Stats)
	}
	if len(after.Reservations) != len(before.Reservations) {
		t.Fatalf("reservations = %d, want %d", len(after.Reservations), len(before.Reservations))
	}
	for i := range before.Reservations {
		want := before.Reservations[i]
		got := after.Reservations[i]
		if got.Epoch != after.Epoch {
			t.Fatalf("reservation %d epoch = %d, want %d", got.ID, got.Epoch, after.Epoch)
		}
		want.Epoch = after.Epoch
		if got != want {
			t.Fatalf("reservation %d = %+v, want %+v", i, got, want)
		}
	}
	if used, _ := g.Usage(); used != 2 {
		t.Fatalf("usage = %d, want 2", used)
	}
	if err := g.ReleaseReservation(r1); !errors.Is(err, impl.ErrStaleHandle) {
		t.Fatalf("old handle error = %v, want ErrStaleHandle", err)
	}
	fresh, ok := g.ReservationFor(r1.ID)
	if !ok || fresh.Epoch != g.Epoch() || fresh.State != impl.ReservationHeld {
		t.Fatalf("fresh handle = %+v/%v, want held at the new epoch", fresh, ok)
	}
	mustRelease(t, g, fresh)
	if used, _ := g.Usage(); used != 1 {
		t.Fatalf("usage = %d, want 1", used)
	}
}

// 19. Malformed snapshots are rejected whole: pages, reservations, stats,
// clock and epoch stay exactly as they were.
func TestSnapshotCorruptionRollsBackAtomically(t *testing.T) {
	cfg := impl.GateConfig{MaxReservations: 8, MaxPages: 8, MaxBatchPages: 4}
	g := newGate(t, cfg)
	p1 := page("valid.db", 1)
	p2 := page("valid.db", 2)
	mustDirty(t, g, p1, 100)
	mustDirty(t, g, p2, 200)
	mustReserve(t, g, p1, 1)
	mustReserve(t, g, p2, 1)
	before := mustSnapshot(t, g)

	cases := []struct {
		name   string
		mutate func(*impl.GateSnapshot)
	}{
		{"version", func(s *impl.GateSnapshot) { s.Version = impl.SnapshotVersion + 1 }},
		{"config", func(s *impl.GateSnapshot) { s.Config.MaxReservations = s.Config.MaxReservations + 1 }},
		{"negative-now", func(s *impl.GateSnapshot) { s.Now = -1 }},
		{"duplicate-page", func(s *impl.GateSnapshot) { s.Pages = append(s.Pages, s.Pages[0]) }},
		{"blank-file", func(s *impl.GateSnapshot) { s.Pages[0].Page.File = "   " }},
		{"zero-generation", func(s *impl.GateSnapshot) { s.Pages[0].Generation = 0 }},
		{"bad-page-state", func(s *impl.GateSnapshot) { s.Pages[0].State = impl.PageState(99) }},
		{"dirty-without-bytes", func(s *impl.GateSnapshot) { s.Pages[0].DirtyBytes = 0 }},
		{"reservation-unknown-page", func(s *impl.GateSnapshot) { s.Reservations[0].Page = page("ghost.db", 1) }},
		{"reservation-wrong-generation", func(s *impl.GateSnapshot) { s.Reservations[0].Generation = 99 }},
		{"reservation-zero-id", func(s *impl.GateSnapshot) { s.Reservations[0].ID = 0 }},
		{"reservation-bad-state", func(s *impl.GateSnapshot) { s.Reservations[0].State = impl.ReservationState(99) }},
		{"next-id-behind", func(s *impl.GateSnapshot) { s.NextReservationID = 1 }},
		{"batch-unknown-reservation", func(s *impl.GateSnapshot) {
			s.Batches = append(s.Batches, impl.WritebackBatch{
				ID: 1, Pages: []impl.PageID{s.Pages[0].Page}, ReservationIDs: []uint64{999},
				Generation: s.Pages[0].Generation, Epoch: s.Epoch, State: impl.BatchOpen,
			})
			s.NextBatchID = 2
		}},
		{"batch-count-mismatch", func(s *impl.GateSnapshot) {
			s.Batches = append(s.Batches, impl.WritebackBatch{
				ID: 1, Pages: []impl.PageID{s.Pages[0].Page},
				ReservationIDs: []uint64{s.Reservations[0].ID, s.Reservations[1].ID},
				Generation:     s.Pages[0].Generation, Epoch: s.Epoch, State: impl.BatchOpen,
			})
			s.NextBatchID = 2
		}},
	}
	for _, tc := range cases {
		v := cloneSnapshot(before)
		tc.mutate(&v)
		if err := g.Restore(v); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("%s: err = %v, want ErrBadSnapshot", tc.name, err)
		}
		after := mustSnapshot(t, g)
		if !reflect.DeepEqual(after, before) {
			t.Fatalf("%s: state changed after rejected restore\n got: %+v\nwant: %+v", tc.name, after, before)
		}
	}
}

// 20. A restore fences every handle issued before it: old batch and
// reservation handles are stale even when their identifiers still exist.
func TestRestoreInvalidatesHandlesIssuedBeforeIt(t *testing.T) {
	g := newGate(t, baseConfig())
	mustAdvance(t, g, 10)
	keep := page("keep.db", 1)
	mustDirty(t, g, keep, 100)
	kept := mustReserve(t, g, keep, 1)
	snap := mustSnapshot(t, g)

	late := page("late.db", 2)
	mustDirty(t, g, late, 200)
	lateReservation := mustReserve(t, g, late, 1)
	lateBatch := mustStartBatch(t, g, lateReservation)

	if err := g.Restore(snap); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got, want := g.Epoch(), snap.Epoch+1; got != want {
		t.Fatalf("epoch = %d, want %d", got, want)
	}
	if out, err := g.CompleteBatch(lateBatch, true); !errors.Is(err, impl.ErrStaleHandle) {
		t.Fatalf("old batch error = %v, want ErrStaleHandle (outcome %+v)", err, out)
	}
	if err := g.ReleaseReservation(lateReservation); !errors.Is(err, impl.ErrStaleHandle) {
		t.Fatalf("old late reservation error = %v, want ErrStaleHandle", err)
	}
	if err := g.ReleaseReservation(kept); !errors.Is(err, impl.ErrStaleHandle) {
		t.Fatalf("old kept reservation error = %v, want ErrStaleHandle", err)
	}
	if _, ok := g.PageFor(late); ok {
		t.Fatal("page created after the snapshot must be gone")
	}
	fresh, ok := g.ReservationFor(kept.ID)
	if !ok || fresh.Epoch != g.Epoch() || fresh.State != impl.ReservationHeld {
		t.Fatalf("fresh handle = %+v/%v, want held at the new epoch", fresh, ok)
	}
	mustRelease(t, g, fresh)
	if stats := g.Stats(); stats.Completed != 0 {
		t.Fatalf("completed = %d, want 0", stats.Completed)
	}
}

// 21. Snapshots are deep copies in both directions: mutating the returned
// slices never changes the gate, and restoring an edited snapshot applies the
// edited values.
func TestSnapshotIsDeepCopy(t *testing.T) {
	g := newGate(t, baseConfig())
	p := page("copy.db", 1)
	mustDirty(t, g, p, 4096)
	r := mustReserve(t, g, p, 1)
	snap := mustSnapshot(t, g)
	if len(snap.Pages) != 1 || len(snap.Reservations) != 1 {
		t.Fatalf("snapshot = %+v, want one page and one reservation", snap)
	}

	snap.Pages[0].DirtyBytes = 777
	snap.Pages[0].Generation = 9
	snap.Reservations[0].ReservedAt = 12345
	snap.Reservations[0].State = impl.ReservationReleased

	gotPage, _ := g.PageFor(p)
	if gotPage.DirtyBytes != 4096 || gotPage.Generation != 1 {
		t.Fatalf("page changed through snapshot alias: %+v", gotPage)
	}
	gotReservation, _ := g.ReservationFor(r.ID)
	if gotReservation.ReservedAt != 0 || gotReservation.State != impl.ReservationHeld {
		t.Fatalf("reservation changed through snapshot alias: %+v", gotReservation)
	}

	snap.Pages[0].Generation = 1
	snap.Reservations[0].State = impl.ReservationHeld
	if err := g.Restore(snap); err != nil {
		t.Fatalf("restore edited snapshot: %v", err)
	}
	gotPage, _ = g.PageFor(p)
	if gotPage.DirtyBytes != 777 || gotPage.Generation != 1 {
		t.Fatalf("page = %+v, want restored size 777 generation 1", gotPage)
	}
	gotReservation, _ = g.ReservationFor(r.ID)
	if gotReservation.ReservedAt != 12345 || gotReservation.State != impl.ReservationHeld {
		t.Fatalf("reservation = %+v, want restored timestamp 12345 held", gotReservation)
	}
}

// 22. The logical clock only moves forward; an equal value is accepted, an
// earlier value is refused without changing the clock or later timestamps.
func TestAdvanceRejectsBackwardsClock(t *testing.T) {
	g := newGate(t, baseConfig())
	if g.Now() != 0 {
		t.Fatalf("initial now = %d, want 0", g.Now())
	}
	if err := g.Advance(100); err != nil {
		t.Fatalf("advance: %v", err)
	}
	if g.Now() != 100 {
		t.Fatalf("now = %d, want 100", g.Now())
	}
	p := page("clock.db", 1)
	mustDirty(t, g, p, 10)
	if got, _ := g.PageFor(p); got.LastDirtyAt != 100 {
		t.Fatalf("last dirty at = %d, want 100", got.LastDirtyAt)
	}
	if err := g.Advance(100); err != nil {
		t.Fatalf("equal advance: %v", err)
	}
	if err := g.Advance(99); !errors.Is(err, impl.ErrClockBackwards) {
		t.Fatalf("backwards advance error = %v, want ErrClockBackwards", err)
	}
	if g.Now() != 100 {
		t.Fatalf("now = %d, want 100 after rejected advance", g.Now())
	}
	mustAdvance(t, g, 200)
	mustDirty(t, g, p, 20)
	if got, _ := g.PageFor(p); got.LastDirtyAt != 200 {
		t.Fatalf("last dirty at = %d, want 200", got.LastDirtyAt)
	}
}

// 23. One batch may carry at most MaxBatchPages pages; an oversized batch is
// refused before any reservation leaves the held state.
func TestBatchPageCapRejectsOversizedBatch(t *testing.T) {
	cfg := baseConfig()
	cfg.MaxBatchPages = 2
	g := newGate(t, cfg)
	p1 := page("wide.db", 1)
	p2 := page("wide.db", 2)
	p3 := page("wide.db", 3)
	mustDirty(t, g, p1, 10)
	mustDirty(t, g, p2, 10)
	mustDirty(t, g, p3, 10)
	r1 := mustReserve(t, g, p1, 1)
	r2 := mustReserve(t, g, p2, 1)
	r3 := mustReserve(t, g, p3, 1)
	if _, err := g.StartBatch([]impl.Reservation{r1, r2, r3}); !errors.Is(err, impl.ErrBatchTooLarge) {
		t.Fatalf("wide batch error = %v, want ErrBatchTooLarge", err)
	}
	if used, _ := g.Usage(); used != 3 {
		t.Fatalf("usage = %d, want 3", used)
	}
	for _, id := range []uint64{r1.ID, r2.ID, r3.ID} {
		if got, ok := g.ReservationFor(id); !ok || got.State != impl.ReservationHeld {
			t.Fatalf("reservation %d = %+v/%v, want held", id, got, ok)
		}
	}
	b := mustStartBatch(t, g, r1, r2)
	if len(b.Pages) != 2 || len(b.ReservationIDs) != 2 {
		t.Fatalf("batch = %+v, want two members", b)
	}
}

// 24. A multi-page batch is all-or-nothing: re-dirtying one member leaves every
// page dirty, reclaims every reservation and cleans nothing.
func TestMultiPageBatchStaleIsAllOrNothing(t *testing.T) {
	g := newGate(t, baseConfig())
	p1 := page("all.db", 1)
	p2 := page("all.db", 2)
	p3 := page("all.db", 3)
	mustDirty(t, g, p1, 10)
	mustDirty(t, g, p2, 20)
	mustDirty(t, g, p3, 30)
	r1 := mustReserve(t, g, p1, 1)
	r2 := mustReserve(t, g, p2, 1)
	r3 := mustReserve(t, g, p3, 1)
	b := mustStartBatch(t, g, r1, r2, r3)
	mustAdvance(t, g, 5)
	mustDirty(t, g, p2, 200)

	for _, p := range []impl.PageID{p1, p2, p3} {
		rec, ok := g.PageFor(p)
		if !ok || rec.State != impl.PageDirty || rec.ReservationID != 0 {
			t.Fatalf("page %v = %+v/%v, want dirty without reservation", p, rec, ok)
		}
	}
	if got, _ := g.PageFor(p1); got.Generation != 1 || got.DirtyBytes != 10 {
		t.Fatalf("p1 = %+v, want untouched generation 1", got)
	}
	if got, _ := g.PageFor(p2); got.Generation != 2 || got.DirtyBytes != 200 {
		t.Fatalf("p2 = %+v, want generation 2 size 200", got)
	}
	if got, _ := g.PageFor(p3); got.Generation != 1 || got.DirtyBytes != 30 {
		t.Fatalf("p3 = %+v, want untouched generation 1", got)
	}
	if used, _ := g.Usage(); used != 0 {
		t.Fatalf("usage = %d, want 0", used)
	}
	if stats := g.Stats(); stats.Reclaimed != 3 || stats.CleanedPages != 0 || stats.DirtyPages != 3 {
		t.Fatalf("stats = %+v, want three reclaims, no cleaned page and three dirty pages", stats)
	}
	if out, err := g.CompleteBatch(b, true); !errors.Is(err, impl.ErrBatchStale) {
		t.Fatalf("late completion error = %v, want ErrBatchStale (outcome %+v)", err, out)
	}
	if stats := g.Stats(); stats.LateRejected != 1 || stats.Completed != 0 {
		t.Fatalf("stats = %+v, want one late rejection and no completion", stats)
	}
}

// 25. Counters move only on committed operations; every rejected call is
// visible in Rejected and its stale subset.
func TestStatsCountCommittedOperationsOnly(t *testing.T) {
	g := newGate(t, baseConfig())
	mustAdvance(t, g, 10)
	p1 := page("stats.db", 1)
	p2 := page("stats.db", 2)
	mustDirty(t, g, p1, 100)
	mustDirty(t, g, p2, 200)
	r1 := mustReserve(t, g, p1, 1)
	r2 := mustReserve(t, g, p2, 1)
	if _, err := g.Reserve(p1, 1); !errors.Is(err, impl.ErrAlreadyReserved) {
		t.Fatalf("duplicate error = %v, want ErrAlreadyReserved", err)
	}
	if _, err := g.Reserve(p1, 0); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("stale error = %v, want ErrStaleGeneration", err)
	}
	mustRelease(t, g, r2)
	b1 := mustStartBatch(t, g, r1)
	mustComplete(t, g, b1, false)
	if _, err := g.CompleteBatch(b1, false); !errors.Is(err, impl.ErrBatchClosed) {
		t.Fatalf("duplicate completion error = %v, want ErrBatchClosed", err)
	}
	held, _ := g.ReservationFor(r1.ID)
	b2 := mustStartBatch(t, g, held)
	mustComplete(t, g, b2, true)
	mustDirty(t, g, p1, 300)
	if _, err := g.Reserve(p1, 1); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("stale error = %v, want ErrStaleGeneration", err)
	}
	if _, err := g.Reserve(p1, 3); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("stale error = %v, want ErrStaleGeneration", err)
	}
	want := impl.GateStats{
		Pages:         2,
		DirtyPages:    2,
		Reservations:  0,
		Batches:       2,
		Reserved:      2,
		Released:      1,
		Reclaimed:     0,
		Completed:     1,
		Failed:        1,
		CleanedPages:  1,
		Rejected:      5,
		StaleRejected: 3,
		LateRejected:  0,
	}
	if got := g.Stats(); got != want {
		t.Fatalf("stats = %+v, want %+v", got, want)
	}
}

// 26. Page, dirty-page, reservation and batch listings have one deterministic
// order that snapshots follow.
func TestListingsHaveDeterministicOrder(t *testing.T) {
	g := newGate(t, baseConfig())
	pages := []impl.PageID{
		page("b.db", 2),
		page("a.db", 5),
		page("a.db", 1),
		page("b.db", 0),
	}
	reservations := make([]impl.Reservation, 0, len(pages))
	for _, p := range pages {
		mustDirty(t, g, p, 10)
		reservations = append(reservations, mustReserve(t, g, p, 1))
	}
	sorted := []impl.PageID{
		page("a.db", 1),
		page("a.db", 5),
		page("b.db", 0),
		page("b.db", 2),
	}
	gotPages := g.Pages()
	if len(gotPages) != len(sorted) {
		t.Fatalf("pages = %d, want %d", len(gotPages), len(sorted))
	}
	for i, want := range sorted {
		if gotPages[i].Page != want {
			t.Fatalf("page %d = %v, want %v", i, gotPages[i].Page, want)
		}
	}
	gotDirty := g.DirtyPages()
	for i, want := range sorted {
		if gotDirty[i].Page != want {
			t.Fatalf("dirty page %d = %v, want %v", i, gotDirty[i].Page, want)
		}
	}
	if !reflect.DeepEqual(gotDirty, gotPages) {
		t.Fatalf("dirty pages = %+v, want the same order as pages", gotDirty)
	}
	gotReservations := g.Reservations()
	if len(gotReservations) != len(reservations) {
		t.Fatalf("reservations = %d, want %d", len(gotReservations), len(reservations))
	}
	for i := 1; i < len(gotReservations); i++ {
		if gotReservations[i-1].ID >= gotReservations[i].ID {
			t.Fatalf("reservations are not sorted by id: %d then %d", gotReservations[i-1].ID, gotReservations[i].ID)
		}
	}
	if !reflect.DeepEqual(gotPages, g.Pages()) || !reflect.DeepEqual(gotReservations, g.Reservations()) {
		t.Fatal("repeated listings differ")
	}
	snap := mustSnapshot(t, g)
	if !reflect.DeepEqual(snap.Pages, gotPages) {
		t.Fatalf("snapshot pages = %+v, want %+v", snap.Pages, gotPages)
	}
	first := mustStartBatch(t, g, gotReservations[0], gotReservations[1])
	_ = mustStartBatch(t, g, gotReservations[2])
	gotBatches := g.Batches()
	if len(gotBatches) != 2 || gotBatches[0].ID != first.ID {
		t.Fatalf("batches = %+v, want ascending ids starting at %d", gotBatches, first.ID)
	}
	if gotBatches[0].ID >= gotBatches[1].ID {
		t.Fatalf("batches are not sorted by id: %d then %d", gotBatches[0].ID, gotBatches[1].ID)
	}
}

// 27. A page cleaned by a successful batch cannot be released again as a
// reservation, and the closed batch cannot be completed again.
func TestReleaseAfterBatchCompletionRejected(t *testing.T) {
	g := newGate(t, baseConfig())
	p := page("closed.db", 1)
	mustDirty(t, g, p, 64)
	r := mustReserve(t, g, p, 1)
	b := mustStartBatch(t, g, r)
	mustComplete(t, g, b, true)

	if err := g.ReleaseReservation(r); !errors.Is(err, impl.ErrReservationState) {
		t.Fatalf("release consumed error = %v, want ErrReservationState", err)
	}
	if out, err := g.CompleteBatch(b, true); !errors.Is(err, impl.ErrBatchClosed) {
		t.Fatalf("duplicate completion error = %v, want ErrBatchClosed (outcome %+v)", err, out)
	}
	stats := g.Stats()
	if stats.Released != 0 || stats.Completed != 1 || stats.CleanedPages != 1 {
		t.Fatalf("stats = %+v, want no release and one cleaned page", stats)
	}
	if used, _ := g.Usage(); used != 0 {
		t.Fatalf("usage = %d, want 0", used)
	}
	if got, _ := g.PageFor(p); got.State != impl.PageClean {
		t.Fatalf("page = %+v, want clean", got)
	}
}

// 28. A cleaned page can be dirtied again at a new generation, and only the
// new generation can be reserved; the consumed record stays released.
func TestCleanedPageReuseAdvancesGeneration(t *testing.T) {
	g := newGate(t, baseConfig())
	mustAdvance(t, g, 1)
	p := page("reuse.db", 1)
	mustDirty(t, g, p, 100)
	first := mustReserve(t, g, p, 1)
	b := mustStartBatch(t, g, first)
	mustComplete(t, g, b, true)
	old, ok := g.ReservationFor(first.ID)
	if !ok || old.State != impl.ReservationReleased {
		t.Fatalf("old reservation = %+v/%v, want released", old, ok)
	}

	mustAdvance(t, g, 2)
	rec := mustDirty(t, g, p, 200)
	if rec.Generation != 2 || rec.State != impl.PageDirty || rec.DirtyBytes != 200 {
		t.Fatalf("page = %+v, want dirty generation 2 size 200", rec)
	}
	if _, err := g.Reserve(p, 1); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("stale generation error = %v, want ErrStaleGeneration", err)
	}
	second := mustReserve(t, g, p, 2)
	if second.ID == first.ID {
		t.Fatalf("reservation id %d was reused", second.ID)
	}
	stats := g.Stats()
	if stats.Reclaimed != 0 || stats.Reserved != 2 || stats.Released != 0 || stats.Completed != 1 || stats.CleanedPages != 1 {
		t.Fatalf("stats = %+v, want 2 reserved, 1 completed, 1 cleaned, no reclaim", stats)
	}
}

// 29. Five hundred and twelve reserve-and-release cycles keep the reserve p99
// at or under five milliseconds.
func TestReserveReleaseP99UnderFiveMilliseconds(t *testing.T) {
	g := newGate(t, baseConfig())
	p := page("latency.db", 1)
	const cycles = 512
	durations := make([]time.Duration, 0, cycles)
	for i := 0; i < cycles; i++ {
		generation := uint64(i + 1)
		mustDirty(t, g, p, 4096)
		start := time.Now()
		r, err := g.Reserve(p, generation)
		durations = append(durations, time.Since(start))
		if err != nil {
			t.Fatalf("reserve cycle %d: %v", i, err)
		}
		if err := g.ReleaseReservation(r); err != nil {
			t.Fatalf("release cycle %d: %v", i, err)
		}
	}
	if p99 := p99Of(durations); p99 > 5*time.Millisecond {
		t.Fatalf("p99 = %v, want <= 5ms", p99)
	}
	if used, _ := g.Usage(); used != 0 {
		t.Fatalf("usage = %d, want 0", used)
	}
}

// 30. The latency path may not relax reservations or generations: 256
// interleaved stale and duplicate requests all fail while staying under the
// five millisecond p99, and the one held reservation survives untouched.
func TestLatencyFastPathStillEnforcesReservationAndGeneration(t *testing.T) {
	g := newGate(t, baseConfig())
	p := page("guard.db", 1)
	mustDirty(t, g, p, 4096)
	mustDirty(t, g, p, 8192)
	held := mustReserve(t, g, p, 2)
	const rounds = 256
	durations := make([]time.Duration, 0, rounds)
	stale, duplicate := 0, 0
	for i := 0; i < rounds; i++ {
		start := time.Now()
		var err error
		if i%2 == 0 {
			_, err = g.Reserve(p, 1)
			if errors.Is(err, impl.ErrStaleGeneration) {
				stale++
			}
		} else {
			_, err = g.Reserve(p, 2)
			if errors.Is(err, impl.ErrAlreadyReserved) {
				duplicate++
			}
		}
		durations = append(durations, time.Since(start))
		if err == nil {
			t.Fatalf("round %d: relaxed path admitted a reservation", i)
		}
	}
	if stale != rounds/2 || duplicate != rounds/2 {
		t.Fatalf("stale/duplicate = %d/%d, want %d/%d", stale, duplicate, rounds/2, rounds/2)
	}
	if used, _ := g.Usage(); used != 1 {
		t.Fatalf("usage = %d, want 1", used)
	}
	rec, ok := g.PageFor(p)
	if !ok || rec.State != impl.PageReserved || rec.Generation != 2 || rec.ReservationID != held.ID {
		t.Fatalf("page = %+v/%v, want reserved generation 2 by %d", rec, ok, held.ID)
	}
	stats := g.Stats()
	if stats.Reserved != 1 || stats.StaleRejected != uint64(rounds/2) || stats.Rejected != uint64(rounds) {
		t.Fatalf("stats = %+v, want 1 reserved, %d stale, %d rejected", stats, rounds/2, rounds)
	}
	if p99 := p99Of(durations); p99 > 5*time.Millisecond {
		t.Fatalf("p99 = %v, want <= 5ms", p99)
	}
	mustRelease(t, g, held)
	if used, _ := g.Usage(); used != 0 {
		t.Fatalf("usage = %d, want 0", used)
	}
}
