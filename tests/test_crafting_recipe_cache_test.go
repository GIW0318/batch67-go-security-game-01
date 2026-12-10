package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-crafting-recipe-cache"
)

func testCacheConfig() impl.CacheConfig {
	return impl.CacheConfig{
		MaxRecipes:     64,
		MaxOrders:      64,
		MaterialBudget: 24,
		OrderTTL:       2,
		EvictBudget:    4,
		ReclaimBudget:  4,
		MaxPortions:    3,
		HotHits:        1,
	}
}

func newRecipeCache(t *testing.T) *impl.CraftingRecipeCache {
	t.Helper()
	return impl.NewCraftingRecipeCache(testCacheConfig())
}

func registerRecipe(t *testing.T, cache *impl.CraftingRecipeCache, recipeID, station string, cost int) impl.Recipe {
	t.Helper()
	recipe, err := cache.Register(impl.RecipeRequest{RecipeID: recipeID, Station: station, Cost: cost})
	if err != nil {
		t.Fatalf("Register(%s, %s, %d): %v", recipeID, station, cost, err)
	}
	return recipe
}

func placeOrder(t *testing.T, cache *impl.CraftingRecipeCache, orderID, recipeID, playerID string, portions int) impl.Order {
	t.Helper()
	order, err := cache.Place(impl.OrderRequest{OrderID: orderID, RecipeID: recipeID, PlayerID: playerID, Portions: portions})
	if err != nil {
		t.Fatalf("Place(%s, %s, %s, %d): %v", orderID, recipeID, playerID, portions, err)
	}
	return order
}

func craftOrder(t *testing.T, cache *impl.CraftingRecipeCache, orderID string) impl.Order {
	t.Helper()
	order, err := cache.Craft(orderID)
	if err != nil {
		t.Fatalf("Craft(%s): %v", orderID, err)
	}
	return order
}

func deliverOrder(t *testing.T, cache *impl.CraftingRecipeCache, orderID string) impl.Order {
	t.Helper()
	order, err := cache.Deliver(orderID)
	if err != nil {
		t.Fatalf("Deliver(%s): %v", orderID, err)
	}
	return order
}

func touchRecipe(t *testing.T, cache *impl.CraftingRecipeCache, recipeID string) impl.Recipe {
	t.Helper()
	recipe, err := cache.Touch(recipeID)
	if err != nil {
		t.Fatalf("Touch(%s): %v", recipeID, err)
	}
	return recipe
}

