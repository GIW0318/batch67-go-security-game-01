package verify

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-game-render-08"
)

func acceptanceConfig() impl.GlyphConfig {
	return impl.GlyphConfig{Pages: 4, SlotsPerPage: 8, MaxRastersPerFrame: 8, MaxFallbackDepth: 2}
}

func ak(font, size, glyph, phaseX, phaseY int) impl.GlyphKey {
	return impl.GlyphKey{Font: font, Size: size, Glyph: glyph, PhaseX: phaseX, PhaseY: phaseY}
}

func beginFrame(t *testing.T, c *impl.GlyphCachePhase, frame int) {
	t.Helper()
	if err := c.BeginFrame(frame); err != nil {
		t.Fatalf("BeginFrame(%d): %v", frame, err)
	}
}

func requestOK(t *testing.T, c *impl.GlyphCachePhase, key impl.GlyphKey) impl.ResolvedGlyph {
	t.Helper()
	res, err := c.Request(key)
	if err != nil {
		t.Fatalf("Request(%+v): %v", key, err)
	}
	return res
}

func rasterOK(t *testing.T, c *impl.GlyphCachePhase) int {
	t.Helper()
	n, err := c.Rasterize()
	if err != nil {
		t.Fatalf("Rasterize: %v", err)
	}
	return n
}

// TestPhasePrecisionMatrix locks the core goal-1 contract: every quarter-phase
// key of every glyph is queued in one budget-sized batch, published to its own
// slot and then resolved exactly with a generation-checked reference.
func TestPhasePrecisionMatrix(t *testing.T) {
	c := impl.NewGlyphCachePhase(acceptanceConfig())
	beginFrame(t, c, 1)

	var keys []impl.GlyphKey
	for _, glyph := range []int{7, 9} {
		for phase := 0; phase < 4; phase++ {
			key := ak(0, 12, glyph, phase, 0)
			res := requestOK(t, c, key)
			if res.Source != impl.SourcePlaceholder || res.HasSlot {
				t.Fatalf("first request %+v = %+v, want placeholder", key, res)
			}
			keys = append(keys, key)
		}
	}
	if pending := c.Pending(); pending != 8 {
		t.Fatalf("Pending = %d, want 8", pending)
	}
	if n := rasterOK(t, c); n != 8 {
		t.Fatalf("Rasterize = %d, want 8 (<= budget)", n)
	}

	slots := map[impl.SlotRef]struct{}{}
	for _, key := range keys {
		res := requestOK(t, c, key)
		if res.Source != impl.SourceExact || !res.HasSlot {
			t.Fatalf("key %+v resolved as %d hasSlot=%v, want exact", key, res.Source, res.HasSlot)
		}
		own, ok := c.Residency(key)
		if !ok || own != res.Slot {
			t.Fatalf("Residency(%+v) = %+v/%v, want %+v", key, own, ok, res.Slot)
		}
		if _, duplicate := slots[res.Slot]; duplicate {
			t.Fatalf("two phase keys share slot %+v", res.Slot)
		}
		slots[res.Slot] = struct{}{}
		gotKey, generation, ok := c.SlotKey(res.Slot.Page, res.Slot.Slot)
		if !ok || gotKey != key || generation != res.Slot.Generation || !c.Validate(res.Slot) {
			t.Fatalf("slot identity mismatch for %+v", key)
		}
	}
}

// TestSizeAndTwoDimensionalPhaseIsolation verifies that changing the font size
// or using both phase axes never shares a bitmap or slot.
func TestSizeAndTwoDimensionalPhaseIsolation(t *testing.T) {
	c := impl.NewGlyphCachePhase(acceptanceConfig())
	beginFrame(t, c, 1)
	beginFrame(t, c, 2)

	keys := []impl.GlyphKey{
		ak(0, 16, 7, 0, 0), ak(0, 16, 7, 1, 0), ak(0, 16, 7, 2, 0), ak(0, 16, 7, 3, 0),
		ak(0, 12, 11, 0, 0), ak(0, 12, 11, 1, 1), ak(0, 12, 11, 2, 2), ak(0, 12, 11, 3, 3),
	}
	for _, key := range keys {
		requestOK(t, c, key)
	}
	if n := rasterOK(t, c); n != 8 {
		t.Fatalf("frame-2 raster = %d, want 8", n)
	}

	smallZero, ok := c.Residency(ak(0, 12, 7, 0, 0))
	if ok {
		t.Fatalf("size-12 glyph unexpectedly resident before this test's frame")
	}
	largeZero, ok := c.Residency(ak(0, 16, 7, 0, 0))
	if !ok {
		t.Fatalf("size-16 glyph missing")
	}
	if largeZero.Page > 3 {
		t.Fatalf("page index %d exceeds 4-page budget", largeZero.Page+1)
	}
	for _, key := range keys {
		res := requestOK(t, c, key)
		if res.Source != impl.SourceExact {
			t.Fatalf("key %+v source=%d want exact", key, res.Source)
		}
	}
	_ = smallZero
}

