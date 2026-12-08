package task

import (
	"errors"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-vuln-09"
)

func baseGateConfig() impl.GateConfig {
	return impl.GateConfig{
		WindowSeconds:       60,
		TargetBaseline:      2,
		WeakRatioLimit:      0.3,
		WeakEnctypes:        []string{"rc4-hmac", "des-cbc-md5"},
		HighValueServices:   []string{"kadmin/admin"},
		MaxEntriesPerSource: 32,
		MaxTargetsPerSource: 8,
		MaxDecisions:        2,
		DecayPercent:        50,
		ReauthSeconds:       30,
	}
}

func newSpnGate(cfg impl.GateConfig) *impl.KerberosSpnRequestGate {
	return impl.NewKerberosSpnRequestGate(cfg)
}

func spnRequest(service, enctype string, at int64) impl.SpnRequest {
	return impl.SpnRequest{
		Principal:  "alice",
		Service:    service,
		Enctype:    enctype,
		SourceHost: "host-a",
		At:         at,
	}
}

func mustObserve(t *testing.T, g *impl.KerberosSpnRequestGate, req impl.SpnRequest) impl.SpnVerdict {
	t.Helper()
	g.SetNow(req.At)
	verdict, err := g.Observe(req)
	if err != nil {
		t.Fatalf("Observe(%+v) failed: %v", req, err)
	}
	return verdict
}

func mustProfile(t *testing.T, g *impl.KerberosSpnRequestGate, source, principal string) impl.SpnProfile {
	t.Helper()
	profile, ok := g.Profile(source, principal)
	if !ok {
		t.Fatalf("Profile(%q, %q) not found", source, principal)
	}
	return profile
}

func observeMany(t *testing.T, g *impl.KerberosSpnRequestGate, at int64, encType string, services ...string) {
	t.Helper()
	for _, service := range services {
		mustObserve(t, g, spnRequest(service, encType, at))
	}
}

func TestObserveValidation(t *testing.T) {
	g := newSpnGate(baseGateConfig())
	g.SetNow(1000)
	if _, err := g.Observe(impl.SpnRequest{Service: "svc", Enctype: "aes256-cts", SourceHost: "host-a", At: 990}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank principal error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.Observe(spnRequest("svc", "aes256-cts", 1200)); !errors.Is(err, impl.ErrFutureRequest) {
		t.Fatalf("future request error = %v, want ErrFutureRequest", err)
	}
	if _, err := g.Observe(spnRequest("svc", "aes256-cts", 900)); !errors.Is(err, impl.ErrStaleRequest) {
		t.Fatalf("stale request error = %v, want ErrStaleRequest", err)
	}
	if _, err := g.Observe(spnRequest("", "aes256-cts", 990)); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank service error = %v, want ErrInvalidRequest", err)
	}
}

func TestTargetBaselineBoundary(t *testing.T) {
	g := newSpnGate(baseGateConfig())
	g.SetNow(1000)
	observeMany(t, g, 1000, "aes256-cts", "svc-a", "svc-b")
	profile := mustProfile(t, g, "host-a", "alice")
	if profile.TargetCount != 2 || profile.Stage != "observe" {
		t.Fatalf("profile at the baseline = %+v, want two targets still under observation", profile)
	}
	observeMany(t, g, 1001, "aes256-cts", "svc-c")
	profile = mustProfile(t, g, "host-a", "alice")
	if profile.TargetCount != 3 || profile.Stage != "suspicious" {
		t.Fatalf("profile above the baseline = %+v, want three targets and a suspicious stage", profile)
	}
}

func TestRepeatedTargetIsDeduped(t *testing.T) {
	g := newSpnGate(baseGateConfig())
	g.SetNow(1000)
	mustObserve(t, g, spnRequest("svc-a", "aes256-cts", 1000))
	mustObserve(t, g, spnRequest("svc-a", "aes256-cts", 1001))
	profile := mustProfile(t, g, "host-a", "alice")
	if profile.Entries != 2 || profile.TargetCount != 1 {
		t.Fatalf("profile entries/targets = %d/%d, want 2/1", profile.Entries, profile.TargetCount)
	}
	if len(profile.Targets) != 1 || profile.Targets[0] != "svc-a" {
		t.Fatalf("targets = %v, want only svc-a", profile.Targets)
	}
	if stats := g.Stats(); stats.Deduped != 1 {
		t.Fatalf("deduped = %d, want 1", stats.Deduped)
	}
}

