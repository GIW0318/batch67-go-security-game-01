package task

import (
	"bytes"
	"container/heap"
	"crypto/sha256"
	"encoding/gob"
	"errors"
	"sort"
	"sync"
)

// ErrNotImplemented is retained for callers that used the original stub.
// The implementation no longer returns it.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the page tree.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrKeyExists       = errors.New("key is already present")
	ErrKeyMissing      = errors.New("key is not present")
	ErrPageMissing     = errors.New("page is not known")
	ErrPageLimit       = errors.New("page number table is full")
	ErrNotLeaf         = errors.New("page is not a leaf")
	ErrNoSplit         = errors.New("leaf has no recorded split")
	ErrStalePage       = errors.New("page handle belongs to an older generation")
	ErrCapturedLimit   = errors.New("captured page handle limit reached")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Page kinds reported by Page.
const (
	PageLeaf     = "leaf"
	PageInternal = "internal"
	rankStep     = uint64(1 << 32)
)

// TreeConfig bounds one page tree. PageSize is the byte capacity one page
// advertises; MaxPages is the number of page numbers the tree may hold at
// once; MaxKeys is the number of keys one leaf may hold before it splits;
// MaxCaptured is the number of page handles retained at once; ExpireBudget is
// the number of retained handles one expiry pass may drop.
type TreeConfig struct {
	PageSize     int
	MaxPages     int
	MaxKeys      int
	MaxCaptured  int
	ExpireBudget int
}

// PageHandle identifies one captured page number. The generation distinguishes
// successive owners of the same page number; the split sequence orders the
// captures that are still retained.
type PageHandle struct {
	Page       uint64
	Leaf       uint64
	Generation uint64
	Split      uint64
}

// PageInfo is the visible state of one page.
type PageInfo struct {
	Page       uint64
	Parent     uint64
	Level      int
	Keys       int
	Generation uint64
	State      string
}

// InsertReceipt is the outcome of one accepted insertion.
type InsertReceipt struct {
	Key        string
	Page       uint64
	Splits     int
	Generation uint64
}

// SplitReport is the outcome of one accepted leaf split.
type SplitReport struct {
	Leaf       uint64
	NewPage    uint64
	Separator  string
	Moved      int
	PageCount  int
	Generation uint64
}

// SplitRollbackReport is the outcome of one accepted split rollback.
type SplitRollbackReport struct {
	Leaf       uint64
	Page       uint64
	Reunited   int
	PageCount  int
	Generation uint64
}

// WriteReceipt is the outcome of one accepted page-direct write.
type WriteReceipt struct {
	Page       uint64
	Key        string
	Generation uint64
}

// ExpireReport is the outcome of one bounded expiry pass over captured page
// handles. Retained counts the handles still held after the pass.
type ExpireReport struct {
	Examined   int
	Expired    int
	Retained   int
	BudgetLeft int
	Generation uint64
}

// TreeStats counts the activity of one page tree.
type TreeStats struct {
	Pages      int
	Leaves     int
	Depth      int
	Keys       int
	Captured   int
	Splits     int64
	Rollbacks  int64
	Expired    int64
	Writes     int64
	Rejected   int64
	Generation uint64
}

// AuditReport reconciles the page table, the parent pointers and the key
// ranges reachable from the root.
type AuditReport struct {
	Pages      int
	Reachable  int
	ParentOK   bool
	OrderOK    bool
	Consistent bool
	Generation uint64
}

// pageSplit records everything a rollback needs to undo one leaf split.
type pageSplit struct {
	newPage   uint64
	newRoot   uint64
	parent    uint64
	separator string
	keys      []string
	values    []string
	ranks     []uint64
	moved     int
}

// pageNode is one page of the tree plus the rollback record of its last split.
// Leaf values are parallel to keys. Internal pages have no values.
type pageNode struct {
	info     PageInfo
	keys     []string
	values   []string
	ranks    []uint64
	children []uint64
	split    *pageSplit
}

type uint64Heap []uint64

func (h uint64Heap) Len() int           { return len(h) }
func (h uint64Heap) Less(i, j int) bool { return h[i] < h[j] }
func (h uint64Heap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *uint64Heap) Push(x any)        { *h = append(*h, x.(uint64)) }
func (h *uint64Heap) Pop() any {
	old := *h
	n := len(old)
	x := old[n-1]
	*h = old[:n-1]
	return x
}

// PageTree arbitrates a page number table, parent and child pointers, leaf
// contents and the captured page handles.
type PageTree struct {
	cfg TreeConfig

	mu         sync.Mutex
	generation uint64
	root       uint64
	nextPage   uint64
	sequence   uint64
	nextRank   uint64
	pages      map[uint64]*pageNode
	keyRanks   map[string]uint64
	free       uint64Heap
	captured   []PageHandle
	capturePos int
	leafCount  int
	keyCount   int
	stats      TreeStats
}

// NewPageTree builds a tree with one empty root leaf. The tree starts at
// generation 1 with page number 1 in use and the next allocation at page
// number 2.
func NewPageTree(cfg TreeConfig) *PageTree {
	root := &pageNode{
		info: PageInfo{
			Page:       1,
			Level:      1,
			Generation: 1,
			State:      PageLeaf,
		},
	}
	return &PageTree{
		cfg:        cfg,
		generation: 1,
		root:       1,
		nextPage:   2,
		pages:      map[uint64]*pageNode{1: root},
		keyRanks:   make(map[string]uint64),
		leafCount:  1,
		stats:      TreeStats{Pages: 1, Leaves: 1, Depth: 1, Generation: 1},
	}
}

// Config returns the bounds the tree was built with.
func (t *PageTree) Config() TreeConfig {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cfg
}

// Generation reports the current page allocation generation.
func (t *PageTree) Generation() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.generation
}

// PageSize reports the configured byte capacity of one page.
func (t *PageTree) PageSize() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cfg.PageSize
}

// PageCount reports how many page numbers the tree currently holds.
func (t *PageTree) PageCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.pages)
}

// LeafCount reports how many held pages are leaves.
func (t *PageTree) LeafCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.leafCount
}

