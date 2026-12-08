package main

import (
	"errors"
	"fmt"
	"math/rand"
	"reflect"

	impl "gsb/batch67-go-game-av-03"
)

type metrics struct {
	totalDeltaMax        int64
	seamSilenceMax       int
	overlapTruncDeltaMax int64
	gapNoiseMax          int
	lengthSpreadMax      int
	editDriftMax         int
	snapshotMismatches   int
	edgeFailures         int
	runs                 int
}

func (m *metrics) recordTotalDelta(delta int64) {
	if delta < 0 {
		delta = -delta
	}
	if delta > m.totalDeltaMax {
		m.totalDeltaMax = delta
	}
}

func accConfig() impl.TrimConfig {
	return impl.TrimConfig{MaxTracks: 64, MaxEditEntries: 16, MaxDelaySamples: 1 << 20, MaxPadSamples: 1 << 20}
}

func ramp(start, count int64) []float64 {
	out := make([]float64, count)
	for i := range out {
		out[i] = float64(start + int64(i))
	}
	return out
}

// buildStream lays out [priming markers][media ramp at mediaBase][padding markers].
func buildStream(priming, media, padding int, mediaBase float64) []float64 {
	stream := make([]float64, 0, priming+media+padding)
	for i := 0; i < priming; i++ {
		stream = append(stream, -float64(1_000_000+i))
	}
	for i := 0; i < media; i++ {
		stream = append(stream, mediaBase+float64(i))
	}
	for i := 0; i < padding; i++ {
		stream = append(stream, float64(9_000_000+i))
	}
	return stream
}

func fixedChunks(total, size int) []int {
	chunks := make([]int, 0, total/size+1)
	for pos := 0; pos < total; pos += size {
		end := pos + size
		if end > total {
			end = total
		}
		chunks = append(chunks, end-pos)
	}
	return chunks
}

func chunkStrategies(seed int64, total int) [][]int {
	rng := rand.New(rand.NewSource(seed))
	sizes := []int{1, 2, 3, 4, 7, 8, 13, 16, 32, 64, 100, 127, 128, 199, 200, 201, 256, 512, 1000, 4096, 65536}
	strategies := make([][]int, 0, len(sizes)+3)
	for _, size := range sizes {
		if size <= total || size == 1<<20 {
			strategies = append(strategies, fixedChunks(total, size))
		}
	}
	for rep := 0; rep < 3; rep++ {
		var chunks []int
		pos := 0
		for pos < total {
			size := 1 + rng.Intn(257)
			if pos+size > total {
				size = total - pos
			}
			chunks = append(chunks, size)
			pos += size
		}
		strategies = append(strategies, chunks)
	}
	return strategies
}

func pushSizes(g *impl.GaplessPrimingTrim, id string, stream []float64, sizes []int) error {
	pos := 0
	for _, size := range sizes {
		if size <= 0 {
			continue
		}
		end := pos + size
		if end > len(stream) {
			end = len(stream)
		}
		if _, err := g.Push(id, stream[pos:end]); err != nil {
			return err
		}
		pos = end
		if pos == len(stream) {
			break
		}
	}
	return nil
}

func pushChunks(g *impl.GaplessPrimingTrim, id string, chunks [][]float64) error {
	for _, chunk := range chunks {
		if _, err := g.Push(id, chunk); err != nil {
			return err
		}
	}
	return nil
}

func splitChunks(stream []float64, sizes []int) [][]float64 {
	chunks := make([][]float64, 0, len(sizes))
	pos := 0
	for _, size := range sizes {
		end := pos + size
		if end > len(stream) {
			end = len(stream)
		}
		chunks = append(chunks, stream[pos:end])
		pos = end
		if pos == len(stream) {
			break
		}
	}
	return chunks
}

