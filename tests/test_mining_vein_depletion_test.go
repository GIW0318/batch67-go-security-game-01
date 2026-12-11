package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-mining-vein-depletion"
)

func testMineConfig() impl.MineConfig {
	return impl.MineConfig{
		MaxVeins:      8,
		MaxTier:       5,
		MaxOrePerVein: 1000,
		MaxRisk:       10,
		MaxDepth:      100,
	}
}

func registerTestVein(t *testing.T, l *impl.MineVeinLedger, id, ore string, reserve int64) impl.Vein {
	t.Helper()
	vein, err := l.RegisterVein(id, ore, "owner-1", reserve, 2, 3)
	if err != nil {
		t.Fatalf("RegisterVein(%q) failed: %v", id, err)
	}
	return vein
}

func TestRegisterVeinStartsActive(t *testing.T) {
	l := impl.NewMineVeinLedger(testMineConfig())
	vein := registerTestVein(t, l, "vein-1", "iron", 120)
	if vein.ID != "vein-1" || vein.Ore != "iron" || vein.Owner != "owner-1" ||
		vein.Reserve != 120 || vein.Tier != 2 || vein.Depth != 3 || vein.Risk != 3 ||
		vein.State != impl.VeinActive {
		t.Fatalf("vein = %+v, want an active iron vein with depth risk", vein)
	}
	stored, ok := l.Vein("vein-1")
	if !ok || stored.State != impl.VeinActive || stored.Reserve != 120 {
		t.Fatalf("stored vein = %+v/%v, want the active vein", stored, ok)
	}
	if veins := l.ActiveVeins(); len(veins) != 1 || veins[0] != "vein-1" {
		t.Fatalf("active veins = %v, want only vein-1", veins)
	}
	if stats := l.Stats(); stats.Veins != 1 || stats.Active != 1 || stats.Mined != 0 {
		t.Fatalf("stats = %+v, want one active vein without mining", stats)
	}
}

func TestConfigureReplacesMineBounds(t *testing.T) {
	l := impl.NewMineVeinLedger(testMineConfig())
	cfg := impl.MineConfig{
		MaxVeins:      12,
		MaxTier:       6,
		MaxOrePerVein: 2000,
		MaxRisk:       20,
		MaxDepth:      200,
	}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 12; i++ {
		if _, err := l.RegisterVein(fmt.Sprintf("vein-cfg-%02d", i), "iron", "owner-1", 100, 6, 200); err != nil {
			t.Fatalf("RegisterVein(%d) failed: %v", i, err)
		}
	}
	if stats := l.Stats(); stats.Veins != 12 {
		t.Fatalf("stats = %+v, want twelve veins under the new bounds", stats)
	}
}

func TestRegisterVeinRejectsEmptyAndDuplicate(t *testing.T) {
	l := impl.NewMineVeinLedger(testMineConfig())
	if _, err := l.RegisterVein("", "iron", "owner-1", 100, 2, 3); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty identifier error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.RegisterVein("vein-bad", "", "owner-1", 100, 2, 3); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty ore error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.RegisterVein("vein-bad", "iron", "", 100, 2, 3); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty owner error = %v, want ErrInvalidArgument", err)
	}
	registerTestVein(t, l, "vein-1", "iron", 100)
	if _, err := l.RegisterVein("vein-1", "gold", "owner-2", 50, 1, 1); !errors.Is(err, impl.ErrVeinExists) {
		t.Fatalf("duplicate vein error = %v, want ErrVeinExists", err)
	}
	stored, ok := l.Vein("vein-1")
	if !ok || stored.Ore != "iron" || stored.Reserve != 100 {
		t.Fatalf("vein = %+v/%v, want the original iron vein", stored, ok)
	}
}

