package main

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-safety-auth-02"
)

// Policy alphabet used by the generated acceptance workload.
var (
	pA = "1.2.3.1"
	pB = "1.2.3.2"
	pC = "1.2.3.3"
	pD = "1.2.3.4"
	pE = "1.2.3.5"
	pW = impl.AnyPolicy
)

func main() {
	cmd := "all"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var err error
	switch cmd {
	case "scenarios":
		err = runScenarios()
	case "edge":
		err = runEdge()
	case "oracle":
		rounds, perRound, seed := 120, 80, int64(20261209)
		if len(os.Args) > 2 {
			rounds, _ = strconv.Atoi(os.Args[2])
		}
		if len(os.Args) > 3 {
			perRound, _ = strconv.Atoi(os.Args[3])
		}
		if len(os.Args) > 4 {
			seed, _ = strconv.ParseInt(os.Args[4], 10, 64)
		}
		err = runOracle(rounds, perRound, seed)
	case "oracle-heavy":
		probes := 3000
		seed := int64(74268)
		if len(os.Args) > 2 {
			probes, _ = strconv.Atoi(os.Args[2])
		}
		if len(os.Args) > 3 {
			seed, _ = strconv.ParseInt(os.Args[3], 10, 64)
		}
		err = runOracleHeavy(probes, seed)
	case "bench":
		iters := 20000
		if len(os.Args) > 2 {
			iters, _ = strconv.Atoi(os.Args[2])
		}
		err = runBench(iters)
	case "bench-heavy":
		iters := 3000
		if len(os.Args) > 2 {
			iters, _ = strconv.Atoi(os.Args[2])
		}
		err = runBenchHeavy(iters)
	case "mem":
		err = runMem()
	case "stress":
		seconds, workers := 15, 32
		if len(os.Args) > 2 {
			seconds, _ = strconv.Atoi(os.Args[2])
		}
		if len(os.Args) > 3 {
			workers, _ = strconv.Atoi(os.Args[3])
		}
		err = runStress(time.Duration(seconds)*time.Second, workers)
	case "repro":
		err = runRepro()
	case "profile":
		cpuOut, traceOut := "artifacts/cpu.prof", "artifacts/trace.out"
		if len(os.Args) > 2 {
			cpuOut = os.Args[2]
		}
		if len(os.Args) > 3 {
			traceOut = os.Args[3]
		}
		err = runProfile(cpuOut, traceOut)
	case "all":
		err = runAll()
	case "buggy-loop":
		runBuggyLoop()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", cmd)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "VERIFY FAIL: %v\n", err)
		os.Exit(1)
	}
}

func okErr(label string, err error) {
	if err != nil {
		fmt.Printf("  [FAIL] %s: %v\n", label, err)
	} else {
		fmt.Printf("  [ok]   %s\n", label)
	}
}

// ---------- independent oracle ----------

type oracleResult struct {
	usable  bool
	nodes   int
	pruned  int
	errKind string // "", "invalid", "anchor", "budget"
}

func errKindOf(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, impl.ErrInvalidChain):
		return "invalid"
	case errors.Is(err, impl.ErrAnchorMismatch):
		return "anchor"
	case errors.Is(err, impl.ErrPolicyBudget):
		return "budget"
	default:
		return "other:" + err.Error()
	}
}

// oracleEvaluate is an independent, compact re-implementation of the layer
// semantics used as the acceptance reference. It is intentionally written in
// set/map style rather than the product's node-builder style.
func oracleEvaluate(cfg impl.PolicyConfig, chain impl.PolicyChain) oracleResult {
	if len(chain.Steps) == 0 {
		return oracleResult{errKind: "invalid"}
	}
	if chain.AnchorFingerprint != cfg.AnchorFingerprint {
		return oracleResult{errKind: "anchor"}
	}
	if cfg.MaxChainLength > 0 && len(chain.Steps) > cfg.MaxChainLength {
		return oracleResult{errKind: "budget"}
	}
	for i := range chain.Steps {
		s := &chain.Steps[i]
		if len(s.Policies) == 0 {
			return oracleResult{errKind: "invalid"}
		}
		if cfg.MaxPoliciesPerCert > 0 && len(s.Policies) > cfg.MaxPoliciesPerCert {
			return oracleResult{errKind: "budget"}
		}
		for _, targets := range s.Mapping {
			if cfg.MaxMappingFanout > 0 && len(targets) > cfg.MaxMappingFanout {
				return oracleResult{errKind: "budget"}
			}
		}
	}

	maxNodes := cfg.MaxTreeNodes
	if maxNodes <= 0 {
		maxNodes = 4096
	}

	active := dedupStrings(cfg.InitialPolicies)
	nodes := 0
	pruned := 0
	pathExplicit := false
	terminalExplicit := false

	for i := range chain.Steps {
		s := chain.Steps[i]
		if s.RequireExplicit > 0 {
			pathExplicit = true
		}
		uniqueCert := []string{}
		certSeen := map[string]bool{}
		wildcard := false
		for _, p := range s.Policies {
			if p == pW {
				wildcard = true
			}
			if certSeen[p] {
				pruned++
				continue
			}
			certSeen[p] = true
			uniqueCert = append(uniqueCert, p)
		}

		outPolicy := []string{}
		outPos := map[string]int{}
		outExplicit := map[string]bool{}
		addOut := func(p string, explicit bool) {
			if p == "" || p == pW {
				return
			}
			if pos, ok := outPos[p]; ok {
				pruned++
				if explicit {
					outExplicit[p] = true
				}
				_ = pos
				return
			}
			outPos[p] = len(outPolicy)
			outPolicy = append(outPolicy, p)
			outExplicit[p] = explicit
		}

		activeSet := map[string]bool{}
		for _, p := range active {
			activeSet[p] = true
		}
		for _, p := range uniqueCert {
			if p == pW {
				continue
			}
			if activeSet[p] {
				addOut(p, true)
			}
		}
		if s.InhibitMapping > 0 {
			expand := func(src string, targets []string) {
				seenTarget := map[string]bool{}
				for _, t := range targets {
					if t == pW || t == "" {
						continue
					}
					if seenTarget[t] {
						pruned++
						continue
					}
					seenTarget[t] = true
					addOut(t, true)
				}
			}
			for _, src := range active {
				if targets, ok := s.Mapping[src]; ok {
					expand(src, targets)
				}
			}
			if targets, ok := s.Mapping[pW]; ok {
				for _, src := range active {
					expand(src, targets)
				}
			}
		}
		if wildcard {
			for _, p := range active {
				if _, ok := outPos[p]; !ok {
					addOut(p, false)
				}
			}
		}

		nodes += len(outPolicy)
		if nodes > maxNodes {
			return oracleResult{errKind: "budget", nodes: nodes}
		}
		if i == len(chain.Steps)-1 {
			for _, p := range outPolicy {
				if outExplicit[p] {
					terminalExplicit = true
				}
			}
		}
		active = outPolicy
	}

	usable := len(active) > 0 && !(pathExplicit && !terminalExplicit)
	return oracleResult{usable: usable, nodes: nodes, pruned: pruned}
}

