package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-declassification-release"
)

func testDeclassConfig() impl.ReleaseConfig {
	return impl.ReleaseConfig{
		MaxLevels:   4,
		ApprovalTTL: 8,
		MaxDocs:     8,
		SweepBudget: 4,
	}
}

func newDeclassGate(t *testing.T, cfg impl.ReleaseConfig) *impl.ReleaseGate {
	t.Helper()
	return impl.NewReleaseGate(cfg)
}

func classifyDoc(t *testing.T, gate *impl.ReleaseGate, docID string, level int) impl.Document {
	t.Helper()
	document, err := gate.Classify(docID, level)
	if err != nil {
		t.Fatalf("Classify(%s, %d): %v", docID, level, err)
	}
	return document
}

func approveDoc(t *testing.T, gate *impl.ReleaseGate, docID string, level int) impl.Approval {
	t.Helper()
	approval, err := gate.Approve(docID, level)
	if err != nil {
		t.Fatalf("Approve(%s, %d): %v", docID, level, err)
	}
	return approval
}

func releaseDoc(t *testing.T, gate *impl.ReleaseGate, docID string) impl.ReleaseReport {
	t.Helper()
	report, err := gate.Release(docID)
	if err != nil {
		t.Fatalf("Release(%s): %v", docID, err)
	}
	return report
}

func TestNewReleaseGateStartsEmpty(t *testing.T) {
	cfg := testDeclassConfig()
	gate := newDeclassGate(t, cfg)
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh gate", got)
	}
	if got := gate.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh gate", got)
	}
	if got := gate.Round(); got != 0 {
		t.Fatalf("Round() = %d, want 0 for a fresh gate", got)
	}
	if got := gate.DocCount(); got != 0 {
		t.Fatalf("DocCount() = %d, want no documents", got)
	}
	if got := gate.ApprovalCount(); got != 0 {
		t.Fatalf("ApprovalCount() = %d, want no approvals", got)
	}
	if got := gate.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want 0", got)
	}
	if _, ok := gate.Doc("doc-1"); ok {
		t.Fatal("Doc reported a document that was never classified")
	}
	if got := gate.Docs(); len(got) != 0 {
		t.Fatalf("Docs() = %+v, want none", got)
	}
	if got := gate.ApprovalView("doc-1"); len(got) != 0 {
		t.Fatalf("ApprovalView(doc-1) = %+v, want none", got)
	}
	if got := gate.ApprovalsAtLevel("doc-1", 2); len(got) != 0 {
		t.Fatalf("ApprovalsAtLevel(doc-1, 2) = %+v, want none", got)
	}
	if got := gate.Approvals("doc-1"); len(got) != 0 {
		t.Fatalf("Approvals(doc-1) = %+v, want none", got)
	}
	if got := gate.Ledger(); len(got) != 0 {
		t.Fatalf("Ledger() = %+v, want none", got)
	}
	stats := gate.Stats()
	if stats.Docs != 0 || stats.Approvals != 0 || stats.Active != 0 || stats.Releases != 0 || stats.Round != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want a fresh gate", stats)
	}
	audit, err := gate.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Docs != 0 || audit.Approvals != 0 || audit.Active != 0 || audit.Releases != 0 || audit.Stale != 0 || audit.Mismatched != 0 {
		t.Fatalf("Audit() = %+v, want an empty gate", audit)
	}
	document := classifyDoc(t, gate, "doc-1", 2)
	if document.DocID != "doc-1" || document.Level != 2 || document.Revision != 1 || document.Generation != 2 {
		t.Fatalf("Classify = %+v, want doc-1 at level 2, revision 1 and generation 2", document)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
	if got := gate.Round(); got != 1 {
		t.Fatalf("Round() = %d, want 1", got)
	}
	approval := approveDoc(t, gate, "doc-1", 2)
	if approval.DocID != "doc-1" || approval.Level != 2 || approval.State != impl.ApprovalActive || approval.Round != 2 || approval.Revision != 2 {
		t.Fatalf("Approve = %+v, want an active level 2 approval at round 2", approval)
	}
	if got := gate.ApprovalCount(); got != 1 {
		t.Fatalf("ApprovalCount() = %d, want 1", got)
	}
	if got := gate.ApprovalView("doc-1"); len(got) != 1 || got[0].ApprovalID != approval.ApprovalID {
		t.Fatalf("ApprovalView(doc-1) = %+v, want the active approval", got)
	}
	if got := gate.ApprovalsAtLevel("doc-1", 2); len(got) != 1 {
		t.Fatalf("ApprovalsAtLevel(doc-1, 2) = %+v, want one approval", got)
	}
	stats = gate.Stats()
	if stats.Docs != 1 || stats.Approvals != 1 || stats.Active != 1 || stats.Classifications != 1 || stats.Grants != 1 || stats.Round != 2 {
		t.Fatalf("Stats() = %+v, want one document and one active approval", stats)
	}
}

