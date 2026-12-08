package task

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Errors reported while extending and evaluating one certificate policy tree.
var (
	ErrInvalidChain   = errors.New("invalid policy chain")
	ErrAnchorMismatch = errors.New("trust anchor fingerprint mismatch")
	ErrPolicyBudget   = errors.New("policy processing budget exceeded")
	ErrPolicyReject   = errors.New("policy chain rejected")
	ErrNotFound       = errors.New("cached policy verdict not found")
	ErrBadSnapshot    = errors.New("malformed snapshot")
)

// AnyPolicy is the wildcard policy identifier. It is accepted as a certificate
// policy but never becomes the valid policy of a tree node.
const AnyPolicy = "2.5.29.32.0"

const (
	cacheKeyPrefix      = "cert-policy-tree/v1/"
	snapshotMagic       = "gsb.cert-policy-tree.snapshot/v1"
	snapshotVersion     = 1
	defaultCacheCap     = 2048
	internalNodeCeiling = 4096
)

// PolicyConfig carries the trust anchor, the initial policy set and the hard
// processing limits. A non-positive limit means no bound.
type PolicyConfig struct {
	AnchorFingerprint  string
	InitialPolicies    []string
	PolicyVersion      string
	MaxChainLength     int
	MaxPoliciesPerCert int
	MaxMappingFanout   int
	MaxTreeNodes       int
}

// PolicyStep is one certificate of the chain from the trust anchor towards the
// end entity. Mapping holds issuer policy to subject policy associations;
// Qualifiers hold policy qualifiers that are carried but never used for
// acceptance.
type PolicyStep struct {
	Subject         string
	Policies        []string
	Mapping         map[string][]string
	Qualifiers      map[string][]string
	InhibitMapping  int
	RequireExplicit int
	EndEntity       bool
}

// PolicyChain is the ordered certificate path being evaluated.
type PolicyChain struct {
	AnchorFingerprint string
	Steps             []PolicyStep
}

// PolicyNode is one immutable node of a policy tree snapshot.
type PolicyNode struct {
	ID               int
	ValidPolicy      string
	ExpectedPolicies []string
	Qualifiers       []string
	Depth            int
	ParentID         int
}

// PolicyVerdict is the stored result of one chain evaluation.
type PolicyVerdict struct {
	Usable bool
	Key    string
	Nodes  []PolicyNode
	Pruned int
}

// PolicyStats reports evaluation and cache counters.
type PolicyStats struct {
	Evaluations int
	CacheHits   int
	Usable      int
	Unusable    int
	Pruned      int
}

// lruCache is a bounded insertion/LRU index over the verdict map.
type lruCache struct {
	ll    *list.List
	index map[string]*list.Element
}

func newLRU() *lruCache {
	return &lruCache{ll: list.New(), index: make(map[string]*list.Element)}
}

// CertPolicyTree owns the cached policy verdicts of processed chains.
type CertPolicyTree struct {
	cfg   PolicyConfig
	mu    sync.Mutex
	cache map[string]PolicyVerdict
	lru   *lruCache
	stats PolicyStats
}

// NewCertPolicyTree builds an empty policy tree cache.
func NewCertPolicyTree(cfg PolicyConfig) *CertPolicyTree {
	return &CertPolicyTree{
		cfg:   cfg,
		cache: make(map[string]PolicyVerdict),
		lru:   newLRU(),
	}
}

// Config returns the anchor, initial policy set and limits.
func (t *CertPolicyTree) Config() PolicyConfig {
	cfg := t.cfg
	cfg.InitialPolicies = cloneStringSlice(t.cfg.InitialPolicies)
	return cfg
}

// ChainDigest derives the deterministic digest of the whole chain
// (anchor fingerprint plus every ordered step and its maps/counters).
func ChainDigest(chain PolicyChain) (string, error) {
	var b strings.Builder
	b.WriteString("cpt-chain-digest/v1\n")
	writeCanonicalFrame(&b, "anchor", chain.AnchorFingerprint)
	writeCanonicalInt(&b, "steps", len(chain.Steps))
	for i := range chain.Steps {
		step := chain.Steps[i]
		writeCanonicalFrame(&b, "subject", step.Subject)
		writeCanonicalList(&b, "policies", step.Policies)
		writeCanonicalMap(&b, "mapping", step.Mapping)
		writeCanonicalMap(&b, "qualifiers", step.Qualifiers)
		writeCanonicalInt(&b, "inhibitMapping", step.InhibitMapping)
		writeCanonicalInt(&b, "requireExplicit", step.RequireExplicit)
		writeCanonicalBool(&b, "endEntity", step.EndEntity)
		b.WriteByte('\n')
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:]), nil
}

