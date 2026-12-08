package task

import (
	"errors"
	"math"
	"testing"

	impl "gsb/batch67-go-game-render-08"
)

func glyphConfig() impl.GlyphConfig {
	return impl.GlyphConfig{Pages: 2, SlotsPerPage: 4, MaxRastersPerFrame: 4, MaxFallbackDepth: 2}
}

func glyphKey(font, size, glyph, phaseX, phaseY int) impl.GlyphKey {
	return impl.GlyphKey{Font: font, Size: size, Glyph: glyph, PhaseX: phaseX, PhaseY: phaseY}
}

func mustGlyphBegin(t *testing.T, c *impl.GlyphCachePhase, frame int) {
	t.Helper()
	if err := c.BeginFrame(frame); err != nil {
		t.Fatalf("BeginFrame(%d) failed: %v", frame, err)
	}
}

func mustRequestGlyph(t *testing.T, c *impl.GlyphCachePhase, key impl.GlyphKey) impl.ResolvedGlyph {
	t.Helper()
	resolved, err := c.Request(key)
	if err != nil {
		t.Fatalf("Request(%+v) failed: %v", key, err)
	}
	return resolved
}

func mustRasterizeGlyph(t *testing.T, c *impl.GlyphCachePhase) int {
	t.Helper()
	count, err := c.Rasterize()
	if err != nil {
		t.Fatalf("Rasterize failed: %v", err)
	}
	return count
}

func TestConfigAndBeginFrameValidation(t *testing.T) {
	badConfigs := []impl.GlyphConfig{
		{Pages: 0, SlotsPerPage: 4, MaxRastersPerFrame: 4, MaxFallbackDepth: 2},
		{Pages: 2, SlotsPerPage: 0, MaxRastersPerFrame: 4, MaxFallbackDepth: 2},
		{Pages: 2, SlotsPerPage: 4, MaxRastersPerFrame: 0, MaxFallbackDepth: 2},
		{Pages: 2, SlotsPerPage: 4, MaxRastersPerFrame: 4, MaxFallbackDepth: 0},
	}
	for i, cfg := range badConfigs {
		c := impl.NewGlyphCachePhase(cfg)
		if err := c.BeginFrame(0); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("config case %d error = %v, want ErrInvalidConfig", i, err)
		}
	}
	c := impl.NewGlyphCachePhase(glyphConfig())
	if err := c.BeginFrame(-1); !errors.Is(err, impl.ErrInvalidFrame) {
		t.Fatalf("negative frame error = %v, want ErrInvalidFrame", err)
	}
	mustGlyphBegin(t, c, 2)
	if err := c.BeginFrame(2); !errors.Is(err, impl.ErrInvalidFrame) {
		t.Fatalf("repeated frame error = %v, want ErrInvalidFrame", err)
	}
	if err := c.BeginFrame(1); !errors.Is(err, impl.ErrInvalidFrame) {
		t.Fatalf("decreasing frame error = %v, want ErrInvalidFrame", err)
	}
	if got := c.Config(); got != glyphConfig() {
		t.Fatalf("Config = %+v, want %+v", got, glyphConfig())
	}
	if stats := c.Stats(); stats.Frame != 2 {
		t.Fatalf("Stats.Frame = %d, want 2", stats.Frame)
	}
}

func TestBucketPhaseMapsQuarterPixels(t *testing.T) {
	c := impl.NewGlyphCachePhase(glyphConfig())
	cases := []struct {
		phase float64
		want  int
	}{
		{0.1, 0},
		{0.24, 0},
		{0.3, 1},
		{0.6, 2},
		{0.9, 3},
	}
	for _, tc := range cases {
		got, err := c.BucketPhase(tc.phase)
		if err != nil {
			t.Fatalf("BucketPhase(%v) failed: %v", tc.phase, err)
		}
		if got != tc.want {
			t.Fatalf("BucketPhase(%v) = %d, want %d", tc.phase, got, tc.want)
		}
	}
	for _, phase := range []float64{-0.1, 1.0, math.NaN()} {
		if _, err := c.BucketPhase(phase); !errors.Is(err, impl.ErrInvalidPhase) {
			t.Fatalf("BucketPhase(%v) error = %v, want ErrInvalidPhase", phase, err)
		}
	}
}

