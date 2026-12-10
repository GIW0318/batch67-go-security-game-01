package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-trust-anchor-reload"
)

func testAnchorConfig() impl.AnchorConfig {
	return impl.AnchorConfig{
		MaxAnchors:     8,
		MaxChainDepth:  6,
		CacheCap:       16,
		CacheBudget:    4,
		SnapshotBudget: 8,
	}
}

func newTrustStore(t *testing.T, cfg impl.AnchorConfig) *impl.TrustStore {
	t.Helper()
	return impl.NewTrustStore(cfg)
}

func addAnchor(t *testing.T, store *impl.TrustStore, rootID, reference string) impl.AnchorRecord {
	t.Helper()
	record, err := store.AddAnchor(rootID, reference)
	if err != nil {
		t.Fatalf("AddAnchor(%s, %s): %v", rootID, reference, err)
	}
	return record
}

func verifyChain(t *testing.T, store *impl.TrustStore, leaf string, chain []string) impl.ChainVerdict {
	t.Helper()
	verdict, err := store.VerifyChain(leaf, chain, store.Generation())
	if err != nil {
		t.Fatalf("VerifyChain(%s, %+v): %v", leaf, chain, err)
	}
	return verdict
}

func TestNewTrustStoreStartsEmpty(t *testing.T) {
	cfg := testAnchorConfig()
	store := newTrustStore(t, cfg)
	if got := store.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := store.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh store", got)
	}
	if got := store.AnchorCount(); got != 0 {
		t.Fatalf("AnchorCount() = %d, want no anchors", got)
	}
	if got := store.CachedChains(); got != 0 {
		t.Fatalf("CachedChains() = %d, want an empty cache", got)
	}
	if got := store.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want empty tables", got)
	}
	if _, ok := store.Anchor("root-a"); ok {
		t.Fatal("Anchor reported an anchor that was never added")
	}
	if got := store.Anchors(); len(got) != 0 {
		t.Fatalf("Anchors() = %+v, want no anchors", got)
	}
	if _, ok := store.CachedVerdict("leaf-1"); ok {
		t.Fatal("CachedVerdict reported a chain that was never verified")
	}
	stats := store.Stats()
	if stats.Anchors != 0 || stats.Cached != 0 || stats.Verifications != 0 || stats.Additions != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty store at generation 1", stats)
	}
	record := addAnchor(t, store, "root-a", "der-a")
	if record.RootID != "root-a" || record.Reference != "der-a" || record.Generation != 2 {
		t.Fatalf("AddAnchor = %+v, want root-a installed at generation 2", record)
	}
	if got := store.AnchorCount(); got != 1 {
		t.Fatalf("AnchorCount() = %d, want 1", got)
	}
	if got := store.Anchors(); len(got) != 1 || got[0] != "root-a" {
		t.Fatalf("Anchors() = %+v, want root-a", got)
	}
	stored, ok := store.Anchor("root-a")
	if !ok || stored.Reference != "der-a" || stored.Generation != 2 {
		t.Fatalf("Anchor(root-a) = %+v/%v, want the installed anchor", stored, ok)
	}
	if stats := store.Stats(); stats.Anchors != 1 || stats.Additions != 1 {
		t.Fatalf("Stats() = %+v, want one addition", stats)
	}
}