func TestBroadTargetsBecomeSuspicious(t *testing.T) {
	g := newSpnGate(baseGateConfig())
	g.SetNow(1000)
	observeMany(t, g, 1000, "aes256-cts", "svc-a", "svc-b", "svc-c")
	profile := mustProfile(t, g, "host-a", "alice")
	if profile.Stage != "suspicious" || profile.Enforced {
		t.Fatalf("stage/enforced = %q/%v, want suspicious and not enforced", profile.Stage, profile.Enforced)
	}
	if profile.TargetCount != 3 || profile.Decisions != 0 {
		t.Fatalf("targets/decisions = %d/%d, want 3/0", profile.TargetCount, profile.Decisions)
	}
}

func TestStrongOnlyEnumerationStaysBelowTrusted(t *testing.T) {
	cfg := baseGateConfig()
	cfg.TargetBaseline = 1
	g := newSpnGate(cfg)
	g.SetNow(1000)
	observeMany(t, g, 1000, "aes256-cts", "svc-a", "svc-b", "svc-c", "svc-d", "svc-e", "svc-f")
	profile := mustProfile(t, g, "host-a", "alice")
	if profile.TargetCount != 6 || profile.WeakCount != 0 {
		t.Fatalf("targets/weak = %d/%d, want 6/0", profile.TargetCount, profile.WeakCount)
	}
	if profile.Stage != "suspicious" {
		t.Fatalf("stage = %q, want suspicious when every request uses strong encryption", profile.Stage)
	}
	if profile.Enforced || profile.Decisions != 0 {
		t.Fatalf("enforced/decisions = %v/%d, want false/0", profile.Enforced, profile.Decisions)
	}
}

func TestWeakRatioMovesProfileToTrusted(t *testing.T) {
	cfg := baseGateConfig()
	cfg.TargetBaseline = 1
	g := newSpnGate(cfg)
	g.SetNow(1000)
	observeMany(t, g, 1000, "aes256-cts", "svc-a", "svc-b")
	observeMany(t, g, 1001, "rc4-hmac", "svc-c", "svc-d")
	profile := mustProfile(t, g, "host-a", "alice")
	if profile.Entries != 4 || profile.WeakCount != 2 {
		t.Fatalf("entries/weak = %d/%d, want 4/2", profile.Entries, profile.WeakCount)
	}
	if profile.Stage != "trusted" || profile.Decisions != 0 {
		t.Fatalf("stage/decisions = %q/%d, want trusted and no decision without a high value target", profile.Stage, profile.Decisions)
	}
}

func TestHighValueTargetCompletesAbuseDecision(t *testing.T) {
	g := newSpnGate(baseGateConfig())
	g.SetNow(1000)
	observeMany(t, g, 1000, "aes256-cts", "kadmin/admin")
	observeMany(t, g, 1001, "rc4-hmac", "svc-b", "svc-c")
	observeMany(t, g, 1002, "aes256-cts", "svc-d")
	profile := mustProfile(t, g, "host-a", "alice")
	if profile.Stage != "abuse" || !profile.Enforced {
		t.Fatalf("stage/enforced = %q/%v, want abuse and enforced", profile.Stage, profile.Enforced)
	}
	if profile.Decisions != 1 || !profile.HighValueHit {
		t.Fatalf("decisions/highValue = %d/%v, want 1/true", profile.Decisions, profile.HighValueHit)
	}
}