// CacheKey derives the cache key from the anchor fingerprint, initial policy
// set, chain digest and policy processing version. Every input that can change
// a verdict is bound into the key so a stale initial policy set can never be
// served under another entry.
func (t *CertPolicyTree) CacheKey(chain PolicyChain) (string, error) {
	digest, err := ChainDigest(chain)
	if err != nil {
		return "", err
	}
	return cacheKeyPrefix + t.cfg.PolicyVersion + "|" +
		t.cfg.AnchorFingerprint + "|" + canonicalStringList(t.cfg.InitialPolicies) +
		"|" + digest, nil
}

// Evaluate intersects the chain policies layer by layer and stores the result
// under its cache key. Branches are immutable; pruning never writes back to an
// earlier layer.
func (t *CertPolicyTree) Evaluate(chain PolicyChain) (PolicyVerdict, error) {
	key, err := t.CacheKey(chain)
	if err != nil {
		return PolicyVerdict{}, err
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if cached, ok := t.cache[key]; ok {
		t.stats.CacheHits++
		if element, exists := t.lru.index[key]; exists {
			t.lru.ll.MoveToFront(element)
		}
		return cloneVerdict(cached), nil
	}

	verdict, err := t.evaluateLocked(chain, key)
	if err != nil {
		return PolicyVerdict{}, err
	}

	t.stats.Evaluations++
	if verdict.Usable {
		t.stats.Usable++
	} else {
		t.stats.Unusable++
	}
	t.stats.Pruned += verdict.Pruned
	t.storeLocked(key, verdict)
	return cloneVerdict(verdict), nil
}

// Verdict returns a copy of one cached verdict.
func (t *CertPolicyTree) Verdict(key string) (PolicyVerdict, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	verdict, ok := t.cache[key]
	if !ok {
		return PolicyVerdict{}, false
	}
	return cloneVerdict(verdict), true
}

// Nodes returns a copy of the policy tree nodes stored under one key.
func (t *CertPolicyTree) Nodes(key string) ([]PolicyNode, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	verdict, ok := t.cache[key]
	if !ok {
		return nil, false
	}
	return cloneNodes(verdict.Nodes), true
}

// NodeAt returns one node of a cached policy tree.
func (t *CertPolicyTree) NodeAt(key string, id int) (PolicyNode, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	verdict, ok := t.cache[key]
	if !ok {
		return PolicyNode{}, false
	}
	for _, node := range verdict.Nodes {
		if node.ID == id {
			return cloneNode(node), true
		}
	}
	return PolicyNode{}, false
}

// Depth returns the maximum node depth of one cached policy tree.
func (t *CertPolicyTree) Depth(key string) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	verdict, ok := t.cache[key]
	if !ok {
		return 0, ErrNotFound
	}
	depth := 0
	for _, node := range verdict.Nodes {
		if node.Depth > depth {
			depth = node.Depth
		}
	}
	return depth, nil
}

// Invalidate drops one cached verdict and its tree.
func (t *CertPolicyTree) Invalidate(key string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.cache[key]; !ok {
		return false
	}
	delete(t.cache, key)
	if element, exists := t.lru.index[key]; exists {
		t.lru.ll.Remove(element)
		delete(t.lru.index, key)
	}
	return true
}

// Stats reports evaluation, cache and pruning counters.
func (t *CertPolicyTree) Stats() PolicyStats {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stats
}

// Snapshot exports the cache, policy trees and counters.
func (t *CertPolicyTree) Snapshot() ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	snapshot := snapshotFile{
		Magic:   snapshotMagic,
		Version: snapshotVersion,
		Stats:   t.stats,
		Entries: make([]snapshotEntry, 0, len(t.cache)),
	}
	keys := make([]string, 0, len(t.cache))
	for key := range t.cache {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		snapshot.Entries = append(snapshot.Entries, snapshotEntry{
			Key:     key,
			Verdict: t.cache[key],
		})
	}
	return json.MarshalIndent(snapshot, "", "  ")
}