func TestMineReducesReserve(t *testing.T) {
	l := impl.NewMineVeinLedger(testMineConfig())
	registerTestVein(t, l, "vein-1", "iron", 120)
	claim, err := l.Mine("vein-1", "alice", 30)
	if err != nil {
		t.Fatalf("Mine failed: %v", err)
	}
	if claim.VeinID != "vein-1" || claim.Miner != "alice" || claim.Quantity != 30 || claim.Collapsed {
		t.Fatalf("claim = %+v, want thirty iron mined by alice", claim)
	}
	if remaining := l.Remaining("vein-1"); remaining != 90 {
		t.Fatalf("remaining = %d, want 90", remaining)
	}
	if mined := l.MinedBy("alice"); mined != 30 {
		t.Fatalf("mined by alice = %d, want 30", mined)
	}
	if total := l.OreTotal("iron"); total != 30 {
		t.Fatalf("iron total = %d, want 30", total)
	}
	if stats := l.Stats(); stats.Mined != 30 {
		t.Fatalf("stats = %+v, want thirty mined", stats)
	}
}

func TestMineCollapsesAtRiskLimit(t *testing.T) {
	cfg := testMineConfig()
	cfg.MaxRisk = 3
	l := impl.NewMineVeinLedger(cfg)
	if _, err := l.RegisterVein("vein-1", "iron", "owner-1", 100, 2, 1); err != nil {
		t.Fatalf("RegisterVein failed: %v", err)
	}
	if _, err := l.Mine("vein-1", "alice", 10); err != nil {
		t.Fatalf("first mine failed: %v", err)
	}
	claim, err := l.Mine("vein-1", "alice", 10)
	if err != nil {
		t.Fatalf("second mine failed: %v", err)
	}
	if !claim.Collapsed {
		t.Fatalf("claim = %+v, want the second mine to collapse the vein", claim)
	}
	stored, ok := l.Vein("vein-1")
	if !ok || stored.State != impl.VeinCollapsed || stored.Risk != 3 {
		t.Fatalf("vein = %+v/%v, want a collapsed vein at risk 3", stored, ok)
	}
	if _, err := l.Mine("vein-1", "bob", 10); !errors.Is(err, impl.ErrVeinClosed) {
		t.Fatalf("mine after collapse error = %v, want ErrVeinClosed", err)
	}
	if stats := l.Stats(); stats.Collapsed != 1 || stats.Mined != 20 {
		t.Fatalf("stats = %+v, want one collapse and twenty mined", stats)
	}
}

func TestMineDepletesVeinAtZero(t *testing.T) {
	l := impl.NewMineVeinLedger(testMineConfig())
	registerTestVein(t, l, "vein-1", "iron", 50)
	claim, err := l.Mine("vein-1", "alice", 50)
	if err != nil {
		t.Fatalf("Mine failed: %v", err)
	}
	if claim.Quantity != 50 || claim.Collapsed {
		t.Fatalf("claim = %+v, want fifty iron mined without collapse", claim)
	}
	stored, ok := l.Vein("vein-1")
	if !ok || stored.State != impl.VeinDepleted || stored.Reserve != 0 {
		t.Fatalf("vein = %+v/%v, want the depleted empty vein", stored, ok)
	}
	if stats := l.Stats(); stats.Depleted != 1 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want one depleted vein", stats)
	}
}

func TestSurveyReportsMinedTotals(t *testing.T) {
	l := impl.NewMineVeinLedger(testMineConfig())
	registerTestVein(t, l, "vein-1", "iron", 100)
	if _, err := l.Mine("vein-1", "alice", 25); err != nil {
		t.Fatalf("first mine failed: %v", err)
	}
	if _, err := l.Mine("vein-1", "bob", 15); err != nil {
		t.Fatalf("second mine failed: %v", err)
	}
	summary, err := l.Survey("vein-1")
	if err != nil {
		t.Fatalf("Survey failed: %v", err)
	}
	if summary.VeinID != "vein-1" || summary.Ore != "iron" || summary.Remaining != 60 || summary.Mined != 40 {
		t.Fatalf("summary = %+v, want 60 remaining and 40 mined", summary)
	}
	if claims := l.Claims("vein-1"); len(claims) != 2 || claims[1].Miner != "bob" {
		t.Fatalf("claims = %+v, want the two claims in order", claims)
	}
	if claims := l.MinerClaims("alice"); len(claims) != 1 || claims[0].Quantity != 25 {
		t.Fatalf("alice claims = %+v, want the single 25 claim", claims)
	}
}

