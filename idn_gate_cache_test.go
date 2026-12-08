package task

import (
	"fmt"
	"testing"
)

func TestVerdictCacheLRUBoundedAndGenerationClears(t *testing.T) {
	gate := NewIdnHomographGate(IdnConfig{
		MaxSegmentRunes: 64,
		MaxCandidates:   8,
		MaxDistance:     1,
		MaxEdits:        64,
	})
	if _, err := gate.PublishBrands([]BrandEntry{
		{Brand: "apple", Tld: "com"},
		{Brand: "paypal", Tld: "com"},
	}); err != nil {
		t.Fatalf("PublishBrands: %v", err)
	}

	total := maxVerdictCacheEntries + 64
	domainFor := func(index int) string {
		return fmt.Sprintf("cache-bounded-%05d.com", index)
	}
	for index := 0; index < total; index++ {
		if _, err := gate.Evaluate(domainFor(index)); err != nil {
			t.Fatalf("Evaluate(%q): %v", domainFor(index), err)
		}
	}

	oldestDomain := domainFor(0)
	newestDomain := domainFor(total - 1)
	gate.mu.Lock()
	if gate.lru.Len() != maxVerdictCacheEntries || len(gate.cache) != maxVerdictCacheEntries {
		gate.mu.Unlock()
		t.Fatalf("cache size lru=%d map=%d, want %d", gate.lru.Len(), len(gate.cache), maxVerdictCacheEntries)
	}
	if _, ok := gate.cache[oldestDomain]; ok {
		gate.mu.Unlock()
		t.Fatal("oldest cache key was not evicted")
	}
	newestElement, ok := gate.cache[newestDomain]
	if !ok {
		gate.mu.Unlock()
		t.Fatal("newest cache key is missing")
	}
	if gate.lru.Front() != newestElement {
		gate.mu.Unlock()
		t.Fatal("newest entry is not at the LRU front")
	}
	gate.mu.Unlock()

	first, err := gate.Evaluate(newestDomain)
	if err != nil {
		t.Fatalf("cache hit Evaluate: %v", err)
	}
	first.RawSegments[0] = "mutated-returned-slice"
	second, err := gate.Evaluate(newestDomain)
	if err != nil {
		t.Fatalf("second cache hit Evaluate: %v", err)
	}
	if second.RawSegments[0] != fmt.Sprintf("cache-bounded-%05d", total-1) {
		t.Fatalf("cached RawSegments aliased returned verdict: %q", second.RawSegments[0])
	}

	if _, err := gate.PublishBrands([]BrandEntry{{Brand: "example", Tld: "com"}}); err != nil {
		t.Fatalf("second PublishBrands: %v", err)
	}
	gate.mu.Lock()
	cacheSize := len(gate.cache)
	lruSize := gate.lru.Len()
	gate.mu.Unlock()
	if cacheSize != 0 || lruSize != 0 {
		t.Fatalf("cache survived snapshot generation: map=%d lru=%d", cacheSize, lruSize)
	}
	if _, ok := gate.VerdictOf(newestDomain); ok {
		t.Fatal("VerdictOf returned a verdict after generation change")
	}
	if _, err := gate.Evaluate(newestDomain); err != nil {
		t.Fatalf("recompute after publish: %v", err)
	}
	gate.mu.Lock()
	cacheSize = len(gate.cache)
	gate.mu.Unlock()
	if cacheSize != 1 {
		t.Fatalf("cache size after recompute=%d, want 1", cacheSize)
	}
}