// Restore replaces the cache from a snapshot. Malformed input leaves the
// current cache untouched and reports ErrBadSnapshot.
func (t *CertPolicyTree) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snapshot snapshotFile
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Magic != snapshotMagic || snapshot.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	entries := make([]snapshotEntry, 0, len(snapshot.Entries))
	for _, entry := range snapshot.Entries {
		if entry.Key == "" || entry.Verdict.Key != entry.Key {
			return ErrBadSnapshot
		}
		entries = append(entries, entry)
	}

	cache := make(map[string]PolicyVerdict, len(entries))
	lru := newLRU()
	for _, entry := range entries {
		verdict := entry.Verdict
		verdict.Key = entry.Key
		cache[entry.Key] = verdict
		element := lru.ll.PushFront(entry.Key)
		lru.index[entry.Key] = element
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	t.cache = cache
	t.lru = lru
	t.stats = snapshot.Stats
	return nil
}

// Reset clears every cached verdict and counter.
func (t *CertPolicyTree) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cache = make(map[string]PolicyVerdict)
	t.lru = newLRU()
	t.stats = PolicyStats{}
}

// ---- evaluation internals (caller holds t.mu) ----

type snapshotFile struct {
	Magic   string          `json:"magic"`
	Version int             `json:"version"`
	Stats   PolicyStats     `json:"stats"`
	Entries []snapshotEntry `json:"entries"`
}

type snapshotEntry struct {
	Key     string        `json:"key"`
	Verdict PolicyVerdict `json:"verdict"`
}

type layerCandidate struct {
	policy     string
	srcPolicy  string
	parentID   int
	explicit   bool
	qualifiers []string
}

func (t *CertPolicyTree) storeLocked(key string, verdict PolicyVerdict) {
	if element, ok := t.lru.index[key]; ok {
		t.lru.ll.MoveToFront(element)
		t.cache[key] = verdict
		return
	}
	t.cache[key] = verdict
	element := t.lru.ll.PushFront(key)
	t.lru.index[key] = element

	for t.lru.ll.Len() > defaultCacheCap {
		oldest := t.lru.ll.Back()
		if oldest == nil {
			break
		}
		oldKey, _ := oldest.Value.(string)
		t.lru.ll.Remove(oldest)
		delete(t.lru.index, oldKey)
		delete(t.cache, oldKey)
	}
}

