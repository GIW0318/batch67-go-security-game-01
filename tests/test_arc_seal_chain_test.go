package task

import (
	"bytes"
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-19"
)

var arcNow = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

func defaultArcConfig() impl.ArcConfig {
	return impl.ArcConfig{
		MaxDepth:          8,
		MaxAuthResults:    2,
		MaxSignatureBytes: 32,
		MaxAlgorithms:     3,
	}
}

func newArc(t *testing.T, cfg impl.ArcConfig) *impl.ArcSealChain {
	t.Helper()
	a := impl.NewArcSealChain(cfg)
	a.SetNow(arcNow)
	if err := a.RegisterAlgorithm("rfc6376"); err != nil {
		t.Fatalf("RegisterAlgorithm failed: %v", err)
	}
	return a
}

func arcOpen(t *testing.T, a *impl.ArcSealChain, digest string) string {
	t.Helper()
	chainID, err := a.OpenChain(digest)
	if err != nil {
		t.Fatalf("OpenChain(%s) failed: %v", digest, err)
	}
	if chainID == "" {
		t.Fatal("OpenChain returned an empty chain id")
	}
	return chainID
}

func arcInstance(t *testing.T, a *impl.ArcSealChain, chainID string, index int, instanceID string) impl.SealInstance {
	t.Helper()
	binding, err := a.Binding(chainID)
	if err != nil {
		t.Fatalf("Binding failed: %v", err)
	}
	if len(binding) == 0 {
		t.Fatal("Binding returned an empty digest")
	}
	return impl.SealInstance{
		Index:            index,
		InstanceID:       instanceID,
		AuthResults:      []impl.AuthResult{{Method: "spf", Verdict: "pass"}},
		MessageSignature: []byte("signature"),
		Seal:             []byte("seal-" + instanceID),
		PrevSealDigest:   binding,
		Algorithm:        "rfc6376",
	}
}

func arcAppend(t *testing.T, a *impl.ArcSealChain, chainID string, index int, instanceID string) {
	t.Helper()
	if err := a.AppendSeal(chainID, arcInstance(t, a, chainID, index, instanceID)); err != nil {
		t.Fatalf("AppendSeal(%d, %s) failed: %v", index, instanceID, err)
	}
}

func TestRegisterAlgorithmValidation(t *testing.T) {
	cfg := defaultArcConfig()
	cfg.MaxAlgorithms = 1
	a := newArc(t, cfg)
	if err := a.RegisterAlgorithm(""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank algorithm error = %v, want ErrInvalidRequest", err)
	}
	if err := a.RegisterAlgorithm("rfc6376"); !errors.Is(err, impl.ErrAlgorithmExists) {
		t.Fatalf("duplicate algorithm error = %v, want ErrAlgorithmExists", err)
	}
	if err := a.RegisterAlgorithm("rfc8617"); !errors.Is(err, impl.ErrAlgorithmBudget) {
		t.Fatalf("second algorithm error = %v, want ErrAlgorithmBudget", err)
	}
}

func TestOpenChainValidatesDigest(t *testing.T) {
	a := newArc(t, defaultArcConfig())
	if _, err := a.OpenChain(""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank digest error = %v, want ErrInvalidRequest", err)
	}
	chainID := arcOpen(t, a, "digest-a")
	instances, ok := a.Chain(chainID)
	if !ok || len(instances) != 0 {
		t.Fatalf("fresh chain = %v/%v, want an empty chain", instances, ok)
	}
	if _, ok := a.Chain("chain-ghost"); ok {
		t.Fatal("Chain reported an unknown chain")
	}
	if _, err := a.Binding("chain-ghost"); !errors.Is(err, impl.ErrChainNotFound) {
		t.Fatalf("binding unknown chain error = %v, want ErrChainNotFound", err)
	}
}

func TestAppendRequiresSequentialIndex(t *testing.T) {
	a := newArc(t, defaultArcConfig())
	chainID := arcOpen(t, a, "digest-a")
	second := arcInstance(t, a, chainID, 2, "hop-2")
	if err := a.AppendSeal(chainID, second); !errors.Is(err, impl.ErrSealOrder) {
		t.Fatalf("out of order append error = %v, want ErrSealOrder", err)
	}
	arcAppend(t, a, chainID, 1, "hop-1")
	instances, _ := a.Chain(chainID)
	if len(instances) != 1 || instances[0].Index != 1 {
		t.Fatalf("chain after first append = %+v, want one hop", instances)
	}
	repeat := arcInstance(t, a, chainID, 1, "hop-again")
	if err := a.AppendSeal(chainID, repeat); !errors.Is(err, impl.ErrSealOrder) {
		t.Fatalf("repeated index error = %v, want ErrSealOrder", err)
	}
}

