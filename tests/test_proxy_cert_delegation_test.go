package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-auth-07"
)

func newDelegation(maxDepth, maxPolicies, maxCerts int) *impl.ProxyCertDelegation {
	return impl.NewProxyCertDelegation(impl.ChainConfig{
		MaxDepth:           maxDepth,
		MaxPoliciesPerCert: maxPolicies,
		MaxCertificates:    maxCerts,
	})
}

func addProxyCert(t *testing.T, d *impl.ProxyCertDelegation, cert impl.ProxyCert) {
	t.Helper()
	if err := d.AddCertificate(cert); err != nil {
		t.Fatalf("AddCertificate(%q) failed: %v", cert.Digest, err)
	}
}

func plainCert(digest, subject, issuer string) impl.ProxyCert {
	return impl.ProxyCert{Digest: digest, Subject: subject, Issuer: issuer}
}

func delegatedCert(digest, subject, issuer string, pathLength int, policies ...string) impl.ProxyCert {
	return impl.ProxyCert{
		Digest:     digest,
		Subject:    subject,
		Issuer:     issuer,
		IsProxy:    true,
		PathLength: pathLength,
		Policies:   policies,
	}
}

func TestAddCertificateValidatesShapeAndDuplicates(t *testing.T) {
	d := newDelegation(3, 2, 3)
	if err := d.AddCertificate(impl.ProxyCert{Subject: "CN=A"}); !errors.Is(err, impl.ErrBadCertificate) {
		t.Fatalf("blank digest error = %v, want ErrBadCertificate", err)
	}
	if err := d.AddCertificate(impl.ProxyCert{Digest: "x"}); !errors.Is(err, impl.ErrBadCertificate) {
		t.Fatalf("blank subject error = %v, want ErrBadCertificate", err)
	}
	bad := delegatedCert("bad", "CN=A/proxy", "CN=A", -1, "1.2.3")
	if err := d.AddCertificate(bad); !errors.Is(err, impl.ErrBadCertificate) {
		t.Fatalf("negative path length error = %v, want ErrBadCertificate", err)
	}
	addProxyCert(t, d, plainCert("anchor", "CN=Root", "CN=Root"))
	if err := d.AddCertificate(plainCert("anchor", "CN=Root", "CN=Root")); !errors.Is(err, impl.ErrCertificateExists) {
		t.Fatalf("duplicate certificate error = %v, want ErrCertificateExists", err)
	}
	addProxyCert(t, d, plainCert("ee", "CN=Alice", "CN=Root"))
	addProxyCert(t, d, delegatedCert("p1", "CN=Alice/proxy", "CN=Alice", 1, "1.2.3"))
	if err := d.AddCertificate(plainCert("overflow", "CN=Bob", "CN=Root")); !errors.Is(err, impl.ErrBudgetExceeded) {
		t.Fatalf("certificate budget error = %v, want ErrBudgetExceeded", err)
	}
}

func TestCertificateLookupAndRemoval(t *testing.T) {
	d := newDelegation(3, 2, 10)
	if _, err := d.Certificate("ghost"); !errors.Is(err, impl.ErrCertificateUnknown) {
		t.Fatalf("unknown certificate error = %v, want ErrCertificateUnknown", err)
	}
	addProxyCert(t, d, plainCert("anchor", "CN=Root", "CN=Root"))
	cert, err := d.Certificate("anchor")
	if err != nil {
		t.Fatalf("Certificate(anchor) failed: %v", err)
	}
	if cert.Subject != "CN=Root" || cert.IsProxy {
		t.Fatalf("certificate = %+v, want the registered plain certificate", cert)
	}
	if list := d.Certificates(); len(list) != 1 {
		t.Fatalf("certificate count = %d, want 1", len(list))
	}
	if err := d.RemoveCertificate("anchor"); err != nil {
		t.Fatalf("RemoveCertificate failed: %v", err)
	}
	if err := d.RemoveCertificate("anchor"); !errors.Is(err, impl.ErrCertificateUnknown) {
		t.Fatalf("repeated removal error = %v, want ErrCertificateUnknown", err)
	}
	if list := d.Certificates(); len(list) != 0 {
		t.Fatalf("certificate count after removal = %d, want 0", len(list))
	}
}

