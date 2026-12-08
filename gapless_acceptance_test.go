package task

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func accRamp(start, count int64) []float64 {
	out := make([]float64, count)
	for i := range out {
		out[i] = float64(start + int64(i))
	}
	return out
}

// accBuildStream assembles the full decoded stream layout: priming markers,
// the canonical media ramp and trailing padding markers. Marker ranges are
// disjoint and never contain zero, so inserted silence/noise is visible.
func accBuildStream(primingCount, mediaCount, paddingCount int, mediaBase float64) []float64 {
	stream := make([]float64, 0, primingCount+mediaCount+paddingCount)
	for i := 0; i < primingCount; i++ {
		stream = append(stream, -float64(1_000_000+i))
	}
	for i := 0; i < mediaCount; i++ {
		stream = append(stream, mediaBase+float64(i))
	}
	for i := 0; i < paddingCount; i++ {
		stream = append(stream, float64(9_000_000+i))
	}
	return stream
}

func accChunkStrategies(seed int64, total int) [][]int {
	rng := rand.New(rand.NewSource(seed))
	fixedSizes := []int{1, 2, 3, 7, 16, 64, 128, 199, 200, 201, 256, 1000, 4096, 1 << 20}
	strategies := make([][]int, 0, len(fixedSizes)+1)
	for _, size := range fixedSizes {
		strategies = append(strategies, accFixedChunks(total, size))
	}
	var randomChunks []int
	pos := 0
	for pos < total {
		size := 1 + rng.Intn(97)
		if pos+size > total {
			size = total - pos
		}
		randomChunks = append(randomChunks, size)
		pos += size
	}
	strategies = append(strategies, randomChunks)
	return strategies
}

func accFixedChunks(total, chunkSize int) []int {
	chunks := make([]int, 0, total/chunkSize+1)
	for pos := 0; pos < total; pos += chunkSize {
		end := pos + chunkSize
		if end > total {
			end = total
		}
		chunks = append(chunks, end-pos)
	}
	return chunks
}

func accPushChunks(t *testing.T, g *GaplessPrimingTrim, id string, stream []float64, chunks []int) {
	t.Helper()
	pos := 0
	for _, size := range chunks {
		if size <= 0 {
			continue
		}
		end := pos + size
		if end > len(stream) {
			end = len(stream)
		}
		report, err := g.Push(id, stream[pos:end])
		if err != nil {
			t.Fatalf("Push chunk %d:%d failed: %v", pos, end, err)
		}
		if report.Input != end-pos {
			t.Fatalf("report input %d want %d", report.Input, end-pos)
		}
		pos = end
		if pos == len(stream) {
			break
		}
	}
	if pos != len(stream) {
		t.Fatalf("chunks consumed %d of %d", pos, len(stream))
	}
}

func accBaseConfig() TrimConfig {
	return TrimConfig{MaxTracks: 16, MaxEditEntries: 16, MaxDelaySamples: 4096, MaxPadSamples: 4096}
}

func accRegister(t *testing.T, g *GaplessPrimingTrim, spec TrackSpec) {
	t.Helper()
	if err := g.RegisterTrack(spec); err != nil {
		t.Fatalf("RegisterTrack(%q): %v", spec.ID, err)
	}
}

