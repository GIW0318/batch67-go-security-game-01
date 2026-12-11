package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-item-binding-lock"
)

func testBindingConfig() impl.BindingConfig {
	return impl.BindingConfig{
		MaxItems:            8,
		MaxBindingsPerOwner: 3,
		MaxTradeLocks:       4,
	}
}

func newTestLedger(t *testing.T, cfg impl.BindingConfig) *impl.BindingLedger {
	t.Helper()
	return impl.NewBindingLedger(cfg)
}

func registerItem(t *testing.T, l *impl.BindingLedger, id, owner string) impl.Item {
	t.Helper()
	item, err := l.RegisterItem(id, owner)
	if err != nil {
		t.Fatalf("RegisterItem(%q) failed: %v", id, err)
	}
	return item
}

func TestNewBindingLedgerStartsEmpty(t *testing.T) {
	l := newTestLedger(t, testBindingConfig())
	if got := l.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := l.BoundCount(); got != 0 {
		t.Fatalf("BoundCount() = %d, want 0", got)
	}
	item := registerItem(t, l, "item-1", "alice")
	if item.ID != "item-1" || item.Owner != "alice" || item.Mode != impl.BindFree || item.State != impl.ItemFree || item.TradeLocked || item.Generation == 0 {
		t.Fatalf("item = %+v, want a free item owned by alice", item)
	}
	if stats := l.Stats(); stats.Items != 1 || stats.Free != 1 || stats.Owners != 1 {
		t.Fatalf("stats = %+v, want one free item and one owner", stats)
	}
}