func TestNewCacheReportsEmptyState(t *testing.T) {
	cache := newRecipeCache(t)
	if got := cache.Config(); got != testCacheConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, testCacheConfig())
	}
	if got := cache.Day(); got != 0 {
		t.Fatalf("Day() = %d, want 0 before any advance", got)
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh cache", got)
	}
	if _, ok := cache.Recipe("recipe-1"); ok {
		t.Fatal("Recipe reported a recipe that was never registered")
	}
	if got := cache.Recipes("forge"); len(got) != 0 {
		t.Fatalf("Recipes(forge) = %+v, want no recipes", got)
	}
	if _, ok := cache.Order("order-1"); ok {
		t.Fatal("Order reported an order that was never placed")
	}
	if got := cache.PlayerOrders("alice"); len(got) != 0 {
		t.Fatalf("PlayerOrders(alice) = %+v, want no orders", got)
	}
	if got := cache.Pending("recipe-1"); got != 0 {
		t.Fatalf("Pending(recipe-1) = %d, want 0", got)
	}
	if got := cache.MaterialLeft(); got != testCacheConfig().MaterialBudget {
		t.Fatalf("MaterialLeft() = %d, want the full budget", got)
	}
	if got := cache.MaterialUsed(); got != 0 {
		t.Fatalf("MaterialUsed() = %d, want 0", got)
	}
	stats := cache.Stats()
	if stats.Cached != 0 || stats.Orders != 0 || stats.Reserved != 0 || stats.Crafted != 0 || stats.MaterialUsed != 0 {
		t.Fatalf("Stats() = %+v, want an empty cache", stats)
	}
	if stats.Registered != 0 || stats.Revised != 0 || stats.Dropped != 0 || stats.Evicted != 0 || stats.Placed != 0 {
		t.Fatalf("Stats() = %+v, want zero counters", stats)
	}
	if stats.CraftCount != 0 || stats.Delivered != 0 || stats.Cancelled != 0 || stats.Expired != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want zero activity", stats)
	}
	if stats.Generation != 1 {
		t.Fatalf("Stats().Generation = %d, want 1", stats.Generation)
	}
	first := registerRecipe(t, cache, "recipe-1", "forge", 3)
	if first.RecipeID != "recipe-1" || first.Station != "forge" || first.Cost != 3 {
		t.Fatalf("first recipe = %+v, want recipe-1 at the forge", first)
	}
	if first.Popularity != 0 || first.State != impl.RecipeCached || first.Version != 1 {
		t.Fatalf("first recipe = %+v, want a cached first version", first)
	}
	if first.Sequence != 1 || first.Generation != 1 {
		t.Fatalf("first recipe = %+v, want sequence 1 at generation 1", first)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cache := newRecipeCache(t)
	tight := testCacheConfig()
	tight.MaxRecipes = 2
	tight.MaxPortions = 1
	if err := cache.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := cache.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	registerRecipe(t, cache, "recipe-1", "forge", 3)
	registerRecipe(t, cache, "recipe-2", "forge", 5)
	if _, err := cache.Register(impl.RecipeRequest{RecipeID: "recipe-3", Station: "forge", Cost: 1}); !errors.Is(err, impl.ErrRecipeLimit) {
		t.Fatalf("Register past the configured headroom = %v, want ErrRecipeLimit", err)
	}
	if _, err := cache.Place(impl.OrderRequest{OrderID: "order-1", RecipeID: "recipe-1", PlayerID: "alice", Portions: 2}); !errors.Is(err, impl.ErrPortionLimit) {
		t.Fatalf("Place past the configured portions = %v, want ErrPortionLimit", err)
	}
	order := placeOrder(t, cache, "order-2", "recipe-1", "alice", 1)
	if order.Reserved != 3 {
		t.Fatalf("Place = %+v, want three reserved material units", order)
	}
	stats := cache.Stats()
	if stats.Cached != 2 || stats.Registered != 2 || stats.Placed != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want two recipes, one order and two rejections", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cache := newRecipeCache(t)
	base := cache.Config()
	invalid := []impl.CacheConfig{
		{MaxRecipes: 0, MaxOrders: 64, MaterialBudget: 24, OrderTTL: 2, EvictBudget: 4, ReclaimBudget: 4, MaxPortions: 3, HotHits: 1},
		{MaxRecipes: 64, MaxOrders: 0, MaterialBudget: 24, OrderTTL: 2, EvictBudget: 4, ReclaimBudget: 4, MaxPortions: 3, HotHits: 1},
		{MaxRecipes: 64, MaxOrders: 64, MaterialBudget: 0, OrderTTL: 2, EvictBudget: 4, ReclaimBudget: 4, MaxPortions: 3, HotHits: 1},
		{MaxRecipes: 64, MaxOrders: 64, MaterialBudget: 24, OrderTTL: 0, EvictBudget: 4, ReclaimBudget: 4, MaxPortions: 3, HotHits: 1},
		{MaxRecipes: 64, MaxOrders: 64, MaterialBudget: 24, OrderTTL: 2, EvictBudget: 0, ReclaimBudget: 4, MaxPortions: 3, HotHits: 1},
		{MaxRecipes: 64, MaxOrders: 64, MaterialBudget: 24, OrderTTL: 2, EvictBudget: 4, ReclaimBudget: 0, MaxPortions: 3, HotHits: 1},
		{MaxRecipes: 64, MaxOrders: 64, MaterialBudget: 24, OrderTTL: 2, EvictBudget: 4, ReclaimBudget: 4, MaxPortions: 0, HotHits: 1},
		{MaxRecipes: 64, MaxOrders: 64, MaterialBudget: 24, OrderTTL: 2, EvictBudget: 4, ReclaimBudget: 4, MaxPortions: 3, HotHits: -1},
	}
	for i, cfg := range invalid {
		if err := cache.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := cache.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
	if err := cache.AdvanceDay(1); err != nil {
		t.Fatalf("AdvanceDay(1): %v", err)
	}
	if got := cache.Day(); got != 1 {
		t.Fatalf("Day() = %d, want 1", got)
	}
	if err := cache.AdvanceDay(0); !errors.Is(err, impl.ErrDayBackwards) {
		t.Fatalf("AdvanceDay(0) = %v, want ErrDayBackwards", err)
	}
	if got := cache.Day(); got != 1 {
		t.Fatalf("Day() after a backwards advance = %d, want 1", got)
	}
}

func TestRegisterCreatesRecipes(t *testing.T) {
	cache := newRecipeCache(t)
	first := registerRecipe(t, cache, "recipe-1", "forge", 3)
	if first.RecipeID != "recipe-1" || first.Station != "forge" || first.Cost != 3 {
		t.Fatalf("first recipe = %+v, want recipe-1 at the forge for three units", first)
	}
	if first.Popularity != 0 || first.State != impl.RecipeCached || first.Version != 1 {
		t.Fatalf("first recipe = %+v, want a cached first version", first)
	}
	if first.Sequence != 1 || first.Generation != 1 {
		t.Fatalf("first recipe = %+v, want sequence 1 at generation 1", first)
	}
	second := registerRecipe(t, cache, "recipe-2", "forge", 5)
	if second.Sequence != 2 {
		t.Fatalf("second recipe = %+v, want sequence 2", second)
	}
	third := registerRecipe(t, cache, "recipe-3", "alchemy", 2)
	if third.Station != "alchemy" {
		t.Fatalf("third recipe = %+v, want the alchemy station", third)
	}
	if _, err := cache.Register(impl.RecipeRequest{RecipeID: "recipe-1", Station: "forge", Cost: 9}); !errors.Is(err, impl.ErrRecipeExists) {
		t.Fatalf("duplicate Register = %v, want ErrRecipeExists", err)
	}
	if got := cache.Recipes("forge"); len(got) != 2 || got[0].RecipeID != "recipe-1" || got[1].RecipeID != "recipe-2" {
		t.Fatalf("Recipes(forge) = %+v, want recipe-1 then recipe-2", got)
	}
	if got := cache.Recipes("alchemy"); len(got) != 1 || got[0].RecipeID != "recipe-3" {
		t.Fatalf("Recipes(alchemy) = %+v, want recipe-3", got)
	}
	if got := cache.Recipes("kitchen"); len(got) != 0 {
		t.Fatalf("Recipes(kitchen) = %+v, want no recipes", got)
	}
	stored, ok := cache.Recipe("recipe-1")
	if !ok || stored.Cost != 3 || stored.Version != 1 {
		t.Fatalf("Recipe(recipe-1) = %+v/%v, want the cached recipe", stored, ok)
	}
	stats := cache.Stats()
	if stats.Cached != 3 || stats.Registered != 3 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want three recipes and one rejection", stats)
	}
}