func TestRequestValidatesKey(t *testing.T) {
	c := impl.NewGlyphCachePhase(glyphConfig())
	if _, err := c.Request(glyphKey(0, 12, 3, 0, 0)); !errors.Is(err, impl.ErrNoFrame) {
		t.Fatalf("request before frame error = %v, want ErrNoFrame", err)
	}
	mustGlyphBegin(t, c, 1)
	badKeys := []impl.GlyphKey{
		glyphKey(-1, 12, 3, 0, 0),
		glyphKey(0, 0, 3, 0, 0),
		glyphKey(0, 12, -1, 0, 0),
		glyphKey(0, 12, 3, 4, 0),
		glyphKey(0, 12, 3, 0, -1),
	}
	for i, key := range badKeys {
		if _, err := c.Request(key); !errors.Is(err, impl.ErrInvalidKey) {
			t.Fatalf("key case %d error = %v, want ErrInvalidKey", i, err)
		}
	}
}

func TestMissQueuesOnceAndReturnsPlaceholder(t *testing.T) {
	c := impl.NewGlyphCachePhase(glyphConfig())
	mustGlyphBegin(t, c, 1)
	key := glyphKey(0, 12, 7, 0, 0)
	first := mustRequestGlyph(t, c, key)
	if first.HasSlot || first.Source != impl.SourcePlaceholder {
		t.Fatalf("first resolution = %+v, want a placeholder without a slot", first)
	}
	second := mustRequestGlyph(t, c, key)
	if second.HasSlot || second.Source != impl.SourcePlaceholder {
		t.Fatalf("second resolution = %+v, want a placeholder without a slot", second)
	}
	if pending := c.Pending(); pending != 1 {
		t.Fatalf("Pending = %d, want the key queued exactly once", pending)
	}
	stats := c.Stats()
	if stats.Requests != 2 || stats.Placeholders != 2 || stats.Rasterized != 0 {
		t.Fatalf("Stats = %+v, want two requests and two placeholders", stats)
	}
}

func TestRasterizePublishesSlot(t *testing.T) {
	c := impl.NewGlyphCachePhase(glyphConfig())
	mustGlyphBegin(t, c, 1)
	key := glyphKey(0, 12, 7, 0, 0)
	mustRequestGlyph(t, c, key)
	if count := mustRasterizeGlyph(t, c); count != 1 {
		t.Fatalf("Rasterize count = %d, want 1", count)
	}
	if pending := c.Pending(); pending != 0 {
		t.Fatalf("Pending after Rasterize = %d, want 0", pending)
	}
	ref, ok := c.Residency(key)
	if !ok {
		t.Fatalf("Residency(%+v) missing after rasterization", key)
	}
	if ref != (impl.SlotRef{Page: 0, Slot: 0, Generation: 1}) {
		t.Fatalf("Residency = %+v, want page 0 slot 0 generation 1", ref)
	}
	resolved := mustRequestGlyph(t, c, key)
	if !resolved.HasSlot || resolved.Source != impl.SourceExact || resolved.Slot != ref {
		t.Fatalf("resolution = %+v, want the exact resident slot %+v", resolved, ref)
	}
	if stats := c.Stats(); stats.Rasterized != 1 || stats.Hits != 1 {
		t.Fatalf("Stats = %+v, want one rasterized glyph and one hit", stats)
	}
}

