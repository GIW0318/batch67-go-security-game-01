package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-container-policy-gate"
)

func testGateConfig() impl.Config {
	return impl.Config{
		MaxImages:     16,
		MaxPolicies:   8,
		MaxActive:     4,
		MaxReplicas:   4,
		MaxImageBytes: 64,
		BatchLimit:    8,
		ByteBudget:    4096,
	}
}

func registerGateImage(t *testing.T, g *impl.ContainerPolicyGate, digest, registry, repository, severity string, size int, signed bool) impl.ImageReceipt {
	t.Helper()
	receipt, err := g.RegisterImage(impl.ImageInput{
		Digest:     digest,
		Registry:   registry,
		Repository: repository,
		Severity:   severity,
		SizeBytes:  size,
		Signed:     signed,
	})
	if err != nil {
		t.Fatalf("RegisterImage(%s) failed: %v", digest, err)
	}
	return receipt
}

func addGatePolicy(t *testing.T, g *impl.ContainerPolicyGate, id, namespace, maxSeverity string, allowed []string, requireSignature bool) {
	t.Helper()
	if err := g.AddPolicy(impl.PolicyInput{
		ID:                id,
		Namespace:         namespace,
		MaxSeverity:       maxSeverity,
		AllowedRegistries: allowed,
		RequireSignature:  requireSignature,
	}); err != nil {
		t.Fatalf("AddPolicy(%s) failed: %v", id, err)
	}
}

func TestNewGateStartsEmptyAndRejectsUnknownRelease(t *testing.T) {
	g := impl.NewContainerPolicyGate(testGateConfig())
	cfg := g.Config()
	if cfg.MaxImages != 16 || cfg.MaxPolicies != 8 || cfg.MaxActive != 4 || cfg.MaxReplicas != 4 || cfg.BatchLimit != 8 {
		t.Fatalf("config = %+v, want the configured bounds", cfg)
	}
	if budget := g.Budget(); budget != 4096 {
		t.Fatalf("budget = %d, want 4096", budget)
	}
	if limit := g.AdmissionLimit(); limit != 4 {
		t.Fatalf("admission limit = %d, want 4", limit)
	}
	if generation := g.Generation(); generation != 1 {
		t.Fatalf("generation = %d, want 1", generation)
	}
	if digests := g.ImageDigests(); len(digests) != 0 {
		t.Fatalf("images = %v, want none", digests)
	}
	if ids := g.PolicyIDs(); len(ids) != 0 {
		t.Fatalf("policies = %v, want none", ids)
	}
	if active, indexed := g.ActiveCount(), g.IndexedCount(); active != 0 || indexed != 0 {
		t.Fatalf("active/indexed = %d/%d, want 0/0", active, indexed)
	}
	if stats := g.Stats(); stats.Images != 0 || stats.Policies != 0 || stats.Admitted != 0 || stats.Bytes != 0 {
		t.Fatalf("stats = %+v, want zero activity", stats)
	}
	if _, ok := g.Image("sha256:absent"); ok {
		t.Fatal("absent image is indexed")
	}
	if _, ok := g.Decision("adm-absent"); ok {
		t.Fatal("absent admission is tracked")
	}
	if _, err := g.Release("adm-absent"); !errors.Is(err, impl.ErrAdmissionMissing) {
		t.Fatalf("release of an absent admission error = %v, want ErrAdmissionMissing", err)
	}
}