func TestConfigureAdoptsTighterBounds(t *testing.T) {
	store := newTrustStore(t, testAnchorConfig())
	tight := impl.AnchorConfig{MaxAnchors: 2, MaxChainDepth: 2, CacheCap: 4, CacheBudget: 1, SnapshotBudget: 2}
	if err := store.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := store.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := store.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	addAnchor(t, store, "root-a", "der-a")
	addAnchor(t, store, "root-b", "der-b")
	if _, err := store.AddAnchor("root-c", "der-c"); !errors.Is(err, impl.ErrAnchorLimit) {
		t.Fatalf("AddAnchor at the configured capacity = %v, want ErrAnchorLimit", err)
	}
	verdict := verifyChain(t, store, "leaf-1", []string{"root-a"})
	if !verdict.Trusted || verdict.Root != "root-a" {
		t.Fatalf("VerifyChain = %+v, want a trusted chain", verdict)
	}
	if got := store.AnchorCount(); got != 2 {
		t.Fatalf("AnchorCount() = %d, want 2", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testAnchorConfig()
	store := newTrustStore(t, cfg)
	cases := []struct {
		name string
		cfg  impl.AnchorConfig
	}{
		{"zero anchors", impl.AnchorConfig{MaxAnchors: 0, MaxChainDepth: 2, CacheCap: 2, CacheBudget: 2, SnapshotBudget: 2}},
		{"negative depth", impl.AnchorConfig{MaxAnchors: 2, MaxChainDepth: -1, CacheCap: 2, CacheBudget: 2, SnapshotBudget: 2}},
		{"zero cache", impl.AnchorConfig{MaxAnchors: 2, MaxChainDepth: 2, CacheCap: 0, CacheBudget: 2, SnapshotBudget: 2}},
		{"negative compact budget", impl.AnchorConfig{MaxAnchors: 2, MaxChainDepth: 2, CacheCap: 2, CacheBudget: -2, SnapshotBudget: 2}},
		{"zero snapshot budget", impl.AnchorConfig{MaxAnchors: 2, MaxChainDepth: 2, CacheCap: 2, CacheBudget: 2, SnapshotBudget: 0}},
	}
	for _, testCase := range cases {
		if err := store.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := store.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := store.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	addAnchor(t, store, "root-a", "der-a")
	addAnchor(t, store, "root-b", "der-b")
	shrunk := cfg
	shrunk.MaxAnchors = 1
	if err := store.Configure(shrunk); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the anchor count = %v, want ErrInvalidArgument", err)
	}
	before := store.Generation()
	wider := cfg
	wider.CacheCap = 32
	if err := store.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := store.Generation(); got != before+1 {
		t.Fatalf("Generation() = %d, want %d after one accepted configuration", got, before+1)
	}
}

func TestAddAnchorAndVerifyChain(t *testing.T) {
	store := newTrustStore(t, testAnchorConfig())
	addAnchor(t, store, "root-a", "der-a")
	generation := store.Generation()
	verdict := verifyChain(t, store, "leaf-1", []string{"root-a"})
	if !verdict.Trusted || verdict.Reason != impl.AnchorTrusted || verdict.Root != "root-a" {
		t.Fatalf("VerifyChain = %+v, want a trusted chain to root-a", verdict)
	}
	if verdict.Leaf != "leaf-1" || verdict.Generation != generation || verdict.Cached {
		t.Fatalf("VerifyChain = %+v, want a fresh decision at generation %d", verdict, generation)
	}
	repeated := verifyChain(t, store, "leaf-1", []string{"root-a"})
	if !repeated.Cached || !repeated.Trusted {
		t.Fatalf("repeated VerifyChain = %+v, want a cached acceptance", repeated)
	}
	if got := store.CachedChains(); got != 1 {
		t.Fatalf("CachedChains() = %d, want 1", got)
	}
	cached, ok := store.CachedVerdict("leaf-1")
	if !ok || !cached.Trusted || cached.Root != "root-a" {
		t.Fatalf("CachedVerdict(leaf-1) = %+v/%v, want the trusted decision", cached, ok)
	}
	stats := store.Stats()
	if stats.Verifications != 2 || stats.Trusted != 2 || stats.CacheHits != 1 {
		t.Fatalf("Stats() = %+v, want two verifications and one cache hit", stats)
	}
}

func TestVerifyChainBuildsDeeperPath(t *testing.T) {
	store := newTrustStore(t, testAnchorConfig())
	addAnchor(t, store, "root-a", "der-a")
	deep := verifyChain(t, store, "leaf-2", []string{"int-1", "root-a"})
	if !deep.Trusted || deep.Root != "root-a" {
		t.Fatalf("VerifyChain on a two link chain = %+v, want a trusted chain", deep)
	}
	tooLong := []string{"i-1", "i-2", "i-3", "i-4", "i-5", "i-6", "root-a"}
	if _, err := store.VerifyChain("leaf-3", tooLong, store.Generation()); !errors.Is(err, impl.ErrChainTooLong) {
		t.Fatalf("VerifyChain beyond the depth limit = %v, want ErrChainTooLong", err)
	}
	if _, err := store.VerifyChain("leaf-4", []string{"root-x"}, store.Generation()); !errors.Is(err, impl.ErrUnknownIssuer) {
		t.Fatalf("VerifyChain to an unknown root = %v, want ErrUnknownIssuer", err)
	}
	if got := store.CachedChains(); got != 1 {
		t.Fatalf("CachedChains() = %d, want only the trusted chain cached", got)
	}
	if stats := store.Stats(); stats.UnknownIssuer != 1 || stats.Trusted != 1 {
		t.Fatalf("Stats() = %+v, want one rejection and one acceptance", stats)
	}
}

func TestVerifyBatchStopsAtRejection(t *testing.T) {
	store := newTrustStore(t, testAnchorConfig())
	addAnchor(t, store, "root-a", "der-a")
	generation := store.Generation()
	verdicts, err := store.VerifyBatch([]impl.ChainQuery{
		{Leaf: "leaf-1", Chain: []string{"root-a"}, Generation: generation},
		{Leaf: "leaf-2", Chain: []string{"int-1", "root-a"}, Generation: generation},
	})
	if err != nil {
		t.Fatalf("VerifyBatch: %v", err)
	}
	if len(verdicts) != 2 || !verdicts[0].Trusted || !verdicts[1].Trusted {
		t.Fatalf("VerifyBatch = %+v, want two trusted verdicts", verdicts)
	}
	stopped, err := store.VerifyBatch([]impl.ChainQuery{
		{Leaf: "leaf-3", Chain: []string{"root-x"}, Generation: generation},
		{Leaf: "leaf-4", Chain: []string{"root-a"}, Generation: generation},
	})
	if !errors.Is(err, impl.ErrUnknownIssuer) {
		t.Fatalf("VerifyBatch with an unknown root = %v, want ErrUnknownIssuer", err)
	}
	if len(stopped) != 1 || stopped[0].Trusted {
		t.Fatalf("VerifyBatch = %+v, want only the rejected verdict", stopped)
	}
	if empty, err := store.VerifyBatch(nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty VerifyBatch = %+v/%v, want no verdicts and no error", empty, err)
	}
}

func TestLoadBundleReplacesAnchors(t *testing.T) {
	store := newTrustStore(t, testAnchorConfig())
	addAnchor(t, store, "root-a", "der-a")
	load, err := store.LoadBundle([]string{"root-b", "root-c"})
	if err != nil {
		t.Fatalf("LoadBundle: %v", err)
	}
	if load.Loaded != 2 || load.Retained != 0 || load.Replaced != 1 {
		t.Fatalf("LoadBundle = %+v, want two loaded and one replaced", load)
	}
	if got := store.Anchors(); len(got) != 2 || got[0] != "root-b" || got[1] != "root-c" {
		t.Fatalf("Anchors() = %+v, want root-b and root-c", got)
	}
	if _, ok := store.Anchor("root-a"); ok {
		t.Fatal("Anchor(root-a) after LoadBundle succeeded, want the old anchor replaced")
	}
	verdict := verifyChain(t, store, "leaf-1", []string{"root-b"})
	if !verdict.Trusted {
		t.Fatalf("VerifyChain after LoadBundle = %+v, want a trusted chain", verdict)
	}
	if _, err := store.LoadBundle([]string{"root-b", "root-b"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("LoadBundle with a duplicate = %v, want ErrInvalidArgument", err)
	}
	if got := store.AnchorCount(); got != 2 {
		t.Fatalf("AnchorCount() after the rejected bundle = %d, want 2", got)
	}
}

func TestAddAndRemoveRejectUnknown(t *testing.T) {
	store := newTrustStore(t, testAnchorConfig())
	if _, err := store.AddAnchor("", "der-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddAnchor with an empty root = %v, want ErrInvalidArgument", err)
	}
	if _, err := store.AddAnchor("root-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddAnchor with an empty reference = %v, want ErrInvalidArgument", err)
	}
	addAnchor(t, store, "root-a", "der-a")
	if _, err := store.AddAnchor("root-a", "der-b"); !errors.Is(err, impl.ErrAnchorExists) {
		t.Fatalf("duplicate AddAnchor = %v, want ErrAnchorExists", err)
	}
	if _, err := store.RemoveAnchor("root-x"); !errors.Is(err, impl.ErrAnchorUnknown) {
		t.Fatalf("RemoveAnchor of an unknown root = %v, want ErrAnchorUnknown", err)
	}
	if _, err := store.VerifyChain("", []string{"root-a"}, store.Generation()); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("VerifyChain with an empty leaf = %v, want ErrInvalidArgument", err)
	}
	if _, err := store.VerifyChain("leaf-1", nil, store.Generation()); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("VerifyChain with an empty chain = %v, want ErrInvalidArgument", err)
	}
	if got := store.AnchorCount(); got != 1 {
		t.Fatalf("AnchorCount() = %d, want 1", got)
	}
}

