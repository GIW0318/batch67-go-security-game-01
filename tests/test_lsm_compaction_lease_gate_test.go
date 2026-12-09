package task

import (
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-lsm-compaction-lease-01"
)

func keyOf(n uint64) []byte {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], n)
	return buf[:]
}

func keyRange(lo, hi uint64) impl.KeyRange {
	return impl.KeyRange{Start: keyOf(lo), End: keyOf(hi)}
}

func sst(id string, generation uint64, level int, lo, hi uint64) impl.SSTable {
	return impl.SSTable{
		ID:         id,
		Generation: generation,
		Level:      level,
		Smallest:   keyOf(lo),
		Largest:    keyOf(hi),
	}
}

func refOf(id string, generation uint64) impl.SSTableRef {
	return impl.SSTableRef{ID: id, Generation: generation}
}

func testConfig(maxLeases, maxInputs int) impl.GateConfig {
	return impl.GateConfig{MaxLeases: maxLeases, MaxInputsPerCompaction: maxInputs}
}

func newGate(t *testing.T, cfg impl.GateConfig) *impl.CompactionLeaseGate {
	t.Helper()
	gate, err := impl.NewCompactionLeaseGate(cfg)
	if err != nil {
		t.Fatalf("NewCompactionLeaseGate(%+v) failed: %v", cfg, err)
	}
	if gate == nil {
		t.Fatalf("NewCompactionLeaseGate(%+v) returned nil without an error", cfg)
	}
	return gate
}

func mustRegister(t *testing.T, gate *impl.CompactionLeaseGate, table impl.SSTable) {
	t.Helper()
	if err := gate.RegisterSSTable(table); err != nil {
		t.Fatalf("RegisterSSTable(%+v) failed: %v", table, err)
	}
}

func mustAcquire(t *testing.T, gate *impl.CompactionLeaseGate, req impl.CompactionRequest) impl.CompactionLease {
	t.Helper()
	lease, err := gate.AcquireCompaction(req)
	if err != nil {
		t.Fatalf("AcquireCompaction(%+v) failed: %v", req, err)
	}
	if lease.ID == 0 {
		t.Fatalf("AcquireCompaction(%+v) returned a zero lease ID", req)
	}
	return lease
}

func mustFlush(t *testing.T, gate *impl.CompactionLeaseGate, table impl.SSTable) uint64 {
	t.Helper()
	seq, err := gate.Flush(table)
	if err != nil {
		t.Fatalf("Flush(%+v) failed: %v", table, err)
	}
	return seq
}

func p99Of(samples []time.Duration) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	sorted := append([]time.Duration(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	index := len(sorted) * 99 / 100
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return sorted[index]
}

// TestConfigDefaultsAndLimits covers constructor normalization only: zero
// fields select the documented defaults and the hard ceilings are accepted
// unchanged. It is independent of the registry and the lease table.
func TestConfigDefaultsAndLimits(t *testing.T) {
	gate := newGate(t, impl.GateConfig{})
	cfg := gate.Config()
	if cfg.MaxLeases != impl.DefaultMaxLeases {
		t.Fatalf("default MaxLeases = %d, want %d", cfg.MaxLeases, impl.DefaultMaxLeases)
	}
	if cfg.MaxInputsPerCompaction != impl.DefaultMaxInputsPerCompaction {
		t.Fatalf("default MaxInputsPerCompaction = %d, want %d", cfg.MaxInputsPerCompaction, impl.DefaultMaxInputsPerCompaction)
	}

	maxed := newGate(t, testConfig(impl.MaxLeaseTableCap, impl.MaxInputsPerCompaction))
	if got := maxed.Config(); got.MaxLeases != impl.MaxLeaseTableCap || got.MaxInputsPerCompaction != impl.MaxInputsPerCompaction {
		t.Fatalf("max config = %+v, want the hard ceilings", got)
	}

	one := newGate(t, testConfig(1, 1))
	if got := one.Config(); got.MaxLeases != 1 || got.MaxInputsPerCompaction != 1 {
		t.Fatalf("minimal config = %+v, want 1/1", got)
	}
}

// TestConfigRejectsInvalidBounds covers negative and above-ceiling limits on
// both configuration fields. No gate may be built for any of them.
func TestConfigRejectsInvalidBounds(t *testing.T) {
	cases := []impl.GateConfig{
		{MaxLeases: -1},
		{MaxLeases: impl.MaxLeaseTableCap + 1},
		{MaxInputsPerCompaction: -1},
		{MaxInputsPerCompaction: impl.MaxInputsPerCompaction + 1},
	}
	for _, cfg := range cases {
		if _, err := impl.NewCompactionLeaseGate(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("NewCompactionLeaseGate(%+v) error = %v, want %v", cfg, err, impl.ErrInvalidConfig)
		}
	}
}

// TestRegisterSSTableValidatesFields covers every descriptor guard: empty ID,
// zero generation, out-of-range level, missing key endpoints and an empty
// table interval.
func TestRegisterSSTableValidatesFields(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	cases := []impl.SSTable{
		sst("", 1, 0, 1, 2),
		sst("a", 0, 0, 1, 2),
		sst("a", 1, -1, 1, 2),
		sst("a", 1, impl.MaxLevel+1, 1, 2),
		{ID: "a", Generation: 1, Level: 0, Smallest: nil, Largest: keyOf(2)},
		{ID: "a", Generation: 1, Level: 0, Smallest: keyOf(1), Largest: nil},
		sst("a", 1, 0, 2, 2),
		sst("a", 1, 0, 3, 2),
	}
	for _, table := range cases {
		if err := gate.RegisterSSTable(table); !errors.Is(err, impl.ErrInvalidSSTable) {
			t.Fatalf("RegisterSSTable(%+v) error = %v, want %v", table, err, impl.ErrInvalidSSTable)
		}
	}
	if got := len(gate.SSTables()); got != 0 {
		t.Fatalf("SSTables() length = %d, want 0 after rejected registrations", got)
	}
	if got := gate.Stats().SSTablesRegistered; got != 0 {
		t.Fatalf("SSTablesRegistered = %d, want 0", got)
	}
}

// TestRegisterSSTableGenerationRules covers duplicate, stale and forward
// generation transitions on one identifier.
func TestRegisterSSTableGenerationRules(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 2, 0, 1, 2))

	if err := gate.RegisterSSTable(sst("a", 2, 0, 1, 2)); !errors.Is(err, impl.ErrDuplicateSSTable) {
		t.Fatalf("same-generation registration error = %v, want %v", err, impl.ErrDuplicateSSTable)
	}
	if err := gate.RegisterSSTable(sst("a", 1, 0, 1, 2)); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("backward-generation registration error = %v, want %v", err, impl.ErrStaleGeneration)
	}
	mustRegister(t, gate, sst("a", 3, 0, 1, 2))

	table, ok := gate.SSTable("a")
	if !ok || table.Generation != 3 {
		t.Fatalf("SSTable(a) = %+v, %v, want generation 3", table, ok)
	}
	if got := gate.Stats().SSTablesRegistered; got != 2 {
		t.Fatalf("SSTablesRegistered = %d, want 2 (initial and update)", got)
	}
}

