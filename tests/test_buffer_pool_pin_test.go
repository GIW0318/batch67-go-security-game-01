package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-buffer-pool-pin"
)

func testPoolConfig() impl.PoolConfig {
	return impl.PoolConfig{
		Frames:      8,
		FrameBytes:  64,
		MaxPins:     4,
		EvictBudget: 2,
		MaxPending:  2,
	}
}

func newPinnedPool(t *testing.T, cfg impl.PoolConfig) *impl.PinnedFramePool {
	t.Helper()
	pool := impl.NewPinnedFramePool(cfg)
	if pool == nil {
		t.Fatal("NewPinnedFramePool returned nil")
	}
	return pool
}

func mustLoadPage(t *testing.T, pool *impl.PinnedFramePool, pageID int, payload string) impl.FrameInfo {
	t.Helper()
	info, err := pool.Load(pageID, []byte(payload))
	if err != nil {
		t.Fatalf("Load(%d, %q): %v", pageID, payload, err)
	}
	return info
}

func TestNewPoolStartsEmpty(t *testing.T) {
	cfg := testPoolConfig()
	pool := newPinnedPool(t, cfg)
	if got := pool.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := pool.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := pool.FrameCount(); got != cfg.Frames {
		t.Fatalf("FrameCount() = %d, want %d", got, cfg.Frames)
	}
	if got := pool.UsedFrames(); got != 0 {
		t.Fatalf("UsedFrames() = %d, want 0", got)
	}
	if got := pool.PinnedPages(); got != 0 {
		t.Fatalf("PinnedPages() = %d, want 0", got)
	}
	if got := pool.PendingPins(); got != 0 {
		t.Fatalf("PendingPins() = %d, want 0", got)
	}
	if got := pool.PoolView(); len(got) != 0 {
		t.Fatalf("PoolView() = %+v, want no frames", got)
	}
	if _, ok := pool.FrameOf(7); ok {
		t.Fatal("FrameOf reported a page that is not resident")
	}
	if _, ok := pool.PageOfFrame(0); ok {
		t.Fatal("PageOfFrame reported a page in a free frame")
	}
	if _, ok := pool.PinStat(7); ok {
		t.Fatal("PinStat reported a page that is not resident")
	}
	stats := pool.Stats()
	if stats.Pages != 0 || stats.Pinned != 0 || stats.Frames != 0 || stats.Loads != 0 || stats.Pins != 0 || stats.Unpins != 0 || stats.Evicted != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty pool at generation 1", stats)
	}
	audit := pool.Reconcile()
	if !audit.Consistent || audit.Frames != cfg.Frames || audit.Pages != 0 || audit.Pinned != 0 || audit.Pending != 0 || audit.Generation != 1 {
		t.Fatalf("Reconcile() = %+v, want a consistent empty pool", audit)
	}
	info := mustLoadPage(t, pool, 3, "abc")
	want := impl.FrameInfo{FrameID: 0, PageID: 3, Bytes: 3, Epoch: 1, Pins: 0, Generation: 2}
	if info != want {
		t.Fatalf("Load = %+v, want %+v", info, want)
	}
	if got := pool.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after the load", got)
	}
	if payload, ok := pool.Read(3); !ok || string(payload) != "abc" {
		t.Fatalf("Read(3) = %q/%v, want abc", payload, ok)
	}
	if page, ok := pool.PageOfFrame(0); !ok || page != 3 {
		t.Fatalf("PageOfFrame(0) = %d/%v, want 3", page, ok)
	}
	if got := pool.UsedFrames(); got != 1 {
		t.Fatalf("UsedFrames() = %d, want 1", got)
	}
	stored, ok := pool.FrameOf(3)
	if !ok || stored.FrameID != 0 || stored.Bytes != 3 || stored.Epoch != 1 {
		t.Fatalf("FrameOf(3) = %+v/%v, want frame 0 at epoch 1", stored, ok)
	}
	stat, ok := pool.PinStat(3)
	if !ok || stat.FrameID != 0 || stat.Pins != 0 || stat.Loads != 1 {
		t.Fatalf("PinStat(3) = %+v/%v, want frame 0 with no pin", stat, ok)
	}
	stats = pool.Stats()
	if stats.Pages != 1 || stats.Loads != 1 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one resident page", stats)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testPoolConfig()
	pool := newPinnedPool(t, cfg)
	wider := impl.PoolConfig{Frames: 16, FrameBytes: 128, MaxPins: 8, EvictBudget: 4, MaxPending: 4}
	if err := pool.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := pool.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := pool.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	invalid := []struct {
		name string
		cfg  impl.PoolConfig
	}{
		{"zero frames", impl.PoolConfig{Frames: 0, FrameBytes: 64, MaxPins: 2, EvictBudget: 2, MaxPending: 2}},
		{"zero frame bytes", impl.PoolConfig{Frames: 8, FrameBytes: 0, MaxPins: 2, EvictBudget: 2, MaxPending: 2}},
		{"negative pins", impl.PoolConfig{Frames: 8, FrameBytes: 64, MaxPins: -1, EvictBudget: 2, MaxPending: 2}},
		{"zero evict budget", impl.PoolConfig{Frames: 8, FrameBytes: 64, MaxPins: 2, EvictBudget: 0, MaxPending: 2}},
		{"zero pending", impl.PoolConfig{Frames: 8, FrameBytes: 64, MaxPins: 2, EvictBudget: 2, MaxPending: 0}},
	}
	for _, testCase := range invalid {
		if err := pool.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := pool.Config(); got != wider {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, wider)
	}
	if got := pool.Generation(); got != 2 {
		t.Fatalf("Generation() after rejected configurations = %d, want 2", got)
	}
	if err := pool.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := pool.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after a second accepted configuration", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testPoolConfig()
	pool := newPinnedPool(t, cfg)
	cases := []struct {
		name string
		cfg  impl.PoolConfig
	}{
		{"empty", impl.PoolConfig{}},
		{"negative frames", impl.PoolConfig{Frames: -2, FrameBytes: 64, MaxPins: 2, EvictBudget: 2, MaxPending: 2}},
		{"negative frame bytes", impl.PoolConfig{Frames: 8, FrameBytes: -4, MaxPins: 2, EvictBudget: 2, MaxPending: 2}},
		{"negative evict budget", impl.PoolConfig{Frames: 8, FrameBytes: 64, MaxPins: 2, EvictBudget: -2, MaxPending: 2}},
		{"negative pending", impl.PoolConfig{Frames: 8, FrameBytes: 64, MaxPins: 2, EvictBudget: 2, MaxPending: -1}},
	}
	for _, testCase := range cases {
		if err := pool.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := pool.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := pool.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := pool.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := pool.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestLoadAssignsLowestFreeFrame(t *testing.T) {
	pool := newPinnedPool(t, testPoolConfig())
	first := mustLoadPage(t, pool, 5, "aaa")
	second := mustLoadPage(t, pool, 2, "bb")
	third := mustLoadPage(t, pool, 9, "c")
	if first.FrameID != 0 || second.FrameID != 1 || third.FrameID != 2 {
		t.Fatalf("Load frames = %d,%d,%d, want 0,1,2", first.FrameID, second.FrameID, third.FrameID)
	}
	if first.Generation != 2 || second.Generation != 3 || third.Generation != 4 {
		t.Fatalf("Load generations = %d,%d,%d, want 2,3,4", first.Generation, second.Generation, third.Generation)
	}
	view := pool.PoolView()
	if len(view) != 3 || view[0].PageID != 5 || view[1].PageID != 2 || view[2].PageID != 9 {
		t.Fatalf("PoolView() = %+v, want pages 5, 2 and 9 in frame order", view)
	}
	if view[0].Bytes != 3 || view[1].Bytes != 2 || view[2].Bytes != 1 {
		t.Fatalf("PoolView() = %+v, want payload sizes 3, 2 and 1", view)
	}
	if got := pool.UsedFrames(); got != 3 {
		t.Fatalf("UsedFrames() = %d, want 3", got)
	}
	if payload, ok := pool.Read(2); !ok || string(payload) != "bb" {
		t.Fatalf("Read(2) = %q/%v, want bb", payload, ok)
	}
	if page, ok := pool.PageOfFrame(1); !ok || page != 2 {
		t.Fatalf("PageOfFrame(1) = %d/%v, want 2", page, ok)
	}
	if _, ok := pool.PageOfFrame(3); ok {
		t.Fatal("PageOfFrame(3) reported a page in a free frame")
	}
	stats := pool.Stats()
	if stats.Pages != 3 || stats.Loads != 3 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want three resident pages at generation 4", stats)
	}
}

