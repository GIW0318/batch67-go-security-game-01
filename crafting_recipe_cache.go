package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported while caching recipes and reserving craft materials.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrRecipeExists    = errors.New("recipe already cached")
	ErrRecipeMissing   = errors.New("recipe not found")
	ErrRecipeState     = errors.New("recipe is not in a usable state")
	ErrRecipeLimit     = errors.New("recipe cache is full")
	ErrRecipeBusy      = errors.New("recipe still has reserved orders")
	ErrOrderExists     = errors.New("order already exists")
	ErrOrderMissing    = errors.New("order not found")
	ErrOrderState      = errors.New("order is not in a usable state")
	ErrOrderLimit      = errors.New("order limit reached")
	ErrOrderExpired    = errors.New("order reservation has expired")
	ErrMaterialBudget  = errors.New("material budget exhausted")
	ErrPortionLimit    = errors.New("portions exceed the configured limit")
	ErrDayBackwards    = errors.New("day does not move forward")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Recipe states kept by the cache.
const (
	RecipeCached  = "cached"
	RecipeDropped = "dropped"
)

// Order states kept by the craft ledger.
const (
	OrderReserved  = "reserved"
	OrderCrafted   = "crafted"
	OrderDelivered = "delivered"
	OrderCancelled = "cancelled"
	OrderExpired   = "expired"
)

// CacheConfig bounds one recipe cache and craft ledger.
type CacheConfig struct {
	MaxRecipes     int // cached recipe definitions
	MaxOrders      int // live orders, reserved or crafted
	MaterialBudget int // material units shared by every reservation
	OrderTTL       int // days a reservation stays usable
	EvictBudget    int // recipe records inspected by one eviction pass
	ReclaimBudget  int // order records inspected by one expiry pass
	MaxPortions    int // portions in one order
	HotHits        int // popularity at or above which a recipe stays cached
}

// RecipeRequest asks to cache one recipe definition.
type RecipeRequest struct {
	RecipeID string
	Station  string
	Cost     int
}

// Recipe is the visible record of one cached recipe. The material split
// behind the cost stays inside the cache.
type Recipe struct {
	RecipeID   string
	Station    string
	Cost       int
	Popularity int
	State      string
	Version    uint64
	Sequence   uint64
	Generation uint64
}

// OrderRequest asks to reserve material for one craft order.
type OrderRequest struct {
	OrderID  string
	RecipeID string
	PlayerID string
	Portions int
}

// Order is the visible record of one craft order.
type Order struct {
	OrderID    string
	RecipeID   string
	PlayerID   string
	Portions   int
	Reserved   int
	State      string
	Expires    uint64
	Sequence   uint64
	Generation uint64
}

// EvictReport is the outcome of one bounded eviction pass.
type EvictReport struct {
	Examined   int // cached recipes inspected in this pass
	Evicted    int // recipes moved to the dropped state
	Retained   int // inspected recipes that stayed cached
	BudgetLeft int // records the pass was allowed to inspect but did not
	Generation uint64
}

// ReclaimReport is the outcome of one bounded expiry pass.
type ReclaimReport struct {
	Day        uint64
	Examined   int // order records inspected in this pass
	Reclaimed  int // reservations returned to the material budget
	Retained   int // inspected records that stayed live
	BudgetLeft int // records the pass was allowed to inspect but did not
	Generation uint64
}

// CompactionReport is the outcome of one cache and order compaction.
type CompactionReport struct {
	RecipesBefore  int
	RecipesAfter   int
	OrdersBefore   int
	OrdersAfter    int
	RecipesDropped int // dropped recipe records removed
	OrdersDropped  int // terminal order records removed
	Generation     uint64
}

// CacheStats counts the activity of one cache and craft ledger.
type CacheStats struct {
	Cached       int // cached recipes
	Orders       int // reserved or crafted orders
	Reserved     int // reserved orders
	Crafted      int // crafted orders that are not delivered yet
	MaterialUsed int
	Registered   int64
	Revised      int64
	Dropped      int64
	Evicted      int64
	Placed       int64
	CraftCount   int64
	Delivered    int64
	Cancelled    int64
	Expired      int64
	Rejected     int64
	Generation   uint64
}

const snapshotVersion = 1

// recipeRecord is one recipe plus its internal material split, creation
// order and terminal marker. The material split is never returned.
type recipeRecord struct {
	recipe    Recipe
	materials map[string]int
	order     uint64
	closed    bool
	prev      *recipeRecord
	next      *recipeRecord
}

// orderRecord is one order plus its creation order and terminal marker.
type orderRecord struct {
	order  Order
	number uint64
	closed bool
	prev   *orderRecord
	next   *orderRecord
}

