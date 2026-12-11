package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-account-alias-merge"
)

func testMergeConfig() impl.MergeConfig {
	return impl.MergeConfig{
		MaxAccounts:    8,
		MaxAliases:     8,
		MaxMergeDepth:  4,
		MaxComparisons: 4,
	}
}

func registerTestMergeAccount(t *testing.T, x *impl.AccountMergeIndex, id string) impl.Account {
	t.Helper()
	account, err := x.RegisterAccount(id)
	if err != nil {
		t.Fatalf("RegisterAccount(%q) failed: %v", id, err)
	}
	return account
}

func mergeTestAccount(t *testing.T, x *impl.AccountMergeIndex, from, to string) impl.MergeResult {
	t.Helper()
	result, err := x.Merge(from, to)
	if err != nil {
		t.Fatalf("Merge(%q, %q) failed: %v", from, to, err)
	}
	return result
}

func TestRegisterAccountRecordsActive(t *testing.T) {
	x := impl.NewAccountMergeIndex(testMergeConfig())
	account := registerTestMergeAccount(t, x, "acct-1")
	if account.ID != "acct-1" || account.State != impl.AccountActive {
		t.Fatalf("account = %+v, want an active account", account)
	}
	stored, ok := x.AccountView("acct-1")
	if !ok || stored.State != impl.AccountActive {
		t.Fatalf("AccountView = %+v/%v, want the active account", stored, ok)
	}
	if stats := x.Stats(); stats.Accounts != 1 || stats.ActiveAccounts != 1 {
		t.Fatalf("stats = %+v, want one active account", stats)
	}
}

func TestConfigureReplacesMergeLimits(t *testing.T) {
	x := impl.NewAccountMergeIndex(testMergeConfig())
	cfg := impl.MergeConfig{
		MaxAccounts:    16,
		MaxAliases:     16,
		MaxMergeDepth:  6,
		MaxComparisons: 8,
	}
	if err := x.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := x.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		registerTestMergeAccount(t, x, fmt.Sprintf("acct-%02d", i))
	}
	if stats := x.Stats(); stats.Accounts != 6 || stats.ActiveAccounts != 6 {
		t.Fatalf("stats = %+v, want six active accounts under the new limits", stats)
	}
}

func TestMergeRecordsAlias(t *testing.T) {
	x := impl.NewAccountMergeIndex(testMergeConfig())
	registerTestMergeAccount(t, x, "dup")
	registerTestMergeAccount(t, x, "main")
	result := mergeTestAccount(t, x, "dup", "main")
	if result.From != "dup" || result.To != "main" || result.Moved != 1 {
		t.Fatalf("merge result = %+v, want dup moved into main", result)
	}
	alias, ok := x.AliasView("dup")
	if !ok || alias.From != "dup" || alias.To != "main" || alias.State != impl.AliasActive {
		t.Fatalf("AliasView = %+v/%v, want the active dup to main alias", alias, ok)
	}
	if count, err := x.AliasCount("main"); err != nil || count != 1 {
		t.Fatalf("AliasCount = %d/%v, want 1", count, err)
	}
	if stats := x.Stats(); stats.Merged != 1 || stats.ActiveAliases != 1 {
		t.Fatalf("stats = %+v, want one merge and one alias", stats)
	}
}

func TestResolveReturnsCanonicalAccount(t *testing.T) {
	x := impl.NewAccountMergeIndex(testMergeConfig())
	registerTestMergeAccount(t, x, "dup")
	registerTestMergeAccount(t, x, "main")
	mergeTestAccount(t, x, "dup", "main")
	account, err := x.Resolve("dup")
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if account.ID != "main" || account.State != impl.AccountActive {
		t.Fatalf("resolved account = %+v, want the active main account", account)
	}
	if canonical, ok := x.CanonicalOf("dup"); !ok || canonical != "main" {
		t.Fatalf("CanonicalOf = %q/%v, want main", canonical, ok)
	}
}

