// Command qpack_probe is an independent dynamic acceptance probe for the
// QPACK dynamic-table gate. It exercises the two target thresholds and the
// three spec blind spots with real concurrency, byte-level snapshot mutation
// and latency sampling. It exits non-zero when any assertion fails.
//
// Run:
//
//	go run ./verify/qpack_probe
//	go run -race ./verify/qpack_probe
//	go run ./verify/qpack_probe -rounds=100 -long
package main

import (
	"errors"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-safety-net-22"
)

var (
	checkCount atomic.Int64
	failCount  atomic.Int64
	reportMu   sync.Mutex
	p99Budget  = 5 * time.Millisecond
)

func check(cond bool, format string, args ...any) {
	checkCount.Add(1)
	if !cond {
		failCount.Add(1)
		reportMu.Lock()
		fmt.Printf("  [FAIL] "+format+"\n", args...)
		reportMu.Unlock()
	}
}

func checkErrIs(err error, target error, format string, args ...any) {
	label := fmt.Sprintf(format, args...)
	check(errors.Is(err, target), "%s: err=%v want %v", label, err, target)
}

func resolveErr(g *impl.QpackDynamicTableGate, index uint64) error {
	_, err := g.Resolve(index)
	return err
}

func repeatByte(n int, b byte) string { return strings.Repeat(string(b), n) }

func newGate() *impl.QpackDynamicTableGate {
	return impl.NewQpackDynamicTableGate(impl.QpackConfig{Capacity: impl.MaxQpackTableCapacity, MaxBlockedStreams: impl.MaxQpackBlockedStreams})
}

func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	return sorted[idx]
}

func reportLatency(label string, samples []time.Duration) {
	sorted := append([]time.Duration(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	p50 := percentile(sorted, 0.50)
	p99 := percentile(sorted, 0.99)
	p999 := percentile(sorted, 0.999)
	max := sorted[len(sorted)-1]
	fmt.Printf("  [latency] %-28s n=%-7d p50=%-9v p99=%-9v p999=%-9v max=%v\n",
		label, len(sorted), p50, p99, p999, max)
	check(p99 <= p99Budget, "%s p99=%v exceeds budget %v", label, p99, p99Budget)
}

// section 1: 4096 hard cap, strict FIFO eviction and error classification.
func sectionCapacityFIFO() {
	fmt.Println("== S1 capacity hard ceiling and FIFO eviction ==")
	g := newGate()
	bigValue := repeatByte(991, 'x') // 1 name byte + 991 value + 32 = 1024
	indices := make([]uint64, 0, 5)
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		entry, err := g.Insert(name, bigValue)
		check(err == nil, "insert %s: %v", name, err)
		indices = append(indices, entry.Index)
	}
	check(reflect.DeepEqual(indices, []uint64{0, 1, 2, 3, 4}), "indices=%v want 0..4", indices)
	check(g.Capacity() == 4096, "capacity=%d want 4096", g.Capacity())
	check(g.UsedBytes() == 4096 && g.Len() == 4, "after 5x1024 used=%d len=%d want 4096/4", g.UsedBytes(), g.Len())
	checkErrIs(resolveErr(g, 0), impl.ErrEntryEvicted, "Resolve(0) oldest evicted")
	for i := uint64(1); i <= 4; i++ {
		entry, err := g.Resolve(i)
		check(err == nil && entry.Index == i, "Resolve(%d) live entry index=%d err=%v", i, entry.Index, err)
	}
	checkErrIs(resolveErr(g, 5), impl.ErrIndexOutOfRange, "Resolve(5) never existed")
	check(g.Stats().Evicted == 1, "Evicted counter=%d want 1", g.Stats().Evicted)

	// Five 2048-byte entries evict exactly the first three, in order.
	g2 := newGate()
	hugeValue := repeatByte(2015, 'y') // 1 + 2015 + 32 = 2048
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		_, err := g2.Insert(name, hugeValue)
		check(err == nil, "insert huge %s: %v", name, err)
	}
	st := g2.Stats()
	check(st.InsertCount == 5 && st.Entries == 2 && st.UsedBytes == 4096 && st.Evicted == 3,
		"2048x5 stats=%+v want IC5 entries2 used4096 evicted3", st)
	for i := uint64(0); i < 3; i++ {
		checkErrIs(resolveErr(g2, i), impl.ErrEntryEvicted, "FIFO evict index %d", i)
	}
	for i := uint64(3); i < 5; i++ {
		_, err := g2.Resolve(i)
		check(err == nil, "FIFO keep index %d: %v", i, err)
	}
}