func TestValidateSimpleChainWithoutProxies(t *testing.T) {
	d := newDelegation(3, 4, 10)
	addProxyCert(t, d, impl.ProxyCert{Digest: "anchor", Subject: "CN=Root", Issuer: "CN=Root", Policies: []string{"1.2.3"}})
	addProxyCert(t, d, plainCert("ee", "CN=Alice", "CN=Root"))
	result, err := d.ValidateChain("anchor", "ee", nil)
	if err != nil {
		t.Fatalf("ValidateChain failed: %v", err)
	}
	if result.Anchor != "anchor" || result.EndEntity != "ee" || result.Depth != 0 {
		t.Fatalf("result = %+v, want anchor to ee at depth 0", result)
	}
	if len(result.Policies) != 1 || result.Policies[0] != "1.2.3" {
		t.Fatalf("policies = %v, want the anchor policy set", result.Policies)
	}
	if result.CacheKey == "" {
		t.Fatalf("cache key is empty")
	}
	addProxyCert(t, d, plainCert("orphan", "CN=Bob", "CN=Other"))
	if _, err := d.ValidateChain("anchor", "orphan", nil); !errors.Is(err, impl.ErrSubjectBinding) {
		t.Fatalf("end entity issuer mismatch error = %v, want ErrSubjectBinding", err)
	}
	if _, err := d.ValidateChain("anchor", "ghost", nil); !errors.Is(err, impl.ErrCertificateUnknown) {
		t.Fatalf("unknown end entity error = %v, want ErrCertificateUnknown", err)
	}
}

func TestMaxDepthRejectsLongChain(t *testing.T) {
	d := newDelegation(1, 4, 10)
	addProxyCert(t, d, impl.ProxyCert{Digest: "anchor", Subject: "CN=Root", Issuer: "CN=Root", Policies: []string{"1.2.3"}})
	addProxyCert(t, d, plainCert("ee", "CN=Alice", "CN=Root"))
	addProxyCert(t, d, delegatedCert("p1", "CN=Alice/proxy", "CN=Alice", 3, "1.2.3"))
	addProxyCert(t, d, delegatedCert("p2", "CN=Alice/proxy/proxy", "CN=Alice/proxy", 2, "1.2.3"))
	if result, err := d.ValidateChain("anchor", "ee", []string{"p1"}); err != nil || result.Depth != 1 {
		t.Fatalf("one proxy chain = %+v/%v, want depth 1", result, err)
	}
	if _, err := d.ValidateChain("anchor", "ee", []string{"p1", "p2"}); !errors.Is(err, impl.ErrDepthExceeded) {
		t.Fatalf("two proxy chain error = %v, want ErrDepthExceeded", err)
	}
}

func TestPathLengthZeroBlocksFurtherDelegation(t *testing.T) {
	d := newDelegation(3, 4, 10)
	addProxyCert(t, d, impl.ProxyCert{Digest: "anchor", Subject: "CN=Root", Issuer: "CN=Root", Policies: []string{"1.2.3"}})
	addProxyCert(t, d, plainCert("ee", "CN=Alice", "CN=Root"))
	addProxyCert(t, d, delegatedCert("p1", "CN=Alice/proxy", "CN=Alice", 0, "1.2.3"))
	addProxyCert(t, d, delegatedCert("p2", "CN=Alice/proxy/proxy", "CN=Alice/proxy", 0, "1.2.3"))
	if result, err := d.ValidateChain("anchor", "ee", []string{"p1"}); err != nil || result.Depth != 1 {
		t.Fatalf("leaf proxy chain = %+v/%v, want depth 1", result, err)
	}
	if _, err := d.ValidateChain("anchor", "ee", []string{"p1", "p2"}); !errors.Is(err, impl.ErrPathLengthExceeded) {
		t.Fatalf("delegation past zero path length error = %v, want ErrPathLengthExceeded", err)
	}
}

