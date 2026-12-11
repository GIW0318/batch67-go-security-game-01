package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-deficit-round-robin-queue"
)

func testDeficitConfig() impl.DeficitConfig {
	return impl.DeficitConfig{MaxTenants: 4, MaxQueued: 8, Quantum: 1}
}

func mustAddTenant(t *testing.T, s *impl.DeficitScheduler, id string, weight int) impl.Tenant {
	t.Helper()
	tenant, err := s.AddTenant(id, weight)
	if err != nil {
		t.Fatalf("AddTenant(%q) failed: %v", id, err)
	}
	return tenant
}

func mustEnqueue(t *testing.T, s *impl.DeficitScheduler, tenantID, itemID string) impl.Item {
	t.Helper()
	item, err := s.Enqueue(tenantID, itemID)
	if err != nil {
		t.Fatalf("Enqueue(%q, %q) failed: %v", tenantID, itemID, err)
	}
	return item
}

func TestNewSchedulerStartsEmpty(t *testing.T) {
	s := impl.NewDeficitScheduler(testDeficitConfig())
	tenant := mustAddTenant(t, s, "alpha", 3)
	if tenant.ID != "alpha" || tenant.Weight != 3 || tenant.Deficit != 0 || tenant.Queued != 0 || tenant.State != impl.TenantActive {
		t.Fatalf("tenant = %+v, want an active tenant with no deficit", tenant)
	}
	if stats := s.Stats(); stats.Tenants != 1 || stats.Active != 1 || stats.Queued != 0 {
		t.Fatalf("stats = %+v, want one active tenant", stats)
	}
}

func TestConfigureReplacesDeficitLimits(t *testing.T) {
	s := impl.NewDeficitScheduler(testDeficitConfig())
	cfg := impl.DeficitConfig{MaxTenants: 8, MaxQueued: 16, Quantum: 2}
	if err := s.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := s.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	mustAddTenant(t, s, "cfg", 1)
	mustEnqueue(t, s, "cfg", "item-cfg")
}

func TestConfigureRejectsInvalidLimits(t *testing.T) {
	s := impl.NewDeficitScheduler(testDeficitConfig())
	cases := []impl.DeficitConfig{
		{MaxTenants: 0, MaxQueued: 4, Quantum: 1},
		{MaxTenants: 2, MaxQueued: 0, Quantum: 1},
		{MaxTenants: 2, MaxQueued: 4, Quantum: 0},
	}
	for i, cfg := range cases {
		if err := s.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d error = %v, want ErrInvalidArgument", i, err)
		}
	}
}

func TestAddTenantRecordsWeight(t *testing.T) {
	s := impl.NewDeficitScheduler(testDeficitConfig())
	mustAddTenant(t, s, "beta", 2)
	stored, ok := s.Tenant("beta")
	if !ok || stored.Weight != 2 || stored.State != impl.TenantActive {
		t.Fatalf("tenant = %+v/%v, want the active tenant", stored, ok)
	}
	if tenants := s.Tenants(); len(tenants) != 1 || tenants[0].ID != "beta" {
		t.Fatalf("Tenants = %+v, want the single tenant", tenants)
	}
	if _, err := s.AddTenant("beta", 1); !errors.Is(err, impl.ErrTenantExists) {
		t.Fatalf("duplicate tenant error = %v, want ErrTenantExists", err)
	}
}

func TestEnqueueAddsQueuedItem(t *testing.T) {
	s := impl.NewDeficitScheduler(testDeficitConfig())
	mustAddTenant(t, s, "gamma", 1)
	item := mustEnqueue(t, s, "gamma", "item-1")
	if item.ID != "item-1" || item.Tenant != "gamma" || item.State != impl.ItemQueued {
		t.Fatalf("item = %+v, want a queued item", item)
	}
	if got := s.Pending("gamma"); got != 1 {
		t.Fatalf("Pending = %d, want 1", got)
	}
	if _, err := s.Enqueue("gamma", "item-1"); !errors.Is(err, impl.ErrItemExists) {
		t.Fatalf("duplicate item error = %v, want ErrItemExists", err)
	}
}

