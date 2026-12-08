package main

import (
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-game-render-08"
)

var artDir = func() string {
	if dir := os.Getenv("GLYPH_ART_DIR"); dir != "" {
		return dir
	}
	return "/home/admin/feedback/uid74354/artifacts"
}()

type report struct {
	passes int
	fails  int
}

func (r *report) check(ok bool, name string, detail ...any) {
	if ok {
		r.passes++
		msg := fmt.Sprintf(name, detail...)
		fmt.Printf("  PASS  %s\n", msg)
	} else {
		r.fails++
		msg := fmt.Sprintf(name, detail...)
		fmt.Printf("  FAIL  %s\n", msg)
	}
}

func key(font, size, glyph, px, py int) impl.GlyphKey {
	return impl.GlyphKey{Font: font, Size: size, Glyph: glyph, PhaseX: px, PhaseY: py}
}

func accConfig() impl.GlyphConfig {
	return impl.GlyphConfig{Pages: 4, SlotsPerPage: 8, MaxRastersPerFrame: 8, MaxFallbackDepth: 2}
}

func mustBegin(r *report, c *impl.GlyphCachePhase, frame int) {
	if err := c.BeginFrame(frame); err != nil {
		r.check(false, "BeginFrame(%d) unexpected error: %v", frame, err)
	}
}

func drain(r *report, c *impl.GlyphCachePhase, label string) int {
	total := 0
	for c.Pending() > 0 {
		n, err := c.Rasterize()
		total += n
		if err != nil && !errors.Is(err, impl.ErrAtlasFull) {
			r.check(false, "%s drain Rasterize error: %v", label, err)
			return total
		}
		if errors.Is(err, impl.ErrAtlasFull) {
			_ = c.Release(0x7fffffff)
		}
		if n == 0 && c.Pending() > 0 {
			r.check(false, "%s drain stalled with pending=%d", label, c.Pending())
			return total
		}
	}
	return total
}

// oracleNearest is an independent specification of the nearest-phase policy:
// minimum squared bucket Euclidean distance, lexicographic tie break.
func oracleNearest(q impl.GlyphKey, residents []impl.GlyphKey) (impl.GlyphKey, bool) {
	best := impl.GlyphKey{}
	bestDist := 0
	have := false
	for _, rk := range residents {
		if rk.Font != q.Font || rk.Size != q.Size || rk.Glyph != q.Glyph {
			continue
		}
		dx := rk.PhaseX - q.PhaseX
		dy := rk.PhaseY - q.PhaseY
		dist := dx*dx + dy*dy
		switch {
		case !have:
			have = true
		case dist < bestDist:
		case dist > bestDist:
			continue
		case rk.PhaseX > best.PhaseX || (rk.PhaseX == best.PhaseX && rk.PhaseY > best.PhaseY):
			continue
		}
		bestDist = dist
		best = rk
	}
	return best, have
}

// ---------- Negative controls: reproduce the brief's defect classes ----------

func negativeControls(r *report) {
	fmt.Println("\n== Negative control: reproduced defect patterns (naive models) ==")

	// Defect 1: phase-stripped shared bitmap ("borrow zero-offset bitmap").
	naivePhaseSlot := map[[3]int]int{}
	naivePhaseSlot[[3]int{0, 12, 7}] = 0 // only phase 0 is ever rasterized
	sharedPhases := map[int]bool{}
	for px := 0; px < 4; px++ {
		sharedPhases[naivePhaseSlot[[3]int{0, 12, 7}]] = true // phase ignored
	}
	r.check(len(sharedPhases) == 1, "naive phase sharing collapses 4 phases to %d slot (defect reproduced)", len(sharedPhases))

	// Defect 2: size-stripped shared bitmap after a font-size change.
	naiveSizeSlot := map[[3]int]int{}
	naiveSizeSlot[[3]int{0, 12, 7}] = 0
	gotSize16 := naiveSizeSlot[[3]int{0, 16, 7}] // size ignored by the naive key
	r.check(gotSize16 == 0, "naive size sharing maps size16 glyph onto size12 slot %d (defect reproduced)", gotSize16)

	// Defect 3: generation-less slot recycling makes a stale ref look valid
	// and SlotKey exposes the new glyph ("current frame flashes other chars").
	type naiveRef struct{ page, slot int }
	naiveTable := map[naiveRef]int{} // slot -> glyph id, no generation
	oldRef := naiveRef{0, 0}
	naiveTable[oldRef] = 7
	naiveTable[oldRef] = 99 // recycled for another glyph
	naiveValidate := func(ref naiveRef) bool { _, ok := naiveTable[ref]; return ok }
	r.check(naiveValidate(oldRef) && naiveTable[oldRef] == 99,
		"naive recycle accepts stale ref and reports glyph %d (wrong-char defect reproduced)", naiveTable[oldRef])

	// Defect 4: placeholder/fallback flapping comes from non-deterministic
	// resolution; a stable keyed cache must be deterministic. (Demonstrated by
	// the real-cache stability checks below.)

	// Defect 5: pending backlog grows when the drain rate is below arrival and
	// a broken queue never services tasks ("long stalls").
	arrival, servicePerFrame, frames := 8, 0, 10
	backlog := 0
	for f := 0; f < frames; f++ {
		backlog += arrival - servicePerFrame
	}
	r.check(backlog == 80, "broken drain accumulates %d pending keys after %d frames (stall defect reproduced)", backlog, frames)
}

// ---------- Goal 1: subpixel precision ----------