// TestAcceptanceBufferSizeInvariant sweeps every chunking strategy around the
// priming boundary and asserts the presented media is exactly the canonical
// range with precisely DeclaredSamples samples, independent of buffer size.
func TestAcceptanceBufferSizeInvariant(t *testing.T) {
	cases := []struct {
		name     string
		priming  int
		declared int64
		padding  int
	}{
		{name: "tiny", priming: 0, declared: 5, padding: 0},
		{name: "priming200", priming: 200, declared: 5000, padding: 50},
		{name: "boundary", priming: 199, declared: 4096, padding: 37},
		{name: "maxlimits", priming: 4096, declared: 12345, padding: 4096},
		{name: "nopad", priming: 200, declared: 10000, padding: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stream := accBuildStream(tc.priming, int(tc.declared), tc.padding, 2_000_000)
			canonical := accRamp(2_000_000, tc.declared)
			for strategyIndex, chunks := range accChunkStrategies(1000+tc.declared, len(stream)) {
				g := NewGaplessPrimingTrim(accBaseConfig())
				spec := TrackSpec{
					ID:              "t",
					DeclaredSamples: tc.declared,
					PrimingSamples:  tc.priming,
					PaddingSamples:  tc.padding,
					HasDelayInfo:    true,
				}
				accRegister(t, g, spec)
				accPushChunks(t, g, "t", stream, chunks)
				summary, err := g.FinishTrack("t")
				if err != nil {
					t.Fatalf("finish strategy %d: %v", strategyIndex, err)
				}
				if !summary.Matched || summary.Presented != tc.declared || summary.Declared != tc.declared {
					t.Fatalf("summary %+v", summary)
				}
				got, err := g.Presented("t")
				if err != nil {
					t.Fatalf("presented: %v", err)
				}
				if int64(len(got)) != tc.declared {
					t.Fatalf("strategy %d length = %d want %d (chunks %v)", strategyIndex, len(got), tc.declared, chunks)
				}
				for i := range canonical {
					if got[i] != canonical[i] {
						t.Fatalf("strategy %d sample %d = %v want %v (chunks %v)", strategyIndex, i, got[i], canonical[i], chunks)
					}
				}
			}
		})
	}
}

// TestAcceptanceSeamHasNoSilence models two encoded segments played end to
// end, each carrying ~200 priming and dozens of padding samples. The joined
// presentation must equal the concatenation of the two media ramps with zero
// inserted silence at the junction, for every chunk size.
func TestAcceptanceSeamHasNoSilence(t *testing.T) {
	const (
		priming = 200
		padding = 47
		d1      = 5000
		d2      = 3000
	)
	segments := []struct {
		id       string
		declared int64
		base     float64
	}{
		{id: "seg-a", declared: d1, base: 2_000_000},
		{id: "seg-b", declared: d2, base: 3_000_000},
	}
	for _, chunkSize := range []int{1, 2, 5, 37, 100, 199, 200, 201, 256, 1024, 4096} {
		g := NewGaplessPrimingTrim(TrimConfig{MaxTracks: 8, MaxEditEntries: 8, MaxDelaySamples: 4096, MaxPadSamples: 4096})
		var joined []float64
		var want []float64
		for _, seg := range segments {
			stream := accBuildStream(priming, int(seg.declared), padding, seg.base)
			chunks := accFixedChunks(len(stream), chunkSize)
			spec := TrackSpec{
				ID: seg.id, DeclaredSamples: seg.declared, PrimingSamples: priming,
				PaddingSamples: padding, HasDelayInfo: true,
			}
			accRegister(t, g, spec)
			accPushChunks(t, g, seg.id, stream, chunks)
			if _, err := g.FinishTrack(seg.id); err != nil {
				t.Fatalf("finish %s: %v", seg.id, err)
			}
			got, err := g.Presented(seg.id)
			if err != nil {
				t.Fatalf("presented %s: %v", seg.id, err)
			}
			joined = append(joined, got...)
			want = append(want, accRamp(int64(seg.base), seg.declared)...)
		}
		if len(joined) != len(want) || int64(len(joined)) != d1+d2 {
			t.Fatalf("chunk %d joined length = %d want %d", chunkSize, len(joined), d1+d2)
		}
		for i := range want {
			if joined[i] != want[i] {
				t.Fatalf("chunk %d joined sample %d = %v want %v", chunkSize, i, joined[i], want[i])
			}
		}
		zeroInWindow := 0
		for i := d1 - 256; i < d1+256 && i < len(joined); i++ {
			if i >= 0 && joined[i] == 0 {
				zeroInWindow++
			}
		}
		if zeroInWindow != 0 {
			t.Fatalf("chunk %d seam window contains %d zero samples", chunkSize, zeroInWindow)
		}
	}
}