func TestScheduleServesOldestItem(t *testing.T) {
	s := impl.NewDeficitScheduler(testDeficitConfig())
	mustAddTenant(t, s, "delta", 1)
	mustEnqueue(t, s, "delta", "item-1")
	mustEnqueue(t, s, "delta", "item-2")
	served, err := s.Schedule()
	if err != nil {
		t.Fatalf("Schedule failed: %v", err)
	}
	if served.ID != "item-1" || served.State != impl.ItemServed {
		t.Fatalf("item = %+v, want the oldest item served", served)
	}
	if got := s.Pending("delta"); got != 1 {
		t.Fatalf("Pending = %d, want 1", got)
	}
	if stats := s.Stats(); stats.Served != 1 {
		t.Fatalf("stats = %+v, want one served item", stats)
	}
}

func TestWeightedShareUsesDeficit(t *testing.T) {
	s := impl.NewDeficitScheduler(testDeficitConfig())
	mustAddTenant(t, s, "heavy", 3)
	mustAddTenant(t, s, "light", 1)
	for i := 1; i <= 3; i++ {
		mustEnqueue(t, s, "heavy", fmt.Sprintf("h-%d", i))
		mustEnqueue(t, s, "light", fmt.Sprintf("l-%d", i))
	}
	want := []string{"heavy", "light", "heavy", "heavy"}
	for i, tenantID := range want {
		served, err := s.Schedule()
		if err != nil {
			t.Fatalf("Schedule %d failed: %v", i, err)
		}
		if served.Tenant != tenantID {
			t.Fatalf("schedule %d = %+v, want tenant %s", i, served, tenantID)
		}
	}
	if stats := s.Stats(); stats.Served != 4 || stats.Rounds != 1 {
		t.Fatalf("stats = %+v, want one weighted round", stats)
	}
}

func TestScheduleContinuesAfterRound(t *testing.T) {
	s := impl.NewDeficitScheduler(testDeficitConfig())
	mustAddTenant(t, s, "heavy", 3)
	mustAddTenant(t, s, "light", 1)
	for i := 1; i <= 3; i++ {
		mustEnqueue(t, s, "heavy", fmt.Sprintf("h-%d", i))
		mustEnqueue(t, s, "light", fmt.Sprintf("l-%d", i))
	}
	for i := 0; i < 4; i++ {
		if _, err := s.Schedule(); err != nil {
			t.Fatalf("Schedule %d failed: %v", i, err)
		}
	}
	served, err := s.Schedule()
	if err != nil {
		t.Fatalf("Schedule after round failed: %v", err)
	}
	if served.Tenant != "light" || served.ID != "l-2" {
		t.Fatalf("item = %+v, want the next light item", served)
	}
}

func TestPausedTenantRejectsEnqueueAndIsSkipped(t *testing.T) {
	s := impl.NewDeficitScheduler(testDeficitConfig())
	mustAddTenant(t, s, "paused", 1)
	mustAddTenant(t, s, "active", 1)
	mustEnqueue(t, s, "active", "a-1")
	mustEnqueue(t, s, "active", "a-2")
	if _, err := s.PauseTenant("paused"); err != nil {
		t.Fatalf("PauseTenant failed: %v", err)
	}
	if _, err := s.Enqueue("paused", "p-1"); !errors.Is(err, impl.ErrTenantPaused) {
		t.Fatalf("paused enqueue error = %v, want ErrTenantPaused", err)
	}
	for i := 0; i < 2; i++ {
		served, err := s.Schedule()
		if err != nil {
			t.Fatalf("Schedule %d failed: %v", i, err)
		}
		if served.Tenant != "active" {
			t.Fatalf("item = %+v, want the active tenant served", served)
		}
	}
	if _, err := s.ResumeTenant("paused"); err != nil {
		t.Fatalf("ResumeTenant failed: %v", err)
	}
	mustEnqueue(t, s, "paused", "p-1")
}

func TestUnknownTenantAndItemRejected(t *testing.T) {
	s := impl.NewDeficitScheduler(testDeficitConfig())
	if _, err := s.Enqueue("missing", "item"); !errors.Is(err, impl.ErrTenantNotFound) {
		t.Fatalf("unknown tenant error = %v, want ErrTenantNotFound", err)
	}
	if _, err := s.SetWeight("missing", 1); !errors.Is(err, impl.ErrTenantNotFound) {
		t.Fatalf("unknown weight error = %v, want ErrTenantNotFound", err)
	}
	if _, ok := s.Item("missing"); ok {
		t.Fatalf("Item(missing) = true, want false")
	}
	if _, err := s.Schedule(); !errors.Is(err, impl.ErrNoItem) {
		t.Fatalf("empty schedule error = %v, want ErrNoItem", err)
	}
}