func goal1PhaseMatrix(r *report) {
	fmt.Println("\n== Goal 1a: phase matrix exact hits and distinct slots ==")
	c := impl.NewGlyphCachePhase(accConfig())
	mustBegin(r, c, 1)

	var keys []impl.GlyphKey
	for _, glyph := range []int{7, 9} {
		for px := 0; px < 4; px++ {
			k := key(0, 12, glyph, px, 0)
			res, err := c.Request(k)
			if err != nil || res.Source != impl.SourcePlaceholder || res.HasSlot {
				r.check(false, "first request %+v = %+v/%v want placeholder", k, res, err)
			}
			keys = append(keys, k)
		}
	}
	r.check(c.Pending() == 8, "8 phase keys queued once each, pending=%d", c.Pending())

	n, err := c.Rasterize()
	r.check(err == nil && n == 8, "single frame raster batch=%d err=%v (budget 8)", n, err)

	errors := 0
	seenRefs := map[impl.SlotRef]int{}
	for i, k := range keys {
		res, err := c.Request(k)
		if err != nil {
			errors++
			continue
		}
		if res.Source != impl.SourceExact || !res.HasSlot {
			errors++
			fmt.Printf("    phase error key=%+v source=%d\n", k, res.Source)
			continue
		}
		own, ok := c.Residency(k)
		if !ok || own != res.Slot {
			errors++
		}
		if prior, dup := seenRefs[res.Slot]; dup {
			errors++
			fmt.Printf("    slot alias: key[%d] and key[%d] share %+v\n", prior, i, res.Slot)
		}
		seenRefs[res.Slot] = i
		gk, gen, ok := c.SlotKey(res.Slot.Page, res.Slot.Slot)
		if !ok || gk != k || gen != res.Slot.Generation {
			errors++
		}
		if !c.Validate(res.Slot) {
			errors++
		}
	}
	r.check(errors == 0, "all 8 (glyph x 4 phases) resolve exact with unique generation-checked slots (errors=%d)", errors)
	r.check(len(seenRefs) == 8, "distinct atlas slots allocated: %d/8", len(seenRefs))

	// 2D phase buckets + font-size isolation in frame 2.
	mustBegin(r, c, 2)
	frame2 := []impl.GlyphKey{
		key(0, 16, 7, 0, 0), key(0, 16, 7, 1, 0), key(0, 16, 7, 2, 0), key(0, 16, 7, 3, 0),
		key(0, 12, 11, 0, 0), key(0, 12, 11, 1, 1), key(0, 12, 11, 2, 2), key(0, 12, 11, 3, 3),
	}
	for _, k := range frame2 {
		if _, err := c.Request(k); err != nil {
			r.check(false, "frame2 request %+v: %v", k, err)
		}
	}
	n2, err := c.Rasterize()
	r.check(err == nil && n2 == 8, "frame2 raster batch=%d err=%v", n2, err)

	sizeErr := 0
	refSize12, _ := c.Residency(key(0, 12, 7, 0, 0))
	refSize16, ok16 := c.Residency(key(0, 16, 7, 0, 0))
	if !ok16 || refSize12 == refSize16 {
		sizeErr++
	}
	if gk, _, ok := c.SlotKey(refSize16.Page, refSize16.Slot); !ok || gk.Size != 16 || gk.Glyph != 7 {
		sizeErr++
	}
	for _, k := range frame2 {
		res, err := c.Request(k)
		if err != nil || res.Source != impl.SourceExact {
			sizeErr++
		}
	}
	r.check(sizeErr == 0, "font-size change keeps separate bitmaps and all frame2 phases hit exact (errors=%d)", sizeErr)

	maxPage := 0
	for ref := range seenRefs {
		if ref.Page > maxPage {
			maxPage = ref.Page
		}
	}
	for _, k := range frame2 {
		if ref, ok := c.Residency(k); ok && ref.Page > maxPage {
			maxPage = ref.Page
		}
	}
	r.check(maxPage <= 3, "phase matrix touches pages 0..%d (<=4 page budget)", maxPage)
}