func TestPhaseBucketsUseSeparateSlots(t *testing.T) {
	c := impl.NewGlyphCachePhase(glyphConfig())
	mustGlyphBegin(t, c, 1)
	left := glyphKey(0, 12, 7, 0, 0)
	center := glyphKey(0, 12, 7, 2, 0)
	mustRequestGlyph(t, c, left)
	mustRequestGlyph(t, c, center)
	if count := mustRasterizeGlyph(t, c); count != 2 {
		t.Fatalf("Rasterize count = %d, want 2", count)
	}
	leftRef, ok := c.Residency(left)
	if !ok {
		t.Fatalf("left phase key missing")
	}
	centerRef, ok := c.Residency(center)
	if !ok {
		t.Fatalf("center phase key missing")
	}
	if leftRef == centerRef {
		t.Fatalf("both phase buckets share slot %+v, want separate slots", leftRef)
	}
}

func TestSameKeyReusesOneSlot(t *testing.T) {
	c := impl.NewGlyphCachePhase(glyphConfig())
	mustGlyphBegin(t, c, 1)
	key := glyphKey(1, 16, 9, 1, 2)
	mustRequestGlyph(t, c, key)
	mustRequestGlyph(t, c, key)
	if count := mustRasterizeGlyph(t, c); count != 1 {
		t.Fatalf("Rasterize count = %d, want 1", count)
	}
	first, ok := c.Residency(key)
	if !ok {
		t.Fatalf("key missing after rasterization")
	}
	if count := mustRasterizeGlyph(t, c); count != 0 {
		t.Fatalf("second Rasterize count = %d, want 0", count)
	}
	second, ok := c.Residency(key)
	if !ok || second != first {
		t.Fatalf("Residency = %+v/%v, want the same slot %+v", second, ok, first)
	}
}

func TestNearestPhaseSubstitution(t *testing.T) {
	c := impl.NewGlyphCachePhase(glyphConfig())
	mustGlyphBegin(t, c, 1)
	resident := glyphKey(0, 12, 7, 0, 0)
	mustRequestGlyph(t, c, resident)
	mustRasterizeGlyph(t, c)
	ref, ok := c.Residency(resident)
	if !ok {
		t.Fatalf("resident key missing")
	}
	substitute := glyphKey(0, 12, 7, 1, 0)
	resolved := mustRequestGlyph(t, c, substitute)
	if !resolved.HasSlot || resolved.Source != impl.SourceNearestPhase || resolved.Slot != ref {
		t.Fatalf("resolution = %+v, want the nearest phase slot %+v", resolved, ref)
	}
	if pending := c.Pending(); pending != 0 {
		t.Fatalf("Pending = %d, want no raster task for a substituted phase", pending)
	}
}

func TestFallbackChainStopsAtResidentGlyph(t *testing.T) {
	c := impl.NewGlyphCachePhase(glyphConfig())
	if err := c.SetFallbackChain(-1, []int{2}); !errors.Is(err, impl.ErrInvalidChain) {
		t.Fatalf("negative font chain error = %v, want ErrInvalidChain", err)
	}
	if err := c.SetFallbackChain(1, []int{2, 3, 4}); !errors.Is(err, impl.ErrInvalidChain) {
		t.Fatalf("over depth chain error = %v, want ErrInvalidChain", err)
	}
	if err := c.SetFallbackChain(1, []int{2, 3}); err != nil {
		t.Fatalf("SetFallbackChain failed: %v", err)
	}
	mustGlyphBegin(t, c, 1)
	fallbackKey := glyphKey(2, 12, 7, 0, 0)
	mustRequestGlyph(t, c, fallbackKey)
	mustRasterizeGlyph(t, c)
	ref, ok := c.Residency(fallbackKey)
	if !ok {
		t.Fatalf("fallback glyph missing")
	}
	resolved := mustRequestGlyph(t, c, glyphKey(1, 12, 7, 0, 0))
	if !resolved.HasSlot || resolved.Source != impl.SourceFallback || resolved.FallbackDepth != 1 || resolved.Slot != ref {
		t.Fatalf("resolution = %+v, want fallback depth 1 at slot %+v", resolved, ref)
	}
	if stats := c.Stats(); stats.Fallbacks != 1 {
		t.Fatalf("Stats.Fallbacks = %d, want 1", stats.Fallbacks)
	}
}

