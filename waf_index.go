package task

import "container/heap"

// prefixIndex maps every possible prefix length of a request sample to the
// best enabled rule whose complete pattern equals that prefix.
//
// The common case is one rule per pattern: such a bucket stores the winner
// directly and allocates no auxiliary structure. A pattern shared by several
// rules keeps a binary heap ordered by the public winner rule. Mutations
// remove the exact heap member before changing its configuration, so the
// match path always reads the heap root and never scans a large bucket.
type prefixIndex struct {
	buckets map[string]prefixBucket
}

type prefixBucket struct {
	only *ruleEntry
	heap ruleHeap
}

type ruleHeap []*ruleEntry

func (heapRules ruleHeap) Len() int {
	return len(heapRules)
}

func (heapRules ruleHeap) Less(left, right int) bool {
	return ruleWins(heapRules[left], heapRules[right])
}

func (heapRules *ruleHeap) Swap(left, right int) {
	rules := *heapRules
	rules[left], rules[right] = rules[right], rules[left]
	rules[left].heapIndex = left
	rules[right].heapIndex = right
}

func (heapRules *ruleHeap) Push(value any) {
	entry := value.(*ruleEntry)
	entry.heapIndex = len(*heapRules)
	*heapRules = append(*heapRules, entry)
}

func (heapRules *ruleHeap) Pop() any {
	rules := *heapRules
	last := len(rules) - 1
	entry := rules[last]
	rules[last] = nil
	entry.heapIndex = -1
	*heapRules = rules[:last]
	return entry
}

func newPrefixIndex() *prefixIndex {
	return &prefixIndex{buckets: make(map[string]prefixBucket)}
}

func newPrefixIndexCapacity(capacity int) *prefixIndex {
	return &prefixIndex{buckets: make(map[string]prefixBucket, capacity)}
}

func (index *prefixIndex) rebuild(rules map[string]*ruleEntry) {
	clear(index.buckets)
	for _, entry := range rules {
		if !entry.removed && entry.enabled {
			index.add(entry)
		}
	}
}

func ruleWins(candidate, current *ruleEntry) bool {
	if candidate == nil || candidate.removed || !candidate.enabled {
		return false
	}
	if current == nil {
		return true
	}
	if candidate.spec.Priority != current.spec.Priority {
		return candidate.spec.Priority > current.spec.Priority
	}
	return candidate.spec.RuleID < current.spec.RuleID
}

func (index *prefixIndex) add(entry *ruleEntry) {
	if entry == nil || entry.removed || !entry.enabled {
		return
	}

	pattern := entry.spec.Pattern
	bucket, exists := index.buckets[pattern]
	if !exists {
		entry.heapIndex = -1
		index.buckets[pattern] = prefixBucket{only: entry}
		return
	}

	if bucket.heap == nil {
		heapRules := ruleHeap{bucket.only, entry}
		for position, member := range heapRules {
			member.heapIndex = position
		}
		heap.Init(&heapRules)
		bucket.heap = heapRules
		bucket.only = nil
	} else {
		heap.Push(&bucket.heap, entry)
	}
	index.buckets[pattern] = bucket
}

func (index *prefixIndex) remove(entry *ruleEntry) {
	if entry == nil {
		return
	}

	pattern := entry.spec.Pattern
	bucket, exists := index.buckets[pattern]
	if !exists {
		return
	}

	if bucket.heap == nil {
		if bucket.only == entry {
			entry.heapIndex = -1
			delete(index.buckets, pattern)
		}
		return
	}

	heapRules := &bucket.heap
	indexPosition := entry.heapIndex
	if indexPosition < 0 || indexPosition >= len(*heapRules) || (*heapRules)[indexPosition] != entry {
		return
	}
	heap.Remove(heapRules, indexPosition)
	if len(*heapRules) == 0 {
		delete(index.buckets, pattern)
		return
	}
	index.buckets[pattern] = bucket
}

func (index *prefixIndex) match(sample string) *ruleEntry {
	winner, _ := index.matchCount(sample)
	return winner
}

func (index *prefixIndex) winnerFor(pattern string) *ruleEntry {
	bucket, exists := index.buckets[pattern]
	if !exists {
		return nil
	}
	if bucket.heap != nil {
		return bucket.heap[0]
	}
	return bucket.only
}

// matchCount enumerates only the possible pattern prefixes of the sample.
// Each map hit contributes one current bucket winner; selecting among those
// winners is O(number of matching prefix lengths), while selecting inside a
// shared-pattern bucket is an O(1) heap-root read on the match path.
func (index *prefixIndex) matchCount(sample string) (*ruleEntry, int) {
	var best *ruleEntry
	comparisons := 0
	for length := 1; length <= len(sample); length++ {
		winner := index.winnerFor(sample[:length])
		if winner == nil {
			continue
		}
		comparisons++
		if ruleWins(winner, best) {
			best = winner
		}
	}
	return best, comparisons
}