// CraftingRecipeCache arbitrates cached recipes, popularity, the shared
// material budget and craft order reservations over one shared book.
type CraftingRecipeCache struct {
	cfg CacheConfig

	mu                sync.Mutex
	day               uint64
	generation        uint64
	sequence          uint64
	orderSequence     uint64
	materialUsed      int
	recipes           map[string]*recipeRecord
	orders            map[string]*orderRecord
	byStation         map[string][]string
	byPlayer          map[string][]string
	pending           map[string]int
	recipeList        []*recipeRecord
	orderList         []*orderRecord
	cachedHead        *recipeRecord
	cachedTail        *recipeRecord
	reservedHead      *orderRecord
	reservedTail      *orderRecord
	recipeCursor      *recipeRecord
	orderCursor       *orderRecord
	recipeCursorOrder uint64
	orderCursorOrder  uint64
	recipeCount       uint64
	orderCount        uint64
	stats             CacheStats
}

// NewCraftingRecipeCache builds a usable, empty cache with the given bounds.
// The cache starts at day 0 and generation 1.
func NewCraftingRecipeCache(cfg CacheConfig) *CraftingRecipeCache {
	return &CraftingRecipeCache{
		cfg:        cfg,
		generation: 1,
		recipes:    make(map[string]*recipeRecord),
		orders:     make(map[string]*orderRecord),
		byStation:  make(map[string][]string),
		byPlayer:   make(map[string][]string),
		pending:    make(map[string]int),
		stats:      CacheStats{Generation: 1},
	}
}

// Config returns the bounds the cache was built with.
func (c *CraftingRecipeCache) Config() CacheConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces the bounds, advances the generation and leaves every
// cached recipe and live order in place. Invalid bounds are rejected
// unchanged.
func (c *CraftingRecipeCache) Configure(cfg CacheConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !validCacheConfig(cfg) {
		return c.rejectLocked(ErrInvalidArgument)
	}
	c.cfg = cfg
	c.generation++
	c.stats.Generation = c.generation
	return nil
}

// Day reports the current ledger day.
func (c *CraftingRecipeCache) Day() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.day
}

// AdvanceDay moves the ledger to a day that is not earlier than the current
// one.
func (c *CraftingRecipeCache) AdvanceDay(day uint64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if day < c.day {
		return c.rejectLocked(ErrDayBackwards)
	}
	c.day = day
	return nil
}