// section 2: blind spot 2 - shrink to zero, then restore capacity and keep
// advancing the absolute index instead of reusing evicted indices.
func sectionZeroCapacityContinuation() {
	fmt.Println("== S2 zero-capacity shrink and absolute index continuation (blind spot 2) ==")
	g := newGate()
	bigValue := repeatByte(991, 'x')
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		_, err := g.Insert(name, bigValue)
		check(err == nil, "seed insert %s: %v", name, err)
	}
	check(g.Stats().Evicted == 1, "pre-shrink evicted=%d want 1", g.Stats().Evicted)
	check(g.SetCapacity(0) == nil, "SetCapacity(0)")
	check(g.Capacity() == 0 && g.Len() == 0 && g.UsedBytes() == 0, "zero cap state %d/%d/%d", g.Capacity(), g.Len(), g.UsedBytes())
	for i := uint64(0); i < 5; i++ {
		checkErrIs(resolveErr(g, i), impl.ErrEntryEvicted, "after zero cap Resolve(%d)", i)
	}
	_, err := g.Insert("a", "b")
	checkErrIs(err, impl.ErrEntryTooLarge, "insert at zero capacity")
	check(g.InsertCount() == 5, "InsertCount after rejected insert=%d want 5", g.InsertCount())
	checkErrIs(g.SetCapacity(4097), impl.ErrInvalidCapacity, "SetCapacity(4097) rejected")
	checkErrIs(g.SetCapacity(-1), impl.ErrInvalidCapacity, "SetCapacity(-1) rejected")
	check(g.Capacity() == 0, "capacity untouched after invalid update=%d want 0", g.Capacity())
	check(g.SetCapacity(4096) == nil, "SetCapacity(4096) restore")
	entry, err := g.Insert("n", "v")
	check(err == nil, "insert after capacity restore: %v", err)
	check(entry.Index == 5, "new absolute index=%d want 5 (no reuse)", entry.Index)
	check(g.InsertCount() == 6, "InsertCount=%d want 6", g.InsertCount())
	for i := uint64(0); i < 5; i++ {
		checkErrIs(resolveErr(g, i), impl.ErrEntryEvicted, "post-continuation Resolve(%d)", i)
	}
	got, err := g.Resolve(5)
	check(err == nil && got.Index == 5 && got.Name == "n", "Resolve(5) continued entry %+v err=%v", got, err)
}

// section 3: 100% duplicate/out-of-range rejection and the evicted-vs-duplicate
// priority from blind spot 1.
func sectionRefLedger() {
	fmt.Println("== S3 per-block ref ledger, 100% rejection and error priority (blind spot 1) ==")
	g := newGate()
	for i := 0; i < 5; i++ {
		_, err := g.Insert(fmt.Sprintf("d%d", i), fmt.Sprintf("v%d", i))
		check(err == nil, "seed insert %d: %v", i, err)
	}
	check(g.SetDecodeInsertCount(5) == nil, "decode to 5")
	check(g.BeginBlock(1) == nil, "begin block 1")
	check(g.ValidateRef(1, 0) == nil, "first ref 0 accepted")
	duplicates, outOfRange, accepted := 0, 0, 0
	for i := 0; i < 100; i++ {
		if i%2 == 0 {
			err := g.ValidateRef(1, 0)
			switch {
			case errors.Is(err, impl.ErrDuplicateIndex):
				duplicates++
			case err == nil:
				accepted++
			default:
				check(false, "duplicate probe i=%d unexpected err=%v", i, err)
			}
			continue
		}
		err := g.ValidateRef(1, uint64(5+i))
		switch {
		case errors.Is(err, impl.ErrIndexOutOfRange):
			outOfRange++
		case err == nil:
			accepted++
		default:
			check(false, "oor probe i=%d unexpected err=%v", i, err)
		}
	}
	check(duplicates == 50 && outOfRange == 50 && accepted == 0,
		"100 probes dup=%d oor=%d accepted=%d want 50/50/0", duplicates, outOfRange, accepted)
	st := g.Stats()
	check(st.DuplicateRefs == 50 && st.OutOfRangeRefs == 50 && st.Rejected == 100,
		"class counters dup=%d oor=%d rejected=%d want 50/50/100", st.DuplicateRefs, st.OutOfRangeRefs, st.Rejected)
	check(g.ValidateRef(1, 1) == nil, "new distinct ref 1 still accepted")
	check(g.EndBlock(1) == nil, "end block 1")

	// Conflict priority: an index recorded in an open block while live and
	// ready is later evicted; a repeated reference must classify as evicted
	// (ledger priority order range > evicted > duplicate > not-ready).
	h := newGate()
	huge := repeatByte(2015, 'z')
	for _, name := range []string{"a", "b"} {
		_, err := h.Insert(name, huge) // indices 0,1 fill 4096
		check(err == nil, "priority seed %s: %v", name, err)
	}
	check(h.SetDecodeInsertCount(2) == nil, "decode 2")
	check(h.BeginBlock(7) == nil, "begin block 7")
	check(h.ValidateRef(7, 0) == nil, "record ref 0 while live")
	for _, name := range []string{"c", "d", "e"} {
		_, err := h.Insert(name, huge) // evicts 0 then 1 then 2
		check(err == nil, "priority churn insert %s: %v", name, err)
	}
	check(h.Stats().Evicted == 3, "priority setup evicted=%d want 3", h.Stats().Evicted)
	err := h.ValidateRef(7, 0)
	checkErrIs(err, impl.ErrEntryEvicted, "re-ref of since-evicted recorded index prefers evicted")
	st = h.Stats()
	check(st.EvictedRefs == 1 && st.DuplicateRefs == 0 && st.Rejected == 1,
		"priority counters evictedRefs=%d dup=%d rejected=%d want 1/0/1", st.EvictedRefs, st.DuplicateRefs, st.Rejected)
	checkErrIs(h.ValidateRef(7, 0), impl.ErrEntryEvicted, "repeat conflict stays evicted class")
	check(h.BeginBlock(8) == nil, "begin block 8")
	checkErrIs(h.ValidateRef(8, 0), impl.ErrEntryEvicted, "fresh block sees evicted")

	// Not-ready defers without occupying the per-block slot, then accepts.
	n := newGate()
	for i := 0; i < 3; i++ {
		_, err := n.Insert(fmt.Sprintf("n%d", i), "v")
		check(err == nil, "notready seed %d: %v", i, err)
	}
	check(n.BeginBlock(1) == nil, "begin notready block")
	checkErrIs(n.ValidateRef(1, 0), impl.ErrRefNotReady, "index 0 deferred")
	check(n.Stats().NotReadyRefs == 1, "NotReadyRefs=%d want 1", n.Stats().NotReadyRefs)
	check(n.SetDecodeInsertCount(3) == nil, "decode all")
	check(n.ValidateRef(1, 0) == nil, "deferred index accepted after watermark")
	checkErrIs(n.ValidateRef(1, 0), impl.ErrDuplicateIndex, "now recorded, second ref duplicate")
}