// Depth reports the number of levels from the root to the leaves.
func (t *PageTree) Depth() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	root, ok := t.pages[t.root]
	if !ok {
		return 0
	}
	return root.info.Level
}

// KeyCount reports how many keys the tree holds.
func (t *PageTree) KeyCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.keyCount
}

// Captured reports how many page handles are retained.
func (t *PageTree) Captured() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.capturedCountLocked()
}

// Stats returns the counters of the tree.
func (t *PageTree) Stats() TreeStats {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.refreshStatsLocked()
	return t.stats
}

func (t *PageTree) capturedCountLocked() int {
	return len(t.captured) - t.capturePos
}

func (t *PageTree) refreshStatsLocked() {
	t.stats.Pages = len(t.pages)
	t.stats.Leaves = t.leafCount
	if root, ok := t.pages[t.root]; ok {
		t.stats.Depth = root.info.Level
	} else {
		t.stats.Depth = 0
	}
	t.stats.Keys = t.keyCount
	t.stats.Captured = t.capturedCountLocked()
	t.stats.Generation = t.generation
}

func (t *PageTree) rejectLocked() {
	t.stats.Rejected++
}

func validConfig(cfg TreeConfig) bool {
	return cfg.PageSize > 0 && cfg.MaxPages > 0 && cfg.MaxKeys >= 2 &&
		cfg.MaxCaptured > 0 && cfg.ExpireBudget > 0
}

func pageBytes(keys, values []string) int {
	total := 0
	for i, key := range keys {
		total += len(key)
		if i < len(values) {
			total += len(values[i])
		}
	}
	return total
}

func insertStringAt(items []string, index int, value string) []string {
	items = append(items, "")
	copy(items[index+1:], items[index:])
	items[index] = value
	return items
}

func insertUint64At(items []uint64, index int, value uint64) []uint64 {
	items = append(items, 0)
	copy(items[index+1:], items[index:])
	items[index] = value
	return items
}

func removeStringAt(items []string, index int) []string {
	copy(items[index:], items[index+1:])
	items[len(items)-1] = ""
	return items[:len(items)-1]
}

func removeUint64At(items []uint64, index int) []uint64 {
	copy(items[index:], items[index+1:])
	return items[:len(items)-1]
}

func (t *PageTree) capturedTreeOrderLocked() []uint64 {
	order := make([]uint64, 0, len(t.pages))
	seen := make(map[uint64]bool, len(t.pages))
	var walk func(uint64)
	walk = func(pageID uint64) {
		if seen[pageID] {
			return
		}
		page, ok := t.pages[pageID]
		if !ok {
			return
		}
		seen[pageID] = true
		order = append(order, pageID)
		for _, child := range page.children {
			walk(child)
		}
	}
	walk(t.root)
	if len(order) != len(t.pages) {
		rest := make([]uint64, 0, len(t.pages)-len(order))
		for pageID := range t.pages {
			if !seen[pageID] {
				rest = append(rest, pageID)
			}
		}
		sort.Slice(rest, func(i, j int) bool { return rest[i] < rest[j] })
		order = append(order, rest...)
	}
	return order
}

// Audit reconciles the page table, the parent and child pointers and the key
// ranges reachable from the root.
func (t *PageTree) Audit() (AuditReport, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.auditLocked(), nil
}

func (t *PageTree) auditLocked() AuditReport {
	report := AuditReport{Pages: len(t.pages), Generation: t.generation}
	if _, ok := t.pages[t.root]; !ok {
		report.OrderOK = len(t.pages) == 0
		return report
	}

	visited := make(map[uint64]bool, len(t.pages))
	parentOK := true
	contentOK := true
	leaves := 0
	keys := 0

	for pageID, page := range t.pages {
		if page == nil || page.info.Page != pageID {
			contentOK = false
		}
		if page.info.State != PageLeaf && page.info.State != PageInternal {
			contentOK = false
		}
	}

	var walk func(uint64, uint64) (uint64, uint64, bool)
	walk = func(pageID, parent uint64) (uint64, uint64, bool) {
		page, exists := t.pages[pageID]
		if !exists || page == nil {
			contentOK = false
			return 0, 0, false
		}
		if visited[pageID] {
			contentOK = false
			return 0, 0, false
		}
		visited[pageID] = true
		if page.info.Parent != parent {
			parentOK = false
		}

		if page.info.State == PageLeaf {
			leaves++
			keys += len(page.keys)
			if len(page.children) != 0 || len(page.values) != len(page.keys) ||
				len(page.ranks) != len(page.keys) || page.info.Level < 1 {
				contentOK = false
			}
			for i := range page.keys {
				if page.keys[i] == "" || (i > 0 && page.ranks[i-1] >= page.ranks[i]) {
					contentOK = false
				}
			}
			if len(page.keys) == 0 {
				return 0, 0, false
			}
			return page.ranks[0], page.ranks[len(page.ranks)-1], true
		}

		if page.info.State != PageInternal || len(page.values) != 0 ||
			page.info.Level <= 1 || len(page.children) != len(page.keys)+1 ||
			len(page.ranks) != len(page.keys) {
			contentOK = false
		}
		for i := range page.keys {
			if page.keys[i] == "" || (i > 0 && page.ranks[i-1] >= page.ranks[i]) {
				contentOK = false
			}
		}

		childMin := make([]uint64, len(page.children))
		childMax := make([]uint64, len(page.children))
		childLive := make([]bool, len(page.children))
		for i, childID := range page.children {
			child, exists := t.pages[childID]
			if !exists || child == nil {
				contentOK = false
				continue
			}
			if child.info.Parent != pageID || child.info.Level != page.info.Level-1 {
				parentOK = false
			}
			childMin[i], childMax[i], childLive[i] = walk(childID, pageID)
		}
		for i, separator := range page.ranks {
			if childLive[i] && childMax[i] >= separator {
				contentOK = false
			}
			if childLive[i+1] && childMin[i+1] < separator {
				contentOK = false
			}
		}

		var minRank, maxRank uint64
		found := false
		for i := range page.children {
			if !childLive[i] {
				continue
			}
			if !found {
				minRank = childMin[i]
				found = true
			}
			maxRank = childMax[i]
		}
		return minRank, maxRank, found
	}

	walk(t.root, 0)
	report.Reachable = len(visited)
	report.ParentOK = parentOK && report.Reachable == len(t.pages)

	order := t.capturedTreeOrderLocked()
	report.OrderOK = len(order) == len(t.pages)
	if report.OrderOK {
		for _, pageID := range order {
			if !visited[pageID] {
				report.OrderOK = false
				break
			}
		}
	}
	report.Consistent = contentOK && report.ParentOK && report.OrderOK &&
		leaves == t.leafCount && keys == t.keyCount
	return report
}

