package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-02"
)

const (
	auditPA = "1.2.3.101"
	auditPB = "1.2.3.102"
	auditPC = "1.2.3.103"
	auditPD = "1.2.3.104"
)

func auditCPConfig() impl.PolicyConfig {
	return impl.PolicyConfig{
		AnchorFingerprint:  "audit-anchor",
		InitialPolicies:    []string{auditPA, auditPB},
		PolicyVersion:      "audit-v1",
		MaxChainLength:     16,
		MaxPoliciesPerCert: 32,
		MaxMappingFanout:   16,
		MaxTreeNodes:       512,
	}
}

// TestAuditCP_ThreeAccuracyCategories pins the acceptance categories:
// mapping cycles must terminate with the labeled verdict, duplicate policy
// identifiers must be pruned, and an active explicit requirement must reject a
// wildcard-only end entity while accepting an explicit one.
func TestAuditCP_ThreeAccuracyCategories(t *testing.T) {
	cfg := auditCPConfig()
	cases := []struct {
		name    string
		chain   impl.PolicyChain
		wantUse bool
		wantErr error
		tag     string
	}{
		{
			name: "cycle self map terminates and stays usable via mapped EE",
			tag:  "cycle",
			chain: impl.PolicyChain{AnchorFingerprint: "audit-anchor", Steps: []impl.PolicyStep{
				{Subject: "ca", Policies: []string{auditPA}, Mapping: map[string][]string{auditPA: {auditPA, auditPB}, auditPB: {auditPA}}, InhibitMapping: 1, RequireExplicit: 1},
				{Subject: "ee", Policies: []string{auditPB}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
			}},
			wantUse: true,
		},
		{
			name: "cycle table with unreachable EE policy is unusable not crashed",
			tag:  "cycle",
			chain: impl.PolicyChain{AnchorFingerprint: "audit-anchor", Steps: []impl.PolicyStep{
				{Subject: "ca", Policies: []string{auditPA}, Mapping: map[string][]string{auditPA: {auditPB}, auditPB: {auditPA}}, InhibitMapping: 1, RequireExplicit: 1},
				{Subject: "ee", Policies: []string{auditPD}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
			}},
			wantUse: false,
		},
		{
			name: "duplicate ids and targets pruned but chain usable",
			tag:  "duplicate",
			chain: impl.PolicyChain{AnchorFingerprint: "audit-anchor", Steps: []impl.PolicyStep{
				{Subject: "ca", Policies: []string{auditPA, auditPA, auditPB}, Mapping: map[string][]string{auditPA: {auditPC, auditPC}}, InhibitMapping: 1, RequireExplicit: 1},
				{Subject: "ee", Policies: []string{auditPC, auditPC}, InhibitMapping: 0, RequireExplicit: 1, EndEntity: true},
			}},
			wantUse: true,
		},
		{
			name: "explicit requirement rejects wildcard only EE",
			tag:  "explicit",
			chain: impl.PolicyChain{AnchorFingerprint: "audit-anchor", Steps: []impl.PolicyStep{
				{Subject: "ca", Policies: []string{impl.AnyPolicy}, RequireExplicit: 1},
				{Subject: "ee", Policies: []string{impl.AnyPolicy}, RequireExplicit: 1, EndEntity: true},
			}},
			wantUse: false,
		},
		{
			name: "explicit requirement accepts concrete EE",
			tag:  "explicit",
			chain: impl.PolicyChain{AnchorFingerprint: "audit-anchor", Steps: []impl.PolicyStep{
				{Subject: "ca", Policies: []string{impl.AnyPolicy}, RequireExplicit: 1},
				{Subject: "ee", Policies: []string{auditPA}, RequireExplicit: 1, EndEntity: true},
			}},
			wantUse: true,
		},
		{
			name: "no explicit requirement allows wildcard EE",
			tag:  "explicit",
			chain: impl.PolicyChain{AnchorFingerprint: "audit-anchor", Steps: []impl.PolicyStep{
				{Subject: "ca", Policies: []string{impl.AnyPolicy}, RequireExplicit: 0},
				{Subject: "ee", Policies: []string{impl.AnyPolicy}, RequireExplicit: 0, EndEntity: true},
			}},
			wantUse: true,
		},
		{
			name:    "anchor mismatch is a hard error and not cached",
			tag:     "error",
			chain:   impl.PolicyChain{AnchorFingerprint: "wrong", Steps: []impl.PolicyStep{{Subject: "ca", Policies: []string{auditPA}}}},
			wantErr: impl.ErrAnchorMismatch,
		},
		{
			name:    "cyclic fanout over budget is budget error",
			tag:     "budget",
			chain:   impl.PolicyChain{AnchorFingerprint: "audit-anchor", Steps: []impl.PolicyStep{{Subject: "ca", Policies: []string{auditPA}, Mapping: map[string][]string{auditPA: {auditPA, auditPB, auditPC, auditPD, auditPA}}, InhibitMapping: 1}}},
			wantErr: impl.ErrPolicyBudget,
		},
	}
	cfgFanout := cfg
	cfgFanout.MaxMappingFanout = 2
	for _, tc := range cases {
		t.Run(tc.tag+"/"+tc.name, func(t *testing.T) {
			useCfg := cfg
			if tc.tag == "budget" {
				useCfg = cfgFanout
			}
			tree := impl.NewCertPolicyTree(useCfg)
			done := make(chan struct{})
			var v impl.PolicyVerdict
			var err error
			go func() {
				defer close(done)
				v, err = tree.Evaluate(tc.chain)
			}()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatalf("Evaluate did not terminate (cycle/expansion runaway): %s", tc.name)
			}
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err=%v want %v", err, tc.wantErr)
				}
				if _, ok := tree.Verdict("any-key"); ok {
					t.Fatal("hard error produced a cached verdict")
				}
				return
			}
			if err != nil {
				t.Fatalf("Evaluate error: %v", err)
			}
			if v.Usable != tc.wantUse {
				t.Fatalf("usable=%v want %v (nodes=%+v)", v.Usable, tc.wantUse, v.Nodes)
			}
			if len(v.Nodes) > 512 {
				t.Fatalf("node scan %d exceeds 512", len(v.Nodes))
			}
			seen := map[string]bool{}
			ids := map[int]bool{}
			for _, n := range v.Nodes {
				if n.ValidPolicy == impl.AnyPolicy {
					t.Fatal("wildcard emitted as valid node")
				}
				key := fmt.Sprintf("%d/%s", n.Depth, n.ValidPolicy)
				if seen[key] {
					t.Fatalf("duplicate layer policy node %s", key)
				}
				seen[key] = true
				if ids[n.ID] {
					t.Fatalf("duplicate node id %d", n.ID)
				}
				ids[n.ID] = true
			}
		})
	}
}