// Generation reports the current book generation. Configure advances it.
func (c *CraftingRecipeCache) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// Register caches one recipe definition with version one and popularity
// zero. The identifier must be new, the station must be set, the cost must be
// positive and the recipe headroom must not be exhausted.
func (c *CraftingRecipeCache) Register(req RecipeRequest) (Recipe, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if blankIdentifier(req.RecipeID) || blankIdentifier(req.Station) || req.Cost <= 0 {
		return Recipe{}, c.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := c.recipes[req.RecipeID]; exists {
		return Recipe{}, c.rejectLocked(ErrRecipeExists)
	}
	if c.stats.Cached >= c.cfg.MaxRecipes {
		return Recipe{}, c.rejectLocked(ErrRecipeLimit)
	}
	if c.sequence == ^uint64(0) || c.recipeCount == ^uint64(0) {
		return Recipe{}, c.rejectLocked(ErrInvalidArgument)
	}

	c.sequence++
	c.recipeCount++
	recipe := Recipe{
		RecipeID:   req.RecipeID,
		Station:    req.Station,
		Cost:       req.Cost,
		Popularity: 0,
		State:      RecipeCached,
		Version:    1,
		Sequence:   c.sequence,
		Generation: c.generation,
	}
	record := &recipeRecord{recipe: recipe, order: c.recipeCount}
	c.recipes[recipe.RecipeID] = record
	c.recipeList = append(c.recipeList, record)
	c.byStation[recipe.Station] = append(c.byStation[recipe.Station], recipe.RecipeID)
	c.appendCachedLocked(record)

	c.stats.Registered++
	c.stats.Cached++
	return recipe, nil
}

// Revise replaces the cost of one cached recipe, advances its version and the
// ledger sequence and leaves existing reservations untouched.
func (c *CraftingRecipeCache) Revise(recipeID string, cost int) (Recipe, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if blankIdentifier(recipeID) || cost <= 0 {
		return Recipe{}, c.rejectLocked(ErrInvalidArgument)
	}
	record, exists := c.recipes[recipeID]
	if !exists {
		return Recipe{}, c.rejectLocked(ErrRecipeMissing)
	}
	if record.recipe.State != RecipeCached {
		return Recipe{}, c.rejectLocked(ErrRecipeState)
	}
	if c.sequence == ^uint64(0) || record.recipe.Version == ^uint64(0) {
		return Recipe{}, c.rejectLocked(ErrInvalidArgument)
	}

	c.sequence++
	record.recipe.Cost = cost
	record.recipe.Version++
	record.recipe.Sequence = c.sequence
	c.stats.Revised++
	return record.recipe, nil
}

// Drop moves one cached recipe without reserved orders to the dropped state.
// A recipe that still has reserved orders cannot be dropped.
func (c *CraftingRecipeCache) Drop(recipeID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if blankIdentifier(recipeID) {
		return c.rejectLocked(ErrInvalidArgument)
	}
	record, exists := c.recipes[recipeID]
	if !exists {
		return c.rejectLocked(ErrRecipeMissing)
	}
	if record.recipe.State != RecipeCached {
		return c.rejectLocked(ErrRecipeState)
	}
	if c.pending[recipeID] > 0 {
		return c.rejectLocked(ErrRecipeBusy)
	}

	record.recipe.State = RecipeDropped
	record.closed = true
	c.unlinkCachedLocked(record)
	c.stats.Cached--
	c.stats.Dropped++
	return nil
}

// Recipe reports one recipe, including dropped records that have not been
// compacted yet.
func (c *CraftingRecipeCache) Recipe(recipeID string) (Recipe, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	record, exists := c.recipes[recipeID]
	if !exists {
		return Recipe{}, false
	}
	return record.recipe, true
}

// Recipes reports every cached recipe of one station in registration order.
// Dropped recipes are not reported.
func (c *CraftingRecipeCache) Recipes(station string) []Recipe {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := c.byStation[station]
	if len(ids) == 0 {
		return nil
	}
	result := make([]Recipe, 0, len(ids))
	for _, recipeID := range ids {
		record, exists := c.recipes[recipeID]
		if exists && record.recipe.State == RecipeCached {
			result = append(result, record.recipe)
		}
	}
	return result
}

// Touch records one cache hit for a cached recipe and raises its popularity.
// A dropped recipe cannot be touched.
func (c *CraftingRecipeCache) Touch(recipeID string) (Recipe, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if blankIdentifier(recipeID) {
		return Recipe{}, c.rejectLocked(ErrInvalidArgument)
	}
	record, exists := c.recipes[recipeID]
	if !exists {
		return Recipe{}, c.rejectLocked(ErrRecipeMissing)
	}
	if record.recipe.State != RecipeCached {
		return Recipe{}, c.rejectLocked(ErrRecipeState)
	}
	record.recipe.Popularity++
	return record.recipe, nil
}

// Popular reports the cached recipes with the highest popularity, ties
// broken by registration order. A non-positive limit reports no recipes.
func (c *CraftingRecipeCache) Popular(limit int) []Recipe {
	c.mu.Lock()
	defer c.mu.Unlock()
	if limit <= 0 {
		return nil
	}

	candidates := make([]*recipeRecord, 0, c.stats.Cached)
	for record := c.cachedHead; record != nil; record = record.next {
		candidates = append(candidates, record)
	}
	sort.Slice(candidates, func(i, j int) bool {
		left, right := candidates[i], candidates[j]
		if left.recipe.Popularity != right.recipe.Popularity {
			return left.recipe.Popularity > right.recipe.Popularity
		}
		return left.order < right.order
	})
	if limit > len(candidates) {
		limit = len(candidates)
	}
	result := make([]Recipe, limit)
	for i := 0; i < limit; i++ {
		result[i] = candidates[i].recipe
	}
	return result
}

// Evict removes cold cached recipes. One pass inspects at most EvictBudget
// recipe records, resumes where the previous pass stopped and drops every
// inspected recipe whose popularity is below HotHits.
func (c *CraftingRecipeCache) Evict() (EvictReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	budget := boundedBudget(c.cfg.EvictBudget)
	report := EvictReport{BudgetLeft: budget, Generation: c.generation}
	current := c.recipeCursor
	if current == nil {
		current = c.cachedHead
	}

	for report.Examined < budget && current != nil {
		next := current.next
		report.Examined++
		if current.recipe.Popularity < c.cfg.HotHits {
			c.evictRecipeLocked(current)
			report.Evicted++
		} else {
			report.Retained++
		}

		c.recipeCursor = next
		if next != nil {
			c.recipeCursorOrder = next.order
		} else if c.cachedHead != nil {
			c.recipeCursor = c.cachedHead
			c.recipeCursorOrder = c.cachedHead.order
		} else {
			c.recipeCursorOrder = 0
		}
		current = next
	}

	report.Retained = report.Examined - report.Evicted
	report.BudgetLeft = budget - report.Examined
	report.Generation = c.generation
	return report, nil
}

// Compact drops dropped recipe records and terminal order records. Cached
// recipes, reserved or crafted orders and order sequence must be preserved.
func (c *CraftingRecipeCache) Compact() (CompactionReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	report := CompactionReport{
		RecipesBefore: len(c.recipes),
		OrdersBefore:  len(c.orders),
		Generation:    c.generation,
	}

	recipes := make([]*recipeRecord, 0, len(c.recipeList))
	stations := make(map[string][]string)
	for _, record := range c.recipeList {
		if record.recipe.State == RecipeDropped {
			delete(c.recipes, record.recipe.RecipeID)
			record.closed = true
			report.RecipesDropped++
			continue
		}
		recipes = append(recipes, record)
		stations[record.recipe.Station] = append(stations[record.recipe.Station], record.recipe.RecipeID)
	}
	c.recipeList = recipes
	c.byStation = stations

	orders := make([]*orderRecord, 0, len(c.orderList))
	players := make(map[string][]string)
	for _, record := range c.orderList {
		if isTerminalOrderState(record.order.State) {
			delete(c.orders, record.order.OrderID)
			record.closed = true
			report.OrdersDropped++
			continue
		}
		orders = append(orders, record)
		players[record.order.PlayerID] = append(players[record.order.PlayerID], record.order.OrderID)
	}
	c.orderList = orders
	c.byPlayer = players

	if c.recipeCursor != nil {
		if _, exists := c.recipes[c.recipeCursor.recipe.RecipeID]; !exists {
			c.recipeCursor = nil
			c.recipeCursorOrder = 0
		}
	}
	if c.orderCursor != nil {
		if _, exists := c.orders[c.orderCursor.order.OrderID]; !exists {
			c.orderCursor = nil
			c.orderCursorOrder = 0
		}
	}

	report.RecipesAfter = len(c.recipes)
	report.OrdersAfter = len(c.orders)
	report.Generation = c.generation
	return report, nil
}

// Place reserves material for one craft order. The recipe must be cached,
// the portions must fit the configured limit, the live order headroom must
// not be exhausted and the shared material budget must cover the cost. An
// accepted order expires OrderTTL days after the current day.
func (c *CraftingRecipeCache) Place(req OrderRequest) (Order, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if blankIdentifier(req.OrderID) || blankIdentifier(req.RecipeID) ||
		blankIdentifier(req.PlayerID) || req.Portions <= 0 {
		return Order{}, c.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := c.orders[req.OrderID]; exists {
		return Order{}, c.rejectLocked(ErrOrderExists)
	}
	recipe, exists := c.recipes[req.RecipeID]
	if !exists {
		return Order{}, c.rejectLocked(ErrRecipeMissing)
	}
	if recipe.recipe.State != RecipeCached {
		return Order{}, ErrRecipeState
	}
	if req.Portions > c.cfg.MaxPortions {
		return Order{}, c.rejectLocked(ErrPortionLimit)
	}
	if c.stats.Orders >= c.cfg.MaxOrders {
		return Order{}, c.rejectLocked(ErrOrderLimit)
	}

	reserved, ok := multiplyBounded(recipe.recipe.Cost, req.Portions)
	if !ok || reserved > c.cfg.MaterialBudget-c.materialUsed {
		return Order{}, c.rejectLocked(ErrMaterialBudget)
	}
	expires, ok := addBounded(c.day, uint64(c.cfg.OrderTTL))
	if !ok {
		return Order{}, c.rejectLocked(ErrInvalidArgument)
	}
	if c.orderSequence == ^uint64(0) || c.orderCount == ^uint64(0) {
		return Order{}, c.rejectLocked(ErrInvalidArgument)
	}

	c.orderSequence++
	c.orderCount++
	order := Order{
		OrderID:    req.OrderID,
		RecipeID:   req.RecipeID,
		PlayerID:   req.PlayerID,
		Portions:   req.Portions,
		Reserved:   reserved,
		State:      OrderReserved,
		Expires:    expires,
		Sequence:   c.orderSequence,
		Generation: c.generation,
	}
	record := &orderRecord{order: order, number: c.orderCount}
	c.orders[order.OrderID] = record
	c.orderList = append(c.orderList, record)
	c.byPlayer[order.PlayerID] = append(c.byPlayer[order.PlayerID], order.OrderID)
	c.appendReservedLocked(record)
	c.pending[order.RecipeID]++
	c.materialUsed += reserved

	c.stats.Placed++
	c.stats.Orders++
	c.stats.Reserved++
	c.stats.MaterialUsed = c.materialUsed
	return order, nil
}

// Craft turns one reserved order into a crafted order. A reservation whose
// expiry is at or before the current day is rejected.
func (c *CraftingRecipeCache) Craft(orderID string) (Order, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if blankIdentifier(orderID) {
		return Order{}, c.rejectLocked(ErrInvalidArgument)
	}
	record, exists := c.orders[orderID]
	if !exists {
		return Order{}, c.rejectLocked(ErrOrderMissing)
	}
	if record.order.State != OrderReserved {
		return Order{}, c.rejectLocked(ErrOrderState)
	}
	if record.order.Expires <= c.day {
		return Order{}, c.rejectLocked(ErrOrderExpired)
	}

	c.unlinkReservedLocked(record)
	record.order.State = OrderCrafted
	c.decrementPendingLocked(record.order.RecipeID)
	c.stats.Reserved--
	c.stats.Crafted++
	c.stats.CraftCount++
	return record.order, nil
}

// Deliver closes one crafted order.
func (c *CraftingRecipeCache) Deliver(orderID string) (Order, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if blankIdentifier(orderID) {
		return Order{}, c.rejectLocked(ErrInvalidArgument)
	}
	record, exists := c.orders[orderID]
	if !exists {
		return Order{}, c.rejectLocked(ErrOrderMissing)
	}
	if record.order.State != OrderCrafted {
		return Order{}, c.rejectLocked(ErrOrderState)
	}

	record.order.State = OrderDelivered
	record.closed = true
	c.stats.Crafted--
	c.stats.Orders--
	c.stats.Delivered++
	return record.order, nil
}

// Cancel drops one reserved order and returns its material to the shared
// budget. A crafted order cannot be cancelled.
func (c *CraftingRecipeCache) Cancel(orderID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if blankIdentifier(orderID) {
		return c.rejectLocked(ErrInvalidArgument)
	}
	record, exists := c.orders[orderID]
	if !exists {
		return c.rejectLocked(ErrOrderMissing)
	}
	if record.order.State != OrderReserved {
		return c.rejectLocked(ErrOrderState)
	}

	c.unlinkReservedLocked(record)
	record.order.State = OrderCancelled
	record.closed = true
	c.decrementPendingLocked(record.order.RecipeID)
	c.materialUsed -= record.order.Reserved
	c.stats.Orders--
	c.stats.Reserved--
	c.stats.Cancelled++
	c.stats.MaterialUsed = c.materialUsed
	return nil
}

// Order reports one order, including terminal records that have not been
// compacted yet.
func (c *CraftingRecipeCache) Order(orderID string) (Order, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	record, exists := c.orders[orderID]
	if !exists {
		return Order{}, false
	}
	return record.order, true
}

// PlayerOrders reports every order of one player in placement order,
// including terminal records that have not been compacted yet.
func (c *CraftingRecipeCache) PlayerOrders(playerID string) []Order {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := c.byPlayer[playerID]
	if len(ids) == 0 {
		return nil
	}
	result := make([]Order, 0, len(ids))
	for _, orderID := range ids {
		if record, exists := c.orders[orderID]; exists {
			result = append(result, record.order)
		}
	}
	return result
}

// Pending reports how many reserved orders one recipe holds.
func (c *CraftingRecipeCache) Pending(recipeID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pending[recipeID]
}

// MaterialLeft reports the material units still available to reserve.
func (c *CraftingRecipeCache) MaterialLeft() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	left := c.cfg.MaterialBudget - c.materialUsed
	if left < 0 {
		return 0
	}
	return left
}

// MaterialUsed reports the material units held by live or delivered orders.
func (c *CraftingRecipeCache) MaterialUsed() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.materialUsed
}