// TestAcceptanceEditOverlapExact sweeps overlap widths and checks the previous
// segment is clipped by exactly the overlap length, never swallowed whole.
func TestAcceptanceEditOverlapExact(t *testing.T) {
	for _, overlap := range []int64{1, 2, 10, 50, 199, 200, 201, 500} {
		const firstDuration = int64(600)
		secondStart := firstDuration - overlap
		secondDuration := int64(500)
		mediaLength := secondStart + secondDuration
		if mediaLength <= 0 {
			continue
		}
		g := NewGaplessPrimingTrim(TrimConfig{MaxTracks: 2, MaxEditEntries: 8, MaxDelaySamples: 16, MaxPadSamples: 16})
		spec := TrackSpec{
			ID:              "t",
			DeclaredSamples: mediaLength,
			HasDelayInfo:    true,
			EditList: []EditEntry{
				{MediaStart: 0, Duration: firstDuration},
				{MediaStart: secondStart, Duration: secondDuration},
			},
		}
		accRegister(t, g, spec)
		if _, err := g.Push("t", accRamp(0, mediaLength)); err != nil {
			t.Fatalf("overlap %d push: %v", overlap, err)
		}
		summary, err := g.FinishTrack("t")
		if err != nil {
			t.Fatalf("overlap %d finish: %v", overlap, err)
		}
		if !summary.Matched || summary.Presented != mediaLength {
			t.Fatalf("overlap %d summary %+v", overlap, summary)
		}
		got, err := g.Presented("t")
		if err != nil {
			t.Fatalf("overlap %d presented: %v", overlap, err)
		}
		naiveLength := firstDuration + secondDuration
		actualClip := naiveLength - int64(len(got))
		if actualClip != overlap {
			t.Fatalf("overlap %d clip delta: clipped %d want %d (output len %d)", overlap, actualClip, overlap, len(got))
		}
		want := append(accRamp(0, secondStart), accRamp(secondStart, secondDuration)...)
		if len(got) != len(want) {
			t.Fatalf("overlap %d length %d want %d", overlap, len(got), len(want))
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("overlap %d sample %d = %v want %v", overlap, i, got[i], want[i])
			}
		}
	}
}

// TestAcceptanceEditGapsAndChains checks exact zero gaps plus chained and
// duplicate overlaps resolving to a continuous exact timeline.
func TestAcceptanceEditGapsAndChains(t *testing.T) {
	g := NewGaplessPrimingTrim(accBaseConfig())
	spec := TrackSpec{
		ID:              "gaps",
		DeclaredSamples: 100,
		HasDelayInfo:    true,
		EditList: []EditEntry{
			{MediaStart: 0, Duration: 40},
			{Gap: true, Duration: 7},
			{MediaStart: 40, Duration: 30},
			{Gap: true, Duration: 3},
			{MediaStart: 70, Duration: 30},
		},
	}
	accRegister(t, g, spec)
	if _, err := g.Push("gaps", accRamp(0, 100)); err != nil {
		t.Fatal(err)
	}
	if _, err := g.FinishTrack("gaps"); err != nil {
		t.Fatal(err)
	}
	got, err := g.Presented("gaps")
	if err != nil {
		t.Fatal(err)
	}
	want := make([]float64, 0, 110)
	want = append(want, accRamp(0, 40)...)
	want = append(want, make([]float64, 7)...)
	want = append(want, accRamp(40, 30)...)
	want = append(want, make([]float64, 3)...)
	want = append(want, accRamp(70, 30)...)
	if len(got) != len(want) {
		t.Fatalf("gap timeline len %d want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("gap timeline sample %d = %v want %v", i, got[i], want[i])
		}
	}

	g2 := NewGaplessPrimingTrim(accBaseConfig())
	chain := TrackSpec{
		ID:              "chain",
		DeclaredSamples: 100,
		HasDelayInfo:    true,
		EditList: []EditEntry{
			{MediaStart: 0, Duration: 60},
			{MediaStart: 50, Duration: 30},
			{MediaStart: 70, Duration: 30},
			{MediaStart: 70, Duration: 30},
		},
	}
	accRegister(t, g2, chain)
	if _, err := g2.Push("chain", accRamp(0, 100)); err != nil {
		t.Fatal(err)
	}
	if _, err := g2.FinishTrack("chain"); err != nil {
		t.Fatal(err)
	}
	chainGot, err := g2.Presented("chain")
	if err != nil {
		t.Fatal(err)
	}
	if len(chainGot) != 100 {
		t.Fatalf("chain len = %d want 100", len(chainGot))
	}
	for i := 0; i < 100; i++ {
		if chainGot[i] != float64(i) {
			t.Fatalf("chain sample %d = %v want %d", i, chainGot[i], i)
		}
	}
}