func TestPathLengthDecrementsAcrossLayers(t *testing.T) {
	d := newDelegation(4, 4, 10)
	addProxyCert(t, d, impl.ProxyCert{Digest: "anchor", Subject: "CN=Root", Issuer: "CN=Root", Policies: []string{"1.2.3"}})
	addProxyCert(t, d, plainCert("ee", "CN=Alice", "CN=Root"))
	addProxyCert(t, d, delegatedCert("p1", "CN=Alice/proxy", "CN=Alice", 2, "1.2.3"))
	addProxyCert(t, d, delegatedCert("p2", "CN=Alice/proxy/proxy", "CN=Alice/proxy", 1, "1.2.3"))
	addProxyCert(t, d, delegatedCert("p3", "CN=Alice/proxy/proxy/proxy", "CN=Alice/proxy/proxy", 0, "1.2.3"))
	addProxyCert(t, d, delegatedCert("p4", "CN=Alice/proxy/proxy/proxy/proxy", "CN=Alice/proxy/proxy/proxy", 0, "1.2.3"))
	if result, err := d.ValidateChain("anchor", "ee", []string{"p1", "p2", "p3"}); err != nil || result.Depth != 3 {
		t.Fatalf("three proxy chain = %+v/%v, want depth 3", result, err)
	}
	if _, err := d.ValidateChain("anchor", "ee", []string{"p1", "p2", "p3", "p4"}); !errors.Is(err, impl.ErrPathLengthExceeded) {
		t.Fatalf("four proxy chain error = %v, want ErrPathLengthExceeded", err)
	}
}

func TestSubjectBindingRequiresSuffixOrExplicitTarget(t *testing.T) {
	d := newDelegation(3, 4, 10)
	addProxyCert(t, d, impl.ProxyCert{Digest: "anchor", Subject: "CN=Root", Issuer: "CN=Root", Policies: []string{"1.2.3"}})
	addProxyCert(t, d, impl.ProxyCert{
		Digest:            "ee",
		Subject:           "CN=Alice",
		Issuer:            "CN=Root",
		DelegationTargets: []string{"CN=NamedProxy"},
	})
	addProxyCert(t, d, delegatedCert("suffix", "CN=Alice/proxy", "CN=Alice", 1, "1.2.3"))
	addProxyCert(t, d, delegatedCert("self", "CN=Alice", "CN=Alice", 1, "1.2.3"))
	addProxyCert(t, d, delegatedCert("named", "CN=NamedProxy", "CN=Alice", 1, "1.2.3"))
	if _, err := d.ValidateChain("anchor", "ee", []string{"suffix"}); err != nil {
		t.Fatalf("suffix bound proxy failed: %v", err)
	}
	if _, err := d.ValidateChain("anchor", "ee", []string{"self"}); !errors.Is(err, impl.ErrSubjectBinding) {
		t.Fatalf("self-issued proxy subject error = %v, want ErrSubjectBinding", err)
	}
	if _, err := d.ValidateChain("anchor", "ee", []string{"named"}); err != nil {
		t.Fatalf("explicitly delegated subject failed: %v", err)
	}
}

func TestNonProxyIntermediaryAndBrokenIssuerRejected(t *testing.T) {
	d := newDelegation(3, 4, 10)
	addProxyCert(t, d, impl.ProxyCert{Digest: "anchor", Subject: "CN=Root", Issuer: "CN=Root", Policies: []string{"1.2.3"}})
	addProxyCert(t, d, plainCert("ee", "CN=Alice", "CN=Root"))
	addProxyCert(t, d, plainCert("plain", "CN=Alice", "CN=Alice"))
	addProxyCert(t, d, delegatedCert("p1", "CN=Alice/proxy", "CN=Alice", 2, "1.2.3"))
	addProxyCert(t, d, delegatedCert("broken", "CN=Alice/proxy/proxy", "CN=Ghost", 1, "1.2.3"))
	if _, err := d.ValidateChain("anchor", "ee", []string{"plain"}); !errors.Is(err, impl.ErrNotProxyCertificate) {
		t.Fatalf("plain intermediary error = %v, want ErrNotProxyCertificate", err)
	}
	if _, err := d.ValidateChain("anchor", "ee", []string{"p1", "broken"}); !errors.Is(err, impl.ErrSubjectBinding) {
		t.Fatalf("broken issuer error = %v, want ErrSubjectBinding", err)
	}
}

func TestPolicySetCannotExpand(t *testing.T) {
	d := newDelegation(3, 4, 10)
	addProxyCert(t, d, impl.ProxyCert{Digest: "anchor", Subject: "CN=Root", Issuer: "CN=Root", Policies: []string{"1.2.3", "1.2.4"}})
	addProxyCert(t, d, plainCert("ee", "CN=Alice", "CN=Root"))
	addProxyCert(t, d, delegatedCert("p1", "CN=Alice/proxy", "CN=Alice", 2, "1.2.3"))
	addProxyCert(t, d, delegatedCert("expand", "CN=Alice/proxy/proxy", "CN=Alice/proxy", 1, "1.2.3", "9.9.9"))
	addProxyCert(t, d, delegatedCert("narrow", "CN=Alice/proxy/proxy", "CN=Alice/proxy", 1, "1.2.3"))
	if _, err := d.ValidateChain("anchor", "ee", []string{"p1", "expand"}); !errors.Is(err, impl.ErrPolicyExpansion) {
		t.Fatalf("policy expansion error = %v, want ErrPolicyExpansion", err)
	}
	result, err := d.ValidateChain("anchor", "ee", []string{"p1", "narrow"})
	if err != nil {
		t.Fatalf("narrowed policy chain failed: %v", err)
	}
	if len(result.Policies) != 1 || result.Policies[0] != "1.2.3" {
		t.Fatalf("policies = %v, want the narrowed set", result.Policies)
	}
}

