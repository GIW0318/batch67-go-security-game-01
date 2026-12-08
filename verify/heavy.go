package main

import (
	"fmt"
	"sort"
	"time"

	impl "gsb/batch67-go-safety-auth-02"
)

// wideChain builds an 8-layer chain with 48 concrete policies per layer
// (384 nodes total), staying just under the 512 scan budget.
func wideChain(seed int, perLayer int) impl.PolicyChain {
	alphabet := make([]string, perLayer)
	for i := range alphabet {
		alphabet[i] = fmt.Sprintf("1.2.9.%d.%d", seed%7+1, i+1)
	}
	cfg := impl.PolicyConfig{
		AnchorFingerprint:  "anchor-1",
		InitialPolicies:    []string{pA},
		PolicyVersion:      "heavy",
		MaxChainLength:     16,
		MaxPoliciesPerCert: perLayer + 4,
		MaxMappingFanout:   perLayer + 4,
		MaxTreeNodes:       512,
	}
	_ = cfg
	layers := 8
	steps := make([]impl.PolicyStep, 0, layers)
	for li := 0; li < layers; li++ {
		last := li == layers-1
		step := impl.PolicyStep{
			Subject:         fmt.Sprintf("wide-%d", li),
			Policies:        append([]string{}, alphabet...),
			InhibitMapping:  1,
			RequireExplicit: 1,
			EndEntity:       last,
		}
		if li == 0 {
			// Bootstrap the wide domain from the single initial policy.
			step.Mapping = map[string][]string{pA: append([]string{}, alphabet...)}
		}
		steps = append(steps, step)
	}
	return impl.PolicyChain{AnchorFingerprint: "anchor-1", Steps: steps}
}

