// Command replay reproduces the root/version/digest/issuer-revocation
// scenario from the task brief as a real end-to-end run against the
// implementation, emitting a level-by-level JSONL trace and a JSON report.
// It exits non-zero if any reconstructed invariant fails.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	impl "gsb/batch67-go-safety-auth-13"
)

var (
	base       = time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)
	rootKey    = []byte("root-signing-key")
	nationalK  = []byte("national-signing-key")
	subKey     = []byte("sub-national-signing-key")
	artifacts  = "artifacts"
	tracePath  = filepath.Join("artifacts", "my-replay-trace.jsonl")
	reportPath = filepath.Join("artifacts", "my-replay-report.json")
)

type traceStep struct {
	Seq           int    `json:"seq"`
	At            string `json:"at"`
	Stage         string `json:"stage"`
	BoundaryLevel int    `json:"boundary_level,omitempty"`
	Action        string `json:"action"`
	RootVersion   int    `json:"root_version,omitempty"`
	ListVersion   int    `json:"list_version,omitempty"`
	RootDigest    string `json:"root_digest,omitempty"`
	ListDigest    string `json:"list_digest,omitempty"`
	IssuerStatus  string `json:"issuer_status,omitempty"`
	ServiceID     string `json:"service_id,omitempty"`
	LookupOK      *bool  `json:"lookup_ok,omitempty"`
	Detail        string `json:"detail,omitempty"`
	Error         string `json:"error,omitempty"`
	ExpectError   string `json:"expect_error,omitempty"`
	CheckPassed   bool   `json:"check_passed"`
}

type report struct {
	GeneratedAt string   `json:"generated_at"`
	Scenario    string   `json:"scenario"`
	Steps       int      `json:"steps"`
	Checks      int      `json:"checks"`
	Failures    []string `json:"failures"`
	Pass        bool     `json:"pass"`
	Boundary    string   `json:"failure_boundary"`
	TraceFile   string   `json:"trace_file"`
}

type tracer struct {
	steps    []traceStep
	seq      int
	failures []string
	checks   int
}

func (t *tracer) log(step traceStep) {
	t.seq++
	step.Seq = t.seq
	step.At = time.Now().UTC().Format(time.RFC3339Nano)
	t.steps = append(t.steps, step)
	line, _ := json.Marshal(step)
	fmt.Println(string(line))
}

func (t *tracer) check(name string, cond bool, detail string) bool {
	t.checks++
	if !cond {
		t.failures = append(t.failures, name+": "+detail)
		fmt.Printf("CHECK FAIL %s: %s\n", name, detail)
	} else {
		fmt.Printf("CHECK OK   %s\n", name)
	}
	return cond
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "replay harness fatal:", err)
		os.Exit(2)
	}
}

