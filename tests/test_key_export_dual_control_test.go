package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-key-export-dual-control"
)

func testExportConfig() impl.ExportConfig {
	return impl.ExportConfig{
		ApprovalsRequired: 2,
		ApprovalRounds:    4,
		KeyCap:            16,
	}
}

func newExportGate(t *testing.T, cfg impl.ExportConfig) *impl.ExportGate {
	t.Helper()
	return impl.NewExportGate(cfg)
}

func approveKey(t *testing.T, gate *impl.ExportGate, keyID, officer string) impl.KeyApproval {
	t.Helper()
	approval, err := gate.Approve(keyID, officer)
	if err != nil {
		t.Fatalf("Approve(%s, %s): %v", keyID, officer, err)
	}
	return approval
}

func sealKey(t *testing.T, gate *impl.ExportGate, keyID string) impl.ExportSeal {
	t.Helper()
	seal, err := gate.SealExport(keyID)
	if err != nil {
		t.Fatalf("SealExport(%s): %v", keyID, err)
	}
	return seal
}

func TestNewExportGateStartsEmpty(t *testing.T) {
	cfg := testExportConfig()
	gate := newExportGate(t, cfg)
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
	if got := gate.KeyCount(); got != 0 {
		t.Fatalf("KeyCount() = %d, want 0", got)
	}
	if got := gate.OpenSealCount(); got != 0 {
		t.Fatalf("OpenSealCount() = %d, want 0", got)
	}
	if got := gate.ExportCount(); got != 0 {
		t.Fatalf("ExportCount() = %d, want 0", got)
	}
	if got := gate.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want 0", got)
	}
	if _, ok := gate.Key("key-1"); ok {
		t.Fatal("Key reported a key that was never approved")
	}
	if got := gate.Keys(); len(got) != 0 {
		t.Fatalf("Keys() = %+v, want no keys", got)
	}
	if _, ok := gate.Approval("key-1", "officer-a"); ok {
		t.Fatal("Approval reported an approval that was never recorded")
	}
	if got := gate.Approvals("key-1"); len(got) != 0 {
		t.Fatalf("Approvals(key-1) = %+v, want none", got)
	}
	if got := gate.ApprovalsByOfficer("officer-a"); len(got) != 0 {
		t.Fatalf("ApprovalsByOfficer(officer-a) = %+v, want none", got)
	}
	if got := gate.Seals(); len(got) != 0 {
		t.Fatalf("Seals() = %+v, want none", got)
	}
	if got := gate.Exports(); len(got) != 0 {
		t.Fatalf("Exports() = %+v, want none", got)
	}
	stats := gate.Stats()
	if stats.Keys != 0 || stats.Approvals != 0 || stats.Active != 0 || stats.Sealed != 0 || stats.Exports != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty gate at generation 1", stats)
	}
	first := approveKey(t, gate, "key-1", "officer-a")
	if first.State != impl.ApprovalActive || first.Round != 0 || first.Expires != 4 {
		t.Fatalf("Approve = %+v, want an active approval from round 0 expiring in round 4", first)
	}
	if first.Revision != 1 || first.Generation != 2 {
		t.Fatalf("Approve = %+v, want revision 1 and generation 2", first)
	}
	if got := gate.KeyCount(); got != 1 {
		t.Fatalf("KeyCount() = %d, want the key tracked by the first approval", got)
	}
}