func TestReviseBumpsRecipeVersion(t *testing.T) {
	cache := newRecipeCache(t)
	registerRecipe(t, cache, "recipe-1", "forge", 3)
	revised, err := cache.Revise("recipe-1", 5)
	if err != nil {
		t.Fatalf("Revise: %v", err)
	}
	if revised.Version != 2 || revised.Cost != 5 || revised.Sequence != 2 {
		t.Fatalf("Revise = %+v, want version 2 costing five units at sequence 2", revised)
	}
	if revised.State != impl.RecipeCached || revised.Popularity != 0 {
		t.Fatalf("Revise = %+v, want the cached recipe untouched otherwise", revised)
	}
	order := placeOrder(t, cache, "order-1", "recipe-1", "alice", 2)
	if order.Reserved != 10 || order.Portions != 2 {
		t.Fatalf("Place after Revise = %+v, want ten reserved units", order)
	}
	revised, err = cache.Revise("recipe-1", 7)
	if err != nil {
		t.Fatalf("second Revise: %v", err)
	}
	if revised.Version != 3 || revised.Cost != 7 {
		t.Fatalf("second Revise = %+v, want version 3 costing seven units", revised)
	}
	if stored, ok := cache.Order("order-1"); !ok || stored.Reserved != 10 {
		t.Fatalf("Order(order-1) = %+v/%v, want the earlier reservation untouched", stored, ok)
	}
	if _, err := cache.Revise("recipe-9", 1); !errors.Is(err, impl.ErrRecipeMissing) {
		t.Fatalf("Revise of an unknown recipe = %v, want ErrRecipeMissing", err)
	}
	if _, err := cache.Revise("recipe-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Revise to a zero cost = %v, want ErrInvalidArgument", err)
	}
	stats := cache.Stats()
	if stats.Revised != 2 || stats.Placed != 1 || stats.MaterialUsed != 10 {
		t.Fatalf("Stats() = %+v, want two revisions and one reservation", stats)
	}
}