func TestAppendValidatesSealFields(t *testing.T) {
	a := newArc(t, defaultArcConfig())
	chainID := arcOpen(t, a, "digest-a")
	missing := arcInstance(t, a, chainID, 1, "hop-1")
	missing.Seal = nil
	if err := a.AppendSeal(chainID, missing); !errors.Is(err, impl.ErrSealMissing) {
		t.Fatalf("missing seal error = %v, want ErrSealMissing", err)
	}
	anonymous := arcInstance(t, a, chainID, 1, "")
	if err := a.AppendSeal(chainID, anonymous); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank instance error = %v, want ErrInvalidRequest", err)
	}
	unknown := arcInstance(t, a, chainID, 1, "hop-1")
	unknown.Algorithm = "rfc-unknown"
	if err := a.AppendSeal(chainID, unknown); !errors.Is(err, impl.ErrAlgorithmUnsupported) {
		t.Fatalf("unknown algorithm error = %v, want ErrAlgorithmUnsupported", err)
	}
	arcAppend(t, a, chainID, 1, "hop-1")
	duplicate := arcInstance(t, a, chainID, 2, "hop-1")
	if err := a.AppendSeal(chainID, duplicate); !errors.Is(err, impl.ErrDuplicateInstance) {
		t.Fatalf("duplicate instance error = %v, want ErrDuplicateInstance", err)
	}
}

func TestAppendBudgets(t *testing.T) {
	cfg := defaultArcConfig()
	cfg.MaxDepth = 2
	cfg.MaxAuthResults = 1
	cfg.MaxSignatureBytes = 4
	a := newArc(t, cfg)
	chainID := arcOpen(t, a, "digest-a")
	tooManyResults := arcInstance(t, a, chainID, 1, "hop-1")
	tooManyResults.AuthResults = []impl.AuthResult{{Method: "spf", Verdict: "pass"}, {Method: "dkim", Verdict: "pass"}}
	if err := a.AppendSeal(chainID, tooManyResults); !errors.Is(err, impl.ErrAuthBudget) {
		t.Fatalf("auth result budget error = %v, want ErrAuthBudget", err)
	}
	tooLongSig := arcInstance(t, a, chainID, 1, "hop-1")
	tooLongSig.MessageSignature = []byte("0123456789")
	if err := a.AppendSeal(chainID, tooLongSig); !errors.Is(err, impl.ErrSignatureBudget) {
		t.Fatalf("signature budget error = %v, want ErrSignatureBudget", err)
	}
	arcAppend(t, a, chainID, 1, "hop-1")
	arcAppend(t, a, chainID, 2, "hop-2")
	if err := a.AppendSeal(chainID, arcInstance(t, a, chainID, 3, "hop-3")); !errors.Is(err, impl.ErrDepthBudget) {
		t.Fatalf("depth budget error = %v, want ErrDepthBudget", err)
	}
}

func TestAppendBindsPreviousSealDigest(t *testing.T) {
	a := newArc(t, defaultArcConfig())
	first := arcOpen(t, a, "digest-a")
	second := arcOpen(t, a, "digest-b")
	arcAppend(t, a, first, 1, "hop-a1")
	bindingA1, err := a.Binding(first)
	if err != nil {
		t.Fatalf("Binding(first) failed: %v", err)
	}
	arcAppend(t, a, second, 1, "hop-b1")
	spliced := arcInstance(t, a, second, 2, "hop-b2")
	spliced.PrevSealDigest = bindingA1
	if err := a.AppendSeal(second, spliced); !errors.Is(err, impl.ErrChainDigest) {
		t.Fatalf("spliced seal error = %v, want ErrChainDigest", err)
	}
	arcAppend(t, a, second, 2, "hop-b2")
}