// TestRemoveSSTableUnknownAndDelete covers the unknown-ID rejection, the
// successful delete and re-registration under the same identifier.
func TestRemoveSSTableUnknownAndDelete(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 1, 0, 1, 2))

	if err := gate.RemoveSSTable("missing"); !errors.Is(err, impl.ErrUnknownSSTable) {
		t.Fatalf("RemoveSSTable(missing) error = %v, want %v", err, impl.ErrUnknownSSTable)
	}
	if err := gate.RemoveSSTable("a"); err != nil {
		t.Fatalf("RemoveSSTable(a) failed: %v", err)
	}
	if _, ok := gate.SSTable("a"); ok {
		t.Fatal("SSTable(a) still present after removal")
	}
	if got := len(gate.SSTables()); got != 0 {
		t.Fatalf("SSTables() length = %d, want 0", got)
	}
	mustRegister(t, gate, sst("a", 1, 0, 1, 2))
	if _, ok := gate.SSTable("a"); !ok {
		t.Fatal("SSTable(a) missing after re-registration")
	}
	if got := gate.Stats().SSTablesRemoved; got != 1 {
		t.Fatalf("SSTablesRemoved = %d, want 1", got)
	}
}

// TestAcquireRejectsInvalidRange covers empty, inverted and missing-endpoint
// ranges before any input is inspected.
func TestAcquireRejectsInvalidRange(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 1, 1, 2, 3))
	refs := []impl.SSTableRef{refOf("a", 1)}

	cases := []impl.KeyRange{
		{Start: keyOf(2), End: keyOf(2)},
		{Start: keyOf(3), End: keyOf(2)},
		{Start: nil, End: keyOf(3)},
		{Start: keyOf(2), End: nil},
	}
	for _, r := range cases {
		req := impl.CompactionRequest{Range: r, Inputs: refs, OutputLevel: 2}
		if _, err := gate.AcquireCompaction(req); !errors.Is(err, impl.ErrInvalidRange) {
			t.Fatalf("AcquireCompaction(range=%+v) error = %v, want %v", r, err, impl.ErrInvalidRange)
		}
	}
	if got := gate.Stats().AcquireRejected; got != uint64(len(cases)) {
		t.Fatalf("AcquireRejected = %d, want %d", got, len(cases))
	}
}

// TestAcquireRejectsUnknownAndDuplicateInputs covers unknown, duplicate,
// empty-identity and zero-generation input references.
func TestAcquireRejectsUnknownAndDuplicateInputs(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 1, 1, 1, 2))
	mustRegister(t, gate, sst("b", 1, 1, 2, 3))

	cases := []struct {
		name string
		refs []impl.SSTableRef
		want error
	}{
		{"empty list", nil, impl.ErrInvalidInputCount},
		{"unknown id", []impl.SSTableRef{refOf("missing", 1)}, impl.ErrUnknownSSTable},
		{"duplicate id", []impl.SSTableRef{refOf("a", 1), refOf("a", 1)}, impl.ErrDuplicateInput},
		{"empty id", []impl.SSTableRef{refOf("", 1)}, impl.ErrInvalidInput},
		{"zero generation", []impl.SSTableRef{refOf("a", 0)}, impl.ErrInvalidInput},
	}
	for _, tc := range cases {
		req := impl.CompactionRequest{Range: keyRange(1, 3), Inputs: tc.refs, OutputLevel: 2}
		if _, err := gate.AcquireCompaction(req); !errors.Is(err, tc.want) {
			t.Fatalf("%s: error = %v, want %v", tc.name, err, tc.want)
		}
	}
}

// TestAcquireRejectsStaleInputGeneration covers the generation pin in the
// request itself: a current table observed at an older generation is rejected
// even though the identifier still exists.
func TestAcquireRejectsStaleInputGeneration(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 2, 1, 1, 2))

	stale := impl.CompactionRequest{
		Range:       keyRange(1, 2),
		Inputs:      []impl.SSTableRef{refOf("a", 1)},
		OutputLevel: 2,
	}
	if _, err := gate.AcquireCompaction(stale); !errors.Is(err, impl.ErrInputGeneration) {
		t.Fatalf("stale generation error = %v, want %v", err, impl.ErrInputGeneration)
	}
	current := stale
	current.Inputs = []impl.SSTableRef{refOf("a", 2)}
	lease := mustAcquire(t, gate, current)
	if got := gate.LeaseCount(); got != 1 {
		t.Fatalf("LeaseCount = %d, want 1", got)
	}
	if err := gate.ValidateLease(lease); err != nil {
		t.Fatalf("ValidateLease(current) failed: %v", err)
	}
}

// TestAcquireRejectsInputOutsideLeaseRange covers both containment edges:
// a table that starts before the lease range and one that ends after it.
func TestAcquireRejectsInputOutsideLeaseRange(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 1, 1, 2, 3))
	mustRegister(t, gate, sst("b", 1, 1, 5, 6))

	before := impl.CompactionRequest{
		Range:       keyRange(3, 6),
		Inputs:      []impl.SSTableRef{refOf("a", 1)},
		OutputLevel: 2,
	}
	if _, err := gate.AcquireCompaction(before); !errors.Is(err, impl.ErrInputNotContained) {
		t.Fatalf("input below range error = %v, want %v", err, impl.ErrInputNotContained)
	}
	after := impl.CompactionRequest{
		Range:       keyRange(2, 3),
		Inputs:      []impl.SSTableRef{refOf("b", 1)},
		OutputLevel: 2,
	}
	if _, err := gate.AcquireCompaction(after); !errors.Is(err, impl.ErrInputNotContained) {
		t.Fatalf("input above range error = %v, want %v", err, impl.ErrInputNotContained)
	}
	exact := impl.CompactionRequest{
		Range:       keyRange(2, 3),
		Inputs:      []impl.SSTableRef{refOf("a", 1)},
		OutputLevel: 2,
	}
	if _, err := gate.AcquireCompaction(exact); err != nil {
		t.Fatalf("exact-fit input failed: %v", err)
	}
}