func TestPlaceReservesMaterial(t *testing.T) {
	cache := newRecipeCache(t)
	registerRecipe(t, cache, "recipe-1", "forge", 3)
	first := placeOrder(t, cache, "order-1", "recipe-1", "alice", 2)
	if first.OrderID != "order-1" || first.RecipeID != "recipe-1" || first.PlayerID != "alice" {
		t.Fatalf("first order = %+v, want order-1 for alice", first)
	}
	if first.Portions != 2 || first.Reserved != 6 || first.State != impl.OrderReserved {
		t.Fatalf("first order = %+v, want a reservation of six units", first)
	}
	if first.Expires != 2 || first.Sequence != 1 || first.Generation != 1 {
		t.Fatalf("first order = %+v, want expiry 2 at sequence 1", first)
	}
	if _, err := cache.Place(impl.OrderRequest{OrderID: "order-1", RecipeID: "recipe-1", PlayerID: "bob", Portions: 1}); !errors.Is(err, impl.ErrOrderExists) {
		t.Fatalf("duplicate Place = %v, want ErrOrderExists", err)
	}
	if _, err := cache.Place(impl.OrderRequest{OrderID: "order-2", RecipeID: "recipe-9", PlayerID: "bob", Portions: 1}); !errors.Is(err, impl.ErrRecipeMissing) {
		t.Fatalf("Place against an unknown recipe = %v, want ErrRecipeMissing", err)
	}
	if _, err := cache.Place(impl.OrderRequest{OrderID: "order-2", RecipeID: "recipe-1", PlayerID: "bob", Portions: 0}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Place with zero portions = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.Place(impl.OrderRequest{OrderID: "order-2", RecipeID: "recipe-1", PlayerID: "bob", Portions: 4}); !errors.Is(err, impl.ErrPortionLimit) {
		t.Fatalf("Place past the portion limit = %v, want ErrPortionLimit", err)
	}
	placeOrder(t, cache, "order-2", "recipe-1", "alice", 3)
	placeOrder(t, cache, "order-3", "recipe-1", "bob", 3)
	if _, err := cache.Place(impl.OrderRequest{OrderID: "order-4", RecipeID: "recipe-1", PlayerID: "bob", Portions: 1}); !errors.Is(err, impl.ErrMaterialBudget) {
		t.Fatalf("Place past the shared material budget = %v, want ErrMaterialBudget", err)
	}
	if got := cache.MaterialLeft(); got != 0 {
		t.Fatalf("MaterialLeft() = %d, want the whole budget reserved", got)
	}
	if got := cache.MaterialUsed(); got != 24 {
		t.Fatalf("MaterialUsed() = %d, want 24", got)
	}
	if got := cache.Pending("recipe-1"); got != 3 {
		t.Fatalf("Pending(recipe-1) = %d, want 3", got)
	}
	if got := cache.PlayerOrders("alice"); len(got) != 2 {
		t.Fatalf("PlayerOrders(alice) has %d orders, want 2", len(got))
	}
	if got := cache.PlayerOrders("bob"); len(got) != 1 {
		t.Fatalf("PlayerOrders(bob) has %d orders, want 1", len(got))
	}
	stats := cache.Stats()
	if stats.Cached != 1 || stats.Orders != 3 || stats.Reserved != 3 || stats.Placed != 3 {
		t.Fatalf("Stats() = %+v, want three placed reservations", stats)
	}
	if stats.MaterialUsed != 24 || stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want the full budget used and five rejections", stats)
	}
}