// Configure replaces the bounds without touching pages, keys or captured
// handles. Every bound must be positive, the leaf key ceiling must be at least
// two, the page ceiling must not be smaller than the page count and the leaf
// key ceiling must not be smaller than the fullest leaf. A successful
// configuration advances the generation.
func (t *PageTree) Configure(cfg TreeConfig) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !validConfig(cfg) || cfg.MaxPages < len(t.pages) {
		t.rejectLocked()
		return ErrInvalidArgument
	}
	for _, page := range t.pages {
		if page.info.State == PageLeaf {
			if len(page.keys) > cfg.MaxKeys || pageBytes(page.keys, page.values) > cfg.PageSize {
				t.rejectLocked()
				return ErrInvalidArgument
			}
		}
	}
	t.cfg = cfg
	t.generation++
	t.refreshStatsLocked()
	return nil
}

func (t *PageTree) findLeafLocked(key string) (*pageNode, bool) {
	rank, ok := t.keyRanks[key]
	if !ok {
		return nil, false
	}
	return t.findLeafByRankLocked(rank)
}

func (t *PageTree) findLeafByRankLocked(rank uint64) (*pageNode, bool) {
	pageID := t.root
	for {
		page, ok := t.pages[pageID]
		if !ok || page == nil {
			return nil, false
		}
		if page.info.State == PageLeaf {
			return page, true
		}
		index := sort.Search(len(page.ranks), func(i int) bool { return page.ranks[i] > rank })
		if index >= len(page.children) {
			index = len(page.children) - 1
		}
		if index < 0 {
			return nil, false
		}
		pageID = page.children[index]
	}
}

func leafContains(page *pageNode, key string) bool {
	for _, candidate := range page.keys {
		if candidate == key {
			return true
		}
	}
	return false
}

func (t *PageTree) hasPageCapacityLocked(required int) bool {
	return len(t.pages)+required <= t.cfg.MaxPages
}

func (t *PageTree) allocateIDLocked() uint64 {
	if len(t.free) > 0 {
		return heap.Pop(&t.free).(uint64)
	}
	pageID := t.nextPage
	t.nextPage++
	return pageID
}

func (t *PageTree) splitLeafLocked(leaf *pageNode, generation uint64) (SplitReport, error) {
	if leaf.info.State != PageLeaf || len(leaf.keys) < 2 {
		return SplitReport{}, ErrInvalidArgument
	}
	n := len(leaf.keys)
	leftCount := n / 2
	moved := n - leftCount
	movedKeys := append([]string(nil), leaf.keys[leftCount:]...)
	movedValues := append([]string(nil), leaf.values[leftCount:]...)
	movedRanks := append([]uint64(nil), leaf.ranks[leftCount:]...)

	for i := leftCount; i < len(leaf.keys); i++ {
		leaf.keys[i] = ""
	}
	leaf.keys = leaf.keys[:leftCount]
	for i := leftCount; i < len(leaf.values); i++ {
		leaf.values[i] = ""
	}
	leaf.values = leaf.values[:leftCount]
	leaf.ranks = leaf.ranks[:leftCount]

	newID := t.allocateIDLocked()
	newPage := &pageNode{
		info: PageInfo{
			Page:       newID,
			Level:      leaf.info.Level,
			Generation: generation,
			State:      PageLeaf,
		},
		keys:   append([]string(nil), movedKeys...),
		values: append([]string(nil), movedValues...),
		ranks:  append([]uint64(nil), movedRanks...),
	}
	record := &pageSplit{
		newPage:   newID,
		separator: movedKeys[0],
		keys:      movedKeys,
		values:    movedValues,
		ranks:     movedRanks,
		moved:     moved,
	}

	if leaf.info.Page == t.root {
		rootID := t.allocateIDLocked()
		newRoot := &pageNode{
			info: PageInfo{
				Page:       rootID,
				Level:      leaf.info.Level + 1,
				Generation: generation,
				State:      PageInternal,
			},
			keys:     []string{record.separator},
			ranks:    []uint64{record.ranks[0]},
			children: []uint64{leaf.info.Page, newID},
		}
		leaf.info.Parent = rootID
		newPage.info.Parent = rootID
		record.parent = rootID
		record.newRoot = rootID
		t.root = rootID
		t.pages[rootID] = newRoot
	} else {
		parent, ok := t.pages[leaf.info.Parent]
		if !ok {
			return SplitReport{}, ErrPageMissing
		}
		childIndex := -1
		for i, childID := range parent.children {
			if childID == leaf.info.Page {
				childIndex = i
				break
			}
		}
		if childIndex < 0 {
			return SplitReport{}, ErrPageMissing
		}
		parent.keys = insertStringAt(parent.keys, childIndex, record.separator)
		parent.ranks = insertUint64At(parent.ranks, childIndex, record.ranks[0])
		parent.children = insertUint64At(parent.children, childIndex+1, newID)
		record.parent = parent.info.Page
		newPage.info.Parent = parent.info.Page
	}

	leaf.split = record
	t.pages[newID] = newPage
	t.leafCount++
	t.stats.Splits++
	t.refreshStatsLocked()
	return SplitReport{
		Leaf:       leaf.info.Page,
		NewPage:    newID,
		Separator:  record.separator,
		Moved:      moved,
		PageCount:  len(t.pages),
		Generation: generation,
	}, nil
}