func TestConfigureAppliesWiderBounds(t *testing.T) {
	cfg := testExportConfig()
	cfg.KeyCap = 4
	gate := newExportGate(t, cfg)
	approveKey(t, gate, "key-a", "officer-a")
	approveKey(t, gate, "key-b", "officer-a")
	wider := cfg
	wider.KeyCap = 8
	wider.ApprovalRounds = 6
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := gate.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3 after one accepted configuration", got)
	}
	if got := gate.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after one accepted configuration", got)
	}
	third := approveKey(t, gate, "key-c", "officer-a")
	if third.Expires != 6 {
		t.Fatalf("Approve after Configure = %+v, want the wider validity of 6 rounds", third)
	}
	if got := gate.KeyCount(); got != 3 {
		t.Fatalf("KeyCount() = %d, want 3", got)
	}
	for _, keyID := range []string{"key-d", "key-e", "key-f", "key-g", "key-h"} {
		approveKey(t, gate, keyID, "officer-a")
	}
	if got := gate.KeyCount(); got != 8 {
		t.Fatalf("KeyCount() = %d, want the eight keys the widened cap allows", got)
	}
	if _, err := gate.Approve("key-i", "officer-a"); !errors.Is(err, impl.ErrKeyLimit) {
		t.Fatalf("Approve beyond the widened key cap = %v, want ErrKeyLimit", err)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testExportConfig()
	cfg.KeyCap = 2
	gate := newExportGate(t, cfg)
	approveKey(t, gate, "key-a", "officer-a")
	approveKey(t, gate, "key-b", "officer-a")
	cases := []struct {
		name string
		cfg  impl.ExportConfig
	}{
		{"zero approvals", impl.ExportConfig{ApprovalsRequired: 0, ApprovalRounds: 2, KeyCap: 2}},
		{"negative rounds", impl.ExportConfig{ApprovalsRequired: 2, ApprovalRounds: -1, KeyCap: 2}},
		{"zero key cap", impl.ExportConfig{ApprovalsRequired: 2, ApprovalRounds: 2, KeyCap: 0}},
		{"key cap below the tracked keys", impl.ExportConfig{ApprovalsRequired: 2, ApprovalRounds: 2, KeyCap: 1}},
	}
	for _, testCase := range cases {
		if err := gate.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := gate.Revision(); got != 2 {
		t.Fatalf("Revision() after rejected configurations = %d, want 2", got)
	}
	if got := gate.Generation(); got != 3 {
		t.Fatalf("Generation() after rejected configurations = %d, want 3", got)
	}
}

func TestApproveAndRevokeApproval(t *testing.T) {
	gate := newExportGate(t, testExportConfig())
	first := approveKey(t, gate, "key-1", "officer-a")
	if first.Officer != "officer-a" || first.KeyID != "key-1" || first.State != impl.ApprovalActive {
		t.Fatalf("Approve = %+v, want an active approval for officer-a on key-1", first)
	}
	second := approveKey(t, gate, "key-1", "officer-b")
	if second.Revision != 2 || second.Generation != 3 {
		t.Fatalf("second Approve = %+v, want revision 2 and generation 3", second)
	}
	stored, ok := gate.Approval("key-1", "officer-b")
	if !ok || stored.State != impl.ApprovalActive || stored.Expires != 4 {
		t.Fatalf("Approval(key-1, officer-b) = %+v/%v, want an active approval expiring in round 4", stored, ok)
	}
	approvals := gate.Approvals("key-1")
	if len(approvals) != 2 || approvals[0].Officer != "officer-a" || approvals[1].Officer != "officer-b" {
		t.Fatalf("Approvals(key-1) = %+v, want officer-a then officer-b", approvals)
	}
	indexed := gate.ApprovalsByOfficer("officer-a")
	if len(indexed) != 1 || indexed[0].KeyID != "key-1" {
		t.Fatalf("ApprovalsByOfficer(officer-a) = %+v, want key-1", indexed)
	}
	key, ok := gate.Key("key-1")
	if !ok || key.Bytes != 32 || key.ActiveApprovals != 2 || key.Exports != 0 {
		t.Fatalf("Key(key-1) = %+v/%v, want 32 bytes of material and two approvals", key, ok)
	}
	if _, err := gate.Approve("key-1", "officer-a"); !errors.Is(err, impl.ErrApprovalExists) {
		t.Fatalf("duplicate Approve = %v, want ErrApprovalExists", err)
	}
	revoked, err := gate.RevokeApproval("key-1", "officer-a")
	if err != nil {
		t.Fatalf("RevokeApproval: %v", err)
	}
	if revoked.State != impl.ApprovalRevoked || revoked.Revision != 3 || revoked.Generation != 4 {
		t.Fatalf("RevokeApproval = %+v, want a revoked approval at revision 3 and generation 4", revoked)
	}
	key, ok = gate.Key("key-1")
	if !ok || key.ActiveApprovals != 1 {
		t.Fatalf("Key(key-1) after the revocation = %+v/%v, want one active approval", key, ok)
	}
	indexed = gate.ApprovalsByOfficer("officer-a")
	if len(indexed) != 1 || indexed[0].State != impl.ApprovalRevoked {
		t.Fatalf("ApprovalsByOfficer(officer-a) = %+v, want the revoked approval", indexed)
	}
	again := approveKey(t, gate, "key-1", "officer-a")
	if again.State != impl.ApprovalActive || again.Revision != 4 || again.Generation != 5 {
		t.Fatalf("Approve after revocation = %+v, want a fresh active approval at revision 4", again)
	}
	stats := gate.Stats()
	if stats.Keys != 1 || stats.Approvals != 2 || stats.Active != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one key, two stored approvals and one rejection", stats)
	}
	if got := gate.Round(); got != 0 {
		t.Fatalf("Round() = %d, want 0 while no round was advanced", got)
	}
}

