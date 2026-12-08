package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-safety-sys-13"
)

func assessmentConfig() impl.AssessmentConfig {
	return impl.AssessmentConfig{
		MaxAttempts:  4,
		MaxReleases:  4,
		TicketTTL:    500,
		MaxArtifacts: 8,
	}
}

func newGate() *impl.MacosGatekeeperAssessmentGate {
	return impl.NewMacosGatekeeperAssessmentGate(assessmentConfig())
}

func newGateWith(cfg impl.AssessmentConfig) *impl.MacosGatekeeperAssessmentGate {
	return impl.NewMacosGatekeeperAssessmentGate(cfg)
}

func validSpec(digest, ticketID string) impl.ArtifactSpec {
	return impl.ArtifactSpec{
		Digest:       digest,
		SignID:       "sign-dev",
		TicketID:     ticketID,
		TicketDigest: digest,
		TicketExpiry: 400,
		SourceApp:    "Safari",
		DownloadedAt: 10,
	}
}

func mustRegister(t *testing.T, g *impl.MacosGatekeeperAssessmentGate, path string, spec impl.ArtifactSpec) {
	t.Helper()
	if err := g.RegisterArtifact(path, spec); err != nil {
		t.Fatalf("RegisterArtifact(%q) failed: %v", path, err)
	}
}

func mustAssess(t *testing.T, g *impl.MacosGatekeeperAssessmentGate, path string, now int64) impl.AssessmentDecision {
	t.Helper()
	decision, err := g.Assess(path, now)
	if err != nil {
		t.Fatalf("Assess(%q) failed: %v", path, err)
	}
	return decision
}

func TestConfigAndRegisterValidation(t *testing.T) {
	g := newGate()
	if got := g.Config(); got != assessmentConfig() {
		t.Fatalf("Config = %+v, want %+v", got, assessmentConfig())
	}
	if err := g.RegisterArtifact("", validSpec("sha256:aa", "t1")); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank path error = %v, want ErrInvalidRequest", err)
	}
	if err := g.RegisterArtifact("/Applications/a.app", impl.ArtifactSpec{Digest: ""}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank digest error = %v, want ErrInvalidRequest", err)
	}
	mustRegister(t, g, "/Applications/a.app", validSpec("sha256:aa", "t1"))
	if err := g.RegisterArtifact("/Applications/a.app", validSpec("sha256:bb", "t2")); !errors.Is(err, impl.ErrPathConflict) {
		t.Fatalf("conflicting digest error = %v, want ErrPathConflict", err)
	}
	if err := g.RemoveArtifact("/Applications/a.app"); err != nil {
		t.Fatalf("RemoveArtifact failed: %v", err)
	}
	if _, err := g.Assess("/Applications/a.app", 100); !errors.Is(err, impl.ErrArtifactUnknown) {
		t.Fatalf("assess after removal error = %v, want ErrArtifactUnknown", err)
	}
	if err := g.RemoveArtifact("/Applications/a.app"); !errors.Is(err, impl.ErrArtifactUnknown) {
		t.Fatalf("second RemoveArtifact error = %v, want ErrArtifactUnknown", err)
	}
	small := newGateWith(impl.AssessmentConfig{MaxAttempts: 2, MaxReleases: 2, TicketTTL: 500, MaxArtifacts: 1})
	mustRegister(t, small, "/Applications/a.app", validSpec("sha256:aa", "t1"))
	if err := small.RegisterArtifact("/Applications/b.app", validSpec("sha256:bb", "t2")); !errors.Is(err, impl.ErrArtifactBudget) {
		t.Fatalf("artifact budget error = %v, want ErrArtifactBudget", err)
	}
}

func TestAssessUnknownArtifact(t *testing.T) {
	g := newGate()
	if _, err := g.Assess("", 100); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank path assess error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.Assess("/Applications/missing.app", 100); !errors.Is(err, impl.ErrArtifactUnknown) {
		t.Fatalf("unknown artifact assess error = %v, want ErrArtifactUnknown", err)
	}
	if _, err := g.TicketStatus("/Applications/missing.app", 100); !errors.Is(err, impl.ErrArtifactUnknown) {
		t.Fatalf("unknown artifact ticket error = %v, want ErrArtifactUnknown", err)
	}
	if _, err := g.LaunchPath("/Applications/missing.app"); !errors.Is(err, impl.ErrArtifactUnknown) {
		t.Fatalf("unknown artifact launch path error = %v, want ErrArtifactUnknown", err)
	}
}