// evaluateLocked runs the bounded layer-by-layer policy tree construction.
// It is pure with respect to the receiver: all state is local, so cyclic
// mapping graphs and repeated identifiers can only prune or terminate the
// expansion, never loop or escape the node budget.
func (t *CertPolicyTree) evaluateLocked(chain PolicyChain, key string) (PolicyVerdict, error) {
	cfg := t.cfg

	if len(chain.Steps) == 0 {
		return PolicyVerdict{}, ErrInvalidChain
	}
	if chain.AnchorFingerprint != cfg.AnchorFingerprint {
		return PolicyVerdict{}, ErrAnchorMismatch
	}
	if cfg.MaxChainLength > 0 && len(chain.Steps) > cfg.MaxChainLength {
		return PolicyVerdict{}, ErrPolicyBudget
	}
	for i := range chain.Steps {
		step := &chain.Steps[i]
		if len(step.Policies) == 0 {
			return PolicyVerdict{}, ErrInvalidChain
		}
		if cfg.MaxPoliciesPerCert > 0 && len(step.Policies) > cfg.MaxPoliciesPerCert {
			return PolicyVerdict{}, ErrPolicyBudget
		}
		for _, targets := range step.Mapping {
			if cfg.MaxMappingFanout > 0 && len(targets) > cfg.MaxMappingFanout {
				return PolicyVerdict{}, ErrPolicyBudget
			}
		}
	}

	maxNodes := cfg.MaxTreeNodes
	if maxNodes <= 0 {
		maxNodes = internalNodeCeiling
	}

	nodes := make([]PolicyNode, 0, minInt(64, maxNodes))
	nextID := 0
	pruned := 0

	// Frontier of valid policies entering the current layer. The initial
	// policy set is the relying party's accepted set at the trust anchor.
	active := uniqueOrderedStrings(cfg.InitialPolicies)
	previousNodeID := make(map[string]int)

	terminalExplicitGround := false
	pathRequiresExplicit := false

	for i := range chain.Steps {
		step := chain.Steps[i]
		depth := i + 1
		if step.RequireExplicit > 0 {
			pathRequiresExplicit = true
		}

		// Deduplicate the certificate's own policy identifiers. Repeated
		// identifiers are redundant branches and contribute to Pruned.
		certPolicies := make([]string, 0, len(step.Policies))
		certSeen := make(map[string]bool, len(step.Policies))
		containsWildcard := false
		for _, policy := range step.Policies {
			if policy == AnyPolicy {
				containsWildcard = true
			}
			if certSeen[policy] {
				pruned++
				continue
			}
			certSeen[policy] = true
			certPolicies = append(certPolicies, policy)
		}

		activeSet := make(map[string]bool, len(active))
		for _, policy := range active {
			activeSet[policy] = true
		}

		candidates := make([]layerCandidate, 0)
		candidatePos := make(map[string]int)
		addCandidate := func(policy, sourcePolicy string, parentID int, explicit bool, qualifiers []string) {
			if policy == "" || policy == AnyPolicy {
				return
			}
			if position, exists := candidatePos[policy]; exists {
				pruned++
				candidate := &candidates[position]
				if explicit {
					candidate.explicit = true
				}
				candidate.qualifiers = mergeQualifiers(candidate.qualifiers, qualifiers)
				return
			}
			candidatePos[policy] = len(candidates)
			candidates = append(candidates, layerCandidate{
				policy:     policy,
				srcPolicy:  sourcePolicy,
				parentID:   parentID,
				explicit:   explicit,
				qualifiers: cloneStringSlice(qualifiers),
			})
		}

		// (1) Explicit policy assertions that continue an active policy.
		for _, policy := range certPolicies {
			if policy == AnyPolicy {
				continue
			}
			if activeSet[policy] {
				addCandidate(policy, policy, previousNodeID[policy], true, step.Qualifiers[policy])
			}
		}

		// (2) Policy mapping. The layer counter gates expansion: a positive
		// InhibitMapping value means mapping associations are processed at
		// this layer; zero suppresses them (the counter has reached zero).
		if step.InhibitMapping > 0 {
			expandMapping := func(source string, targets []string) {
				targetSeen := make(map[string]bool, len(targets))
				for _, target := range targets {
					if target == AnyPolicy || target == "" {
						continue
					}
					if targetSeen[target] {
						pruned++
						continue
					}
					targetSeen[target] = true
					addCandidate(target, source, previousNodeID[source], true, step.Qualifiers[target])
				}
			}
			for _, source := range active {
				if targets, ok := step.Mapping[source]; ok {
					expandMapping(source, targets)
				}
			}
			if targets, ok := step.Mapping[AnyPolicy]; ok {
				for _, source := range active {
					expandMapping(source, targets)
				}
			}
		}

		// (3) A wildcard certificate policy is accepted but never becomes a
		// node: it carries every active concrete policy forward. Such a
		// pass-through is implicit grounding, not an explicit policy.
		if containsWildcard {
			for _, policy := range active {
				if _, exists := candidatePos[policy]; exists {
					continue
				}
				qualifiers := step.Qualifiers[policy]
				if qualifiers == nil {
					qualifiers = step.Qualifiers[AnyPolicy]
				}
				addCandidate(policy, policy, previousNodeID[policy], false, qualifiers)
			}
		}

		layerPolicies := make([]string, 0, len(candidates))
		currentNodeID := make(map[string]int, len(candidates))
		layerExpected := make([]string, 0, len(candidates))
		for _, candidate := range candidates {
			layerExpected = append(layerExpected, candidate.policy)
		}

		for _, candidate := range candidates {
			if len(nodes) >= maxNodes {
				return PolicyVerdict{}, ErrPolicyBudget
			}
			nextID++
			parentID := candidate.parentID
			if candidate.srcPolicy != "" {
				if id, ok := currentNodeID[candidate.srcPolicy]; ok {
					parentID = id
				} else if id, ok := previousNodeID[candidate.srcPolicy]; ok {
					parentID = id
				}
			}
			node := PolicyNode{
				ID:          nextID,
				ValidPolicy: candidate.policy,
				// All nodes of one layer share the immutable layer set; read
				// paths deep-copy before returning, so cached state stays safe.
				ExpectedPolicies: layerExpected,
				Qualifiers:       cloneStringSlice(candidate.qualifiers),
				Depth:            depth,
				ParentID:         parentID,
			}
			nodes = append(nodes, node)
			currentNodeID[candidate.policy] = node.ID
			layerPolicies = append(layerPolicies, candidate.policy)
		}

		active = layerPolicies
		previousNodeID = currentNodeID

		if i == len(chain.Steps)-1 {
			for _, candidate := range candidates {
				if candidate.explicit {
					terminalExplicitGround = true
				}
			}
		}
	}

	usable := len(active) > 0
	// An active explicit-policy constraint requires the terminal verdict to
	// rest on a concrete policy explicitly asserted/mapped by the end entity;
	// a wildcard-only terminal certificate cannot satisfy it.
	if usable && pathRequiresExplicit && !terminalExplicitGround {
		usable = false
	}

	return PolicyVerdict{
		Usable: usable,
		Key:    key,
		Nodes:  nodes,
		Pruned: pruned,
	}, nil
}