func TestPinAndUnpinAccounting(t *testing.T) {
	pool := newPinnedPool(t, testPoolConfig())
	mustLoadPage(t, pool, 7, "abc")
	first, err := pool.Pin(7)
	if err != nil {
		t.Fatalf("Pin(7): %v", err)
	}
	if first.PageID != 7 || first.FrameID != 0 || first.Pins != 1 || first.Generation != 3 {
		t.Fatalf("Pin(7) = %+v, want one pin at generation 3", first)
	}
	if got := pool.PinnedPages(); got != 1 {
		t.Fatalf("PinnedPages() = %d, want 1", got)
	}
	second, err := pool.Pin(7)
	if err != nil {
		t.Fatalf("second Pin(7): %v", err)
	}
	if second.Pins != 2 || second.Generation != 4 {
		t.Fatalf("second Pin(7) = %+v, want two pins at generation 4", second)
	}
	if got := pool.PinnedPages(); got != 1 {
		t.Fatalf("PinnedPages() = %d, want 1 distinct page", got)
	}
	afterFirst, err := pool.Unpin(7)
	if err != nil {
		t.Fatalf("Unpin(7): %v", err)
	}
	if afterFirst.Pins != 1 || afterFirst.Generation != 5 {
		t.Fatalf("Unpin(7) = %+v, want one pin left at generation 5", afterFirst)
	}
	afterSecond, err := pool.Unpin(7)
	if err != nil {
		t.Fatalf("second Unpin(7): %v", err)
	}
	if afterSecond.Pins != 0 || afterSecond.Generation != 6 {
		t.Fatalf("second Unpin(7) = %+v, want no pin left at generation 6", afterSecond)
	}
	if got := pool.PinnedPages(); got != 0 {
		t.Fatalf("PinnedPages() = %d, want 0", got)
	}
	if _, err := pool.Unpin(7); !errors.Is(err, impl.ErrNotPinned) {
		t.Fatalf("Unpin on an unpinned page = %v, want ErrNotPinned", err)
	}
	stat, ok := pool.PinStat(7)
	if !ok || stat.Pins != 0 || stat.Loads != 1 {
		t.Fatalf("PinStat(7) = %+v/%v, want no pin and one load", stat, ok)
	}
	stats := pool.Stats()
	if stats.Pins != 2 || stats.Unpins != 2 || stats.Rejected != 1 || stats.Pages != 1 || stats.Generation != 6 {
		t.Fatalf("Stats() = %+v, want two pins and two unpins", stats)
	}
}