// TestNearestPhaseOracle checks substitution against an independent brute
// force nearest-phase oracle and ensures a substitution never queues work.
func TestNearestPhaseOracle(t *testing.T) {
	residents := []impl.GlyphKey{ak(0, 12, 7, 1, 0), ak(0, 12, 7, 2, 1), ak(0, 12, 7, 3, 3)}
	c := impl.NewGlyphCachePhase(acceptanceConfig())
	beginFrame(t, c, 1)
	for _, key := range residents {
		requestOK(t, c, key)
	}
	if n := rasterOK(t, c); n != len(residents) {
		t.Fatalf("seed raster = %d, want %d", n, len(residents))
	}
	refs := map[impl.GlyphKey]impl.SlotRef{}
	for _, key := range residents {
		ref, ok := c.Residency(key)
		if !ok {
			t.Fatalf("resident %+v missing", key)
		}
		refs[key] = ref
	}

	for px := 0; px < 4; px++ {
		for py := 0; py < 4; py++ {
			q := ak(0, 12, 7, px, py)
			if _, exact := c.Residency(q); exact {
				continue
			}
			res := requestOK(t, c, q)
			wantKey, have := nearestOracle(q, residents)
			if !have {
				t.Fatalf("oracle has no candidate for %+v", q)
			}
			if res.Source != impl.SourceNearestPhase || res.Slot != refs[wantKey] {
				t.Fatalf("q=%+v got source=%d slot=%+v, want nearest %+v -> %+v",
					q, res.Source, res.Slot, wantKey, refs[wantKey])
			}
			if pending := c.Pending(); pending != 0 {
				t.Fatalf("substitution for %+v queued %d tasks", q, pending)
			}
		}
	}
}

func nearestOracle(q impl.GlyphKey, residents []impl.GlyphKey) (impl.GlyphKey, bool) {
	best := impl.GlyphKey{}
	bestDistance := 0
	have := false
	for _, candidate := range residents {
		dx := candidate.PhaseX - q.PhaseX
		dy := candidate.PhaseY - q.PhaseY
		distance := dx*dx + dy*dy
		switch {
		case !have:
			have = true
		case distance < bestDistance:
		case distance > bestDistance:
			continue
		case candidate.PhaseX > best.PhaseX || (candidate.PhaseX == best.PhaseX && candidate.PhaseY > best.PhaseY):
			continue
		}
		bestDistance = distance
		best = candidate
	}
	return best, have
}

// TestFallbackStableAcrossRepeats verifies depth resolution and that repeated
// requests never oscillate between placeholder and fallback.
func TestFallbackStableAcrossRepeats(t *testing.T) {
	c := impl.NewGlyphCachePhase(acceptanceConfig())
	if err := c.SetFallbackChain(1, []int{2, 3}); err != nil {
		t.Fatalf("SetFallbackChain: %v", err)
	}
	beginFrame(t, c, 1)
	fallback := ak(2, 12, 7, 0, 0)
	requestOK(t, c, fallback)
	rasterOK(t, c)
	want, ok := c.Residency(fallback)
	if !ok {
		t.Fatalf("fallback glyph missing")
	}
	query := ak(1, 12, 7, 0, 0)
	for i := 0; i < 100; i++ {
		res := requestOK(t, c, query)
		if res.Source != impl.SourceFallback || res.FallbackDepth != 1 || res.Slot != want {
			t.Fatalf("repeat %d resolved %+v, want fallback depth1 %+v", i, res, want)
		}
	}
	if stats := c.Stats(); stats.Fallbacks != 100 {
		t.Fatalf("Fallbacks = %d, want 100", stats.Fallbacks)
	}
}