// section 4: 128 concurrent opens -> exactly 64 success and 64 explicit limit.
func sectionBlockCapConcurrency(rounds int) {
	fmt.Printf("== S4 blocked-stream cap 64 under 128-way open burst x%d ==\n", rounds)
	for round := 0; round < rounds; round++ {
		g := newGate()
		const workers = 128
		start := make(chan struct{})
		results := make(chan error, workers)
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				results <- g.BeginBlock(uint64(i + 1))
			}(i)
		}
		close(start)
		wg.Wait()
		close(results)
		opened, limited, other := 0, 0, 0
		for err := range results {
			switch {
			case err == nil:
				opened++
			case errors.Is(err, impl.ErrBlockedStreamLimit):
				limited++
			default:
				other++
				check(false, "round %d unexpected BeginBlock error %v", round, err)
			}
		}
		check(opened == 64 && limited == 64 && other == 0,
			"round %d opens=%d limited=%d other=%d want 64/64/0", round, opened, limited, other)
		check(g.BlockedCount() == 64, "round %d BlockedCount=%d want 64", round, g.BlockedCount())
		check(g.Stats().PeakBlocked == 64, "round %d PeakBlocked=%d want 64", round, g.Stats().PeakBlocked)

		// Release every slot via the streams that actually opened: they are a
		// subset of 1..128; ending all 1..128 is safe because non-open ones
		// return ErrBlockNotOpen and must not disturb the 64 open ones.
		released := 0
		for stream := uint64(1); stream <= 128; stream++ {
			if g.EndBlock(stream) == nil {
				released++
			}
		}
		check(released == 64 && g.BlockedCount() == 0, "round %d released=%d blocked=%d want 64/0", round, released, g.BlockedCount())
		check(g.BeginBlock(1000) == nil && g.EndBlock(1000) == nil, "slot reusable after release")
	}

	// A configured lower ceiling (8) is respected while the hard ceiling stays 64.
	small := impl.NewQpackDynamicTableGate(impl.QpackConfig{Capacity: 4096, MaxBlockedStreams: 8})
	check(small.Config().MaxBlockedStreams == 8, "configured ceiling 8 kept, got %d", small.Config().MaxBlockedStreams)
	var wg sync.WaitGroup
	var okN, limitN int64
	start := make(chan struct{})
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			err := small.BeginBlock(uint64(i + 1))
			switch {
			case err == nil:
				atomic.AddInt64(&okN, 1)
			case errors.Is(err, impl.ErrBlockedStreamLimit):
				atomic.AddInt64(&limitN, 1)
			default:
				check(false, "ceiling-8 burst unexpected err %v", err)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	check(okN == 8 && limitN == 24, "ceiling-8 burst ok=%d limited=%d want 8/24", okN, limitN)
	check(small.BlockedCount() == 8, "ceiling-8 BlockedCount=%d want 8", small.BlockedCount())
}