func TestTwoPhasePinCommitsOnce(t *testing.T) {
	pool := newPinnedPool(t, testPoolConfig())
	mustLoadPage(t, pool, 7, "one")
	mustLoadPage(t, pool, 2, "two")
	token, err := pool.BeginPin(7)
	if err != nil {
		t.Fatalf("BeginPin(7): %v", err)
	}
	if token.ID == "" || token.PageID != 7 || token.FrameID != 0 || token.Epoch != 1 {
		t.Fatalf("BeginPin(7) = %+v, want a token for frame 0 at epoch 1", token)
	}
	if got := pool.PendingPins(); got != 1 {
		t.Fatalf("PendingPins() = %d, want 1", got)
	}
	if got := pool.Generation(); got != 3 {
		t.Fatalf("Generation() after BeginPin = %d, want 3", got)
	}
	view := pool.PoolView()
	if len(view) != 2 || view[0].Pins != 0 {
		t.Fatalf("PoolView() = %+v, want the prepared pin not visible as a pin", view)
	}
	receipt, err := pool.CommitPin(token)
	if err != nil {
		t.Fatalf("CommitPin: %v", err)
	}
	if receipt.PageID != 7 || receipt.FrameID != 0 || receipt.Pins != 1 || receipt.Generation != 4 {
		t.Fatalf("CommitPin = %+v, want page 7 pinned at generation 4", receipt)
	}
	if got := pool.PendingPins(); got != 0 {
		t.Fatalf("PendingPins() after the commit = %d, want 0", got)
	}
	second, err := pool.BeginPin(2)
	if err != nil {
		t.Fatalf("BeginPin(2): %v", err)
	}
	if err := pool.AbortPin(second); err != nil {
		t.Fatalf("AbortPin: %v", err)
	}
	if got := pool.PendingPins(); got != 0 {
		t.Fatalf("PendingPins() after the abort = %d, want 0", got)
	}
	if _, err := pool.CommitPin(second); !errors.Is(err, impl.ErrPinMissing) {
		t.Fatalf("CommitPin after the abort = %v, want ErrPinMissing", err)
	}
	stats := pool.Stats()
	if stats.Pins != 1 || stats.Rejected != 1 || stats.Loads != 2 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want one accepted pin and one rejection", stats)
	}
}

