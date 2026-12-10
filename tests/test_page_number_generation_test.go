package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-page-number-generation"
)

func testTreeConfig() impl.TreeConfig {
	return impl.TreeConfig{
		PageSize:     4096,
		MaxPages:     64,
		MaxKeys:      8,
		MaxCaptured:  8,
		ExpireBudget: 4,
	}
}

func newTree(t *testing.T, cfg impl.TreeConfig) *impl.PageTree {
	t.Helper()
	tree := impl.NewPageTree(cfg)
	if tree == nil {
		t.Fatal("NewPageTree returned nil")
	}
	return tree
}

func mustInsertKey(t *testing.T, tree *impl.PageTree, key, value string) impl.InsertReceipt {
	t.Helper()
	receipt, err := tree.Insert(key, value)
	if err != nil {
		t.Fatalf("Insert(%q, %q): %v", key, value, err)
	}
	return receipt
}

func mustSplitLeaf(t *testing.T, tree *impl.PageTree, leaf uint64) impl.SplitReport {
	t.Helper()
	report, err := tree.Split(leaf)
	if err != nil {
		t.Fatalf("Split(%d): %v", leaf, err)
	}
	return report
}

func mustCapturePage(t *testing.T, tree *impl.PageTree, leaf uint64) impl.PageHandle {
	t.Helper()
	handle, err := tree.CapturePage(leaf)
	if err != nil {
		t.Fatalf("CapturePage(%d): %v", leaf, err)
	}
	return handle
}