// TestAcquireRejectsLevelMismatch covers mixed input levels, an output level
// that is not exactly one above the inputs, and levels outside the range.
func TestAcquireRejectsLevelMismatch(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 1, 1, 1, 2))
	mustRegister(t, gate, sst("b", 1, 2, 1, 2))

	mixed := impl.CompactionRequest{
		Range:       keyRange(1, 2),
		Inputs:      []impl.SSTableRef{refOf("a", 1), refOf("b", 1)},
		OutputLevel: 2,
	}
	if _, err := gate.AcquireCompaction(mixed); !errors.Is(err, impl.ErrLevelMismatch) {
		t.Fatalf("mixed input levels error = %v, want %v", err, impl.ErrLevelMismatch)
	}
	skip := impl.CompactionRequest{
		Range:       keyRange(1, 2),
		Inputs:      []impl.SSTableRef{refOf("a", 1)},
		OutputLevel: 3,
	}
	if _, err := gate.AcquireCompaction(skip); !errors.Is(err, impl.ErrLevelMismatch) {
		t.Fatalf("output level skip error = %v, want %v", err, impl.ErrLevelMismatch)
	}
	for _, level := range []int{0, impl.MaxLevel + 1} {
		req := impl.CompactionRequest{
			Range:       keyRange(1, 2),
			Inputs:      []impl.SSTableRef{refOf("a", 1)},
			OutputLevel: level,
		}
		if _, err := gate.AcquireCompaction(req); !errors.Is(err, impl.ErrInvalidLevel) {
			t.Fatalf("output level %d error = %v, want %v", level, err, impl.ErrInvalidLevel)
		}
	}
	good := impl.CompactionRequest{
		Range:       keyRange(1, 2),
		Inputs:      []impl.SSTableRef{refOf("a", 1)},
		OutputLevel: 2,
	}
	if _, err := gate.AcquireCompaction(good); err != nil {
		t.Fatalf("valid level request failed: %v", err)
	}
}

// TestAcquireReturnsSortedRefsAndCopies covers deterministic input ordering
// and the rule that neither the request nor the returned handle aliases the
// committed lease.
func TestAcquireReturnsSortedRefsAndCopies(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 1, 1, 1, 2))
	mustRegister(t, gate, sst("b", 1, 1, 2, 3))
	mustRegister(t, gate, sst("c", 1, 1, 3, 4))

	req := impl.CompactionRequest{
		Range: keyRange(1, 4),
		Inputs: []impl.SSTableRef{
			refOf("c", 1),
			refOf("a", 1),
			refOf("b", 1),
		},
		OutputLevel: 2,
	}
	lease := mustAcquire(t, gate, req)
	wantRefs := []impl.SSTableRef{refOf("a", 1), refOf("b", 1), refOf("c", 1)}
	if !reflect.DeepEqual(lease.Inputs, wantRefs) {
		t.Fatalf("lease inputs = %+v, want sorted %+v", lease.Inputs, wantRefs)
	}
	if lease.FlushSeq != 0 {
		t.Fatalf("lease FlushSeq = %d, want 0", lease.FlushSeq)
	}
	if lease.Epoch != gate.Epoch() {
		t.Fatalf("lease Epoch = %d, want %d", lease.Epoch, gate.Epoch())
	}
	if err := gate.ValidateLease(lease); err != nil {
		t.Fatalf("ValidateLease failed: %v", err)
	}

	req.Range.Start[0] ^= 0xff
	req.Inputs[0].ID = "mutated-request"
	stored, ok := gate.Lease(lease.ID)
	if !ok {
		t.Fatalf("Lease(%d) missing", lease.ID)
	}
	if !reflect.DeepEqual(stored.Range, keyRange(1, 4)) {
		t.Fatalf("stored range aliases the request: %+v", stored.Range)
	}
	if !reflect.DeepEqual(stored.Inputs, wantRefs) {
		t.Fatalf("stored inputs alias the request: %+v", stored.Inputs)
	}

	lease.Range.End[0] ^= 0xff
	lease.Inputs[0].ID = "mutated-lease"
	stored, ok = gate.Lease(lease.ID)
	if !ok {
		t.Fatalf("Lease(%d) missing after handle mutation", lease.ID)
	}
	if !reflect.DeepEqual(stored.Range, keyRange(1, 4)) {
		t.Fatalf("stored range aliases the returned handle: %+v", stored.Range)
	}
	if !reflect.DeepEqual(stored.Inputs, wantRefs) {
		t.Fatalf("stored inputs alias the returned handle: %+v", stored.Inputs)
	}
}

// TestAcquireRejectsOverlappingRange covers the partial-overlap rejection and
// the basic interval predicate.
func TestAcquireRejectsOverlappingRange(t *testing.T) {
	if !impl.RangeOverlap(keyRange(2, 4), keyRange(3, 5)) {
		t.Fatal("RangeOverlap([2,4), [3,5)) = false, want true")
	}
	if impl.RangeOverlap(keyRange(2, 4), keyRange(4, 5)) {
		t.Fatal("RangeOverlap([2,4), [4,5)) = true, want false")
	}

	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 1, 1, 2, 4))
	mustRegister(t, gate, sst("b", 1, 1, 3, 5))
	mustAcquire(t, gate, impl.CompactionRequest{
		Range:       keyRange(2, 4),
		Inputs:      []impl.SSTableRef{refOf("a", 1)},
		OutputLevel: 2,
	})
	_, err := gate.AcquireCompaction(impl.CompactionRequest{
		Range:       keyRange(3, 5),
		Inputs:      []impl.SSTableRef{refOf("b", 1)},
		OutputLevel: 2,
	})
	if !errors.Is(err, impl.ErrLeaseConflict) {
		t.Fatalf("partial overlap error = %v, want %v", err, impl.ErrLeaseConflict)
	}
	if got := gate.LeaseCount(); got != 1 {
		t.Fatalf("LeaseCount = %d, want 1", got)
	}
}

// TestAcquireAllowsAdjacentRanges covers half-open adjacency: sharing one
// endpoint is not an overlap, so all three adjacent ranges lease together.
func TestAcquireAllowsAdjacentRanges(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 1, 1, 2, 3))
	mustRegister(t, gate, sst("b", 1, 1, 3, 4))
	mustRegister(t, gate, sst("c", 1, 1, 1, 2))

	for _, req := range []impl.CompactionRequest{
		{Range: keyRange(2, 3), Inputs: []impl.SSTableRef{refOf("a", 1)}, OutputLevel: 2},
		{Range: keyRange(3, 4), Inputs: []impl.SSTableRef{refOf("b", 1)}, OutputLevel: 2},
		{Range: keyRange(1, 2), Inputs: []impl.SSTableRef{refOf("c", 1)}, OutputLevel: 2},
	} {
		if _, err := gate.AcquireCompaction(req); err != nil {
			t.Fatalf("adjacent lease %+v failed: %v", req.Range, err)
		}
	}
	if got := gate.LeaseCount(); got != 3 {
		t.Fatalf("LeaseCount = %d, want 3", got)
	}
}