func TestCraftAndDeliverOrder(t *testing.T) {
	cache := newRecipeCache(t)
	registerRecipe(t, cache, "recipe-1", "forge", 2)
	placeOrder(t, cache, "order-1", "recipe-1", "alice", 3)
	crafted := craftOrder(t, cache, "order-1")
	if crafted.State != impl.OrderCrafted || crafted.Reserved != 6 || crafted.Portions != 3 {
		t.Fatalf("Craft = %+v, want a crafted order holding six reserved units", crafted)
	}
	if _, err := cache.Craft("order-1"); !errors.Is(err, impl.ErrOrderState) {
		t.Fatalf("repeated Craft = %v, want ErrOrderState", err)
	}
	delivered := deliverOrder(t, cache, "order-1")
	if delivered.State != impl.OrderDelivered {
		t.Fatalf("Deliver = %+v, want a delivered order", delivered)
	}
	if _, err := cache.Deliver("order-1"); !errors.Is(err, impl.ErrOrderState) {
		t.Fatalf("repeated Deliver = %v, want ErrOrderState", err)
	}
	if got := cache.MaterialLeft(); got != 18 {
		t.Fatalf("MaterialLeft() = %d, want 18 after six units were spent", got)
	}
	if got := cache.MaterialUsed(); got != 6 {
		t.Fatalf("MaterialUsed() = %d, want 6", got)
	}
	if got := cache.Pending("recipe-1"); got != 0 {
		t.Fatalf("Pending(recipe-1) = %d, want 0 after crafting", got)
	}
	stats := cache.Stats()
	if stats.Crafted != 0 || stats.CraftCount != 1 || stats.Delivered != 1 {
		t.Fatalf("Stats() = %+v, want one crafted and one delivered order", stats)
	}
	if stats.Reserved != 0 || stats.Orders != 0 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want no live order and two rejections", stats)
	}
}