func run() error {
	if err := os.MkdirAll(artifacts, 0o755); err != nil {
		return err
	}
	tr := &tracer{}

	// ---------- Scenario A: the exact 13-stage evidence from the golden run ----------
	h := impl.NewTrustedListHierarchy(impl.ListConfig{
		MaxDepth:          2,
		MaxEntriesPerList: 100,
		MaxListBytes:      1 << 20,
		CacheTTL:          time.Hour,
	}, "root-issuer", rootKey)
	h.SetNow(base)

	rootV1 := impl.TrustedList{
		ListID: "root-1", Issuer: "root-issuer", Version: 1, Level: 0,
		Location: "mem://root-1", IssuedAt: base.Add(-2 * time.Hour),
		Entries: []impl.ServiceEntry{{
			ServiceID: "national-issuer", ServiceType: impl.EntryTypeIssuer,
			Status: impl.EntryStatusGranted, EffectiveAt: base.Add(-time.Hour), Key: nationalK,
		}},
	}
	rootBody1 := impl.MarshalList(rootV1)
	rootD1 := impl.DigestList(rootBody1)
	rootAccepted, err := h.RegisterRoot(rootBody1, impl.SignList(rootKey, rootBody1))
	tr.log(traceStep{Stage: "root-accept", BoundaryLevel: 0, Action: "RegisterRoot root v1",
		RootVersion: 1, RootDigest: rootD1, IssuerStatus: impl.EntryStatusGranted,
		CheckPassed: tr.check("root-v1-accepted", err == nil, errString(err))})
	if err != nil {
		return tr.finish("scenario-A aborted at root accept")
	}
	tr.check("root-v1-digest", rootAccepted.Digest == rootD1, rootAccepted.Digest)

	natV1 := impl.TrustedList{
		ListID: "national-1", Issuer: "national-issuer", Version: 1, Level: 1,
		Location: "mem://national-1", IssuedAt: base.Add(-time.Hour),
		Entries: []impl.ServiceEntry{
			service("service-level", impl.EntryStatusGranted, base.Add(-time.Hour)),
			service("service-revoked", impl.EntryStatusRevoked, base.Add(-2*time.Hour)),
			service("service-expired", impl.EntryStatusExpired, base.Add(-2*time.Hour)),
			service("service-future", impl.EntryStatusGranted, base.Add(time.Hour)),
		},
	}
	natBody1 := impl.MarshalList(natV1)
	natD1 := impl.DigestList(natBody1)
	_, err = h.Resolve(impl.ListPointer{ListID: natV1.ListID, Location: natV1.Location, Digest: natD1},
		natBody1, impl.SignList(nationalK, natBody1))
	tr.log(traceStep{Stage: "level1-accept", BoundaryLevel: 1, Action: "Resolve national v1 with mixed states",
		RootVersion: 1, ListVersion: 1, RootDigest: rootD1, ListDigest: natD1,
		IssuerStatus: impl.EntryStatusGranted, CheckPassed: tr.check("national-v1-accepted", err == nil, errString(err))})
	if err != nil {
		return tr.finish("scenario-A aborted at national v1")
	}

	query := func(seqStage, id string, want bool, detail string) {
		got, ok := h.LookupService(id)
		visible := ok && got.Status == impl.EntryStatusGranted
		pass := visible == want
		tr.log(traceStep{Stage: "query", BoundaryLevel: 1, Action: "LookupService", ServiceID: id,
			LookupOK: &ok, Detail: detail, CheckPassed: tr.check("query "+id, pass,
				fmt.Sprintf("want visible=%v got ok=%v status=%q", want, ok, got.Status))})
	}
	query("q1", "service-level", true, "status=granted")
	query("q2", "service-revoked", false, "status=revoked")
	query("q3", "service-expired", false, "status=expired")
	query("q4", "service-future", false, "not yet effective")
	query("q5", "missing", false, "unknown id")

	natV2 := impl.TrustedList{
		ListID: "national-1", Issuer: "national-issuer", Version: 2, Level: 1,
		Location: "mem://national-1", IssuedAt: base.Add(-30 * time.Minute),
		Entries: []impl.ServiceEntry{
			service("service-level", impl.EntryStatusGranted, base.Add(-30*time.Minute)),
			service("service-new", impl.EntryStatusGranted, base.Add(-30*time.Minute)),
		},
	}
	natBody2 := impl.MarshalList(natV2)
	natD2 := impl.DigestList(natBody2)
	_, err = h.Resolve(impl.ListPointer{ListID: natV2.ListID, Location: natV2.Location, Digest: natD2},
		natBody2, impl.SignList(nationalK, natBody2))
	tr.log(traceStep{Stage: "level1-upgrade", BoundaryLevel: 1, Action: "Resolve national v2 newest summary",
		RootVersion: 1, ListVersion: 2, RootDigest: rootD1, ListDigest: natD2,
		IssuerStatus: impl.EntryStatusGranted, CheckPassed: tr.check("national-v2-accepted", err == nil, errString(err))})

	// Older v1 carrying a DIFFERENT body/digest (extra decoy entry) must be
	// rejected by the strict version watermark and must not overwrite v2.
	oldRollback := natV1
	oldRollback.Entries = append(append([]impl.ServiceEntry{}, natV1.Entries...),
		service("service-rollback-decoy", impl.EntryStatusGranted, base.Add(-time.Minute)))
	oldBody := impl.MarshalList(oldRollback)
	oldDigest := impl.DigestList(oldBody)
	_, err = h.Resolve(impl.ListPointer{ListID: oldRollback.ListID, Location: oldRollback.Location, Digest: oldDigest},
		oldBody, impl.SignList(nationalK, oldBody))
	rollbackOK := errors.Is(err, impl.ErrVersionRollback)
	tr.log(traceStep{Stage: "version-replay", BoundaryLevel: 1, Action: "older v1 with different digest",
		RootVersion: 1, ListVersion: 2, RootDigest: rootD1, ListDigest: natD2,
		IssuerStatus: impl.EntryStatusGranted, Error: errString(err), ExpectError: impl.ErrVersionRollback.Error(),
		CheckPassed: tr.check("old-v1-different-digest -> ErrVersionRollback", rollbackOK, errString(err))})
	_, decoyVisible := h.LookupService("service-rollback-decoy")
	tr.check("rollback-decoy-not-visible", !decoyVisible, fmt.Sprintf("visible=%v", decoyVisible))
	storedNat, _ := h.List("national-1")
	tr.check("watermark-stays-v2", storedNat.Version == 2, fmt.Sprintf("stored version=%d", storedNat.Version))

	// Variant: old v1 body but a pointer reusing the current v2 digest. With
	// the watermark checked first it still reports rollback, never digest
	// mismatch or silent overwrite.
	_, err = h.Resolve(impl.ListPointer{ListID: "national-1", Location: "mem://national-1", Digest: natD2},
		natBody1, impl.SignList(nationalK, natBody1))
	tr.check("old-v1-reused-current-digest -> ErrVersionRollback", errors.Is(err, impl.ErrVersionRollback), errString(err))

	// Root v2 upgrades and revokes the national issuer.
	rootV2 := rootV1
	rootV2.Version = 2
	rootV2.Entries = []impl.ServiceEntry{{
		ServiceID: "national-issuer", ServiceType: impl.EntryTypeIssuer,
		Status: impl.EntryStatusRevoked, EffectiveAt: base.Add(-time.Minute), Key: nationalK,
	}}
	rootBody2 := impl.MarshalList(rootV2)
	rootD2 := impl.DigestList(rootBody2)
	_, err = h.RegisterRoot(rootBody2, impl.SignList(rootKey, rootBody2))
	tr.log(traceStep{Stage: "root-upgrade-revocation", BoundaryLevel: 0, Action: "RegisterRoot root v2 revokes national issuer",
		RootVersion: 2, ListVersion: 2, RootDigest: rootD2, ListDigest: natD2,
		IssuerStatus: impl.EntryStatusRevoked, CheckPassed: tr.check("root-v2-accepted", err == nil, errString(err))})

	query("q6", "service-level", false, "chain replay: root v2 revoked national-issuer")
	query("q7", "service-new", false, "chain replay: national subtree untrusted")
	query("q8", "service-revoked", false, "already bad entry")

	natV3 := natV2
	natV3.Version = 3
	natV3.Entries = []impl.ServiceEntry{service("service-new", impl.EntryStatusGranted, base.Add(-time.Minute))}
	natBody3 := impl.MarshalList(natV3)
	natD3 := impl.DigestList(natBody3)
	_, err = h.Resolve(impl.ListPointer{ListID: natV3.ListID, Location: natV3.Location, Digest: natD3},
		natBody3, impl.SignList(nationalK, natBody3))
	chainDenyOK := errors.Is(err, impl.ErrIssuerUnauthorized)
	tr.log(traceStep{Stage: "chain-replay-deny", BoundaryLevel: 1, Action: "Resolve national v3 under revoked issuer",
		RootVersion: 2, ListVersion: 2, RootDigest: rootD2, ListDigest: natD2,
		IssuerStatus: impl.EntryStatusRevoked, Error: errString(err),
		ExpectError: impl.ErrIssuerUnauthorized.Error(),
		Detail:      "failure boundary: root level 0 issuer authorization -> national level 1",
		CheckPassed: tr.check("national-v3-under-revoked -> ErrIssuerUnauthorized", chainDenyOK, errString(err))})

	// ---------- Scenario B: three-level chain, localize the first dead boundary ----------
	boundary := runBoundaryLocalization(tr)

	report := buildReport(tr)
	report.Boundary = boundary
	writeTrace(tr)
	if data, err := json.MarshalIndent(report, "", "  "); err == nil {
		_ = os.WriteFile(reportPath, data, 0o644)
	}
	fmt.Printf("\nREPLAY %s: checks=%d failures=%d boundary=%s\n",
		map[bool]string{true: "PASS", false: "FAIL"}[report.Pass], tr.checks, len(tr.failures), boundary)
	if !report.Pass {
		return fmt.Errorf("replay checks failed: %v", tr.failures)
	}
	return nil
}