// TestAcquireRejectsSameRangeConflict covers a second lease over the exact
// same range even when it uses a different input table.
func TestAcquireRejectsSameRangeConflict(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 1, 1, 2, 4))
	mustRegister(t, gate, sst("b", 1, 1, 2, 4))
	first := mustAcquire(t, gate, impl.CompactionRequest{
		Range:       keyRange(2, 4),
		Inputs:      []impl.SSTableRef{refOf("a", 1)},
		OutputLevel: 2,
	})
	_, err := gate.AcquireCompaction(impl.CompactionRequest{
		Range:       keyRange(2, 4),
		Inputs:      []impl.SSTableRef{refOf("b", 1)},
		OutputLevel: 2,
	})
	if !errors.Is(err, impl.ErrLeaseConflict) {
		t.Fatalf("same-range error = %v, want %v", err, impl.ErrLeaseConflict)
	}
	if got := gate.LeaseCount(); got != 1 {
		t.Fatalf("LeaseCount = %d, want 1", got)
	}
	if err := gate.ValidateLease(first); err != nil {
		t.Fatalf("first lease became invalid: %v", err)
	}
}

// TestConcurrent256SameRangeAcquiresExactlyOneLease covers linearizable
// acquisition from an empty gate: one winner and two hundred fifty-five
// conflicts, with exactly one committed lease.
func TestConcurrent256SameRangeAcquiresExactlyOneLease(t *testing.T) {
	gate := newGate(t, testConfig(4096, 4))
	mustRegister(t, gate, sst("a", 1, 1, 1, 3))
	req := impl.CompactionRequest{
		Range:       keyRange(1, 3),
		Inputs:      []impl.SSTableRef{refOf("a", 1)},
		OutputLevel: 2,
	}

	const workers = 256
	results := make([]error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(index int) {
			defer wg.Done()
			<-start
			_, err := gate.AcquireCompaction(req)
			results[index] = err
		}(i)
	}
	close(start)
	wg.Wait()

	successes, conflicts := 0, 0
	for i, err := range results {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, impl.ErrLeaseConflict):
			conflicts++
		default:
			t.Fatalf("worker %d error = %v, want a conflict", i, err)
		}
	}
	if successes != 1 || conflicts != workers-1 {
		t.Fatalf("success/conflict = %d/%d, want 1/%d", successes, conflicts, workers-1)
	}
	if got := gate.LeaseCount(); got != 1 {
		t.Fatalf("LeaseCount = %d, want 1", got)
	}
	stats := gate.Stats()
	if stats.LeasesAcquired != 1 || stats.AcquireRejected != workers-1 {
		t.Fatalf("stats = %+v, want 1 acquired and %d rejected", stats, workers-1)
	}
}

// TestLeaseTableCap4096 covers the hard lease-table ceiling: four thousand
// ninety-six disjoint leases fit, the next valid request is rejected.
func TestLeaseTableCap4096(t *testing.T) {
	gate := newGate(t, testConfig(impl.MaxLeaseTableCap, 1))
	for i := 0; i < impl.MaxLeaseTableCap; i++ {
		lo := uint64(i * 2)
		mustRegister(t, gate, sst(fmt.Sprintf("sst-%04d", i), 1, 1, lo, lo+1))
	}
	for i := 0; i < impl.MaxLeaseTableCap; i++ {
		lo := uint64(i * 2)
		lease := mustAcquire(t, gate, impl.CompactionRequest{
			Range:       keyRange(lo, lo+1),
			Inputs:      []impl.SSTableRef{refOf(fmt.Sprintf("sst-%04d", i), 1)},
			OutputLevel: 2,
		})
		if lease.ID == 0 {
			t.Fatalf("lease %d has a zero ID", i)
		}
	}
	mustRegister(t, gate, sst("sst-extra", 1, 1, 10000, 10001))
	_, err := gate.AcquireCompaction(impl.CompactionRequest{
		Range:       keyRange(10000, 10001),
		Inputs:      []impl.SSTableRef{refOf("sst-extra", 1)},
		OutputLevel: 2,
	})
	if !errors.Is(err, impl.ErrLeaseLimit) {
		t.Fatalf("overflow lease error = %v, want %v", err, impl.ErrLeaseLimit)
	}
	if got := gate.LeaseCount(); got != impl.MaxLeaseTableCap {
		t.Fatalf("LeaseCount = %d, want %d", got, impl.MaxLeaseTableCap)
	}
	stats := gate.Stats()
	if stats.LeasesAcquired != impl.MaxLeaseTableCap || stats.AcquireRejected != 1 {
		t.Fatalf("stats = %+v, want %d acquired and one rejection", stats, impl.MaxLeaseTableCap)
	}
}

// TestReleasedLeaseFreesCapacityAndRange covers lease-table reuse after an
// explicit release under a one-entry table.
func TestReleasedLeaseFreesCapacityAndRange(t *testing.T) {
	gate := newGate(t, testConfig(1, 1))
	mustRegister(t, gate, sst("a", 1, 1, 1, 2))
	mustRegister(t, gate, sst("b", 1, 1, 3, 4))

	first := mustAcquire(t, gate, impl.CompactionRequest{
		Range:       keyRange(1, 2),
		Inputs:      []impl.SSTableRef{refOf("a", 1)},
		OutputLevel: 2,
	})
	_, err := gate.AcquireCompaction(impl.CompactionRequest{
		Range:       keyRange(3, 4),
		Inputs:      []impl.SSTableRef{refOf("b", 1)},
		OutputLevel: 2,
	})
	if !errors.Is(err, impl.ErrLeaseLimit) {
		t.Fatalf("second lease error = %v, want %v", err, impl.ErrLeaseLimit)
	}
	if err := gate.ReleaseLease(first.ID); err != nil {
		t.Fatalf("ReleaseLease(%d) failed: %v", first.ID, err)
	}
	second := mustAcquire(t, gate, impl.CompactionRequest{
		Range:       keyRange(3, 4),
		Inputs:      []impl.SSTableRef{refOf("b", 1)},
		OutputLevel: 2,
	})
	if err := gate.ValidateLease(second); err != nil {
		t.Fatalf("ValidateLease(second) failed: %v", err)
	}
	if got := gate.LeaseCount(); got != 1 {
		t.Fatalf("LeaseCount = %d, want 1", got)
	}
}