func TestPostAbuseStrongRequestAllowed(t *testing.T) {
	g := newSpnGate(baseGateConfig())
	g.SetNow(1000)
	observeMany(t, g, 1000, "aes256-cts", "kadmin/admin")
	observeMany(t, g, 1001, "rc4-hmac", "svc-b", "svc-c")
	observeMany(t, g, 1002, "aes256-cts", "svc-d")
	verdict := mustObserve(t, g, spnRequest("svc-z", "aes256-cts", 1003))
	if !verdict.Allowed || !verdict.Enforced {
		t.Fatalf("strong request after abuse = %+v, want allowed and enforced", verdict)
	}
	if verdict.RequiresReauth {
		t.Fatalf("normal service marked as requiring reauth: %+v", verdict)
	}
	profile := mustProfile(t, g, "host-a", "alice")
	if profile.Stage != "abuse" || profile.Decisions != 1 {
		t.Fatalf("stage/decisions = %q/%d, want abuse/1", profile.Stage, profile.Decisions)
	}
}

func TestHighValueNeedsReauthAfterAbuse(t *testing.T) {
	g := newSpnGate(baseGateConfig())
	g.SetNow(1000)
	observeMany(t, g, 1000, "aes256-cts", "kadmin/admin")
	observeMany(t, g, 1001, "rc4-hmac", "svc-b", "svc-c")
	observeMany(t, g, 1002, "aes256-cts", "svc-d")
	denied := mustObserve(t, g, spnRequest("kadmin/admin", "aes256-cts", 1003))
	if denied.Allowed || denied.Reason != "reauth-required" {
		t.Fatalf("high value request without reauth = %+v, want denied for reauth", denied)
	}
	if stats := g.Stats(); stats.Rejected != 1 {
		t.Fatalf("rejected = %d, want 1", stats.Rejected)
	}
	if err := g.CompleteReauth("host-a", "alice", 1003); err != nil {
		t.Fatalf("CompleteReauth failed: %v", err)
	}
	allowed := mustObserve(t, g, spnRequest("kadmin/admin", "aes256-cts", 1004))
	if !allowed.Allowed || !allowed.RequiresReauth || !allowed.Enforced {
		t.Fatalf("high value request with reauth = %+v, want allowed after reauth", allowed)
	}
	g.SetNow(1034)
	expired := mustObserve(t, g, spnRequest("kadmin/admin", "aes256-cts", 1034))
	if expired.Allowed || expired.Reason != "reauth-required" {
		t.Fatalf("high value request after reauth expiry = %+v, want denied again", expired)
	}
}

func TestWindowDecayRecomputesProfile(t *testing.T) {
	g := newSpnGate(baseGateConfig())
	g.SetNow(1000)
	observeMany(t, g, 1000, "aes256-cts", "kadmin/admin")
	observeMany(t, g, 1001, "rc4-hmac", "svc-b", "svc-c")
	observeMany(t, g, 1002, "aes256-cts", "svc-d")
	g.SetNow(1100)
	profile := mustProfile(t, g, "host-a", "alice")
	if profile.Entries != 0 || profile.TargetCount != 0 || len(profile.Targets) != 0 {
		t.Fatalf("profile after decay = %+v, want an empty window", profile)
	}
	if profile.Stage != "observe" || profile.Enforced {
		t.Fatalf("stage/enforced after decay = %q/%v, want observe and not enforced", profile.Stage, profile.Enforced)
	}
	if profile.Decisions != 1 {
		t.Fatalf("decisions after decay = %d, want the historical count preserved", profile.Decisions)
	}
}

func TestEntryBudgetEvictsOldest(t *testing.T) {
	cfg := baseGateConfig()
	cfg.MaxEntriesPerSource = 2
	g := newSpnGate(cfg)
	g.SetNow(1000)
	observeMany(t, g, 1000, "aes256-cts", "svc-a")
	observeMany(t, g, 1001, "aes256-cts", "svc-b")
	observeMany(t, g, 1002, "aes256-cts", "svc-c")
	profile := mustProfile(t, g, "host-a", "alice")
	if profile.Entries != 2 || profile.TargetCount != 2 {
		t.Fatalf("entries/targets = %d/%d, want 2/2", profile.Entries, profile.TargetCount)
	}
	if stats := g.Stats(); stats.Evicted != 1 {
		t.Fatalf("evicted = %d, want 1", stats.Evicted)
	}
	for _, target := range profile.Targets {
		if target == "svc-a" {
			t.Fatalf("targets = %v, want the oldest entry evicted", profile.Targets)
		}
	}
}