// section 5: 128-way concurrent insert/query linearization, unique indices and
// no lost counts, repeated across rounds plus a larger churn run.
func sectionConcurrentLinearization(rounds int, long bool) {
	fmt.Printf("== S5 128-way concurrent insert/query linearization x%d (long=%v) ==\n", rounds, long)
	for round := 0; round < rounds; round++ {
		g := newGate()
		const workers = 128
		type outcome struct {
			index      uint64
			insertErr  error
			resolveErr error
			resolved   impl.QpackEntry
		}
		results := make(chan outcome, workers)
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				entry, err := g.Insert(fmt.Sprintf("k%03d", i), fmt.Sprintf("v%03d", i))
				if err != nil {
					results <- outcome{insertErr: err}
					return
				}
				resolved, resolveErr := g.Resolve(entry.Index)
				results <- outcome{index: entry.Index, resolved: resolved, resolveErr: resolveErr}
			}(i)
		}
		wg.Wait()
		close(results)
		seen := make(map[uint64]bool, workers)
		for res := range results {
			check(res.insertErr == nil, "round %d concurrent insert error %v", round, res.insertErr)
			if res.insertErr != nil {
				continue
			}
			check(!seen[res.index], "round %d duplicate absolute index %d", round, res.index)
			seen[res.index] = true
			if res.resolveErr != nil {
				check(errors.Is(res.resolveErr, impl.ErrEntryEvicted), "round %d Resolve(%d) unexpected %v", round, res.index, res.resolveErr)
				continue
			}
			check(res.resolved.Index == res.index, "round %d resolved index mismatch", round)
		}
		check(len(seen) == workers && g.InsertCount() == workers, "round %d unique=%d IC=%d want 128/128", round, len(seen), g.InsertCount())
		st := g.Stats()
		check(st.Inserted == 128 && st.Evicted == 26 && st.Entries == 102 && st.UsedBytes == 4080,
			"round %d stats %+v want Inserted128 Evicted26 Entries102 Used4080", round, st)
		for i := uint64(0); i < 26; i++ {
			checkErrIs(resolveErr(g, i), impl.ErrEntryEvicted, "round %d prefix evict %d", round, i)
		}
		for i := uint64(26); i < 128; i++ {
			_, err := g.Resolve(i)
			check(err == nil, "round %d live index %d: %v", round, i, err)
		}
	}

	// Heavy unique-index churn: many more inserts than the table can hold, all
	// indices must be unique and the insertion counter must not lose updates.
	g := newGate()
	const workers = 128
	perWorker := 64
	total := workers * perWorker
	var collectedMu sync.Mutex
	collected := make([]uint64, 0, total)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				entry, err := g.Insert(fmt.Sprintf("w%02d-j%03d", w, j), "payload")
				check(err == nil, "heavy insert w=%d j=%d: %v", w, j, err)
				if err == nil {
					collectedMu.Lock()
					collected = append(collected, entry.Index)
					collectedMu.Unlock()
				}
			}
		}(w)
	}
	wg.Wait()
	unique := make(map[uint64]struct{}, total)
	for _, idx := range collected {
		unique[idx] = struct{}{}
	}
	check(len(collected) == total && len(unique) == total,
		"heavy churn collected=%d unique=%d total=%d (duplicate/lost index)", len(collected), len(unique), total)
	check(g.InsertCount() == uint64(total) && g.Stats().Inserted == uint64(total),
		"heavy IC=%d stats.Inserted=%d want %d", g.InsertCount(), g.Stats().Inserted, total)
	check(g.Len() == g.Stats().Entries && g.UsedBytes() == g.Stats().UsedBytes, "gauge consistency")

	// Concurrent decode advancement and 64-block validated references on the
	// surviving live window must stay clean.
	check(g.SetDecodeInsertCount(g.InsertCount()) == nil, "decode all after churn")
	base := g.Stats().Evicted
	check(g.Stats().Entries >= 2, "heavy table has >=2 live entries, got %d", g.Stats().Entries)
	errs := make(chan error, 64)
	var vwg sync.WaitGroup
	for i := 0; i < 64; i++ {
		vwg.Add(1)
		go func(i int) {
			defer vwg.Done()
			stream := uint64(i + 1)
			if err := g.BeginBlock(stream); err != nil {
				errs <- err
				return
			}
			if err := g.ValidateRef(stream, base); err != nil {
				errs <- err
				return
			}
			if err := g.ValidateRef(stream, base+1); err != nil {
				errs <- err
				return
			}
			errs <- g.EndBlock(stream)
		}(i)
	}
	vwg.Wait()
	close(errs)
	for err := range errs {
		check(err == nil, "concurrent validate after churn: %v", err)
	}
	check(g.BlockedCount() == 0, "blocks drained=%d want 0", g.BlockedCount())
	st := g.Stats()
	check(st.Rejected == 0 && st.DuplicateRefs == 0, "clean concurrent validate stats rejected=%d dup=%d", st.Rejected, st.DuplicateRefs)

	if long {
		// Extended interleaved insert + decode + snapshot churn with a monotonic
		// watermark sampler.
		runLongChurn()
	}
}