// TestValidateLeaseAndLookup covers handle validation, exact lookup, sorted
// listing, unknown IDs and an epoch-mismatched handle.
func TestValidateLeaseAndLookup(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 1, 1, 1, 2))
	mustRegister(t, gate, sst("b", 1, 1, 2, 3))
	lease := mustAcquire(t, gate, impl.CompactionRequest{
		Range:       keyRange(1, 3),
		Inputs:      []impl.SSTableRef{refOf("b", 1), refOf("a", 1)},
		OutputLevel: 2,
	})
	if err := gate.ValidateLease(lease); err != nil {
		t.Fatalf("ValidateLease failed: %v", err)
	}
	stored, ok := gate.Lease(lease.ID)
	if !ok || !reflect.DeepEqual(stored, lease) {
		t.Fatalf("Lease(%d) = %+v, %v, want %+v", lease.ID, stored, ok, lease)
	}
	if got := gate.Leases(); len(got) != 1 || got[0].ID != lease.ID {
		t.Fatalf("Leases() = %+v, want one lease with ID %d", got, lease.ID)
	}
	if _, ok := gate.Lease(9999); ok {
		t.Fatal("Lease(9999) reported an active lease")
	}
	if err := gate.ValidateLease(impl.CompactionLease{}); !errors.Is(err, impl.ErrLeaseUnknown) {
		t.Fatalf("zero handle error = %v, want %v", err, impl.ErrLeaseUnknown)
	}
	stale := lease
	stale.Epoch = lease.Epoch + 7
	if err := gate.ValidateLease(stale); !errors.Is(err, impl.ErrLeaseStale) {
		t.Fatalf("epoch-mismatched handle error = %v, want %v", err, impl.ErrLeaseStale)
	}
}

// TestGenerationChangeInvalidatesOldLease covers input replacement: the old
// lease disappears, its handle reports the changed generation, and a lease
// pinned to the new generation can be acquired.
func TestGenerationChangeInvalidatesOldLease(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 1, 1, 1, 2))
	mustRegister(t, gate, sst("b", 1, 1, 2, 3))
	lease := mustAcquire(t, gate, impl.CompactionRequest{
		Range:       keyRange(1, 3),
		Inputs:      []impl.SSTableRef{refOf("a", 1), refOf("b", 1)},
		OutputLevel: 2,
	})

	mustRegister(t, gate, sst("a", 2, 1, 1, 2))
	if err := gate.ValidateLease(lease); !errors.Is(err, impl.ErrInputChanged) {
		t.Fatalf("old handle error = %v, want %v", err, impl.ErrInputChanged)
	}
	if got := gate.LeaseCount(); got != 0 {
		t.Fatalf("LeaseCount = %d, want 0 after invalidation", got)
	}
	if got := gate.Stats().LeasesInvalidated; got != 1 {
		t.Fatalf("LeasesInvalidated = %d, want 1", got)
	}
	output := sst("out", 1, 2, 1, 3)
	if err := gate.CompleteCompaction(lease, []impl.SSTable{output}); err == nil {
		t.Fatal("CompleteCompaction with the invalidated handle succeeded")
	}
	if _, ok := gate.SSTable("out"); ok {
		t.Fatal("invalidated completion published an output")
	}
	if _, ok := gate.SSTable("b"); !ok {
		t.Fatal("unrelated input b was removed")
	}
	fresh := impl.CompactionRequest{
		Range:       keyRange(1, 3),
		Inputs:      []impl.SSTableRef{refOf("a", 2), refOf("b", 1)},
		OutputLevel: 2,
	}
	if _, err := gate.AcquireCompaction(fresh); err != nil {
		t.Fatalf("fresh-generation lease failed: %v", err)
	}
	stale := fresh
	stale.Inputs = []impl.SSTableRef{refOf("a", 1), refOf("b", 1)}
	if _, err := gate.AcquireCompaction(stale); !errors.Is(err, impl.ErrInputGeneration) {
		t.Fatalf("stale-generation lease error = %v, want %v", err, impl.ErrInputGeneration)
	}
}

// TestRemovedInputInvalidatesOldLease covers input deletion: the old handle
// reports the missing file, the range frees up and re-registration restores
// the ability to lease it.
func TestRemovedInputInvalidatesOldLease(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 1, 1, 1, 2))
	mustRegister(t, gate, sst("b", 1, 1, 2, 3))
	lease := mustAcquire(t, gate, impl.CompactionRequest{
		Range:       keyRange(1, 3),
		Inputs:      []impl.SSTableRef{refOf("a", 1), refOf("b", 1)},
		OutputLevel: 2,
	})

	if err := gate.RemoveSSTable("a"); err != nil {
		t.Fatalf("RemoveSSTable(a) failed: %v", err)
	}
	if err := gate.ValidateLease(lease); !errors.Is(err, impl.ErrInputMissing) {
		t.Fatalf("old handle error = %v, want %v", err, impl.ErrInputMissing)
	}
	if got := gate.LeaseCount(); got != 0 {
		t.Fatalf("LeaseCount = %d, want 0 after removal", got)
	}
	if got := gate.Stats().LeasesInvalidated; got != 1 {
		t.Fatalf("LeasesInvalidated = %d, want 1", got)
	}
	output := sst("out", 1, 2, 1, 3)
	if err := gate.CompleteCompaction(lease, []impl.SSTable{output}); err == nil {
		t.Fatal("CompleteCompaction with a missing input succeeded")
	}

	mustRegister(t, gate, sst("a", 1, 1, 1, 2))
	if _, err := gate.AcquireCompaction(impl.CompactionRequest{
		Range:       keyRange(1, 3),
		Inputs:      []impl.SSTableRef{refOf("a", 1), refOf("b", 1)},
		OutputLevel: 2,
	}); err != nil {
		t.Fatalf("re-acquire after re-registration failed: %v", err)
	}
}

// TestReleaseLeaseUnknownAndDoubleRelease covers release accounting, the
// second-release rejection and the stale state of the released handle.
func TestReleaseLeaseUnknownAndDoubleRelease(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 1, 1, 1, 2))
	lease := mustAcquire(t, gate, impl.CompactionRequest{
		Range:       keyRange(1, 2),
		Inputs:      []impl.SSTableRef{refOf("a", 1)},
		OutputLevel: 2,
	})

	if err := gate.ReleaseLease(0); !errors.Is(err, impl.ErrLeaseUnknown) {
		t.Fatalf("ReleaseLease(0) error = %v, want %v", err, impl.ErrLeaseUnknown)
	}
	if err := gate.ReleaseLease(lease.ID); err != nil {
		t.Fatalf("ReleaseLease(%d) failed: %v", lease.ID, err)
	}
	if got := gate.Stats().LeasesReleased; got != 1 {
		t.Fatalf("LeasesReleased = %d, want 1", got)
	}
	if err := gate.ReleaseLease(lease.ID); !errors.Is(err, impl.ErrLeaseUnknown) {
		t.Fatalf("double release error = %v, want %v", err, impl.ErrLeaseUnknown)
	}
	if err := gate.ValidateLease(lease); !errors.Is(err, impl.ErrLeaseStale) {
		t.Fatalf("released handle error = %v, want %v", err, impl.ErrLeaseStale)
	}
	if got := gate.LeaseCount(); got != 0 {
		t.Fatalf("LeaseCount = %d, want 0", got)
	}
	if _, err := gate.AcquireCompaction(impl.CompactionRequest{
		Range:       keyRange(1, 2),
		Inputs:      []impl.SSTableRef{refOf("a", 1)},
		OutputLevel: 2,
	}); err != nil {
		t.Fatalf("re-acquire after release failed: %v", err)
	}
}