func TestRemoveAnchorUpdatesViewsOnly(t *testing.T) {
	store := newTrustStore(t, testAnchorConfig())
	addAnchor(t, store, "root-a", "der-a")
	addAnchor(t, store, "root-b", "der-b")
	removed, err := store.RemoveAnchor("root-a")
	if err != nil {
		t.Fatalf("RemoveAnchor: %v", err)
	}
	if removed.RootID != "root-a" {
		t.Fatalf("RemoveAnchor = %+v, want root-a retired", removed)
	}
	if got := store.AnchorCount(); got != 1 {
		t.Fatalf("AnchorCount() = %d, want 1", got)
	}
	if got := store.Anchors(); len(got) != 1 || got[0] != "root-b" {
		t.Fatalf("Anchors() = %+v, want root-b", got)
	}
	if _, ok := store.Anchor("root-a"); ok {
		t.Fatal("Anchor(root-a) after RemoveAnchor succeeded, want it gone")
	}
	if _, err := store.RemoveAnchor("root-a"); !errors.Is(err, impl.ErrAnchorUnknown) {
		t.Fatalf("repeated RemoveAnchor = %v, want ErrAnchorUnknown", err)
	}
	if got := store.Stats().Removals; got != 1 {
		t.Fatalf("Stats().Removals = %d, want 1", got)
	}
}