// TestAcceptanceBoundaries exercises nil/empty input, malformed snapshots and
// out-of-range edit references; none may panic or corrupt state.
func TestAcceptanceBoundaries(t *testing.T) {
	g := NewGaplessPrimingTrim(accBaseConfig())
	accRegister(t, g, TrackSpec{ID: "nil", DeclaredSamples: 0, HasDelayInfo: true})
	if report, err := g.Push("nil", nil); err != nil || report.Input != 0 || report.Accepted != 0 {
		t.Fatalf("nil push report=%+v err=%v", report, err)
	}
	if report, err := g.Push("nil", []float64{}); err != nil || report.Accepted != 0 {
		t.Fatalf("empty push report=%+v err=%v", report, err)
	}
	summary, err := g.FinishTrack("nil")
	if err != nil || !summary.Matched || summary.Presented != 0 {
		t.Fatalf("zero-length track finish summary=%+v err=%v", summary, err)
	}
	if got, err := g.Presented("nil"); err != nil || len(got) != 0 {
		t.Fatalf("zero-length presented got=%v err=%v", got, err)
	}

	g2 := NewGaplessPrimingTrim(accBaseConfig())
	accRegister(t, g2, TrackSpec{
		ID: "oob", DeclaredSamples: 10, HasDelayInfo: true,
		EditList: []EditEntry{{MediaStart: 0, Duration: 10}, {MediaStart: 5, Duration: 100}},
	})
	if _, err := g2.Push("oob", accRamp(0, 10)); err != nil {
		t.Fatal(err)
	}
	if _, err := g2.FinishTrack("oob"); err != ErrAccountingMismatch {
		t.Fatalf("oob finish err = %v want ErrAccountingMismatch", err)
	}
	if _, err := g2.Presented("oob"); err != ErrTrackRejected {
		t.Fatalf("oob presented err = %v want ErrTrackRejected", err)
	}

	g3 := NewGaplessPrimingTrim(accBaseConfig())
	accRegister(t, g3, TrackSpec{
		ID: "huge-gap", DeclaredSamples: 4, HasDelayInfo: true,
		EditList: []EditEntry{{MediaStart: 0, Duration: 4}, {Gap: true, Duration: 1 << 60}},
	})
	if _, err := g3.Push("huge-gap", accRamp(0, 4)); err != nil {
		t.Fatal(err)
	}
	if _, err := g3.FinishTrack("huge-gap"); err != ErrAccountingMismatch {
		t.Fatalf("huge gap finish err = %v want ErrAccountingMismatch", err)
	}

	g4 := NewGaplessPrimingTrim(accBaseConfig())
	accRegister(t, g4, TrackSpec{ID: "live", DeclaredSamples: 200, HasDelayInfo: true})
	if _, err := g4.Push("live", accRamp(0, 50)); err != nil {
		t.Fatal(err)
	}
	before := g4.Stats()
	for _, bad := range [][]byte{nil, []byte(""), []byte("not a snapshot"), []byte(snapshotMagic + "garbage")} {
		if err := g4.Restore(bad); err != ErrBadSnapshot {
			t.Fatalf("restore %q err = %v want ErrBadSnapshot", bad, err)
		}
	}
	if after := g4.Stats(); after != before {
		t.Fatalf("stats changed after rejected restore: %+v vs %+v", after, before)
	}
	if state, ok := g4.TrackState("live"); !ok || state.MediaReceived != 50 {
		t.Fatalf("live state corrupted after bad restore: %+v ok=%v", state, ok)
	}
}