// Insert stores one key and value. The key must not be empty, must not be
// present and the tree must stay within the page ceiling. A leaf that grows
// past the key ceiling splits before the insertion returns. An accepted
// insertion advances the generation.
func (t *PageTree) Insert(key string, value string) (InsertReceipt, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if key == "" {
		t.rejectLocked()
		return InsertReceipt{}, ErrInvalidArgument
	}
	rank, ranked := t.keyRanks[key]
	if !ranked {
		if t.nextRank > ^uint64(0)-rankStep {
			t.rejectLocked()
			return InsertReceipt{}, ErrPageLimit
		}
		rank = t.nextRank + rankStep
	}
	leaf, ok := t.findLeafByRankLocked(rank)
	if !ok {
		t.rejectLocked()
		return InsertReceipt{}, ErrPageMissing
	}
	if leafContains(leaf, key) {
		t.rejectLocked()
		return InsertReceipt{}, ErrKeyExists
	}

	index := sort.Search(len(leaf.ranks), func(i int) bool { return leaf.ranks[i] > rank })
	willSplit := len(leaf.keys)+1 > t.cfg.MaxKeys
	required := 0
	if willSplit {
		if leaf.info.Page == t.root {
			required = 2
		} else {
			required = 1
		}
		if !t.hasPageCapacityLocked(required) {
			t.rejectLocked()
			return InsertReceipt{}, ErrPageLimit
		}
	}

	if !willSplit {
		if pageBytes(leaf.keys, leaf.values)+len(key)+len(value) > t.cfg.PageSize {
			t.rejectLocked()
			return InsertReceipt{}, ErrPageLimit
		}
	} else {
		keys := make([]string, 0, len(leaf.keys)+1)
		keys = append(keys, leaf.keys[:index]...)
		keys = append(keys, key)
		keys = append(keys, leaf.keys[index:]...)
		ranks := make([]uint64, 0, len(leaf.ranks)+1)
		ranks = append(ranks, leaf.ranks[:index]...)
		ranks = append(ranks, rank)
		ranks = append(ranks, leaf.ranks[index:]...)
		values := make([]string, 0, len(leaf.values)+1)
		values = append(values, leaf.values[:index]...)
		values = append(values, value)
		values = append(values, leaf.values[index:]...)
		leftCount := len(keys) / 2
		if pageBytes(keys[:leftCount], values[:leftCount]) > t.cfg.PageSize ||
			pageBytes(keys[leftCount:], values[leftCount:]) > t.cfg.PageSize ||
			len(ranks) != len(keys) {
			t.rejectLocked()
			return InsertReceipt{}, ErrPageLimit
		}
	}

	leaf.keys = insertStringAt(leaf.keys, index, key)
	leaf.values = insertStringAt(leaf.values, index, value)
	leaf.ranks = insertUint64At(leaf.ranks, index, rank)
	if !ranked {
		t.keyRanks[key] = rank
		t.nextRank = rank
	}
	t.keyCount++
	splits := 0
	nextGeneration := t.generation + 1
	if willSplit {
		if _, err := t.splitLeafLocked(leaf, nextGeneration); err != nil {
			// All capacity and shape checks happened before mutation.
			t.rejectLocked()
			return InsertReceipt{}, err
		}
		splits = 1
	}
	t.generation = nextGeneration
	t.refreshStatsLocked()
	located, _ := t.findLeafByRankLocked(rank)
	pageID := leaf.info.Page
	if located != nil {
		pageID = located.info.Page
	}
	return InsertReceipt{
		Key:        key,
		Page:       pageID,
		Splits:     splits,
		Generation: t.generation,
	}, nil
}

// Lookup reports the value stored for one key.
func (t *PageTree) Lookup(key string) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if key == "" {
		return "", false
	}
	rank, ranked := t.keyRanks[key]
	if !ranked {
		return "", false
	}
	leaf, ok := t.findLeafByRankLocked(rank)
	if !ok {
		return "", false
	}
	for index, candidate := range leaf.keys {
		if candidate == key {
			if index >= len(leaf.values) {
				return "", false
			}
			return leaf.values[index], true
		}
	}
	return "", false
}

// Delete removes one key. The key must be present. An accepted deletion
// advances the generation.
func (t *PageTree) Delete(key string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if key == "" {
		t.rejectLocked()
		return ErrInvalidArgument
	}
	rank, ranked := t.keyRanks[key]
	if !ranked {
		t.rejectLocked()
		return ErrKeyMissing
	}
	leaf, ok := t.findLeafByRankLocked(rank)
	if !ok {
		t.rejectLocked()
		return ErrKeyMissing
	}
	index := -1
	for i, candidate := range leaf.keys {
		if candidate == key {
			index = i
			break
		}
	}
	if index < 0 {
		t.rejectLocked()
		return ErrKeyMissing
	}
	leaf.keys = removeStringAt(leaf.keys, index)
	leaf.values = removeStringAt(leaf.values, index)
	leaf.ranks = removeUint64At(leaf.ranks, index)
	t.keyCount--
	t.generation++
	t.refreshStatsLocked()
	return nil
}

// Split splits one leaf, allocates a new page number, moves the upper half of
// the keys to it and inserts the separator in the parent. Splitting the root
// leaf also allocates a new internal root. The leaf must hold at least two
// keys and the tree must stay within the page ceiling.
func (t *PageTree) Split(leafID uint64) (SplitReport, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	leaf, ok := t.pages[leafID]
	if !ok || leaf == nil {
		t.rejectLocked()
		return SplitReport{}, ErrPageMissing
	}
	if leaf.info.State != PageLeaf {
		t.rejectLocked()
		return SplitReport{}, ErrNotLeaf
	}
	if len(leaf.keys) < 2 {
		t.rejectLocked()
		return SplitReport{}, ErrInvalidArgument
	}
	required := 1
	if leaf.info.Page == t.root {
		required = 2
	}
	if !t.hasPageCapacityLocked(required) {
		t.rejectLocked()
		return SplitReport{}, ErrPageLimit
	}
	leftCount := len(leaf.keys) / 2
	if pageBytes(leaf.keys[:leftCount], leaf.values[:leftCount]) > t.cfg.PageSize ||
		pageBytes(leaf.keys[leftCount:], leaf.values[leftCount:]) > t.cfg.PageSize {
		t.rejectLocked()
		return SplitReport{}, ErrPageLimit
	}
	nextGeneration := t.generation + 1
	report, err := t.splitLeafLocked(leaf, nextGeneration)
	if err != nil {
		t.rejectLocked()
		return SplitReport{}, err
	}
	t.generation = nextGeneration
	t.refreshStatsLocked()
	return report, nil
}