func TestConfigureAppliesBounds(t *testing.T) {
	cfg := testDeclassConfig()
	gate := newDeclassGate(t, cfg)
	wider := cfg
	wider.MaxLevels = 6
	wider.MaxDocs = 12
	wider.SweepBudget = 8
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := gate.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted configuration", got)
	}
	classifyDoc(t, gate, "doc-1", 2)
	approveDoc(t, gate, "doc-1", 2)
	classifyDoc(t, gate, "doc-2", 1)
	tight := wider
	tight.MaxLevels = 1
	if err := gate.Configure(tight); !errors.Is(err, impl.ErrLevelLimit) {
		t.Fatalf("Configure below the stored level = %v, want ErrLevelLimit", err)
	}
	tight = wider
	tight.MaxDocs = 1
	if err := gate.Configure(tight); !errors.Is(err, impl.ErrDocLimit) {
		t.Fatalf("Configure below the document count = %v, want ErrDocLimit", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, wider)
	}
	if got := gate.Generation(); got != 4 {
		t.Fatalf("Generation() after rejected configurations = %d, want 4", got)
	}
	if got := gate.Revision(); got != 4 {
		t.Fatalf("Revision() after rejected configurations = %d, want 4", got)
	}
	accepted := wider
	accepted.MaxDocs = 16
	if err := gate.Configure(accepted); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Generation(); got != 5 {
		t.Fatalf("Generation() = %d, want 5 after two accepted configurations", got)
	}
	if got := gate.Revision(); got != 5 {
		t.Fatalf("Revision() = %d, want 5 after two accepted configurations", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testDeclassConfig()
	gate := newDeclassGate(t, cfg)
	cases := []struct {
		name string
		cfg  impl.ReleaseConfig
	}{
		{"zero levels", impl.ReleaseConfig{MaxLevels: 0, ApprovalTTL: 8, MaxDocs: 8, SweepBudget: 4}},
		{"negative levels", impl.ReleaseConfig{MaxLevels: -2, ApprovalTTL: 8, MaxDocs: 8, SweepBudget: 4}},
		{"zero ttl", impl.ReleaseConfig{MaxLevels: 4, ApprovalTTL: 0, MaxDocs: 8, SweepBudget: 4}},
		{"negative ttl", impl.ReleaseConfig{MaxLevels: 4, ApprovalTTL: -1, MaxDocs: 8, SweepBudget: 4}},
		{"zero docs", impl.ReleaseConfig{MaxLevels: 4, ApprovalTTL: 8, MaxDocs: 0, SweepBudget: 4}},
		{"negative docs", impl.ReleaseConfig{MaxLevels: 4, ApprovalTTL: 8, MaxDocs: -3, SweepBudget: 4}},
		{"zero budget", impl.ReleaseConfig{MaxLevels: 4, ApprovalTTL: 8, MaxDocs: 8, SweepBudget: 0}},
		{"negative budget", impl.ReleaseConfig{MaxLevels: 4, ApprovalTTL: 8, MaxDocs: 8, SweepBudget: -2}},
	}
	for _, testCase := range cases {
		if err := gate.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if got := gate.Revision(); got != 0 {
		t.Fatalf("Revision() after rejected configurations = %d, want 0", got)
	}
	wider := cfg
	wider.MaxLevels = 5
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestClassifyOnlyRaisesLevel(t *testing.T) {
	gate := newDeclassGate(t, testDeclassConfig())
	first := classifyDoc(t, gate, "doc-1", 1)
	if first.Level != 1 || first.Revision != 1 || first.Generation != 2 {
		t.Fatalf("Classify = %+v, want level 1 at revision 1 and generation 2", first)
	}
	raised := classifyDoc(t, gate, "doc-1", 3)
	if raised.Level != 3 || raised.Revision != 2 || raised.Generation != 3 {
		t.Fatalf("Classify raise = %+v, want level 3 at revision 2 and generation 3", raised)
	}
	if _, err := gate.Classify("doc-1", 3); !errors.Is(err, impl.ErrLevelOrder) {
		t.Fatalf("Classify to the same level = %v, want ErrLevelOrder", err)
	}
	if _, err := gate.Classify("doc-1", 2); !errors.Is(err, impl.ErrLevelOrder) {
		t.Fatalf("Classify to a lower level = %v, want ErrLevelOrder", err)
	}
	if _, err := gate.Classify("doc-1", 5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Classify above the level bound = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Classify("", 2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Classify with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Classify("doc-2", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Classify at level 0 = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Classify("doc-2", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Classify at a negative level = %v, want ErrInvalidArgument", err)
	}
	second := classifyDoc(t, gate, "doc-2", 4)
	if second.Level != 4 || second.Revision != 3 || second.Generation != 4 {
		t.Fatalf("Classify doc-2 = %+v, want level 4 at revision 3 and generation 4", second)
	}
	docs := gate.Docs()
	if len(docs) != 2 || docs[0].DocID != "doc-1" || docs[1].DocID != "doc-2" {
		t.Fatalf("Docs() = %+v, want doc-1 and doc-2 in ascending order", docs)
	}
	if got := gate.DocCount(); got != 2 {
		t.Fatalf("DocCount() = %d, want 2", got)
	}
	stored, ok := gate.Doc("doc-1")
	if !ok || stored.Level != 3 || stored.Revision != 2 || stored.Generation != 3 {
		t.Fatalf("Doc(doc-1) = %+v/%v, want level 3 at revision 2", stored, ok)
	}
	stats := gate.Stats()
	if stats.Docs != 2 || stats.Classifications != 2 || stats.Rejected != 6 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want two classifications and six rejections", stats)
	}
}

func TestApproveAndRelease(t *testing.T) {
	gate := newDeclassGate(t, testDeclassConfig())
	classifyDoc(t, gate, "doc-1", 2)
	approval := approveDoc(t, gate, "doc-1", 2)
	if approval.Level != 2 || approval.State != impl.ApprovalActive || approval.Round != 2 || approval.Revision != 2 {
		t.Fatalf("Approve = %+v, want an active level 2 approval at round 2", approval)
	}
	allowed, err := gate.CanRelease("doc-1")
	if err != nil || !allowed {
		t.Fatalf("CanRelease = %v/%v, want an allowed decision", allowed, err)
	}
	report := releaseDoc(t, gate, "doc-1")
	if !report.Released || report.DocID != "doc-1" || report.Level != 2 || report.ApprovalLevel != 2 {
		t.Fatalf("Release = %+v, want an accepted level 2 release", report)
	}
	if report.Round != 3 || report.Revision != 3 || report.Generation != 3 {
		t.Fatalf("Release = %+v, want round 3 at revision 3 and generation 3", report)
	}
	if got := gate.ApprovalView("doc-1"); len(got) != 0 {
		t.Fatalf("ApprovalView(doc-1) after release = %+v, want none", got)
	}
	if got := gate.ApprovalsAtLevel("doc-1", 2); len(got) != 0 {
		t.Fatalf("ApprovalsAtLevel(doc-1, 2) after release = %+v, want none", got)
	}
	if got := gate.ApprovalCount(); got != 0 {
		t.Fatalf("ApprovalCount() after release = %d, want 0", got)
	}
	all := gate.Approvals("doc-1")
	if len(all) != 1 || all[0].State != impl.ApprovalReleased || all[0].ApprovalID != approval.ApprovalID {
		t.Fatalf("Approvals(doc-1) = %+v, want one released approval", all)
	}
	ledger := gate.Ledger()
	if len(ledger) != 1 || ledger[0].DocID != "doc-1" || ledger[0].ApprovalID != approval.ApprovalID || ledger[0].Level != 2 || ledger[0].Round != 3 {
		t.Fatalf("Ledger() = %+v, want one level 2 release", ledger)
	}
	if _, err := gate.Release("doc-1"); !errors.Is(err, impl.ErrApprovalMissing) {
		t.Fatalf("repeated Release = %v, want ErrApprovalMissing", err)
	}
	if _, err := gate.CanRelease("doc-1"); !errors.Is(err, impl.ErrApprovalMissing) {
		t.Fatalf("CanRelease after the release = %v, want ErrApprovalMissing", err)
	}
	stats := gate.Stats()
	if stats.Releases != 1 || stats.Active != 0 || stats.Approvals != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one release and one rejection", stats)
	}
	audit, err := gate.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Docs != 1 || audit.Approvals != 1 || audit.Active != 0 || audit.Releases != 1 || audit.Stale != 0 || audit.Mismatched != 0 {
		t.Fatalf("Audit() = %+v, want one spent approval and one release", audit)
	}
}

func TestApproveRejectsInvalidLevels(t *testing.T) {
	gate := newDeclassGate(t, testDeclassConfig())
	classifyDoc(t, gate, "doc-1", 2)
	if _, err := gate.Approve("doc-1", 1); !errors.Is(err, impl.ErrApprovalLevel) {
		t.Fatalf("Approve below the classification = %v, want ErrApprovalLevel", err)
	}
	if _, err := gate.Approve("doc-1", 5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Approve above the level bound = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Approve("missing", 2); !errors.Is(err, impl.ErrDocMissing) {
		t.Fatalf("Approve for an unknown document = %v, want ErrDocMissing", err)
	}
	if _, err := gate.Approve("", 2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Approve with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	first := approveDoc(t, gate, "doc-1", 2)
	if first.Level != 2 || first.State != impl.ApprovalActive {
		t.Fatalf("Approve = %+v, want an active level 2 approval", first)
	}
	if _, err := gate.Approve("doc-1", 2); !errors.Is(err, impl.ErrApprovalExists) {
		t.Fatalf("duplicate Approve at the same level = %v, want ErrApprovalExists", err)
	}
	higher := approveDoc(t, gate, "doc-1", 3)
	if higher.Level != 3 || higher.State != impl.ApprovalActive {
		t.Fatalf("Approve at a higher level = %+v, want an active level 3 approval", higher)
	}
	if got := gate.ApprovalCount(); got != 2 {
		t.Fatalf("ApprovalCount() = %d, want 2", got)
	}
	if got := gate.ApprovalsAtLevel("doc-1", 3); len(got) != 1 || got[0].Level != 3 {
		t.Fatalf("ApprovalsAtLevel(doc-1, 3) = %+v, want the level 3 approval", got)
	}
	stats := gate.Stats()
	if stats.Rejected != 5 || stats.Grants != 2 || stats.Revision != 3 || stats.Round != 3 {
		t.Fatalf("Stats() = %+v, want two grants and five rejections", stats)
	}
}

func TestRevokeApprovalRemovesActiveIndex(t *testing.T) {
	gate := newDeclassGate(t, testDeclassConfig())
	classifyDoc(t, gate, "doc-1", 2)
	approval := approveDoc(t, gate, "doc-1", 2)
	if err := gate.RevokeApproval("doc-1", approval.ApprovalID); err != nil {
		t.Fatalf("RevokeApproval: %v", err)
	}
	if got := gate.ApprovalCount(); got != 0 {
		t.Fatalf("ApprovalCount() = %d, want 0", got)
	}
	if got := gate.ApprovalView("doc-1"); len(got) != 0 {
		t.Fatalf("ApprovalView(doc-1) = %+v, want none", got)
	}
	if got := gate.ApprovalsAtLevel("doc-1", 2); len(got) != 0 {
		t.Fatalf("ApprovalsAtLevel(doc-1, 2) = %+v, want none", got)
	}
	all := gate.Approvals("doc-1")
	if len(all) != 1 || all[0].State != impl.ApprovalRevoked {
		t.Fatalf("Approvals(doc-1) = %+v, want one revoked approval", all)
	}
	if _, err := gate.Release("doc-1"); !errors.Is(err, impl.ErrApprovalMissing) {
		t.Fatalf("Release after revocation = %v, want ErrApprovalMissing", err)
	}
	if err := gate.RevokeApproval("doc-1", approval.ApprovalID); !errors.Is(err, impl.ErrApprovalMissing) {
		t.Fatalf("repeated RevokeApproval = %v, want ErrApprovalMissing", err)
	}
	if err := gate.RevokeApproval("missing", approval.ApprovalID); !errors.Is(err, impl.ErrDocMissing) {
		t.Fatalf("RevokeApproval for an unknown document = %v, want ErrDocMissing", err)
	}
	if err := gate.RevokeApproval("doc-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RevokeApproval with an empty approval = %v, want ErrInvalidArgument", err)
	}
	if got := gate.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after a classification and a revocation", got)
	}
	if got := gate.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
	stats := gate.Stats()
	if stats.Revocations != 1 || stats.Rejected != 4 || stats.Active != 0 {
		t.Fatalf("Stats() = %+v, want one revocation and four rejections", stats)
	}
}

func TestReleaseRejectsMissingAndExpired(t *testing.T) {
	gate := newDeclassGate(t, testDeclassConfig())
	if _, err := gate.Release(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Release with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Release("missing"); !errors.Is(err, impl.ErrDocMissing) {
		t.Fatalf("Release for an unknown document = %v, want ErrDocMissing", err)
	}
	classifyDoc(t, gate, "doc-1", 2)
	if _, err := gate.Release("doc-1"); !errors.Is(err, impl.ErrApprovalMissing) {
		t.Fatalf("Release without an approval = %v, want ErrApprovalMissing", err)
	}
	approveDoc(t, gate, "doc-1", 2)
	if allowed, err := gate.CanRelease("doc-1"); err != nil || !allowed {
		t.Fatalf("CanRelease before the TTL = %v/%v, want an allowed decision", allowed, err)
	}
	advance, err := gate.AdvanceRound(8)
	if err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	if advance.Previous != 2 || advance.Current != 10 || advance.Expired != 1 {
		t.Fatalf("AdvanceRound = %+v, want a move from round 2 to 10 and one expiry", advance)
	}
	if got := gate.ApprovalView("doc-1"); len(got) != 0 {
		t.Fatalf("ApprovalView(doc-1) after the TTL = %+v, want none", got)
	}
	if _, err := gate.CanRelease("doc-1"); !errors.Is(err, impl.ErrApprovalExpired) {
		t.Fatalf("CanRelease after the TTL = %v, want ErrApprovalExpired", err)
	}
	if _, err := gate.Release("doc-1"); !errors.Is(err, impl.ErrApprovalExpired) {
		t.Fatalf("Release after the TTL = %v, want ErrApprovalExpired", err)
	}
	if _, err := gate.AdvanceRound(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AdvanceRound by zero = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.AdvanceRound(-1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AdvanceRound by a negative step = %v, want ErrInvalidArgument", err)
	}
	if got := gate.Round(); got != 10 {
		t.Fatalf("Round() = %d, want 10", got)
	}
	stats := gate.Stats()
	if stats.Expirations != 1 || stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want one expiry and six rejections", stats)
	}
}

func TestRejectInvalidIdentifiers(t *testing.T) {
	gate := newDeclassGate(t, testDeclassConfig())
	cases := []struct {
		name string
		call func() error
	}{
		{"empty classify", func() error { _, err := gate.Classify("", 1); return err }},
		{"zero level", func() error { _, err := gate.Classify("doc-1", 0); return err }},
		{"negative level", func() error { _, err := gate.Classify("doc-1", -2); return err }},
		{"empty approve", func() error { _, err := gate.Approve("", 1); return err }},
		{"zero approve level", func() error { _, err := gate.Approve("doc-1", 0); return err }},
		{"empty revoke document", func() error { return gate.RevokeApproval("", "appr-1") }},
		{"empty revoke approval", func() error { return gate.RevokeApproval("doc-1", "") }},
		{"empty release", func() error { _, err := gate.Release(""); return err }},
	}
	for _, testCase := range cases {
		if err := testCase.call(); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("%s = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := gate.Revision(); got != 0 {
		t.Fatalf("Revision() after rejected calls = %d, want 0", got)
	}
	if got := gate.Round(); got != 0 {
		t.Fatalf("Round() after rejected calls = %d, want 0", got)
	}
	if got := gate.Stats().Rejected; got != int64(len(cases)) {
		t.Fatalf("Stats().Rejected = %d, want %d", got, len(cases))
	}
}

func TestDocumentAndLevelCapacity(t *testing.T) {
	cfg := testDeclassConfig()
	cfg.MaxDocs = 2
	cfg.MaxLevels = 2
	gate := newDeclassGate(t, cfg)
	classifyDoc(t, gate, "doc-1", 1)
	classifyDoc(t, gate, "doc-2", 2)
	if _, err := gate.Classify("doc-3", 1); !errors.Is(err, impl.ErrDocLimit) {
		t.Fatalf("Classify beyond the document capacity = %v, want ErrDocLimit", err)
	}
	if _, err := gate.Approve("doc-1", 3); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Approve above the level bound = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Approve("doc-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Approve at level 0 = %v, want ErrInvalidArgument", err)
	}
	tighter := cfg
	tighter.MaxDocs = 1
	if err := gate.Configure(tighter); !errors.Is(err, impl.ErrDocLimit) {
		t.Fatalf("Configure below the document count = %v, want ErrDocLimit", err)
	}
	tighter = cfg
	tighter.MaxLevels = 1
	if err := gate.Configure(tighter); !errors.Is(err, impl.ErrLevelLimit) {
		t.Fatalf("Configure below the stored classification = %v, want ErrLevelLimit", err)
	}
	wider := cfg
	wider.MaxDocs = 4
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after two classifications and one configuration", got)
	}
	if got := gate.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
	stats := gate.Stats()
	if stats.Docs != 2 || stats.Classifications != 2 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want two classifications and three rejections", stats)
	}
}

func TestSweepExpiredStaysWithinBudget(t *testing.T) {
	cfg := testDeclassConfig()
	cfg.SweepBudget = 1
	cfg.ApprovalTTL = 2
	gate := newDeclassGate(t, cfg)
	classifyDoc(t, gate, "doc-1", 1)
	classifyDoc(t, gate, "doc-2", 1)
	approveDoc(t, gate, "doc-1", 1)
	approveDoc(t, gate, "doc-2", 1)
	classifyDoc(t, gate, "doc-3", 1)
	first, err := gate.SweepExpired()
	if err != nil {
		t.Fatalf("SweepExpired: %v", err)
	}
	if first.Examined != 1 || first.Expired != 1 || first.Kept != 0 || first.BudgetLeft != 0 {
		t.Fatalf("SweepExpired = %+v, want the oldest approval expired within one slot", first)
	}
	if first.Round != 5 || first.Generation != 5 {
		t.Fatalf("SweepExpired = %+v, want round 5 at generation 5", first)
	}
	if got := gate.Revision(); got != 6 {
		t.Fatalf("Revision() = %d, want 6 after the first sweep", got)
	}
	second, err := gate.SweepExpired()
	if err != nil {
		t.Fatalf("second SweepExpired: %v", err)
	}
	if second.Examined != 1 || second.Expired != 0 || second.Kept != 1 || second.BudgetLeft != 0 {
		t.Fatalf("second SweepExpired = %+v, want the younger approval kept", second)
	}
	if second.Generation != 5 {
		t.Fatalf("second SweepExpired generation = %d, want 5", second.Generation)
	}
	if got := gate.Revision(); got != 6 {
		t.Fatalf("Revision() after an unchanged sweep = %d, want 6", got)
	}
	advance, err := gate.AdvanceRound(1)
	if err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	if advance.Previous != 5 || advance.Current != 6 || advance.Expired != 1 || advance.Generation != 6 {
		t.Fatalf("AdvanceRound = %+v, want the second approval expired at round 6", advance)
	}
	empty, err := gate.SweepExpired()
	if err != nil {
		t.Fatalf("empty SweepExpired: %v", err)
	}
	if empty.Examined != 0 || empty.Expired != 0 || empty.BudgetLeft != cfg.SweepBudget || empty.Generation != 6 {
		t.Fatalf("empty SweepExpired = %+v, want no change at generation 6", empty)
	}
	if got := gate.ApprovalCount(); got != 0 {
		t.Fatalf("ApprovalCount() = %d, want 0", got)
	}
	if got := gate.Stats().Expirations; got != 2 {
		t.Fatalf("Stats().Expirations = %d, want 2", got)
	}
}

func TestSnapshotRoundTripKeepsApprovals(t *testing.T) {
	cfg := testDeclassConfig()
	gate := newDeclassGate(t, cfg)
	classifyDoc(t, gate, "doc-1", 2)
	approveDoc(t, gate, "doc-1", 2)
	releaseDoc(t, gate, "doc-1")
	classifyDoc(t, gate, "doc-2", 3)
	active := approveDoc(t, gate, "doc-2", 3)
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewReleaseGate(impl.ReleaseConfig{MaxLevels: 1, ApprovalTTL: 1, MaxDocs: 1, SweepBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 4 {
		t.Fatalf("Generation() after restore = %d, want 4", got)
	}
	if got := fresh.Revision(); got != 5 {
		t.Fatalf("Revision() after restore = %d, want 5", got)
	}
	if got := fresh.Round(); got != 5 {
		t.Fatalf("Round() after restore = %d, want 5", got)
	}
	if got := fresh.DocCount(); got != 2 {
		t.Fatalf("DocCount() after restore = %d, want 2", got)
	}
	doc1, ok := fresh.Doc("doc-1")
	if !ok || doc1.Level != 2 {
		t.Fatalf("Doc(doc-1) after restore = %+v/%v, want level 2", doc1, ok)
	}
	doc2, ok := fresh.Doc("doc-2")
	if !ok || doc2.Level != 3 {
		t.Fatalf("Doc(doc-2) after restore = %+v/%v, want level 3", doc2, ok)
	}
	if got := fresh.ApprovalView("doc-1"); len(got) != 0 {
		t.Fatalf("ApprovalView(doc-1) after restore = %+v, want the spent approval absent", got)
	}
	view := fresh.ApprovalView("doc-2")
	if len(view) != 1 || view[0].ApprovalID != active.ApprovalID || view[0].State != impl.ApprovalActive {
		t.Fatalf("ApprovalView(doc-2) after restore = %+v, want the active approval", view)
	}
	if got := fresh.Ledger(); len(got) != 1 || got[0].DocID != "doc-1" {
		t.Fatalf("Ledger() after restore = %+v, want the doc-1 release", got)
	}
	if allowed, err := fresh.CanRelease("doc-2"); err != nil || !allowed {
		t.Fatalf("CanRelease after restore = %v/%v, want an allowed decision", allowed, err)
	}
	report := releaseDoc(t, fresh, "doc-2")
	if !report.Released || report.Level != 3 || report.ApprovalLevel != 3 || report.Revision != 6 || report.Generation != 5 {
		t.Fatalf("Release after restore = %+v, want a level 3 release at revision 6", report)
	}
	if got := fresh.Ledger(); len(got) != 2 || got[1].DocID != "doc-2" {
		t.Fatalf("Ledger() after the second release = %+v, want two records", got)
	}
	classifyDoc(t, fresh, "doc-2", 4)
	if got := fresh.ApprovalView("doc-2"); len(got) != 0 {
		t.Fatalf("ApprovalView(doc-2) after raising = %+v, want none", got)
	}
	approveDoc(t, fresh, "doc-2", 4)
	last := releaseDoc(t, fresh, "doc-2")
	if !last.Released || last.Level != 4 || last.ApprovalLevel != 4 {
		t.Fatalf("Release after raising = %+v, want a level 4 release", last)
	}
	stats := fresh.Stats()
	if stats.Docs != 2 || stats.Releases != 3 || stats.Approvals != 3 || stats.Active != 0 {
		t.Fatalf("Stats() after restore = %+v, want three releases and no active approval", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	gate := newDeclassGate(t, testDeclassConfig())
	classifyDoc(t, gate, "doc-1", 2)
	approveDoc(t, gate, "doc-1", 2)
	releaseDoc(t, gate, "doc-1")
	classifyDoc(t, gate, "doc-2", 3)
	approveDoc(t, gate, "doc-2", 3)
	good, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-release-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := gate.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := gate.DocCount(); got != 2 {
			t.Fatalf("DocCount() after payload %d = %d, want 2", i, got)
		}
		if got := gate.ApprovalCount(); got != 1 {
			t.Fatalf("ApprovalCount() after payload %d = %d, want 1", i, got)
		}
		if got := gate.Generation(); got != 4 {
			t.Fatalf("Generation() after payload %d = %d, want 4", i, got)
		}
		if got := gate.Revision(); got != 5 {
			t.Fatalf("Revision() after payload %d = %d, want 5", i, got)
		}
		if got := gate.Round(); got != 5 {
			t.Fatalf("Round() after payload %d = %d, want 5", i, got)
		}
		if got := gate.Ledger(); len(got) != 1 {
			t.Fatalf("Ledger() after payload %d = %+v, want one record", i, got)
		}
	}
	if err := gate.Restore(good); err != nil {
		t.Fatalf("Restore of a complete payload: %v", err)
	}
	report := releaseDoc(t, gate, "doc-2")
	if !report.Released || report.Level != 3 {
		t.Fatalf("Release after a complete restore = %+v, want a level 3 release", report)
	}
}

func TestAuditReconcilesApprovalLedger(t *testing.T) {
	gate := newDeclassGate(t, testDeclassConfig())
	classifyDoc(t, gate, "doc-1", 1)
	classifyDoc(t, gate, "doc-2", 2)
	classifyDoc(t, gate, "doc-3", 3)
	approveDoc(t, gate, "doc-1", 1)
	approveDoc(t, gate, "doc-2", 2)
	revoked := approveDoc(t, gate, "doc-3", 3)
	releaseDoc(t, gate, "doc-2")
	if err := gate.RevokeApproval("doc-3", revoked.ApprovalID); err != nil {
		t.Fatalf("RevokeApproval: %v", err)
	}
	audit, err := gate.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Docs != 3 || audit.Approvals != 3 || audit.Active != 1 || audit.Releases != 1 || audit.Stale != 0 || audit.Mismatched != 0 {
		t.Fatalf("Audit() = %+v, want three approvals with one active and one release", audit)
	}
	if audit.Round != 8 || audit.Generation != 6 {
		t.Fatalf("Audit() = %+v, want round 8 at generation 6", audit)
	}
	if audit.Bytes <= 0 {
		t.Fatalf("Audit() resident bytes = %d, want a positive size", audit.Bytes)
	}
	stats := gate.Stats()
	if stats.Docs != 3 || stats.Releases != 1 || stats.Revocations != 1 || stats.Active != 1 {
		t.Fatalf("Stats() = %+v, want one release and one revocation", stats)
	}
	if got := gate.Generation(); got != 6 {
		t.Fatalf("Generation() = %d, want 6", got)
	}
	if got := gate.Revision(); got != 8 {
		t.Fatalf("Revision() = %d, want 8", got)
	}
}

func TestParallelClassifyAndReleaseDistinctDocs(t *testing.T) {
	cfg := testDeclassConfig()
	cfg.MaxDocs = 16
	gate := newDeclassGate(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			docID := fmt.Sprintf("doc-%02d", n)
			if _, err := gate.Classify(docID, 1); err != nil {
				failures <- fmt.Errorf("Classify(%s): %w", docID, err)
				return
			}
			if _, err := gate.Approve(docID, 1); err != nil {
				failures <- fmt.Errorf("Approve(%s): %w", docID, err)
				return
			}
			if _, err := gate.Release(docID); err != nil {
				failures <- fmt.Errorf("Release(%s): %w", docID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel release: %v", err)
	}
	if got := gate.DocCount(); got != 6 {
		t.Fatalf("DocCount() = %d, want 6", got)
	}
	if got := gate.ApprovalCount(); got != 0 {
		t.Fatalf("ApprovalCount() = %d, want no active approval", got)
	}
	if got := gate.Ledger(); len(got) != 6 {
		t.Fatalf("Ledger() = %+v, want six releases", got)
	}
	for i := 0; i < 6; i++ {
		docID := fmt.Sprintf("doc-%02d", i)
		document, ok := gate.Doc(docID)
		if !ok || document.Level != 1 {
			t.Fatalf("Doc(%s) = %+v/%v, want level 1", docID, document, ok)
		}
		approvals := gate.Approvals(docID)
		if len(approvals) != 1 || approvals[0].State != impl.ApprovalReleased {
			t.Fatalf("Approvals(%s) = %+v, want one released approval", docID, approvals)
		}
	}
	if got := gate.Revision(); got != 18 {
		t.Fatalf("Revision() = %d, want 18 after six classify, approve and release steps", got)
	}
	if got := gate.Generation(); got != 13 {
		t.Fatalf("Generation() = %d, want 13", got)
	}
	if got := gate.Round(); got != 18 {
		t.Fatalf("Round() = %d, want 18", got)
	}
	stats := gate.Stats()
	if stats.Docs != 6 || stats.Releases != 6 || stats.Grants != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six releases and no rejections", stats)
	}
}