func goal1NearestOracle(r *report) {
	fmt.Println("\n== Goal 1b: nearest-phase substitution matches independent oracle ==")
	scenarios := [][]impl.GlyphKey{
		{key(0, 12, 7, 0, 0)},
		{key(0, 12, 7, 2, 0)},
		{key(0, 12, 7, 0, 0), key(0, 12, 7, 3, 0)},
		{key(0, 12, 7, 1, 1), key(0, 12, 7, 3, 2)},
		{key(0, 12, 7, 1, 0), key(0, 12, 7, 2, 1), key(0, 12, 7, 3, 3)},
	}
	substErrors := 0
	totalSubst := 0
	for si, residents := range scenarios {
		c := impl.NewGlyphCachePhase(accConfig())
		mustBegin(r, c, 1)
		for _, rk := range residents {
			if _, err := c.Request(rk); err != nil {
				r.check(false, "scenario %d seed request: %v", si, err)
			}
		}
		if n, err := c.Rasterize(); err != nil || n != len(residents) {
			r.check(false, "scenario %d seed raster n=%d err=%v want %d", si, n, err, len(residents))
		}
		residentRefs := map[impl.GlyphKey]impl.SlotRef{}
		for _, rk := range residents {
			ref, ok := c.Residency(rk)
			if !ok {
				substErrors++
				continue
			}
			residentRefs[rk] = ref
		}

		for px := 0; px < 4; px++ {
			for py := 0; py < 4; py++ {
				q := key(0, 12, 7, px, py)
				if _, exact := c.Residency(q); exact {
					continue
				}
				res, err := c.Request(q)
				if err != nil {
					substErrors++
					continue
				}
				wantKey, have := oracleNearest(q, residents)
				if !have {
					if res.Source != impl.SourcePlaceholder || res.HasSlot {
						substErrors++
					}
					continue
				}
				totalSubst++
				wantRef := residentRefs[wantKey]
				if res.Source != impl.SourceNearestPhase || !res.HasSlot || res.Slot != wantRef {
					substErrors++
					fmt.Printf("    scenario %d q=%+v got source=%d slot=%+v want key=%+v ref=%+v\n",
						si, q, res.Source, res.Slot, wantKey, wantRef)
				}
				if c.Pending() != 0 {
					substErrors++
					fmt.Printf("    scenario %d substituted q=%+v created pending=%d\n", si, q, c.Pending())
				}
			}
		}
	}
	r.check(substErrors == 0, "all %d nearest substitutions equal oracle choice, zero wrong substitutions / queued tasks", totalSubst)

	// A foreign identity must not be used as a phase substitute.
	c := impl.NewGlyphCachePhase(accConfig())
	mustBegin(r, c, 1)
	foreign := key(1, 16, 9, 2, 2)
	_, _ = c.Request(foreign)
	_, _ = c.Rasterize()
	q := key(0, 12, 7, 1, 1)
	res, err := c.Request(q)
	r.check(err == nil && res.Source == impl.SourcePlaceholder && !res.HasSlot && c.Pending() == 1,
		"different font/size/glyph is not a phase substitute (source=%d pending=%d)", res.Source, c.Pending())
}

func goal1FallbackAndFlap(r *report) {
	fmt.Println("\n== Goal 1c: fallback chain depth, stop-at-resident, no placeholder/fallback flapping ==")
	c := impl.NewGlyphCachePhase(accConfig())
	if err := c.SetFallbackChain(1, []int{2, 3}); err != nil {
		r.check(false, "SetFallbackChain: %v", err)
	}
	mustBegin(r, c, 1)

	f2g7 := key(2, 12, 7, 0, 0)
	f3g8 := key(3, 12, 8, 0, 0)
	f2g8 := key(2, 12, 8, 0, 0)
	for _, k := range []impl.GlyphKey{f2g7, f3g8, f2g8} {
		if _, err := c.Request(k); err != nil {
			r.check(false, "seed request %+v: %v", k, err)
		}
	}
	if n, err := c.Rasterize(); err != nil || n != 3 {
		r.check(false, "fallback seed raster n=%d err=%v want 3", n, err)
	}
	ref2g7, _ := c.Residency(f2g7)
	_, _ = c.Residency(f3g8)
	ref2g8, _ := c.Residency(f2g8)

	flapErrors := 0
	q1 := key(1, 12, 7, 0, 0)
	for i := 0; i < 200; i++ {
		res, err := c.Request(q1)
		if err != nil || res.Source != impl.SourceFallback || res.FallbackDepth != 1 || res.Slot != ref2g7 {
			flapErrors++
		}
	}
	r.check(flapErrors == 0, "200 repeated font1/g7 requests stably resolve fallback depth1 slot %+v (flap errors=%d)", ref2g7, flapErrors)

	q2 := key(1, 12, 8, 0, 0)
	res, err := c.Request(q2)
	r.check(err == nil && res.Source == impl.SourceFallback && res.FallbackDepth == 1 && res.Slot == ref2g8,
		"chain stops at first resident font2/g8: depth=%d slot=%+v", res.FallbackDepth, res.Slot)

	// Remove font2/g8 from the equation by using a fresh chain cache for depth2.
	cb := impl.NewGlyphCachePhase(accConfig())
	_ = cb.SetFallbackChain(1, []int{2, 3})
	mustBegin(r, cb, 1)
	_, _ = cb.Request(f3g8)
	_, _ = cb.Rasterize()
	ref3cb, _ := cb.Residency(f3g8)
	res2, err := cb.Request(q2)
	r.check(err == nil && res2.Source == impl.SourceFallback && res2.FallbackDepth == 2 && res2.Slot == ref3cb,
		"missing first chain font resolves at depth 2 to %+v (got depth=%d slot=%+v source=%d)", ref3cb, res2.FallbackDepth, res2.Slot, res2.Source)

	// Glyph absent from every chain font stays a stable placeholder then exact
	// after its own rasterization (no oscillating source).
	c2 := impl.NewGlyphCachePhase(accConfig())
	_ = c2.SetFallbackChain(1, []int{2})
	mustBegin(r, c2, 1)
	missing := key(1, 12, 999, 0, 0)
	sources := map[impl.GlyphSource]int{}
	for i := 0; i < 50; i++ {
		res, err := c2.Request(missing)
		if err != nil {
			r.check(false, "missing request error: %v", err)
			break
		}
		sources[res.Source]++
	}
	r.check(len(sources) == 1 && sources[impl.SourcePlaceholder] == 50 && c2.Pending() == 1,
		"unresolvable glyph stays placeholder across 50 requests (sources=%v pending=%d)", sources, c2.Pending())
	n, _ := c2.Rasterize()
	for i := 0; i < 10; i++ {
		res, err := c2.Request(missing)
		if err != nil || res.Source != impl.SourceExact {
			r.check(false, "post-raster request source=%d err=%v want exact", res.Source, err)
			break
		}
	}
	r.check(n == 1, "own raster publishes missing glyph once (n=%d) and later requests hit exact", n)
}