func runLongChurn() {
	fmt.Println("== S5b long interleaved churn (insert/decode/snapshot/stats) ==")
	g := newGate()
	var stop int32
	var samplerWg sync.WaitGroup
	samplerWg.Add(1)
	go func() {
		defer samplerWg.Done()
		prev := uint64(0)
		for atomic.LoadInt32(&stop) == 0 {
			cur := g.DecodeInsertCount()
			if cur < prev {
				check(false, "decode watermark regressed %d -> %d", prev, cur)
				return
			}
			prev = cur
			runtime.Gosched()
		}
	}()
	var wg sync.WaitGroup
	for w := 0; w < 16; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				_, err := g.Insert(fmt.Sprintf("long-%d-%d", w, j), "value")
				if err != nil {
					check(false, "long insert: %v", err)
					return
				}
				if j%7 == 0 {
					_ = g.SetDecodeInsertCount(g.InsertCount())
				}
				if j%13 == 0 {
					if _, err := g.Snapshot(); err != nil {
						check(false, "long snapshot: %v", err)
						return
					}
				}
				_ = g.Stats()
			}
		}(w)
	}
	wg.Wait()
	atomic.StoreInt32(&stop, 1)
	samplerWg.Wait()
	check(g.DecodeInsertCount() == g.InsertCount() || g.DecodeInsertCount() <= g.InsertCount(), "watermark within ledger")
}