func TestNewTreeStartsEmpty(t *testing.T) {
	cfg := testTreeConfig()
	tree := newTree(t, cfg)
	if got := tree.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := tree.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := tree.PageSize(); got != cfg.PageSize {
		t.Fatalf("PageSize() = %d, want %d", got, cfg.PageSize)
	}
	if got := tree.PageCount(); got != 1 {
		t.Fatalf("PageCount() = %d, want the empty root leaf", got)
	}
	if got := tree.LeafCount(); got != 1 {
		t.Fatalf("LeafCount() = %d, want 1", got)
	}
	if got := tree.Depth(); got != 1 {
		t.Fatalf("Depth() = %d, want 1", got)
	}
	if got := tree.KeyCount(); got != 0 {
		t.Fatalf("KeyCount() = %d, want 0", got)
	}
	if got := tree.Captured(); got != 0 {
		t.Fatalf("Captured() = %d, want 0", got)
	}
	if _, ok := tree.Lookup("alpha"); ok {
		t.Fatal("Lookup reported a key that was never inserted")
	}
	pages := tree.Pages()
	if len(pages) != 1 || pages[0].Page != 1 || pages[0].State != impl.PageLeaf {
		t.Fatalf("Pages() = %+v, want the empty root leaf at page 1", pages)
	}
	order := tree.PageOrder()
	if len(order) != 1 || order[0] != 1 {
		t.Fatalf("PageOrder() = %+v, want page 1", order)
	}
	stats := tree.Stats()
	if stats.Pages != 1 || stats.Leaves != 1 || stats.Depth != 1 || stats.Keys != 0 || stats.Splits != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty tree at generation 1", stats)
	}
	audit, err := tree.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || !audit.ParentOK || !audit.OrderOK || audit.Pages != 1 || audit.Reachable != 1 {
		t.Fatalf("Audit() = %+v, want a consistent empty tree", audit)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testTreeConfig()
	tree := newTree(t, cfg)
	wider := cfg
	wider.MaxPages = 128
	wider.MaxKeys = 16
	wider.MaxCaptured = 16
	wider.ExpireBudget = 8
	if err := tree.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := tree.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := tree.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	receipt := mustInsertKey(t, tree, "alpha", "one")
	if receipt.Key != "alpha" || receipt.Page != 1 || receipt.Splits != 0 || receipt.Generation != 3 {
		t.Fatalf("Insert = %+v, want alpha in the root leaf at generation 3", receipt)
	}
	if got := tree.KeyCount(); got != 1 {
		t.Fatalf("KeyCount() = %d, want 1", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testTreeConfig()
	tree := newTree(t, cfg)
	cases := []struct {
		name string
		cfg  impl.TreeConfig
	}{
		{"zero page size", impl.TreeConfig{PageSize: 0, MaxPages: 8, MaxKeys: 4, MaxCaptured: 2, ExpireBudget: 2}},
		{"zero pages", impl.TreeConfig{PageSize: 4096, MaxPages: 0, MaxKeys: 4, MaxCaptured: 2, ExpireBudget: 2}},
		{"one key", impl.TreeConfig{PageSize: 4096, MaxPages: 8, MaxKeys: 1, MaxCaptured: 2, ExpireBudget: 2}},
		{"zero captured", impl.TreeConfig{PageSize: 4096, MaxPages: 8, MaxKeys: 4, MaxCaptured: 0, ExpireBudget: 2}},
		{"zero expire budget", impl.TreeConfig{PageSize: 4096, MaxPages: 8, MaxKeys: 4, MaxCaptured: 2, ExpireBudget: 0}},
	}
	for _, testCase := range cases {
		if err := tree.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	tooSmall := cfg
	tooSmall.MaxPages = 0
	if err := tree.Configure(tooSmall); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure with a page ceiling below the page count = %v, want ErrInvalidArgument", err)
	}
	if got := tree.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := tree.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := tree.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := tree.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestInsertAndLookup(t *testing.T) {
	tree := newTree(t, testTreeConfig())
	first := mustInsertKey(t, tree, "alpha", "one")
	if first.Key != "alpha" || first.Page != 1 || first.Splits != 0 || first.Generation != 2 {
		t.Fatalf("first Insert = %+v, want alpha in the root leaf at generation 2", first)
	}
	mustInsertKey(t, tree, "beta", "two")
	mustInsertKey(t, tree, "gamma", "three")
	if got := tree.KeyCount(); got != 3 {
		t.Fatalf("KeyCount() = %d, want 3", got)
	}
	if got := tree.PageCount(); got != 1 {
		t.Fatalf("PageCount() = %d, want the root leaf only", got)
	}
	if got := tree.LeafCount(); got != 1 {
		t.Fatalf("LeafCount() = %d, want 1", got)
	}
	for _, testCase := range []struct{ key, want string }{
		{"alpha", "one"},
		{"beta", "two"},
		{"gamma", "three"},
	} {
		value, ok := tree.Lookup(testCase.key)
		if !ok || value != testCase.want {
			t.Fatalf("Lookup(%q) = %q/%v, want %q", testCase.key, value, ok, testCase.want)
		}
	}
	info, ok := tree.Page(1)
	if !ok || info.Keys != 3 || info.State != impl.PageLeaf || info.Level != 1 {
		t.Fatalf("Page(1) = %+v/%v, want a leaf with three keys", info, ok)
	}
	stats := tree.Stats()
	if stats.Keys != 3 || stats.Pages != 1 || stats.Leaves != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want three keys in one leaf", stats)
	}
}

func TestSplitLeafAllocatesPage(t *testing.T) {
	tree := newTree(t, testTreeConfig())
	for _, key := range []string{"alpha", "beta", "gamma", "delta"} {
		mustInsertKey(t, tree, key, "value-"+key)
	}
	report := mustSplitLeaf(t, tree, 1)
	if report.Leaf != 1 || report.NewPage != 2 || report.Separator != "gamma" || report.Moved != 2 {
		t.Fatalf("Split = %+v, want the upper half moved behind separator gamma", report)
	}
	if report.PageCount != 3 || report.Generation != 6 {
		t.Fatalf("Split = %+v, want three pages at generation 6", report)
	}
	if got := tree.PageCount(); got != 3 {
		t.Fatalf("PageCount() = %d, want 3", got)
	}
	if got := tree.LeafCount(); got != 2 {
		t.Fatalf("LeafCount() = %d, want 2", got)
	}
	if got := tree.Depth(); got != 2 {
		t.Fatalf("Depth() = %d, want 2", got)
	}
	if got := tree.KeyCount(); got != 4 {
		t.Fatalf("KeyCount() = %d, want 4", got)
	}
	for _, key := range []string{"alpha", "beta", "gamma", "delta"} {
		if value, ok := tree.Lookup(key); !ok || value != "value-"+key {
			t.Fatalf("Lookup(%q) after the split = %q/%v, want the stored value", key, value, ok)
		}
	}
	stats := tree.Stats()
	if stats.Splits != 1 || stats.Pages != 3 || stats.Depth != 2 {
		t.Fatalf("Stats() = %+v, want one recorded split", stats)
	}
}

func TestRollbackSplitRestoresLeaf(t *testing.T) {
	tree := newTree(t, testTreeConfig())
	for _, key := range []string{"alpha", "beta", "gamma", "delta"} {
		mustInsertKey(t, tree, key, "value-"+key)
	}
	mustSplitLeaf(t, tree, 1)
	report, err := tree.RollbackSplit(1)
	if err != nil {
		t.Fatalf("RollbackSplit: %v", err)
	}
	if report.Leaf != 1 || report.Page != 2 || report.Reunited != 2 || report.PageCount != 1 {
		t.Fatalf("RollbackSplit = %+v, want the split page reunited into the leaf", report)
	}
	if got := tree.PageCount(); got != 1 {
		t.Fatalf("PageCount() = %d, want 1", got)
	}
	if got := tree.LeafCount(); got != 1 {
		t.Fatalf("LeafCount() = %d, want 1", got)
	}
	if got := tree.Depth(); got != 1 {
		t.Fatalf("Depth() = %d, want 1", got)
	}
	if got := tree.KeyCount(); got != 4 {
		t.Fatalf("KeyCount() = %d, want the four keys back in the leaf", got)
	}
	for _, key := range []string{"alpha", "beta"} {
		if value, ok := tree.Lookup(key); !ok || value != "value-"+key {
			t.Fatalf("Lookup(%q) after the rollback = %q/%v, want the stored value", key, value, ok)
		}
	}
	stats := tree.Stats()
	if stats.Rollbacks != 1 || stats.Splits != 1 {
		t.Fatalf("Stats() = %+v, want one split and one rollback", stats)
	}
}

func TestCaptureAndWriteThrough(t *testing.T) {
	tree := newTree(t, testTreeConfig())
	mustInsertKey(t, tree, "alpha", "one")
	mustInsertKey(t, tree, "beta", "two")
	handle := mustCapturePage(t, tree, 1)
	if handle.Page != 1 || handle.Leaf != 1 || handle.Generation != 1 || handle.Split != 1 {
		t.Fatalf("CapturePage = %+v, want the first capture of page 1", handle)
	}
	if got := tree.Captured(); got != 1 {
		t.Fatalf("Captured() = %d, want 1", got)
	}
	receipt, err := tree.WriteThrough(handle, "gamma", "three")
	if err != nil {
		t.Fatalf("WriteThrough: %v", err)
	}
	if receipt.Page != 1 || receipt.Key != "gamma" || receipt.Generation != 4 {
		t.Fatalf("WriteThrough = %+v, want gamma written at generation 4", receipt)
	}
	if value, ok := tree.Lookup("gamma"); !ok || value != "three" {
		t.Fatalf("Lookup(gamma) = %q/%v, want three", value, ok)
	}
	if got := tree.KeyCount(); got != 3 {
		t.Fatalf("KeyCount() = %d, want 3", got)
	}
	stats := tree.Stats()
	if stats.Writes != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one accepted write", stats)
	}
}

func TestDeleteKey(t *testing.T) {
	tree := newTree(t, testTreeConfig())
	mustInsertKey(t, tree, "alpha", "one")
	mustInsertKey(t, tree, "beta", "two")
	mustInsertKey(t, tree, "gamma", "three")
	if err := tree.Delete("beta"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if got := tree.KeyCount(); got != 2 {
		t.Fatalf("KeyCount() = %d, want 2", got)
	}
	if _, ok := tree.Lookup("beta"); ok {
		t.Fatal("Lookup(beta) after Delete succeeded, want the key removed")
	}
	if err := tree.Delete("beta"); !errors.Is(err, impl.ErrKeyMissing) {
		t.Fatalf("repeated Delete = %v, want ErrKeyMissing", err)
	}
	for _, key := range []string{"alpha", "gamma"} {
		if _, ok := tree.Lookup(key); !ok {
			t.Fatalf("Lookup(%q) after the deletion failed, want the key preserved", key)
		}
	}
	stats := tree.Stats()
	if stats.Rejected != 1 || stats.Keys != 2 {
		t.Fatalf("Stats() = %+v, want one rejection and two keys", stats)
	}
}

func TestInsertRejectsInvalidKeys(t *testing.T) {
	tree := newTree(t, testTreeConfig())
	if _, err := tree.Insert("", "value"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Insert with an empty key = %v, want ErrInvalidArgument", err)
	}
	mustInsertKey(t, tree, "alpha", "one")
	if _, err := tree.Insert("alpha", "other"); !errors.Is(err, impl.ErrKeyExists) {
		t.Fatalf("duplicate Insert = %v, want ErrKeyExists", err)
	}
	if _, err := tree.Split(1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Split of a leaf with one key = %v, want ErrInvalidArgument", err)
	}
	if _, err := tree.Insert("beta", "two"); err != nil {
		t.Fatalf("Insert after the rejected split: %v", err)
	}
	if got := tree.KeyCount(); got != 2 {
		t.Fatalf("KeyCount() = %d, want 2", got)
	}
	stats := tree.Stats()
	if stats.Rejected != 3 || stats.Splits != 0 {
		t.Fatalf("Stats() = %+v, want three rejected calls", stats)
	}
}

func TestPageAndSplitRejectUnknownTargets(t *testing.T) {
	tree := newTree(t, testTreeConfig())
	if _, ok := tree.Page(99); ok {
		t.Fatal("Page reported a page that was never allocated")
	}
	if _, err := tree.Split(99); !errors.Is(err, impl.ErrPageMissing) {
		t.Fatalf("Split of an unknown page = %v, want ErrPageMissing", err)
	}
	if _, err := tree.RollbackSplit(99); !errors.Is(err, impl.ErrPageMissing) {
		t.Fatalf("RollbackSplit of an unknown page = %v, want ErrPageMissing", err)
	}
	if _, err := tree.RollbackSplit(1); !errors.Is(err, impl.ErrNoSplit) {
		t.Fatalf("RollbackSplit without a recorded split = %v, want ErrNoSplit", err)
	}
	if _, err := tree.CapturePage(99); !errors.Is(err, impl.ErrPageMissing) {
		t.Fatalf("CapturePage of an unknown page = %v, want ErrPageMissing", err)
	}
	tight := testTreeConfig()
	tight.MaxKeys = 2
	internal := newTree(t, tight)
	mustInsertKey(t, internal, "alpha", "one")
	mustInsertKey(t, internal, "beta", "two")
	mustInsertKey(t, internal, "gamma", "three")
	if _, err := internal.Split(3); !errors.Is(err, impl.ErrNotLeaf) {
		t.Fatalf("Split of the internal root = %v, want ErrNotLeaf", err)
	}
}

func TestPageCapacityIsReleasedByRollback(t *testing.T) {
	cfg := testTreeConfig()
	cfg.MaxPages = 3
	cfg.MaxKeys = 3
	tree := newTree(t, cfg)
	mustInsertKey(t, tree, "alpha", "one")
	mustInsertKey(t, tree, "beta", "two")
	mustInsertKey(t, tree, "gamma", "three")
	mustInsertKey(t, tree, "delta", "four")
	if got := tree.PageCount(); got != 3 {
		t.Fatalf("PageCount() = %d, want 3 after the root split", got)
	}
	mustInsertKey(t, tree, "zeta", "five")
	if _, err := tree.Insert("eta", "six"); !errors.Is(err, impl.ErrPageLimit) {
		t.Fatalf("Insert beyond the page ceiling = %v, want ErrPageLimit", err)
	}
	if got := tree.PageCount(); got != 3 {
		t.Fatalf("PageCount() after the rejected insert = %d, want 3", got)
	}
	if got := tree.KeyCount(); got != 5 {
		t.Fatalf("KeyCount() = %d, want the five accepted keys", got)
	}
	if _, err := tree.RollbackSplit(1); err != nil {
		t.Fatalf("RollbackSplit: %v", err)
	}
	if got := tree.PageCount(); got != 1 {
		t.Fatalf("PageCount() after the rollback = %d, want the root leaf only", got)
	}
	if got := tree.KeyCount(); got != 4 {
		t.Fatalf("KeyCount() after the rollback = %d, want the four keys of the recorded leaf", got)
	}
	if _, err := tree.Insert("epsilon", "five"); err != nil {
		t.Fatalf("Insert after the rollback: %v", err)
	}
	if got := tree.PageCount(); got != 3 {
		t.Fatalf("PageCount() after the new split = %d, want 3", got)
	}
}

func TestExpireStaysWithinBudget(t *testing.T) {
	cfg := testTreeConfig()
	cfg.MaxCaptured = 2
	cfg.ExpireBudget = 2
	tree := newTree(t, cfg)
	mustInsertKey(t, tree, "alpha", "one")
	mustCapturePage(t, tree, 1)
	mustCapturePage(t, tree, 1)
	if _, err := tree.CapturePage(1); !errors.Is(err, impl.ErrCapturedLimit) {
		t.Fatalf("third CapturePage = %v, want ErrCapturedLimit", err)
	}
	if got := tree.Captured(); got != 2 {
		t.Fatalf("Captured() = %d, want 2", got)
	}
	first, err := tree.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if first.Examined != 2 || first.Expired != 2 || first.Retained != 0 || first.BudgetLeft != 0 {
		t.Fatalf("Expire = %+v, want both retained handles dropped", first)
	}
	empty, err := tree.Expire()
	if err != nil {
		t.Fatalf("empty Expire: %v", err)
	}
	if empty.Examined != 0 || empty.Expired != 0 || empty.BudgetLeft != cfg.ExpireBudget || empty.Generation != first.Generation {
		t.Fatalf("empty Expire = %+v, want no change", empty)
	}
	if _, err := tree.CapturePage(1); err != nil {
		t.Fatalf("CapturePage after the expiry: %v", err)
	}
	if got := tree.KeyCount(); got != 1 {
		t.Fatalf("KeyCount() after the expiry = %d, want the key preserved", got)
	}
}

func TestSnapshotRoundTripKeepsTree(t *testing.T) {
	cfg := testTreeConfig()
	cfg.MaxPages = 8
	tree := newTree(t, cfg)
	for _, key := range []string{"alpha", "beta", "gamma", "delta"} {
		mustInsertKey(t, tree, key, "value-"+key)
	}
	mustSplitLeaf(t, tree, 1)
	mustCapturePage(t, tree, 1)
	generation := tree.Generation()
	data, err := tree.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewPageTree(impl.TreeConfig{
		PageSize:     512,
		MaxPages:     1,
		MaxKeys:      2,
		MaxCaptured:  1,
		ExpireBudget: 1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != generation {
		t.Fatalf("Generation() after restore = %d, want %d", got, generation)
	}
	if got := fresh.PageCount(); got != 3 {
		t.Fatalf("PageCount() after restore = %d, want 3", got)
	}
	if got := fresh.Depth(); got != 2 {
		t.Fatalf("Depth() after restore = %d, want 2", got)
	}
	if got := fresh.KeyCount(); got != 4 {
		t.Fatalf("KeyCount() after restore = %d, want 4", got)
	}
	for _, key := range []string{"alpha", "beta", "gamma", "delta"} {
		if value, ok := fresh.Lookup(key); !ok || value != "value-"+key {
			t.Fatalf("Lookup(%q) after restore = %q/%v, want the stored value", key, value, ok)
		}
	}
	if got := len(fresh.PageOrder()); got != 3 {
		t.Fatalf("PageOrder() after restore has %d entries, want 3", got)
	}
	if got := fresh.Captured(); got != 1 {
		t.Fatalf("Captured() after restore = %d, want 1", got)
	}
	receipt := mustInsertKey(t, fresh, "epsilon", "five")
	if receipt.Key != "epsilon" {
		t.Fatalf("Insert after restore = %+v, want epsilon accepted", receipt)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	tree := newTree(t, testTreeConfig())
	mustInsertKey(t, tree, "alpha", "one")
	good, err := tree.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-page-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := tree.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := tree.KeyCount(); got != 1 {
			t.Fatalf("KeyCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := tree.PageCount(); got != 1 {
			t.Fatalf("PageCount() after rejected payload %d = %d, want 1", i, got)
		}
		if value, ok := tree.Lookup("alpha"); !ok || value != "one" {
			t.Fatalf("Lookup after rejected payload %d = %q/%v, want the live tree", i, value, ok)
		}
	}
	mustInsertKey(t, tree, "beta", "two")
	if got := tree.KeyCount(); got != 2 {
		t.Fatalf("KeyCount() after the rejected payloads = %d, want 2", got)
	}
}

func TestParallelInsertsDifferentKeys(t *testing.T) {
	cfg := testTreeConfig()
	cfg.MaxKeys = 16
	tree := newTree(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			key := fmt.Sprintf("key-%d", index)
			if _, err := tree.Insert(key, fmt.Sprintf("value-%d", index)); err != nil {
				failures <- fmt.Errorf("Insert(%s): %w", key, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel insert: %v", err)
	}
	for i := 0; i < workers; i++ {
		key := fmt.Sprintf("key-%d", i)
		value, ok := tree.Lookup(key)
		if !ok || value != fmt.Sprintf("value-%d", i) {
			t.Fatalf("Lookup(%s) = %q/%v, want the inserted value", key, value, ok)
		}
	}
	if got := tree.KeyCount(); got != workers {
		t.Fatalf("KeyCount() = %d, want %d", got, workers)
	}
	stats := tree.Stats()
	if stats.Rejected != 0 || stats.Pages != 1 || stats.Keys != workers {
		t.Fatalf("Stats() = %+v, want six keys in the root leaf", stats)
	}
	if got := tree.Generation(); got != 1+workers {
		t.Fatalf("Generation() = %d, want %d after %d accepted inserts", got, 1+workers, workers)
	}
}