type accAssertError struct{ msg string }

func (e *accAssertError) Error() string { return e.msg }

func accPushChunksSafe(g *GaplessPrimingTrim, id string, stream []float64, chunkSize int, errCh chan<- error) {
	for pos := 0; pos < len(stream); pos += chunkSize {
		end := pos + chunkSize
		if end > len(stream) {
			end = len(stream)
		}
		if _, err := g.Push(id, stream[pos:end]); err != nil {
			errCh <- err
			return
		}
	}
}

// TestAcceptanceConcurrentOnline hammers one shared trimmer from many
// goroutines with full lifecycles plus concurrent observers and snapshots.
// Run under -race for the race detector.
func TestAcceptanceConcurrentOnline(t *testing.T) {
	g := NewGaplessPrimingTrim(TrimConfig{MaxTracks: 512, MaxEditEntries: 8, MaxDelaySamples: 256, MaxPadSamples: 256})
	const workers = 24
	const cycles = 60
	var wg sync.WaitGroup
	errCh := make(chan error, workers*cycles+16)

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(worker + 1)))
			for cycle := 0; cycle < cycles; cycle++ {
				id := "w" + strconv.Itoa(worker) + "-c" + strconv.Itoa(cycle)
				priming := rng.Intn(120)
				padding := rng.Intn(40)
				declared := int64(1 + rng.Intn(2000))
				spec := TrackSpec{
					ID: id, DeclaredSamples: declared, PrimingSamples: priming,
					PaddingSamples: padding, HasDelayInfo: true,
				}
				if err := g.RegisterTrack(spec); err != nil {
					errCh <- err
					return
				}
				stream := accBuildStream(priming, int(declared), padding, 2_000_000)
				chunk := 1 + rng.Intn(97)
				accPushChunksSafe(g, id, stream, chunk, errCh)
				summary, err := g.FinishTrack(id)
				if err != nil {
					errCh <- err
					return
				}
				if !summary.Matched || summary.Presented != declared {
					errCh <- &accAssertError{msg: "bad summary " + id}
					return
				}
				got, err := g.Presented(id)
				if err != nil {
					errCh <- err
					return
				}
				want := accRamp(2_000_000, declared)
				if len(got) != len(want) {
					errCh <- &accAssertError{msg: "bad length " + id}
					return
				}
				for i := range want {
					if got[i] != want[i] {
						errCh <- &accAssertError{msg: "bad sample " + id}
						return
					}
				}
				if err := g.RemoveTrack(id); err != nil {
					errCh <- err
					return
				}
			}
		}(w)
	}

	for o := 0; o < 8; o++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < cycles*2; i++ {
				_ = g.Stats()
				_ = g.Tracks()
				if _, ok := g.TrackState("does-not-exist"); ok {
					errCh <- &accAssertError{msg: "ghost track visible"}
				}
				if _, err := g.Snapshot(); err != nil {
					errCh <- err
				}
			}
		}()
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent workload error: %v", err)
		}
	}
	if stats := g.Stats(); stats.Tracks != 0 || stats.Registered != workers*cycles {
		t.Fatalf("final stats = %+v", stats)
	}
}