func TestRasterBudgetLimitsPerFrame(t *testing.T) {
	cfg := glyphConfig()
	cfg.MaxRastersPerFrame = 1
	c := impl.NewGlyphCachePhase(cfg)
	mustGlyphBegin(t, c, 1)
	mustRequestGlyph(t, c, glyphKey(0, 12, 1, 0, 0))
	mustRequestGlyph(t, c, glyphKey(0, 12, 2, 0, 0))
	if count := mustRasterizeGlyph(t, c); count != 1 {
		t.Fatalf("first Rasterize count = %d, want 1", count)
	}
	if pending := c.Pending(); pending != 1 {
		t.Fatalf("Pending = %d, want 1", pending)
	}
	if count := mustRasterizeGlyph(t, c); count != 1 {
		t.Fatalf("second Rasterize count = %d, want 1", count)
	}
	if pending := c.Pending(); pending != 0 {
		t.Fatalf("Pending after second Rasterize = %d, want 0", pending)
	}
}

func TestReclaimWaitsForWatermark(t *testing.T) {
	cfg := impl.GlyphConfig{Pages: 1, SlotsPerPage: 2, MaxRastersPerFrame: 2, MaxFallbackDepth: 2}
	c := impl.NewGlyphCachePhase(cfg)
	mustGlyphBegin(t, c, 1)
	first := glyphKey(0, 12, 1, 0, 0)
	second := glyphKey(0, 12, 2, 0, 0)
	mustRequestGlyph(t, c, first)
	mustRequestGlyph(t, c, second)
	if count := mustRasterizeGlyph(t, c); count != 2 {
		t.Fatalf("initial Rasterize count = %d, want 2", count)
	}
	stale, ok := c.Residency(first)
	if !ok {
		t.Fatalf("first glyph missing")
	}
	mustGlyphBegin(t, c, 2)
	third := glyphKey(0, 12, 3, 0, 0)
	mustRequestGlyph(t, c, third)
	if count, err := c.Rasterize(); count != 0 || !errors.Is(err, impl.ErrAtlasFull) {
		t.Fatalf("Rasterize with live slots = %d/%v, want 0/ErrAtlasFull", count, err)
	}
	if err := c.Release(1); err != nil {
		t.Fatalf("Release(1) failed: %v", err)
	}
	if count := mustRasterizeGlyph(t, c); count != 1 {
		t.Fatalf("Rasterize after Release count = %d, want 1", count)
	}
	fresh, ok := c.Residency(third)
	if !ok {
		t.Fatalf("third glyph missing after reclaim")
	}
	if fresh.Page != 0 || fresh.Slot != 0 || fresh.Generation != 2 {
		t.Fatalf("third glyph slot = %+v, want page 0 slot 0 generation 2", fresh)
	}
	if _, ok := c.Residency(first); ok {
		t.Fatalf("reclaimed glyph is still resident")
	}
	if c.Validate(stale) {
		t.Fatalf("stale slot reference is still valid")
	}
	if !c.Validate(fresh) {
		t.Fatalf("fresh slot reference is invalid")
	}
	if stats := c.Stats(); stats.Reclaimed != 1 {
		t.Fatalf("Stats.Reclaimed = %d, want 1", stats.Reclaimed)
	}
}

func TestSlotKeyAndValidateGeneration(t *testing.T) {
	c := impl.NewGlyphCachePhase(glyphConfig())
	mustGlyphBegin(t, c, 1)
	key := glyphKey(0, 12, 5, 3, 1)
	mustRequestGlyph(t, c, key)
	mustRasterizeGlyph(t, c)
	ref, ok := c.Residency(key)
	if !ok {
		t.Fatalf("key missing after rasterization")
	}
	gotKey, generation, ok := c.SlotKey(ref.Page, ref.Slot)
	if !ok || gotKey != key || generation != ref.Generation {
		t.Fatalf("SlotKey = %+v/%d/%v, want %+v/%d", gotKey, generation, ok, key, ref.Generation)
	}
	if _, _, ok := c.SlotKey(9, 9); ok {
		t.Fatalf("out of range SlotKey reported a slot")
	}
	if c.Validate(impl.SlotRef{Page: ref.Page, Slot: ref.Slot, Generation: ref.Generation + 1}) {
		t.Fatalf("Validate accepted a wrong generation")
	}
	if !c.Validate(ref) {
		t.Fatalf("Validate rejected the published generation")
	}
}