// Reclaim moves the ledger to the given day and returns the material of
// reservations whose expiry is at or before it. One pass inspects at most
// ReclaimBudget order records and resumes from where the previous pass
// stopped.
func (c *CraftingRecipeCache) Reclaim(day uint64) (ReclaimReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if day < c.day {
		return ReclaimReport{}, c.rejectLocked(ErrDayBackwards)
	}
	c.day = day

	budget := boundedBudget(c.cfg.ReclaimBudget)
	report := ReclaimReport{Day: day, BudgetLeft: budget, Generation: c.generation}
	current := c.orderCursor
	if current == nil {
		current = c.reservedHead
	}

	for report.Examined < budget && current != nil {
		next := current.next
		report.Examined++
		if current.order.Expires <= day {
			c.expireOrderLocked(current)
			report.Reclaimed++
		}

		c.orderCursor = next
		if next != nil {
			c.orderCursorOrder = next.number
		} else if c.reservedHead != nil {
			c.orderCursor = c.reservedHead
			c.orderCursorOrder = c.reservedHead.number
		} else {
			c.orderCursorOrder = 0
		}
		current = next
	}

	report.Retained = report.Examined - report.Reclaimed
	report.BudgetLeft = budget - report.Examined
	report.Generation = c.generation
	return report, nil
}