// section 6: snapshot mutation fuzz and atomic rollback plus blind spot 3.
func sectionSnapshotTransaction() {
	fmt.Println("== S6 snapshot checksum fuzz, atomic rollback and restore ledger (blind spot 3) ==")
	g := newGate()
	big := repeatByte(991, 'x') // 1024 each
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		_, err := g.Insert(name, big) // indices 0..4; after 5, index 0 evicted
		check(err == nil, "snap seed %s: %v", name, err)
	}
	check(g.SetDecodeInsertCount(5) == nil, "decode 5")
	check(g.BeginBlock(1) == nil, "snap begin 1")
	check(g.ValidateRef(1, 1) == nil, "block1 refs 1")
	check(g.ValidateRef(1, 4) == nil, "block1 refs 4")
	_, err := g.Insert("f", big) // index5 evicts index1 -> block1 holds a since-evicted ref
	check(err == nil, "snap seed f: %v", err)
	check(g.ValidateRef(1, 1) != nil, "post-eviction re-ref rejected")
	check(g.BeginBlock(2) == nil, "snap begin 2")
	check(g.ValidateRef(2, 2) == nil, "block2 refs 2")
	check(g.ValidateRef(2, 3) == nil, "block2 refs 3")

	before := g.Stats()
	good, err := g.Snapshot()
	check(err == nil && len(good) > 64, "snapshot produced %d bytes err=%v", len(good), err)

	rng := rand.New(rand.NewSource(20261209))
	corruptRejected := 0
	for i := 0; i < 300; i++ {
		bad := append([]byte(nil), good...)
		pos := rng.Intn(len(bad))
		bad[pos] ^= byte(1 + rng.Intn(255))
		if errors.Is(g.Restore(bad), impl.ErrBadSnapshot) {
			corruptRejected++
		} else {
			check(false, "flipped-byte case %d (pos %d) not rejected as ErrBadSnapshot", i, pos)
		}
		check(reflect.DeepEqual(g.Stats(), before), "state changed after failed flip restore case %d", i)
	}
	check(corruptRejected == 300, "byte-flip rejections=%d want 300", corruptRejected)

	truncRejected := 0
	badPayloads := [][]byte{nil, {}, []byte("not-a-snapshot"), []byte("QPACKGT1")}
	for _, bad := range badPayloads {
		if errors.Is(g.Restore(bad), impl.ErrBadSnapshot) {
			truncRejected++
		} else {
			check(false, "garbage payload rejected")
		}
		check(reflect.DeepEqual(g.Stats(), before), "state changed after garbage restore")
	}
	for i := 0; i < 200; i++ {
		length := rng.Intn(len(good))
		bad := good[:length]
		if errors.Is(g.Restore(bad), impl.ErrBadSnapshot) {
			truncRejected++
		} else {
			check(false, "truncation len=%d not rejected", length)
		}
		check(reflect.DeepEqual(g.Stats(), before), "state changed after truncated restore len=%d", length)
	}
	check(truncRejected == 204, "trunc/garbage rejections=%d want 204", truncRejected)

	// Original ledgers still intact after all failed restores.
	checkErrIs(g.ValidateRef(1, 4), impl.ErrDuplicateIndex, "block1 ledger survives rollback (ref 4 duplicate)")
	checkErrIs(g.ValidateRef(1, 1), impl.ErrEntryEvicted, "block1 evicted-ref classification survives")
	checkErrIs(g.ValidateRef(2, 2), impl.ErrDuplicateIndex, "block2 ledger survives rollback")

	// Successful atomic replace into a gate with a different (smaller) config.
	target := impl.NewQpackDynamicTableGate(impl.QpackConfig{Capacity: 128, MaxBlockedStreams: 3})
	_, _ = target.Insert("old", "value")
	check(target.BeginBlock(7) == nil, "target pre-existing block 7")
	check(target.Restore(good) == nil, "restore good snapshot into target")
	check(target.Config().Capacity == 4096 && target.Config().MaxBlockedStreams == 64,
		"restored config=%+v want {4096 64}", target.Config())
	check(reflect.DeepEqual(target.Stats(), before), "restored Stats()=%+v want %+v", target.Stats(), before)
	check(target.BlockedCount() == 2, "restored blocked=%d want 2", target.BlockedCount())
	checkErrIs(resolveErr(target, 0), impl.ErrEntryEvicted, "restored index0 evicted")
	checkErrIs(resolveErr(target, 1), impl.ErrEntryEvicted, "restored index1 evicted (ledger watermark)")
	entry2, err := target.Resolve(2)
	check(err == nil && entry2.Name == "c", "restored index2 = %+v err=%v want c", entry2, err)
	checkErrIs(resolveErr(target, 6), impl.ErrIndexOutOfRange, "restored index6 out of range")
	checkErrIs(target.ValidateRef(1, 4), impl.ErrDuplicateIndex, "restored block1 ledger duplicate still enforced")
	checkErrIs(target.ValidateRef(1, 1), impl.ErrEntryEvicted, "restored block1 conflict priority")
	checkErrIs(target.ValidateRef(2, 2), impl.ErrDuplicateIndex, "restored block2 ledger duplicate")
	check(target.ValidateRef(2, 4) == nil, "restored block2 accepts new live ref 4")
	check(target.EndBlock(1) == nil && target.EndBlock(2) == nil, "restored blocks close")
	next, err := target.Insert("after-restore", "x")
	check(err == nil && next.Index == 6, "post-restore insert index=%d want 6", next.Index)

	// Empty snapshot round trip replaces a dirty gate.
	empty := newGate()
	emptyData, err := empty.Snapshot()
	check(err == nil, "empty snapshot")
	dirty := newGate()
	_, _ = dirty.Insert("dirty", "state")
	check(dirty.BeginBlock(99) == nil, "dirty block")
	check(dirty.Restore(emptyData) == nil, "restore empty snapshot")
	check(dirty.InsertCount() == 0 && dirty.Len() == 0 && dirty.BlockedCount() == 0,
		"empty restore state IC=%d len=%d blocked=%d", dirty.InsertCount(), dirty.Len(), dirty.BlockedCount())
}