func TestMineRejectsExhaustedVein(t *testing.T) {
	l := impl.NewMineVeinLedger(testMineConfig())
	registerTestVein(t, l, "vein-1", "iron", 20)
	if _, err := l.Mine("vein-1", "alice", 20); err != nil {
		t.Fatalf("Mine failed: %v", err)
	}
	if _, err := l.Mine("vein-1", "bob", 1); !errors.Is(err, impl.ErrVeinClosed) {
		t.Fatalf("mine depleted vein error = %v, want ErrVeinClosed", err)
	}
	if stats := l.Stats(); stats.Mined != 20 {
		t.Fatalf("stats = %+v, want only the original twenty", stats)
	}
	if claims := l.Claims("vein-1"); len(claims) != 1 {
		t.Fatalf("claims = %+v, want the single original claim", claims)
	}
}

func TestMineRejectsUnknownVein(t *testing.T) {
	l := impl.NewMineVeinLedger(testMineConfig())
	if _, err := l.Mine("vein-missing", "alice", 10); !errors.Is(err, impl.ErrVeinNotFound) {
		t.Fatalf("unknown vein error = %v, want ErrVeinNotFound", err)
	}
	if _, err := l.Survey("vein-missing"); !errors.Is(err, impl.ErrVeinNotFound) {
		t.Fatalf("unknown survey error = %v, want ErrVeinNotFound", err)
	}
	if stats := l.Stats(); stats.Mined != 0 || stats.Rejections != 2 {
		t.Fatalf("stats = %+v, want two rejections and no mining", stats)
	}
}

func TestMineRejectsOverReserve(t *testing.T) {
	l := impl.NewMineVeinLedger(testMineConfig())
	registerTestVein(t, l, "vein-1", "iron", 10)
	if _, err := l.Mine("vein-1", "alice", 11); !errors.Is(err, impl.ErrOreShort) {
		t.Fatalf("over reserve error = %v, want ErrOreShort", err)
	}
	if _, err := l.Mine("vein-1", "alice", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero quantity error = %v, want ErrInvalidArgument", err)
	}
	if remaining := l.Remaining("vein-1"); remaining != 10 {
		t.Fatalf("remaining = %d, want the original 10", remaining)
	}
	if claims := l.Claims("vein-1"); len(claims) != 0 {
		t.Fatalf("claims = %+v, want no claim after rejected mines", claims)
	}
}

func TestRegisterVeinEnforcesVeinCap(t *testing.T) {
	cfg := testMineConfig()
	cfg.MaxVeins = 2
	l := impl.NewMineVeinLedger(cfg)
	registerTestVein(t, l, "vein-1", "iron", 100)
	registerTestVein(t, l, "vein-2", "gold", 100)
	if _, err := l.RegisterVein("vein-3", "silver", "owner-1", 100, 1, 1); !errors.Is(err, impl.ErrVeinCap) {
		t.Fatalf("vein cap error = %v, want ErrVeinCap", err)
	}
	if stats := l.Stats(); stats.Veins != 2 {
		t.Fatalf("stats = %+v, want two veins", stats)
	}
	if _, err := l.SealVein("vein-1"); err != nil {
		t.Fatalf("SealVein failed: %v", err)
	}
	if _, err := l.RegisterVein("vein-3", "silver", "owner-1", 100, 1, 1); err != nil {
		t.Fatalf("register after sealing failed: %v", err)
	}
}