func TestSealAndExportKeyMaterial(t *testing.T) {
	gate := newExportGate(t, testExportConfig())
	approveKey(t, gate, "key-1", "officer-b")
	approveKey(t, gate, "key-1", "officer-a")
	seal := sealKey(t, gate, "key-1")
	if seal.SealID != "seal-1" || seal.KeyID != "key-1" || seal.Round != 0 {
		t.Fatalf("SealExport = %+v, want seal-1 for key-1 in round 0", seal)
	}
	if len(seal.Officers) != 2 || seal.Officers[0] != "officer-a" || seal.Officers[1] != "officer-b" {
		t.Fatalf("SealExport officers = %+v, want the two approving officers in ascending order", seal.Officers)
	}
	if seal.Revision != 3 || seal.Generation != 4 {
		t.Fatalf("SealExport = %+v, want revision 3 and generation 4", seal)
	}
	if got := gate.OpenSealCount(); got != 1 {
		t.Fatalf("OpenSealCount() = %d, want 1", got)
	}
	record, err := gate.Export(seal.SealID)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if record.RecordID != "export-1" || record.KeyID != "key-1" || record.Round != 0 {
		t.Fatalf("Export = %+v, want export-1 for key-1 in round 0", record)
	}
	if record.Bytes != 32 || len(record.Digest) != 64 {
		t.Fatalf("Export = %+v, want 32 bytes of material and a 64 character digest", record)
	}
	if len(record.Officers) != 2 || record.Revision != 4 || record.Generation != 5 {
		t.Fatalf("Export = %+v, want both officers at revision 4 and generation 5", record)
	}
	if got := gate.OpenSealCount(); got != 0 {
		t.Fatalf("OpenSealCount() after the export = %d, want 0", got)
	}
	if got := gate.Seals(); len(got) != 0 {
		t.Fatalf("Seals() after the export = %+v, want none", got)
	}
	if got := gate.ExportCount(); got != 1 {
		t.Fatalf("ExportCount() = %d, want 1", got)
	}
	history := gate.Exports()
	if len(history) != 1 || history[0].RecordID != "export-1" || history[0].Digest != record.Digest {
		t.Fatalf("Exports() = %+v, want the accepted export", history)
	}
	key, ok := gate.Key("key-1")
	if !ok || key.Exports != 1 || key.ActiveApprovals != 2 {
		t.Fatalf("Key(key-1) = %+v/%v, want one export and the approvals preserved", key, ok)
	}
	if stored, ok := gate.Approval("key-1", "officer-a"); !ok || stored.State != impl.ApprovalActive {
		t.Fatalf("Approval(key-1, officer-a) after the export = %+v/%v, want an active approval", stored, ok)
	}
	stats := gate.Stats()
	if stats.Sealed != 1 || stats.Exports != 1 || stats.Aborted != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one seal and one export", stats)
	}
}