// TestAcceptanceMemoryBound checks the per-track cache ratio against private
// accounting and the process peak RSS against 512 MiB. It only runs when
// GAPLESS_HEAVY=1 because it allocates hundreds of MB.
func TestAcceptanceMemoryBound(t *testing.T) {
	if os.Getenv("GAPLESS_HEAVY") != "1" {
		t.Skip("set GAPLESS_HEAVY=1 to run the large-memory acceptance check")
	}
	const (
		trackCount = 8
		declared   = 2_000_000
	)
	g := NewGaplessPrimingTrim(TrimConfig{MaxTracks: 32, MaxEditEntries: 8, MaxDelaySamples: 4096, MaxPadSamples: 4096})
	for k := 0; k < trackCount; k++ {
		id := "mem-" + strconv.Itoa(k)
		spec := TrackSpec{ID: id, DeclaredSamples: declared, PrimingSamples: 128, PaddingSamples: 64, HasDelayInfo: true}
		accRegister(t, g, spec)
		stream := accBuildStream(128, declared, 64, 2_000_000)
		for pos := 0; pos < len(stream); pos += 16384 {
			end := pos + 16384
			if end > len(stream) {
				end = len(stream)
			}
			if _, err := g.Push(id, stream[pos:end]); err != nil {
				t.Fatal(err)
			}
			cached := len(g.tracks[id].samples)
			if float64(cached) > 1.5*float64(declared) {
				t.Fatalf("track %s cache %d > 1.5*declared %d", id, cached, declared)
			}
		}
	}

	runtime.GC()
	for k := 0; k < trackCount; k++ {
		id := "mem-" + strconv.Itoa(k)
		if _, err := g.FinishTrack(id); err != nil {
			t.Fatal(err)
		}
		cached := len(g.tracks[id].samples)
		if float64(cached) > 1.5*float64(declared) {
			t.Fatalf("finished track %s cache %d > 1.5*declared %d", id, cached, declared)
		}
	}
	runtime.GC()
	var memStats runtime.MemStats
	runtime.ReadMemStats(&memStats)
	peakRSS := accReadVmHWM(t)
	t.Logf("HeapAlloc=%.1f MiB HeapSys=%.1f MiB VmHWM=%.1f MiB",
		float64(memStats.HeapAlloc)/1024/1024,
		float64(memStats.HeapSys)/1024/1024,
		float64(peakRSS)/1024/1024)
	if peakRSS > 512*1024*1024 {
		t.Fatalf("peak RSS %d bytes exceeds 512 MiB", peakRSS)
	}
	if memStats.HeapAlloc > 400*1024*1024 {
		t.Fatalf("HeapAlloc %.1f MiB unexpectedly high", float64(memStats.HeapAlloc)/1024/1024)
	}
}

func accReadVmHWM(t *testing.T) uint64 {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("/proc", "self", "status"))
	if err != nil {
		t.Skipf("cannot read /proc/self/status: %v", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VmHWM:") {
			var kb uint64
			if _, err := fmt.Sscanf(strings.TrimPrefix(line, "VmHWM:"), "%d", &kb); err == nil {
				return kb * 1024
			}
		}
	}
	t.Skip("VmHWM not found")
	return 0
}

// BenchmarkAcceptanceLargeTrack exercises a million-sample track through the
// full push/finish/present path for CPU sampling.
func BenchmarkAcceptanceLargeTrack(b *testing.B) {
	const declared = 1_000_000
	stream := accBuildStream(200, declared, 50, 2_000_000)
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		g := NewGaplessPrimingTrim(accBaseConfig())
		spec := TrackSpec{ID: "bench", DeclaredSamples: declared, PrimingSamples: 200, PaddingSamples: 50, HasDelayInfo: true}
		if err := g.RegisterTrack(spec); err != nil {
			b.Fatal(err)
		}
		for pos := 0; pos < len(stream); pos += 8192 {
			end := pos + 8192
			if end > len(stream) {
				end = len(stream)
			}
			if _, err := g.Push("bench", stream[pos:end]); err != nil {
				b.Fatal(err)
			}
		}
		if _, err := g.FinishTrack("bench"); err != nil {
			b.Fatal(err)
		}
		if _, err := g.Presented("bench"); err != nil {
			b.Fatal(err)
		}
	}
}