func runBenchHeavy(iters int) error {
	perLayer := 48
	chain := wideChain(1, perLayer)
	cfg := impl.PolicyConfig{
		AnchorFingerprint:  "anchor-1",
		InitialPolicies:    []string{pA},
		PolicyVersion:      "heavy",
		MaxChainLength:     16,
		MaxPoliciesPerCert: perLayer + 4,
		MaxMappingFanout:   perLayer + 4,
		MaxTreeNodes:       512,
	}
	tree := impl.NewCertPolicyTree(cfg)
	v, err := tree.Evaluate(chain)
	if err != nil {
		return err
	}
	fmt.Printf("bench-heavy: layers=%d perLayer=%d usable=%v nodesScanned=%d (limit 512)\n",
		len(chain.Steps), perLayer, v.Usable, len(v.Nodes))
	if !v.Usable {
		return fmt.Errorf("wide chain should be usable")
	}
	if len(v.Nodes) > 512 {
		return fmt.Errorf("node scan %d > 512", len(v.Nodes))
	}
	if err := validateNodeIntegrity(v); err != nil {
		return err
	}

	durations := make([]time.Duration, 0, iters)
	maxNodes := 0
	for i := 0; i < iters; i++ {
		c := wideChain(i, perLayer)
		c.Steps[len(c.Steps)-1].Subject = fmt.Sprintf("wide-ee-%d", i)
		t0 := time.Now()
		got, err := tree.Evaluate(c)
		durations = append(durations, time.Since(t0))
		if err != nil {
			return fmt.Errorf("heavy cold eval %d: %w", i, err)
		}
		if len(got.Nodes) > maxNodes {
			maxNodes = len(got.Nodes)
		}
	}
	sorted := append([]time.Duration{}, durations...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	p99 := sorted[int(float64(len(sorted)-1)*0.99)]
	maxD := sorted[len(sorted)-1]
	fmt.Printf("  HEAVY cold iters=%d p50=%s p99=%s p99.9=%s max=%s  (threshold p99<=20ms)\n",
		iters, sorted[len(sorted)/2], p99, sorted[int(float64(len(sorted)-1)*0.999)], maxD)
	fmt.Printf("  maxNodes=%d -> %s\n", maxNodes, map[bool]string{true: "PASS", false: "FAIL"}[p99 <= 20*time.Millisecond && maxNodes <= 512])
	if p99 > 20*time.Millisecond {
		return fmt.Errorf("heavy p99 %s > 20ms", p99)
	}

	// Negative control: 8 layers x 80 = 640 nodes must hit the node budget.
	big := wideChain(2, 80)
	bigCfg := cfg
	bigCfg.MaxPoliciesPerCert = 90
	bigCfg.MaxMappingFanout = 90
	bigTree := impl.NewCertPolicyTree(bigCfg)
	_, err = bigTree.Evaluate(big)
	if err == nil || !containsErr(err, impl.ErrPolicyBudget) {
		return fmt.Errorf("oversized chain error=%v want ErrPolicyBudget", err)
	}
	fmt.Println("  oversized 640-node chain -> ErrPolicyBudget (bounded, no cache write) PASS")
	if _, ok := bigTree.Verdict("any-key"); ok {
		return fmt.Errorf("budget rejection cached a verdict")
	}
	return nil
}

func containsErr(err error, target error) bool {
	return err != nil && stringsContains(err.Error(), target.Error())
}

func stringsContains(s, sub string) bool {
	return len(s) >= len(sub) && indexOf(s, sub) >= 0
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// runOracleHeavy generates wide multi-layer chains close to the 512-node
// scan bound and cross-checks the product against the independent oracle.
func runOracleHeavy(probes int, seed int64) error {
	rng := randNew(seed)
	mis := 0
	usableMiss := 0
	maxNodes := 0
	for i := 0; i < probes; i++ {
		perLayer := 18 + rngInt(rng, 40) // 18..57
		layers := 4 + rngInt(rng, 5)     // 4..8
		alphabet := make([]string, perLayer)
		for k := range alphabet {
			alphabet[k] = fmt.Sprintf("1.2.9.h.%d.%d", seed%13+1, k+1)
		}
		cfg := impl.PolicyConfig{
			AnchorFingerprint:  "anchor-1",
			InitialPolicies:    []string{pA},
			PolicyVersion:      "heavy-oracle",
			MaxChainLength:     16,
			MaxPoliciesPerCert: perLayer + 6,
			MaxMappingFanout:   perLayer + 6,
			MaxTreeNodes:       512,
		}
		steps := make([]impl.PolicyStep, 0, layers)
		for li := 0; li < layers; li++ {
			last := li == layers-1
			pols := append([]string{}, alphabet...)
			if rngInt(rng, 3) == 0 && len(pols) > 0 {
				pols = append(pols, pols[rngInt(rng, len(pols))]) // duplicate id
			}
			if rngInt(rng, 5) == 0 {
				pols = append(pols, pW) // wildcard
			}
			step := impl.PolicyStep{
				Subject:         fmt.Sprintf("h-%d-%d", i, li),
				Policies:        pols,
				InhibitMapping:  1,
				RequireExplicit: 1,
				EndEntity:       last,
			}
			if li == 0 {
				targets := append([]string{}, alphabet...)
				if rngInt(rng, 2) == 0 {
					targets = append(targets, alphabet[0], alphabet[0]) // duplicate targets / cycle-ish reuse
				}
				step.Mapping = map[string][]string{pA: targets}
			} else if rngInt(rng, 2) == 0 {
				// Random cyclic-ish mapping among alphabet ids across layers.
				key := alphabet[rngInt(rng, len(alphabet))]
				t1 := alphabet[rngInt(rng, len(alphabet))]
				t2 := alphabet[rngInt(rng, len(alphabet))]
				step.Mapping = map[string][]string{key: {t1, t2}}
			}
			steps = append(steps, step)
		}
		chain := impl.PolicyChain{AnchorFingerprint: "anchor-1", Steps: steps}
		tree := impl.NewCertPolicyTree(cfg)
		v, err := tree.Evaluate(chain)
		or := oracleEvaluate(cfg, chain)
		if len(v.Nodes) > maxNodes {
			maxNodes = len(v.Nodes)
		}
		bad := errKindOf(err) != or.errKind
		if err == nil && or.errKind == "" {
			if v.Usable != or.usable {
				bad = true
				if or.usable && !v.Usable {
					usableMiss++
				}
			}
			if len(v.Nodes) != or.nodes {
				bad = true
			}
			if err := validateNodeIntegrity(v); err != nil {
				fmt.Printf("  integrity: %v\n", err)
				bad = true
			}
		}
		if bad {
			mis++
			if mis <= 5 {
				fmt.Printf("  HEAVY-MISMATCH i=%d productErr=%v oracleErr=%q productUse=%v oracleUse=%v pNodes=%d oNodes=%d\n",
					i, err, or.errKind, v.Usable, or.usable, len(v.Nodes), or.nodes)
			}
		}
	}
	fmt.Printf("oracle-heavy: probes=%d misjudgements=%d usableMiss=%d maxNodes=%d (limit 512)\n", probes, mis, usableMiss, maxNodes)
	if mis != 0 || usableMiss != 0 || maxNodes > 512 {
		return fmt.Errorf("heavy oracle failed")
	}
	fmt.Println("oracle-heavy: PASS")
	return nil
}