func TestConfigureRejectsNonPositiveBounds(t *testing.T) {
	g := impl.NewContainerPolicyGate(testGateConfig())
	zeroImages := testGateConfig()
	zeroImages.MaxImages = 0
	if err := g.Configure(zeroImages); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero images error = %v, want ErrInvalidInput", err)
	}
	zeroPolicies := testGateConfig()
	zeroPolicies.MaxPolicies = 0
	if err := g.Configure(zeroPolicies); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero policies error = %v, want ErrInvalidInput", err)
	}
	zeroActive := testGateConfig()
	zeroActive.MaxActive = 0
	if err := g.Configure(zeroActive); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero active limit error = %v, want ErrInvalidInput", err)
	}
	zeroReplicas := testGateConfig()
	zeroReplicas.MaxReplicas = 0
	if err := g.Configure(zeroReplicas); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero replica limit error = %v, want ErrInvalidInput", err)
	}
	zeroBudget := testGateConfig()
	zeroBudget.ByteBudget = 0
	if err := g.Configure(zeroBudget); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if cfg := g.Config(); cfg.MaxImages != 16 || cfg.MaxPolicies != 8 || cfg.MaxActive != 4 {
		t.Fatalf("config after rejected updates = %+v, want the original bounds", cfg)
	}
	good := testGateConfig()
	good.MaxImages = 32
	good.MaxPolicies = 16
	good.MaxActive = 8
	good.ByteBudget = 8192
	if err := g.Configure(good); err != nil {
		t.Fatalf("Configure(good) failed: %v", err)
	}
	if cfg := g.Config(); cfg.MaxImages != 32 || cfg.MaxPolicies != 16 || cfg.MaxActive != 8 {
		t.Fatalf("config after accepted update = %+v, want 32 images, 16 policies and 8 active", cfg)
	}
	if budget, limit := g.Budget(), g.AdmissionLimit(); budget != 8192 || limit != 8 {
		t.Fatalf("budget/limit after accepted update = %d/%d, want 8192/8", budget, limit)
	}
}

func TestSetLimitsValidateBounds(t *testing.T) {
	g := impl.NewContainerPolicyGate(testGateConfig())
	if err := g.SetBudget(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if err := g.SetBudget(-8); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("negative budget error = %v, want ErrInvalidInput", err)
	}
	if err := g.SetBudget(2048); err != nil {
		t.Fatalf("SetBudget(2048) failed: %v", err)
	}
	if budget := g.Budget(); budget != 2048 {
		t.Fatalf("budget = %d, want 2048", budget)
	}
	if err := g.SetAdmissionLimit(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero admission limit error = %v, want ErrInvalidInput", err)
	}
	if err := g.SetAdmissionLimit(-1); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("negative admission limit error = %v, want ErrInvalidInput", err)
	}
	if err := g.SetAdmissionLimit(6); err != nil {
		t.Fatalf("SetAdmissionLimit(6) failed: %v", err)
	}
	if limit := g.AdmissionLimit(); limit != 6 {
		t.Fatalf("admission limit = %d, want 6", limit)
	}
	if stats := g.Stats(); stats.Bytes != 0 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want no admission activity", stats)
	}
}

func TestRegisterImageIndexesByDigest(t *testing.T) {
	g := impl.NewContainerPolicyGate(testGateConfig())
	first := registerGateImage(t, g, "sha256:alpha", "repo-a", "orders", impl.SeverityLow, 11, true)
	if !first.Indexed || first.Images != 1 || first.Bytes != 0 {
		t.Fatalf("first receipt = %+v, want one indexed image and no admitted bytes", first)
	}
	second := registerGateImage(t, g, "sha256:beta", "repo-b", "billing", impl.SeverityHigh, 22, false)
	if !second.Indexed || second.Images != 2 || second.Bytes != 0 {
		t.Fatalf("second receipt = %+v, want two indexed images and no admitted bytes", second)
	}
	image, ok := g.Image("sha256:alpha")
	if !ok {
		t.Fatal("indexed image is not retrievable")
	}
	if image.Registry != "repo-a" || image.Repository != "orders" || image.Severity != impl.SeverityLow || image.SizeBytes != 11 || !image.Signed || image.Admitted {
		t.Fatalf("image = %+v, want repo-a/orders/low/11/signed and not admitted", image)
	}
	digests := g.ImageDigests()
	if len(digests) != 2 || digests[0] != "sha256:alpha" || digests[1] != "sha256:beta" {
		t.Fatalf("digests = %v, want [sha256:alpha sha256:beta]", digests)
	}
	byRegistry := g.ImagesByRegistry("repo-a")
	if len(byRegistry) != 1 || byRegistry[0] != "sha256:alpha" {
		t.Fatalf("repo-a images = %v, want [sha256:alpha]", byRegistry)
	}
	if count := g.IndexedCount(); count != 2 {
		t.Fatalf("indexed count = %d, want 2", count)
	}
	stats := g.Stats()
	if stats.Images != 2 || stats.Admitted != 0 || stats.Bytes != 0 {
		t.Fatalf("stats = %+v, want two indexed images with no admissions", stats)
	}
}