func (t *PageTree) childIndexLocked(parent *pageNode, childID uint64) int {
	for i, candidate := range parent.children {
		if candidate == childID {
			return i
		}
	}
	return -1
}

// RollbackSplit undoes the split recorded for one leaf. The keys that were
// moved to the new page return to the leaf, the separator and child pointer are
// removed from the parent, and the new page number leaves the table. The page
// generations of the leaf and of the removed page advance, so every handle
// captured before the rollback becomes stale. A leaf without a recorded split
// is rejected.
func (t *PageTree) RollbackSplit(leafID uint64) (SplitRollbackReport, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	leaf, ok := t.pages[leafID]
	if !ok || leaf == nil {
		t.rejectLocked()
		return SplitRollbackReport{}, ErrPageMissing
	}
	if leaf.info.State != PageLeaf {
		t.rejectLocked()
		return SplitRollbackReport{}, ErrNotLeaf
	}
	record := leaf.split
	if record == nil {
		t.rejectLocked()
		return SplitRollbackReport{}, ErrNoSplit
	}
	newPage, ok := t.pages[record.newPage]
	if !ok || newPage == nil || newPage.info.State != PageLeaf || newPage.split != nil {
		t.rejectLocked()
		return SplitRollbackReport{}, ErrNoSplit
	}

	var parent *pageNode
	childIndex := -1
	collapseRoot := false
	if record.newRoot != 0 {
		newRoot, rootOK := t.pages[record.newRoot]
		if !rootOK || newRoot == nil || record.newRoot != t.root {
			t.rejectLocked()
			return SplitRollbackReport{}, ErrNoSplit
		}
		childIndex = t.childIndexLocked(newRoot, leafID)
		if childIndex < 0 || childIndex+1 >= len(newRoot.children) ||
			newRoot.children[childIndex+1] != record.newPage ||
			childIndex >= len(newRoot.keys) || newRoot.keys[childIndex] != record.separator ||
			childIndex >= len(newRoot.ranks) || newRoot.ranks[childIndex] != record.ranks[0] {
			t.rejectLocked()
			return SplitRollbackReport{}, ErrNoSplit
		}
		parent = newRoot
		collapseRoot = len(newRoot.children) == 2 && childIndex == 0
	} else {
		parent, ok = t.pages[record.parent]
		if !ok || parent == nil || parent.info.State != PageInternal {
			t.rejectLocked()
			return SplitRollbackReport{}, ErrNoSplit
		}
		childIndex = t.childIndexLocked(parent, leafID)
		if childIndex < 0 || childIndex+1 >= len(parent.children) ||
			parent.children[childIndex+1] != record.newPage || childIndex >= len(parent.keys) ||
			parent.keys[childIndex] != record.separator || childIndex >= len(parent.ranks) ||
			parent.ranks[childIndex] != record.ranks[0] {
			t.rejectLocked()
			return SplitRollbackReport{}, ErrNoSplit
		}
	}

	if len(record.keys) != len(record.values) || len(record.keys) != len(record.ranks) {
		t.rejectLocked()
		return SplitRollbackReport{}, ErrNoSplit
	}
	mergedKeys := make([]string, 0, len(leaf.keys)+len(record.keys))
	mergedKeys = append(mergedKeys, leaf.keys...)
	mergedKeys = append(mergedKeys, record.keys...)
	mergedValues := make([]string, 0, len(leaf.values)+len(record.values))
	mergedValues = append(mergedValues, leaf.values...)
	mergedValues = append(mergedValues, record.values...)
	mergedRanks := make([]uint64, 0, len(leaf.ranks)+len(record.ranks))
	mergedRanks = append(mergedRanks, leaf.ranks...)
	mergedRanks = append(mergedRanks, record.ranks...)
	sort.Sort(pageEntries{keys: mergedKeys, values: mergedValues, ranks: mergedRanks})
	for i := 1; i < len(mergedKeys); i++ {
		if mergedKeys[i-1] == mergedKeys[i] || mergedKeys[i] == "" || mergedRanks[i-1] >= mergedRanks[i] {
			t.rejectLocked()
			return SplitRollbackReport{}, ErrNoSplit
		}
	}

	nextGeneration := t.generation + 1
	lostKeys := len(newPage.keys) - len(record.keys)
	if collapseRoot {
		delete(t.pages, record.newRoot)
		delete(t.pages, record.newPage)
		heap.Push(&t.free, record.newRoot)
		heap.Push(&t.free, record.newPage)
		leaf.info.Parent = 0
		leaf.info.Level = 1
		t.root = leafID
	} else {
		parent.children = removeUint64At(parent.children, childIndex+1)
		parent.keys = removeStringAt(parent.keys, childIndex)
		parent.ranks = removeUint64At(parent.ranks, childIndex)
		delete(t.pages, record.newPage)
		heap.Push(&t.free, record.newPage)
	}
	leaf.info.Generation = nextGeneration
	newPage.info.Generation = nextGeneration
	leaf.keys = mergedKeys
	leaf.values = mergedValues
	leaf.ranks = mergedRanks
	leaf.split = nil
	t.leafCount--
	t.keyCount -= lostKeys
	if t.keyCount < 0 {
		t.keyCount = 0
	}
	t.generation = nextGeneration
	t.stats.Rollbacks++
	t.refreshStatsLocked()
	return SplitRollbackReport{
		Leaf:       leafID,
		Page:       record.newPage,
		Reunited:   len(record.keys),
		PageCount:  len(t.pages),
		Generation: t.generation,
	}, nil
}

type pageEntries struct {
	keys   []string
	values []string
	ranks  []uint64
}