// section 7: latency sampling, including contended 128-way access.
func sectionLatency() {
	fmt.Println("== S7 insert/query latency sampling (p99 budget 5ms) ==")
	// Sequential insert+resolve, same shape as the contract test.
	seq := make([]time.Duration, 0, 200)
	g := newGate()
	for i := 0; i < 200; i++ {
		start := time.Now()
		entry, err := g.Insert(fmt.Sprintf("k%03d", i), repeatByte(8, 'v'))
		if err != nil {
			check(false, "seq insert %d: %v", i, err)
			continue
		}
		_, _ = g.Resolve(entry.Index)
		seq = append(seq, time.Since(start))
	}
	reportLatency("sequential insert+resolve", seq)

	// Contended query path: 128 workers hammer Resolve on a fully decoded,
	// fully resident 100-entry table.
	qg := newGate()
	for i := 0; i < 100; i++ {
		_, err := qg.Insert(fmt.Sprintf("k%04d", i), "v") // size 34..35? name 5 for i>=100? i<100 -> k0000 =5 chars => 38
		check(err == nil, "query seed %d: %v", i, err)
	}
	check(qg.SetDecodeInsertCount(100) == nil, "query decode")
	var mu sync.Mutex
	qSamples := make([]time.Duration, 0, 128*2000)
	var wg sync.WaitGroup
	for w := 0; w < 128; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			local := make([]time.Duration, 0, 2000)
			for j := 0; j < 2000; j++ {
				idx := uint64((w*7 + j) % 100)
				start := time.Now()
				_, err := qg.Resolve(idx)
				local = append(local, time.Since(start))
				if err != nil {
					check(false, "contended Resolve(%d): %v", idx, err)
					return
				}
			}
			mu.Lock()
			qSamples = append(qSamples, local...)
			mu.Unlock()
		}(w)
	}
	wg.Wait()
	reportLatency("128-way contended Resolve", qSamples)

	// Contended mixed insert+resolve with eviction churn.
	mg := newGate()
	mSamples := make([]time.Duration, 0, 128*300)
	for w := 0; w < 128; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			local := make([]time.Duration, 0, 300)
			for j := 0; j < 300; j++ {
				start := time.Now()
				entry, err := mg.Insert(fmt.Sprintf("m-%d-%d", w, j), repeatByte(8, 'v'))
				if err != nil {
					check(false, "contended insert w=%d j=%d: %v", w, j, err)
					return
				}
				_, rerr := mg.Resolve(entry.Index)
				if rerr != nil && !errors.Is(rerr, impl.ErrEntryEvicted) {
					check(false, "contended resolve w=%d j=%d: %v", w, j, rerr)
					return
				}
				local = append(local, time.Since(start))
			}
			mu.Lock()
			mSamples = append(mSamples, local...)
			mu.Unlock()
		}(w)
	}
	wg.Wait()
	reportLatency("128-way contended insert+resolve", mSamples)
}

// section 8: mixed workload stability and goroutine hygiene.
func sectionStability() {
	fmt.Println("== S8 mixed workload stability / goroutine hygiene ==")
	runtime.GC()
	baseGoroutines := runtime.NumGoroutine()
	g := newGate()
	var wg sync.WaitGroup
	for w := 0; w < 32; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			stream := uint64(w + 1)
			if err := g.BeginBlock(stream); err != nil {
				check(false, "stability begin %d: %v", stream, err)
				return
			}
			for j := 0; j < 1000; j++ {
				entry, err := g.Insert(fmt.Sprintf("s-%d-%d", w, j), "value")
				if err != nil {
					check(false, "stability insert: %v", err)
					return
				}
				if j%3 == 0 {
					_ = g.SetDecodeInsertCount(g.InsertCount())
				}
				if j%5 == 0 {
					if err := g.ValidateRef(stream, entry.Index); err != nil && !errors.Is(err, impl.ErrRefNotReady) && !errors.Is(err, impl.ErrEntryEvicted) && !errors.Is(err, impl.ErrDuplicateIndex) {
						check(false, "stability validate: %v", err)
						return
					}
				}
				if j%17 == 0 {
					if _, err := g.Snapshot(); err != nil {
						check(false, "stability snapshot: %v", err)
						return
					}
				}
				_ = g.Stats()
			}
			if err := g.EndBlock(stream); err != nil {
				check(false, "stability end %d: %v", stream, err)
			}
		}(w)
	}
	wg.Wait()
	runtime.GC()
	time.Sleep(100 * time.Millisecond)
	afterGoroutines := runtime.NumGoroutine()
	check(g.BlockedCount() == 0, "stability blocked=%d want 0", g.BlockedCount())
	check(afterGoroutines <= baseGoroutines+4, "goroutine leak: before=%d after=%d", baseGoroutines, afterGoroutines)
	fmt.Printf("  [stability] goroutines before=%d after=%d final IC=%d entries=%d\n",
		baseGoroutines, afterGoroutines, g.InsertCount(), g.Len())
}