// Stats reports the counters of the cache and craft ledger.
func (c *CraftingRecipeCache) Stats() CacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	stats := c.stats
	stats.MaterialUsed = c.materialUsed
	stats.Generation = c.generation
	return stats
}

// Snapshot exports the cache and craft ledger as opaque bytes.
func (c *CraftingRecipeCache) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	recipes := make([]Recipe, 0, len(c.recipeList))
	for _, record := range c.recipeList {
		recipes = append(recipes, record.recipe)
	}
	orders := make([]Order, 0, len(c.orderList))
	for _, record := range c.orderList {
		orders = append(orders, record.order)
	}
	var recipeCursor, orderCursor uint64
	for index, record := range c.recipeList {
		if record == c.recipeCursor {
			recipeCursor = uint64(index + 1)
			break
		}
	}
	for index, record := range c.orderList {
		if record == c.orderCursor {
			orderCursor = uint64(index + 1)
			break
		}
	}

	stationIndex := make(map[string][]string, len(c.byStation))
	for station, ids := range c.byStation {
		stationIndex[station] = append([]string(nil), ids...)
	}
	playerIndex := make(map[string][]string, len(c.byPlayer))
	for player, ids := range c.byPlayer {
		playerIndex[player] = append([]string(nil), ids...)
	}

	stats := c.stats
	stats.MaterialUsed = c.materialUsed
	stats.Generation = c.generation
	snapshot := craftingRecipeSnapshot{
		Version:       snapshotVersion,
		Config:        c.cfg,
		Day:           c.day,
		Generation:    c.generation,
		Sequence:      c.sequence,
		OrderSequence: c.orderSequence,
		Cursor:        recipeCursor,
		OrderCursor:   orderCursor,
		MaterialUsed:  c.materialUsed,
		Recipes:       recipes,
		Orders:        orders,
		StationIndex:  stationIndex,
		PlayerIndex:   playerIndex,
		Stats:         stats,
	}
	return marshalCraftingRecipeSnapshot(snapshot)
}