func TestAssessRequiresQuarantine(t *testing.T) {
	g := newGate()
	spec := validSpec("sha256:aa", "t1")
	spec.SourceApp = ""
	mustRegister(t, g, "/Applications/a.app", spec)
	if _, ok := g.QuarantineOf("/Applications/a.app"); ok {
		t.Fatal("artifact without a source application reported a quarantine attribute")
	}
	decision := mustAssess(t, g, "/Applications/a.app", 100)
	if decision.Allowed || decision.Reason != impl.ReasonNoQuarantine {
		t.Fatalf("decision = %+v, want a denial for a missing quarantine attribute", decision)
	}
	if stats := g.Stats(); stats.Denied != 1 || stats.Allowed != 0 {
		t.Fatalf("stats = %+v, want one denial", stats)
	}
}

func TestAssessRequiresSignatureAndTicket(t *testing.T) {
	g := newGate()
	unsigned := validSpec("sha256:aa", "t1")
	unsigned.SignID = ""
	mustRegister(t, g, "/Applications/unsigned.app", unsigned)
	decision := mustAssess(t, g, "/Applications/unsigned.app", 100)
	if decision.Allowed || decision.Reason != impl.ReasonSignatureMissing {
		t.Fatalf("unsigned decision = %+v, want a signature denial", decision)
	}
	unticketed := validSpec("sha256:bb", "t2")
	unticketed.TicketID = ""
	unticketed.TicketDigest = ""
	mustRegister(t, g, "/Applications/unticketed.app", unticketed)
	decision = mustAssess(t, g, "/Applications/unticketed.app", 100)
	if decision.Allowed || decision.Reason != impl.ReasonTicketMissing {
		t.Fatalf("unticketed decision = %+v, want a notarization denial", decision)
	}
	status, err := g.TicketStatus("/Applications/unticketed.app", 100)
	if err != nil || status != impl.TicketMissing {
		t.Fatalf("ticket status = %q/%v, want %q", status, err, impl.TicketMissing)
	}
}

func TestAssessRejectsTicketMismatchAndExpiry(t *testing.T) {
	g := newGate()
	mismatch := validSpec("sha256:aa", "t1")
	mismatch.TicketDigest = "sha256:other"
	mustRegister(t, g, "/Applications/mismatch.app", mismatch)
	decision := mustAssess(t, g, "/Applications/mismatch.app", 100)
	if decision.Allowed || decision.Reason != impl.ReasonTicketMismatch {
		t.Fatalf("mismatch decision = %+v, want a ticket digest denial", decision)
	}
	status, err := g.TicketStatus("/Applications/mismatch.app", 100)
	if err != nil || status != impl.TicketMismatch {
		t.Fatalf("ticket status = %q/%v, want %q", status, err, impl.TicketMismatch)
	}
	expired := validSpec("sha256:bb", "t2")
	expired.TicketExpiry = 50
	mustRegister(t, g, "/Applications/expired.app", expired)
	decision = mustAssess(t, g, "/Applications/expired.app", 100)
	if decision.Allowed || decision.Reason != impl.ReasonTicketExpired {
		t.Fatalf("expired decision = %+v, want an expiry denial", decision)
	}
	status, err = g.TicketStatus("/Applications/expired.app", 100)
	if err != nil || status != impl.TicketExpired {
		t.Fatalf("ticket status = %q/%v, want %q", status, err, impl.TicketExpired)
	}
	capped := validSpec("sha256:cc", "t3")
	capped.TicketExpiry = 100000
	mustRegister(t, g, "/Applications/capped.app", capped)
	decision = mustAssess(t, g, "/Applications/capped.app", 600)
	if decision.Allowed || decision.Reason != impl.ReasonTicketExpired {
		t.Fatalf("capped decision = %+v, want the ticket lifetime cap to expire the ticket", decision)
	}
	if stats := g.Stats(); stats.Expired != 2 {
		t.Fatalf("expired count = %d, want 2", stats.Expired)
	}
}