func TestTargetBudgetRejectsNewTarget(t *testing.T) {
	cfg := baseGateConfig()
	cfg.TargetBaseline = 1
	cfg.MaxTargetsPerSource = 2
	g := newSpnGate(cfg)
	g.SetNow(1000)
	observeMany(t, g, 1000, "aes256-cts", "svc-a", "svc-b")
	verdict := mustObserve(t, g, spnRequest("svc-c", "aes256-cts", 1001))
	if verdict.Allowed || verdict.Reason != "target-budget" {
		t.Fatalf("third target verdict = %+v, want rejected by target budget", verdict)
	}
	profile := mustProfile(t, g, "host-a", "alice")
	if profile.TargetCount != 2 || profile.Entries != 2 {
		t.Fatalf("targets/entries = %d/%d, want 2/2", profile.TargetCount, profile.Entries)
	}
	if stats := g.Stats(); stats.Rejected != 1 {
		t.Fatalf("rejected = %d, want 1", stats.Rejected)
	}
}

func TestConcurrentSameTargetCountedOnce(t *testing.T) {
	g := newSpnGate(baseGateConfig())
	g.SetNow(1000)
	const workers = 16
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			_, errs[slot] = g.Observe(spnRequest("svc-a", "aes256-cts", 1000))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("worker %d failed: %v", i, err)
		}
	}
	profile := mustProfile(t, g, "host-a", "alice")
	if profile.TargetCount != 1 || profile.Entries != workers {
		t.Fatalf("targets/entries = %d/%d, want 1/%d", profile.TargetCount, profile.Entries, workers)
	}
	if stats := g.Stats(); stats.Deduped != workers-1 {
		t.Fatalf("deduped = %d, want %d", stats.Deduped, workers-1)
	}
}

func TestSnapshotRestoreKeepsProfileAndWindow(t *testing.T) {
	g := newSpnGate(baseGateConfig())
	g.SetNow(1000)
	observeMany(t, g, 1000, "aes256-cts", "kadmin/admin")
	observeMany(t, g, 1001, "rc4-hmac", "svc-b", "svc-c")
	observeMany(t, g, 1002, "aes256-cts", "svc-d")
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newSpnGate(baseGateConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if !reflect.DeepEqual(g.Profiles(), restored.Profiles()) {
		t.Fatalf("profiles after restore =\n%+v\nwant\n%+v", restored.Profiles(), g.Profiles())
	}
	if g.Stats() != restored.Stats() {
		t.Fatalf("stats after restore = %+v, want %+v", restored.Stats(), g.Stats())
	}
	restored.SetNow(1004)
	mustObserve(t, restored, spnRequest("svc-e", "aes256-cts", 1004))
	profile := mustProfile(t, restored, "host-a", "alice")
	if profile.Entries != 5 || profile.Decisions != 1 {
		t.Fatalf("restored profile entries/decisions = %d/%d, want 5/1", profile.Entries, profile.Decisions)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	g := newSpnGate(baseGateConfig())
	g.SetNow(1000)
	observeMany(t, g, 1000, "aes256-cts", "svc-a", "svc-b")
	before := g.Profiles()
	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage restore error = %v, want ErrBadSnapshot", err)
	}
	if !reflect.DeepEqual(before, g.Profiles()) {
		t.Fatal("profiles changed after a rejected restore")
	}
	mustObserve(t, g, spnRequest("svc-c", "aes256-cts", 1001))
	profile := mustProfile(t, g, "host-a", "alice")
	if profile.Entries != 3 || profile.TargetCount != 3 {
		t.Fatalf("profile after rejected restore = %+v, want the gate to keep working", profile)
	}
}