func TestEvictClearsUnpinnedFrames(t *testing.T) {
	cfg := testPoolConfig()
	cfg.EvictBudget = 2
	pool := newPinnedPool(t, cfg)
	mustLoadPage(t, pool, 1, "a")
	mustLoadPage(t, pool, 2, "b")
	mustLoadPage(t, pool, 3, "c")
	first, err := pool.Evict()
	if err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if first.Examined != 2 || first.Evicted != 2 || first.Bytes != 2 || first.PinnedSkipped != 0 || first.BudgetLeft != 0 || first.Generation != 5 {
		t.Fatalf("first Evict = %+v, want frames 0 and 1 cleared at generation 5", first)
	}
	if _, ok := pool.FrameOf(1); ok {
		t.Fatal("FrameOf(1) reported an evicted page")
	}
	if _, ok := pool.Read(1); ok {
		t.Fatal("Read(1) returned an evicted page")
	}
	if got := pool.UsedFrames(); got != 1 {
		t.Fatalf("UsedFrames() = %d, want 1", got)
	}
	second, err := pool.Evict()
	if err != nil {
		t.Fatalf("second Evict: %v", err)
	}
	if second.Examined != 1 || second.Evicted != 1 || second.Bytes != 1 || second.BudgetLeft != 1 || second.Generation != 6 {
		t.Fatalf("second Evict = %+v, want the last frame cleared at generation 6", second)
	}
	if got := pool.UsedFrames(); got != 0 {
		t.Fatalf("UsedFrames() = %d, want 0", got)
	}
	empty, err := pool.Evict()
	if err != nil {
		t.Fatalf("empty Evict: %v", err)
	}
	if empty.Examined != 0 || empty.Evicted != 0 || empty.Bytes != 0 || empty.PinnedSkipped != 0 || empty.BudgetLeft != cfg.EvictBudget || empty.Generation != 6 {
		t.Fatalf("empty Evict = %+v, want no change at generation 6", empty)
	}
	stats := pool.Stats()
	if stats.Loads != 3 || stats.Evicted != 3 || stats.Pages != 0 || stats.Generation != 6 {
		t.Fatalf("Stats() = %+v, want three loads and three evictions", stats)
	}
}

func TestLoadAndPinRejectInvalidInput(t *testing.T) {
	pool := newPinnedPool(t, testPoolConfig())
	mustLoadPage(t, pool, 1, "a")
	if _, err := pool.Load(0, []byte("x")); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Load with page 0 = %v, want ErrInvalidArgument", err)
	}
	if _, err := pool.Load(1, nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Load with an empty payload = %v, want ErrInvalidArgument", err)
	}
	if _, err := pool.Load(1, make([]byte, 65)); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Load larger than one frame = %v, want ErrInvalidArgument", err)
	}
	if _, err := pool.Load(1, []byte("b")); !errors.Is(err, impl.ErrPagePresent) {
		t.Fatalf("duplicate Load = %v, want ErrPagePresent", err)
	}
	if _, err := pool.Pin(9); !errors.Is(err, impl.ErrPageMissing) {
		t.Fatalf("Pin on a non-resident page = %v, want ErrPageMissing", err)
	}
	if _, err := pool.Unpin(9); !errors.Is(err, impl.ErrPageMissing) {
		t.Fatalf("Unpin on a non-resident page = %v, want ErrPageMissing", err)
	}
	if _, ok := pool.Read(9); ok {
		t.Fatal("Read(9) returned a non-resident page")
	}
	if _, ok := pool.FrameOf(9); ok {
		t.Fatal("FrameOf(9) reported a non-resident page")
	}
	if got := pool.UsedFrames(); got != 1 {
		t.Fatalf("UsedFrames() = %d, want 1", got)
	}
	stats := pool.Stats()
	if stats.Rejected != 6 || stats.Loads != 1 || stats.Pages != 1 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want six rejections and one accepted load", stats)
	}
}