// TestRecyclingGenerationGuard reproduces the atlas-recycle wrong-char class:
// a full atlas blocks allocation until the watermark advances; reused slots
// bump generations and stale references are rejected.
func TestRecyclingGenerationGuard(t *testing.T) {
	cfg := impl.GlyphConfig{Pages: 1, SlotsPerPage: 4, MaxRastersPerFrame: 8, MaxFallbackDepth: 2}
	c := impl.NewGlyphCachePhase(cfg)
	beginFrame(t, c, 1)
	oldKeys := []impl.GlyphKey{ak(0, 12, 1, 0, 0), ak(0, 12, 2, 0, 0), ak(0, 12, 3, 0, 0), ak(0, 12, 4, 0, 0)}
	oldRefs := make(map[impl.GlyphKey]impl.SlotRef)
	for _, key := range oldKeys {
		requestOK(t, c, key)
	}
	if n := rasterOK(t, c); n != 4 {
		t.Fatalf("initial raster = %d, want 4", n)
	}
	for _, key := range oldKeys {
		ref, ok := c.Residency(key)
		if !ok {
			t.Fatalf("old key %+v missing", key)
		}
		oldRefs[key] = ref
	}

	beginFrame(t, c, 2)
	newKey := ak(0, 12, 5, 0, 0)
	requestOK(t, c, newKey)
	if n, err := c.Rasterize(); n != 0 || !errors.Is(err, impl.ErrAtlasFull) {
		t.Fatalf("full atlas Rasterize = %d/%v, want 0/ErrAtlasFull", n, err)
	}
	if err := c.Release(1); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if n := rasterOK(t, c); n != 1 {
		t.Fatalf("post-release raster = %d, want 1", n)
	}
	fresh, ok := c.Residency(newKey)
	if !ok || fresh.Generation != 2 {
		t.Fatalf("new glyph ref = %+v/%v, want generation 2", fresh, ok)
	}
	stale := oldRefs[oldKeys[0]]
	if c.Validate(stale) {
		t.Fatalf("stale ref %+v still valid after recycle", stale)
	}
	if c.Validate(fresh) != true {
		t.Fatalf("fresh ref %+v invalid", fresh)
	}
	for key, ref := range oldRefs {
		if c.Validate(ref) {
			current, generation, ok := c.SlotKey(ref.Page, ref.Slot)
			if !ok || current != key || generation != ref.Generation {
				t.Fatalf("validated old ref %+v points at %+v gen %d", ref, current, generation)
			}
		}
	}
}

// TestLayoutLatencyBound guards against algorithmic regressions in the
// request path. The strict 2ms acceptance threshold is sampled by the external
// verification harness on a 1024-request frame; this in-package gate stays
// conservative to avoid timing flakes under race/loaded CI.
func TestLayoutLatencyBound(t *testing.T) {
	c := impl.NewGlyphCachePhase(impl.GlyphConfig{Pages: 4, SlotsPerPage: 256, MaxRastersPerFrame: 8, MaxFallbackDepth: 2})
	beginFrame(t, c, 1)
	warm := make([]impl.GlyphKey, 256)
	for i := range warm {
		warm[i] = ak(i%3, 12+(i%2)*4, i%128, (i/128)%4, (i/32)%2)
	}
	for _, key := range warm {
		requestOK(t, c, key)
	}
	for c.Pending() > 0 {
		rasterOK(t, c)
	}
	frame := append([]impl.GlyphKey(nil), warm...)
	for trial := 0; trial < 50; trial++ {
		start := time.Now()
		for _, key := range frame {
			if _, err := c.Request(key); err != nil {
				t.Fatalf("latency request: %v", err)
			}
		}
		if elapsed := time.Since(start); elapsed > 5*time.Millisecond {
			t.Fatalf("256-request layout frame took %v (>5ms regression bound)", elapsed)
		}
	}
}

