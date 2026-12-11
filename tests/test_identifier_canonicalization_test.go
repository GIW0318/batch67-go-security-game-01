package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-identifier-canonicalization"
)

func testIdentifierConfig() impl.IdentifierConfig {
	return impl.IdentifierConfig{
		MaxIdentifiers:       8,
		MaxAliasesPerAccount: 4,
		MaxComparisons:       4,
	}
}

func registerTestIdentifierAccount(t *testing.T, r *impl.IdentifierRegistry, id string) impl.Account {
	t.Helper()
	account, err := r.RegisterAccount(id)
	if err != nil {
		t.Fatalf("RegisterAccount(%q) failed: %v", id, err)
	}
	return account
}

func reserveTestIdentifier(t *testing.T, r *impl.IdentifierRegistry, accountID, value string) impl.Identifier {
	t.Helper()
	identifier, err := r.Reserve(accountID, value)
	if err != nil {
		t.Fatalf("Reserve(%q, %q) failed: %v", accountID, value, err)
	}
	return identifier
}

func TestRegisterAccountRecordsActive(t *testing.T) {
	r := impl.NewIdentifierRegistry(testIdentifierConfig())
	account := registerTestIdentifierAccount(t, r, "acct-1")
	if account.ID != "acct-1" || account.State != impl.AccountActive {
		t.Fatalf("account = %+v, want an active account", account)
	}
	stored, ok := r.AccountView("acct-1")
	if !ok || stored.State != impl.AccountActive {
		t.Fatalf("AccountView = %+v/%v, want the active account", stored, ok)
	}
	if stats := r.Stats(); stats.Accounts != 1 || stats.ActiveAccounts != 1 {
		t.Fatalf("stats = %+v, want one active account", stats)
	}
}

func TestConfigureReplacesIdentifierLimits(t *testing.T) {
	r := impl.NewIdentifierRegistry(testIdentifierConfig())
	cfg := impl.IdentifierConfig{
		MaxIdentifiers:       16,
		MaxAliasesPerAccount: 6,
		MaxComparisons:       8,
	}
	if err := r.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := r.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		registerTestIdentifierAccount(t, r, fmt.Sprintf("acct-%02d", i))
	}
	if stats := r.Stats(); stats.Accounts != 6 || stats.ActiveAccounts != 6 {
		t.Fatalf("stats = %+v, want six active accounts under the new limits", stats)
	}
}

func TestReserveRecordsCanonical(t *testing.T) {
	r := impl.NewIdentifierRegistry(testIdentifierConfig())
	registerTestIdentifierAccount(t, r, "acct-1")
	identifier := reserveTestIdentifier(t, r, "acct-1", "Alice@Example.COM")
	if identifier.Value != "Alice@Example.COM" || identifier.Canonical != "alice@example.com" || identifier.Account != "acct-1" || identifier.State != impl.IdentifierActive {
		t.Fatalf("identifier = %+v, want a canonical active identifier", identifier)
	}
	stored, ok := r.IdentifierView("Alice@Example.COM")
	if !ok || stored.Canonical != "alice@example.com" {
		t.Fatalf("IdentifierView = %+v/%v, want the stored identifier", stored, ok)
	}
	if canonical, ok := r.CanonicalOf("ALICE@example.com"); !ok || canonical != "alice@example.com" {
		t.Fatalf("CanonicalOf = %q/%v, want the folded form", canonical, ok)
	}
	if stats := r.Stats(); stats.Identifiers != 1 || stats.ActiveIdentifiers != 1 {
		t.Fatalf("stats = %+v, want one active identifier", stats)
	}
}

func TestResolveReturnsAccount(t *testing.T) {
	r := impl.NewIdentifierRegistry(testIdentifierConfig())
	registerTestIdentifierAccount(t, r, "acct-1")
	reserveTestIdentifier(t, r, "acct-1", "alice@example.com")
	identifier, err := r.Resolve("Alice@Example.com")
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if identifier.Account != "acct-1" || identifier.Canonical != "alice@example.com" {
		t.Fatalf("resolved identifier = %+v, want the acct-1 binding", identifier)
	}
}