func TestPendingPinRejectsUnknownAndDuplicate(t *testing.T) {
	pool := newPinnedPool(t, testPoolConfig())
	mustLoadPage(t, pool, 7, "one")
	token, err := pool.BeginPin(7)
	if err != nil {
		t.Fatalf("BeginPin(7): %v", err)
	}
	if _, err := pool.BeginPin(7); !errors.Is(err, impl.ErrPinOpen) {
		t.Fatalf("second BeginPin(7) = %v, want ErrPinOpen", err)
	}
	if _, err := pool.CommitPin(impl.PinToken{ID: "ghost"}); !errors.Is(err, impl.ErrPinMissing) {
		t.Fatalf("CommitPin with an unknown token = %v, want ErrPinMissing", err)
	}
	if err := pool.AbortPin(impl.PinToken{ID: "ghost"}); !errors.Is(err, impl.ErrPinMissing) {
		t.Fatalf("AbortPin with an unknown token = %v, want ErrPinMissing", err)
	}
	if err := pool.AbortPin(token); err != nil {
		t.Fatalf("AbortPin: %v", err)
	}
	if _, err := pool.CommitPin(token); !errors.Is(err, impl.ErrPinMissing) {
		t.Fatalf("CommitPin after the abort = %v, want ErrPinMissing", err)
	}
	if got := pool.PendingPins(); got != 0 {
		t.Fatalf("PendingPins() = %d, want 0", got)
	}
	if got := pool.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after rejected preparations", got)
	}
	stats := pool.Stats()
	if stats.Rejected != 4 || stats.Pins != 0 || stats.Loads != 1 {
		t.Fatalf("Stats() = %+v, want four rejections and no accepted pin", stats)
	}
}

func TestPinAndPendingLimits(t *testing.T) {
	cfg := testPoolConfig()
	cfg.MaxPins = 1
	cfg.MaxPending = 1
	pool := newPinnedPool(t, cfg)
	mustLoadPage(t, pool, 1, "a")
	mustLoadPage(t, pool, 2, "b")
	mustLoadPage(t, pool, 3, "c")
	if _, err := pool.Pin(1); err != nil {
		t.Fatalf("Pin(1): %v", err)
	}
	if _, err := pool.Pin(2); !errors.Is(err, impl.ErrPinLimit) {
		t.Fatalf("Pin beyond the pinned ceiling = %v, want ErrPinLimit", err)
	}
	if _, err := pool.BeginPin(2); err != nil {
		t.Fatalf("BeginPin(2): %v", err)
	}
	if _, err := pool.BeginPin(3); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("BeginPin beyond the pending ceiling = %v, want ErrPendingLimit", err)
	}
	if got := pool.PinnedPages(); got != 1 {
		t.Fatalf("PinnedPages() = %d, want 1", got)
	}
	if got := pool.PendingPins(); got != 1 {
		t.Fatalf("PendingPins() = %d, want 1", got)
	}
	stats := pool.Stats()
	if stats.Rejected != 2 || stats.Pins != 1 || stats.Generation != 5 {
		t.Fatalf("Stats() = %+v, want two rejections and one accepted pin", stats)
	}
}