func TestAdvanceRoundExpiresApprovals(t *testing.T) {
	cfg := testExportConfig()
	cfg.ApprovalRounds = 2
	gate := newExportGate(t, cfg)
	approveKey(t, gate, "key-1", "officer-a")
	approveKey(t, gate, "key-1", "officer-b")
	first, err := gate.AdvanceRound(1)
	if err != nil {
		t.Fatalf("AdvanceRound(1): %v", err)
	}
	if first.Previous != 0 || first.Current != 1 || first.Expired != 0 {
		t.Fatalf("AdvanceRound(1) = %+v, want a move from round 0 to 1 without expiry", first)
	}
	if first.Revision != 3 || first.Generation != 3 {
		t.Fatalf("AdvanceRound(1) = %+v, want revision 3 and an unchanged generation", first)
	}
	second, err := gate.AdvanceRound(1)
	if err != nil {
		t.Fatalf("AdvanceRound(1): %v", err)
	}
	if second.Previous != 1 || second.Current != 2 || second.Expired != 2 {
		t.Fatalf("AdvanceRound(1) = %+v, want both approvals expired at round 2", second)
	}
	if second.Revision != 4 || second.Generation != 4 {
		t.Fatalf("AdvanceRound(1) = %+v, want revision 4 and generation 4", second)
	}
	for _, officer := range []string{"officer-a", "officer-b"} {
		stored, ok := gate.Approval("key-1", officer)
		if !ok || stored.State != impl.ApprovalExpired {
			t.Fatalf("Approval(key-1, %s) = %+v/%v, want an expired approval", officer, stored, ok)
		}
	}
	if got := gate.Round(); got != 2 {
		t.Fatalf("Round() = %d, want 2", got)
	}
	if _, err := gate.AdvanceRound(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AdvanceRound(0) = %v, want ErrInvalidArgument", err)
	}
	fresh := approveKey(t, gate, "key-1", "officer-a")
	if fresh.Round != 2 || fresh.Expires != 4 || fresh.Revision != 5 || fresh.Generation != 5 {
		t.Fatalf("Approve after the expiry = %+v, want a fresh approval from round 2", fresh)
	}
	stats := gate.Stats()
	if stats.Expired != 2 || stats.Active != 1 || stats.Approvals != 2 {
		t.Fatalf("Stats() = %+v, want two expiries and one active approval", stats)
	}
}

func TestAuditMatchesApprovalIndex(t *testing.T) {
	gate := newExportGate(t, testExportConfig())
	approveKey(t, gate, "key-a", "officer-a")
	approveKey(t, gate, "key-a", "officer-b")
	approveKey(t, gate, "key-b", "officer-a")
	if _, err := gate.RevokeApproval("key-b", "officer-a"); err != nil {
		t.Fatalf("RevokeApproval: %v", err)
	}
	seal := sealKey(t, gate, "key-a")
	if _, err := gate.Export(seal.SealID); err != nil {
		t.Fatalf("Export: %v", err)
	}
	audit, err := gate.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if audit.Keys != 2 || audit.Approvals != 3 || audit.Active != 2 {
		t.Fatalf("Reconcile = %+v, want two keys with three stored and two active approvals", audit)
	}
	if audit.Officers != 2 || audit.Indexed != 3 {
		t.Fatalf("Reconcile = %+v, want two officers and three indexed pairs", audit)
	}
	if audit.OpenSeals != 0 || audit.Exports != 1 || audit.Mismatched != 0 {
		t.Fatalf("Reconcile = %+v, want no open seal, one export and no mismatch", audit)
	}
	if audit.Bytes <= 0 || audit.Bytes != gate.ResidentBytes() {
		t.Fatalf("Reconcile bytes = %d, want a positive size equal to ResidentBytes() %d", audit.Bytes, gate.ResidentBytes())
	}
	if audit.Revision != 6 || audit.Generation != 7 {
		t.Fatalf("Reconcile = %+v, want revision 6 and generation 7", audit)
	}
}

func TestApproveRejectsInvalidAndDuplicateInput(t *testing.T) {
	gate := newExportGate(t, testExportConfig())
	if _, err := gate.Approve("", "officer-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Approve with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Approve("key-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Approve with an empty officer = %v, want ErrInvalidArgument", err)
	}
	approveKey(t, gate, "key-1", "officer-a")
	if _, err := gate.Approve("key-1", "officer-a"); !errors.Is(err, impl.ErrApprovalExists) {
		t.Fatalf("duplicate Approve = %v, want ErrApprovalExists", err)
	}
	stats := gate.Stats()
	if stats.Rejected != 3 || stats.Keys != 1 || stats.Approvals != 1 || stats.Active != 1 {
		t.Fatalf("Stats() = %+v, want one key with one approval and three rejections", stats)
	}
	if got := gate.KeyCount(); got != 1 {
		t.Fatalf("KeyCount() = %d, want 1", got)
	}
}