func (p pageEntries) Len() int           { return len(p.keys) }
func (p pageEntries) Less(i, j int) bool { return p.ranks[i] < p.ranks[j] }
func (p pageEntries) Swap(i, j int) {
	p.keys[i], p.keys[j] = p.keys[j], p.keys[i]
	p.values[i], p.values[j] = p.values[j], p.values[i]
	p.ranks[i], p.ranks[j] = p.ranks[j], p.ranks[i]
}

// CapturePage returns a handle for one leaf and retains it until an expiry
// pass drops it. The handle records the page generation and the capture
// sequence.
func (t *PageTree) CapturePage(leafID uint64) (PageHandle, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	leaf, ok := t.pages[leafID]
	if !ok || leaf == nil {
		t.rejectLocked()
		return PageHandle{}, ErrPageMissing
	}
	if leaf.info.State != PageLeaf {
		t.rejectLocked()
		return PageHandle{}, ErrNotLeaf
	}
	if t.capturedCountLocked() >= t.cfg.MaxCaptured {
		t.rejectLocked()
		return PageHandle{}, ErrCapturedLimit
	}
	t.sequence++
	handle := PageHandle{
		Page:       leafID,
		Leaf:       leafID,
		Generation: leaf.info.Generation,
		Split:      t.sequence,
	}
	t.captured = append(t.captured, handle)
	t.refreshStatsLocked()
	return handle, nil
}

func (t *PageTree) rankFitsLeafLocked(leaf *pageNode, rank uint64) bool {
	if leaf.info.Page == t.root {
		return true
	}
	parent, ok := t.pages[leaf.info.Parent]
	if !ok || parent == nil || parent.info.State != PageInternal {
		return false
	}
	index := t.childIndexLocked(parent, leaf.info.Page)
	if index < 0 {
		return false
	}
	if index > 0 && rank < parent.ranks[index-1] {
		return false
	}
	if index < len(parent.ranks) && rank >= parent.ranks[index] {
		return false
	}
	return true
}

func (t *PageTree) rankForLeafLocked(leaf *pageNode) (uint64, bool) {
	if leaf.info.Page == t.root {
		if t.nextRank > ^uint64(0)-rankStep {
			return 0, false
		}
		return t.nextRank + rankStep, true
	}
	parent, ok := t.pages[leaf.info.Parent]
	if !ok || parent == nil || parent.info.State != PageInternal {
		return 0, false
	}
	index := t.childIndexLocked(parent, leaf.info.Page)
	if index < 0 {
		return 0, false
	}
	var lower uint64
	if index > 0 {
		lower = parent.ranks[index-1]
	}
	upper := ^uint64(0)
	if index < len(parent.ranks) {
		upper = parent.ranks[index]
	}
	base := lower
	for _, rank := range leaf.ranks {
		if rank > base {
			base = rank
		}
	}
	if base == ^uint64(0) || base+1 >= upper {
		return 0, false
	}
	if upper == ^uint64(0) {
		if t.nextRank > ^uint64(0)-rankStep {
			return 0, false
		}
		return t.nextRank + rankStep, true
	}
	return base + (upper-base)/2, true
}

// WriteThrough writes one key directly into one leaf through a handle. The
// handle must still match the live generation of that page number; a handle
// captured before the page was rolled back or reused is rejected. An accepted
// write advances the generation.
func (t *PageTree) WriteThrough(handle PageHandle, key string, value string) (WriteReceipt, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	page, ok := t.pages[handle.Page]
	if !ok || page == nil || page.info.Generation != handle.Generation {
		t.rejectLocked()
		return WriteReceipt{}, ErrStalePage
	}
	if page.info.State != PageLeaf || handle.Leaf != handle.Page {
		t.rejectLocked()
		return WriteReceipt{}, ErrNotLeaf
	}
	if key == "" {
		t.rejectLocked()
		return WriteReceipt{}, ErrInvalidArgument
	}
	rank, ranked := t.keyRanks[key]
	if ranked {
		located, found := t.findLeafByRankLocked(rank)
		if found && leafContains(located, key) {
			t.rejectLocked()
			return WriteReceipt{}, ErrKeyExists
		}
	}
	if !ranked || !t.rankFitsLeafLocked(page, rank) {
		var ok bool
		rank, ok = t.rankForLeafLocked(page)
		if !ok {
			t.rejectLocked()
			return WriteReceipt{}, ErrPageLimit
		}
	}
	if len(page.keys) >= t.cfg.MaxKeys || pageBytes(page.keys, page.values)+len(key)+len(value) > t.cfg.PageSize {
		t.rejectLocked()
		return WriteReceipt{}, ErrPageLimit
	}
	index := sort.Search(len(page.ranks), func(i int) bool { return page.ranks[i] > rank })
	page.keys = insertStringAt(page.keys, index, key)
	page.values = insertStringAt(page.values, index, value)
	page.ranks = insertUint64At(page.ranks, index, rank)
	t.keyRanks[key] = rank
	if rank > t.nextRank {
		t.nextRank = rank
	}
	t.keyCount++
	t.generation++
	t.stats.Writes++
	t.refreshStatsLocked()
	return WriteReceipt{Page: handle.Page, Key: key, Generation: t.generation}, nil
}

// Page reports one held page.
func (t *PageTree) Page(pageID uint64) (PageInfo, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	page, ok := t.pages[pageID]
	if !ok || page == nil {
		return PageInfo{}, false
	}
	info := page.info
	info.Keys = len(page.keys)
	return info, true
}

// Pages reports every held page in ascending page number order.
func (t *PageTree) Pages() []PageInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	ids := make([]uint64, 0, len(t.pages))
	for pageID := range t.pages {
		ids = append(ids, pageID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	pages := make([]PageInfo, 0, len(ids))
	for _, pageID := range ids {
		page := t.pages[pageID]
		info := page.info
		info.Keys = len(page.keys)
		pages = append(pages, info)
	}
	return pages
}

// PageOrder reports the held page numbers in a stable traversal order. Two
// calls on the same state must return the same order, and a restored tree must
// reproduce the order of the tree it was exported from.
func (t *PageTree) PageOrder() []uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.capturedTreeOrderLocked()
}