func TestChainDepthLimitAndUnknownRoot(t *testing.T) {
	store := newTrustStore(t, testAnchorConfig())
	addAnchor(t, store, "root-a", "der-a")
	atLimit := []string{"i-1", "i-2", "i-3", "i-4", "i-5", "root-a"}
	if verdict := verifyChain(t, store, "leaf-1", atLimit); !verdict.Trusted {
		t.Fatalf("VerifyChain at the depth limit = %+v, want a trusted chain", verdict)
	}
	beyond := []string{"i-1", "i-2", "i-3", "i-4", "i-5", "i-6", "root-a"}
	if _, err := store.VerifyChain("leaf-2", beyond, store.Generation()); !errors.Is(err, impl.ErrChainTooLong) {
		t.Fatalf("VerifyChain beyond the depth limit = %v, want ErrChainTooLong", err)
	}
	if _, err := store.VerifyChain("leaf-3", []string{"int-1", "root-x"}, store.Generation()); !errors.Is(err, impl.ErrUnknownIssuer) {
		t.Fatalf("VerifyChain to an unknown root = %v, want ErrUnknownIssuer", err)
	}
	if got := store.CachedChains(); got != 1 {
		t.Fatalf("CachedChains() = %d, want only the accepted chain cached", got)
	}
}

func TestAnchorCapacityRejectsExtra(t *testing.T) {
	cfg := testAnchorConfig()
	cfg.MaxAnchors = 2
	store := newTrustStore(t, cfg)
	addAnchor(t, store, "root-a", "der-a")
	addAnchor(t, store, "root-b", "der-b")
	if _, err := store.AddAnchor("root-c", "der-c"); !errors.Is(err, impl.ErrAnchorLimit) {
		t.Fatalf("AddAnchor beyond the anchor capacity = %v, want ErrAnchorLimit", err)
	}
	if got := store.AnchorCount(); got != 2 {
		t.Fatalf("AnchorCount() = %d, want 2", got)
	}
	if verdict := verifyChain(t, store, "leaf-1", []string{"root-b"}); !verdict.Trusted {
		t.Fatalf("VerifyChain at capacity = %+v, want the existing anchor to work", verdict)
	}
	wider := cfg
	wider.MaxAnchors = 3
	if err := store.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	addAnchor(t, store, "root-c", "der-c")
	if got := store.AnchorCount(); got != 3 {
		t.Fatalf("AnchorCount() after widening = %d, want 3", got)
	}
}

func TestCompactCacheHonoursBudget(t *testing.T) {
	cfg := testAnchorConfig()
	cfg.CacheCap = 8
	cfg.CacheBudget = 2
	store := newTrustStore(t, cfg)
	addAnchor(t, store, "root-a", "der-a")
	empty, err := store.CompactCache()
	if err != nil {
		t.Fatalf("CompactCache: %v", err)
	}
	if empty.Examined != 0 || empty.Purged != 0 || empty.BudgetLeft != cfg.CacheBudget {
		t.Fatalf("CompactCache on an empty cache = %+v, want no change", empty)
	}
	for i := 0; i < 5; i++ {
		verifyChain(t, store, fmt.Sprintf("leaf-%d", i), []string{"root-a"})
	}
	if got := store.CachedChains(); got != 5 {
		t.Fatalf("CachedChains() = %d, want 5", got)
	}
	for round := 0; round < 3; round++ {
		report, err := store.CompactCache()
		if err != nil {
			t.Fatalf("CompactCache round %d: %v", round, err)
		}
		if report.Examined > cfg.CacheBudget {
			t.Fatalf("CompactCache round %d examined %d verdicts, want at most %d", round, report.Examined, cfg.CacheBudget)
		}
		if report.Purged != 0 {
			t.Fatalf("CompactCache round %d = %+v, want current verdicts preserved", round, report)
		}
		if report.BudgetLeft != cfg.CacheBudget-report.Examined {
			t.Fatalf("CompactCache round %d budget left = %d, want %d", round, report.BudgetLeft, cfg.CacheBudget-report.Examined)
		}
	}
	if got := store.CachedChains(); got != 5 {
		t.Fatalf("CachedChains() after the passes = %d, want 5", got)
	}
}