func TestReserveIsCaseInsensitive(t *testing.T) {
	r := impl.NewIdentifierRegistry(testIdentifierConfig())
	registerTestIdentifierAccount(t, r, "acct-1")
	reserveTestIdentifier(t, r, "acct-1", "alice@example.com")
	canonical, ok := r.CanonicalOf("  ALICE@EXAMPLE.COM  ")
	if !ok || canonical != "alice@example.com" {
		t.Fatalf("CanonicalOf = %q/%v, want the same canonical form", canonical, ok)
	}
}

func TestReleaseAllowsReuse(t *testing.T) {
	r := impl.NewIdentifierRegistry(testIdentifierConfig())
	registerTestIdentifierAccount(t, r, "acct-1")
	registerTestIdentifierAccount(t, r, "acct-2")
	reserveTestIdentifier(t, r, "acct-1", "alice@example.com")
	if err := r.Release("Alice@Example.com"); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if _, err := r.Resolve("alice@example.com"); !errors.Is(err, impl.ErrIdentifierNotFound) {
		t.Fatalf("resolve after release error = %v, want ErrIdentifierNotFound", err)
	}
	identifier := reserveTestIdentifier(t, r, "acct-2", "alice@example.com")
	if identifier.Account != "acct-2" {
		t.Fatalf("reused identifier = %+v, want the acct-2 binding", identifier)
	}
}

func TestPurgeAccountReleasesIdentifiers(t *testing.T) {
	r := impl.NewIdentifierRegistry(testIdentifierConfig())
	registerTestIdentifierAccount(t, r, "acct-1")
	reserveTestIdentifier(t, r, "acct-1", "alice@example.com")
	reserveTestIdentifier(t, r, "acct-1", "alice@work.example")
	released, err := r.PurgeAccount("acct-1")
	if err != nil {
		t.Fatalf("PurgeAccount failed: %v", err)
	}
	if released != 2 {
		t.Fatalf("released identifiers = %d, want 2", released)
	}
	if _, ok := r.AccountView("acct-1"); ok {
		t.Fatalf("AccountView(acct-1) = true, want the account removed")
	}
	if count := r.TotalIdentifierCount(); count != 0 {
		t.Fatalf("active identifiers = %d, want 0", count)
	}
}

func TestReserveRejectsDuplicateCanonical(t *testing.T) {
	r := impl.NewIdentifierRegistry(testIdentifierConfig())
	registerTestIdentifierAccount(t, r, "acct-1")
	registerTestIdentifierAccount(t, r, "acct-2")
	reserveTestIdentifier(t, r, "acct-1", "alice@example.com")
	if _, err := r.Reserve("acct-2", " ALICE@Example.COM "); !errors.Is(err, impl.ErrIdentifierExists) {
		t.Fatalf("duplicate canonical error = %v, want ErrIdentifierExists", err)
	}
	identifier, err := r.Resolve("alice@example.com")
	if err != nil || identifier.Account != "acct-1" {
		t.Fatalf("Resolve = %+v/%v, want the original binding", identifier, err)
	}
}

func TestReserveRejectsUnknownAccount(t *testing.T) {
	r := impl.NewIdentifierRegistry(testIdentifierConfig())
	if _, err := r.Reserve("ghost", "alice@example.com"); !errors.Is(err, impl.ErrAccountNotFound) {
		t.Fatalf("unknown account error = %v, want ErrAccountNotFound", err)
	}
	if stats := r.Stats(); stats.Identifiers != 0 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want no identifier and one rejection", stats)
	}
}

func TestResolveRejectsReleasedIdentifier(t *testing.T) {
	r := impl.NewIdentifierRegistry(testIdentifierConfig())
	registerTestIdentifierAccount(t, r, "acct-1")
	reserveTestIdentifier(t, r, "acct-1", "alice@example.com")
	if err := r.Release("alice@example.com"); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	view, ok := r.IdentifierView("alice@example.com")
	if !ok || view.State != impl.IdentifierReleased {
		t.Fatalf("IdentifierView = %+v/%v, want the released state", view, ok)
	}
	if _, err := r.Resolve("alice@example.com"); !errors.Is(err, impl.ErrIdentifierNotFound) {
		t.Fatalf("resolve of released identifier error = %v, want ErrIdentifierNotFound", err)
	}
}