func dedupStrings(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, v := range in {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// ---------- deterministic labeled scenarios ----------

type scenario struct {
	name     string
	cfg      impl.PolicyConfig
	chain    impl.PolicyChain
	wantErr  string // "" / invalid / anchor / budget
	wantUse  bool
	wantNode int // -1 = don't care
	tag      string
}

func auditCfg() impl.PolicyConfig {
	return impl.PolicyConfig{
		AnchorFingerprint:  "anchor-1",
		InitialPolicies:    []string{pA, pB},
		PolicyVersion:      "v1",
		MaxChainLength:     12,
		MaxPoliciesPerCert: 12,
		MaxMappingFanout:   6,
		MaxTreeNodes:       512,
	}
}

func canonicalScenarios() []scenario {
	cfg := auditCfg()
	sc := []scenario{
		{
			name: "baseline-two-layer-intersection", tag: "baseline", cfg: cfg,
			chain: impl.PolicyChain{AnchorFingerprint: "anchor-1", Steps: []impl.PolicyStep{
				{Subject: "ca", Policies: []string{pA, pB}, InhibitMapping: 1, RequireExplicit: 1},
				{Subject: "ee", Policies: []string{pA}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
			}},
			wantUse: true, wantNode: 3,
		},
		{
			name: "mapping-permitted-counter-positive", tag: "mapping", cfg: cfg,
			chain: impl.PolicyChain{AnchorFingerprint: "anchor-1", Steps: []impl.PolicyStep{
				{Subject: "ca", Policies: []string{pA}, Mapping: map[string][]string{pA: {pC}}, InhibitMapping: 1, RequireExplicit: 1},
				{Subject: "ee", Policies: []string{pC}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
			}},
			wantUse: true, wantNode: 3,
		},
		{
			name: "mapping-suppressed-counter-zero", tag: "mapping", cfg: cfg,
			chain: impl.PolicyChain{AnchorFingerprint: "anchor-1", Steps: []impl.PolicyStep{
				{Subject: "ca", Policies: []string{pA}, Mapping: map[string][]string{pA: {pC}}, InhibitMapping: 0, RequireExplicit: 1},
				{Subject: "ee", Policies: []string{pC}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
			}},
			wantUse: false, wantNode: 1,
		},
		{
			name: "cycle-self-map-terminates-usable", tag: "cycle", cfg: cfg,
			chain: impl.PolicyChain{AnchorFingerprint: "anchor-1", Steps: []impl.PolicyStep{
				{Subject: "ca", Policies: []string{pA}, Mapping: map[string][]string{pA: {pA, pB}, pB: {pA}}, InhibitMapping: 1, RequireExplicit: 1},
				{Subject: "ee", Policies: []string{pB}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
			}},
			wantUse: true, wantNode: 3,
		},
		{
			name: "cycle-two-node-map-unreachable-ee", tag: "cycle", cfg: cfg,
			chain: impl.PolicyChain{AnchorFingerprint: "anchor-1", Steps: []impl.PolicyStep{
				{Subject: "ca", Policies: []string{pA}, Mapping: map[string][]string{pA: {pB}, pB: {pA}}, InhibitMapping: 1, RequireExplicit: 1},
				{Subject: "ee", Policies: []string{pD}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
			}},
			wantUse: false, wantNode: 2,
		},
		{
			name: "cycle-across-three-layers", tag: "cycle", cfg: cfg,
			chain: impl.PolicyChain{AnchorFingerprint: "anchor-1", Steps: []impl.PolicyStep{
				{Subject: "ca1", Policies: []string{pA}, Mapping: map[string][]string{pA: {pB}}, InhibitMapping: 1, RequireExplicit: 1},
				{Subject: "ca2", Policies: []string{pB}, Mapping: map[string][]string{pB: {pA}}, InhibitMapping: 1, RequireExplicit: 1},
				{Subject: "ca3", Policies: []string{pA}, Mapping: map[string][]string{pA: {pC}}, InhibitMapping: 1, RequireExplicit: 1},
				{Subject: "ee", Policies: []string{pC}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
			}},
			wantUse: true, wantNode: 7,
		},
		{
			name: "duplicate-policy-ids-pruned", tag: "duplicate", cfg: cfg,
			chain: impl.PolicyChain{AnchorFingerprint: "anchor-1", Steps: []impl.PolicyStep{
				{Subject: "ca", Policies: []string{pA, pA, pB, pB}, InhibitMapping: 1, RequireExplicit: 1},
				{Subject: "ee", Policies: []string{pA, pA, pB}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
			}},
			wantUse: true, wantNode: 4,
		},
		{
			name: "duplicate-mapping-targets-and-convergence", tag: "duplicate", cfg: cfg,
			chain: impl.PolicyChain{AnchorFingerprint: "anchor-1", Steps: []impl.PolicyStep{
				{Subject: "ca", Policies: []string{pA, pC}, Mapping: map[string][]string{pA: {pC, pC, pD}}, InhibitMapping: 1, RequireExplicit: 1},
				{Subject: "ee", Policies: []string{pC, pD}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
			}},
			wantUse: true, wantNode: 5,
		},
		{
			name: "explicit-required-wildcard-ee-rejected", tag: "explicit", cfg: cfg,
			chain: impl.PolicyChain{AnchorFingerprint: "anchor-1", Steps: []impl.PolicyStep{
				{Subject: "ca", Policies: []string{pW}, InhibitMapping: 0, RequireExplicit: 1},
				{Subject: "ee", Policies: []string{pW}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
			}},
			wantUse: false, wantNode: 4,
		},
		{
			name: "explicit-required-concrete-ee-accepted", tag: "explicit", cfg: cfg,
			chain: impl.PolicyChain{AnchorFingerprint: "anchor-1", Steps: []impl.PolicyStep{
				{Subject: "ca", Policies: []string{pW}, InhibitMapping: 0, RequireExplicit: 1},
				{Subject: "ee", Policies: []string{pA, pB}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
			}},
			wantUse: true, wantNode: 4,
		},
		{
			name: "no-explicit-requirement-wildcard-ee-accepted", tag: "explicit", cfg: cfg,
			chain: impl.PolicyChain{AnchorFingerprint: "anchor-1", Steps: []impl.PolicyStep{
				{Subject: "ca", Policies: []string{pW}, InhibitMapping: 0, RequireExplicit: 0},
				{Subject: "ee", Policies: []string{pW}, InhibitMapping: 0, RequireExplicit: 0, EndEntity: true},
			}},
			wantUse: true, wantNode: 4,
		},
		{
			name: "ca-armed-explicit-wildcard-ee-rejected", tag: "explicit", cfg: cfg,
			chain: impl.PolicyChain{AnchorFingerprint: "anchor-1", Steps: []impl.PolicyStep{
				{Subject: "ca", Policies: []string{pA}, InhibitMapping: 1, RequireExplicit: 2},
				{Subject: "ee", Policies: []string{pW}, InhibitMapping: 0, RequireExplicit: 0, EndEntity: true},
			}},
			wantUse: false, wantNode: 2,
		},
		{
			name: "anchor-mismatch", tag: "error", cfg: cfg,
			chain: impl.PolicyChain{AnchorFingerprint: "anchor-9", Steps: []impl.PolicyStep{
				{Subject: "ca", Policies: []string{pA}},
				{Subject: "ee", Policies: []string{pA}, EndEntity: true},
			}},
			wantErr: "anchor",
		},
		{
			name: "empty-chain", tag: "error", cfg: cfg,
			chain:   impl.PolicyChain{AnchorFingerprint: "anchor-1"},
			wantErr: "invalid",
		},
		{
			name: "policy-less-cert", tag: "error", cfg: cfg,
			chain: impl.PolicyChain{AnchorFingerprint: "anchor-1", Steps: []impl.PolicyStep{
				{Subject: "ca", Policies: []string{}},
			}},
			wantErr: "invalid",
		},
		{
			name: "fanout-budget", tag: "budget", cfg: func() impl.PolicyConfig { c := cfg; c.MaxMappingFanout = 1; return c }(),
			chain: impl.PolicyChain{AnchorFingerprint: "anchor-1", Steps: []impl.PolicyStep{
				{Subject: "ca", Policies: []string{pA}, Mapping: map[string][]string{pA: {pB, pC}}, InhibitMapping: 1},
				{Subject: "ee", Policies: []string{pB}, EndEntity: true},
			}},
			wantErr: "budget",
		},
	}
	return sc
}

func runScenarios() error {
	failed := 0
	for _, sc := range canonicalScenarios() {
		tree := impl.NewCertPolicyTree(sc.cfg)
		v, err := tree.Evaluate(sc.chain)
		ek := errKindOf(err)
		or := oracleEvaluate(sc.cfg, sc.chain)
		problems := []string{}
		if sc.wantErr != "" {
			if ek != sc.wantErr {
				problems = append(problems, fmt.Sprintf("err=%q want %q (err=%v)", ek, sc.wantErr, err))
			}
		} else if err != nil {
			problems = append(problems, fmt.Sprintf("unexpected err=%v", err))
		} else {
			if v.Usable != sc.wantUse {
				problems = append(problems, fmt.Sprintf("usable=%v want %v", v.Usable, sc.wantUse))
			}
			if sc.wantNode >= 0 && len(v.Nodes) != sc.wantNode {
				problems = append(problems, fmt.Sprintf("nodes=%d want %d", len(v.Nodes), sc.wantNode))
			}
			if or.usable != v.Usable || or.nodes != len(v.Nodes) {
				problems = append(problems, fmt.Sprintf("oracle usable=%v nodes=%d vs product usable=%v nodes=%d", or.usable, or.nodes, v.Usable, len(v.Nodes)))
			}
			if err := validateNodeIntegrity(v); err != nil {
				problems = append(problems, err.Error())
			}
		}
		if len(problems) == 0 {
			fmt.Printf("  [PASS] %-42s tag=%-9s usable=%-5v nodes=%d pruned=%d\n", sc.name, sc.tag, func() bool {
				if sc.wantErr != "" {
					return false
				}
				return sc.wantUse
			}(), nodeCountOrZero(v), v.Pruned)
		} else {
			failed++
			fmt.Printf("  [FAIL] %s\n", sc.name)
			for _, p := range problems {
				fmt.Printf("         - %s\n", p)
			}
		}
	}
	fmt.Printf("scenarios: %d total, %d failed\n", len(canonicalScenarios()), failed)
	if failed > 0 {
		return fmt.Errorf("%d scenario failures", failed)
	}
	return nil
}

func nodeCountOrZero(v impl.PolicyVerdict) int { return len(v.Nodes) }

func validateNodeIntegrity(v impl.PolicyVerdict) error {
	ids := map[int]bool{}
	type dp struct {
		depth int
		pol   string
	}
	seen := map[dp]bool{}
	maxDepth := 0
	for _, n := range v.Nodes {
		if n.ID <= 0 || ids[n.ID] {
			return fmt.Errorf("node id not unique/positive: %+v", n)
		}
		ids[n.ID] = true
		if n.ValidPolicy == impl.AnyPolicy {
			return fmt.Errorf("wildcard became valid policy: node %d", n.ID)
		}
		key := dp{n.Depth, n.ValidPolicy}
		if seen[key] {
			return fmt.Errorf("duplicate (depth,policy) node: %+v", key)
		}
		seen[key] = true
		if n.Depth > maxDepth {
			maxDepth = n.Depth
		}
		if n.ParentID != 0 && !ids[n.ParentID] {
			// Parent may be emitted earlier (IDs monotonic); check across full set below.
		}
	}
	for _, n := range v.Nodes {
		if n.ParentID != 0 && !ids[n.ParentID] {
			return fmt.Errorf("node %d has dangling parent %d", n.ID, n.ParentID)
		}
	}
	if maxDepth > 512 {
		return fmt.Errorf("depth %d exceeds 512", maxDepth)
	}
	return nil
}

// ---------- randomized category generator ----------

type genTag string

const (
	tagCycle     genTag = "cycle"
	tagDuplicate genTag = "duplicate"
	tagExplicit  genTag = "explicit"
	tagMixed     genTag = "mixed"
)

var policyAlphabet = []string{pA, pB, pC, pD, pE}

func randPolicy(r *rand.Rand, allowWild bool) string {
	if allowWild && r.Intn(10) < 2 {
		return pW
	}
	return policyAlphabet[r.Intn(len(policyAlphabet))]
}

func generateChain(r *rand.Rand, tag genTag) (impl.PolicyConfig, impl.PolicyChain) {
	cfg := auditCfg()
	cfg.InitialPolicies = []string{pA, pB}
	if r.Intn(3) == 0 {
		cfg.InitialPolicies = []string{policyAlphabet[r.Intn(3)]}
	}
	layers := 1 + r.Intn(5) // 1..5 steps
	if tag == tagCycle {
		layers = 2 + r.Intn(4)
	}
	steps := make([]impl.PolicyStep, 0, layers)
	for li := 0; li < layers; li++ {
		last := li == layers-1
		step := impl.PolicyStep{Subject: fmt.Sprintf("cert-%d", li), EndEntity: last}
		np := 1 + r.Intn(5) // 1..5 raw policies
		if tag == tagDuplicate && r.Intn(2) == 0 {
			np = 2 + r.Intn(4)
		}
		pols := make([]string, 0, np+2)
		for k := 0; k < np; k++ {
			pols = append(pols, randPolicy(r, true))
		}
		if tag == tagDuplicate {
			// Force repeated identifiers.
			if len(pols) > 0 {
				dup := pols[r.Intn(len(pols))]
				pols = append(pols, dup, dup)
			}
		}
		step.Policies = pols

		useMapping := r.Intn(2) == 0
		if tag == tagCycle {
			useMapping = true
		}
		if useMapping {
			m := map[string][]string{}
			entries := 1 + r.Intn(3)
			keys := append([]string{}, policyAlphabet...)
			r.Shuffle(len(keys), func(i, j int) { keys[i], keys[j] = keys[j], keys[i] })
			for e := 0; e < entries; e++ {
				key := keys[e%len(keys)]
				if tag == tagCycle && e == 0 {
					// Craft a cyclic association table.
					m[pA] = []string{pB, pA}
					m[pB] = []string{pA, pC}
					if r.Intn(2) == 0 {
						m[pC] = []string{pB}
					}
					break
				}
				nt := 1 + r.Intn(4)
				targets := make([]string, 0, nt+1)
				for k := 0; k < nt; k++ {
					targets = append(targets, randPolicy(r, false))
				}
				if tag == tagDuplicate && r.Intn(2) == 0 && len(targets) > 0 {
					targets = append(targets, targets[0])
				}
				m[key] = targets
			}
			step.Mapping = m
		}

		step.InhibitMapping = 0
		if r.Intn(3) != 0 {
			step.InhibitMapping = 1 + r.Intn(2)
		}
		if tag == tagCycle {
			step.InhibitMapping = 1
		}
		step.RequireExplicit = 0
		if r.Intn(3) != 0 {
			step.RequireExplicit = 1 + r.Intn(2)
		}
		if tag == tagExplicit && last {
			step.RequireExplicit = 1
			if r.Intn(2) == 0 {
				step.Policies = []string{pW}
			}
		}
		if r.Intn(3) == 0 {
			step.Qualifiers = map[string][]string{}
			for _, p := range step.Policies {
				if p == pW {
					continue
				}
				step.Qualifiers[p] = []string{fmt.Sprintf("qv-%d-%d", li, r.Intn(1000))}
			}
		}
		steps = append(steps, step)
	}
	chain := impl.PolicyChain{AnchorFingerprint: cfg.AnchorFingerprint, Steps: steps}
	if r.Intn(20) == 0 {
		chain.AnchorFingerprint = "anchor-other"
	}
	return cfg, chain
}

type oracleCounters struct {
	probes         int64
	cycleProbes    int64
	dupProbes      int64
	explicitProbes int64
	mixedProbes    int64
	cycleMis       int64
	dupMis         int64
	explicitMis    int64
	mixedMis       int64
	usableMiss     int64
	falseAccept    int64
	nodeMismatch   int64
	errMismatch    int64
	maxNodes       int
}

func runOracle(rounds, perRound int, seed int64) error {
	rng := rand.New(rand.NewSource(seed))
	var c oracleCounters
	tags := []genTag{tagCycle, tagDuplicate, tagExplicit, tagMixed}
	tagIndex := 0
	start := time.Now()
	for r := 0; r < rounds; r++ {
		for p := 0; p < perRound; p++ {
			tag := tags[tagIndex%len(tags)]
			tagIndex++
			cfg, chain := generateChain(rng, tag)
			t := impl.NewCertPolicyTree(cfg)
			v, err := t.Evaluate(chain)
			or := oracleEvaluate(cfg, chain)
			c.probes++
			switch tag {
			case tagCycle:
				c.cycleProbes++
			case tagDuplicate:
				c.dupProbes++
			case tagExplicit:
				c.explicitProbes++
			default:
				c.mixedProbes++
			}
			ek := errKindOf(err)
			mis := false
			if ek != or.errKind {
				c.errMismatch++
				mis = true
				if c.errMismatch <= 5 {
					fmt.Printf("  ERR-MISMATCH tag=%s chain=%+v productErr=%q oracleErr=%q\n", tag, chain, ek, or.errKind)
				}
			} else if ek == "" {
				if v.Usable != or.usable {
					if or.usable && !v.Usable {
						c.usableMiss++
					}
					if !or.usable && v.Usable {
						c.falseAccept++
					}
					mis = true
				}
				if len(v.Nodes) != or.nodes {
					c.nodeMismatch++
					if c.nodeMismatch <= 5 {
						fmt.Printf("  NODE-MISMATCH tag=%s product=%d oracle=%d usable=%v/%v\n", tag, len(v.Nodes), or.nodes, v.Usable, or.usable)
					}
					mis = true
				}
				if len(v.Nodes) > c.maxNodes {
					c.maxNodes = len(v.Nodes)
				}
				if err := validateNodeIntegrity(v); err != nil {
					fmt.Printf("  NODE-INTEGRITY tag=%s: %v\n", tag, err)
					mis = true
				}
			}
			if mis {
				switch tag {
				case tagCycle:
					c.cycleMis++
				case tagDuplicate:
					c.dupMis++
				case tagExplicit:
					c.explicitMis++
				default:
					c.mixedMis++
				}
			}
		}
	}
	elapsed := time.Since(start)
	fmt.Printf("oracle: rounds=%d perRound=%d seed=%d elapsed=%s probes=%d\n", rounds, perRound, seed, elapsed, c.probes)
	fmt.Printf("  cycle    probes=%d misjudgements=%d (threshold 0)\n", c.cycleProbes, c.cycleMis)
	fmt.Printf("  duplicate probes=%d misjudgements=%d (threshold 0)\n", c.dupProbes, c.dupMis)
	fmt.Printf("  explicit probes=%d misjudgements=%d (threshold 0)\n", c.explicitProbes, c.explicitMis)
	fmt.Printf("  mixed    probes=%d misjudgements=%d\n", c.mixedProbes, c.mixedMis)
	fmt.Printf("  usableChainMiss=%d (threshold 0) falseAccept=%d errMismatch=%d nodeMismatch=%d maxNodes=%d (limit 512)\n",
		c.usableMiss, c.falseAccept, c.errMismatch, c.nodeMismatch, c.maxNodes)
	pass := c.cycleMis == 0 && c.dupMis == 0 && c.explicitMis == 0 && c.usableMiss == 0 &&
		c.falseAccept == 0 && c.errMismatch == 0 && c.nodeMismatch == 0 && c.maxNodes <= 512
	if pass {
		fmt.Println("oracle: PASS (all accuracy counters zero, node bound respected)")
		return nil
	}
	return fmt.Errorf("oracle differential failures present")
}

// ---------- edge matrix ----------

func runEdge() error {
	failures := 0
	check := func(name string, fn func() error) {
		if err := fn(); err != nil {
			failures++
			fmt.Printf("  [EDGE-FAIL] %s: %v\n", name, err)
		} else {
			fmt.Printf("  edge ok: %s\n", name)
		}
	}
	cfg := auditCfg()
	check("nil-ish empty chain returns ErrInvalidChain", func() error {
		t := impl.NewCertPolicyTree(cfg)
		_, err := t.Evaluate(impl.PolicyChain{})
		if !errors.Is(err, impl.ErrInvalidChain) {
			return fmt.Errorf("got %v", err)
		}
		return nil
	})
	check("empty policies slice rejected", func() error {
		t := impl.NewCertPolicyTree(cfg)
		_, err := t.Evaluate(impl.PolicyChain{AnchorFingerprint: cfg.AnchorFingerprint, Steps: []impl.PolicyStep{{Subject: "x"}}})
		if !errors.Is(err, impl.ErrInvalidChain) {
			return fmt.Errorf("got %v", err)
		}
		return nil
	})
	check("nil maps and empty string ids do not panic", func() error {
		defer func() {
			if r := recover(); r != nil {
				panic(fmt.Sprintf("panic: %v", r))
			}
		}()
		t := impl.NewCertPolicyTree(cfg)
		chain := impl.PolicyChain{AnchorFingerprint: cfg.AnchorFingerprint, Steps: []impl.PolicyStep{
			{Subject: "ca", Policies: []string{pA, ""}, Mapping: nil, Qualifiers: nil, InhibitMapping: 1, RequireExplicit: 1},
			{Subject: "ee", Policies: []string{pA, ""}, Mapping: map[string][]string{"": {""}}, Qualifiers: map[string][]string{}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
		}}
		v, err := t.Evaluate(chain)
		if err != nil {
			return fmt.Errorf("unexpected err %v", err)
		}
		if v.Key == "" {
			return fmt.Errorf("empty key")
		}
		return nil
	})
	check("missing key reads are false/ErrNotFound", func() error {
		t := impl.NewCertPolicyTree(cfg)
		if _, ok := t.Verdict("nope"); ok {
			return fmt.Errorf("Verdict missing key ok=true")
		}
		if _, ok := t.Nodes("nope"); ok {
			return fmt.Errorf("Nodes missing key ok=true")
		}
		if _, ok := t.NodeAt("nope", 1); ok {
			return fmt.Errorf("NodeAt missing key ok=true")
		}
		if _, err := t.Depth("nope"); !errors.Is(err, impl.ErrNotFound) {
			return fmt.Errorf("Depth err=%v want ErrNotFound", err)
		}
		if t.Invalidate("nope") {
			return fmt.Errorf("Invalidate missing returned true")
		}
		return nil
	})
	check("NodeAt out-of-range id returns false", func() error {
		t := impl.NewCertPolicyTree(cfg)
		v, err := t.Evaluate(canonicalScenarios()[0].chain)
		if err != nil {
			return err
		}
		if _, ok := t.NodeAt(v.Key, 999999); ok {
			return fmt.Errorf("NodeAt out of range ok=true")
		}
		if _, ok := t.NodeAt(v.Key, -1); ok {
			return fmt.Errorf("NodeAt negative ok=true")
		}
		d, err := t.Depth(v.Key)
		if err != nil || d != 2 {
			return fmt.Errorf("Depth=%d err=%v want 2/nil", d, err)
		}
		return nil
	})
	check("Restore nil and garbage are ErrBadSnapshot and atomic", func() error {
		t := impl.NewCertPolicyTree(cfg)
		v, err := t.Evaluate(canonicalScenarios()[0].chain)
		if err != nil {
			return err
		}
		data, err := t.Snapshot()
		if err != nil {
			return err
		}
		if err := t.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
			return fmt.Errorf("Restore(nil)=%v", err)
		}
		if err := t.Restore([]byte("{not json")); !errors.Is(err, impl.ErrBadSnapshot) {
			return fmt.Errorf("Restore(garbage)=%v", err)
		}
		if _, ok := t.Verdict(v.Key); !ok {
			return fmt.Errorf("failed Restore wiped existing verdict")
		}
		restored := impl.NewCertPolicyTree(cfg)
		if err := restored.Restore(data); err != nil {
			return fmt.Errorf("valid Restore: %v", err)
		}
		got, ok := restored.Verdict(v.Key)
		if !ok || got.Usable != true || len(got.Nodes) != len(v.Nodes) {
			return fmt.Errorf("restored verdict mismatch")
		}
		return nil
	})
	check("Reset clears cache and stats", func() error {
		t := impl.NewCertPolicyTree(cfg)
		v, _ := t.Evaluate(canonicalScenarios()[0].chain)
		t.Reset()
		if _, ok := t.Verdict(v.Key); ok {
			return fmt.Errorf("verdict survived Reset")
		}
		if s := t.Stats(); s.Evaluations != 0 || s.CacheHits != 0 {
			return fmt.Errorf("stats not reset: %+v", s)
		}
		return nil
	})
	check("returned slices are defensive copies", func() error {
		t := impl.NewCertPolicyTree(cfg)
		v, err := t.Evaluate(canonicalScenarios()[6].chain) // duplicate scenario
		if err != nil {
			return err
		}
		v.Nodes[0].ValidPolicy = "MUTATED"
		nodes, _ := t.Nodes(v.Key)
		for _, n := range nodes {
			if n.ValidPolicy == "MUTATED" {
				return fmt.Errorf("cache nodes aliased returned slice")
			}
		}
		return nil
	})
	fmt.Printf("edge matrix: %d failures\n", failures)
	if failures > 0 {
		return fmt.Errorf("edge failures")
	}
	return nil
}

// ---------- benchmarks / metrics ----------

func heavyChain(seed int) impl.PolicyChain {
	r := rand.New(rand.NewSource(int64(seed)))
	cfg := auditCfg()
	_ = cfg
	layers := 6
	steps := make([]impl.PolicyStep, 0, layers)
	for li := 0; li < layers; li++ {
		last := li == layers-1
		pols := []string{pA, pB, pC, pA, pB}
		if li == 0 {
			pols = []string{pA, pB, pA, pB, pC, pC}
		}
		if last {
			pols = []string{pC, pD, pC}
		}
		step := impl.PolicyStep{
			Subject:         fmt.Sprintf("heavy-ca-%d", li),
			Policies:        pols,
			InhibitMapping:  1,
			RequireExplicit: 1,
			EndEntity:       last,
			Qualifiers:      map[string][]string{pC: {"qv-heavy"}},
		}
		if li < layers-1 {
			step.Mapping = map[string][]string{
				pA: {pC, pD, pC},
				pB: {pD, pE},
			}
		}
		_ = r
		steps = append(steps, step)
	}
	return impl.PolicyChain{AnchorFingerprint: "anchor-1", Steps: steps}
}

func percentile(durations []time.Duration, q float64) time.Duration {
	if len(durations) == 0 {
		return 0
	}
	sorted := append([]time.Duration{}, durations...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	idx := int(float64(len(sorted)-1) * q)
	return sorted[idx]
}

func runBench(iters int) error {
	cfg := auditCfg()
	base := heavyChain(1)
	probeTree := impl.NewCertPolicyTree(cfg)
	pv, err := probeTree.Evaluate(base)
	if err != nil {
		return err
	}
	if err := validateNodeIntegrity(pv); err != nil {
		return err
	}
	fmt.Printf("bench heavy chain: layers=%d verdictUsable=%v nodesScanned=%d pruned=%d\n",
		len(base.Steps), pv.Usable, len(pv.Nodes), pv.Pruned)

	// Cold path: unique digest per iteration via inert Subject suffix, same
	// policy structure => true cache-miss evaluation cost.
	cold := make([]time.Duration, 0, iters)
	maxNodes := 0
	var sumNodes int64
	tree := impl.NewCertPolicyTree(cfg)
	start := time.Now()
	for i := 0; i < iters; i++ {
		chain := heavyChain(i)
		chain.Steps[len(chain.Steps)-1].Subject = fmt.Sprintf("ee-%d", i)
		t0 := time.Now()
		v, err := tree.Evaluate(chain)
		cold = append(cold, time.Since(t0))
		if err != nil {
			return fmt.Errorf("cold eval %d: %w", i, err)
		}
		if len(v.Nodes) > maxNodes {
			maxNodes = len(v.Nodes)
		}
		sumNodes += int64(len(v.Nodes))
	}
	coldTotal := time.Since(start)
	p50 := percentile(cold, 0.50)
	p99 := percentile(cold, 0.99)
	p999 := percentile(cold, 0.999)
	maxD := cold[len(cold)-1]
	for _, d := range cold {
		if d > maxD {
			maxD = d
		}
	}
	fmt.Printf("COLD evaluations=%d total=%s throughput=%.0f/s\n", iters, coldTotal, float64(iters)/coldTotal.Seconds())
	fmt.Printf("  latency p50=%s p99=%s p99.9=%s max=%s  (threshold p99 <= 20ms)\n", p50, p99, p999, maxD)
	fmt.Printf("  nodes scanned max=%d avg=%.1f (threshold <= 512)\n", maxNodes, float64(sumNodes)/float64(iters))
	coldOK := p99 <= 20*time.Millisecond && maxNodes <= 512
	fmt.Printf("  cold threshold: %s\n", map[bool]string{true: "PASS", false: "FAIL"}[coldOK])

	// Warm path: repeated hits on one key.
	warm := make([]time.Duration, 0, iters)
	warmTree := impl.NewCertPolicyTree(cfg)
	if _, err := warmTree.Evaluate(base); err != nil {
		return err
	}
	for i := 0; i < iters; i++ {
		t0 := time.Now()
		if _, err := warmTree.Evaluate(base); err != nil {
			return err
		}
		warm = append(warm, time.Since(t0))
	}
	fmt.Printf("WARM cache-hit p50=%s p99=%s max=%s\n", percentile(warm, 0.5), percentile(warm, 0.99), percentile(warm, 1.0))
	if !coldOK {
		return fmt.Errorf("bench thresholds not met")
	}
	return nil
}

func rssMB() float64 {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				kb, _ := strconv.ParseFloat(fields[1], 64)
				return kb / 1024.0
			}
		}
	}
	return 0
}

func runMem() error {
	cfg := auditCfg()
	rng := rand.New(rand.NewSource(77))
	runtime.GC()
	runtime.GC()
	baseRSS := rssMB()
	tree := impl.NewCertPolicyTree(cfg)
	const distinct = 3000
	for i := 0; i < distinct; i++ {
		genCfg, chain := generateChain(rng, tagMixed)
		chain.AnchorFingerprint = genCfg.AnchorFingerprint
		chain.Steps[len(chain.Steps)-1].Subject = fmt.Sprintf("mem-ee-%d", i)
		if _, err := tree.Evaluate(chain); err != nil {
			return fmt.Errorf("mem workload eval %d: %w", i, err)
		}
	}
	runtime.GC()
	runtime.GC()
	debug.FreeOSMemory()
	rssAfter := rssMB()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	fmt.Printf("MEM after %d distinct cached chains: RSS=%.1f MB (baseline %.1f, delta %.1f) threshold RSS<=64MB\n",
		distinct, rssAfter, baseRSS, rssAfter-baseRSS)
	fmt.Printf("  live HeapAlloc=%.1f MB HeapInuse=%.1f MB Sys=%.1f MB cacheCap=2048\n",
		float64(ms.HeapAlloc)/1024/1024, float64(ms.HeapInuse)/1024/1024, float64(ms.Sys)/1024/1024)
	stats := tree.Stats()
	fmt.Printf("  stats: evaluations=%d hits=%d usable=%d unusable=%d pruned=%d\n",
		stats.Evaluations, stats.CacheHits, stats.Usable, stats.Unusable, stats.Pruned)
	if rssAfter > 64 {
		return fmt.Errorf("RSS %.1f MB exceeds 64MB", rssAfter)
	}

	// Cache churn beyond capacity (4096) must not grow RSS unboundedly.
	before := rssMB()
	g0 := runtime.NumGoroutine()
	for i := 0; i < 20000; i++ {
		genCfg, chain := generateChain(rng, tagMixed)
		chain.AnchorFingerprint = genCfg.AnchorFingerprint
		chain.Steps[len(chain.Steps)-1].Subject = fmt.Sprintf("churn-%d", i)
		if _, err := tree.Evaluate(chain); err != nil {
			return err
		}
		if i%5000 == 0 {
			tree.Invalidate(fmt.Sprintf("missing-%d", i))
		}
	}
	runtime.GC()
	runtime.GC()
	debug.FreeOSMemory()
	after := rssMB()
	g1 := runtime.NumGoroutine()
	fmt.Printf("MEM churn 20k evals: RSS %.1f -> %.1f MB (delta %.1f); goroutines %d -> %d\n", before, after, after-before, g0, g1)
	if after > 96 { // generous absolute ceiling after heavy churn
		return fmt.Errorf("RSS grew to %.1f after churn (possible leak)", after)
	}
	return nil
}

// ---------- concurrency stress ----------

func runStress(duration time.Duration, workers int) error {
	cfg := auditCfg()
	tree := impl.NewCertPolicyTree(cfg)
	rng := rand.New(rand.NewSource(99))
	pool := make([]impl.PolicyChain, 0, 64)
	tags := []genTag{tagCycle, tagDuplicate, tagExplicit, tagMixed}
	for i := 0; i < 64; i++ {
		_, ch := generateChain(rng, tags[i%4])
		pool = append(pool, ch)
	}
	// Prime a few keys for hit/read paths.
	for i := 0; i < 16; i++ {
		if _, err := tree.Evaluate(pool[i]); err != nil {
			return err
		}
	}

	var stop int64
	var ops, evalOK, evalErr, panics, reads, invalidates, snapshots int64
	var wg sync.WaitGroup
	deadline := time.Now().Add(duration)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					atomic.AddInt64(&panics, 1)
					fmt.Printf("WORKER %d PANIC: %v\n", worker, r)
				}
			}()
			local := rand.New(rand.NewSource(int64(worker + 1000)))
			for time.Now().Before(deadline) && atomic.LoadInt64(&stop) == 0 {
				idx := local.Intn(len(pool))
				chain := pool[idx]
				atomic.AddInt64(&ops, 1)
				mode := local.Intn(100)
				switch {
				case mode < 70:
					v, err := tree.Evaluate(chain)
					if err != nil {
						// Pool configs all match auditCfg except rare anchor override;
						// those are expected anchor errors for the anchor-other chains.
						if !errors.Is(err, impl.ErrAnchorMismatch) {
							atomic.AddInt64(&evalErr, 1)
							if atomic.LoadInt64(&evalErr) <= 5 {
								fmt.Printf("eval unexpected err: %v chain=%+v\n", err, chain)
							}
						}
					} else {
						atomic.AddInt64(&evalOK, 1)
						_ = validateNodeIntegrity(v)
					}
				case mode < 85:
					key, _ := tree.CacheKey(chain)
					_, _ = tree.Verdict(key)
					_, _ = tree.Nodes(key)
					_, _ = tree.NodeAt(key, local.Intn(20))
					_, _ = tree.Depth(key)
					atomic.AddInt64(&reads, 1)
				case mode < 92:
					key, _ := tree.CacheKey(chain)
					tree.Invalidate(key)
					atomic.AddInt64(&invalidates, 1)
				case mode < 97:
					if _, err := tree.Snapshot(); err == nil {
						atomic.AddInt64(&snapshots, 1)
					}
				default:
					s, err := tree.Snapshot()
					if err == nil {
						_ = tree.Restore(s)
						atomic.AddInt64(&snapshots, 1)
					}
				}
			}
		}(w)
	}
	wg.Wait()
	atomic.StoreInt64(&stop, 1)
	stats := tree.Stats()
	fmt.Printf("STRESS duration=%s workers=%d ops=%d evalOK=%d evalUnexpectedErr=%d reads=%d invalidates=%d snapshotRestore=%d panics=%d\n",
		duration, workers, ops, evalOK, evalErr, reads, invalidates, snapshots, panics)
	fmt.Printf("  tree stats: evaluations=%d cacheHits=%d usable=%d unusable=%d pruned=%d goroutines=%d\n",
		stats.Evaluations, stats.CacheHits, stats.Usable, stats.Unusable, stats.Pruned, runtime.NumGoroutine())
	if panics != 0 || evalErr != 0 {
		return fmt.Errorf("stress detected panics=%d unexpectedErrors=%d", panics, evalErr)
	}
	return nil
}

// ---------- buggy reproduction / contradiction demo ----------

// buggyRecursiveExpand mimics the naive defect: unrestricted recursive
// following of mapping associations with no cycle visitation. A hard expansion
// budget keeps the CLI alive; a real unguarded recursion would never return on
// a cyclic table.
func buggyRecursiveExpand(m map[string][]string, start string, budget int) (expansions int, cycled bool) {
	visited := map[string]int{}
	var walk func(p string)
	walk = func(p string) {
		if expansions >= budget {
			return
		}
		visited[p]++
		if visited[p] > 1 {
			cycled = true
		}
		for _, dst := range m[p] {
			expansions++
			if expansions >= budget {
				return
			}
			walk(dst)
		}
	}
	walk(start)
	return expansions, cycled
}

func runBuggyLoop() {
	m := map[string][]string{pA: {pB}, pB: {pA}}
	n := 0
	for {
		n++
		_ = m
		if n%10000000 == 0 {
			fmt.Printf("buggy-loop iterations=%d (uncapped cyclic expansion)\n", n)
		}
	}
}

func runRepro() error {
	fmt.Println("REPRO 1: cyclic mapping table under naive recursive expansion")
	cycMap := map[string][]string{
		pA: {pB},
		pB: {pA, pC},
		pC: {pB},
	}
	exp, cycled := buggyRecursiveExpand(cycMap, pA, 200000)
	fmt.Printf("  naive recursive walk on policy cycle A<->B<->C: expansions=%d budgetHit=%v cycleRevisit=%v\n", exp, exp >= 200000, cycled)
	cfg := auditCfg()
	chain := impl.PolicyChain{AnchorFingerprint: "anchor-1", Steps: []impl.PolicyStep{
		{Subject: "ca", Policies: []string{pA}, Mapping: cycMap, InhibitMapping: 1, RequireExplicit: 1},
		{Subject: "ee", Policies: []string{pC}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
	}}
	tree := impl.NewCertPolicyTree(cfg)
	v, err := tree.Evaluate(chain)
	if err != nil {
		return err
	}
	fmt.Printf("  fixed layer engine on same cycle: usable=%v nodesScanned=%d pruned=%d (terminated)\n", v.Usable, len(v.Nodes), v.Pruned)

	fmt.Println("REPRO 2: explicit requirement ignored by a naive verdict")
	exChain := impl.PolicyChain{AnchorFingerprint: "anchor-1", Steps: []impl.PolicyStep{
		{Subject: "ca", Policies: []string{pW}, RequireExplicit: 1},
		{Subject: "ee", Policies: []string{pW}, RequireExplicit: 1, EndEntity: true},
	}}
	naiveUsable := true // defect: intersect-only engine treats wildcard pass-through as usable
	fixed, err := impl.NewCertPolicyTree(cfg).Evaluate(exChain)
	if err != nil {
		return err
	}
	fmt.Printf("  naive intersect-only verdict usable=%v (WRONG: explicit required, EE wildcard)\n", naiveUsable)
	fmt.Printf("  fixed engine verdict usable=%v nodes=%d (correctly rejected)\n", fixed.Usable, len(fixed.Nodes))
	if fixed.Usable {
		return fmt.Errorf("explicit enforcement failed")
	}

	fmt.Println("REPRO 3: cache key binds anchor/initial/version/digest (no stale initial set)")
	t1 := impl.NewCertPolicyTree(auditCfg())
	k1, _ := t1.CacheKey(canonicalScenarios()[0].chain)
	cfg2 := auditCfg()
	cfg2.InitialPolicies = []string{pA}
	t2 := impl.NewCertPolicyTree(cfg2)
	k2, _ := t2.CacheKey(canonicalScenarios()[0].chain)
	cfg3 := auditCfg()
	cfg3.PolicyVersion = "v2"
	t3 := impl.NewCertPolicyTree(cfg3)
	k3, _ := t3.CacheKey(canonicalScenarios()[0].chain)
	otherAnchor := canonicalScenarios()[0].chain
	otherAnchor.AnchorFingerprint = "anchor-2"
	k4, _ := t1.CacheKey(otherAnchor)
	fmt.Printf("  key base=%s\n", truncate(k1, 48))
	fmt.Printf("  key initial-[A] differs=%v ; version-v2 differs=%v ; anchor-2 differs=%v\n", k1 != k2, k1 != k3, k1 != k4)
	if k1 == k2 || k1 == k3 || k1 == k4 {
		return fmt.Errorf("cache key failed to bind a verdict input")
	}
	// Same chain through the same entry always returns the same verdict.
	a, _ := t1.Evaluate(canonicalScenarios()[0].chain)
	b, _ := t1.Evaluate(canonicalScenarios()[0].chain)
	if a.Key != b.Key || a.Usable != b.Usable || len(a.Nodes) != len(b.Nodes) {
		return fmt.Errorf("same key returned divergent verdicts")
	}
	fmt.Println("  same entry repeated lookup: verdict stable")
	fmt.Println("REPRO: contrast demonstrated; fixed package behaves correctly on all three defect classes")
	return nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// ---------- profile / trace ----------

func runProfile(cpuOut, traceOut string) error {
	if err := os.MkdirAll("artifacts", 0o755); err != nil {
		return err
	}
	cpuFile, err := os.Create(cpuOut)
	if err != nil {
		return err
	}
	defer cpuFile.Close()
	if err := startCPUProfile(cpuFile); err != nil {
		return err
	}
	traceFile, err := os.Create(traceOut)
	if err != nil {
		return err
	}
	defer traceFile.Close()
	if err := startTrace(traceFile); err != nil {
		return err
	}
	cfg := auditCfg()
	tree := impl.NewCertPolicyTree(cfg)
	for i := 0; i < 30000; i++ {
		chain := heavyChain(i)
		chain.Steps[len(chain.Steps)-1].Subject = fmt.Sprintf("prof-%d", i)
		if _, err := tree.Evaluate(chain); err != nil {
			return err
		}
	}
	stopTrace()
	stopCPUProfile()
	fmt.Printf("profile written: %s (%d bytes), %s (%d bytes)\n", cpuOut, fileSize(cpuOut), traceOut, fileSize(traceOut))
	return nil
}

func fileSize(p string) int64 {
	st, err := os.Stat(p)
	if err != nil {
		return 0
	}
	return st.Size()
}

func runAll() error {
	fmt.Println("==================== SCENARIOS ====================")
	if err := runScenarios(); err != nil {
		return err
	}
	fmt.Println("==================== EDGE ====================")
	if err := runEdge(); err != nil {
		return err
	}
	fmt.Println("==================== ORACLE ====================")
	if err := runOracle(120, 80, 20261209); err != nil {
		return err
	}
	fmt.Println("==================== BENCH ====================")
	if err := runBench(10000); err != nil {
		return err
	}
	fmt.Println("==================== MEM ====================")
	if err := runMem(); err != nil {
		return err
	}
	fmt.Println("==================== STRESS 8s ====================")
	if err := runStress(8*time.Second, 24); err != nil {
		return err
	}
	fmt.Println("==================== REPRO ====================")
	if err := runRepro(); err != nil {
		return err
	}
	fmt.Println("\nACCEPTANCE RESULT: PASS")
	return nil
}