func TestAssessAllowsNotarizedArtifact(t *testing.T) {
	g := newGate()
	mustRegister(t, g, "/Applications/ok.app", validSpec("sha256:aa", "t1"))
	decision := mustAssess(t, g, "/Applications/ok.app", 100)
	if !decision.Allowed || decision.Reason != impl.ReasonAllowed {
		t.Fatalf("decision = %+v, want an allow", decision)
	}
	if decision.Digest != "sha256:aa" || decision.SignID != "sign-dev" || decision.TicketID != "t1" {
		t.Fatalf("decision identity = %+v, want the registered digest, signer and ticket", decision)
	}
	if decision.Cached {
		t.Fatal("first assessment reported a cache hit")
	}
	launch, err := g.LaunchPath("/Applications/ok.app")
	if err != nil {
		t.Fatalf("LaunchPath failed: %v", err)
	}
	if launch == "" || launch == "/Applications/ok.app" {
		t.Fatalf("launch path = %q, want a randomized read only path", launch)
	}
	again, err := g.LaunchPath("/Applications/ok.app")
	if err != nil || again != launch {
		t.Fatalf("second launch path = %q/%v, want the stable path %q", again, err, launch)
	}
}

func TestAssessRejectsRevokedSignature(t *testing.T) {
	g := newGate()
	mustRegister(t, g, "/Applications/ok.app", validSpec("sha256:aa", "t1"))
	if decision := mustAssess(t, g, "/Applications/ok.app", 100); !decision.Allowed {
		t.Fatalf("baseline decision = %+v, want an allow", decision)
	}
	if err := g.Revoke("sign-dev"); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	mustRegister(t, g, "/Applications/other.app", validSpec("sha256:bb", "t2"))
	decision := mustAssess(t, g, "/Applications/other.app", 100)
	if decision.Allowed || decision.Reason != impl.ReasonRevoked {
		t.Fatalf("revoked decision = %+v, want a revocation denial", decision)
	}
	if stats := g.Stats(); stats.RevokedHits != 1 {
		t.Fatalf("revoked hits = %d, want 1", stats.RevokedHits)
	}
}

func TestReleaseConfirmationBoundToDigestAndOneShot(t *testing.T) {
	g := newGate()
	spec := validSpec("sha256:aa", "t1")
	spec.TicketID = ""
	spec.TicketDigest = ""
	mustRegister(t, g, "/Applications/denied.app", spec)
	decision := mustAssess(t, g, "/Applications/denied.app", 100)
	if decision.Allowed || decision.ReleaseToken == "" {
		t.Fatalf("denied decision = %+v, want a denial with a release token", decision)
	}
	if err := g.Release("/Applications/denied.app", "wrong-token", 101); !errors.Is(err, impl.ErrBadReleaseToken) {
		t.Fatalf("wrong token error = %v, want ErrBadReleaseToken", err)
	}
	if err := g.Release("/Applications/denied.app", decision.ReleaseToken, 101); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	allowed := mustAssess(t, g, "/Applications/denied.app", 102)
	if !allowed.Allowed || allowed.Reason != impl.ReasonUserReleased {
		t.Fatalf("decision after release = %+v, want a one shot release allow", allowed)
	}
	if allowed.Cached {
		t.Fatal("release allow was served from the assessment cache")
	}
	after := mustAssess(t, g, "/Applications/denied.app", 103)
	if after.Allowed {
		t.Fatalf("decision after the release was consumed = %+v, want a denial", after)
	}
	if stats := g.Stats(); stats.Releases != 1 {
		t.Fatalf("release count = %d, want 1", stats.Releases)
	}
}