func TestAddPolicyIndexesNamespace(t *testing.T) {
	g := impl.NewContainerPolicyGate(testGateConfig())
	addGatePolicy(t, g, "pol-prod", "prod", impl.SeverityHigh, []string{"repo-a", "repo-b"}, true)
	addGatePolicy(t, g, "pol-stage", "staging", impl.SeverityLow, []string{"repo-b"}, false)
	policy, ok := g.Policy("pol-prod")
	if !ok {
		t.Fatal("installed policy is not retrievable")
	}
	if policy.Namespace != "prod" || policy.MaxSeverity != impl.SeverityHigh || !policy.RequireSignature || len(policy.AllowedRegistries) != 2 {
		t.Fatalf("policy = %+v, want prod/high/signature with two registries", policy)
	}
	ids := g.PolicyIDs()
	if len(ids) != 2 || ids[0] != "pol-prod" || ids[1] != "pol-stage" {
		t.Fatalf("policy ids = %v, want [pol-prod pol-stage]", ids)
	}
	if count := g.Stats().Policies; count != 2 {
		t.Fatalf("policy count = %d, want 2", count)
	}
	if err := g.RemovePolicy("pol-stage"); err != nil {
		t.Fatalf("RemovePolicy(pol-stage) failed: %v", err)
	}
	if _, ok := g.Policy("pol-stage"); ok {
		t.Fatal("removed policy is still retrievable")
	}
	if count := g.Stats().Policies; count != 1 {
		t.Fatalf("policy count after removal = %d, want 1", count)
	}
}

func TestAdmitAllowsImageWithinPolicy(t *testing.T) {
	g := impl.NewContainerPolicyGate(testGateConfig())
	registerGateImage(t, g, "sha256:alpha", "repo-a", "orders", impl.SeverityHigh, 11, true)
	addGatePolicy(t, g, "pol-prod", "prod", impl.SeverityHigh, []string{"repo-a"}, true)
	decision, err := g.Admit(impl.AdmissionRequest{Namespace: "prod", Digest: "sha256:alpha", Replicas: 2})
	if err != nil {
		t.Fatalf("Admit failed: %v", err)
	}
	if decision.AdmissionID == "" {
		t.Fatal("decision carried no admission identifier")
	}
	if !decision.Allowed || decision.Released || decision.Namespace != "prod" || decision.Digest != "sha256:alpha" || decision.PolicyID != "pol-prod" || decision.Replicas != 2 {
		t.Fatalf("decision = %+v, want an allowed prod admission for sha256:alpha with two replicas", decision)
	}
	if decision.Active != 1 || decision.Bytes != 11 {
		t.Fatalf("decision counters = %d/%d, want 1 active and 11 bytes", decision.Active, decision.Bytes)
	}
	usage, ok := g.NamespaceUsage("prod")
	if !ok || usage.Active != 1 || usage.Admitted != 1 {
		t.Fatalf("namespace usage = %+v/%v, want one active and one admitted", usage, ok)
	}
	if active, bytes := g.ActiveCount(), g.Bytes(); active != 1 || bytes != 11 {
		t.Fatalf("active/bytes = %d/%d, want 1/11", active, bytes)
	}
	tracked, ok := g.Decision(decision.AdmissionID)
	if !ok || tracked.AdmissionID != decision.AdmissionID || tracked.Released {
		t.Fatalf("tracked decision = %+v/%v, want the active admission", tracked, ok)
	}
	ids := g.AdmissionIDs()
	if len(ids) != 1 || ids[0] != decision.AdmissionID {
		t.Fatalf("admission ids = %v, want exactly %q", ids, decision.AdmissionID)
	}
	stats := g.Stats()
	if stats.Admitted != 1 || stats.Active != 1 || stats.Bytes != 11 || stats.Denied != 0 {
		t.Fatalf("stats = %+v, want one admitted eleven-byte admission", stats)
	}
}