func TestFinalizeVerifiesChain(t *testing.T) {
	a := newArc(t, defaultArcConfig())
	chainID := arcOpen(t, a, "digest-a")
	for i := 1; i <= 3; i++ {
		arcAppend(t, a, chainID, i, "hop-"+string(rune('0'+i)))
	}
	verdict, err := a.Finalize(chainID)
	if err != nil {
		t.Fatalf("Finalize failed: %v", err)
	}
	if !verdict.Trusted || verdict.State != impl.ChainVerified || verdict.Depth != 3 {
		t.Fatalf("verdict = %+v, want a trusted chain of depth 3", verdict)
	}
	cached, ok := a.Verdict(chainID)
	if !ok || cached.Trusted != verdict.Trusted || cached.Depth != verdict.Depth {
		t.Fatalf("cached verdict = %+v/%v, want %+v", cached, ok, verdict)
	}
	if err := a.AppendSeal(chainID, arcInstance(t, a, chainID, 4, "hop-4")); !errors.Is(err, impl.ErrStateViolation) {
		t.Fatalf("append after finalize error = %v, want ErrStateViolation", err)
	}
}

func TestRecheckDetectsDigestChange(t *testing.T) {
	a := newArc(t, defaultArcConfig())
	chainID := arcOpen(t, a, "digest-a")
	arcAppend(t, a, chainID, 1, "hop-1")
	arcAppend(t, a, chainID, 2, "hop-2")
	if _, err := a.Finalize(chainID); err != nil {
		t.Fatalf("Finalize failed: %v", err)
	}
	broken, err := a.Recheck(chainID, "digest-b")
	if err != nil {
		t.Fatalf("Recheck failed: %v", err)
	}
	if broken.Trusted || broken.State != impl.ChainBroken {
		t.Fatalf("verdict after digest change = %+v, want broken and untrusted", broken)
	}
	if broken.Reason == "" || broken.BrokenAt < 1 || broken.BrokenAt > 2 {
		t.Fatalf("broken verdict = %+v, want a broken hop and reason", broken)
	}
	if cached, _ := a.Verdict(chainID); cached.Trusted {
		t.Fatalf("cached verdict stayed trusted after digest change: %+v", cached)
	}
	restoredVerdict, err := a.Recheck(chainID, "digest-a")
	if err != nil {
		t.Fatalf("second Recheck failed: %v", err)
	}
	if !restoredVerdict.Trusted {
		t.Fatalf("verdict after restoring digest = %+v, want trusted", restoredVerdict)
	}
	if stats := a.Stats(); stats.Rechecks != 2 {
		t.Fatalf("recheck count = %d, want 2", stats.Rechecks)
	}
}

func TestRecheckSameDigestKeepsConclusion(t *testing.T) {
	a := newArc(t, defaultArcConfig())
	chainID := arcOpen(t, a, "digest-a")
	arcAppend(t, a, chainID, 1, "hop-1")
	first, err := a.Finalize(chainID)
	if err != nil {
		t.Fatalf("Finalize failed: %v", err)
	}
	again, err := a.Recheck(chainID, "digest-a")
	if err != nil {
		t.Fatalf("Recheck failed: %v", err)
	}
	if again.Trusted != first.Trusted || again.Depth != first.Depth || again.State != first.State {
		t.Fatalf("recheck = %+v, want same conclusion as %+v", again, first)
	}
}

func TestConcurrentAppendSingleWinner(t *testing.T) {
	a := newArc(t, defaultArcConfig())
	chainID := arcOpen(t, a, "digest-a")
	binding, err := a.Binding(chainID)
	if err != nil {
		t.Fatalf("Binding failed: %v", err)
	}

	const workers = 16
	var wg sync.WaitGroup
	results := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			inst := impl.SealInstance{
				Index:            1,
				InstanceID:       "hop-" + string(rune('a'+index)),
				AuthResults:      []impl.AuthResult{{Method: "spf", Verdict: "pass"}},
				MessageSignature: []byte("signature"),
				Seal:             []byte("seal"),
				PrevSealDigest:   binding,
				Algorithm:        "rfc6376",
			}
			results <- a.AppendSeal(chainID, inst)
		}(i)
	}
	wg.Wait()
	close(results)
	success := 0
	rejected := 0
	for err := range results {
		switch {
		case err == nil:
			success++
		case errors.Is(err, impl.ErrSealOrder):
			rejected++
		default:
			t.Fatalf("unexpected concurrent error = %v", err)
		}
	}
	if success != 1 || rejected != workers-1 {
		t.Fatalf("success/rejected = %d/%d, want 1/%d", success, rejected, workers-1)
	}
	if instances, _ := a.Chain(chainID); len(instances) != 1 {
		t.Fatalf("chain length = %d, want 1", len(instances))
	}
}