func TestSnapshotRestoreKeepsResidencyAndPending(t *testing.T) {
	c := impl.NewGlyphCachePhase(glyphConfig())
	mustGlyphBegin(t, c, 1)
	resident := glyphKey(0, 12, 7, 0, 0)
	mustRequestGlyph(t, c, resident)
	mustRasterizeGlyph(t, c)
	ref, ok := c.Residency(resident)
	if !ok {
		t.Fatalf("resident key missing")
	}
	mustGlyphBegin(t, c, 2)
	pendingKey := glyphKey(0, 12, 8, 0, 0)
	mustRequestGlyph(t, c, pendingKey)
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewGlyphCachePhase(impl.GlyphConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.Config(); got != glyphConfig() {
		t.Fatalf("restored config = %+v, want %+v", got, glyphConfig())
	}
	restoredRef, ok := restored.Residency(resident)
	if !ok || restoredRef != ref {
		t.Fatalf("restored residency = %+v/%v, want %+v", restoredRef, ok, ref)
	}
	if pending := restored.Pending(); pending != 1 {
		t.Fatalf("restored Pending = %d, want 1", pending)
	}
	resolved := mustRequestGlyph(t, restored, pendingKey)
	if resolved.Source != impl.SourcePlaceholder || resolved.HasSlot {
		t.Fatalf("pending resolution after restore = %+v, want a placeholder", resolved)
	}
	if count := mustRasterizeGlyph(t, restored); count != 1 {
		t.Fatalf("Rasterize after restore count = %d, want 1", count)
	}
	if _, ok := restored.Residency(pendingKey); !ok {
		t.Fatalf("pending key not published after restore")
	}
}

func TestMalformedSnapshotAndReset(t *testing.T) {
	c := impl.NewGlyphCachePhase(glyphConfig())
	mustGlyphBegin(t, c, 1)
	key := glyphKey(0, 12, 7, 0, 0)
	mustRequestGlyph(t, c, key)
	mustRasterizeGlyph(t, c)
	ref, ok := c.Residency(key)
	if !ok {
		t.Fatalf("resident key missing")
	}
	if err := c.Restore([]byte("not-a-glyph-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := c.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	after, ok := c.Residency(key)
	if !ok || after != ref {
		t.Fatalf("residency after malformed restore = %+v/%v, want %+v", after, ok, ref)
	}
	c.Reset()
	if _, ok := c.Residency(key); ok {
		t.Fatalf("Residency after Reset still reports a slot")
	}
	if pending := c.Pending(); pending != 0 {
		t.Fatalf("Pending after Reset = %d, want 0", pending)
	}
	if got := c.Stats(); got != (impl.GlyphStats{}) {
		t.Fatalf("Stats after Reset = %+v, want zero", got)
	}
	if got := c.Config(); got != glyphConfig() {
		t.Fatalf("Config after Reset = %+v, want %+v", got, glyphConfig())
	}
}

func TestStatsCountsRequests(t *testing.T) {
	c := impl.NewGlyphCachePhase(glyphConfig())
	mustGlyphBegin(t, c, 1)
	key := glyphKey(0, 12, 7, 0, 0)
	mustRequestGlyph(t, c, key)
	mustRasterizeGlyph(t, c)
	mustRequestGlyph(t, c, key)
	stats := c.Stats()
	want := impl.GlyphStats{Frame: 1, Requests: 2, Hits: 1, Misses: 1, Rasterized: 1, Fallbacks: 0, Placeholders: 1, Reclaimed: 0, Pending: 0}
	if stats != want {
		t.Fatalf("Stats = %+v, want %+v", stats, want)
	}
}