// Restore replaces the whole cache state with one snapshot atomically. The
// snapshot carries its own bounds.
func (c *CraftingRecipeCache) Restore(data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(data) == 0 {
		return c.rejectLocked(ErrBadSnapshot)
	}
	var snapshot craftingRecipeSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		c.stats.Rejected++
		return errors.Join(ErrBadSnapshot, err)
	}
	if err := validateCraftingRecipeSnapshot(snapshot); err != nil {
		return c.rejectLocked(err)
	}

	recipes := make(map[string]*recipeRecord, len(snapshot.Recipes))
	recipeList := make([]*recipeRecord, 0, len(snapshot.Recipes))
	byStation := make(map[string][]string)
	var cachedHead, cachedTail *recipeRecord
	for index, view := range snapshot.Recipes {
		record := &recipeRecord{
			recipe: view,
			order:  uint64(index + 1),
			closed: view.State == RecipeDropped,
		}
		recipes[view.RecipeID] = record
		recipeList = append(recipeList, record)
		byStation[view.Station] = append(byStation[view.Station], view.RecipeID)
		if view.State == RecipeCached {
			record.prev = cachedTail
			if cachedTail != nil {
				cachedTail.next = record
			} else {
				cachedHead = record
			}
			cachedTail = record
		}
	}

	orders := make(map[string]*orderRecord, len(snapshot.Orders))
	orderList := make([]*orderRecord, 0, len(snapshot.Orders))
	byPlayer := make(map[string][]string)
	pending := make(map[string]int)
	var reservedHead, reservedTail *orderRecord
	materialUsed := 0
	counts := CacheStats{}
	for index, view := range snapshot.Orders {
		record := &orderRecord{
			order:  view,
			number: uint64(index + 1),
			closed: isTerminalOrderState(view.State),
		}
		orders[view.OrderID] = record
		orderList = append(orderList, record)
		byPlayer[view.PlayerID] = append(byPlayer[view.PlayerID], view.OrderID)
		switch view.State {
		case OrderReserved:
			record.prev = reservedTail
			if reservedTail != nil {
				reservedTail.next = record
			} else {
				reservedHead = record
			}
			reservedTail = record
			pending[view.RecipeID]++
			counts.Reserved++
			counts.Orders++
			materialUsed += view.Reserved
		case OrderCrafted:
			counts.Crafted++
			counts.Orders++
			materialUsed += view.Reserved
		case OrderDelivered:
			materialUsed += view.Reserved
		}
	}
	if materialUsed != snapshot.MaterialUsed {
		return c.rejectLocked(ErrBadSnapshot)
	}
	for _, record := range recipeList {
		if record.recipe.State == RecipeCached {
			counts.Cached++
		}
	}
	if counts.Cached != snapshot.Stats.Cached ||
		counts.Orders != snapshot.Stats.Orders ||
		counts.Reserved != snapshot.Stats.Reserved ||
		counts.Crafted != snapshot.Stats.Crafted ||
		materialUsed != snapshot.Stats.MaterialUsed ||
		snapshot.Stats.Generation != snapshot.Generation {
		return c.rejectLocked(ErrBadSnapshot)
	}

	var recipeCursor *recipeRecord
	if snapshot.Cursor != 0 {
		candidate := recipeList[int(snapshot.Cursor)-1]
		if candidate.recipe.State != RecipeCached {
			return c.rejectLocked(ErrBadSnapshot)
		}
		recipeCursor = candidate
	}
	var orderCursor *orderRecord
	if snapshot.OrderCursor != 0 {
		candidate := orderList[int(snapshot.OrderCursor)-1]
		if candidate.order.State != OrderReserved {
			return c.rejectLocked(ErrBadSnapshot)
		}
		orderCursor = candidate
	}

	stats := snapshot.Stats
	stats.Cached = counts.Cached
	stats.Orders = counts.Orders
	stats.Reserved = counts.Reserved
	stats.Crafted = counts.Crafted
	stats.MaterialUsed = materialUsed
	stats.Generation = snapshot.Generation

	c.cfg = snapshot.Config
	c.day = snapshot.Day
	c.generation = snapshot.Generation
	c.sequence = snapshot.Sequence
	c.orderSequence = snapshot.OrderSequence
	c.materialUsed = materialUsed
	c.recipes = recipes
	c.orders = orders
	c.byStation = byStation
	c.byPlayer = byPlayer
	c.pending = pending
	c.recipeList = recipeList
	c.orderList = orderList
	c.cachedHead = cachedHead
	c.cachedTail = cachedTail
	c.reservedHead = reservedHead
	c.reservedTail = reservedTail
	c.recipeCursor = recipeCursor
	c.orderCursor = orderCursor
	c.recipeCursorOrder = snapshot.Cursor
	c.orderCursorOrder = snapshot.OrderCursor
	c.recipeCount = uint64(len(recipeList))
	c.orderCount = uint64(len(orderList))
	c.stats = stats
	return nil
}

// craftingRecipeSnapshot is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the internal material split or the
// order indexes directly.
type craftingRecipeSnapshot struct {
	Version       int
	Config        CacheConfig
	Day           uint64
	Generation    uint64
	Sequence      uint64
	OrderSequence uint64
	Cursor        uint64
	OrderCursor   uint64
	MaterialUsed  int
	Recipes       []Recipe
	Orders        []Order
	StationIndex  map[string][]string
	PlayerIndex   map[string][]string
	Stats         CacheStats
}