func TestChainFollowsMultipleMerges(t *testing.T) {
	x := impl.NewAccountMergeIndex(testMergeConfig())
	registerTestMergeAccount(t, x, "a")
	registerTestMergeAccount(t, x, "b")
	registerTestMergeAccount(t, x, "c")
	mergeTestAccount(t, x, "a", "b")
	mergeTestAccount(t, x, "b", "c")
	account, err := x.Resolve("a")
	if err != nil || account.ID != "c" {
		t.Fatalf("Resolve = %+v/%v, want the canonical c account", account, err)
	}
	if depth, err := x.ChainDepth("a"); err != nil || depth != 2 {
		t.Fatalf("ChainDepth(a) = %d/%v, want 2", depth, err)
	}
	if depth, err := x.ChainDepth("b"); err != nil || depth != 1 {
		t.Fatalf("ChainDepth(b) = %d/%v, want 1", depth, err)
	}
	if aliases, err := x.AccountAliases("c"); err != nil || len(aliases) != 1 || aliases[0].From != "b" {
		t.Fatalf("AccountAliases(c) = %v/%v, want the b alias", aliases, err)
	}
}

func TestPurgeAccountRemovesAliases(t *testing.T) {
	x := impl.NewAccountMergeIndex(testMergeConfig())
	registerTestMergeAccount(t, x, "a")
	registerTestMergeAccount(t, x, "b")
	registerTestMergeAccount(t, x, "main")
	mergeTestAccount(t, x, "a", "main")
	mergeTestAccount(t, x, "b", "main")
	removed, err := x.PurgeAccount("main")
	if err != nil {
		t.Fatalf("PurgeAccount failed: %v", err)
	}
	if removed != 2 {
		t.Fatalf("removed aliases = %d, want 2", removed)
	}
	if _, ok := x.AccountView("main"); ok {
		t.Fatalf("AccountView(main) = true, want the account removed")
	}
	account, err := x.Resolve("a")
	if err != nil || account.ID != "a" {
		t.Fatalf("Resolve(a) = %+v/%v, want a to become canonical again", account, err)
	}
	if count := x.AliasTotal(); count != 0 {
		t.Fatalf("active aliases = %d, want 0", count)
	}
}

func TestSuspendCanonicalBlocksResolve(t *testing.T) {
	x := impl.NewAccountMergeIndex(testMergeConfig())
	registerTestMergeAccount(t, x, "dup")
	registerTestMergeAccount(t, x, "main")
	mergeTestAccount(t, x, "dup", "main")
	if err := x.SuspendAccount("main"); err != nil {
		t.Fatalf("SuspendAccount failed: %v", err)
	}
	if _, err := x.Resolve("dup"); !errors.Is(err, impl.ErrAccountSuspended) {
		t.Fatalf("resolve of suspended canonical error = %v, want ErrAccountSuspended", err)
	}
	if alias, ok := x.AliasView("dup"); !ok || alias.State != impl.AliasActive {
		t.Fatalf("AliasView = %+v/%v, want the alias to stay active", alias, ok)
	}
}

func TestMergeRejectsSelf(t *testing.T) {
	x := impl.NewAccountMergeIndex(testMergeConfig())
	registerTestMergeAccount(t, x, "acct-1")
	if _, err := x.Merge("acct-1", "acct-1"); !errors.Is(err, impl.ErrMergeSelf) {
		t.Fatalf("self merge error = %v, want ErrMergeSelf", err)
	}
	if count := x.AliasTotal(); count != 0 {
		t.Fatalf("active aliases = %d, want 0", count)
	}
}

func TestMergeRejectsCycle(t *testing.T) {
	x := impl.NewAccountMergeIndex(testMergeConfig())
	registerTestMergeAccount(t, x, "a")
	registerTestMergeAccount(t, x, "b")
	mergeTestAccount(t, x, "a", "b")
	if _, err := x.Merge("b", "a"); !errors.Is(err, impl.ErrMergeCycle) {
		t.Fatalf("cycle merge error = %v, want ErrMergeCycle", err)
	}
	if count := x.AliasTotal(); count != 1 {
		t.Fatalf("active aliases = %d, want 1", count)
	}
}