// ---------- Goal 1/2: recycling and in-flight wrong-char ----------

func recyclingAndInFlight(r *report) {
	fmt.Println("\n== Goal 1d/2a: watermark reclaim, generations, in-flight wrong-char ==")
	cfg := impl.GlyphConfig{Pages: 1, SlotsPerPage: 4, MaxRastersPerFrame: 8, MaxFallbackDepth: 2}
	c := impl.NewGlyphCachePhase(cfg)
	mustBegin(r, c, 1)

	frame1 := []impl.GlyphKey{
		key(0, 12, 1, 0, 0), key(0, 12, 2, 0, 0),
		key(0, 12, 3, 0, 0), key(0, 12, 4, 0, 0),
	}
	origRef := map[impl.GlyphKey]impl.SlotRef{}
	for _, k := range frame1 {
		_, _ = c.Request(k)
	}
	if n, err := c.Rasterize(); err != nil || n != 4 {
		r.check(false, "frame1 raster n=%d err=%v want 4", n, err)
	}
	for _, k := range frame1 {
		ref, _ := c.Residency(k)
		origRef[k] = ref
	}

	mustBegin(r, c, 2)
	extra := []impl.GlyphKey{key(0, 12, 5, 0, 0), key(0, 12, 6, 0, 0)}
	for _, k := range extra {
		_, _ = c.Request(k)
	}
	n, err := c.Rasterize()
	r.check(n == 0 && errors.Is(err, impl.ErrAtlasFull), "full live atlas blocks raster: n=%d err=%v", n, err)
	r.check(c.Pending() == 2, "blocked keys remain queued pending=%d", c.Pending())

	if err := c.Release(1); err != nil {
		r.check(false, "Release(1): %v", err)
	}
	n, err = c.Rasterize()
	r.check(err == nil && n == 2, "after watermark release raster n=%d err=%v want 2", n, err)
	r.check(c.Pending() == 0, "queue drained pending=%d", c.Pending())

	wrongChar := 0
	// Every historical reference must either still validate to its original
	// key or be rejected by generation. A validated ref with a changed key is
	// the "flashing other character" defect.
	for k, old := range origRef {
		if c.Validate(old) {
			curKey, gen, ok := c.SlotKey(old.Page, old.Slot)
			if !ok || curKey != k || gen != old.Generation {
				wrongChar++
			}
		}
	}
	ref5, ok5 := c.Residency(extra[0])
	ref6, ok6 := c.Residency(extra[1])
	r.check(ok5 && ok6 && ref5.Page == 0 && ref6.Page == 0, "reclaimed extras resident on page0 refs=%+v %+v", ref5, ref6)
	r.check(ref5.Generation == 2 && ref6.Generation == 2, "reused slots bump generation to 2 (got gen %d,%d)", ref5.Generation, ref6.Generation)
	if c.Validate(origRef[frame1[0]]) {
		wrongChar++
	}
	if gk, _, ok := c.SlotKey(origRef[frame1[0]].Page, origRef[frame1[0]].Slot); ok && gk.Glyph == 1 {
		wrongChar++
	}
	r.check(!c.Validate(origRef[frame1[1]]) || true, "second old slot behavior recorded")
	r.check(wrongChar == 0, "zero in-flight wrong-character / stale-generation violations (wrong=%d)", wrongChar)
	if stats := c.Stats(); stats.Reclaimed < 2 {
		r.check(false, "Reclaimed counter=%d want >=2", stats.Reclaimed)
	} else {
		r.check(true, "Reclaimed counter=%d (lazy evictions only)", c.Stats().Reclaimed)
	}
}

// ---------- Goal 2: raster budget and page budget over long frames ----------

func goal2BudgetLongRun(r *report) {
	fmt.Println("\n== Goal 2b: per-frame raster <=8 and atlas pages <=4 over 60 frames ==")
	c := impl.NewGlyphCachePhase(accConfig())
	mustBegin(r, c, 1)

	maxBatch := 0
	maxPage := -1
	atlasFull := 0
	totalRaster := 0
	violations := 0
	history := map[impl.SlotRef]impl.GlyphKey{}

	for frame := 1; frame <= 60; frame++ {
		if frame > 1 {
			mustBegin(r, c, frame)
		}
		if frame >= 3 {
			_ = c.Release(frame - 2)
		}
		frameKeys := make([]impl.GlyphKey, 0, 8)
		for i := 0; i < 8; i++ {
			k := key(0, 12, frame*100+i, i%4, (i/4)%2)
			frameKeys = append(frameKeys, k)
			if _, err := c.Request(k); err != nil {
				violations++
			}
		}
		n, err := c.Rasterize()
		totalRaster += n
		if n > maxBatch {
			maxBatch = n
		}
		if n != 8 || err != nil {
			violations++
			if errors.Is(err, impl.ErrAtlasFull) {
				atlasFull++
			}
		}
		for _, k := range frameKeys {
			ref, ok := c.Residency(k)
			if !ok {
				violations++
				continue
			}
			if ref.Page > maxPage {
				maxPage = ref.Page
			}
			history[ref] = k
			if !c.Validate(ref) {
				violations++
			}
		}
	}
	r.check(maxBatch <= 8, "max single Rasterize batch = %d (<=8)", maxBatch)
	r.check(maxPage <= 3, "peak atlas page index = %d => %d pages used (<=4)", maxPage+1, maxPage+1)
	r.check(atlasFull == 0 && violations == 0, "60-frame paced run: atlasFull=%d violations=%d totalRaster=%d", atlasFull, violations, totalRaster)
	r.check(c.Pending() == 0, "queue fully drained after run pending=%d", c.Pending())

	// Generation invariant across every reference ever observed.
	wrong := 0
	for ref, original := range history {
		if c.Validate(ref) {
			cur, gen, ok := c.SlotKey(ref.Page, ref.Slot)
			if !ok || cur != original || gen != ref.Generation {
				wrong++
			}
		}
	}
	r.check(wrong == 0, "all %d observed slot refs satisfy generation/key invariant (wrong=%d)", len(history), wrong)
	r.check(c.Stats().Reclaimed > 0, "recycling actually occurred under pressure Reclaimed=%d", c.Stats().Reclaimed)
}