func TestReleaseRestoresAdmissionCapacity(t *testing.T) {
	g := impl.NewContainerPolicyGate(testGateConfig())
	registerGateImage(t, g, "sha256:alpha", "repo-a", "orders", impl.SeverityLow, 11, false)
	addGatePolicy(t, g, "pol-prod", "prod", impl.SeverityHigh, []string{"repo-a"}, false)
	first, err := g.Admit(impl.AdmissionRequest{Namespace: "prod", Digest: "sha256:alpha", Replicas: 1})
	if err != nil {
		t.Fatalf("first Admit failed: %v", err)
	}
	release, err := g.Release(first.AdmissionID)
	if err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if !release.Released || release.Active != 0 || release.Bytes != 0 {
		t.Fatalf("release = %+v, want a released admission with no active bytes", release)
	}
	if _, err := g.Release(first.AdmissionID); !errors.Is(err, impl.ErrAlreadyReleased) {
		t.Fatalf("second release error = %v, want ErrAlreadyReleased", err)
	}
	if active := g.ActiveCount(); active != 0 {
		t.Fatalf("active count after release = %d, want 0", active)
	}
	second, err := g.Admit(impl.AdmissionRequest{Namespace: "prod", Digest: "sha256:alpha", Replicas: 1})
	if err != nil {
		t.Fatalf("re-admission after release failed: %v", err)
	}
	if second.AdmissionID == first.AdmissionID {
		t.Fatalf("re-admission reused identifier %q", second.AdmissionID)
	}
	if second.Active != 1 || second.Bytes != 11 {
		t.Fatalf("re-admission counters = %d/%d, want 1/11", second.Active, second.Bytes)
	}
	stats := g.Stats()
	if stats.Released != 1 || stats.Admitted != 2 || stats.Active != 1 || stats.Bytes != 11 {
		t.Fatalf("stats = %+v, want two admissions, one release and eleven active bytes", stats)
	}
}

func TestRegisterRejectsIncompleteImage(t *testing.T) {
	g := impl.NewContainerPolicyGate(testGateConfig())
	inputs := []impl.ImageInput{
		{Digest: "", Registry: "repo-a", Repository: "orders", Severity: impl.SeverityLow, SizeBytes: 5},
		{Digest: "sha256:x", Registry: "", Repository: "orders", Severity: impl.SeverityLow, SizeBytes: 5},
		{Digest: "sha256:x", Registry: "repo-a", Repository: "", Severity: impl.SeverityLow, SizeBytes: 5},
		{Digest: "sha256:x", Registry: "repo-a", Repository: "orders", Severity: "", SizeBytes: 5},
		{Digest: "sha256:x", Registry: "repo-a", Repository: "orders", Severity: impl.SeverityLow, SizeBytes: 0},
		{Digest: "sha256:x", Registry: "repo-a", Repository: "orders", Severity: impl.SeverityLow, SizeBytes: 65},
	}
	for _, input := range inputs {
		if _, err := g.RegisterImage(input); !errors.Is(err, impl.ErrInvalidInput) {
			t.Fatalf("incomplete image %+v error = %v, want ErrInvalidInput", input, err)
		}
	}
	if count := g.IndexedCount(); count != 0 {
		t.Fatalf("indexed count = %d, want 0 after rejected images", count)
	}
	registerGateImage(t, g, "sha256:x", "repo-a", "orders", impl.SeverityLow, 5, false)
	if _, err := g.RegisterImage(impl.ImageInput{
		Digest: "sha256:x", Registry: "repo-b", Repository: "billing", Severity: impl.SeverityHigh, SizeBytes: 9,
	}); !errors.Is(err, impl.ErrImageExists) {
		t.Fatalf("duplicate image error = %v, want ErrImageExists", err)
	}
	if count := g.IndexedCount(); count != 1 {
		t.Fatalf("indexed count = %d, want 1 after duplicate rejection", count)
	}
	if count := g.Stats().Rejected; count != 0 {
		t.Fatalf("rejected counter = %d, want 0 because registration failures are not admissions", count)
	}
}