func TestRegisterVeinEnforcesReserveAndRangeCaps(t *testing.T) {
	cfg := testMineConfig()
	cfg.MaxOrePerVein = 100
	cfg.MaxTier = 3
	cfg.MaxDepth = 10
	l := impl.NewMineVeinLedger(cfg)
	if _, err := l.RegisterVein("vein-1", "iron", "owner-1", 101, 2, 3); !errors.Is(err, impl.ErrReserveCap) {
		t.Fatalf("reserve cap error = %v, want ErrReserveCap", err)
	}
	if _, err := l.RegisterVein("vein-2", "iron", "owner-1", 100, 4, 3); !errors.Is(err, impl.ErrTierRange) {
		t.Fatalf("tier range error = %v, want ErrTierRange", err)
	}
	if _, err := l.RegisterVein("vein-3", "iron", "owner-1", 100, 2, 11); !errors.Is(err, impl.ErrDepthRange) {
		t.Fatalf("depth range error = %v, want ErrDepthRange", err)
	}
	if _, err := l.RegisterVein("vein-4", "iron", "owner-1", 100, 3, 10); err != nil {
		t.Fatalf("boundary register failed: %v", err)
	}
	if stats := l.Stats(); stats.Veins != 1 {
		t.Fatalf("stats = %+v, want only the boundary vein", stats)
	}
}

func TestSnapshotRestoresReserveAndMinerTotals(t *testing.T) {
	l := impl.NewMineVeinLedger(testMineConfig())
	registerTestVein(t, l, "vein-1", "iron", 100)
	if _, err := l.Mine("vein-1", "alice", 30); err != nil {
		t.Fatalf("first mine failed: %v", err)
	}
	if _, err := l.Mine("vein-1", "alice", 20); err != nil {
		t.Fatalf("second mine failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewMineVeinLedger(testMineConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stored, ok := restored.Vein("vein-1")
	if !ok || stored.Reserve != 50 || stored.State != impl.VeinActive || stored.Risk != 5 {
		t.Fatalf("restored vein = %+v/%v, want 50 reserve at risk 5", stored, ok)
	}
	if mined := restored.MinedBy("alice"); mined != 50 {
		t.Fatalf("mined by alice after restore = %d, want 50", mined)
	}
	if claims := restored.Claims("vein-1"); len(claims) != 2 {
		t.Fatalf("claims after restore = %+v, want the two claims", claims)
	}
	if _, err := restored.Mine("vein-1", "bob", 50); err != nil {
		t.Fatalf("Mine after restore failed: %v", err)
	}
	if stored, ok := restored.Vein("vein-1"); !ok || stored.State != impl.VeinDepleted {
		t.Fatalf("vein after restore and mine = %+v/%v, want depleted", stored, ok)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	l := impl.NewMineVeinLedger(testMineConfig())
	registerTestVein(t, l, "vein-1", "iron", 80)
	if _, err := l.Mine("vein-1", "alice", 20); err != nil {
		t.Fatalf("Mine failed: %v", err)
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
	if err := l.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken snapshot error = %v, want ErrBadSnapshot", err)
	}
	stored, ok := l.Vein("vein-1")
	if !ok || stored.Reserve != 60 || stored.State != impl.VeinActive {
		t.Fatalf("vein after rejected restore = %+v/%v, want the untouched vein", stored, ok)
	}
	if mined := l.MinedBy("alice"); mined != 20 {
		t.Fatalf("mined by alice after rejected restore = %d, want 20", mined)
	}
}

func TestConcurrentDistinctVeinsAreIsolated(t *testing.T) {
	cfg := testMineConfig()
	cfg.MaxVeins = 16
	l := impl.NewMineVeinLedger(cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		registerTestVein(t, l, fmt.Sprintf("vein-%02d", i), "iron", 100)
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = l.Mine(fmt.Sprintf("vein-%02d", i), fmt.Sprintf("miner-%02d", i), 10)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("vein %d failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		if remaining := l.Remaining(fmt.Sprintf("vein-%02d", i)); remaining != 90 {
			t.Fatalf("vein %d remaining = %d, want 90", i, remaining)
		}
	}
	if stats := l.Stats(); stats.Mined != int64(workers*10) {
		t.Fatalf("stats = %+v, want %d mined", stats, workers*10)
	}
}
