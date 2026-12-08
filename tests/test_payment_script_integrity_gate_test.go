package task

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	impl "gsb/batch67-go-safety-vuln-07"
)

func scriptConfig() impl.ScriptConfig {
	return impl.ScriptConfig{
		PaymentHosts:      []string{"pay.example.test"},
		AllowedAlgorithms: []string{"sha256"},
		MaxScripts:        4,
		MaxDigestBytes:    64,
		MaxReports:        4,
		ManifestKey:       []byte("unit-test-key"),
	}
}

func sha256Hex(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func scriptEntry(id string, algorithm string, digest string) impl.ScriptEntry {
	return impl.ScriptEntry{
		ID:        id,
		URL:       "https://pay.example.test/" + id + ".js",
		Host:      "pay.example.test",
		Algorithm: algorithm,
		Digest:    digest,
		SizeBytes: 16,
	}
}

func signedManifest(t *testing.T, gate *impl.PaymentScriptIntegrityGate, pageID string, entries ...impl.ScriptEntry) impl.ScriptManifest {
	t.Helper()
	manifest := impl.ScriptManifest{PageID: pageID, Scripts: entries}
	signature, err := gate.SignManifest(manifest)
	if err != nil {
		t.Fatalf("SignManifest: %v", err)
	}
	manifest.Signature = signature
	return manifest
}

func newScriptGate(t *testing.T, cfg impl.ScriptConfig) *impl.PaymentScriptIntegrityGate {
	t.Helper()
	gate, err := impl.NewPaymentScriptIntegrityGate(cfg)
	if err != nil {
		t.Fatalf("NewPaymentScriptIntegrityGate: %v", err)
	}
	if gate == nil {
		t.Fatal("NewPaymentScriptIntegrityGate returned nil")
	}
	return gate
}

func TestScriptConfigValidation(t *testing.T) {
	if _, err := impl.NewPaymentScriptIntegrityGate(scriptConfig()); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	bad := scriptConfig()
	bad.PaymentHosts = nil
	if _, err := impl.NewPaymentScriptIntegrityGate(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("empty host set error = %v, want ErrInvalidConfig", err)
	}
}

func TestManifestSignatureDeterministicAndTamperEvident(t *testing.T) {
	gate := newScriptGate(t, scriptConfig())
	manifest := impl.ScriptManifest{PageID: "page-a", Scripts: []impl.ScriptEntry{scriptEntry("app", "sha256", sha256Hex("app"))}}
	first, err := gate.SignManifest(manifest)
	if err != nil {
		t.Fatalf("SignManifest: %v", err)
	}
	second, err := gate.SignManifest(manifest)
	if err != nil {
		t.Fatalf("SignManifest second: %v", err)
	}
	if first != second {
		t.Fatalf("signature not deterministic: %q vs %q", first, second)
	}
	manifest.Signature = first
	if err := gate.VerifyManifest(manifest); err != nil {
		t.Fatalf("VerifyManifest: %v", err)
	}
	manifest.Scripts[0].Digest = sha256Hex("other")
	if err := gate.VerifyManifest(manifest); !errors.Is(err, impl.ErrBadSignature) {
		t.Fatalf("tampered manifest error = %v, want ErrBadSignature", err)
	}
}

func TestBadSignaturePutsPageInReadOnlyMode(t *testing.T) {
	gate := newScriptGate(t, scriptConfig())
	manifest := signedManifest(t, gate, "page-a", scriptEntry("app", "sha256", sha256Hex("app")))
	manifest.Signature = "tampered"
	if _, err := gate.LoadManifest(manifest); !errors.Is(err, impl.ErrBadSignature) {
		t.Fatalf("LoadManifest error = %v, want ErrBadSignature", err)
	}
	state, ok := gate.PageState("page-a")
	if !ok || !state.ReadOnly || state.Frozen || state.Verified {
		t.Fatalf("page state = %+v, ok=%v", state, ok)
	}
	check, err := gate.EvaluateScript("page-a", "app", "pay.example.test", []byte("app"))
	if !errors.Is(err, impl.ErrReadOnlyPage) {
		t.Fatalf("evaluate on read-only page error = %v, want ErrReadOnlyPage", err)
	}
	if check.Decision != "block" || check.Reason != "read_only" {
		t.Fatalf("check = %+v, want read_only block", check)
	}
}

func TestLoadManifestFreezesScriptList(t *testing.T) {
	gate := newScriptGate(t, scriptConfig())
	manifest := signedManifest(t, gate, "page-a",
		scriptEntry("s2", "sha256", sha256Hex("s2")),
		scriptEntry("s1", "sha256", sha256Hex("s1")),
	)
	result, err := gate.LoadManifest(manifest)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if !result.Frozen || result.ReadOnly || result.ScriptCount != 2 {
		t.Fatalf("load result = %+v", result)
	}
	state, ok := gate.PageState("page-a")
	if !ok || !state.Frozen || !state.Verified || state.ScriptCount != 2 || state.ReadOnly {
		t.Fatalf("page state = %+v, ok=%v", state, ok)
	}
	pinned := gate.PinnedScripts("page-a")
	if len(pinned) != 2 || pinned[0].ID != "s1" || pinned[1].ID != "s2" {
		t.Fatalf("pinned scripts = %+v", pinned)
	}
}

func TestEvaluateScriptAllowsMatchingDigest(t *testing.T) {
	gate := newScriptGate(t, scriptConfig())
	manifest := signedManifest(t, gate, "page-a", scriptEntry("app", "sha256", sha256Hex("app-body")))
	if _, err := gate.LoadManifest(manifest); err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	check, err := gate.EvaluateScript("page-a", "app", "pay.example.test", []byte("app-body"))
	if err != nil {
		t.Fatalf("EvaluateScript: %v", err)
	}
	if check.Decision != "allow" || check.Reason != "allowed" {
		t.Fatalf("check = %+v, want allow", check)
	}
	if stats := gate.Stats(); stats.Allowed != 1 || stats.Blocked != 0 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestEvaluateScriptBlocksDigestMismatch(t *testing.T) {
	gate := newScriptGate(t, scriptConfig())
	manifest := signedManifest(t, gate, "page-a", scriptEntry("app", "sha256", sha256Hex("app-body")))
	if _, err := gate.LoadManifest(manifest); err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	check, err := gate.EvaluateScript("page-a", "app", "pay.example.test", []byte("evil-body"))
	if err != nil {
		t.Fatalf("EvaluateScript: %v", err)
	}
	if check.Decision != "block" || check.Reason != "digest_mismatch" {
		t.Fatalf("check = %+v, want digest_mismatch", check)
	}
	if reports := gate.Reports(); len(reports) != 1 || reports[0].Reason != "digest_mismatch" {
		t.Fatalf("reports = %+v", reports)
	}
}

func TestEvaluateScriptBlocksForeignHostDespiteDigest(t *testing.T) {
	gate := newScriptGate(t, scriptConfig())
	manifest := signedManifest(t, gate, "page-a", scriptEntry("app", "sha256", sha256Hex("app-body")))
	if _, err := gate.LoadManifest(manifest); err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	check, err := gate.EvaluateScript("page-a", "app", "cdn.evil.test", []byte("app-body"))
	if err != nil {
		t.Fatalf("EvaluateScript: %v", err)
	}
	if check.Decision != "block" || check.Reason != "host_not_allowed" {
		t.Fatalf("check = %+v, want host_not_allowed", check)
	}
}

func TestEvaluateScriptBlocksDisallowedAlgorithm(t *testing.T) {
	gate := newScriptGate(t, scriptConfig())
	manifest := signedManifest(t, gate, "page-a", scriptEntry("app", "sha1", sha256Hex("app-body")))
	if _, err := gate.LoadManifest(manifest); err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	check, err := gate.EvaluateScript("page-a", "app", "pay.example.test", []byte("app-body"))
	if err != nil {
		t.Fatalf("EvaluateScript: %v", err)
	}
	if check.Decision != "block" || check.Reason != "algorithm_not_allowed" {
		t.Fatalf("check = %+v, want algorithm_not_allowed", check)
	}
}

func TestDynamicInsertOutsideManifestBlocked(t *testing.T) {
	gate := newScriptGate(t, scriptConfig())
	manifest := signedManifest(t, gate, "page-a", scriptEntry("app", "sha256", sha256Hex("app-body")))
	if _, err := gate.LoadManifest(manifest); err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	check, err := gate.CheckInsert("page-a", "inline-widget", scriptEntry("extra", "sha256", sha256Hex("extra")), []byte("extra"))
	if err != nil {
		t.Fatalf("CheckInsert: %v", err)
	}
	if check.Decision != "block" || check.Reason != "not_in_manifest" || !check.Dynamic {
		t.Fatalf("check = %+v, want dynamic not_in_manifest", check)
	}
	if stats := gate.Stats(); stats.DynamicChecked != 1 {
		t.Fatalf("dynamic checked = %d, want 1", stats.DynamicChecked)
	}
}

func TestDynamicInsertMatchingManifestAllowed(t *testing.T) {
	gate := newScriptGate(t, scriptConfig())
	manifest := signedManifest(t, gate, "page-a", scriptEntry("widget", "sha256", sha256Hex("widget-body")))
	if _, err := gate.LoadManifest(manifest); err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	check, err := gate.CheckInsert("page-a", "inline-widget", scriptEntry("widget", "sha256", sha256Hex("widget-body")), []byte("widget-body"))
	if err != nil {
		t.Fatalf("CheckInsert: %v", err)
	}
	if check.Decision != "allow" || !check.Dynamic {
		t.Fatalf("check = %+v, want dynamic allow", check)
	}
}

func TestDynamicInsertDigestMismatchBlocked(t *testing.T) {
	gate := newScriptGate(t, scriptConfig())
	manifest := signedManifest(t, gate, "page-a", scriptEntry("widget", "sha256", sha256Hex("widget-body")))
	if _, err := gate.LoadManifest(manifest); err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	check, err := gate.CheckInsert("page-a", "inline-widget", scriptEntry("widget", "sha256", sha256Hex("widget-body")), []byte("tampered"))
	if err != nil {
		t.Fatalf("CheckInsert: %v", err)
	}
	if check.Decision != "block" || check.Reason != "digest_mismatch" {
		t.Fatalf("check = %+v, want digest_mismatch", check)
	}
}

func TestDigestByteBudgetBlocksExecution(t *testing.T) {
	gate := newScriptGate(t, scriptConfig())
	big := make([]byte, 65)
	for index := range big {
		big[index] = 'a'
	}
	manifest := signedManifest(t, gate, "page-a", scriptEntry("app", "sha256", sha256Hex(string(big))))
	if _, err := gate.LoadManifest(manifest); err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	check, err := gate.EvaluateScript("page-a", "app", "pay.example.test", big)
	if err != nil {
		t.Fatalf("EvaluateScript: %v", err)
	}
	if check.Decision != "block" || check.Reason != "digest_budget" {
		t.Fatalf("check = %+v, want digest_budget", check)
	}
}

func TestReportBudgetDropsExcessRecords(t *testing.T) {
	cfg := scriptConfig()
	cfg.MaxReports = 2
	gate := newScriptGate(t, cfg)
	manifest := signedManifest(t, gate, "page-a", scriptEntry("app", "sha256", sha256Hex("app-body")))
	if _, err := gate.LoadManifest(manifest); err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	for index := 0; index < 3; index++ {
		if _, err := gate.EvaluateScript("page-a", "app", "pay.example.test", []byte("bad")); err != nil {
			t.Fatalf("EvaluateScript: %v", err)
		}
	}
	stats := gate.Stats()
	if len(gate.Reports()) != 2 || stats.ReportsDropped != 1 || stats.Blocked != 3 {
		t.Fatalf("stats = %+v, reports=%d", stats, len(gate.Reports()))
	}
}

func TestSnapshotRestoreKeepsOnlyPinnedScripts(t *testing.T) {
	gate := newScriptGate(t, scriptConfig())
	manifestA := signedManifest(t, gate, "page-a", scriptEntry("a1", "sha256", sha256Hex("a1")))
	if _, err := gate.LoadManifest(manifestA); err != nil {
		t.Fatalf("LoadManifest A: %v", err)
	}
	snapshot, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	manifestB := signedManifest(t, gate, "page-b", scriptEntry("b1", "sha256", sha256Hex("b1")))
	if _, err := gate.LoadManifest(manifestB); err != nil {
		t.Fatalf("LoadManifest B: %v", err)
	}
	if err := gate.Restore(snapshot); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if _, ok := gate.PageState("page-b"); ok {
		t.Fatal("page loaded after snapshot survived restore")
	}
	if pinned := gate.PinnedScripts("page-a"); len(pinned) != 1 || pinned[0].ID != "a1" {
		t.Fatalf("pinned after restore = %+v", pinned)
	}
	check, err := gate.EvaluateScript("page-a", "unknown", "pay.example.test", []byte("x"))
	if err != nil {
		t.Fatalf("EvaluateScript: %v", err)
	}
	if check.Reason != "not_in_manifest" {
		t.Fatalf("unknown script reason = %q, want not_in_manifest", check.Reason)
	}
	if err := gate.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("empty restore error = %v, want ErrBadSnapshot", err)
	}
}

func TestRemovePageClearsPinnedManifest(t *testing.T) {
	gate := newScriptGate(t, scriptConfig())
	if err := gate.RemovePage("missing"); !errors.Is(err, impl.ErrUnknownPage) {
		t.Fatalf("remove unknown error = %v, want ErrUnknownPage", err)
	}
	manifest := signedManifest(t, gate, "page-a", scriptEntry("app", "sha256", sha256Hex("app")))
	if _, err := gate.LoadManifest(manifest); err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if err := gate.RemovePage("page-a"); err != nil {
		t.Fatalf("RemovePage: %v", err)
	}
	if _, ok := gate.PageState("page-a"); ok {
		t.Fatal("removed page still present")
	}
	if _, err := gate.EvaluateScript("page-a", "app", "pay.example.test", []byte("app")); !errors.Is(err, impl.ErrUnknownPage) {
		t.Fatalf("evaluate removed page error = %v, want ErrUnknownPage", err)
	}
	if stats := gate.Stats(); stats.PagesRemoved != 1 {
		t.Fatalf("pages removed = %d, want 1", stats.PagesRemoved)
	}
}