func TestSealRejectsMissingApprovalsAndOpenSeal(t *testing.T) {
	gate := newExportGate(t, testExportConfig())
	if _, err := gate.SealExport("key-x"); !errors.Is(err, impl.ErrKeyMissing) {
		t.Fatalf("SealExport for an untracked key = %v, want ErrKeyMissing", err)
	}
	approveKey(t, gate, "key-1", "officer-a")
	if _, err := gate.SealExport("key-1"); !errors.Is(err, impl.ErrApprovalShort) {
		t.Fatalf("SealExport with one approval = %v, want ErrApprovalShort", err)
	}
	approveKey(t, gate, "key-1", "officer-b")
	seal := sealKey(t, gate, "key-1")
	if _, err := gate.SealExport("key-1"); !errors.Is(err, impl.ErrSealExists) {
		t.Fatalf("second SealExport for the same key = %v, want ErrSealExists", err)
	}
	if got := gate.OpenSealCount(); got != 1 {
		t.Fatalf("OpenSealCount() = %d, want the single open seal", got)
	}
	if err := gate.AbortSeal(seal.SealID); err != nil {
		t.Fatalf("AbortSeal: %v", err)
	}
	if got := gate.Seals(); len(got) != 0 {
		t.Fatalf("Seals() after the abort = %+v, want none", got)
	}
	stats := gate.Stats()
	if stats.Rejected != 3 || stats.Sealed != 1 || stats.Aborted != 1 {
		t.Fatalf("Stats() = %+v, want three rejections, one seal and one abort", stats)
	}
}

func TestRevokeAndExportRejectUnknownTargets(t *testing.T) {
	gate := newExportGate(t, testExportConfig())
	if _, err := gate.RevokeApproval("key-x", "officer-a"); !errors.Is(err, impl.ErrApprovalMissing) {
		t.Fatalf("RevokeApproval for an untracked key = %v, want ErrApprovalMissing", err)
	}
	approveKey(t, gate, "key-1", "officer-a")
	if _, err := gate.RevokeApproval("key-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RevokeApproval with an empty officer = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.RevokeApproval("key-1", "officer-a"); err != nil {
		t.Fatalf("RevokeApproval: %v", err)
	}
	if _, err := gate.RevokeApproval("key-1", "officer-a"); !errors.Is(err, impl.ErrApprovalState) {
		t.Fatalf("second RevokeApproval = %v, want ErrApprovalState", err)
	}
	if _, err := gate.Export("seal-999"); !errors.Is(err, impl.ErrSealMissing) {
		t.Fatalf("Export of an unknown seal = %v, want ErrSealMissing", err)
	}
	if err := gate.AbortSeal("seal-999"); !errors.Is(err, impl.ErrSealMissing) {
		t.Fatalf("AbortSeal of an unknown seal = %v, want ErrSealMissing", err)
	}
	stats := gate.Stats()
	if stats.Rejected != 5 || stats.Aborted != 0 || stats.Exports != 0 {
		t.Fatalf("Stats() = %+v, want five rejections without an export", stats)
	}
}

func TestKeyCapacityIsEnforced(t *testing.T) {
	cfg := testExportConfig()
	cfg.KeyCap = 2
	gate := newExportGate(t, cfg)
	approveKey(t, gate, "key-a", "officer-a")
	approveKey(t, gate, "key-b", "officer-a")
	if _, err := gate.Approve("key-c", "officer-a"); !errors.Is(err, impl.ErrKeyLimit) {
		t.Fatalf("Approve beyond the key cap = %v, want ErrKeyLimit", err)
	}
	second := approveKey(t, gate, "key-b", "officer-b")
	if second.Revision != 3 {
		t.Fatalf("Approve on a tracked key = %+v, want revision 3", second)
	}
	keys := gate.Keys()
	if len(keys) != 2 || keys[0].KeyID != "key-a" || keys[1].KeyID != "key-b" {
		t.Fatalf("Keys() = %+v, want key-a then key-b", keys)
	}
	if got := gate.KeyCount(); got != 2 {
		t.Fatalf("KeyCount() = %d, want 2", got)
	}
	stats := gate.Stats()
	if stats.Keys != 2 || stats.Active != 3 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two keys, three approvals and one rejection", stats)
	}
}