func TestReleaseBudgetEnforced(t *testing.T) {
	g := newGateWith(impl.AssessmentConfig{MaxAttempts: 4, MaxReleases: 1, TicketTTL: 500, MaxArtifacts: 8})
	for i, path := range []string{"/Applications/a.app", "/Applications/b.app"} {
		spec := validSpec("sha256:aa"+string(rune('a'+i)), "t1")
		spec.TicketID = ""
		spec.TicketDigest = ""
		mustRegister(t, g, path, spec)
		decision := mustAssess(t, g, path, 100)
		if decision.ReleaseToken == "" {
			t.Fatalf("denied decision for %q has no release token", path)
		}
	}
	first, _ := g.AssessmentOf("/Applications/a.app")
	if err := g.Release("/Applications/a.app", first.ReleaseToken, 101); err != nil {
		t.Fatalf("first Release failed: %v", err)
	}
	second, _ := g.AssessmentOf("/Applications/b.app")
	if err := g.Release("/Applications/b.app", second.ReleaseToken, 101); !errors.Is(err, impl.ErrReleaseBudget) {
		t.Fatalf("second Release error = %v, want ErrReleaseBudget", err)
	}
}

func TestReplacingArtifactInvalidatesRelease(t *testing.T) {
	g := newGate()
	old := validSpec("sha256:aa", "t1")
	old.TicketID = ""
	old.TicketDigest = ""
	mustRegister(t, g, "/Applications/app.app", old)
	decision := mustAssess(t, g, "/Applications/app.app", 100)
	if err := g.Release("/Applications/app.app", decision.ReleaseToken, 101); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if allowed := mustAssess(t, g, "/Applications/app.app", 102); !allowed.Allowed {
		t.Fatalf("decision after release = %+v, want an allow", allowed)
	}
	replaced := validSpec("sha256:bb", "t2")
	replaced.TicketID = ""
	replaced.TicketDigest = ""
	if err := g.RegisterArtifact("/Applications/app.app", replaced); err != nil {
		t.Fatalf("replacement registration failed: %v", err)
	}
	after := mustAssess(t, g, "/Applications/app.app", 103)
	if after.Allowed {
		t.Fatalf("decision for the replacement = %+v, want a fresh denial", after)
	}
	if err := g.Release("/Applications/app.app", decision.ReleaseToken, 104); !errors.Is(err, impl.ErrBadReleaseToken) {
		t.Fatalf("stale release token error = %v, want ErrBadReleaseToken", err)
	}
}

func TestPropagateQuarantineAcrossCopy(t *testing.T) {
	g := newGate()
	mustRegister(t, g, "/Downloads/src.app", validSpec("sha256:aa", "t1"))
	plain := validSpec("sha256:bb", "t2")
	plain.SourceApp = ""
	mustRegister(t, g, "/Applications/copied.app", plain)
	if decision := mustAssess(t, g, "/Applications/copied.app", 100); decision.Reason != impl.ReasonNoQuarantine {
		t.Fatalf("copied decision before propagation = %+v, want a quarantine denial", decision)
	}
	if err := g.Propagate("/Downloads/src.app", "/Applications/copied.app"); err != nil {
		t.Fatalf("Propagate failed: %v", err)
	}
	attr, ok := g.QuarantineOf("/Applications/copied.app")
	if !ok || !attr.Propagated || attr.SourceApp != "Safari" || attr.DownloadedAt != 10 {
		t.Fatalf("propagated attribute = %+v/%v, want the source attribute marked propagated", attr, ok)
	}
	if decision := mustAssess(t, g, "/Applications/copied.app", 100); decision.Reason != impl.ReasonSignatureMissing && decision.Reason != impl.ReasonAllowed {
		t.Fatalf("copied decision after propagation = %+v, want the quarantine denial to be gone", decision)
	}
	dry := validSpec("sha256:cc", "t3")
	dry.SourceApp = ""
	mustRegister(t, g, "/Applications/dry.app", dry)
	if err := g.Propagate("/Applications/dry.app", "/Applications/copied.app"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("propagation from a clean artifact error = %v, want ErrInvalidRequest", err)
	}
}