func TestAdmitRejectsUnknownImageAndPolicy(t *testing.T) {
	g := impl.NewContainerPolicyGate(testGateConfig())
	registerGateImage(t, g, "sha256:alpha", "repo-a", "orders", impl.SeverityLow, 5, false)
	if _, err := g.Admit(impl.AdmissionRequest{Namespace: "prod", Digest: "sha256:alpha", Replicas: 1}); !errors.Is(err, impl.ErrPolicyUnknown) {
		t.Fatalf("admission without a policy error = %v, want ErrPolicyUnknown", err)
	}
	addGatePolicy(t, g, "pol-prod", "prod", impl.SeverityHigh, []string{"repo-a"}, false)
	if _, err := g.Admit(impl.AdmissionRequest{Namespace: "prod", Digest: "sha256:absent", Replicas: 1}); !errors.Is(err, impl.ErrImageUnknown) {
		t.Fatalf("admission of an unindexed image error = %v, want ErrImageUnknown", err)
	}
	if _, err := g.Admit(impl.AdmissionRequest{Namespace: "", Digest: "sha256:alpha", Replicas: 1}); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("admission without a namespace error = %v, want ErrInvalidInput", err)
	}
	if _, err := g.Admit(impl.AdmissionRequest{Namespace: "prod", Digest: "", Replicas: 1}); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("admission without a digest error = %v, want ErrInvalidInput", err)
	}
	if _, err := g.Admit(impl.AdmissionRequest{Namespace: "prod", Digest: "sha256:alpha", Replicas: 0}); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("admission with zero replicas error = %v, want ErrInvalidInput", err)
	}
	if _, err := g.Admit(impl.AdmissionRequest{Namespace: "prod", Digest: "sha256:alpha", Replicas: 5}); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("admission above the replica limit error = %v, want ErrInvalidInput", err)
	}
	if active, bytes := g.ActiveCount(), g.Bytes(); active != 0 || bytes != 0 {
		t.Fatalf("active/bytes after rejected admissions = %d/%d, want 0/0", active, bytes)
	}
}

func TestPolicyDeniesDisallowedImages(t *testing.T) {
	g := impl.NewContainerPolicyGate(testGateConfig())
	addGatePolicy(t, g, "pol-prod", "prod", impl.SeverityMedium, []string{"repo-a"}, true)
	registerGateImage(t, g, "sha256:other", "repo-b", "orders", impl.SeverityLow, 5, true)
	registerGateImage(t, g, "sha256:unsigned", "repo-a", "orders", impl.SeverityLow, 5, false)
	registerGateImage(t, g, "sha256:severe", "repo-a", "orders", impl.SeverityHigh, 5, true)
	for _, digest := range []string{"sha256:other", "sha256:unsigned", "sha256:severe"} {
		if _, err := g.Admit(impl.AdmissionRequest{Namespace: "prod", Digest: digest, Replicas: 1}); !errors.Is(err, impl.ErrDenied) {
			t.Fatalf("admission of %s error = %v, want ErrDenied", digest, err)
		}
	}
	registerGateImage(t, g, "sha256:boundary", "repo-a", "orders", impl.SeverityMedium, 3, true)
	decision, err := g.Admit(impl.AdmissionRequest{Namespace: "prod", Digest: "sha256:boundary", Replicas: 1})
	if err != nil {
		t.Fatalf("admission at the policy boundary failed: %v", err)
	}
	if !decision.Allowed || decision.Bytes != 3 {
		t.Fatalf("boundary decision = %+v, want an allowed three-byte admission", decision)
	}
	stats := g.Stats()
	if stats.Denied != 3 || stats.Admitted != 1 || stats.Bytes != 3 || stats.Active != 1 {
		t.Fatalf("stats = %+v, want three denials and one admitted three-byte image", stats)
	}
}