func TestPoolCapacityAndReuse(t *testing.T) {
	cfg := testPoolConfig()
	cfg.Frames = 2
	cfg.EvictBudget = 1
	pool := newPinnedPool(t, cfg)
	mustLoadPage(t, pool, 1, "a")
	mustLoadPage(t, pool, 2, "b")
	if _, err := pool.Load(3, []byte("c")); !errors.Is(err, impl.ErrPoolFull) {
		t.Fatalf("Load into a full pool = %v, want ErrPoolFull", err)
	}
	report, err := pool.Evict()
	if err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if report.Examined != 1 || report.Evicted != 1 || report.BudgetLeft != 0 || report.Generation != 4 {
		t.Fatalf("Evict = %+v, want frame 0 cleared at generation 4", report)
	}
	info := mustLoadPage(t, pool, 3, "c")
	if info.FrameID != 0 || info.Epoch != 3 || info.Generation != 5 {
		t.Fatalf("Load after the eviction = %+v, want frame 0 at epoch 3", info)
	}
	if got := pool.UsedFrames(); got != 2 {
		t.Fatalf("UsedFrames() = %d, want 2", got)
	}
	if page, ok := pool.PageOfFrame(0); !ok || page != 3 {
		t.Fatalf("PageOfFrame(0) = %d/%v, want 3", page, ok)
	}
	if payload, ok := pool.Read(3); !ok || string(payload) != "c" {
		t.Fatalf("Read(3) = %q/%v, want c", payload, ok)
	}
	stats := pool.Stats()
	if stats.Rejected != 1 || stats.Evicted != 1 || stats.Loads != 3 || stats.Pages != 2 {
		t.Fatalf("Stats() = %+v, want one rejection and one eviction", stats)
	}
}

func TestEvictStaysWithinBudget(t *testing.T) {
	cfg := testPoolConfig()
	cfg.EvictBudget = 2
	pool := newPinnedPool(t, cfg)
	for pageID := 1; pageID <= 5; pageID++ {
		mustLoadPage(t, pool, pageID, fmt.Sprintf("p%d", pageID))
	}
	if got := pool.Generation(); got != 6 {
		t.Fatalf("Generation() = %d, want 6 after five loads", got)
	}
	first, err := pool.Evict()
	if err != nil {
		t.Fatalf("first Evict: %v", err)
	}
	if first.Examined != 2 || first.Evicted != 2 || first.BudgetLeft != 0 || first.Generation != 7 {
		t.Fatalf("first Evict = %+v, want two frames cleared at generation 7", first)
	}
	second, err := pool.Evict()
	if err != nil {
		t.Fatalf("second Evict: %v", err)
	}
	if second.Examined != 2 || second.Evicted != 2 || second.BudgetLeft != 0 || second.Generation != 8 {
		t.Fatalf("second Evict = %+v, want two frames cleared at generation 8", second)
	}
	third, err := pool.Evict()
	if err != nil {
		t.Fatalf("third Evict: %v", err)
	}
	if third.Examined != 1 || third.Evicted != 1 || third.BudgetLeft != 1 || third.Generation != 9 {
		t.Fatalf("third Evict = %+v, want the last frame cleared at generation 9", third)
	}
	empty, err := pool.Evict()
	if err != nil {
		t.Fatalf("empty Evict: %v", err)
	}
	if empty.Examined != 0 || empty.Evicted != 0 || empty.BudgetLeft != cfg.EvictBudget || empty.Generation != 9 {
		t.Fatalf("empty Evict = %+v, want no change at generation 9", empty)
	}
	stats := pool.Stats()
	if stats.Evicted != 5 || stats.Pages != 0 || stats.Generation != 9 {
		t.Fatalf("Stats() = %+v, want five evictions and no resident page", stats)
	}
}