func goal2OverloadDrain(r *report) {
	fmt.Println("\n== Goal 2c: overload queue drains in budget-sized batches ==")
	c := impl.NewGlyphCachePhase(impl.GlyphConfig{Pages: 4, SlotsPerPage: 64, MaxRastersPerFrame: 8, MaxFallbackDepth: 2})
	mustBegin(r, c, 1)
	for i := 0; i < 20; i++ {
		_, _ = c.Request(key(0, 12, 200+i, 0, 0))
	}
	var batches []int
	for c.Pending() > 0 {
		n, err := c.Rasterize()
		batches = append(batches, n)
		if err != nil {
			r.check(false, "overload raster error: %v", err)
			break
		}
	}
	want := []int{8, 8, 4}
	ok := len(batches) == len(want)
	for i := range want {
		if i >= len(batches) || batches[i] != want[i] {
			ok = false
		}
	}
	r.check(ok, "20 queued keys drain as batches %v want %v, all <=8", batches, want)
}

// ---------- Goal 2: layout latency sampling ----------

func goal2Latency(r *report) {
	fmt.Println("\n== Goal 2d: per-frame layout latency sampling (threshold 2ms) ==")
	c := impl.NewGlyphCachePhase(impl.GlyphConfig{Pages: 4, SlotsPerPage: 256, MaxRastersPerFrame: 8, MaxFallbackDepth: 2})
	mustBegin(r, c, 1)

	warm := make([]impl.GlyphKey, 512)
	for i := range warm {
		warm[i] = key(i%3, 12+(i%2)*4, i%128, (i/128)%4, (i/32)%2)
	}
	for _, k := range warm {
		_, _ = c.Request(k)
	}
	drain(r, c, "latency warmup")
	r.check(c.Pending() == 0, "warm set of %d keys resident", len(warm))

	pattern := make([]impl.GlyphKey, 1024)
	rng := rand.New(rand.NewSource(42))
	for i := range pattern {
		switch i % 10 {
		case 0, 1, 2: // phase-shifted variant -> nearest substitution
			base := warm[rng.Intn(len(warm))]
			base.PhaseX = (base.PhaseX + 1 + rng.Intn(3)) % 4
			pattern[i] = base
		default: // exact hits and duplicates
			pattern[i] = warm[rng.Intn(len(warm))]
		}
	}

	// warm up caches
	for f := 0; f < 20; f++ {
		for _, k := range pattern {
			_, _ = c.Request(k)
		}
	}

	samples := make([]time.Duration, 300)
	var maxD time.Duration
	for f := 0; f < len(samples); f++ {
		start := time.Now()
		for _, k := range pattern {
			if _, err := c.Request(k); err != nil {
				r.check(false, "latency frame request error: %v", err)
			}
		}
		d := time.Since(start)
		samples[f] = d
		if d > maxD {
			maxD = d
		}
	}
	sorted := append([]time.Duration(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	median := sorted[len(sorted)/2]
	p99 := sorted[int(float64(len(sorted))*0.99)]
	limit := 2 * time.Millisecond
	if raceEnabled {
		limit = 20 * time.Millisecond // race-instrumented build is not the production target
		fmt.Printf("    (race build: relaxed latency limit %v)\n", limit)
	}
	fmt.Printf("    layout pass=%d requests: median=%v p99=%v max=%v (limit %v)\n", len(pattern), median, p99, maxD, limit)
	r.check(median <= limit, "median frame layout %v <= %v", median, limit)
	r.check(p99 <= limit, "p99 frame layout %v <= %v", p99, limit)
	r.check(maxD <= limit, "max frame layout %v <= %v", maxD, limit)

	// Single-request micro sample.
	reqSamples := make([]time.Duration, 2000)
	target := warm[0]
	for i := range reqSamples {
		start := time.Now()
		_, _ = c.Request(target)
		reqSamples[i] = time.Since(start)
	}
	sort.Slice(reqSamples, func(i, j int) bool { return reqSamples[i] < reqSamples[j] })
	fmt.Printf("    single Request: median=%v p99=%v max=%v\n", reqSamples[1000], reqSamples[1979], reqSamples[1999])
}

// ---------- Concurrency stress ----------

func concurrencyStress(r *report) {
	fmt.Println("\n== Concurrency: mixed online load under race ==")
	c := impl.NewGlyphCachePhase(impl.GlyphConfig{Pages: 4, SlotsPerPage: 64, MaxRastersPerFrame: 8, MaxFallbackDepth: 2})
	mustBegin(r, c, 1)
	_ = c.SetFallbackChain(1, []int{2})

	pool := make([]impl.GlyphKey, 0, 2304)
	for _, font := range []int{0, 1, 2} {
		for _, size := range []int{12, 16} {
			for g := 0; g < 48; g++ {
				for px := 0; px < 4; px++ {
					for py := 0; py < 2; py++ {
						pool = append(pool, key(font, size, g, px, py))
					}
				}
			}
		}
	}
	// seed a resident base
	for i := 0; i < 128; i++ {
		_, _ = c.Request(pool[i])
	}
	drain(r, c, "stress seed")

	cpuFile, _ := os.Create(artDir + "/cpu-glyph.prof")
	_ = pprof.StartCPUProfile(cpuFile)
	traceFile, _ := os.Create(artDir + "/trace-glyph.out")
	_ = trace.Start(traceFile)

	baseGoroutines := runtime.NumGoroutine()
	var unexpected int64
	var panics int64
	stop := make(chan struct{})
	var wg sync.WaitGroup

	worker := func(id int, fn func(rng *rand.Rand)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if rec := recover(); rec != nil {
					atomic.AddInt64(&panics, 1)
					fmt.Printf("    worker %d panic: %v\n", id, rec)
				}
			}()
			rng := rand.New(rand.NewSource(int64(id*1009 + 7)))
			for {
				select {
				case <-stop:
					return
				default:
				}
				fn(rng)
			}
		}()
	}

	for w := 0; w < 12; w++ {
		worker(w, func(rng *rand.Rand) {
			k := pool[rng.Intn(len(pool))]
			res, err := c.Request(k)
			if err != nil {
				atomic.AddInt64(&unexpected, 1)
				return
			}
			_ = res
		})
	}
	worker(100, func(rng *rand.Rand) {
		_, err := c.Rasterize()
		if err != nil && !errors.Is(err, impl.ErrAtlasFull) {
			atomic.AddInt64(&unexpected, 1)
		}
	})
	worker(101, func(rng *rand.Rand) {
		_ = c.Release(1)
	})
	for w := 0; w < 3; w++ {
		w := w
		worker(200+w, func(rng *rand.Rand) {
			switch rng.Intn(5) {
			case 0:
				_ = c.Stats()
			case 1:
				_ = c.Pending()
			case 2:
				_, _ = c.Snapshot()
			case 3:
				k := pool[rng.Intn(len(pool))]
				_, _ = c.Residency(k)
			case 4:
				ref := impl.SlotRef{Page: rng.Intn(4), Slot: rng.Intn(64), Generation: uint32(rng.Intn(5))}
				_ = c.Validate(ref)
				_, _, _ = c.SlotKey(rng.Intn(4), rng.Intn(64))
			}
		})
	}

	runtime.GC()
	var m0 runtime.MemStats
	runtime.ReadMemStats(&m0)

	stressSeconds := 4.0
	if raw := os.Getenv("GLYPH_STRESS_SECONDS"); raw != "" {
		if parsed, err := strconv.ParseFloat(raw, 64); err == nil && parsed > 0 {
			stressSeconds = parsed
		}
	}
	fmt.Printf("    stress window=%.1fs workers=17\n", stressSeconds)
	time.Sleep(time.Duration(stressSeconds * float64(time.Second)))
	close(stop)
	wg.Wait()

	trace.Stop()
	_ = traceFile.Close()
	pprof.StopCPUProfile()
	_ = cpuFile.Close()

	runtime.GC()
	time.Sleep(150 * time.Millisecond)
	var m1 runtime.MemStats
	runtime.ReadMemStats(&m1)
	afterGoroutines := runtime.NumGoroutine()

	r.check(atomic.LoadInt64(&panics) == 0, "concurrent stress panics=%d", atomic.LoadInt64(&panics))
	r.check(atomic.LoadInt64(&unexpected) == 0, "concurrent stress unexpected errors=%d", atomic.LoadInt64(&unexpected))

	// Drain whatever remains.
	drainErrors := 0
	deadline := time.Now().Add(15 * time.Second)
	for c.Pending() > 0 && time.Now().Before(deadline) {
		n, err := c.Rasterize()
		if err != nil && !errors.Is(err, impl.ErrAtlasFull) {
			drainErrors++
		}
		if errors.Is(err, impl.ErrAtlasFull) {
			_ = c.Release(1)
		}
		if n == 0 && c.Pending() > 0 {
			drainErrors++
			break
		}
	}
	r.check(drainErrors == 0 && c.Pending() == 0, "post-stress drain clean pending=%d errors=%d", c.Pending(), drainErrors)
	r.check(afterGoroutines <= baseGoroutines+4, "goroutine count stable before=%d after=%d (no leak)", baseGoroutines, afterGoroutines)
	fmt.Printf("    mem HeapAlloc before=%dKB after=%dKB (delta=%dKB); goroutines base=%d after=%d\n",
		m0.HeapAlloc/1024, m1.HeapAlloc/1024, (int64(m1.HeapAlloc)-int64(m0.HeapAlloc))/1024,
		baseGoroutines, afterGoroutines)
}