func TestSnapshotRoundTripKeepsCache(t *testing.T) {
	cfg := testAnchorConfig()
	store := newTrustStore(t, cfg)
	addAnchor(t, store, "root-a", "der-a")
	addAnchor(t, store, "root-b", "der-b")
	verifyChain(t, store, "leaf-1", []string{"root-a"})
	data, err := store.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewTrustStore(impl.AnchorConfig{MaxAnchors: 1, MaxChainDepth: 1, CacheCap: 1, CacheBudget: 1, SnapshotBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got, want := fresh.Generation(), store.Generation(); got != want {
		t.Fatalf("Generation() after restore = %d, want %d", got, want)
	}
	if got := fresh.AnchorCount(); got != 2 {
		t.Fatalf("AnchorCount() after restore = %d, want 2", got)
	}
	if got := fresh.Anchors(); len(got) != 2 || got[0] != "root-a" || got[1] != "root-b" {
		t.Fatalf("Anchors() after restore = %+v, want both anchors", got)
	}
	if got := fresh.CachedChains(); got != 1 {
		t.Fatalf("CachedChains() after restore = %d, want 1", got)
	}
	cached, ok := fresh.CachedVerdict("leaf-1")
	if !ok || !cached.Trusted || cached.Root != "root-a" {
		t.Fatalf("CachedVerdict(leaf-1) after restore = %+v/%v, want the trusted decision", cached, ok)
	}
	addAnchor(t, fresh, "root-c", "der-c")
	if got := fresh.AnchorCount(); got != 3 {
		t.Fatalf("AnchorCount() after another addition = %d, want 3", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	store := newTrustStore(t, testAnchorConfig())
	addAnchor(t, store, "root-a", "der-a")
	verifyChain(t, store, "leaf-1", []string{"root-a"})
	good, err := store.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	live := store.Generation()
	payloads := [][]byte{
		nil,
		[]byte("not-a-trust-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := store.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := store.AnchorCount(); got != 1 {
			t.Fatalf("AnchorCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := store.CachedChains(); got != 1 {
			t.Fatalf("CachedChains() after rejected payload %d = %d, want 1", i, got)
		}
		if got := store.Generation(); got != live {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, live)
		}
		if cached, ok := store.CachedVerdict("leaf-1"); !ok || !cached.Trusted {
			t.Fatalf("CachedVerdict after rejected payload %d = %+v/%v, want the live decision", i, cached, ok)
		}
	}
	addAnchor(t, store, "root-b", "der-b")
	if got := store.AnchorCount(); got != 2 {
		t.Fatalf("AnchorCount() after rejected payloads = %d, want 2", got)
	}
}

func TestParallelChainsVerifiedSeparately(t *testing.T) {
	cfg := testAnchorConfig()
	cfg.CacheCap = 32
	store := newTrustStore(t, cfg)
	addAnchor(t, store, "root-a", "der-a")
	generation := store.Generation()
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			leaf := fmt.Sprintf("leaf-%d", index)
			verdict, err := store.VerifyChain(leaf, []string{"root-a"}, generation)
			if err != nil {
				failures <- fmt.Errorf("VerifyChain(%s): %w", leaf, err)
				return
			}
			if !verdict.Trusted || verdict.Root != "root-a" {
				failures <- fmt.Errorf("VerifyChain(%s) = %+v, want a trusted chain", leaf, verdict)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel chain: %v", err)
	}
	if got := store.CachedChains(); got != 6 {
		t.Fatalf("CachedChains() = %d, want 6", got)
	}
	for i := 0; i < 6; i++ {
		leaf := fmt.Sprintf("leaf-%d", i)
		if cached, ok := store.CachedVerdict(leaf); !ok || !cached.Trusted {
			t.Fatalf("CachedVerdict(%s) = %+v/%v, want a trusted decision", leaf, cached, ok)
		}
	}
	stats := store.Stats()
	if stats.Trusted != 6 || stats.Verifications != 6 || stats.CacheHits != 0 {
		t.Fatalf("Stats() = %+v, want six independent verifications", stats)
	}
}