func TestDuplicateActiveAdmissionRejected(t *testing.T) {
	g := impl.NewContainerPolicyGate(testGateConfig())
	registerGateImage(t, g, "sha256:alpha", "repo-a", "orders", impl.SeverityLow, 11, false)
	addGatePolicy(t, g, "pol-prod", "prod", impl.SeverityHigh, []string{"repo-a"}, false)
	first, err := g.Admit(impl.AdmissionRequest{Namespace: "prod", Digest: "sha256:alpha", Replicas: 1})
	if err != nil {
		t.Fatalf("first Admit failed: %v", err)
	}
	if _, err := g.Admit(impl.AdmissionRequest{Namespace: "prod", Digest: "sha256:alpha", Replicas: 1}); !errors.Is(err, impl.ErrAdmissionExists) {
		t.Fatalf("duplicate admission error = %v, want ErrAdmissionExists", err)
	}
	if active, bytes := g.ActiveCount(), g.Bytes(); active != 1 || bytes != 11 {
		t.Fatalf("active/bytes = %d/%d, want 1/11 after the rejected duplicate", active, bytes)
	}
	stats := g.Stats()
	if stats.Admitted != 1 || stats.Bytes != 11 {
		t.Fatalf("stats = %+v, want one admitted admission with eleven bytes", stats)
	}
	if _, ok := g.Decision(first.AdmissionID); !ok {
		t.Fatal("original admission disappeared after the duplicate was rejected")
	}
}

func TestImageQuotaStopsExtraImages(t *testing.T) {
	cfg := testGateConfig()
	cfg.MaxImages = 3
	g := impl.NewContainerPolicyGate(cfg)
	for i := 0; i < 3; i++ {
		registerGateImage(t, g, fmt.Sprintf("sha256:img-%02d", i), "repo-a", "orders", impl.SeverityLow, 2, false)
	}
	if count := g.IndexedCount(); count != 3 {
		t.Fatalf("indexed count = %d, want 3", count)
	}
	if _, err := g.RegisterImage(impl.ImageInput{
		Digest: "sha256:overflow", Registry: "repo-a", Repository: "orders", Severity: impl.SeverityLow, SizeBytes: 2,
	}); !errors.Is(err, impl.ErrImageQuota) {
		t.Fatalf("over-quota image error = %v, want ErrImageQuota", err)
	}
	if count := g.IndexedCount(); count != 3 {
		t.Fatalf("indexed count after rejection = %d, want 3", count)
	}
	if stats := g.Stats(); stats.Images != 3 {
		t.Fatalf("stats = %+v, want three indexed images", stats)
	}
}