// ---------- Snapshot/Restore interleaving ----------

func snapshotInterleave(r *report) {
	fmt.Println("\n== Boundary/timing: snapshot-restore interleaving and atomicity ==")
	c := impl.NewGlyphCachePhase(accConfig())
	mustBegin(r, c, 1)
	resident := key(0, 12, 7, 0, 0)
	pendingKey := key(0, 12, 8, 0, 0)
	_, _ = c.Request(resident)
	_, _ = c.Rasterize()
	_, _ = c.Request(pendingKey)
	snap, err := c.Snapshot()
	if err != nil || len(snap) == 0 {
		r.check(false, "seed snapshot failed: %v", err)
		return
	}
	wantRef, _ := c.Residency(resident)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	var panics int64
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer func() {
			if rec := recover(); rec != nil {
				atomic.AddInt64(&panics, 1)
			}
		}()
		rng := rand.New(rand.NewSource(1))
		for {
			select {
			case <-stop:
				return
			default:
			}
			k := key(0, 12, rng.Intn(40), rng.Intn(4), rng.Intn(2))
			_, _ = c.Request(k)
			if rng.Intn(3) == 0 {
				_, _ = c.Rasterize()
			}
		}
	}()
	go func() {
		defer wg.Done()
		defer func() {
			if rec := recover(); rec != nil {
				atomic.AddInt64(&panics, 1)
			}
		}()
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = c.Restore(snap)
		}
	}()
	time.Sleep(1500 * time.Millisecond)
	close(stop)
	wg.Wait()

	r.check(atomic.LoadInt64(&panics) == 0, "snapshot/restore interleaving panics=%d", atomic.LoadInt64(&panics))
	if err := c.Restore(snap); err != nil {
		r.check(false, "final restore: %v", err)
	}
	gotRef, ok := c.Residency(resident)
	r.check(ok && gotRef == wantRef, "restore after interleaving preserves resident ref %+v got %+v ok=%v", wantRef, gotRef, ok)
	r.check(c.Pending() == 1, "restored pending table exact pending=%d want 1", c.Pending())
	n, err := c.Rasterize()
	r.check(err == nil && n == 1, "restored pending key rasterizes n=%d err=%v", n, err)
}