func TestAttemptBudgetFailsClosed(t *testing.T) {
	g := newGateWith(impl.AssessmentConfig{MaxAttempts: 2, MaxReleases: 4, TicketTTL: 500, MaxArtifacts: 8})
	spec := validSpec("sha256:aa", "t1")
	spec.TicketID = ""
	spec.TicketDigest = ""
	mustRegister(t, g, "/Applications/a.app", spec)
	for i := 0; i < 2; i++ {
		if decision := mustAssess(t, g, "/Applications/a.app", 100); decision.Allowed {
			t.Fatalf("attempt %d decision = %+v, want a denial", i+1, decision)
		}
	}
	if _, err := g.Assess("/Applications/a.app", 100); !errors.Is(err, impl.ErrAttemptBudget) {
		t.Fatalf("assessment past the attempt budget error = %v, want ErrAttemptBudget", err)
	}
	if stats := g.Stats(); stats.BudgetRejections != 1 {
		t.Fatalf("budget rejections = %d, want 1", stats.BudgetRejections)
	}
}

func TestAssessmentCacheKeyedByDigestAndTicket(t *testing.T) {
	g := newGate()
	mustRegister(t, g, "/Applications/ok.app", validSpec("sha256:aa", "t1"))
	first := mustAssess(t, g, "/Applications/ok.app", 100)
	second := mustAssess(t, g, "/Applications/ok.app", 101)
	if first.Cached || !second.Cached {
		t.Fatalf("cache flags = %v/%v, want false then true", first.Cached, second.Cached)
	}
	if stats := g.Stats(); stats.CacheHits != 1 {
		t.Fatalf("cache hits = %d, want 1", stats.CacheHits)
	}
	otherTicket := validSpec("sha256:aa", "t2")
	if err := g.RegisterArtifact("/Applications/ok.app", otherTicket); err != nil {
		t.Fatalf("re-registration with a new ticket failed: %v", err)
	}
	third := mustAssess(t, g, "/Applications/ok.app", 102)
	if third.Cached {
		t.Fatalf("decision for a new ticket id = %+v, want a cache miss", third)
	}
	mustRegister(t, g, "/Applications/other.app", validSpec("sha256:bb", "t1"))
	fourth := mustAssess(t, g, "/Applications/other.app", 102)
	if fourth.Cached {
		t.Fatalf("decision for a new digest and path = %+v, want a cache miss", fourth)
	}
}

func TestSnapshotRestoreKeepsRecords(t *testing.T) {
	g := newGate()
	mustRegister(t, g, "/Applications/ok.app", validSpec("sha256:aa", "t1"))
	if decision := mustAssess(t, g, "/Applications/ok.app", 100); !decision.Allowed {
		t.Fatalf("baseline decision = %+v, want an allow", decision)
	}
	if _, err := g.Assess("/Applications/ok.app", 101); err != nil {
		t.Fatalf("second assessment failed: %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	target := newGate()
	if err := target.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if target.Stats() != g.Stats() {
		t.Fatalf("restored stats = %+v, want %+v", target.Stats(), g.Stats())
	}
	if decision := mustAssess(t, target, "/Applications/ok.app", 102); !decision.Cached {
		t.Fatalf("decision after restore = %+v, want the digest keyed cache to be preserved", decision)
	}
	mustRegister(t, target, "/Applications/ok.app", validSpec("sha256:bb", "t3"))
	replaced := mustAssess(t, target, "/Applications/ok.app", 103)
	if replaced.Cached {
		t.Fatalf("decision for a replaced digest after restore = %+v, want a cache miss", replaced)
	}
	if !replaced.Allowed || replaced.Digest != "sha256:bb" {
		t.Fatalf("replacement decision = %+v, want an allow for the new notarized digest", replaced)
	}
}

func TestRestoreRejectsMalformed(t *testing.T) {
	g := newGate()
	mustRegister(t, g, "/Applications/ok.app", validSpec("sha256:aa", "t1"))
	mustAssess(t, g, "/Applications/ok.app", 100)
	before := g.Stats()
	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore([]byte("not an assessment snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage restore error = %v, want ErrBadSnapshot", err)
	}
	if after := g.Stats(); after != before {
		t.Fatalf("stats after failed restores = %+v, want %+v", after, before)
	}
	if decision := mustAssess(t, g, "/Applications/ok.app", 102); !decision.Allowed {
		t.Fatalf("decision after failed restores = %+v, want the previous state intact", decision)
	}
}