// validCacheConfig reports whether the bounds are usable.
func validCacheConfig(cfg CacheConfig) bool {
	return cfg.MaxRecipes > 0 &&
		cfg.MaxOrders > 0 &&
		cfg.MaterialBudget > 0 &&
		cfg.OrderTTL > 0 &&
		cfg.EvictBudget > 0 &&
		cfg.ReclaimBudget > 0 &&
		cfg.MaxPortions > 0 &&
		cfg.HotHits >= 0
}

func boundedBudget(budget int) int {
	const maxPassBudget = 32
	if budget <= 0 {
		return 0
	}
	if budget > maxPassBudget {
		return maxPassBudget
	}
	return budget
}

func blankIdentifier(value string) bool {
	return strings.TrimSpace(value) == ""
}

func (c *CraftingRecipeCache) rejectLocked(err error) error {
	c.stats.Rejected++
	return err
}

func (c *CraftingRecipeCache) appendCachedLocked(record *recipeRecord) {
	record.prev = c.cachedTail
	record.next = nil
	if c.cachedTail != nil {
		c.cachedTail.next = record
	} else {
		c.cachedHead = record
	}
	c.cachedTail = record
}

func (c *CraftingRecipeCache) unlinkCachedLocked(record *recipeRecord) {
	previous := record.prev
	next := record.next
	if previous != nil {
		previous.next = next
	} else {
		c.cachedHead = next
	}
	if next != nil {
		next.prev = previous
	} else {
		c.cachedTail = previous
	}
	record.prev = nil
	record.next = nil

	if c.recipeCursor == record {
		c.recipeCursor = next
		if next != nil {
			c.recipeCursorOrder = next.order
		} else if c.cachedHead != nil {
			c.recipeCursor = c.cachedHead
			c.recipeCursorOrder = c.cachedHead.order
		} else {
			c.recipeCursorOrder = 0
		}
	}
}

func (c *CraftingRecipeCache) evictRecipeLocked(record *recipeRecord) {
	record.recipe.State = RecipeDropped
	record.closed = true
	c.unlinkCachedLocked(record)
	c.stats.Cached--
	c.stats.Evicted++
}

func (c *CraftingRecipeCache) appendReservedLocked(record *orderRecord) {
	record.prev = c.reservedTail
	record.next = nil
	if c.reservedTail != nil {
		c.reservedTail.next = record
	} else {
		c.reservedHead = record
	}
	c.reservedTail = record
}

func (c *CraftingRecipeCache) unlinkReservedLocked(record *orderRecord) {
	previous := record.prev
	next := record.next
	if previous != nil {
		previous.next = next
	} else {
		c.reservedHead = next
	}
	if next != nil {
		next.prev = previous
	} else {
		c.reservedTail = previous
	}
	record.prev = nil
	record.next = nil

	if c.orderCursor == record {
		c.orderCursor = next
		if next != nil {
			c.orderCursorOrder = next.number
		} else if c.reservedHead != nil {
			c.orderCursor = c.reservedHead
			c.orderCursorOrder = c.reservedHead.number
		} else {
			c.orderCursorOrder = 0
		}
	}
}

func (c *CraftingRecipeCache) expireOrderLocked(record *orderRecord) {
	c.unlinkReservedLocked(record)
	record.order.State = OrderExpired
	record.closed = true
	c.decrementPendingLocked(record.order.RecipeID)
	c.materialUsed -= record.order.Reserved
	c.stats.Orders--
	c.stats.Reserved--
	c.stats.Expired++
	c.stats.MaterialUsed = c.materialUsed
}

func (c *CraftingRecipeCache) decrementPendingLocked(recipeID string) {
	switch c.pending[recipeID] {
	case 0, 1:
		delete(c.pending, recipeID)
	default:
		c.pending[recipeID]--
	}
}

func isTerminalOrderState(state string) bool {
	return state == OrderDelivered || state == OrderCancelled || state == OrderExpired
}

func multiplyBounded(left, right int) (int, bool) {
	if left <= 0 || right <= 0 {
		return 0, false
	}
	maxInt := int(^uint(0) >> 1)
	if left > maxInt/right {
		return 0, false
	}
	return left * right, true
}

func addBounded(base, delta uint64) (uint64, bool) {
	maximum := ^uint64(0)
	if delta > maximum-base {
		return 0, false
	}
	return base + delta, true
}