func TestRoundSweepCountsExpiredApprovals(t *testing.T) {
	cfg := testExportConfig()
	cfg.ApprovalsRequired = 1
	cfg.ApprovalRounds = 3
	cfg.KeyCap = 32
	gate := newExportGate(t, cfg)
	for key := 0; key < 20; key++ {
		for officer := 0; officer < 2; officer++ {
			approveKey(t, gate, fmt.Sprintf("key-%02d", key), fmt.Sprintf("officer-%02d-%d", key, officer))
		}
	}
	if got := gate.Revision(); got != 40 {
		t.Fatalf("Revision() = %d, want 40 after forty approvals", got)
	}
	if got := gate.Generation(); got != 41 {
		t.Fatalf("Generation() = %d, want 41 after forty approvals", got)
	}
	full, err := gate.AdvanceRound(3)
	if err != nil {
		t.Fatalf("AdvanceRound(3): %v", err)
	}
	if full.Current != 3 || full.Expired != 40 || full.Revision != 41 || full.Generation != 42 {
		t.Fatalf("AdvanceRound(3) = %+v, want forty expiries at revision 41 and generation 42", full)
	}
	empty, err := gate.AdvanceRound(1)
	if err != nil {
		t.Fatalf("AdvanceRound(1): %v", err)
	}
	if empty.Current != 4 || empty.Expired != 0 || empty.Revision != 42 || empty.Generation != 42 {
		t.Fatalf("AdvanceRound(1) = %+v, want no expiry and an unchanged generation", empty)
	}
	stats := gate.Stats()
	if stats.Expired != 40 || stats.Active != 0 || stats.Approvals != 40 {
		t.Fatalf("Stats() = %+v, want forty stored approvals and none active", stats)
	}
}