// runBoundaryLocalization builds root->national->sub and revokes one link at
// a time, using only observable API outcomes to locate where trust dies.
func runBoundaryLocalization(tr *tracer) string {
	h := impl.NewTrustedListHierarchy(impl.ListConfig{
		MaxDepth: 3, MaxEntriesPerList: 100, MaxListBytes: 1 << 20, CacheTTL: time.Hour,
	}, "root-issuer", rootKey)
	h.SetNow(base)

	root := impl.TrustedList{ListID: "root-1", Issuer: "root-issuer", Version: 1, Level: 0,
		Location: "mem://root-1", IssuedAt: base.Add(-2 * time.Hour),
		Entries: []impl.ServiceEntry{issuer("national-issuer", nationalK)}}
	rb := impl.MarshalList(root)
	if _, err := h.RegisterRoot(rb, impl.SignList(rootKey, rb)); err != nil {
		tr.check("B root", false, errString(err))
		return "setup failed"
	}

	national := impl.TrustedList{ListID: "national-1", Issuer: "national-issuer", Version: 1, Level: 1,
		Location: "mem://national-1", IssuedAt: base.Add(-time.Hour),
		Entries: []impl.ServiceEntry{
			issuer("sub-issuer", subKey),
			service("service-national", impl.EntryStatusGranted, base.Add(-time.Hour)),
		}}
	nb := impl.MarshalList(national)
	if _, err := h.Resolve(ptr(national, nb), nb, impl.SignList(nationalK, nb)); err != nil {
		tr.check("B national", false, errString(err))
		return "setup failed"
	}

	sub := impl.TrustedList{ListID: "sub-1", Issuer: "sub-issuer", Version: 1, Level: 2,
		Location: "mem://sub-1", IssuedAt: base.Add(-time.Hour),
		Entries: []impl.ServiceEntry{service("service-sub", impl.EntryStatusGranted, base.Add(-time.Hour))}}
	sb := impl.MarshalList(sub)
	if _, err := h.Resolve(ptr(sub, sb), sb, impl.SignList(subKey, sb)); err != nil {
		tr.check("B sub", false, errString(err))
		return "setup failed"
	}
	_, okNat := h.LookupService("service-national")
	_, okSub := h.LookupService("service-sub")
	tr.check("B baseline national+sub visible", okNat && okSub, fmt.Sprintf("nat=%v sub=%v", okNat, okSub))

	// Revoke the level-1 -> level-2 link (sub-issuer) via a new national version.
	natV2 := national
	natV2.Version = 2
	natV2.Entries = []impl.ServiceEntry{
		{ServiceID: "sub-issuer", ServiceType: impl.EntryTypeIssuer, Status: impl.EntryStatusRevoked, EffectiveAt: base.Add(-time.Minute), Key: subKey},
		service("service-national", impl.EntryStatusGranted, base.Add(-30*time.Minute)),
	}
	nb2 := impl.MarshalList(natV2)
	if _, err := h.Resolve(ptr(natV2, nb2), nb2, impl.SignList(nationalK, nb2)); err != nil {
		tr.check("B national-v2 revoke sub", false, errString(err))
	}
	_, okSubAfterLink1 := h.LookupService("service-sub")
	_, okNatAfterLink1 := h.LookupService("service-national")
	tr.check("B after sub-issuer revocation: sub denied", !okSubAfterLink1, "service-sub still visible")
	tr.check("B after sub-issuer revocation: national still served", okNatAfterLink1, "service-national unexpectedly denied")

	subV2 := sub
	subV2.Version = 2
	sb2 := impl.MarshalList(subV2)
	_, err := h.Resolve(ptr(subV2, sb2), sb2, impl.SignList(subKey, sb2))
	link1Boundary := errors.Is(err, impl.ErrIssuerUnauthorized)
	tr.log(traceStep{Stage: "boundary-localize-link-1", BoundaryLevel: 2,
		Action: "Resolve sub v2 after sub-issuer revoked", Error: errString(err),
		Detail:      "failure boundary: national level 1 issuer authorization -> sub level 2",
		CheckPassed: tr.check("B resolve sub v2 blocked at level1->2", link1Boundary, errString(err))})

	// Now revoke the top link root -> national.
	rootV2 := root
	rootV2.Version = 2
	rootV2.Entries = []impl.ServiceEntry{{
		ServiceID: "national-issuer", ServiceType: impl.EntryTypeIssuer, Status: impl.EntryStatusRevoked,
		EffectiveAt: base.Add(-time.Minute), Key: nationalK,
	}}
	rb2 := impl.MarshalList(rootV2)
	if _, err := h.RegisterRoot(rb2, impl.SignList(rootKey, rb2)); err != nil {
		tr.check("B root-v2 revoke national", false, errString(err))
	}
	_, okNatTop := h.LookupService("service-national")
	_, okSubTop := h.LookupService("service-sub")
	tr.check("B after national revocation: national denied", !okNatTop, "service-national still visible")
	tr.check("B after national revocation: sub denied via chain", !okSubTop, "service-sub still visible through dead top chain")

	natV3 := national
	natV3.Version = 3
	nb3 := impl.MarshalList(natV3)
	_, err = h.Resolve(ptr(natV3, nb3), nb3, impl.SignList(nationalK, nb3))
	topBoundary := errors.Is(err, impl.ErrIssuerUnauthorized)
	tr.log(traceStep{Stage: "boundary-localize-top", BoundaryLevel: 1,
		Action: "Resolve national v3 after national-issuer revoked", Error: errString(err),
		Detail:      "failure boundary: root level 0 issuer authorization -> national level 1",
		CheckPassed: tr.check("B resolve national v3 blocked at root->level1", topBoundary, errString(err))})

	subV3 := sub
	subV3.Version = 3
	sb3 := impl.MarshalList(subV3)
	_, err = h.Resolve(ptr(subV3, sb3), sb3, impl.SignList(subKey, sb3))
	deepBlocked := errors.Is(err, impl.ErrIssuerUnauthorized)
	tr.check("B resolve sub v3 blocked by full chain replay", deepBlocked, errString(err))

	if link1Boundary && topBoundary && !okSubAfterLink1 && !okNatTop && !okSubTop {
		return "top boundary root(0)->national(1); deeper link national(1)->sub(2) independently observable"
	}
	return "boundary localization incomplete"
}