// Expire drops at most ExpireBudget captured page handles, oldest capture
// first. Pages and keys are preserved. A pass that drops nothing leaves the
// generation unchanged.
func (t *PageTree) Expire() (ExpireReport, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	expired := 0
	for expired < t.cfg.ExpireBudget && t.capturePos < len(t.captured) {
		t.capturePos++
		expired++
	}
	if t.capturePos == len(t.captured) {
		t.captured = nil
		t.capturePos = 0
	} else if t.capturePos > 1024 && t.capturePos*2 > len(t.captured) {
		copy(t.captured, t.captured[t.capturePos:])
		t.captured = t.captured[:len(t.captured)-t.capturePos]
		t.capturePos = 0
	}
	budgetLeft := t.cfg.ExpireBudget - expired
	if budgetLeft < 0 {
		budgetLeft = 0
	}
	if expired > 0 {
		t.generation++
		t.stats.Expired += int64(expired)
	}
	t.refreshStatsLocked()
	return ExpireReport{
		Examined:   expired,
		Expired:    expired,
		Retained:   t.capturedCountLocked(),
		BudgetLeft: budgetLeft,
		Generation: t.generation,
	}, nil
}

const snapshotMagic = "page-tree-snapshot-v1\n"

type snapshotState struct {
	Config     TreeConfig
	Generation uint64
	Root       uint64
	NextPage   uint64
	Sequence   uint64
	NextRank   uint64
	Free       []uint64
	KeyRanks   []snapshotKeyRank
	Pages      []snapshotPage
	Captured   []PageHandle
	Stats      TreeStats
}

type snapshotKeyRank struct {
	Key  string
	Rank uint64
}

type snapshotPage struct {
	Info     PageInfo
	Keys     []string
	Values   []string
	Ranks    []uint64
	Children []uint64
	Split    *snapshotSplit
}

type snapshotSplit struct {
	NewPage   uint64
	NewRoot   uint64
	Parent    uint64
	Separator string
	Keys      []string
	Values    []string
	Ranks     []uint64
	Moved     int
}