func TestUnknownCriticalExtensionRejectsWholeChain(t *testing.T) {
	d := newDelegation(3, 4, 10)
	addProxyCert(t, d, impl.ProxyCert{Digest: "anchor", Subject: "CN=Root", Issuer: "CN=Root", Policies: []string{"1.2.3"}})
	addProxyCert(t, d, impl.ProxyCert{
		Digest:          "ee",
		Subject:         "CN=Alice",
		Issuer:          "CN=Root",
		CriticalUnknown: []string{"9.9.1"},
	})
	addProxyCert(t, d, impl.ProxyCert{
		Digest:          "p1",
		Subject:         "CN=Alice/proxy",
		Issuer:          "CN=Alice",
		IsProxy:         true,
		PathLength:      1,
		Policies:        []string{"1.2.3"},
		CriticalUnknown: []string{"9.9.2"},
	})
	if _, err := d.ValidateChain("anchor", "ee", nil); !errors.Is(err, impl.ErrUnknownCriticalExtension) {
		t.Fatalf("end entity critical extension error = %v, want ErrUnknownCriticalExtension", err)
	}
	if _, err := d.ValidateChain("anchor", "ee", []string{"p1"}); !errors.Is(err, impl.ErrUnknownCriticalExtension) {
		t.Fatalf("proxy critical extension error = %v, want ErrUnknownCriticalExtension", err)
	}
}

func TestPolicyCountBudgetRejectsCertificate(t *testing.T) {
	d := newDelegation(3, 2, 10)
	addProxyCert(t, d, impl.ProxyCert{Digest: "anchor", Subject: "CN=Root", Issuer: "CN=Root", Policies: []string{"1.2.3"}})
	wide := delegatedCert("wide", "CN=Alice/proxy", "CN=Alice", 1, "1.2.3", "1.2.4", "1.2.5")
	if err := d.AddCertificate(wide); !errors.Is(err, impl.ErrBudgetExceeded) {
		t.Fatalf("policy budget error = %v, want ErrBudgetExceeded", err)
	}
}

func TestSuccessfulValidationIsCachedAndFailuresAreNot(t *testing.T) {
	d := newDelegation(3, 4, 10)
	addProxyCert(t, d, impl.ProxyCert{Digest: "anchor", Subject: "CN=Root", Issuer: "CN=Root", Policies: []string{"1.2.3"}})
	addProxyCert(t, d, plainCert("ee", "CN=Alice", "CN=Root"))
	addProxyCert(t, d, delegatedCert("p1", "CN=Alice/proxy", "CN=Alice", 2, "1.2.3"))
	addProxyCert(t, d, delegatedCert("p2", "CN=Alice/proxy/proxy", "CN=Alice/proxy", 1, "1.2.3"))
	if _, ok := d.CachedResult("anchor", "ee", 2, []string{"1.2.3"}); ok {
		t.Fatalf("cache hit before validation")
	}
	if _, err := d.ValidateChain("anchor", "ee", []string{"p1", "p2"}); err != nil {
		t.Fatalf("valid chain failed: %v", err)
	}
	cached, ok := d.CachedResult("anchor", "ee", 2, []string{"1.2.3"})
	if !ok || cached.Depth != 2 || cached.Anchor != "anchor" {
		t.Fatalf("cached result = %+v/%v, want the validated chain", cached, ok)
	}
	if d.CachedCount() != 1 {
		t.Fatalf("cache count = %d, want 1", d.CachedCount())
	}
	if _, ok := d.CachedResult("anchor", "ee", 1, []string{"1.2.3"}); ok {
		t.Fatalf("cache hit for a different depth")
	}
	addProxyCert(t, d, delegatedCert("expand", "CN=Alice/proxy/proxy", "CN=Alice/proxy", 0, "9.9.9"))
	if _, err := d.ValidateChain("anchor", "ee", []string{"p1", "expand"}); !errors.Is(err, impl.ErrPolicyExpansion) {
		t.Fatalf("expanding chain error = %v, want ErrPolicyExpansion", err)
	}
	if d.CachedCount() != 1 {
		t.Fatalf("cache count after rejection = %d, want 1", d.CachedCount())
	}
	if stats := d.Stats(); stats.Rejections != 1 || stats.Validations != 1 {
		t.Fatalf("stats = %+v, want one validation and one rejection", stats)
	}
	if dropped := d.InvalidateCache(); dropped != 1 {
		t.Fatalf("dropped cache entries = %d, want 1", dropped)
	}
	if d.CachedCount() != 0 {
		t.Fatalf("cache count after invalidation = %d, want 0", d.CachedCount())
	}
}