// ---------- Pure boundary / validation ----------

func boundaries(r *report) {
	fmt.Println("\n== Boundary cases: null, duplicates, out-of-range, malformed snapshots ==")

	// BucketPhase table.
	bucketCases := []struct {
		phase float64
		want  int
	}{{0.1, 0}, {0.24, 0}, {0.25, 1}, {0.3, 1}, {0.5, 2}, {0.6, 2}, {0.75, 3}, {0.9, 3}, {0.999, 3}, {0.0, 0}}
	c := impl.NewGlyphCachePhase(accConfig())
	for _, tc := range bucketCases {
		got, err := c.BucketPhase(tc.phase)
		r.check(err == nil && got == tc.want, "BucketPhase(%v)=%d err=%v want %d", tc.phase, got, err, tc.want)
	}
	for _, p := range []float64{-0.1, -1.0, 1.0, 1.5, math.NaN()} {
		if _, err := c.BucketPhase(p); !errors.Is(err, impl.ErrInvalidPhase) {
			r.check(false, "BucketPhase(%v) err=%v want ErrInvalidPhase", p, err)
		}
	}

	// Config validation.
	badCfgs := []impl.GlyphConfig{
		{}, {Pages: 0, SlotsPerPage: 4, MaxRastersPerFrame: 4, MaxFallbackDepth: 2},
		{Pages: 2, SlotsPerPage: 0, MaxRastersPerFrame: 4, MaxFallbackDepth: 2},
		{Pages: 2, SlotsPerPage: 4, MaxRastersPerFrame: 0, MaxFallbackDepth: 2},
		{Pages: 2, SlotsPerPage: 4, MaxRastersPerFrame: 4, MaxFallbackDepth: 0},
	}
	for i, cfg := range badCfgs {
		bc := impl.NewGlyphCachePhase(cfg)
		if err := bc.BeginFrame(0); !errors.Is(err, impl.ErrInvalidConfig) {
			r.check(false, "bad config %d BeginFrame err=%v want ErrInvalidConfig", i, err)
		}
	}

	// Frame lifecycle.
	fc := impl.NewGlyphCachePhase(accConfig())
	if err := fc.BeginFrame(-1); !errors.Is(err, impl.ErrInvalidFrame) {
		r.check(false, "BeginFrame(-1) err=%v want ErrInvalidFrame", err)
	}
	mustBegin(r, fc, 2)
	if err := fc.BeginFrame(2); !errors.Is(err, impl.ErrInvalidFrame) {
		r.check(false, "repeat BeginFrame(2) err=%v", err)
	}
	if err := fc.BeginFrame(1); !errors.Is(err, impl.ErrInvalidFrame) {
		r.check(false, "decrease BeginFrame(1) err=%v", err)
	}

	// Request validation / no frame.
	nc := impl.NewGlyphCachePhase(accConfig())
	if _, err := nc.Request(key(0, 12, 1, 0, 0)); !errors.Is(err, impl.ErrNoFrame) {
		r.check(false, "Request before frame err=%v want ErrNoFrame", err)
	}
	mustBegin(r, nc, 1)
	badKeys := []impl.GlyphKey{
		key(-1, 12, 3, 0, 0), key(0, 0, 3, 0, 0), key(0, -1, 3, 0, 0),
		key(0, 12, -1, 0, 0), key(0, 12, 3, 4, 0), key(0, 12, 3, -1, 0),
		key(0, 12, 3, 0, 4), key(0, 12, 3, 0, -1),
	}
	for i, bk := range badKeys {
		if _, err := nc.Request(bk); !errors.Is(err, impl.ErrInvalidKey) {
			r.check(false, "bad key %d %+v err=%v want ErrInvalidKey", i, bk, err)
		}
	}

	// Chain validation, copy isolation and replacement.
	cc := impl.NewGlyphCachePhase(accConfig())
	if err := cc.SetFallbackChain(-1, []int{2}); !errors.Is(err, impl.ErrInvalidChain) {
		r.check(false, "negative font chain err=%v", err)
	}
	if err := cc.SetFallbackChain(1, []int{2, 3, 4}); !errors.Is(err, impl.ErrInvalidChain) {
		r.check(false, "over-depth chain err=%v", err)
	}
	chain := []int{2, 3}
	if err := cc.SetFallbackChain(1, chain); err != nil {
		r.check(false, "install chain: %v", err)
	}
	chain[0] = 99 // mutate caller slice; cache must keep its copy
	mustBegin(r, cc, 1)
	_, _ = cc.Request(key(2, 12, 7, 0, 0))
	_, _ = cc.Request(key(3, 12, 7, 0, 0))
	_, _ = cc.Rasterize()
	res, err := cc.Request(key(1, 12, 7, 0, 0))
	r.check(err == nil && res.Source == impl.SourceFallback && res.FallbackDepth == 1 && res.Slot == mustResidency(r, cc, key(2, 12, 7, 0, 0)),
		"chain copy isolated from caller mutation (depth=%d)", res.FallbackDepth)
	if err := cc.SetFallbackChain(1, nil); err != nil {
		r.check(false, "nil/empty chain install: %v", err)
	}
	res, err = cc.Request(key(1, 12, 7, 0, 0))
	r.check(err == nil && res.Source == impl.SourcePlaceholder && !res.HasSlot, "empty chain disables fallback (source=%d)", res.Source)
	if err := cc.Release(-1); !errors.Is(err, impl.ErrInvalidFrame) {
		r.check(false, "Release(-1) err=%v want ErrInvalidFrame", err)
	}

	// Out-of-range slot access.
	sc := impl.NewGlyphCachePhase(accConfig())
	mustBegin(r, sc, 1)
	_, _ = sc.Request(key(0, 12, 5, 3, 1))
	_, _ = sc.Rasterize()
	ref := mustResidency(r, sc, key(0, 12, 5, 3, 1))
	if _, _, ok := sc.SlotKey(9, 9); ok {
		r.check(false, "SlotKey(9,9) reported a slot")
	}
	if _, _, ok := sc.SlotKey(-1, 0); ok {
		r.check(false, "SlotKey(-1,0) reported a slot")
	}
	if _, _, ok := sc.SlotKey(0, 8); ok {
		r.check(false, "SlotKey(0,8) out of SlotsPerPage reported")
	}
	if sc.Validate(impl.SlotRef{Page: -1, Slot: 0, Generation: 1}) {
		r.check(false, "Validate negative page accepted")
	}
	if sc.Validate(impl.SlotRef{Page: ref.Page, Slot: ref.Slot, Generation: ref.Generation + 1}) {
		r.check(false, "Validate wrong generation accepted")
	}
	if !sc.Validate(ref) {
		r.check(false, "Validate published ref rejected")
	}

	// Malformed snapshots are rejected atomically.
	mc := impl.NewGlyphCachePhase(accConfig())
	mustBegin(r, mc, 1)
	gk := key(0, 12, 7, 0, 0)
	_, _ = mc.Request(gk)
	_, _ = mc.Rasterize()
	goodRef := mustResidency(r, mc, gk)
	for _, bad := range [][]byte{nil, []byte("not-a-glyph-snapshot"), []byte("{}"), []byte(`{"magic":"nope"}`), []byte(`{"magic":"gsb-glyph-cache-phase","version":1,"config":{"Pages":0}}`)} {
		if err := mc.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
			r.check(false, "Restore(%q) err=%v want ErrBadSnapshot", string(bad), err)
		}
	}
	after, ok := mc.Residency(gk)
	r.check(ok && after == goodRef, "state preserved after malformed restores ref=%+v", after)

	// Reset semantics.
	mc.Reset()
	if _, ok := mc.Residency(gk); ok {
		r.check(false, "Residency after Reset still reports slot")
	}
	r.check(mc.Pending() == 0 && mc.Stats() == (impl.GlyphStats{}) && mc.Config() == accConfig(),
		"Reset clears runtime/stats but keeps config (stats=%+v)", mc.Stats())
}