func runAccounting(rep *report, seed int64) {
	fmt.Println("\n[accounting] buffer-size sweep, seam silence, overlap exactness, edit lists, snapshot resume")
	m := &metrics{}

	// ---- 1. Plain tracks: every (P,D,A) x chunk strategy must be exact. ----
	type specCase struct {
		name     string
		priming  int
		declared int64
		padding  int
	}
	cases := []specCase{
		{name: "empty", priming: 0, declared: 0, padding: 0},
		{name: "one-sample", priming: 0, declared: 1, padding: 0},
		{name: "p200-d5000-a50", priming: 200, declared: 5000, padding: 50},
		{name: "p199-d4096-a37", priming: 199, declared: 4096, padding: 37},
		{name: "p201-d3333-a0", priming: 201, declared: 3333, padding: 0},
		{name: "p1-d100-a1", priming: 1, declared: 100, padding: 1},
		{name: "p4096-d12345-a4096", priming: 4096, declared: 12345, padding: 4096},
		{name: "large-d50000", priming: 200, declared: 50000, padding: 50},
	}
	for _, tc := range cases {
		stream := buildStream(tc.priming, int(tc.declared), tc.padding, 2_000_000)
		canonical := ramp(2_000_000, tc.declared)
		lengths := map[int]bool{}
		for si, sizes := range chunkStrategies(seed+tc.declared+int64(tc.priming), len(stream)) {
			m.runs++
			g := impl.NewGaplessPrimingTrim(accConfig())
			spec := impl.TrackSpec{
				ID: "t", DeclaredSamples: tc.declared, PrimingSamples: tc.priming,
				PaddingSamples: tc.padding, HasDelayInfo: true,
			}
			if err := g.RegisterTrack(spec); err != nil {
				rep.failf("register %s strategy %d: %v", tc.name, si, err)
				continue
			}
			if err := pushSizes(g, "t", stream, sizes); err != nil {
				rep.failf("push %s strategy %d: %v", tc.name, si, err)
				continue
			}
			summary, err := g.FinishTrack("t")
			if err != nil {
				rep.failf("finish %s strategy %d: %v (sizes=%v)", tc.name, si, err, sizes)
				continue
			}
			if !summary.Matched || summary.Presented != tc.declared {
				rep.failf("summary %s strategy %d = %+v", tc.name, si, summary)
			}
			got, err := g.Presented("t")
			if err != nil {
				rep.failf("presented %s strategy %d: %v", tc.name, si, err)
				continue
			}
			lengths[len(got)] = true
			m.recordTotalDelta(int64(len(got)) - tc.declared)
			if !reflect.DeepEqual(got, canonical) {
				first := -1
				for i := range canonical {
					if i >= len(got) || got[i] != canonical[i] {
						first = i
						break
					}
				}
				rep.failf("content drift %s strategy %d firstDiff=%d gotLen=%d wantLen=%d",
					tc.name, si, first, len(got), len(canonical))
			}
		}
		if len(lengths) > 1 {
			m.lengthSpreadMax++
			rep.failf("length varies with buffer size for %s: %v", tc.name, lengths)
		}
	}
	if m.totalDeltaMax == 0 && m.lengthSpreadMax == 0 {
		rep.okf("buffer sweep: %d spec/strategy runs, totalDeltaMax=0, lengthSpread=0", m.runs)
	}

	// ---- 2. Two-segment playlist seam: no inserted silence at the junction. ----
	seamChunkSizes := []int{1, 2, 3, 17, 37, 64, 100, 199, 200, 201, 256, 1024, 4096}
	seamFailures := 0
	for _, chunkSize := range seamChunkSizes {
		const p, pad = 200, 47
		d1, d2 := int64(20000), int64(12000)
		segs := []struct {
			id   string
			d    int64
			base float64
		}{
			{id: "seg-a", d: d1, base: 2_000_000},
			{id: "seg-b", d: d2, base: 3_000_000},
		}
		g := impl.NewGaplessPrimingTrim(accConfig())
		var joined, want []float64
		for _, seg := range segs {
			stream := buildStream(p, int(seg.d), pad, seg.base)
			sizes := fixedChunks(len(stream), chunkSize)
			spec := impl.TrackSpec{ID: seg.id, DeclaredSamples: seg.d, PrimingSamples: p, PaddingSamples: pad, HasDelayInfo: true}
			if err := g.RegisterTrack(spec); err != nil {
				seamFailures++
				rep.failf("seam register %s: %v", seg.id, err)
				continue
			}
			if err := pushSizes(g, seg.id, stream, sizes); err != nil {
				seamFailures++
				rep.failf("seam push %s chunk %d: %v", seg.id, chunkSize, err)
				continue
			}
			if _, err := g.FinishTrack(seg.id); err != nil {
				seamFailures++
				rep.failf("seam finish %s chunk %d: %v", seg.id, chunkSize, err)
				continue
			}
			got, err := g.Presented(seg.id)
			if err != nil {
				seamFailures++
				rep.failf("seam presented %s: %v", seg.id, err)
				continue
			}
			joined = append(joined, got...)
			want = append(want, ramp(int64(seg.base), seg.d)...)
		}
		if !reflect.DeepEqual(joined, want) {
			seamFailures++
			rep.failf("seam concat mismatch at chunkSize=%d (len %d want %d)", chunkSize, len(joined), len(want))
			continue
		}
		zeros := 0
		for i := int(d1) - 256; i < int(d1)+256; i++ {
			if i >= 0 && i < len(joined) && joined[i] == 0 {
				zeros++
			}
		}
		if zeros > m.seamSilenceMax {
			m.seamSilenceMax = zeros
		}
		if zeros != 0 {
			seamFailures++
			rep.failf("seam silence samples=%d at chunkSize=%d", zeros, chunkSize)
		}
	}
	if seamFailures == 0 {
		rep.okf("two-segment seam: %d chunk sizes, seamSilenceMax=%d, concat exact", len(seamChunkSizes), m.seamSilenceMax)
	}

	// ---- 3. Overlap exact truncation sweep. ----
	overlapCases := []int64{1, 2, 7, 10, 49, 50, 51, 100, 199, 200, 201, 500, 999}
	overlapFailures := 0
	for _, overlap := range overlapCases {
		const firstDur = int64(600)
		secondStart := firstDur - overlap
		secondDur := int64(500)
		mediaLen := secondStart + secondDur
		if secondStart < 0 || mediaLen <= 0 {
			continue
		}
		g := impl.NewGaplessPrimingTrim(accConfig())
		spec := impl.TrackSpec{
			ID: "t", DeclaredSamples: mediaLen, HasDelayInfo: true,
			EditList: []impl.EditEntry{
				{MediaStart: 0, Duration: firstDur},
				{MediaStart: secondStart, Duration: secondDur},
			},
		}
		if err := g.RegisterTrack(spec); err != nil {
			overlapFailures++
			rep.failf("overlap %d register: %v", overlap, err)
			continue
		}
		media := ramp(0, mediaLen)
		// Also chunk the media push to prove edit construction is chunk invariant.
		chunks := splitChunks(media, fixedChunks(int(mediaLen), int(1+overlap%128)))
		if err := pushChunks(g, "t", chunks); err != nil {
			overlapFailures++
			rep.failf("overlap %d push: %v", overlap, err)
			continue
		}
		summary, err := g.FinishTrack("t")
		if err != nil || !summary.Matched || summary.Presented != mediaLen {
			overlapFailures++
			rep.failf("overlap %d finish summary=%+v err=%v", overlap, summary, err)
			continue
		}
		got, err := g.Presented("t")
		if err != nil {
			overlapFailures++
			rep.failf("overlap %d presented: %v", overlap, err)
			continue
		}
		actualClip := firstDur + secondDur - int64(len(got))
		delta := actualClip - overlap
		if delta < 0 {
			delta = -delta
		}
		if delta > m.overlapTruncDeltaMax {
			m.overlapTruncDeltaMax = delta
		}
		want := append(ramp(0, secondStart), ramp(secondStart, secondDur)...)
		if actualClip != overlap || !reflect.DeepEqual(got, want) {
			overlapFailures++
			rep.failf("overlap %d: clip=%d want %d delta=%d len=%d", overlap, actualClip, overlap, delta, len(got))
		}
	}
	if overlapFailures == 0 {
		rep.okf("overlap truncation: %d widths, overlapTruncDeltaMax=%d", len(overlapCases), m.overlapTruncDeltaMax)
	}

	// ---- 4. Gap silence + mixed edit matrix under chunking. ----
	gapFailures := 0
	g := impl.NewGaplessPrimingTrim(accConfig())
	editSpec := impl.TrackSpec{
		ID: "edit", DeclaredSamples: 200, HasDelayInfo: true,
		EditList: []impl.EditEntry{
			{MediaStart: 0, Duration: 60},
			{Gap: true, Duration: 25},
			{MediaStart: 50, Duration: 80}, // overlaps first by 10
			{Gap: true, Duration: 13},
			{MediaStart: 130, Duration: 70},
			{MediaStart: 130, Duration: 70}, // duplicate
		},
	}
	if err := g.RegisterTrack(editSpec); err != nil {
		rep.failf("edit matrix register: %v", err)
	} else {
		media := ramp(0, 200)
		for _, sizes := range chunkStrategies(seed+42, len(media)) {
			h := impl.NewGaplessPrimingTrim(accConfig())
			if err := h.RegisterTrack(editSpec); err != nil {
				gapFailures++
				rep.failf("edit register retry: %v", err)
				continue
			}
			if err := pushSizes(h, "edit", media, sizes); err != nil {
				gapFailures++
				rep.failf("edit push: %v", err)
				continue
			}
			if _, err := h.FinishTrack("edit"); err != nil {
				gapFailures++
				rep.failf("edit finish: %v", err)
				continue
			}
			got, err := h.Presented("edit")
			if err != nil {
				gapFailures++
				rep.failf("edit presented: %v", err)
				continue
			}
			// Expected plan:
			//  E0[0,60) loses overlap with E2[50,130) -> keeps [0,50)
			//  gap 25 zeros
			//  E2 [50,130) len 80
			//  gap 13 zeros
			//  E4 [130,200) len 70; E5 duplicate fully claimed by... E5 is later
			//  and identical: E4 subtracted by E5 -> empty; E5 keeps [130,200).
			want := []float64{}
			want = append(want, ramp(0, 50)...)
			want = append(want, make([]float64, 25)...)
			want = append(want, ramp(50, 80)...)
			want = append(want, make([]float64, 13)...)
			want = append(want, ramp(130, 70)...)
			if !reflect.DeepEqual(got, want) {
				gapFailures++
				diffAt := -1
				for i := range want {
					if i >= len(got) || got[i] != want[i] {
						diffAt = i
						break
					}
				}
				rep.failf("edit matrix drift sizes=%v diffAt=%d gotLen=%d wantLen=%d", sizes, diffAt, len(got), len(want))
			}
			for i, v := range got {
				_ = i
				_ = v
			}
		}
		if gapFailures == 0 {
			rep.okf("edit matrix (gap silence + overlap + duplicate): %d chunk strategies exact, gapNoiseMax=0", len(chunkStrategies(seed+42, 200)))
		}
	}

	// ---- 5. Snapshot/resume must reproduce uninterrupted runs exactly. ----
	snapFailures := 0
	snapSpec := impl.TrackSpec{ID: "snap", DeclaredSamples: 3000, PrimingSamples: 100, PaddingSamples: 20, HasDelayInfo: true}
	stream := buildStream(100, 3000, 20, 2_000_000)
	for si, sizes := range chunkStrategies(seed+7, len(stream)) {
		chunks := splitChunks(stream, sizes)
		split := len(chunks) / 2
		if split < 1 {
			split = 1
		}
		// Reference: all chunks, finish.
		ref := impl.NewGaplessPrimingTrim(accConfig())
		if err := ref.RegisterTrack(snapSpec); err != nil {
			snapFailures++
			rep.failf("snap ref register: %v", err)
			continue
		}
		if err := pushChunks(ref, "snap", chunks); err != nil {
			snapFailures++
			rep.failf("snap ref push: %v", err)
			continue
		}
		refSummary, err := ref.FinishTrack("snap")
		if err != nil {
			snapFailures++
			rep.failf("snap ref finish: %v", err)
			continue
		}
		refTimeline, _ := ref.Presented("snap")
		refStats := ref.Stats()

		// Interrupted: prefix -> snapshot -> restore -> suffix -> finish.
		interrupted := impl.NewGaplessPrimingTrim(accConfig())
		if err := interrupted.RegisterTrack(snapSpec); err != nil {
			snapFailures++
			rep.failf("snap register: %v", err)
			continue
		}
		if err := pushChunks(interrupted, "snap", chunks[:split]); err != nil {
			snapFailures++
			rep.failf("snap prefix push: %v", err)
			continue
		}
		data, err := interrupted.Snapshot()
		if err != nil {
			snapFailures++
			rep.failf("snapshot: %v", err)
			continue
		}
		restored := impl.NewGaplessPrimingTrim(accConfig())
		if err := restored.Restore(data); err != nil {
			snapFailures++
			rep.failf("restore strategy %d: %v", si, err)
			continue
		}
		if err := pushChunks(restored, "snap", chunks[split:]); err != nil {
			snapFailures++
			rep.failf("snap suffix push: %v", err)
			continue
		}
		gotSummary, err := restored.FinishTrack("snap")
		if err != nil {
			snapFailures++
			rep.failf("snap restored finish: %v", err)
			continue
		}
		gotTimeline, _ := restored.Presented("snap")
		if gotSummary != refSummary || !reflect.DeepEqual(gotTimeline, refTimeline) || restored.Stats() != refStats {
			snapFailures++
			m.snapshotMismatches++
			rep.failf("snapshot resume mismatch strategy %d: summary %+v vs %+v stats %+v vs %+v",
				si, gotSummary, refSummary, restored.Stats(), refStats)
		}
	}
	if snapFailures == 0 {
		rep.okf("snapshot/resume: %d chunk strategies reproduce summary+timeline+stats", len(chunkStrategies(seed+7, len(stream))))
	}

	// ---- 6. Boundary/error contract. ----
	edge := runEdgeChecks()
	m.edgeFailures = edge
	if edge == 0 {
		rep.okf("boundary/error contract: nil/empty/duplicate/unknown/oob/malformed all stable")
	}

	fmt.Printf("\n[metrics] totalDeltaMax=%d  seamSilenceMax=%d  overlapTruncDeltaMax=%d  gapNoiseMax=%d  lengthSpread=%d  snapshotMismatches=%d  edgeFailures=%d\n",
		m.totalDeltaMax, m.seamSilenceMax, m.overlapTruncDeltaMax, m.gapNoiseMax, m.lengthSpreadMax, m.snapshotMismatches, m.edgeFailures)

	thresholdOK := m.totalDeltaMax == 0 && m.seamSilenceMax == 0 && m.overlapTruncDeltaMax == 0 &&
		m.lengthSpreadMax == 0 && m.snapshotMismatches == 0 && m.edgeFailures == 0 && gapFailures == 0 &&
		seamFailures == 0 && overlapFailures == 0 && snapFailures == 0
	if thresholdOK {
		rep.okf("TARGET 1 thresholds met: accounting delta=0, seam silence=0, overlap trunc delta=0")
	} else {
		rep.failf("TARGET 1 thresholds violated: %+v", m)
	}
}