func TestCacheGenerationAdvanceDropsEntries(t *testing.T) {
	d := newDelegation(3, 4, 10)
	addProxyCert(t, d, impl.ProxyCert{Digest: "anchor", Subject: "CN=Root", Issuer: "CN=Root", Policies: []string{"1.2.3"}})
	addProxyCert(t, d, plainCert("ee", "CN=Alice", "CN=Root"))
	if _, err := d.ValidateChain("anchor", "ee", nil); err != nil {
		t.Fatalf("ValidateChain failed: %v", err)
	}
	if d.CachedCount() != 1 {
		t.Fatalf("cache count = %d, want 1", d.CachedCount())
	}
	generation := d.AdvanceCacheGeneration()
	if generation != 1 {
		t.Fatalf("generation = %d, want 1", generation)
	}
	if d.CachedCount() != 0 {
		t.Fatalf("cache count after generation advance = %d, want 0", d.CachedCount())
	}
	if _, ok := d.CachedResult("anchor", "ee", 0, []string{"1.2.3"}); ok {
		t.Fatalf("cache hit after generation advance")
	}
	if stats := d.Stats(); stats.Generation != 1 {
		t.Fatalf("stats generation = %d, want 1", stats.Generation)
	}
}

func TestSnapshotRestoreRebuildsCertificatesAndCache(t *testing.T) {
	d := newDelegation(3, 4, 10)
	addProxyCert(t, d, impl.ProxyCert{Digest: "anchor", Subject: "CN=Root", Issuer: "CN=Root", Policies: []string{"1.2.3"}})
	addProxyCert(t, d, plainCert("ee", "CN=Alice", "CN=Root"))
	if _, err := d.ValidateChain("anchor", "ee", nil); err != nil {
		t.Fatalf("ValidateChain failed: %v", err)
	}
	data, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newDelegation(3, 4, 10)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if _, err := restored.Certificate("anchor"); err != nil {
		t.Fatalf("restored certificate lookup failed: %v", err)
	}
	if _, ok := restored.CachedResult("anchor", "ee", 0, []string{"1.2.3"}); !ok {
		t.Fatalf("restored cache miss")
	}
	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if restored.CachedCount() != 1 {
		t.Fatalf("cache count after malformed restore = %d, want 1", restored.CachedCount())
	}
	if _, err := restored.Certificate("anchor"); err != nil {
		t.Fatalf("certificate after malformed restore failed: %v", err)
	}
}

func TestConcurrentValidationCachesSingleEntry(t *testing.T) {
	d := newDelegation(3, 4, 10)
	addProxyCert(t, d, impl.ProxyCert{Digest: "anchor", Subject: "CN=Root", Issuer: "CN=Root", Policies: []string{"1.2.3"}})
	addProxyCert(t, d, plainCert("ee", "CN=Alice", "CN=Root"))
	addProxyCert(t, d, delegatedCert("p1", "CN=Alice/proxy", "CN=Alice", 1, "1.2.3"))
	const workers = 20
	var wg sync.WaitGroup
	var mu sync.Mutex
	failures := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := d.ValidateChain("anchor", "ee", []string{"p1"}); err != nil {
				mu.Lock()
				failures++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if failures != 0 {
		t.Fatalf("concurrent validation failures = %d, want 0", failures)
	}
	if d.CachedCount() != 1 {
		t.Fatalf("cache count = %d, want 1", d.CachedCount())
	}
	if stats := d.Stats(); stats.Validations != 1 || stats.Rejections != 0 {
		t.Fatalf("stats = %+v, want one computed validation", stats)
	}
}