func TestEmptyChainFinalizeRejected(t *testing.T) {
	a := newArc(t, defaultArcConfig())
	chainID := arcOpen(t, a, "digest-a")
	if _, err := a.Finalize(chainID); !errors.Is(err, impl.ErrChainEmpty) {
		t.Fatalf("empty finalize error = %v, want ErrChainEmpty", err)
	}
	if _, ok := a.Verdict(chainID); ok {
		t.Fatal("empty chain reported a verdict")
	}
}

func TestUnknownChainOperations(t *testing.T) {
	a := newArc(t, defaultArcConfig())
	if err := a.AppendSeal("chain-ghost", impl.SealInstance{}); !errors.Is(err, impl.ErrChainNotFound) {
		t.Fatalf("append unknown chain error = %v, want ErrChainNotFound", err)
	}
	if _, err := a.Finalize("chain-ghost"); !errors.Is(err, impl.ErrChainNotFound) {
		t.Fatalf("finalize unknown chain error = %v, want ErrChainNotFound", err)
	}
	if _, err := a.Recheck("chain-ghost", "digest-a"); !errors.Is(err, impl.ErrChainNotFound) {
		t.Fatalf("recheck unknown chain error = %v, want ErrChainNotFound", err)
	}
}

func TestSnapshotRestorePreservesChains(t *testing.T) {
	a := newArc(t, defaultArcConfig())
	chainID := arcOpen(t, a, "digest-a")
	arcAppend(t, a, chainID, 1, "hop-1")
	arcAppend(t, a, chainID, 2, "hop-2")
	if _, err := a.Finalize(chainID); err != nil {
		t.Fatalf("Finalize failed: %v", err)
	}
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newArc(t, impl.ArcConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Config() != a.Config() {
		t.Fatalf("restored config = %+v, want %+v", restored.Config(), a.Config())
	}
	instances, ok := restored.Chain(chainID)
	if !ok || len(instances) != 2 {
		t.Fatalf("restored chain = %d hops/%v, want 2", len(instances), ok)
	}
	verdict, ok := restored.Verdict(chainID)
	if !ok || !verdict.Trusted {
		t.Fatalf("restored verdict = %+v/%v, want trusted", verdict, ok)
	}
	changed, err := restored.Recheck(chainID, "digest-other")
	if err != nil {
		t.Fatalf("Recheck after restore failed: %v", err)
	}
	if changed.Trusted {
		t.Fatalf("recheck ignored the changed digest: %+v", changed)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if instances, _ := restored.Chain(chainID); len(instances) != 2 {
		t.Fatalf("rejected restore changed the chain to %d hops", len(instances))
	}
}

func TestStatsCounters(t *testing.T) {
	a := newArc(t, defaultArcConfig())
	good := arcOpen(t, a, "digest-a")
	arcAppend(t, a, good, 1, "hop-1")
	arcAppend(t, a, good, 2, "hop-2")
	if _, err := a.Finalize(good); err != nil {
		t.Fatalf("Finalize failed: %v", err)
	}
	bad := arcOpen(t, a, "digest-b")
	arcAppend(t, a, bad, 1, "hop-3")
	if _, err := a.Finalize(bad); err != nil {
		t.Fatalf("Finalize failed: %v", err)
	}
	if _, err := a.Recheck(bad, "digest-c"); err != nil {
		t.Fatalf("Recheck failed: %v", err)
	}
	stats := a.Stats()
	if stats.Chains != 2 || stats.Verified != 1 || stats.Broken != 1 || stats.Appended != 3 {
		t.Fatalf("stats = %+v, want 2 chains, 1 verified, 1 broken and 3 appends", stats)
	}
}

func TestChainReturnsImmutableCopy(t *testing.T) {
	a := newArc(t, defaultArcConfig())
	chainID := arcOpen(t, a, "digest-a")
	arcAppend(t, a, chainID, 1, "hop-1")
	first, _ := a.Chain(chainID)
	original := append([]byte(nil), first[0].Seal...)
	first[0].Seal[0] ^= 0xff
	second, _ := a.Chain(chainID)
	if !bytes.Equal(second[0].Seal, original) {
		t.Fatalf("chain copy mutation leaked: %q vs %q", second[0].Seal, original)
	}
	arcAppend(t, a, chainID, 2, "hop-2")
	third, _ := a.Chain(chainID)
	if len(third) != 2 {
		t.Fatalf("chain length = %d, want 2", len(third))
	}
}