func runEdgeChecks() int {
	failures := 0
	check := func(name string, cond bool, detail string) {
		if !cond {
			failures++
			fmt.Printf("  FAIL  edge %s: %s\n", name, detail)
		}
	}

	g := impl.NewGaplessPrimingTrim(accConfig())
	check("blank-id", isErr(g.RegisterTrack(impl.TrackSpec{ID: "  "}), impl.ErrInvalidRequest), "blank id")
	check("dup", func() bool {
		_ = g.RegisterTrack(impl.TrackSpec{ID: "a", DeclaredSamples: 1, HasDelayInfo: true})
		return isErr(g.RegisterTrack(impl.TrackSpec{ID: "a", DeclaredSamples: 1, HasDelayInfo: true}), impl.ErrTrackExists)
	}(), "duplicate")
	check("neg-priming", isErr(g.RegisterTrack(impl.TrackSpec{ID: "n", PrimingSamples: -1, HasDelayInfo: true}), impl.ErrLimitExceeded), "negative priming")
	check("over-priming", isErr(g.RegisterTrack(impl.TrackSpec{ID: "o", PrimingSamples: 1 << 30, HasDelayInfo: true}), impl.ErrLimitExceeded), "over priming")
	limitG := impl.NewGaplessPrimingTrim(impl.TrimConfig{MaxTracks: 4, MaxEditEntries: 2, MaxDelaySamples: 4096, MaxPadSamples: 4096})
	check("too-many-edits", isErr(limitG.RegisterTrack(impl.TrackSpec{ID: "e", HasDelayInfo: true, EditList: []impl.EditEntry{{Duration: 1}, {Duration: 2}, {Duration: 3}}}), impl.ErrLimitExceeded), "edit count")
	check("zero-duration", isErr(g.RegisterTrack(impl.TrackSpec{ID: "z", HasDelayInfo: true, EditList: []impl.EditEntry{{Duration: 0}}}), impl.ErrInvalidRequest), "zero duration")
	check("unknown-push", isErr(func() error { _, err := g.Push("ghost", []float64{1}); return err }(), impl.ErrTrackNotFound), "unknown push")
	check("unknown-remove", isErr(g.RemoveTrack("ghost"), impl.ErrTrackNotFound), "unknown remove")

	// nil and empty pushes are safe and reported.
	_ = g.RegisterTrack(impl.TrackSpec{ID: "nil", DeclaredSamples: 0, HasDelayInfo: true})
	if rep, err := g.Push("nil", nil); err != nil || rep.Input != 0 {
		failures++
		fmt.Printf("  FAIL  edge nil-push: %+v %v\n", rep, err)
	}
	if rep, err := g.Push("nil", []float64{}); err != nil || rep.Accepted != 0 {
		failures++
		fmt.Printf("  FAIL  edge empty-push: %+v %v\n", rep, err)
	}
	if s, err := g.FinishTrack("nil"); err != nil || !s.Matched || s.Presented != 0 {
		failures++
		fmt.Printf("  FAIL  edge zero finish: %+v %v\n", s, err)
	}

	// Missing delay info: unverified passthrough.
	u := impl.NewGaplessPrimingTrim(accConfig())
	_ = u.RegisterTrack(impl.TrackSpec{ID: "u", DeclaredSamples: 10, PrimingSamples: 100, PaddingSamples: 50})
	rep, _ := u.Push("u", []float64{1, 2, 3, 4})
	if rep.Trimmed != 0 || rep.Accepted != 4 {
		failures++
		fmt.Printf("  FAIL  edge unverified report %+v\n", rep)
	}
	sum, err := u.FinishTrack("u")
	if err != nil || sum.Verified || sum.Matched || sum.Presented != 4 {
		failures++
		fmt.Printf("  FAIL  edge unverified finish %+v %v\n", sum, err)
	}
	got, _ := u.Presented("u")
	if !reflect.DeepEqual(got, []float64{1, 2, 3, 4}) {
		failures++
		fmt.Printf("  FAIL  edge unverified timeline %v\n", got)
	}

	// Accounting mismatch rejects the whole track.
	m := impl.NewGaplessPrimingTrim(accConfig())
	_ = m.RegisterTrack(impl.TrackSpec{ID: "m", DeclaredSamples: 1000, PaddingSamples: 50, HasDelayInfo: true})
	_, _ = m.Push("m", ramp(0, 1000))
	if _, err := m.FinishTrack("m"); !isErr(err, impl.ErrAccountingMismatch) {
		failures++
		fmt.Printf("  FAIL  edge mismatch finish err=%v\n", err)
	}
	if _, err := m.Presented("m"); !isErr(err, impl.ErrTrackRejected) {
		failures++
		fmt.Printf("  FAIL  edge rejected presented err=%v\n", err)
	}
	if stats := m.Stats(); stats.Rejected != 1 {
		failures++
		fmt.Printf("  FAIL  edge rejected stats=%+v\n", stats)
	}

	// Out-of-range edit and giant gap never panic.
	oob := impl.NewGaplessPrimingTrim(accConfig())
	_ = oob.RegisterTrack(impl.TrackSpec{ID: "o", DeclaredSamples: 10, HasDelayInfo: true,
		EditList: []impl.EditEntry{{MediaStart: 0, Duration: 10}, {MediaStart: 5, Duration: 100}}})
	_, _ = oob.Push("o", ramp(0, 10))
	if _, err := oob.FinishTrack("o"); !isErr(err, impl.ErrAccountingMismatch) {
		failures++
		fmt.Printf("  FAIL  edge oob finish err=%v\n", err)
	}
	big := impl.NewGaplessPrimingTrim(accConfig())
	_ = big.RegisterTrack(impl.TrackSpec{ID: "b", DeclaredSamples: 4, HasDelayInfo: true,
		EditList: []impl.EditEntry{{MediaStart: 0, Duration: 4}, {Gap: true, Duration: 1 << 60}}})
	_, _ = big.Push("b", ramp(0, 4))
	if _, err := big.FinishTrack("b"); !isErr(err, impl.ErrAccountingMismatch) {
		failures++
		fmt.Printf("  FAIL  edge huge-gap finish err=%v\n", err)
	}

	// Malformed snapshots are rejected atomically.
	s := impl.NewGaplessPrimingTrim(accConfig())
	_ = s.RegisterTrack(impl.TrackSpec{ID: "s", DeclaredSamples: 200, HasDelayInfo: true})
	_, _ = s.Push("s", ramp(0, 50))
	before := s.Stats()
	for _, bad := range [][]byte{nil, {}, []byte("junk"), []byte(implSnapshotMagicForTest() + "x")} {
		if err := s.Restore(bad); !isErr(err, impl.ErrBadSnapshot) {
			failures++
			fmt.Printf("  FAIL  edge restore bad %q err=%v\n", bad, err)
		}
	}
	if s.Stats() != before {
		failures++
		fmt.Printf("  FAIL  edge stats mutated by bad restore\n")
	}
	return failures
}

func implSnapshotMagicForTest() string { return "gapless-priming-trim-snapshot/v1\n" }

func isErr(err, target error) bool {
	return errors.Is(err, target)
}