func TestAuditCP_CacheKeyIsolationAndStableVerdict(t *testing.T) {
	cfg := auditCPConfig()
	tree := impl.NewCertPolicyTree(cfg)
	base := impl.PolicyChain{AnchorFingerprint: cfg.AnchorFingerprint, Steps: []impl.PolicyStep{
		{Subject: "ca", Policies: []string{auditPA}, InhibitMapping: 1, RequireExplicit: 1},
		{Subject: "ee", Policies: []string{auditPA}, RequireExplicit: 1, EndEntity: true},
	}}
	k1, err := tree.CacheKey(base)
	if err != nil || k1 == "" {
		t.Fatalf("CacheKey base: %q %v", k1, err)
	}
	k2, _ := tree.CacheKey(base)
	if k1 != k2 {
		t.Fatal("CacheKey not deterministic")
	}
	variants := []impl.PolicyChain{}
	vAnchor := base
	vAnchor.AnchorFingerprint = "other"
	variants = append(variants, vAnchor)
	vPolicy := base
	vPolicy.Steps = append([]impl.PolicyStep(nil), base.Steps...)
	vPolicy.Steps[1].Policies = []string{auditPB}
	variants = append(variants, vPolicy)
	for i, ch := range variants {
		k, err := tree.CacheKey(ch)
		if err != nil {
			t.Fatal(err)
		}
		if k == k1 {
			t.Fatalf("variant %d shares cache key with base", i)
		}
	}
	v1, err := tree.Evaluate(base)
	if err != nil {
		t.Fatal(err)
	}
	v2, err := tree.Evaluate(base)
	if err != nil {
		t.Fatal(err)
	}
	if v1.Key != k1 || v2.Key != k1 || v1.Usable != v2.Usable || len(v1.Nodes) != len(v2.Nodes) {
		t.Fatal("repeated lookup under same key diverged")
	}
	stats := tree.Stats()
	if stats.Evaluations != 1 || stats.CacheHits != 1 {
		t.Fatalf("stats=%+v want 1 eval / 1 hit", stats)
	}
}