// TestCompleteCompactionAppliesOutputsAtomically covers the success path:
// inputs disappear, outputs appear and the lease is consumed.
func TestCompleteCompactionAppliesOutputsAtomically(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 1, 1, 1, 2))
	mustRegister(t, gate, sst("b", 1, 1, 2, 3))
	lease := mustAcquire(t, gate, impl.CompactionRequest{
		Range:       keyRange(1, 3),
		Inputs:      []impl.SSTableRef{refOf("a", 1), refOf("b", 1)},
		OutputLevel: 2,
	})
	output := sst("out", 1, 2, 1, 3)
	if err := gate.CompleteCompaction(lease, []impl.SSTable{output}); err != nil {
		t.Fatalf("CompleteCompaction failed: %v", err)
	}
	for _, id := range []string{"a", "b"} {
		if _, ok := gate.SSTable(id); ok {
			t.Fatalf("input %q still present after completion", id)
		}
	}
	stored, ok := gate.SSTable("out")
	if !ok || stored.Generation != 1 || stored.Level != 2 {
		t.Fatalf("SSTable(out) = %+v, %v, want the level-2 output", stored, ok)
	}
	if got := gate.LeaseCount(); got != 0 {
		t.Fatalf("LeaseCount = %d, want 0", got)
	}
	if got := gate.Stats().CompactionsCompleted; got != 1 {
		t.Fatalf("CompactionsCompleted = %d, want 1", got)
	}
	if err := gate.ValidateLease(lease); err == nil {
		t.Fatal("consumed lease handle is still valid")
	}
}

// TestCompleteCompactionRejectsStaleLeaseWithoutMutation covers the generation
// guard on completion: a stale handle cannot publish outputs or remove inputs.
func TestCompleteCompactionRejectsStaleLeaseWithoutMutation(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 1, 1, 1, 2))
	mustRegister(t, gate, sst("b", 1, 1, 2, 3))
	lease := mustAcquire(t, gate, impl.CompactionRequest{
		Range:       keyRange(1, 3),
		Inputs:      []impl.SSTableRef{refOf("a", 1), refOf("b", 1)},
		OutputLevel: 2,
	})

	mustRegister(t, gate, sst("a", 2, 1, 1, 2))
	output := sst("out", 1, 2, 1, 3)
	err := gate.CompleteCompaction(lease, []impl.SSTable{output})
	if !errors.Is(err, impl.ErrInputChanged) {
		t.Fatalf("stale completion error = %v, want %v", err, impl.ErrInputChanged)
	}
	if _, ok := gate.SSTable("out"); ok {
		t.Fatal("stale completion published an output")
	}
	if _, ok := gate.SSTable("a"); !ok {
		t.Fatal("stale completion removed the updated input")
	}
	if _, ok := gate.SSTable("b"); !ok {
		t.Fatal("stale completion removed an unrelated input")
	}
	if got := gate.Stats().CompactionsCompleted; got != 0 {
		t.Fatalf("CompactionsCompleted = %d, want 0", got)
	}
	if got := gate.LeaseCount(); got != 0 {
		t.Fatalf("LeaseCount = %d, want 0 after invalidation", got)
	}
}

// TestCompleteCompactionRejectsInvalidOutputsWithoutMutation covers the output
// contract: empty, wrong level, out of range, invalid descriptor, colliding ID
// and overlapping outputs are all rejected atomically.
func TestCompleteCompactionRejectsInvalidOutputsWithoutMutation(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 1, 1, 1, 2))
	mustRegister(t, gate, sst("b", 1, 1, 2, 3))
	lease := mustAcquire(t, gate, impl.CompactionRequest{
		Range:       keyRange(1, 3),
		Inputs:      []impl.SSTableRef{refOf("a", 1), refOf("b", 1)},
		OutputLevel: 2,
	})

	cases := [][]impl.SSTable{
		nil,
		{sst("bad-level", 1, 1, 1, 3)},
		{sst("bad-range", 1, 2, 0, 2)},
		{sst("bad-gen", 0, 2, 1, 2)},
		{sst("a", 1, 2, 1, 2)},
		{sst("out-1", 1, 2, 1, 3), sst("out-2", 1, 2, 2, 3)},
	}
	for _, outputs := range cases {
		if err := gate.CompleteCompaction(lease, outputs); !errors.Is(err, impl.ErrInvalidOutput) {
			t.Fatalf("CompleteCompaction(%+v) error = %v, want %v", outputs, err, impl.ErrInvalidOutput)
		}
		if err := gate.ValidateLease(lease); err != nil {
			t.Fatalf("lease became invalid after rejected outputs %+v: %v", outputs, err)
		}
		if _, ok := gate.SSTable("a"); !ok {
			t.Fatal("input a disappeared after rejected outputs")
		}
		if _, ok := gate.SSTable("b"); !ok {
			t.Fatal("input b disappeared after rejected outputs")
		}
	}

	if err := gate.CompleteCompaction(lease, []impl.SSTable{
		sst("out-1", 1, 2, 1, 2),
		sst("out-2", 1, 2, 2, 3),
	}); err != nil {
		t.Fatalf("valid two-output completion failed: %v", err)
	}
	if _, ok := gate.SSTable("out-1"); !ok {
		t.Fatal("out-1 missing after completion")
	}
	if _, ok := gate.SSTable("out-2"); !ok {
		t.Fatal("out-2 missing after completion")
	}
}

// TestFlushValidationAndSequence covers flush descriptor validation, the L0
// restriction, duplicate rejection and monotonic sequence assignment.
func TestFlushValidationAndSequence(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	seq := mustFlush(t, gate, sst("f1", 1, 0, 1, 2))
	if seq != 1 {
		t.Fatalf("first flush sequence = %d, want 1", seq)
	}
	if _, err := gate.Flush(sst("f2", 1, 1, 1, 2)); !errors.Is(err, impl.ErrInvalidLevel) {
		t.Fatalf("level-1 flush error = %v, want %v", err, impl.ErrInvalidLevel)
	}
	if _, err := gate.Flush(sst("f1", 2, 0, 1, 2)); !errors.Is(err, impl.ErrDuplicateSSTable) {
		t.Fatalf("duplicate flush error = %v, want %v", err, impl.ErrDuplicateSSTable)
	}
	if _, err := gate.Flush(sst("f3", 1, 0, 2, 2)); !errors.Is(err, impl.ErrInvalidSSTable) {
		t.Fatalf("empty flush range error = %v, want %v", err, impl.ErrInvalidSSTable)
	}
	if got := gate.FlushSequence(); got != 1 {
		t.Fatalf("FlushSequence = %d, want 1", got)
	}
	if _, ok := gate.SSTable("f1"); !ok {
		t.Fatal("flushed table f1 missing")
	}
	stats := gate.Stats()
	if stats.Flushes != 1 || stats.FlushRejected != 3 {
		t.Fatalf("flush stats = %+v, want 1 flush and 3 rejections", stats)
	}
}