// section 9: concurrent snapshot/restore transactions interleaved with inserts
// and block users. Every Restore either replaces the whole state with a valid
// golden snapshot or fails atomically; the gate must stay race-free and never
// deadlock.
func sectionConcurrentSnapshotRestore() {
	fmt.Println("== S9 concurrent snapshot/restore transaction interleaving ==")
	golden := newGate()
	for i := 0; i < 100; i++ {
		_, err := golden.Insert("k", "v") // size 34; 100 entries = 3400 bytes, all resident
		check(err == nil, "golden seed %d: %v", i, err)
	}
	check(golden.SetDecodeInsertCount(100) == nil, "golden decode")
	for stream := uint64(1); stream <= 64; stream++ {
		check(golden.BeginBlock(stream) == nil, "golden begin %d", stream)
		check(golden.ValidateRef(stream, stream-1) == nil, "golden block %d ref %d", stream, stream-1)
		check(golden.ValidateRef(stream, (stream+49)%100) == nil, "golden block %d second ref", stream)
	}
	goldenStats := golden.Stats()
	good, err := golden.Snapshot()
	check(err == nil, "golden snapshot: %v", err)
	corrupt := append([]byte(nil), good...)
	corrupt[len(corrupt)/2] ^= 0xff

	g := newGate()
	check(g.Restore(good) == nil, "prime gate from golden")
	check(reflect.DeepEqual(g.Stats(), goldenStats), "primed stats match golden")

	var wg sync.WaitGroup
	// Insert churners: their entries may evict golden prefix indices.
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				if _, err := g.Insert(fmt.Sprintf("cx-%d-%d", w, j), "payload"); err != nil {
					check(false, "S9 insert: %v", err)
					return
				}
				_ = g.Stats()
			}
		}(w)
	}
	// Valid-snapshot restorers: repeatedly swap the whole golden state back.
	for r := 0; r < 2; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				if err := g.Restore(good); err != nil {
					check(false, "S9 valid restore: %v", err)
					return
				}
			}
		}()
	}
	// Corrupt-snapshot restorers: every call must fail with ErrBadSnapshot and
	// never mutate the gate.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 50; j++ {
			if !errors.Is(g.Restore(corrupt), impl.ErrBadSnapshot) {
				check(false, "S9 corrupt restore not rejected on iteration %d", j)
				return
			}
		}
	}()
	// Snapshotters: concurrent copies must always succeed.
	for s := 0; s < 2; s++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				if _, err := g.Snapshot(); err != nil {
					check(false, "S9 snapshot: %v", err)
					return
				}
			}
		}()
	}
	// Block users: one worker per golden stream, exercising resolve and a
	// stable index-0 reference that may be accepted, duplicated or evicted.
	for stream := uint64(1); stream <= 64; stream++ {
		wg.Add(1)
		go func(stream uint64) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if _, err := g.Resolve(0); err != nil && !errors.Is(err, impl.ErrEntryEvicted) {
					check(false, "S9 Resolve(0) stream %d: %v", stream, err)
					return
				}
				switch err := g.ValidateRef(stream, 0); {
				case err == nil, errors.Is(err, impl.ErrDuplicateIndex), errors.Is(err, impl.ErrEntryEvicted):
				default:
					check(false, "S9 ValidateRef stream %d: %v", stream, err)
					return
				}
				_ = g.BlockedCount()
			}
		}(stream)
	}
	wg.Wait()

	// Final deterministic transaction: restore golden and verify the complete
	// state, including all 64 block ledgers, is back exactly.
	check(g.Restore(good) == nil, "final golden restore")
	check(reflect.DeepEqual(g.Stats(), goldenStats), "final stats equal golden")
	check(g.BlockedCount() == 64, "S9 blocked=%d want 64", g.BlockedCount())
	for stream := uint64(1); stream <= 64; stream++ {
		checkErrIs(g.ValidateRef(stream, stream-1), impl.ErrDuplicateIndex, "S9 golden ledger stream %d", stream)
	}
}

func main() {
	rounds := flag.Int("rounds", 20, "concurrency burst rounds")
	long := flag.Bool("long", false, "enable extended churn")
	budget := flag.Duration("p99-budget", 5*time.Millisecond, "p99 latency assertion budget")
	flag.Parse()
	p99Budget = *budget

	start := time.Now()
	sectionCapacityFIFO()
	sectionZeroCapacityContinuation()
	sectionRefLedger()
	sectionBlockCapConcurrency(*rounds)
	sectionConcurrentLinearization(*rounds, *long)
	sectionSnapshotTransaction()
	sectionConcurrentSnapshotRestore()
	sectionLatency()
	sectionStability()

	fmt.Printf("\nqpack_probe finished in %s: checks=%d failures=%d\n", time.Since(start), checkCount.Load(), failCount.Load())
	if failCount.Load() != 0 {
		fmt.Println("PROBE_FAILED")
		os.Exit(1)
	}
	fmt.Println("PROBE_OK")
}