func TestAdmissionLimitAndByteBudgetStopExtraAdmissions(t *testing.T) {
	cfg := testGateConfig()
	cfg.MaxActive = 2
	cfg.ByteBudget = 30
	g := impl.NewContainerPolicyGate(cfg)
	addGatePolicy(t, g, "pol-prod", "prod", impl.SeverityHigh, []string{"repo-a"}, false)
	registerGateImage(t, g, "sha256:a", "repo-a", "orders", impl.SeverityLow, 10, false)
	registerGateImage(t, g, "sha256:b", "repo-a", "orders", impl.SeverityLow, 10, false)
	registerGateImage(t, g, "sha256:c", "repo-a", "orders", impl.SeverityLow, 10, false)
	first := admitGateImage(t, g, "prod", "sha256:a")
	second := admitGateImage(t, g, "prod", "sha256:b")
	if first.Active != 1 || second.Active != 2 || second.Bytes != 20 {
		t.Fatalf("active/bytes after two admissions = %d/%d, want 2/20", second.Active, second.Bytes)
	}
	if _, err := g.Admit(impl.AdmissionRequest{Namespace: "prod", Digest: "sha256:c", Replicas: 1}); !errors.Is(err, impl.ErrAdmissionLimit) {
		t.Fatalf("admission above the active limit error = %v, want ErrAdmissionLimit", err)
	}
	if _, err := g.Release(first.AdmissionID); err != nil {
		t.Fatalf("Release(first) failed: %v", err)
	}
	third, err := g.Admit(impl.AdmissionRequest{Namespace: "prod", Digest: "sha256:c", Replicas: 1})
	if err != nil {
		t.Fatalf("admission after release failed: %v", err)
	}
	if third.Active != 2 || third.Bytes != 20 {
		t.Fatalf("third admission counters = %d/%d, want 2/20", third.Active, third.Bytes)
	}
	if _, err := g.Release(second.AdmissionID); err != nil {
		t.Fatalf("Release(second) failed: %v", err)
	}
	registerGateImage(t, g, "sha256:d", "repo-a", "orders", impl.SeverityLow, 21, false)
	if _, err := g.Admit(impl.AdmissionRequest{Namespace: "prod", Digest: "sha256:d", Replicas: 1}); !errors.Is(err, impl.ErrBudget) {
		t.Fatalf("admission above the byte budget error = %v, want ErrBudget", err)
	}
	if active, bytes := g.ActiveCount(), g.Bytes(); active != 1 || bytes != 10 {
		t.Fatalf("active/bytes after rejected budget admission = %d/%d, want 1/10", active, bytes)
	}
	stats := g.Stats()
	if stats.Released != 2 || stats.Admitted != 3 || stats.Bytes != 10 {
		t.Fatalf("stats = %+v, want three admissions, two releases and ten retained bytes", stats)
	}
}

func admitGateImage(t *testing.T, g *impl.ContainerPolicyGate, namespace, digest string) impl.Decision {
	t.Helper()
	decision, err := g.Admit(impl.AdmissionRequest{Namespace: namespace, Digest: digest, Replicas: 1})
	if err != nil {
		t.Fatalf("Admit(%s/%s) failed: %v", namespace, digest, err)
	}
	return decision
}