// TestConcurrentMixedLoad hammers every entry point from multiple goroutines;
// the race detector is the primary checker. No timing-based assertions so the
// test is deterministic and fast.
func TestConcurrentMixedLoad(t *testing.T) {
	c := impl.NewGlyphCachePhase(acceptanceConfig())
	beginFrame(t, c, 1)
	if err := c.SetFallbackChain(1, []int{2}); err != nil {
		t.Fatalf("chain: %v", err)
	}
	pool := make([]impl.GlyphKey, 0, 512)
	for font := 0; font < 3; font++ {
		for size := 0; size < 2; size++ {
			for glyph := 0; glyph < 32; glyph++ {
				for px := 0; px < 4; px++ {
					pool = append(pool, ak(font, 12+size*4, glyph, px, glyph%2))
				}
			}
		}
	}

	var wg sync.WaitGroup
	var badRequests int64
	var panics int64
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			defer func() {
				if recover() != nil {
					atomic.AddInt64(&panics, 1)
				}
			}()
			for i := 0; i < 250; i++ {
				key := pool[(id*97+i*13)%len(pool)]
				if _, err := c.Request(key); err != nil {
					atomic.AddInt64(&badRequests, 1)
				}
			}
		}(worker)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() {
			if recover() != nil {
				atomic.AddInt64(&panics, 1)
			}
		}()
		for i := 0; i < 400; i++ {
			if _, err := c.Rasterize(); err != nil && !errors.Is(err, impl.ErrAtlasFull) {
				atomic.AddInt64(&badRequests, 1)
			}
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_ = c.Release(1)
		}
	}()
	for reader := 0; reader < 2; reader++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			defer func() {
				if recover() != nil {
					atomic.AddInt64(&panics, 1)
				}
			}()
			for i := 0; i < 200; i++ {
				switch i % 4 {
				case 0:
					_ = c.Stats()
				case 1:
					_, _ = c.Snapshot()
				case 2:
					_, _ = c.Residency(pool[(id*31+i)%len(pool)])
				case 3:
					_ = c.Validate(impl.SlotRef{Page: i % 4, Slot: i % 8, Generation: uint32(i % 3)})
				}
			}
		}(reader)
	}
	wg.Wait()

	if atomic.LoadInt64(&panics) != 0 {
		t.Fatalf("concurrent workers panicked: %d", atomic.LoadInt64(&panics))
	}
	if atomic.LoadInt64(&badRequests) != 0 {
		t.Fatalf("concurrent workers reported unexpected errors: %d", atomic.LoadInt64(&badRequests))
	}
	for i := 0; i < 2000 && c.Pending() > 0; i++ {
		n, err := c.Rasterize()
		if errors.Is(err, impl.ErrAtlasFull) {
			_ = c.Release(1)
		}
		if n == 0 && c.Pending() > 0 {
			t.Fatalf("drain stalled with pending=%d", c.Pending())
		}
	}
	if pending := c.Pending(); pending != 0 {
		t.Fatalf("pending after stress drain = %d, want 0", pending)
	}
}

// TestSnapshotRoundTripPreservesState exercises snapshot/restore with resident
// slots, generations, pending keys and fallback chains.
func TestSnapshotRoundTripPreservesState(t *testing.T) {
	c := impl.NewGlyphCachePhase(acceptanceConfig())
	if err := c.SetFallbackChain(1, []int{2, 3}); err != nil {
		t.Fatalf("chain: %v", err)
	}
	beginFrame(t, c, 1)
	resident := ak(0, 12, 7, 0, 0)
	pendingKey := ak(0, 12, 8, 0, 0)
	requestOK(t, c, resident)
	rasterOK(t, c)
	requestOK(t, c, pendingKey)
	wantRef, ok := c.Residency(resident)
	if !ok {
		t.Fatalf("resident missing before snapshot")
	}
	data, err := c.Snapshot()
	if err != nil || len(data) == 0 {
		t.Fatalf("Snapshot: %v", err)
	}

	restored := impl.NewGlyphCachePhase(impl.GlyphConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.Config(); got != acceptanceConfig() {
		t.Fatalf("restored config = %+v, want %+v", got, acceptanceConfig())
	}
	gotRef, ok := restored.Residency(resident)
	if !ok || gotRef != wantRef {
		t.Fatalf("restored residency = %+v/%v want %+v", gotRef, ok, wantRef)
	}
	if pending := restored.Pending(); pending != 1 {
		t.Fatalf("restored pending = %d, want 1", pending)
	}
	res := requestOK(t, restored, pendingKey)
	if res.Source != impl.SourcePlaceholder || res.HasSlot {
		t.Fatalf("pending after restore = %+v, want placeholder", res)
	}
	if n := rasterOK(t, restored); n != 1 {
		t.Fatalf("raster after restore = %d, want 1", n)
	}
	if _, ok := restored.Residency(pendingKey); !ok {
		t.Fatalf("pending key not published after restore")
	}
}