func TestSnapshotRoundTripKeepsFrames(t *testing.T) {
	cfg := testPoolConfig()
	pool := newPinnedPool(t, cfg)
	mustLoadPage(t, pool, 2, "alpha")
	mustLoadPage(t, pool, 5, "beta")
	if _, err := pool.Pin(2); err != nil {
		t.Fatalf("Pin(2): %v", err)
	}
	data, err := pool.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewPinnedFramePool(impl.PoolConfig{Frames: 1, FrameBytes: 4, MaxPins: 1, EvictBudget: 1, MaxPending: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.FrameCount(); got != cfg.Frames {
		t.Fatalf("FrameCount() after restore = %d, want %d", got, cfg.Frames)
	}
	if got := fresh.UsedFrames(); got != 2 {
		t.Fatalf("UsedFrames() after restore = %d, want 2", got)
	}
	if got := fresh.PinnedPages(); got != 1 {
		t.Fatalf("PinnedPages() after restore = %d, want 1", got)
	}
	if got := fresh.PendingPins(); got != 0 {
		t.Fatalf("PendingPins() after restore = %d, want 0", got)
	}
	if got := fresh.Generation(); got != 4 {
		t.Fatalf("Generation() after restore = %d, want 4", got)
	}
	if payload, ok := fresh.Read(2); !ok || string(payload) != "alpha" {
		t.Fatalf("Read(2) after restore = %q/%v, want alpha", payload, ok)
	}
	if payload, ok := fresh.Read(5); !ok || string(payload) != "beta" {
		t.Fatalf("Read(5) after restore = %q/%v, want beta", payload, ok)
	}
	info, ok := fresh.FrameOf(2)
	if !ok || info.FrameID != 0 || info.Pins != 1 || info.Epoch != 1 {
		t.Fatalf("FrameOf(2) after restore = %+v/%v, want frame 0 with one pin", info, ok)
	}
	stat, ok := fresh.PinStat(2)
	if !ok || stat.Pins != 1 || stat.Loads != 1 {
		t.Fatalf("PinStat(2) after restore = %+v/%v, want one pin and one load", stat, ok)
	}
	stats := fresh.Stats()
	if stats.Loads != 2 || stats.Pins != 1 || stats.Pages != 2 || stats.Generation != 4 {
		t.Fatalf("Stats() after restore = %+v, want the snapshot counters", stats)
	}
	next := mustLoadPage(t, fresh, 7, "gamma")
	if next.FrameID != 2 || next.Generation != 5 || next.Epoch != 1 {
		t.Fatalf("Load after restore = %+v, want frame 2 at generation 5", next)
	}
	if payload, ok := fresh.Read(7); !ok || string(payload) != "gamma" {
		t.Fatalf("Read(7) after restore = %q/%v, want gamma", payload, ok)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	pool := newPinnedPool(t, testPoolConfig())
	mustLoadPage(t, pool, 2, "alpha")
	data, err := pool.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(data))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-frame-snapshot"),
		data[:len(data)/2],
		data[:len(data)-1],
	}
	for i, payload := range payloads {
		if err := pool.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := pool.UsedFrames(); got != 1 {
			t.Fatalf("UsedFrames() after rejected payload %d = %d, want 1", i, got)
		}
		if payload, ok := pool.Read(2); !ok || string(payload) != "alpha" {
			t.Fatalf("Read(2) after rejected payload %d = %q/%v, want alpha", i, payload, ok)
		}
		if got := pool.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
	}
	next := mustLoadPage(t, pool, 3, "b")
	if next.Generation != 3 || next.FrameID != 1 {
		t.Fatalf("Load after rejected payloads = %+v, want frame 1 at generation 3", next)
	}
	stats := pool.Stats()
	if stats.Loads != 2 || stats.Rejected != 0 || stats.Pages != 2 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live pool untouched", stats)
	}
}

func TestParallelPagesLoadAndPin(t *testing.T) {
	cfg := testPoolConfig()
	cfg.MaxPins = 8
	pool := newPinnedPool(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			pageID := index + 1
			if _, err := pool.Load(pageID, []byte(fmt.Sprintf("page-%d", index))); err != nil {
				failures <- fmt.Errorf("Load(%d): %w", pageID, err)
				return
			}
			if _, err := pool.Pin(pageID); err != nil {
				failures <- fmt.Errorf("Pin(%d): %w", pageID, err)
				return
			}
			if _, err := pool.Unpin(pageID); err != nil {
				failures <- fmt.Errorf("Unpin(%d): %w", pageID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel page: %v", err)
	}
	if got := pool.UsedFrames(); got != workers {
		t.Fatalf("UsedFrames() = %d, want %d", got, workers)
	}
	if got := pool.PinnedPages(); got != 0 {
		t.Fatalf("PinnedPages() = %d, want 0", got)
	}
	if got := pool.Generation(); got != 19 {
		t.Fatalf("Generation() = %d, want 19 after six loads, pins and unpins", got)
	}
	for i := 0; i < workers; i++ {
		pageID := i + 1
		want := fmt.Sprintf("page-%d", i)
		if payload, ok := pool.Read(pageID); !ok || string(payload) != want {
			t.Fatalf("Read(%d) = %q/%v, want %q", pageID, payload, ok, want)
		}
	}
	stats := pool.Stats()
	if stats.Loads != workers || stats.Pins != workers || stats.Unpins != workers || stats.Rejected != 0 || stats.Pages != workers {
		t.Fatalf("Stats() = %+v, want six accepted loads, pins and unpins", stats)
	}
}