func TestSnapshotRoundTripKeepsAdmissions(t *testing.T) {
	g := impl.NewContainerPolicyGate(testGateConfig())
	registerGateImage(t, g, "sha256:alpha", "repo-a", "orders", impl.SeverityLow, 11, true)
	registerGateImage(t, g, "sha256:beta", "repo-a", "billing", impl.SeverityLow, 22, true)
	addGatePolicy(t, g, "pol-prod", "prod", impl.SeverityMedium, []string{"repo-a"}, false)
	first := admitGateImage(t, g, "prod", "sha256:alpha")
	mark, err := g.Checkpoint()
	if err != nil {
		t.Fatalf("Checkpoint failed: %v", err)
	}
	if mark.Generation != 2 || mark.Active != 1 || mark.Bytes != 11 || mark.Images != 2 {
		t.Fatalf("checkpoint = %+v, want generation 2 with one active admission and two images", mark)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	broken := impl.NewContainerPolicyGate(testGateConfig())
	if err := broken.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrCorruptSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrCorruptSnapshot", err)
	}
	if count := broken.IndexedCount(); count != 0 {
		t.Fatalf("indexed count after rejected snapshot = %d, want 0", count)
	}
	next := impl.NewContainerPolicyGate(testGateConfig())
	if err := next.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if generation := next.Generation(); generation != 2 {
		t.Fatalf("generation after restore = %d, want 2", generation)
	}
	if cfg := next.Config(); cfg.MaxImages != 16 || cfg.MaxActive != 4 || cfg.ByteBudget != 4096 {
		t.Fatalf("config after restore = %+v, want the snapshot bounds", cfg)
	}
	if count := next.IndexedCount(); count != 2 {
		t.Fatalf("indexed count after restore = %d, want 2", count)
	}
	if active, bytes := next.ActiveCount(), next.Bytes(); active != 1 || bytes != 11 {
		t.Fatalf("active/bytes after restore = %d/%d, want 1/11", active, bytes)
	}
	if _, ok := next.Image("sha256:alpha"); !ok {
		t.Fatal("indexed image missing after restore")
	}
	if _, ok := next.Policy("pol-prod"); !ok {
		t.Fatal("policy missing after restore")
	}
	if _, err := next.Admit(impl.AdmissionRequest{Namespace: "prod", Digest: "sha256:alpha", Replicas: 1}); !errors.Is(err, impl.ErrAdmissionExists) {
		t.Fatalf("duplicate admission after restore error = %v, want ErrAdmissionExists", err)
	}
	second, err := next.Admit(impl.AdmissionRequest{Namespace: "prod", Digest: "sha256:beta", Replicas: 1})
	if err != nil {
		t.Fatalf("admission after restore failed: %v", err)
	}
	if second.Active != 2 || second.Bytes != 33 {
		t.Fatalf("admission counters after restore = %d/%d, want 2/33", second.Active, second.Bytes)
	}
	if tracked, ok := next.Decision(first.AdmissionID); !ok || tracked.Digest != "sha256:alpha" {
		t.Fatalf("restored admission = %+v/%v, want the alpha admission", tracked, ok)
	}
	watermark, ok := next.Watermark()
	if !ok || watermark.Generation != 2 || watermark.Images != 2 || watermark.Active != 1 || watermark.Bytes != 11 {
		t.Fatalf("watermark after restore = %+v/%v, want the checkpoint marker", watermark, ok)
	}
}

func TestConcurrentAdmitDistinctImages(t *testing.T) {
	cfg := testGateConfig()
	cfg.MaxActive = 8
	g := impl.NewContainerPolicyGate(cfg)
	addGatePolicy(t, g, "pol-prod", "prod", impl.SeverityHigh, []string{"repo-a"}, false)
	const workers = 8
	for i := 0; i < workers; i++ {
		registerGateImage(t, g, fmt.Sprintf("sha256:img-%02d", i), "repo-a", "orders", impl.SeverityLow, 5, false)
	}
	decisions := make([]impl.Decision, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			decisions[idx], errs[idx] = g.Admit(impl.AdmissionRequest{
				Namespace: "prod",
				Digest:    fmt.Sprintf("sha256:img-%02d", idx),
				Replicas:  1,
			})
		}(i)
	}
	wg.Wait()
	seen := make(map[string]struct{}, workers)
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("concurrent admission %d failed: %v", i, errs[i])
		}
		if !decisions[i].Allowed || decisions[i].Digest != fmt.Sprintf("sha256:img-%02d", i) {
			t.Fatalf("decision %d = %+v, want an allowed admission of its own image", i, decisions[i])
		}
		seen[decisions[i].AdmissionID] = struct{}{}
	}
	if len(seen) != workers {
		t.Fatalf("distinct admissions = %d, want %d", len(seen), workers)
	}
	if active, bytes := g.ActiveCount(), g.Bytes(); active != workers || bytes != 5*workers {
		t.Fatalf("active/bytes = %d/%d, want %d/%d", active, bytes, workers, 5*workers)
	}
	stats := g.Stats()
	if stats.Admitted != workers || stats.Active != workers || stats.Bytes != 5*workers || stats.Denied != 0 {
		t.Fatalf("stats = %+v, want %d independently admitted images", stats, workers)
	}
}