// TestFlushOverlapGateAndReleaseOrdering covers flush and compaction
// interleaving: an overlapping flush yields to an active lease, an adjacent
// flush proceeds, and the blocked flush succeeds after release.
func TestFlushOverlapGateAndReleaseOrdering(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 1, 1, 2, 3))
	if seq := mustFlush(t, gate, sst("f1", 1, 0, 1, 2)); seq != 1 {
		t.Fatalf("first flush sequence = %d, want 1", seq)
	}
	lease := mustAcquire(t, gate, impl.CompactionRequest{
		Range:       keyRange(2, 3),
		Inputs:      []impl.SSTableRef{refOf("a", 1)},
		OutputLevel: 2,
	})
	if lease.FlushSeq != 1 {
		t.Fatalf("lease FlushSeq = %d, want 1", lease.FlushSeq)
	}

	if _, err := gate.Flush(sst("f2", 1, 0, 1, 3)); !errors.Is(err, impl.ErrFlushConflict) {
		t.Fatalf("overlapping flush error = %v, want %v", err, impl.ErrFlushConflict)
	}
	if got := gate.FlushSequence(); got != 1 {
		t.Fatalf("FlushSequence = %d after rejected flush, want 1", got)
	}
	if _, ok := gate.SSTable("f2"); ok {
		t.Fatal("rejected flush published f2")
	}

	if seq := mustFlush(t, gate, sst("f3", 1, 0, 3, 4)); seq != 2 {
		t.Fatalf("adjacent flush sequence = %d, want 2", seq)
	}
	stored, ok := gate.Lease(lease.ID)
	if !ok || stored.FlushSeq != 1 {
		t.Fatalf("stored lease FlushSeq = %+v, %v, want 1", stored, ok)
	}

	if err := gate.ReleaseLease(lease.ID); err != nil {
		t.Fatalf("ReleaseLease failed: %v", err)
	}
	if seq := mustFlush(t, gate, sst("f2", 1, 0, 1, 3)); seq != 3 {
		t.Fatalf("post-release flush sequence = %d, want 3", seq)
	}
	stats := gate.Stats()
	if stats.Flushes != 3 || stats.FlushRejected != 1 {
		t.Fatalf("flush stats = %+v, want 3 flushes and 1 rejection", stats)
	}
}

// TestSnapshotRoundTripRestoresRegistryLeaseAndFlush covers a successful
// snapshot/restore: registry, active lease, flush watermark and epoch all come
// back while later mutations disappear.
func TestSnapshotRoundTripRestoresRegistryLeaseAndFlush(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	if seq := mustFlush(t, gate, sst("f1", 1, 0, 3, 4)); seq != 1 {
		t.Fatalf("flush sequence = %d, want 1", seq)
	}
	mustRegister(t, gate, sst("a", 1, 1, 1, 2))
	mustRegister(t, gate, sst("b", 1, 1, 1, 2))
	lease := mustAcquire(t, gate, impl.CompactionRequest{
		Range:       keyRange(1, 2),
		Inputs:      []impl.SSTableRef{refOf("a", 1), refOf("b", 1)},
		OutputLevel: 2,
	})

	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	if err := gate.ReleaseLease(lease.ID); err != nil {
		t.Fatalf("ReleaseLease failed: %v", err)
	}
	if err := gate.RemoveSSTable("a"); err != nil {
		t.Fatalf("RemoveSSTable(a) failed: %v", err)
	}
	if seq := mustFlush(t, gate, sst("f2", 1, 0, 4, 5)); seq != 2 {
		t.Fatalf("post-snapshot flush sequence = %d, want 2", seq)
	}

	if err := gate.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	for _, id := range []string{"a", "b", "f1"} {
		if _, ok := gate.SSTable(id); !ok {
			t.Fatalf("SSTable(%q) missing after restore", id)
		}
	}
	if _, ok := gate.SSTable("f2"); ok {
		t.Fatal("post-snapshot table f2 survived restore")
	}
	if got := gate.FlushSequence(); got != 1 {
		t.Fatalf("FlushSequence = %d after restore, want 1", got)
	}
	if got := gate.LeaseCount(); got != 1 {
		t.Fatalf("LeaseCount = %d after restore, want 1", got)
	}
	if got := gate.Epoch(); got == 0 {
		t.Fatal("Epoch did not advance on restore")
	}
	restored, ok := gate.Lease(lease.ID)
	if !ok {
		t.Fatalf("restored lease %d missing", lease.ID)
	}
	if restored.FlushSeq != 1 {
		t.Fatalf("restored lease FlushSeq = %d, want 1", restored.FlushSeq)
	}
	if err := gate.ValidateLease(restored); err != nil {
		t.Fatalf("ValidateLease(restored) failed: %v", err)
	}
	if got := gate.Config(); got.MaxLeases != 8 || got.MaxInputsPerCompaction != 4 {
		t.Fatalf("Config after restore = %+v, want 8/4", got)
	}
	if got := gate.Stats().SnapshotRestores; got != 1 {
		t.Fatalf("SnapshotRestores = %d, want 1", got)
	}
}

// TestSnapshotRestoreFailureIsAtomic covers damaged payloads and a
// configuration mismatch: every failure leaves the registry, lease, flush
// watermark and epoch untouched, and a later valid restore still works.
func TestSnapshotRestoreFailureIsAtomic(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 1, 1, 1, 2))
	if seq := mustFlush(t, gate, sst("f1", 1, 0, 3, 4)); seq != 1 {
		t.Fatalf("flush sequence = %d, want 1", seq)
	}
	lease := mustAcquire(t, gate, impl.CompactionRequest{
		Range:       keyRange(1, 2),
		Inputs:      []impl.SSTableRef{refOf("a", 1)},
		OutputLevel: 2,
	})
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	mid := append([]byte(nil), data...)
	mid[len(mid)/2] ^= 0xff
	last := append([]byte(nil), data...)
	last[len(last)-1] ^= 0xff
	corrupt := [][]byte{
		nil,
		append([]byte(nil), data[:len(data)/2]...),
		mid,
		last,
	}
	for i, payload := range corrupt {
		if err := gate.Restore(payload); err == nil {
			t.Fatalf("corrupt restore %d succeeded", i)
		}
		if got := gate.Epoch(); got != 0 {
			t.Fatalf("Epoch = %d after corrupt restore %d, want 0", got, i)
		}
		if got := gate.FlushSequence(); got != 1 {
			t.Fatalf("FlushSequence = %d after corrupt restore %d, want 1", got, i)
		}
		if got := len(gate.SSTables()); got != 2 {
			t.Fatalf("SSTables count = %d after corrupt restore %d, want 2", got, i)
		}
		if got := gate.LeaseCount(); got != 1 {
			t.Fatalf("LeaseCount = %d after corrupt restore %d, want 1", got, i)
		}
		if err := gate.ValidateLease(lease); err != nil {
			t.Fatalf("lease invalid after corrupt restore %d: %v", i, err)
		}
	}

	other := newGate(t, testConfig(16, 4))
	otherData, err := other.Snapshot()
	if err != nil {
		t.Fatalf("foreign Snapshot failed: %v", err)
	}
	if err := gate.Restore(otherData); !errors.Is(err, impl.ErrSnapshotConfig) {
		t.Fatalf("foreign snapshot error = %v, want %v", err, impl.ErrSnapshotConfig)
	}
	if got := gate.LeaseCount(); got != 1 {
		t.Fatalf("LeaseCount = %d after config mismatch, want 1", got)
	}
	if got := gate.Stats().SnapshotFailures; got != uint64(len(corrupt)+1) {
		t.Fatalf("SnapshotFailures = %d, want %d", got, len(corrupt)+1)
	}

	if err := gate.Restore(data); err != nil {
		t.Fatalf("valid restore after failures failed: %v", err)
	}
	if got := gate.Epoch(); got == 0 {
		t.Fatal("Epoch did not advance on valid restore")
	}
	if err := gate.ValidateLease(lease); !errors.Is(err, impl.ErrLeaseStale) {
		t.Fatalf("pre-restore handle error = %v, want %v", err, impl.ErrLeaseStale)
	}
}