func service(id, status string, effective time.Time) impl.ServiceEntry {
	return impl.ServiceEntry{ServiceID: id, ServiceType: impl.EntryTypeService, Status: status, EffectiveAt: effective}
}

func issuer(id string, key []byte) impl.ServiceEntry {
	return impl.ServiceEntry{ServiceID: id, ServiceType: impl.EntryTypeIssuer, Status: impl.EntryStatusGranted, EffectiveAt: base.Add(-time.Hour), Key: key}
}

func ptr(list impl.TrustedList, body []byte) impl.ListPointer {
	return impl.ListPointer{ListID: list.ListID, Location: list.Location, Digest: impl.DigestList(body)}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func buildReport(tr *tracer) report {
	return report{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339Nano),
		Scenario:    "root-version-issuer-digest-replay",
		Steps:       len(tr.steps),
		Checks:      tr.checks,
		Failures:    append([]string(nil), tr.failures...),
		Pass:        len(tr.failures) == 0,
		TraceFile:   tracePath,
	}
}

func writeTrace(tr *tracer) {
	f, err := os.Create(tracePath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "write trace:", err)
		return
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	for _, step := range tr.steps {
		_ = enc.Encode(step)
	}
}

func (tr *tracer) finish(note string) error {
	writeTrace(tr)
	rep := buildReport(tr)
	if data, err := json.MarshalIndent(rep, "", "  "); err == nil {
		_ = os.WriteFile(reportPath, data, 0o644)
	}
	return fmt.Errorf("%s; failures=%v", note, tr.failures)
}