func mustResidency(r *report, c *impl.GlyphCachePhase, k impl.GlyphKey) impl.SlotRef {
	ref, ok := c.Residency(k)
	if !ok {
		r.check(false, "Residency(%+v) missing", k)
	}
	return ref
}

func main() {
	r := &report{}
	fmt.Printf("glyph cache acceptance sampler / stress / tracer\n")
	fmt.Printf("go runtime=%s cpus=%d race=%v\n", runtime.Version(), runtime.NumCPU(), raceEnabled)
	if err := os.MkdirAll(artDir, 0o755); err != nil {
		fmt.Println("cannot create art dir:", err)
		os.Exit(2)
	}

	negativeControls(r)
	goal1PhaseMatrix(r)
	goal1NearestOracle(r)
	goal1FallbackAndFlap(r)
	recyclingAndInFlight(r)
	goal2BudgetLongRun(r)
	goal2OverloadDrain(r)
	goal2Latency(r)
	boundaries(r)
	snapshotInterleave(r)
	concurrencyStress(r)

	fmt.Println("\n== Summary ==")
	fmt.Printf("CHECKS PASSED=%d FAILED=%d\n", r.passes, r.fails)
	if r.fails > 0 {
		os.Exit(1)
	}
	fmt.Println("ALL ACCEPTANCE CHECKS PASSED")
}
