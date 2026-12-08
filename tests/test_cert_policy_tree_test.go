package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-auth-02"
)

const (
	policyOne   = "1.2.3.1"
	policyTwo   = "1.2.3.2"
	policyThree = "1.2.3.3"
)

func basePolicyConfig() impl.PolicyConfig {
	return impl.PolicyConfig{
		AnchorFingerprint:  "anchor-1",
		InitialPolicies:    []string{policyOne, policyTwo},
		PolicyVersion:      "v1",
		MaxChainLength:     8,
		MaxPoliciesPerCert: 8,
		MaxMappingFanout:   4,
		MaxTreeNodes:       64,
	}
}

func simplePolicyChain() impl.PolicyChain {
	return impl.PolicyChain{
		AnchorFingerprint: "anchor-1",
		Steps: []impl.PolicyStep{
			{Subject: "ca-1", Policies: []string{policyOne, policyTwo}, InhibitMapping: 1, RequireExplicit: 2},
			{Subject: "ee-1", Policies: []string{policyOne}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
		},
	}
}

func TestConfigAndEmptyChainRejected(t *testing.T) {
	tree := impl.NewCertPolicyTree(basePolicyConfig())
	cfg := tree.Config()
	if cfg.AnchorFingerprint != "anchor-1" || cfg.PolicyVersion != "v1" {
		t.Fatalf("config = %+v, want anchor-1 and v1", cfg)
	}
	if _, err := tree.Evaluate(impl.PolicyChain{AnchorFingerprint: "anchor-1"}); !errors.Is(err, impl.ErrInvalidChain) {
		t.Fatalf("empty chain error = %v, want ErrInvalidChain", err)
	}
	if _, err := tree.Evaluate(impl.PolicyChain{AnchorFingerprint: "anchor-1", Steps: []impl.PolicyStep{{Subject: "ca-1", Policies: []string{}}}}); !errors.Is(err, impl.ErrInvalidChain) {
		t.Fatalf("policy-less certificate error = %v, want ErrInvalidChain", err)
	}
}

func TestEvaluateBuildsPolicyNodes(t *testing.T) {
	tree := impl.NewCertPolicyTree(basePolicyConfig())
	verdict, err := tree.Evaluate(simplePolicyChain())
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if !verdict.Usable || len(verdict.Nodes) == 0 || verdict.Key == "" {
		t.Fatalf("verdict = %+v, want usable tree with a cache key", verdict)
	}
	maxDepth := 0
	hasEndPolicy := false
	for _, node := range verdict.Nodes {
		if node.Depth > maxDepth {
			maxDepth = node.Depth
		}
		if node.Depth == 2 && node.ValidPolicy == policyOne {
			hasEndPolicy = true
		}
	}
	if maxDepth != 2 || !hasEndPolicy {
		t.Fatalf("tree depth/hasEndPolicy = %d/%v, want 2/true", maxDepth, hasEndPolicy)
	}
}

func TestCacheKeyBindsAnchorPoliciesDigestAndVersion(t *testing.T) {
	tree := impl.NewCertPolicyTree(basePolicyConfig())
	first, err := tree.CacheKey(simplePolicyChain())
	if err != nil {
		t.Fatalf("CacheKey failed: %v", err)
	}
	second, err := tree.CacheKey(simplePolicyChain())
	if err != nil {
		t.Fatalf("CacheKey failed: %v", err)
	}
	if first == "" || first != second {
		t.Fatalf("cache keys = %q/%q, want deterministic", first, second)
	}
	otherAnchor := simplePolicyChain()
	otherAnchor.AnchorFingerprint = "anchor-2"
	anchorKey, err := tree.CacheKey(otherAnchor)
	if err != nil {
		t.Fatalf("CacheKey failed: %v", err)
	}
	if anchorKey == first {
		t.Fatal("cache key ignores the trust anchor")
	}
	otherVersion := basePolicyConfig()
	otherVersion.PolicyVersion = "v2"
	versionKey, err := impl.NewCertPolicyTree(otherVersion).CacheKey(simplePolicyChain())
	if err != nil {
		t.Fatalf("CacheKey failed: %v", err)
	}
	if versionKey == first {
		t.Fatal("cache key ignores the policy processing version")
	}
	otherInitial := basePolicyConfig()
	otherInitial.InitialPolicies = []string{policyOne}
	initialKey, err := impl.NewCertPolicyTree(otherInitial).CacheKey(simplePolicyChain())
	if err != nil {
		t.Fatalf("CacheKey failed: %v", err)
	}
	if initialKey == first {
		t.Fatal("cache key ignores the initial policy set")
	}
}

func TestAnchorFingerprintMismatchFails(t *testing.T) {
	tree := impl.NewCertPolicyTree(basePolicyConfig())
	chain := simplePolicyChain()
	chain.AnchorFingerprint = "anchor-9"
	if _, err := tree.Evaluate(chain); !errors.Is(err, impl.ErrAnchorMismatch) {
		t.Fatalf("anchor mismatch error = %v, want ErrAnchorMismatch", err)
	}
	if _, ok := tree.Verdict("any-key"); ok {
		t.Fatal("rejected chain produced a cached verdict")
	}
}

func TestAnyPolicyKeepsExpectedPolicies(t *testing.T) {
	tree := impl.NewCertPolicyTree(basePolicyConfig())
	chain := impl.PolicyChain{
		AnchorFingerprint: "anchor-1",
		Steps: []impl.PolicyStep{
			{Subject: "ca-1", Policies: []string{impl.AnyPolicy}, InhibitMapping: 0, RequireExplicit: 1},
			{Subject: "ee-1", Policies: []string{policyOne, policyTwo}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
		},
	}
	verdict, err := tree.Evaluate(chain)
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if !verdict.Usable {
		t.Fatalf("verdict = %+v, want usable", verdict)
	}
	seen := map[string]bool{}
	for _, node := range verdict.Nodes {
		if node.ValidPolicy == impl.AnyPolicy {
			t.Fatal("wildcard policy became a node valid policy")
		}
		if node.Depth == 2 {
			seen[node.ValidPolicy] = true
		}
	}
	if !seen[policyOne] || !seen[policyTwo] {
		t.Fatalf("end entity policies = %v, want both initial policies", seen)
	}
}

func TestPolicyMappingOnlyWithInhibitCounter(t *testing.T) {
	permitted := impl.PolicyChain{
		AnchorFingerprint: "anchor-1",
		Steps: []impl.PolicyStep{
			{Subject: "ca-1", Policies: []string{policyOne}, Mapping: map[string][]string{policyOne: {policyThree}}, InhibitMapping: 1, RequireExplicit: 1},
			{Subject: "ee-1", Policies: []string{policyThree}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
		},
	}
	tree := impl.NewCertPolicyTree(basePolicyConfig())
	verdict, err := tree.Evaluate(permitted)
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if !verdict.Usable {
		t.Fatalf("permitted mapping verdict = %+v, want usable", verdict)
	}
	mapped := false
	for _, node := range verdict.Nodes {
		if node.Depth == 2 && node.ValidPolicy == policyThree {
			mapped = true
		}
	}
	if !mapped {
		t.Fatal("mapped policy is missing from the tree")
	}

	inhibited := impl.PolicyChain{
		AnchorFingerprint: "anchor-1",
		Steps: []impl.PolicyStep{
			{Subject: "ca-1", Policies: []string{policyOne}, Mapping: map[string][]string{policyOne: {policyThree}}, InhibitMapping: 0, RequireExplicit: 1},
			{Subject: "ee-1", Policies: []string{policyThree}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
		},
	}
	other := impl.NewCertPolicyTree(basePolicyConfig())
	blocked, err := other.Evaluate(inhibited)
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if blocked.Usable {
		t.Fatalf("inhibited mapping verdict = %+v, want unusable", blocked)
	}
}

func TestDuplicatePolicyPrunesBranch(t *testing.T) {
	tree := impl.NewCertPolicyTree(basePolicyConfig())
	chain := impl.PolicyChain{
		AnchorFingerprint: "anchor-1",
		Steps: []impl.PolicyStep{
			{Subject: "ca-1", Policies: []string{policyOne, policyOne, policyTwo}, InhibitMapping: 1, RequireExplicit: 1},
			{Subject: "ee-1", Policies: []string{policyOne, policyTwo}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
		},
	}
	verdict, err := tree.Evaluate(chain)
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if !verdict.Usable || verdict.Pruned < 1 {
		t.Fatalf("verdict = %+v, want usable with a pruned duplicate", verdict)
	}
}

func TestMappingFanoutOverLimitRejects(t *testing.T) {
	cfg := basePolicyConfig()
	cfg.MaxMappingFanout = 1
	tree := impl.NewCertPolicyTree(cfg)
	chain := impl.PolicyChain{
		AnchorFingerprint: "anchor-1",
		Steps: []impl.PolicyStep{
			{Subject: "ca-1", Policies: []string{policyOne}, Mapping: map[string][]string{policyOne: {policyTwo, policyThree}}, InhibitMapping: 1, RequireExplicit: 1},
			{Subject: "ee-1", Policies: []string{policyTwo}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
		},
	}
	if _, err := tree.Evaluate(chain); !errors.Is(err, impl.ErrPolicyBudget) {
		t.Fatalf("fanout over limit error = %v, want ErrPolicyBudget", err)
	}
	if _, ok := tree.Verdict("any-key"); ok {
		t.Fatal("rejected chain produced a cached verdict")
	}
}

func TestChainLengthOverLimitRejects(t *testing.T) {
	cfg := basePolicyConfig()
	cfg.MaxChainLength = 1
	tree := impl.NewCertPolicyTree(cfg)
	if _, err := tree.Evaluate(simplePolicyChain()); !errors.Is(err, impl.ErrPolicyBudget) {
		t.Fatalf("chain over limit error = %v, want ErrPolicyBudget", err)
	}
}

func TestPoliciesPerCertOverLimitRejects(t *testing.T) {
	cfg := basePolicyConfig()
	cfg.MaxPoliciesPerCert = 1
	tree := impl.NewCertPolicyTree(cfg)
	if _, err := tree.Evaluate(simplePolicyChain()); !errors.Is(err, impl.ErrPolicyBudget) {
		t.Fatalf("policies per certificate over limit error = %v, want ErrPolicyBudget", err)
	}
}

func TestExplicitPolicyZeroRejectsUndecoratedEndEntity(t *testing.T) {
	cfg := basePolicyConfig()
	cfg.InitialPolicies = []string{policyOne}
	tree := impl.NewCertPolicyTree(cfg)
	chain := impl.PolicyChain{
		AnchorFingerprint: "anchor-1",
		Steps: []impl.PolicyStep{
			{Subject: "ca-1", Policies: []string{policyOne}, InhibitMapping: 1, RequireExplicit: 1},
			{Subject: "ee-1", Policies: []string{"9.9.9.9"}, InhibitMapping: 0, RequireExplicit: 0, EndEntity: true},
		},
	}
	verdict, err := tree.Evaluate(chain)
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if verdict.Usable {
		t.Fatalf("verdict = %+v, want unusable once explicit policy is required", verdict)
	}
}

func TestQualifiersRetainedWithoutAffectingAcceptance(t *testing.T) {
	tree := impl.NewCertPolicyTree(basePolicyConfig())
	chain := impl.PolicyChain{
		AnchorFingerprint: "anchor-1",
		Steps: []impl.PolicyStep{
			{Subject: "ca-1", Policies: []string{policyOne}, InhibitMapping: 1, RequireExplicit: 1},
			{Subject: "ee-1", Policies: []string{policyOne}, Qualifiers: map[string][]string{policyOne: {"qv-1"}}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
		},
	}
	verdict, err := tree.Evaluate(chain)
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if !verdict.Usable {
		t.Fatalf("verdict = %+v, want usable", verdict)
	}
	found := false
	for _, node := range verdict.Nodes {
		if node.Depth != 2 || node.ValidPolicy != policyOne {
			continue
		}
		for _, qualifier := range node.Qualifiers {
			if qualifier == "qv-1" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("policy qualifier was not retained on the node")
	}
	noQualifier := impl.PolicyChain{
		AnchorFingerprint: "anchor-1",
		Steps: []impl.PolicyStep{
			{Subject: "ca-1", Policies: []string{policyOne}, InhibitMapping: 1, RequireExplicit: 1},
			{Subject: "ee-1", Policies: []string{policyOne}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
		},
	}
	plain, err := impl.NewCertPolicyTree(basePolicyConfig()).Evaluate(noQualifier)
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if !plain.Usable {
		t.Fatalf("verdict without qualifiers = %+v, want usable", plain)
	}
}

func TestConcurrentEvaluateUsesSingleVerdict(t *testing.T) {
	tree := impl.NewCertPolicyTree(basePolicyConfig())
	chain := simplePolicyChain()

	const workers = 16
	var wg sync.WaitGroup
	keys := make(chan string, workers)
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			verdict, err := tree.Evaluate(chain)
			keys <- verdict.Key
			errs <- err
		}()
	}
	wg.Wait()
	close(keys)
	close(errs)

	first := ""
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Evaluate failed: %v", err)
		}
	}
	for key := range keys {
		if first == "" {
			first = key
			continue
		}
		if key != first {
			t.Fatalf("cache keys = %q/%q, want one verdict", first, key)
		}
	}
	stats := tree.Stats()
	if stats.Evaluations != 1 || stats.CacheHits != workers-1 {
		t.Fatalf("stats = %+v, want one evaluation and %d hits", stats, workers-1)
	}
}

func TestSnapshotRestorePreservesVerdict(t *testing.T) {
	tree := impl.NewCertPolicyTree(basePolicyConfig())
	verdict, err := tree.Evaluate(simplePolicyChain())
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	data, err := tree.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewCertPolicyTree(basePolicyConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	got, ok := restored.Verdict(verdict.Key)
	if !ok || got.Usable != verdict.Usable {
		t.Fatalf("restored verdict = %+v/%v, want usable %v", got, ok, verdict.Usable)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := restored.Verdict(verdict.Key); !ok {
		t.Fatal("failed restore dropped the cached verdict")
	}
}

func TestInvalidateAndStats(t *testing.T) {
	tree := impl.NewCertPolicyTree(basePolicyConfig())
	verdict, err := tree.Evaluate(simplePolicyChain())
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if !tree.Invalidate(verdict.Key) {
		t.Fatal("Invalidate reported an unknown key")
	}
	if _, ok := tree.Verdict(verdict.Key); ok {
		t.Fatal("invalidated verdict is still cached")
	}
	if _, err := tree.Evaluate(simplePolicyChain()); err != nil {
		t.Fatalf("re-evaluate failed: %v", err)
	}
	stats := tree.Stats()
	if stats.Evaluations != 2 || stats.Usable < 1 {
		t.Fatalf("stats = %+v, want two evaluations and one usable verdict", stats)
	}
}