func TestTenantCapEnforced(t *testing.T) {
	cfg := testDeficitConfig()
	cfg.MaxTenants = 2
	s := impl.NewDeficitScheduler(cfg)
	mustAddTenant(t, s, "t1", 1)
	mustAddTenant(t, s, "t2", 1)
	if _, err := s.AddTenant("t3", 1); !errors.Is(err, impl.ErrTenantCap) {
		t.Fatalf("tenant cap error = %v, want ErrTenantCap", err)
	}
	if got := s.Stats().Tenants; got != 2 {
		t.Fatalf("Tenants = %d, want 2", got)
	}
}

func TestQueueCapEnforced(t *testing.T) {
	cfg := testDeficitConfig()
	cfg.MaxQueued = 2
	s := impl.NewDeficitScheduler(cfg)
	mustAddTenant(t, s, "t1", 1)
	mustEnqueue(t, s, "t1", "i1")
	mustEnqueue(t, s, "t1", "i2")
	if _, err := s.Enqueue("t1", "i3"); !errors.Is(err, impl.ErrQueueCap) {
		t.Fatalf("queue cap error = %v, want ErrQueueCap", err)
	}
	if got := s.Pending("t1"); got != 2 {
		t.Fatalf("Pending = %d, want 2", got)
	}
}

func TestSetWeightValidatesRange(t *testing.T) {
	s := impl.NewDeficitScheduler(testDeficitConfig())
	mustAddTenant(t, s, "weighted", 1)
	updated, err := s.SetWeight("weighted", 4)
	if err != nil {
		t.Fatalf("SetWeight failed: %v", err)
	}
	if updated.Weight != 4 {
		t.Fatalf("tenant = %+v, want weight 4", updated)
	}
	if _, err := s.SetWeight("weighted", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero weight error = %v, want ErrInvalidArgument", err)
	}
	if err := s.SetQuantum(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero quantum error = %v, want ErrInvalidArgument", err)
	}
}

func TestSnapshotRestoresDeficitsAndCursor(t *testing.T) {
	s := impl.NewDeficitScheduler(testDeficitConfig())
	mustAddTenant(t, s, "heavy", 3)
	mustAddTenant(t, s, "light", 1)
	for i := 1; i <= 3; i++ {
		mustEnqueue(t, s, "heavy", fmt.Sprintf("h-%d", i))
		mustEnqueue(t, s, "light", fmt.Sprintf("l-%d", i))
	}
	if _, err := s.Schedule(); err != nil {
		t.Fatalf("first Schedule failed: %v", err)
	}
	if _, err := s.Schedule(); err != nil {
		t.Fatalf("second Schedule failed: %v", err)
	}
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewDeficitScheduler(testDeficitConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	heavy, ok := restored.Tenant("heavy")
	if !ok || heavy.Deficit != 2 || heavy.Sent != 1 {
		t.Fatalf("restored tenant = %+v/%v, want carried deficit 2", heavy, ok)
	}
	for i, want := range []string{"h-2", "h-3"} {
		served, err := restored.Schedule()
		if err != nil {
			t.Fatalf("Schedule %d after restore failed: %v", i, err)
		}
		if served.ID != want {
			t.Fatalf("served = %+v, want %s", served, want)
		}
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentEnqueueOnDifferentTenants(t *testing.T) {
	cfg := testDeficitConfig()
	cfg.MaxTenants = 16
	cfg.MaxQueued = 16
	s := impl.NewDeficitScheduler(cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		mustAddTenant(t, s, fmt.Sprintf("tenant-%02d", i), 1)
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = s.Enqueue(fmt.Sprintf("tenant-%02d", i), fmt.Sprintf("item-%02d", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("enqueue %d failed: %v", i, err)
		}
	}
	if stats := s.Stats(); stats.Queued != workers {
		t.Fatalf("stats = %+v, want %d queued items", stats, workers)
	}
}