// Snapshot exports the whole tree state as opaque bytes.
func (t *PageTree) Snapshot() ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := snapshotState{
		Config:     t.cfg,
		Generation: t.generation,
		Root:       t.root,
		NextPage:   t.nextPage,
		Sequence:   t.sequence,
		NextRank:   t.nextRank,
		Free:       append([]uint64(nil), t.free...),
		KeyRanks:   make([]snapshotKeyRank, 0, len(t.keyRanks)),
		Captured:   append([]PageHandle(nil), t.captured[t.capturePos:]...),
		Stats:      t.stats,
	}
	for key, rank := range t.keyRanks {
		state.KeyRanks = append(state.KeyRanks, snapshotKeyRank{Key: key, Rank: rank})
	}
	sort.Slice(state.KeyRanks, func(i, j int) bool { return state.KeyRanks[i].Key < state.KeyRanks[j].Key })
	ids := make([]uint64, 0, len(t.pages))
	for pageID := range t.pages {
		ids = append(ids, pageID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, pageID := range ids {
		page := t.pages[pageID]
		info := page.info
		info.Keys = len(page.keys)
		entry := snapshotPage{
			Info:     info,
			Keys:     append([]string(nil), page.keys...),
			Values:   append([]string(nil), page.values...),
			Ranks:    append([]uint64(nil), page.ranks...),
			Children: append([]uint64(nil), page.children...),
		}
		if page.split != nil {
			entry.Split = &snapshotSplit{
				NewPage:   page.split.newPage,
				NewRoot:   page.split.newRoot,
				Parent:    page.split.parent,
				Separator: page.split.separator,
				Keys:      append([]string(nil), page.split.keys...),
				Values:    append([]string(nil), page.split.values...),
				Ranks:     append([]uint64(nil), page.split.ranks...),
				Moved:     page.split.moved,
			}
		}
		state.Pages = append(state.Pages, entry)
	}

	var payload bytes.Buffer
	if err := gob.NewEncoder(&payload).Encode(&state); err != nil {
		return nil, err
	}
	data := make([]byte, 0, len(snapshotMagic)+payload.Len()+sha256.Size)
	data = append(data, snapshotMagic...)
	data = append(data, payload.Bytes()...)
	sum := sha256.Sum256(data)
	data = append(data, sum[:]...)
	return data, nil
}

func decodeSnapshot(data []byte) (*PageTree, error) {
	if len(data) <= len(snapshotMagic)+sha256.Size ||
		string(data[:len(snapshotMagic)]) != snapshotMagic {
		return nil, ErrBadSnapshot
	}
	body := data[:len(data)-sha256.Size]
	checksum := data[len(data)-sha256.Size:]
	sum := sha256.Sum256(body)
	if !bytes.Equal(sum[:], checksum) {
		return nil, ErrBadSnapshot
	}
	var state snapshotState
	if err := gob.NewDecoder(bytes.NewReader(body[len(snapshotMagic):])).Decode(&state); err != nil {
		return nil, ErrBadSnapshot
	}
	if !validConfig(state.Config) || len(state.Pages) == 0 || state.Root == 0 ||
		state.NextPage == 0 || state.Config.MaxPages < len(state.Pages) {
		return nil, ErrBadSnapshot
	}

	tree := &PageTree{
		cfg:        state.Config,
		generation: state.Generation,
		root:       state.Root,
		nextPage:   state.NextPage,
		sequence:   state.Sequence,
		nextRank:   state.NextRank,
		pages:      make(map[uint64]*pageNode, len(state.Pages)),
		keyRanks:   make(map[string]uint64, len(state.KeyRanks)),
		free:       uint64Heap(append([]uint64(nil), state.Free...)),
		captured:   append([]PageHandle(nil), state.Captured...),
		stats:      state.Stats,
	}
	for _, entry := range state.KeyRanks {
		if entry.Key == "" || entry.Rank == 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := tree.keyRanks[entry.Key]; exists {
			return nil, ErrBadSnapshot
		}
		tree.keyRanks[entry.Key] = entry.Rank
	}
	maxPageID := uint64(0)
	maxRank := uint64(0)
	for _, entry := range state.Pages {
		if entry.Info.Page == 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := tree.pages[entry.Info.Page]; exists {
			return nil, ErrBadSnapshot
		}
		page := &pageNode{
			info:     entry.Info,
			keys:     append([]string(nil), entry.Keys...),
			values:   append([]string(nil), entry.Values...),
			ranks:    append([]uint64(nil), entry.Ranks...),
			children: append([]uint64(nil), entry.Children...),
		}
		page.info.Keys = len(page.keys)
		if len(page.ranks) != len(page.keys) || len(page.values) != len(page.keys) && page.info.State == PageLeaf {
			return nil, ErrBadSnapshot
		}
		for _, rank := range page.ranks {
			if rank == 0 {
				return nil, ErrBadSnapshot
			}
			if rank > maxRank {
				maxRank = rank
			}
		}
		if entry.Split != nil {
			if entry.Split.Moved != len(entry.Split.Keys) || len(entry.Split.Keys) != len(entry.Split.Values) ||
				len(entry.Split.Keys) != len(entry.Split.Ranks) || len(entry.Split.Keys) == 0 ||
				entry.Split.Separator != entry.Split.Keys[0] {
				return nil, ErrBadSnapshot
			}
			page.split = &pageSplit{
				newPage:   entry.Split.NewPage,
				newRoot:   entry.Split.NewRoot,
				parent:    entry.Split.Parent,
				separator: entry.Split.Separator,
				keys:      append([]string(nil), entry.Split.Keys...),
				values:    append([]string(nil), entry.Split.Values...),
				ranks:     append([]uint64(nil), entry.Split.Ranks...),
				moved:     entry.Split.Moved,
			}
		}
		tree.pages[entry.Info.Page] = page
		if entry.Info.Page > maxPageID {
			maxPageID = entry.Info.Page
		}
	}
	if state.NextRank < maxRank {
		return nil, ErrBadSnapshot
	}
	for _, rank := range tree.keyRanks {
		if rank > state.NextRank {
			return nil, ErrBadSnapshot
		}
	}

	freeSeen := make(map[uint64]bool, len(tree.free))
	for _, pageID := range tree.free {
		if pageID == 0 || pageID >= state.NextPage || freeSeen[pageID] || tree.pages[pageID] != nil {
			return nil, ErrBadSnapshot
		}
		freeSeen[pageID] = true
		if pageID > maxPageID {
			maxPageID = pageID
		}
	}
	if state.NextPage <= maxPageID {
		return nil, ErrBadSnapshot
	}
	heap.Init(&tree.free)

	var lastSequence uint64
	for _, handle := range tree.captured {
		if handle.Page == 0 || handle.Page != handle.Leaf || handle.Split == 0 ||
			handle.Split < lastSequence || handle.Split > tree.sequence {
			return nil, ErrBadSnapshot
		}
		lastSequence = handle.Split
	}

	tree.leafCount = 0
	tree.keyCount = 0
	for _, page := range tree.pages {
		if page.info.State == PageLeaf {
			tree.leafCount++
			tree.keyCount += len(page.keys)
			for i, key := range page.keys {
				if tree.keyRanks[key] != page.ranks[i] {
					return nil, ErrBadSnapshot
				}
			}
		}
	}
	tree.capturePos = 0
	if !tree.splitRecordsValidLocked() {
		return nil, ErrBadSnapshot
	}
	audit := tree.auditLocked()
	if !audit.Consistent || audit.Reachable != len(tree.pages) {
		return nil, ErrBadSnapshot
	}
	return tree, nil
}

func (t *PageTree) splitRecordsValidLocked() bool {
	for pageID, page := range t.pages {
		if page.split == nil {
			continue
		}
		record := page.split
		if page.info.State != PageLeaf || record.newPage == 0 || record.newPage == pageID ||
			record.parent == 0 || len(record.keys) == 0 || record.moved != len(record.keys) ||
			len(record.keys) != len(record.values) || len(record.keys) != len(record.ranks) ||
			record.keys[0] != record.separator {
			return false
		}
		newPage, ok := t.pages[record.newPage]
		if !ok || newPage.info.State != PageLeaf || newPage.info.Parent != record.parent {
			return false
		}
		if record.newRoot != 0 {
			newRoot, ok := t.pages[record.newRoot]
			if !ok || record.newRoot != t.root || record.parent != record.newRoot ||
				page.info.Parent != record.newRoot {
				return false
			}
			index := t.childIndexLocked(newRoot, pageID)
			if index < 0 || index+1 >= len(newRoot.children) ||
				newRoot.children[index+1] != record.newPage || index >= len(newRoot.keys) ||
				newRoot.keys[index] != record.separator || index >= len(newRoot.ranks) ||
				newRoot.ranks[index] != record.ranks[0] {
				return false
			}
		} else {
			parent, ok := t.pages[record.parent]
			if !ok || parent.info.State != PageInternal || page.info.Parent != record.parent {
				return false
			}
			index := t.childIndexLocked(parent, pageID)
			if index < 0 || index+1 >= len(parent.children) ||
				parent.children[index+1] != record.newPage || index >= len(parent.keys) ||
				parent.keys[index] != record.separator || index >= len(parent.ranks) ||
				parent.ranks[index] != record.ranks[0] {
				return false
			}
		}
	}
	return true
}

// Restore replaces the whole tree state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched. The
// restored generation must not move backwards.
func (t *PageTree) Restore(data []byte) error {
	restored, err := decodeSnapshot(data)
	if err != nil {
		t.mu.Lock()
		t.rejectLocked()
		t.mu.Unlock()
		return ErrBadSnapshot
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if restored.generation < t.generation {
		restored.generation = t.generation
	}
	t.cfg = restored.cfg
	t.generation = restored.generation
	t.root = restored.root
	t.nextPage = restored.nextPage
	t.sequence = restored.sequence
	t.nextRank = restored.nextRank
	t.pages = restored.pages
	t.keyRanks = restored.keyRanks
	t.free = restored.free
	t.captured = restored.captured
	t.capturePos = restored.capturePos
	t.leafCount = restored.leafCount
	t.keyCount = restored.keyCount
	t.stats = restored.stats
	t.refreshStatsLocked()
	return nil
}