func TestAuditCP_ConcurrentMixedWorkload(t *testing.T) {
	cfg := auditCPConfig()
	tree := impl.NewCertPolicyTree(cfg)
	pool := make([]impl.PolicyChain, 0, 24)
	for i := 0; i < 24; i++ {
		ch := impl.PolicyChain{AnchorFingerprint: cfg.AnchorFingerprint, Steps: []impl.PolicyStep{
			{Subject: fmt.Sprintf("ca-%d", i%4), Policies: []string{auditPA, auditPB, auditPC}, Mapping: map[string][]string{auditPA: {auditPC, auditPD}}, InhibitMapping: 1, RequireExplicit: 1},
			{Subject: fmt.Sprintf("ee-%d", i), Policies: []string{auditPC}, RequireExplicit: 1, EndEntity: true},
		}}
		pool = append(pool, ch)
	}
	const workers = 24
	const iterations = 60
	var wg sync.WaitGroup
	var failures int64
	var mu sync.Mutex
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					mu.Lock()
					failures++
					mu.Unlock()
					t.Errorf("worker %d panic: %v", worker, r)
				}
			}()
			for i := 0; i < iterations; i++ {
				ch := pool[(worker+i)%len(pool)]
				v, err := tree.Evaluate(ch)
				if err != nil {
					t.Errorf("Evaluate: %v", err)
					return
				}
				if len(v.Nodes) > 512 {
					t.Errorf("node bound exceeded: %d", len(v.Nodes))
					return
				}
				key, _ := tree.CacheKey(ch)
				// A concurrent worker may invalidate the same pool key, so
				// absence here is legitimate; presence must return a copy.
				if got, ok := tree.Verdict(key); ok {
					if got.Key != key {
						t.Errorf("Verdict returned mismatched key")
						return
					}
				}
				_, _ = tree.Nodes(key)
				_, _ = tree.Depth(key)
				if i%7 == 0 {
					tree.Invalidate(key)
				}
				if i%13 == 0 {
					data, err := tree.Snapshot()
					if err != nil {
						t.Errorf("Snapshot: %v", err)
						return
					}
					restored := impl.NewCertPolicyTree(cfg)
					if err := restored.Restore(data); err != nil {
						t.Errorf("Restore: %v", err)
						return
					}
				}
			}
		}(w)
	}
	wg.Wait()
	if failures != 0 {
		t.Fatalf("concurrent failures=%d", failures)
	}
}

func BenchmarkAuditCP_ColdWide384(b *testing.B) {
	cfg := auditCPConfig()
	cfg.MaxPoliciesPerCert = 64
	cfg.MaxMappingFanout = 64
	cfg.MaxTreeNodes = 512
	alphabet := make([]string, 48)
	for i := range alphabet {
		alphabet[i] = fmt.Sprintf("1.2.9.7.%d", i+1)
	}
	build := func(seed int) impl.PolicyChain {
		steps := make([]impl.PolicyStep, 0, 8)
		for li := 0; li < 8; li++ {
			last := li == 7
			step := impl.PolicyStep{Subject: fmt.Sprintf("w%d-%d", li, seed), Policies: append([]string{}, alphabet...), InhibitMapping: 1, RequireExplicit: 1, EndEntity: last}
			if li == 0 {
				step.Mapping = map[string][]string{auditPA: append([]string{}, alphabet...)}
			}
			steps = append(steps, step)
		}
		return impl.PolicyChain{AnchorFingerprint: cfg.AnchorFingerprint, Steps: steps}
	}
	tree := impl.NewCertPolicyTree(cfg)
	probe := build(0)
	v, err := tree.Evaluate(probe)
	if err != nil {
		b.Fatal(err)
	}
	if len(v.Nodes) != 384 {
		b.Fatalf("nodes=%d want 384", len(v.Nodes))
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		chain := build(i)
		chain.Steps[7].Subject = fmt.Sprintf("ee-%d", i)
		if _, err := tree.Evaluate(chain); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAuditCP_WarmHit(b *testing.B) {
	cfg := auditCPConfig()
	tree := impl.NewCertPolicyTree(cfg)
	chain := impl.PolicyChain{AnchorFingerprint: cfg.AnchorFingerprint, Steps: []impl.PolicyStep{
		{Subject: "ca", Policies: []string{auditPA, auditPB}, InhibitMapping: 1, RequireExplicit: 1},
		{Subject: "ee", Policies: []string{auditPA}, RequireExplicit: 1, EndEntity: true},
	}}
	if _, err := tree.Evaluate(chain); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := tree.Evaluate(chain); err != nil {
			b.Fatal(err)
		}
	}
}