func TestConfigureReplacesBindingLimits(t *testing.T) {
	l := newTestLedger(t, testBindingConfig())
	cfg := impl.BindingConfig{MaxItems: 12, MaxBindingsPerOwner: 5, MaxTradeLocks: 8}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 10; i++ {
		registerItem(t, l, fmt.Sprintf("item-cfg-%d", i), "alice")
	}
	if got := l.Usage(); got != 10 {
		t.Fatalf("Usage() = %d, want 10 items under the new limits", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	l := newTestLedger(t, testBindingConfig())
	cases := []impl.BindingConfig{
		{MaxItems: 0, MaxBindingsPerOwner: 3, MaxTradeLocks: 4},
		{MaxItems: 8, MaxBindingsPerOwner: 0, MaxTradeLocks: 4},
		{MaxItems: 8, MaxBindingsPerOwner: 3, MaxTradeLocks: 0},
	}
	for i, cfg := range cases {
		if err := l.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := l.Config(); got != testBindingConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestRegisterItemRecordsOwnerAndFreeState(t *testing.T) {
	l := newTestLedger(t, testBindingConfig())
	item := registerItem(t, l, "item-a", "alice")
	if item.Owner != "alice" || item.State != impl.ItemFree || item.Mode != impl.BindFree {
		t.Fatalf("item = %+v, want a free item owned by alice", item)
	}
	if items := l.OwnerItems("alice"); len(items) != 1 || items[0] != "item-a" {
		t.Fatalf("OwnerItems(alice) = %v, want [item-a]", items)
	}
	if got := l.FreeCount(); got != 1 {
		t.Fatalf("FreeCount() = %d, want 1", got)
	}
	if tradable, err := l.CanTrade("item-a"); err != nil || !tradable {
		t.Fatalf("CanTrade(item-a) = %v/%v, want true", tradable, err)
	}
}

func TestBindBlocksTrade(t *testing.T) {
	l := newTestLedger(t, testBindingConfig())
	registerItem(t, l, "item-a", "alice")
	bound, err := l.Bind("item-a", impl.BindOnEquip)
	if err != nil {
		t.Fatalf("Bind failed: %v", err)
	}
	if bound.State != impl.ItemBound || bound.Mode != impl.BindOnEquip || bound.Generation == 0 {
		t.Fatalf("item = %+v, want a bound equip item", bound)
	}
	if tradable, err := l.CanTrade("item-a"); err != nil || tradable {
		t.Fatalf("CanTrade(item-a) = %v/%v, want false", tradable, err)
	}
	if _, err := l.Transfer("item-a", "bob"); !errors.Is(err, impl.ErrItemBound) {
		t.Fatalf("bound transfer error = %v, want ErrItemBound", err)
	}
	if got := l.BindingsFor("alice"); got != 1 {
		t.Fatalf("BindingsFor(alice) = %d, want 1", got)
	}
	if stats := l.Stats(); stats.Bound != 1 || stats.Free != 0 || stats.Binds != 1 {
		t.Fatalf("stats = %+v, want one bound item", stats)
	}
}

func TestTransferMovesFreeItem(t *testing.T) {
	l := newTestLedger(t, testBindingConfig())
	before := registerItem(t, l, "item-a", "alice")
	item, err := l.Transfer("item-a", "bob")
	if err != nil {
		t.Fatalf("Transfer failed: %v", err)
	}
	if item.Owner != "bob" || item.Generation <= before.Generation || item.Mode != impl.BindFree {
		t.Fatalf("item = %+v, want the free item owned by bob with a newer generation", item)
	}
	if items := l.OwnerItems("alice"); len(items) != 0 {
		t.Fatalf("OwnerItems(alice) = %v, want empty", items)
	}
	if items := l.OwnerItems("bob"); len(items) != 1 || items[0] != "item-a" {
		t.Fatalf("OwnerItems(bob) = %v, want [item-a]", items)
	}
	if stats := l.Stats(); stats.Transfers != 1 || stats.Owners != 1 {
		t.Fatalf("stats = %+v, want one transfer", stats)
	}
}

func TestTradeLockBlocksAndReleasesTransfer(t *testing.T) {
	l := newTestLedger(t, testBindingConfig())
	registerItem(t, l, "item-a", "alice")
	locked, err := l.LockTrade("item-a")
	if err != nil {
		t.Fatalf("LockTrade failed: %v", err)
	}
	if !locked.TradeLocked {
		t.Fatalf("item = %+v, want the trade lock set", locked)
	}
	if tradable, err := l.CanTrade("item-a"); err != nil || tradable {
		t.Fatalf("CanTrade(item-a) = %v/%v, want false", tradable, err)
	}
	if _, err := l.Transfer("item-a", "bob"); !errors.Is(err, impl.ErrTradeLocked) {
		t.Fatalf("locked transfer error = %v, want ErrTradeLocked", err)
	}
	unlocked, err := l.UnlockTrade("item-a")
	if err != nil {
		t.Fatalf("UnlockTrade failed: %v", err)
	}
	if unlocked.TradeLocked {
		t.Fatalf("item = %+v, want the trade lock cleared", unlocked)
	}
	if _, err := l.Transfer("item-a", "bob"); err != nil {
		t.Fatalf("Transfer after unlock failed: %v", err)
	}
	if stats := l.Stats(); stats.Locks != 1 || stats.Unlocks != 1 || stats.Transfers != 1 {
		t.Fatalf("stats = %+v, want one lock, one unlock and one transfer", stats)
	}
}

func TestRegisterItemRejectsDuplicateID(t *testing.T) {
	l := newTestLedger(t, testBindingConfig())
	registerItem(t, l, "item-a", "alice")
	if _, err := l.RegisterItem("item-a", "bob"); !errors.Is(err, impl.ErrItemExists) {
		t.Fatalf("duplicate item error = %v, want ErrItemExists", err)
	}
	item, ok := l.Item("item-a")
	if !ok || item.Owner != "alice" {
		t.Fatalf("item = %+v/%v, want the original owner", item, ok)
	}
}

func TestBindRejectsUnknownAndInvalidMode(t *testing.T) {
	l := newTestLedger(t, testBindingConfig())
	registerItem(t, l, "item-a", "alice")
	if _, err := l.Bind("item-missing", impl.BindOnEquip); !errors.Is(err, impl.ErrItemNotFound) {
		t.Fatalf("unknown bind error = %v, want ErrItemNotFound", err)
	}
	if _, err := l.Bind("item-a", "trading"); !errors.Is(err, impl.ErrModeInvalid) {
		t.Fatalf("invalid mode error = %v, want ErrModeInvalid", err)
	}
	if item, _ := l.Item("item-a"); item.State != impl.ItemFree {
		t.Fatalf("item = %+v, want the item still free", item)
	}
}

func TestTransferRejectsBoundItem(t *testing.T) {
	l := newTestLedger(t, testBindingConfig())
	registerItem(t, l, "item-a", "alice")
	if _, err := l.Bind("item-a", impl.BindOnPickup); err != nil {
		t.Fatalf("Bind failed: %v", err)
	}
	if _, err := l.Transfer("item-a", "bob"); !errors.Is(err, impl.ErrItemBound) {
		t.Fatalf("bound transfer error = %v, want ErrItemBound", err)
	}
	if _, err := l.Bind("item-a", impl.BindOnAccount); !errors.Is(err, impl.ErrItemBound) {
		t.Fatalf("rebind error = %v, want ErrItemBound", err)
	}
	if item, _ := l.Item("item-a"); item.Owner != "alice" || item.Mode != impl.BindOnPickup {
		t.Fatalf("item = %+v, want the original owner and mode", item)
	}
}

func TestItemCapacityEnforcedAndReleased(t *testing.T) {
	cfg := testBindingConfig()
	cfg.MaxItems = 2
	l := newTestLedger(t, cfg)
	registerItem(t, l, "item-a", "alice")
	registerItem(t, l, "item-b", "alice")
	if _, err := l.RegisterItem("item-c", "alice"); !errors.Is(err, impl.ErrItemCap) {
		t.Fatalf("item over capacity error = %v, want ErrItemCap", err)
	}
	if err := l.RemoveItem("item-a"); err != nil {
		t.Fatalf("RemoveItem failed: %v", err)
	}
	registerItem(t, l, "item-c", "alice")
	if got := l.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want 2 after the slot was released", got)
	}
}

func TestOwnerBindingCapEnforced(t *testing.T) {
	cfg := testBindingConfig()
	cfg.MaxBindingsPerOwner = 2
	l := newTestLedger(t, cfg)
	registerItem(t, l, "item-a", "alice")
	registerItem(t, l, "item-b", "alice")
	registerItem(t, l, "item-c", "alice")
	if _, err := l.Bind("item-a", impl.BindOnEquip); err != nil {
		t.Fatalf("Bind failed: %v", err)
	}
	if _, err := l.Bind("item-b", impl.BindOnEquip); err != nil {
		t.Fatalf("Bind failed: %v", err)
	}
	if _, err := l.Bind("item-c", impl.BindOnEquip); !errors.Is(err, impl.ErrOwnerCap) {
		t.Fatalf("owner binding cap error = %v, want ErrOwnerCap", err)
	}
	if got := l.BoundCount(); got != 2 {
		t.Fatalf("BoundCount() = %d, want 2", got)
	}
}

func TestSnapshotRestoresBindingsAndLocks(t *testing.T) {
	l := newTestLedger(t, testBindingConfig())
	registerItem(t, l, "item-a", "alice")
	registerItem(t, l, "item-b", "alice")
	if _, err := l.Bind("item-a", impl.BindOnAccount); err != nil {
		t.Fatalf("Bind failed: %v", err)
	}
	if _, err := l.LockTrade("item-b"); err != nil {
		t.Fatalf("LockTrade failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewBindingLedger(testBindingConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if item, ok := restored.Item("item-a"); !ok || item.Mode != impl.BindOnAccount || item.State != impl.ItemBound {
		t.Fatalf("restored item-a = %+v/%v, want the account-bound item", item, ok)
	}
	if item, ok := restored.Item("item-b"); !ok || !item.TradeLocked {
		t.Fatalf("restored item-b = %+v/%v, want the trade-locked item", item, ok)
	}
	if got := restored.BindingsFor("alice"); got != 1 {
		t.Fatalf("restored bindings = %d, want 1", got)
	}
	if _, err := restored.Transfer("item-b", "bob"); !errors.Is(err, impl.ErrTradeLocked) {
		t.Fatalf("restored locked transfer error = %v, want ErrTradeLocked", err)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	l := newTestLedger(t, testBindingConfig())
	registerItem(t, l, "item-a", "alice")
	if _, err := l.Bind("item-a", impl.BindOnEquip); err != nil {
		t.Fatalf("Bind failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := l.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore([]byte("{not-binding")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if item, ok := l.Item("item-a"); !ok || item.Mode != impl.BindOnEquip {
		t.Fatalf("item after rejected restore = %+v/%v, want the bound item", item, ok)
	}
}

func TestConcurrentRegisterDifferentItems(t *testing.T) {
	cfg := testBindingConfig()
	cfg.MaxItems = 16
	l := newTestLedger(t, cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = l.RegisterItem(fmt.Sprintf("item-c%02d", i), fmt.Sprintf("owner-%02d", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("register %d failed: %v", i, err)
		}
	}
	if got := l.Usage(); got != workers {
		t.Fatalf("Usage() = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		if _, ok := l.Item(fmt.Sprintf("item-c%02d", i)); !ok {
			t.Fatalf("item %d missing after concurrent registration", i)
		}
	}
}