// TestRestoreInvalidatesPriorLeaseHandles covers the epoch switch: the old
// handle fails, a fresh lookup with the new epoch succeeds, and only the fresh
// handle can complete the compaction.
func TestRestoreInvalidatesPriorLeaseHandles(t *testing.T) {
	gate := newGate(t, testConfig(8, 4))
	mustRegister(t, gate, sst("a", 1, 1, 1, 2))
	mustRegister(t, gate, sst("b", 1, 1, 2, 3))
	old := mustAcquire(t, gate, impl.CompactionRequest{
		Range:       keyRange(1, 3),
		Inputs:      []impl.SSTableRef{refOf("a", 1), refOf("b", 1)},
		OutputLevel: 2,
	})
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := gate.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if gate.Epoch() <= old.Epoch {
		t.Fatalf("Epoch = %d, want it above the pre-restore epoch %d", gate.Epoch(), old.Epoch)
	}
	if err := gate.ValidateLease(old); !errors.Is(err, impl.ErrLeaseStale) {
		t.Fatalf("old handle error = %v, want %v", err, impl.ErrLeaseStale)
	}
	fresh, ok := gate.Lease(old.ID)
	if !ok {
		t.Fatalf("Lease(%d) missing after restore", old.ID)
	}
	if fresh.Epoch != gate.Epoch() {
		t.Fatalf("fresh handle epoch = %d, want %d", fresh.Epoch, gate.Epoch())
	}
	if !reflect.DeepEqual(fresh.Inputs, old.Inputs) || !reflect.DeepEqual(fresh.Range, old.Range) {
		t.Fatalf("fresh handle = %+v, want the restored lease %+v", fresh, old)
	}
	if err := gate.ValidateLease(fresh); err != nil {
		t.Fatalf("ValidateLease(fresh) failed: %v", err)
	}
	output := sst("out", 1, 2, 1, 3)
	if err := gate.CompleteCompaction(old, []impl.SSTable{output}); err == nil {
		t.Fatal("pre-restore handle completed a compaction")
	}
	if _, ok := gate.SSTable("out"); ok {
		t.Fatal("pre-restore completion published an output")
	}
	if err := gate.CompleteCompaction(fresh, []impl.SSTable{output}); err != nil {
		t.Fatalf("fresh-handle completion failed: %v", err)
	}
	if _, ok := gate.SSTable("out"); !ok {
		t.Fatal("fresh-handle completion lost the output")
	}
}

// TestThroughputShortcutCannotRelaxLeaseOrGenerationValidation is the
// dual-objective check: two hundred fifty-six overlapping acquisitions stay
// exclusive and inside the latency budget, and a generation bump still
// invalidates the old handle and rejects a stale-generation request.
func TestThroughputShortcutCannotRelaxLeaseOrGenerationValidation(t *testing.T) {
	gate := newGate(t, testConfig(4096, 8))
	mustRegister(t, gate, sst("a", 1, 1, 1, 2))
	mustRegister(t, gate, sst("b", 1, 1, 2, 3))
	req := impl.CompactionRequest{
		Range:       keyRange(1, 3),
		Inputs:      []impl.SSTableRef{refOf("a", 1), refOf("b", 1)},
		OutputLevel: 2,
	}
	lease := mustAcquire(t, gate, req)

	const workers = 256
	results := make([]error, workers)
	durations := make([]time.Duration, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(index int) {
			defer wg.Done()
			<-start
			begin := time.Now()
			_, err := gate.AcquireCompaction(req)
			durations[index] = time.Since(begin)
			results[index] = err
		}(i)
	}
	close(start)
	wg.Wait()

	for i, err := range results {
		if !errors.Is(err, impl.ErrLeaseConflict) {
			t.Fatalf("worker %d error = %v, want %v", i, err, impl.ErrLeaseConflict)
		}
	}
	if got := p99Of(durations); got > impl.CompactionP99Budget {
		t.Fatalf("acquire p99 = %v, want at most %v", got, impl.CompactionP99Budget)
	}

	mustRegister(t, gate, sst("a", 2, 1, 1, 2))
	if err := gate.ValidateLease(lease); !errors.Is(err, impl.ErrInputChanged) {
		t.Fatalf("old handle error = %v, want %v", err, impl.ErrInputChanged)
	}
	if got := gate.LeaseCount(); got != 0 {
		t.Fatalf("LeaseCount = %d, want 0 after generation bump", got)
	}
	stale := req
	if _, err := gate.AcquireCompaction(stale); !errors.Is(err, impl.ErrInputGeneration) {
		t.Fatalf("stale-generation request error = %v, want %v", err, impl.ErrInputGeneration)
	}
	fresh := impl.CompactionRequest{
		Range:       keyRange(1, 3),
		Inputs:      []impl.SSTableRef{refOf("a", 2), refOf("b", 1)},
		OutputLevel: 2,
	}
	if _, err := gate.AcquireCompaction(fresh); err != nil {
		t.Fatalf("fresh-generation request failed: %v", err)
	}
	if got := gate.LeaseCount(); got != 1 {
		t.Fatalf("LeaseCount = %d, want 1 after the fresh lease", got)
	}
	if got := gate.Stats().AcquireRejected; got != workers+1 {
		t.Fatalf("AcquireRejected = %d, want %d", got, workers+1)
	}
}