func TestReserveRejectsSuspendedAccount(t *testing.T) {
	r := impl.NewIdentifierRegistry(testIdentifierConfig())
	registerTestIdentifierAccount(t, r, "acct-1")
	if err := r.SuspendAccount("acct-1"); err != nil {
		t.Fatalf("SuspendAccount failed: %v", err)
	}
	if _, err := r.Reserve("acct-1", "alice@example.com"); !errors.Is(err, impl.ErrAccountSuspended) {
		t.Fatalf("reserve for suspended account error = %v, want ErrAccountSuspended", err)
	}
	if count := r.TotalIdentifierCount(); count != 0 {
		t.Fatalf("active identifiers = %d, want 0", count)
	}
}

func TestReserveEnforcesIdentifierCap(t *testing.T) {
	cfg := testIdentifierConfig()
	cfg.MaxIdentifiers = 2
	r := impl.NewIdentifierRegistry(cfg)
	registerTestIdentifierAccount(t, r, "acct-1")
	registerTestIdentifierAccount(t, r, "acct-2")
	reserveTestIdentifier(t, r, "acct-1", "alice@example.com")
	reserveTestIdentifier(t, r, "acct-2", "bob@example.com")
	if _, err := r.Reserve("acct-1", "carol@example.com"); !errors.Is(err, impl.ErrIdentifierCap) {
		t.Fatalf("reserve over capacity error = %v, want ErrIdentifierCap", err)
	}
	if count := r.TotalIdentifierCount(); count != 2 {
		t.Fatalf("active identifiers = %d, want 2", count)
	}
}

func TestResolveHonorsComparisonBudget(t *testing.T) {
	cfg := testIdentifierConfig()
	cfg.MaxIdentifiers = 32
	cfg.MaxComparisons = 4
	r := impl.NewIdentifierRegistry(cfg)
	for i := 0; i < 32; i++ {
		accountID := fmt.Sprintf("acct-%02d", i)
		registerTestIdentifierAccount(t, r, accountID)
		reserveTestIdentifier(t, r, accountID, fmt.Sprintf("user-%02d@example.com", i))
	}
	if _, err := r.Resolve("user-31@example.com"); err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	stats := r.Stats()
	if stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestSnapshotRestoresIdentifiers(t *testing.T) {
	r := impl.NewIdentifierRegistry(testIdentifierConfig())
	registerTestIdentifierAccount(t, r, "acct-1")
	reserveTestIdentifier(t, r, "acct-1", "Alice@Example.com")
	reserveTestIdentifier(t, r, "acct-1", "alice@work.example")
	if err := r.Release("alice@work.example"); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewIdentifierRegistry(testIdentifierConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	identifier, err := restored.Resolve("ALICE@example.com")
	if err != nil || identifier.Account != "acct-1" {
		t.Fatalf("Resolve after restore = %+v/%v, want the acct-1 binding", identifier, err)
	}
	if _, err := restored.Resolve("alice@work.example"); !errors.Is(err, impl.ErrIdentifierNotFound) {
		t.Fatalf("released identifier after restore error = %v, want ErrIdentifierNotFound", err)
	}
	if stats := restored.Stats(); stats.Identifiers != 2 || stats.ActiveIdentifiers != 1 {
		t.Fatalf("stats = %+v, want two identifiers with one active", stats)
	}
}

func TestConcurrentReservesOnDistinctIdentifiers(t *testing.T) {
	cfg := testIdentifierConfig()
	cfg.MaxIdentifiers = 16
	r := impl.NewIdentifierRegistry(cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		registerTestIdentifierAccount(t, r, fmt.Sprintf("acct-%02d", i))
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = r.Reserve(fmt.Sprintf("acct-%02d", i), fmt.Sprintf("user-%02d@example.com", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("reserve %d failed: %v", i, err)
		}
	}
	if stats := r.Stats(); stats.ActiveIdentifiers != workers {
		t.Fatalf("stats = %+v, want %d active identifiers", stats, workers)
	}
	for i := 0; i < workers; i++ {
		if identifier, err := r.Resolve(fmt.Sprintf("user-%02d@example.com", i)); err != nil || identifier.Account != fmt.Sprintf("acct-%02d", i) {
			t.Fatalf("resolve %d = %+v/%v, want the matching account", i, identifier, err)
		}
	}
}