func TestMergeRejectsAlreadyMerged(t *testing.T) {
	x := impl.NewAccountMergeIndex(testMergeConfig())
	registerTestMergeAccount(t, x, "a")
	registerTestMergeAccount(t, x, "b")
	registerTestMergeAccount(t, x, "c")
	mergeTestAccount(t, x, "a", "b")
	if _, err := x.Merge("a", "c"); !errors.Is(err, impl.ErrAlreadyMerged) {
		t.Fatalf("already merged error = %v, want ErrAlreadyMerged", err)
	}
	if alias, ok := x.AliasView("a"); !ok || alias.To != "b" {
		t.Fatalf("AliasView = %+v/%v, want the original b alias", alias, ok)
	}
}

func TestMergeRejectsUnknownAccount(t *testing.T) {
	x := impl.NewAccountMergeIndex(testMergeConfig())
	registerTestMergeAccount(t, x, "main")
	if _, err := x.Merge("ghost", "main"); !errors.Is(err, impl.ErrAccountNotFound) {
		t.Fatalf("unknown source error = %v, want ErrAccountNotFound", err)
	}
	if stats := x.Stats(); stats.Merged != 0 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want no merge and one rejection", stats)
	}
}

func TestMergeEnforcesAliasCap(t *testing.T) {
	cfg := testMergeConfig()
	cfg.MaxAliases = 1
	x := impl.NewAccountMergeIndex(cfg)
	for _, id := range []string{"a", "b", "c", "d"} {
		registerTestMergeAccount(t, x, id)
	}
	mergeTestAccount(t, x, "a", "b")
	if _, err := x.Merge("c", "d"); !errors.Is(err, impl.ErrAliasCap) {
		t.Fatalf("merge over capacity error = %v, want ErrAliasCap", err)
	}
	if count := x.AliasTotal(); count != 1 {
		t.Fatalf("active aliases = %d, want 1", count)
	}
}

func TestResolveHonorsComparisonBudget(t *testing.T) {
	cfg := testMergeConfig()
	cfg.MaxAccounts = 64
	cfg.MaxAliases = 64
	cfg.MaxComparisons = 4
	x := impl.NewAccountMergeIndex(cfg)
	registerTestMergeAccount(t, x, "main")
	for i := 0; i < 32; i++ {
		source := fmt.Sprintf("dup-%02d", i)
		registerTestMergeAccount(t, x, source)
		mergeTestAccount(t, x, source, "main")
	}
	if _, err := x.Resolve("dup-31"); err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	stats := x.Stats()
	if stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestSnapshotRestoresAliases(t *testing.T) {
	x := impl.NewAccountMergeIndex(testMergeConfig())
	registerTestMergeAccount(t, x, "a")
	registerTestMergeAccount(t, x, "b")
	registerTestMergeAccount(t, x, "c")
	mergeTestAccount(t, x, "a", "b")
	mergeTestAccount(t, x, "b", "c")
	data, err := x.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewAccountMergeIndex(testMergeConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	account, err := restored.Resolve("a")
	if err != nil || account.ID != "c" {
		t.Fatalf("Resolve after restore = %+v/%v, want c", account, err)
	}
	if depth, err := restored.ChainDepth("a"); err != nil || depth != 2 {
		t.Fatalf("ChainDepth after restore = %d/%v, want 2", depth, err)
	}
	if count := restored.AliasTotal(); count != 2 {
		t.Fatalf("active aliases after restore = %d, want 2", count)
	}
}

func TestConcurrentResolvesOnDistinctAliases(t *testing.T) {
	cfg := testMergeConfig()
	cfg.MaxAccounts = 16
	cfg.MaxAliases = 16
	x := impl.NewAccountMergeIndex(cfg)
	registerTestMergeAccount(t, x, "main")
	const workers = 8
	for i := 0; i < workers; i++ {
		source := fmt.Sprintf("dup-%02d", i)
		registerTestMergeAccount(t, x, source)
		mergeTestAccount(t, x, source, "main")
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = x.Resolve(fmt.Sprintf("dup-%02d", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("resolve %d failed: %v", i, err)
		}
	}
	if stats := x.Stats(); stats.ActiveAliases != workers {
		t.Fatalf("stats = %+v, want %d active aliases", stats, workers)
	}
}