func TestCancelReturnsMaterial(t *testing.T) {
	cache := newRecipeCache(t)
	registerRecipe(t, cache, "recipe-1", "forge", 4)
	placeOrder(t, cache, "order-1", "recipe-1", "alice", 2)
	if got := cache.MaterialUsed(); got != 8 {
		t.Fatalf("MaterialUsed() = %d, want 8", got)
	}
	if err := cache.Cancel("order-1"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	stored, ok := cache.Order("order-1")
	if !ok || stored.State != impl.OrderCancelled || stored.Reserved != 8 {
		t.Fatalf("Order(order-1) after Cancel = %+v/%v, want a cancelled reservation", stored, ok)
	}
	if got := cache.MaterialLeft(); got != 24 {
		t.Fatalf("MaterialLeft() after Cancel = %d, want the whole budget", got)
	}
	if got := cache.MaterialUsed(); got != 0 {
		t.Fatalf("MaterialUsed() after Cancel = %d, want 0", got)
	}
	if err := cache.Cancel("order-1"); !errors.Is(err, impl.ErrOrderState) {
		t.Fatalf("repeated Cancel = %v, want ErrOrderState", err)
	}
	if _, err := cache.Deliver("order-1"); !errors.Is(err, impl.ErrOrderState) {
		t.Fatalf("Deliver of a cancelled order = %v, want ErrOrderState", err)
	}
	if _, err := cache.Craft("order-1"); !errors.Is(err, impl.ErrOrderState) {
		t.Fatalf("Craft of a cancelled order = %v, want ErrOrderState", err)
	}
	if got := cache.PlayerOrders("alice"); len(got) != 1 || got[0].State != impl.OrderCancelled {
		t.Fatalf("PlayerOrders(alice) = %+v, want one cancelled order", got)
	}
	stats := cache.Stats()
	if stats.Cancelled != 1 || stats.Rejected != 3 || stats.MaterialUsed != 0 {
		t.Fatalf("Stats() = %+v, want one cancellation and three rejections", stats)
	}
}

func TestReclaimExpiresStaleReservations(t *testing.T) {
	cache := newRecipeCache(t)
	registerRecipe(t, cache, "recipe-1", "forge", 2)
	placeOrder(t, cache, "order-1", "recipe-1", "alice", 1)
	placeOrder(t, cache, "order-2", "recipe-1", "bob", 1)
	placeOrder(t, cache, "order-3", "recipe-1", "carol", 1)
	if got := cache.MaterialUsed(); got != 6 {
		t.Fatalf("MaterialUsed() = %d, want 6", got)
	}
	if err := cache.AdvanceDay(2); err != nil {
		t.Fatalf("AdvanceDay(2): %v", err)
	}
	report, err := cache.Reclaim(2)
	if err != nil {
		t.Fatalf("Reclaim(2): %v", err)
	}
	if report.Day != 2 || report.Examined != 3 || report.Reclaimed != 3 || report.Retained != 0 {
		t.Fatalf("Reclaim(2) = %+v, want three reclaimed reservations", report)
	}
	if report.BudgetLeft != 1 {
		t.Fatalf("Reclaim(2).BudgetLeft = %d, want 1", report.BudgetLeft)
	}
	for _, orderID := range []string{"order-1", "order-2", "order-3"} {
		stored, ok := cache.Order(orderID)
		if !ok || stored.State != impl.OrderExpired {
			t.Fatalf("Order(%s) = %+v/%v, want an expired reservation", orderID, stored, ok)
		}
	}
	if got := cache.MaterialLeft(); got != 24 {
		t.Fatalf("MaterialLeft() after Reclaim = %d, want the whole budget", got)
	}
	if got := cache.MaterialUsed(); got != 0 {
		t.Fatalf("MaterialUsed() after Reclaim = %d, want 0", got)
	}
	if got := cache.Pending("recipe-1"); got != 0 {
		t.Fatalf("Pending(recipe-1) = %d, want 0", got)
	}
	stats := cache.Stats()
	if stats.Expired != 3 || stats.Orders != 0 || stats.MaterialUsed != 0 {
		t.Fatalf("Stats() = %+v, want three expired reservations", stats)
	}
}

func TestRegisterRejectsInvalidRequest(t *testing.T) {
	cfg := testCacheConfig()
	cfg.MaxRecipes = 2
	cache := impl.NewCraftingRecipeCache(cfg)
	cases := []impl.RecipeRequest{
		{RecipeID: "", Station: "forge", Cost: 3},
		{RecipeID: "recipe-1", Station: "", Cost: 3},
		{RecipeID: "recipe-1", Station: "forge", Cost: 0},
	}
	for i, req := range cases {
		if _, err := cache.Register(req); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Register(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	registerRecipe(t, cache, "recipe-1", "forge", 3)
	registerRecipe(t, cache, "recipe-2", "forge", 5)
	if _, err := cache.Register(impl.RecipeRequest{RecipeID: "recipe-3", Station: "forge", Cost: 1}); !errors.Is(err, impl.ErrRecipeLimit) {
		t.Fatalf("Register past the recipe headroom = %v, want ErrRecipeLimit", err)
	}
	if _, err := cache.Register(impl.RecipeRequest{RecipeID: "recipe-1", Station: "alchemy", Cost: 1}); !errors.Is(err, impl.ErrRecipeExists) {
		t.Fatalf("duplicate Register = %v, want ErrRecipeExists", err)
	}
	stats := cache.Stats()
	if stats.Cached != 2 || stats.Registered != 2 || stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want two recipes and five rejections", stats)
	}
}

func TestPlaceRejectsUnknownAndOverBudget(t *testing.T) {
	cache := newRecipeCache(t)
	registerRecipe(t, cache, "recipe-1", "forge", 10)
	if _, err := cache.Place(impl.OrderRequest{OrderID: "order-1", RecipeID: "recipe-9", PlayerID: "alice", Portions: 1}); !errors.Is(err, impl.ErrRecipeMissing) {
		t.Fatalf("Place against an unknown recipe = %v, want ErrRecipeMissing", err)
	}
	if _, err := cache.Place(impl.OrderRequest{OrderID: "order-1", RecipeID: "recipe-1", PlayerID: "", Portions: 1}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Place for an empty player = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.Place(impl.OrderRequest{OrderID: "order-1", RecipeID: "recipe-1", PlayerID: "alice", Portions: 3}); !errors.Is(err, impl.ErrMaterialBudget) {
		t.Fatalf("Place past the shared budget = %v, want ErrMaterialBudget", err)
	}
	if _, err := cache.Place(impl.OrderRequest{OrderID: "order-1", RecipeID: "recipe-1", PlayerID: "alice", Portions: 0}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Place with zero portions = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.Place(impl.OrderRequest{OrderID: "order-1", RecipeID: "recipe-1", PlayerID: "alice", Portions: 4}); !errors.Is(err, impl.ErrPortionLimit) {
		t.Fatalf("Place past the portion limit = %v, want ErrPortionLimit", err)
	}
	if _, ok := cache.Order("order-1"); ok {
		t.Fatal("Order(order-1) reports an order whose placement was rejected")
	}
	if got := cache.MaterialLeft(); got != 24 {
		t.Fatalf("MaterialLeft() = %d, want the budget untouched", got)
	}
	if got := cache.PlayerOrders("alice"); len(got) != 0 {
		t.Fatalf("PlayerOrders(alice) = %+v, want no orders", got)
	}
	stats := cache.Stats()
	if stats.Placed != 0 || stats.Orders != 0 || stats.MaterialUsed != 0 || stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want five rejections and no reservations", stats)
	}
}

func TestDropRejectsPendingOrders(t *testing.T) {
	cache := newRecipeCache(t)
	registerRecipe(t, cache, "recipe-1", "forge", 3)
	placeOrder(t, cache, "order-1", "recipe-1", "alice", 1)
	if err := cache.Drop("recipe-1"); !errors.Is(err, impl.ErrRecipeBusy) {
		t.Fatalf("Drop with a reserved order = %v, want ErrRecipeBusy", err)
	}
	stored, ok := cache.Recipe("recipe-1")
	if !ok || stored.State != impl.RecipeCached {
		t.Fatalf("Recipe(recipe-1) after a rejected Drop = %+v/%v, want the cached recipe", stored, ok)
	}
	craftOrder(t, cache, "order-1")
	if err := cache.Drop("recipe-1"); err != nil {
		t.Fatalf("Drop after crafting: %v", err)
	}
	stored, ok = cache.Recipe("recipe-1")
	if !ok || stored.State != impl.RecipeDropped {
		t.Fatalf("Recipe(recipe-1) after Drop = %+v/%v, want a dropped record", stored, ok)
	}
	if _, err := cache.Place(impl.OrderRequest{OrderID: "order-2", RecipeID: "recipe-1", PlayerID: "bob", Portions: 1}); !errors.Is(err, impl.ErrRecipeState) {
		t.Fatalf("Place against a dropped recipe = %v, want ErrRecipeState", err)
	}
	if err := cache.Drop("recipe-1"); !errors.Is(err, impl.ErrRecipeState) {
		t.Fatalf("repeated Drop = %v, want ErrRecipeState", err)
	}
	if got := cache.Recipes("forge"); len(got) != 0 {
		t.Fatalf("Recipes(forge) = %+v, want no cached recipes", got)
	}
	stats := cache.Stats()
	if stats.Dropped != 1 || stats.Rejected != 2 || stats.Cached != 0 {
		t.Fatalf("Stats() = %+v, want one dropped recipe and two rejections", stats)
	}
}

func TestEvictStaysWithinBudget(t *testing.T) {
	cfg := testCacheConfig()
	cfg.MaxRecipes = 10
	cfg.EvictBudget = 2
	cache := impl.NewCraftingRecipeCache(cfg)
	for i := 0; i < 6; i++ {
		registerRecipe(t, cache, fmt.Sprintf("recipe-%d", i), "forge", 1)
	}
	touchRecipe(t, cache, "recipe-0")
	touchRecipe(t, cache, "recipe-1")
	evicted := 0
	rounds := 0
	for evicted < 4 && rounds < 5 {
		report, err := cache.Evict()
		if err != nil {
			t.Fatalf("Evict round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.EvictBudget {
			t.Fatalf("Evict round %d examined %d recipes, want at most %d", rounds, report.Examined, cfg.EvictBudget)
		}
		if report.Evicted > report.Examined || report.Retained != report.Examined-report.Evicted {
			t.Fatalf("Evict round %d = %+v, want consistent counts", rounds, report)
		}
		if report.BudgetLeft != cfg.EvictBudget-report.Examined {
			t.Fatalf("Evict round %d left %d records of budget, want %d", rounds, report.BudgetLeft, cfg.EvictBudget-report.Examined)
		}
		evicted += report.Evicted
		rounds++
	}
	if evicted != 4 {
		t.Fatalf("evicted %d cold recipes over %d passes, want 4", evicted, rounds)
	}
	if rounds != 3 {
		t.Fatalf("four cold recipes were evicted in %d passes, want 3 bounded passes", rounds)
	}
	if got := cache.Recipes("forge"); len(got) != 2 {
		t.Fatalf("Recipes(forge) has %d recipes, want the two hot recipes", len(got))
	}
	if _, err := cache.Touch("recipe-2"); !errors.Is(err, impl.ErrRecipeState) {
		t.Fatalf("Touch of an evicted recipe = %v, want ErrRecipeState", err)
	}
	if got := cache.Popular(2); len(got) != 2 || got[0].RecipeID != "recipe-0" || got[1].RecipeID != "recipe-1" {
		t.Fatalf("Popular(2) = %+v, want the two hot recipes in order", got)
	}
	if got := cache.Popular(0); len(got) != 0 {
		t.Fatalf("Popular(0) = %+v, want no recipes", got)
	}
	stats := cache.Stats()
	if stats.Evicted != 4 || stats.Cached != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want four evictions and two cached recipes", stats)
	}
}

func TestCheckpointRestoresCache(t *testing.T) {
	cache := newRecipeCache(t)
	registerRecipe(t, cache, "recipe-1", "forge", 3)
	if _, err := cache.Revise("recipe-1", 5); err != nil {
		t.Fatalf("Revise: %v", err)
	}
	touchRecipe(t, cache, "recipe-1")
	touchRecipe(t, cache, "recipe-1")
	placeOrder(t, cache, "order-1", "recipe-1", "alice", 2)
	craftOrder(t, cache, "order-1")
	placeOrder(t, cache, "order-2", "recipe-1", "bob", 1)
	data, err := cache.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewCraftingRecipeCache(impl.CacheConfig{
		MaxRecipes:     2,
		MaxOrders:      2,
		MaterialBudget: 99,
		OrderTTL:       9,
		EvictBudget:    1,
		ReclaimBudget:  1,
		MaxPortions:    1,
		HotHits:        0,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != testCacheConfig() {
		t.Fatalf("Config() after restore = %+v, want the checkpointed bounds", got)
	}
	if got := fresh.Day(); got != 0 {
		t.Fatalf("Day() after restore = %d, want 0", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	recipe, ok := fresh.Recipe("recipe-1")
	if !ok || recipe.Version != 2 || recipe.Cost != 5 || recipe.Popularity != 2 {
		t.Fatalf("Recipe(recipe-1) after restore = %+v/%v, want version 2 with two hits", recipe, ok)
	}
	crafted, ok := fresh.Order("order-1")
	if !ok || crafted.State != impl.OrderCrafted || crafted.Reserved != 10 {
		t.Fatalf("Order(order-1) after restore = %+v/%v, want a crafted order", crafted, ok)
	}
	reserved, ok := fresh.Order("order-2")
	if !ok || reserved.State != impl.OrderReserved || reserved.Reserved != 5 {
		t.Fatalf("Order(order-2) after restore = %+v/%v, want a live reservation", reserved, ok)
	}
	if got := fresh.MaterialUsed(); got != 15 {
		t.Fatalf("MaterialUsed() after restore = %d, want 15", got)
	}
	if got := fresh.MaterialLeft(); got != 9 {
		t.Fatalf("MaterialLeft() after restore = %d, want 9", got)
	}
	if got := fresh.Pending("recipe-1"); got != 1 {
		t.Fatalf("Pending(recipe-1) after restore = %d, want 1", got)
	}
	continued := placeOrder(t, fresh, "order-3", "recipe-1", "bob", 1)
	if continued.Reserved != 5 {
		t.Fatalf("Place after restore = %+v, want five reserved units", continued)
	}
}

func TestParallelPlacesForSeparateOrders(t *testing.T) {
	cache := newRecipeCache(t)
	registerRecipe(t, cache, "recipe-1", "forge", 2)
	const orders = 6
	var wg sync.WaitGroup
	results := make(chan impl.Order, orders)
	failures := make(chan error, orders)
	for i := 0; i < orders; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			order, err := cache.Place(impl.OrderRequest{
				OrderID:  fmt.Sprintf("order-%d", index),
				RecipeID: "recipe-1",
				PlayerID: fmt.Sprintf("player-%d", index),
				Portions: 1,
			})
			if err != nil {
				failures <- err
				return
			}
			results <- order
		}(i)
	}
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Fatalf("Place: %v", err)
	}
	seen := make(map[string]bool)
	for order := range results {
		if order.State != impl.OrderReserved || order.Reserved != 2 {
			t.Fatalf("parallel order = %+v, want a reservation of two units", order)
		}
		if seen[order.OrderID] {
			t.Fatalf("duplicate order identifier %s", order.OrderID)
		}
		seen[order.OrderID] = true
	}
	if len(seen) != orders {
		t.Fatalf("collected %d orders, want %d", len(seen), orders)
	}
	if got := cache.MaterialUsed(); got != 12 {
		t.Fatalf("MaterialUsed() = %d, want 12", got)
	}
	if got := cache.MaterialLeft(); got != 12 {
		t.Fatalf("MaterialLeft() = %d, want 12", got)
	}
	if got := cache.Pending("recipe-1"); got != orders {
		t.Fatalf("Pending(recipe-1) = %d, want %d", got, orders)
	}
	stats := cache.Stats()
	if stats.Placed != orders || stats.Orders != orders || stats.Reserved != orders || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want %d live reservations", stats, orders)
	}
}