func TestSnapshotRoundTripKeepsApprovalsAndExports(t *testing.T) {
	cfg := testExportConfig()
	cfg.KeyCap = 8
	gate := newExportGate(t, cfg)
	approveKey(t, gate, "key-a", "officer-a")
	approveKey(t, gate, "key-a", "officer-b")
	approveKey(t, gate, "key-b", "officer-a")
	if _, err := gate.RevokeApproval("key-b", "officer-a"); err != nil {
		t.Fatalf("RevokeApproval: %v", err)
	}
	seal := sealKey(t, gate, "key-a")
	record, err := gate.Export(seal.SealID)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewExportGate(impl.ExportConfig{ApprovalsRequired: 1, ApprovalRounds: 1, KeyCap: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Revision(); got != 6 {
		t.Fatalf("Revision() after restore = %d, want 6", got)
	}
	if got := fresh.Generation(); got != 7 {
		t.Fatalf("Generation() after restore = %d, want 7", got)
	}
	if got := fresh.KeyCount(); got != 2 {
		t.Fatalf("KeyCount() after restore = %d, want 2", got)
	}
	if got := fresh.ApprovalCount("key-a"); got != 2 {
		t.Fatalf("ApprovalCount(key-a) after restore = %d, want 2", got)
	}
	if stored, ok := fresh.Approval("key-b", "officer-a"); !ok || stored.State != impl.ApprovalRevoked {
		t.Fatalf("Approval(key-b, officer-a) after restore = %+v/%v, want the revoked approval", stored, ok)
	}
	if got := fresh.OpenSealCount(); got != 0 {
		t.Fatalf("OpenSealCount() after restore = %d, want 0", got)
	}
	history := fresh.Exports()
	if len(history) != 1 || history[0].RecordID != record.RecordID || history[0].Digest != record.Digest {
		t.Fatalf("Exports() after restore = %+v, want the saved export", history)
	}
	stats := fresh.Stats()
	if stats.Keys != 2 || stats.Approvals != 3 || stats.Active != 2 || stats.Sealed != 1 || stats.Exports != 1 {
		t.Fatalf("Stats() after restore = %+v, want the saved counters", stats)
	}
	approveKey(t, fresh, "key-c", "officer-c")
	approveKey(t, fresh, "key-c", "officer-d")
	next := sealKey(t, fresh, "key-c")
	second, err := fresh.Export(next.SealID)
	if err != nil {
		t.Fatalf("Export after restore: %v", err)
	}
	if second.RecordID != "export-2" || second.Revision != 10 || second.Generation != 11 {
		t.Fatalf("Export after restore = %+v, want export-2 at revision 10 and generation 11", second)
	}
	if got := fresh.ExportCount(); got != 2 {
		t.Fatalf("ExportCount() after restore = %d, want 2", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	gate := newExportGate(t, testExportConfig())
	approveKey(t, gate, "key-1", "officer-a")
	approveKey(t, gate, "key-1", "officer-b")
	if _, err := gate.RevokeApproval("key-1", "officer-a"); err != nil {
		t.Fatalf("RevokeApproval: %v", err)
	}
	good, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-key-export-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := gate.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := gate.Revision(); got != 3 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 3", i, got)
		}
		if got := gate.Generation(); got != 4 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 4", i, got)
		}
		if got := gate.KeyCount(); got != 1 {
			t.Fatalf("KeyCount() after rejected payload %d = %d, want 1", i, got)
		}
		if stored, ok := gate.Approval("key-1", "officer-a"); !ok || stored.State != impl.ApprovalRevoked {
			t.Fatalf("Approval after rejected payload %d = %+v/%v, want the live revocation", i, stored, ok)
		}
	}
	if got := gate.Stats().Rejected; got != 0 {
		t.Fatalf("Stats().Rejected = %d, want unreadable payloads to stay out of the business counters", got)
	}
	next := approveKey(t, gate, "key-1", "officer-a")
	if next.State != impl.ApprovalActive || next.Revision != 4 || next.Generation != 5 {
		t.Fatalf("Approve after rejected payloads = %+v, want a fresh approval at revision 4", next)
	}
}

func TestParallelApprovalsForDistinctKeys(t *testing.T) {
	cfg := testExportConfig()
	cfg.KeyCap = 16
	gate := newExportGate(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 12)
	for key := 0; key < 6; key++ {
		for officer := 0; officer < 2; officer++ {
			wg.Add(1)
			go func(keyIndex, officerIndex int) {
				defer wg.Done()
				keyID := fmt.Sprintf("key-%d", keyIndex)
				officerID := fmt.Sprintf("officer-%d-%d", keyIndex, officerIndex)
				if _, err := gate.Approve(keyID, officerID); err != nil {
					failures <- fmt.Errorf("Approve(%s, %s): %w", keyID, officerID, err)
				}
			}(key, officer)
		}
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel approval: %v", err)
	}
	if got := gate.KeyCount(); got != 6 {
		t.Fatalf("KeyCount() = %d, want 6", got)
	}
	stats := gate.Stats()
	if stats.Keys != 6 || stats.Active != 12 || stats.Approvals != 12 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six keys and twelve active approvals", stats)
	}
	if got := gate.Revision(); got != 12 {
		t.Fatalf("Revision() = %d, want 12", got)
	}
	if got := gate.Generation(); got != 13 {
		t.Fatalf("Generation() = %d, want 13", got)
	}
	audit, err := gate.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if audit.Keys != 6 || audit.Active != 12 || audit.Officers != 12 || audit.Indexed != 12 || audit.Mismatched != 0 {
		t.Fatalf("Reconcile = %+v, want twelve indexed pairs and no mismatch", audit)
	}
	for key := 0; key < 6; key++ {
		keyID := fmt.Sprintf("key-%d", key)
		seal := sealKey(t, gate, keyID)
		if len(seal.Officers) != 2 {
			t.Fatalf("SealExport(%s) = %+v, want both officers", keyID, seal)
		}
		if _, err := gate.Export(seal.SealID); err != nil {
			t.Fatalf("Export(%s): %v", seal.SealID, err)
		}
	}
	if got := gate.ExportCount(); got != 6 {
		t.Fatalf("ExportCount() = %d, want 6", got)
	}
}