func validateCraftingRecipeSnapshot(snapshot craftingRecipeSnapshot) error {
	if snapshot.Version != snapshotVersion || !validCacheConfig(snapshot.Config) ||
		snapshot.Generation == 0 || snapshot.MaterialUsed < 0 {
		return ErrBadSnapshot
	}
	counters := []int64{
		snapshot.Stats.Registered,
		snapshot.Stats.Revised,
		snapshot.Stats.Dropped,
		snapshot.Stats.Evicted,
		snapshot.Stats.Placed,
		snapshot.Stats.CraftCount,
		snapshot.Stats.Delivered,
		snapshot.Stats.Cancelled,
		snapshot.Stats.Expired,
		snapshot.Stats.Rejected,
	}
	for _, counter := range counters {
		if counter < 0 {
			return ErrBadSnapshot
		}
	}
	if snapshot.Cursor > uint64(len(snapshot.Recipes)) ||
		snapshot.OrderCursor > uint64(len(snapshot.Orders)) {
		return ErrBadSnapshot
	}

	seenRecipes := make(map[string]struct{}, len(snapshot.Recipes))
	seenRecipeSequences := make(map[uint64]struct{}, len(snapshot.Recipes))
	expectedStations := make(map[string][]string)
	for _, recipe := range snapshot.Recipes {
		if blankIdentifier(recipe.RecipeID) || blankIdentifier(recipe.Station) ||
			recipe.Cost <= 0 || recipe.Popularity < 0 || recipe.Version == 0 ||
			recipe.Sequence == 0 || recipe.Generation == 0 ||
			recipe.Sequence > snapshot.Sequence || recipe.Generation > snapshot.Generation {
			return ErrBadSnapshot
		}
		if recipe.State != RecipeCached && recipe.State != RecipeDropped {
			return ErrBadSnapshot
		}
		if _, exists := seenRecipes[recipe.RecipeID]; exists {
			return ErrBadSnapshot
		}
		if _, exists := seenRecipeSequences[recipe.Sequence]; exists {
			return ErrBadSnapshot
		}
		seenRecipes[recipe.RecipeID] = struct{}{}
		seenRecipeSequences[recipe.Sequence] = struct{}{}
		expectedStations[recipe.Station] = append(expectedStations[recipe.Station], recipe.RecipeID)
	}

	seenOrders := make(map[string]struct{}, len(snapshot.Orders))
	seenOrderSequences := make(map[uint64]struct{}, len(snapshot.Orders))
	expectedPlayers := make(map[string][]string)
	materialUsed := 0
	derived := CacheStats{}
	maxInt := int(^uint(0) >> 1)
	for _, order := range snapshot.Orders {
		if blankIdentifier(order.OrderID) || blankIdentifier(order.RecipeID) ||
			blankIdentifier(order.PlayerID) || order.Portions <= 0 || order.Reserved <= 0 ||
			order.Expires == 0 || order.Sequence == 0 || order.Generation == 0 ||
			order.Sequence > snapshot.OrderSequence || order.Generation > snapshot.Generation {
			return ErrBadSnapshot
		}
		switch order.State {
		case OrderReserved, OrderCrafted, OrderDelivered, OrderCancelled, OrderExpired:
		default:
			return ErrBadSnapshot
		}
		if _, exists := seenOrders[order.OrderID]; exists {
			return ErrBadSnapshot
		}
		if _, exists := seenOrderSequences[order.Sequence]; exists {
			return ErrBadSnapshot
		}
		seenOrders[order.OrderID] = struct{}{}
		seenOrderSequences[order.Sequence] = struct{}{}
		expectedPlayers[order.PlayerID] = append(expectedPlayers[order.PlayerID], order.OrderID)

		switch order.State {
		case OrderReserved:
			derived.Reserved++
			derived.Orders++
			materialUsed += order.Reserved
		case OrderCrafted:
			derived.Crafted++
			derived.Orders++
			materialUsed += order.Reserved
		case OrderDelivered:
			materialUsed += order.Reserved
		}
		if materialUsed < 0 || materialUsed > maxInt {
			return ErrBadSnapshot
		}
	}
	for _, recipe := range snapshot.Recipes {
		if recipe.State == RecipeCached {
			derived.Cached++
		}
	}
	if derived.Cached != snapshot.Stats.Cached ||
		derived.Orders != snapshot.Stats.Orders ||
		derived.Reserved != snapshot.Stats.Reserved ||
		derived.Crafted != snapshot.Stats.Crafted ||
		materialUsed != snapshot.MaterialUsed ||
		materialUsed != snapshot.Stats.MaterialUsed ||
		snapshot.Stats.Generation != snapshot.Generation {
		return ErrBadSnapshot
	}
	if !equalStringIndex(snapshot.StationIndex, expectedStations) ||
		!equalStringIndex(snapshot.PlayerIndex, expectedPlayers) {
		return ErrBadSnapshot
	}
	if snapshot.Cursor != 0 && snapshot.Recipes[snapshot.Cursor-1].State != RecipeCached {
		return ErrBadSnapshot
	}
	if snapshot.OrderCursor != 0 && snapshot.Orders[snapshot.OrderCursor-1].State != OrderReserved {
		return ErrBadSnapshot
	}
	return nil
}

func equalStringIndex(left, right map[string][]string) bool {
	if len(left) != len(right) {
		return false
	}
	for key, rightValues := range right {
		leftValues, exists := left[key]
		if !exists || len(leftValues) != len(rightValues) {
			return false
		}
		for index := range rightValues {
			if leftValues[index] != rightValues[index] {
				return false
			}
		}
	}
	return true
}

// marshalCraftingRecipeSnapshot encodes a snapshot.
func marshalCraftingRecipeSnapshot(snap craftingRecipeSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}