// ---- helpers ----

func cloneVerdict(verdict PolicyVerdict) PolicyVerdict {
	verdict.Nodes = cloneNodes(verdict.Nodes)
	return verdict
}

func cloneNodes(nodes []PolicyNode) []PolicyNode {
	if nodes == nil {
		return nil
	}
	out := make([]PolicyNode, len(nodes))
	for i, node := range nodes {
		out[i] = cloneNode(node)
	}
	return out
}

func cloneNode(node PolicyNode) PolicyNode {
	node.ExpectedPolicies = cloneStringSlice(node.ExpectedPolicies)
	node.Qualifiers = cloneStringSlice(node.Qualifiers)
	return node
}

func cloneStringSlice(values []string) []string {
	if values == nil {
		return nil
	}
	out := make([]string, len(values))
	copy(out, values)
	return out
}

func uniqueOrderedStrings(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func mergeQualifiers(first, second []string) []string {
	if len(first) == 0 {
		return cloneStringSlice(second)
	}
	if len(second) == 0 {
		return cloneStringSlice(first)
	}
	merged := make([]string, 0, len(first)+len(second))
	seen := make(map[string]bool, len(first)+len(second))
	for _, value := range append(append([]string{}, first...), second...) {
		if seen[value] {
			continue
		}
		seen[value] = true
		merged = append(merged, value)
	}
	return merged
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func canonicalStringList(list []string) string {
	var b strings.Builder
	writeCanonicalList(&b, "initial", list)
	return b.String()
}

func writeCanonicalFrame(b *strings.Builder, tag, value string) {
	fmt.Fprintf(b, "%s=%d:%s\n", tag, len(value), value)
}

func writeCanonicalInt(b *strings.Builder, tag string, value int) {
	fmt.Fprintf(b, "%s=%d\n", tag, value)
}

func writeCanonicalBool(b *strings.Builder, tag string, value bool) {
	if value {
		fmt.Fprintf(b, "%s=1\n", tag)
	} else {
		fmt.Fprintf(b, "%s=0\n", tag)
	}
}

func writeCanonicalList(b *strings.Builder, tag string, values []string) {
	fmt.Fprintf(b, "%s=[%d]", tag, len(values))
	for _, value := range values {
		fmt.Fprintf(b, " %d:%s", len(value), value)
	}
	b.WriteByte('\n')
}

func writeCanonicalMap(b *strings.Builder, tag string, values map[string][]string) {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	fmt.Fprintf(b, "%s={%d}", tag, len(keys))
	for _, key := range keys {
		targets := values[key]
		fmt.Fprintf(b, " %d:%s->[%d]", len(key), key, len(targets))
		for _, target := range targets {
			fmt.Fprintf(b, " %d:%s", len(target), target)
		}
	}
	b.WriteByte('\n')
}
