package task

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-secret-access-audit"
)

func testSecretAuditConfig() impl.Config {
	return impl.Config{
		MaxAccesses:     16,
		MaxPrincipals:   8,
		MaxContextBytes: 64,
		BatchLimit:      8,
		RetainReviewed:  4,
		ByteBudget:      4096,
	}
}

func auditSecretAccess(t *testing.T, a *impl.SecretAccessAudit, secret, principal, action, requestID, decision, context string) impl.AccessReceipt {
	t.Helper()
	receipt, err := a.Record(impl.AccessInput{
		Secret:    secret,
		Principal: principal,
		Action:    action,
		RequestID: requestID,
		Decision:  decision,
		Context:   []byte(context),
	})
	if err != nil {
		t.Fatalf("Record(%s/%s/%s) failed: %v", secret, principal, requestID, err)
	}
	return receipt
}

func TestNewSecretAccessAuditStartsEmptyAndPurgesNothing(t *testing.T) {
	a := impl.NewSecretAccessAudit(testSecretAuditConfig())
	cfg := a.Config()
	if cfg.MaxAccesses != 16 || cfg.MaxPrincipals != 8 || cfg.BatchLimit != 8 || cfg.RetainReviewed != 4 {
		t.Fatalf("config = %+v, want the configured bounds", cfg)
	}
	if budget := a.Budget(); budget != 4096 {
		t.Fatalf("budget = %d, want 4096", budget)
	}
	if generation := a.Generation(); generation != 1 {
		t.Fatalf("generation = %d, want 1", generation)
	}
	if ids := a.AccessIDs(); len(ids) != 0 {
		t.Fatalf("accesses = %v, want none", ids)
	}
	if principals := a.Principals(); len(principals) != 0 {
		t.Fatalf("principals = %v, want none", principals)
	}
	if recorded, reviewed := a.RecordedCount(), a.ReviewedCount(); recorded != 0 || reviewed != 0 {
		t.Fatalf("recorded/reviewed = %d/%d, want 0/0", recorded, reviewed)
	}
	if count := a.PrincipalCount(); count != 0 {
		t.Fatalf("principal count = %d, want 0", count)
	}
	if stats := a.Stats(); stats.Accesses != 0 || stats.Bytes != 0 || stats.Created != 0 {
		t.Fatalf("stats = %+v, want zero activity", stats)
	}
	result, err := a.PurgeReviewed(0)
	if err != nil {
		t.Fatalf("PurgeReviewed(0) on an empty audit failed: %v", err)
	}
	if result.Dropped != 0 || result.Bytes != 0 {
		t.Fatalf("empty purge result = %+v, want nothing dropped", result)
	}
}

func TestConfigureRejectsNonPositiveBounds(t *testing.T) {
	a := impl.NewSecretAccessAudit(testSecretAuditConfig())
	noAccesses := testSecretAuditConfig()
	noAccesses.MaxAccesses = 0
	if err := a.Configure(noAccesses); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero access limit error = %v, want ErrInvalidInput", err)
	}
	noPrincipals := testSecretAuditConfig()
	noPrincipals.MaxPrincipals = 0
	if err := a.Configure(noPrincipals); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero principal limit error = %v, want ErrInvalidInput", err)
	}
	noContext := testSecretAuditConfig()
	noContext.MaxContextBytes = 0
	if err := a.Configure(noContext); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero context limit error = %v, want ErrInvalidInput", err)
	}
	noBatch := testSecretAuditConfig()
	noBatch.BatchLimit = 0
	if err := a.Configure(noBatch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero batch limit error = %v, want ErrInvalidInput", err)
	}
	noBudget := testSecretAuditConfig()
	noBudget.ByteBudget = 0
	if err := a.Configure(noBudget); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if cfg := a.Config(); cfg.MaxAccesses != 16 || cfg.MaxPrincipals != 8 {
		t.Fatalf("config after rejected updates = %+v, want the original bounds", cfg)
	}
	good := testSecretAuditConfig()
	good.MaxAccesses = 32
	good.MaxPrincipals = 16
	good.ByteBudget = 8192
	if err := a.Configure(good); err != nil {
		t.Fatalf("Configure(good) failed: %v", err)
	}
	if cfg := a.Config(); cfg.MaxAccesses != 32 || cfg.MaxPrincipals != 16 {
		t.Fatalf("config after accepted update = %+v, want 32 accesses and 16 principals", cfg)
	}
	if budget := a.Budget(); budget != 8192 {
		t.Fatalf("budget after accepted update = %d, want 8192", budget)
	}
}

func TestSetBudgetAndRetentionValidateBounds(t *testing.T) {
	a := impl.NewSecretAccessAudit(testSecretAuditConfig())
	if err := a.SetBudget(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if err := a.SetBudget(-8); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("negative budget error = %v, want ErrInvalidInput", err)
	}
	if err := a.SetBudget(2048); err != nil {
		t.Fatalf("SetBudget(2048) failed: %v", err)
	}
	if budget := a.Budget(); budget != 2048 {
		t.Fatalf("budget = %d, want 2048", budget)
	}
	if err := a.SetRetention(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero retention error = %v, want ErrInvalidInput", err)
	}
	if err := a.SetRetention(6); err != nil {
		t.Fatalf("SetRetention(6) failed: %v", err)
	}
	if cfg := a.Config(); cfg.RetainReviewed != 6 {
		t.Fatalf("retention = %d, want 6", cfg.RetainReviewed)
	}
	if bytes := a.Bytes(); bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0", bytes)
	}
}

func TestRecordCapturesSecretAccess(t *testing.T) {
	a := impl.NewSecretAccessAudit(testSecretAuditConfig())
	receipt := auditSecretAccess(t, a, "db/prod-password", "svc-billing", "read", "req-0001", "grant", "ctx-abc")
	if receipt.AccessID == "" {
		t.Fatal("receipt carried no access identifier")
	}
	if receipt.Duplicate || receipt.Hits != 1 || receipt.Status != impl.StatusRecorded || receipt.Principals != 1 || receipt.Bytes != 7 {
		t.Fatalf("receipt = %+v, want one recorded seven-byte access", receipt)
	}
	record, ok := a.Access(receipt.AccessID)
	if !ok {
		t.Fatal("recorded access is not retrievable")
	}
	if record.Secret != "db/prod-password" || record.Principal != "svc-billing" || record.Action != "read" || record.RequestID != "req-0001" {
		t.Fatalf("access source = %+v, want the reported secret, principal, action and request", record)
	}
	if record.Decision != "grant" || record.Status != impl.StatusRecorded || record.Outcome != "" || record.Hits != 1 || record.Bytes != 7 {
		t.Fatalf("access = %+v, want a grant decision with no outcome and seven bytes", record)
	}
	if ids := a.AccessIDs(); len(ids) != 1 || ids[0] != receipt.AccessID {
		t.Fatalf("access ids = %v, want exactly %q", ids, receipt.AccessID)
	}
	if recorded, reviewed := a.RecordedCount(), a.ReviewedCount(); recorded != 1 || reviewed != 0 {
		t.Fatalf("recorded/reviewed = %d/%d, want 1/0", recorded, reviewed)
	}
	if count := a.ActionCount("read"); count != 1 {
		t.Fatalf("read action count = %d, want 1", count)
	}
	if count := a.DecisionCount("grant"); count != 1 {
		t.Fatalf("grant decision count = %d, want 1", count)
	}
	if count := a.PrincipalCount(); count != 1 {
		t.Fatalf("principal count = %d, want 1", count)
	}
	bucket, ok := a.PrincipalBucket("svc-billing")
	if !ok {
		t.Fatal("principal bucket svc-billing is missing")
	}
	if bucket.Accesses != 1 || bucket.Recorded != 1 || bucket.Reviewed != 0 || bucket.Bytes != 7 {
		t.Fatalf("principal bucket = %+v, want one recorded seven-byte access", bucket)
	}
	if bytes := a.Bytes(); bytes != 7 {
		t.Fatalf("retained bytes = %d, want 7", bytes)
	}
	stats := a.Stats()
	if stats.Accesses != 1 || stats.Observed != 1 || stats.Created != 1 || stats.Duplicates != 0 || stats.Bytes != 7 || stats.Principals != 1 {
		t.Fatalf("stats = %+v, want one created access with seven bytes", stats)
	}
}

func TestRecordBatchCreatesDistinctAccesses(t *testing.T) {
	a := impl.NewSecretAccessAudit(testSecretAuditConfig())
	result, err := a.RecordBatch([]impl.AccessInput{
		{Secret: "db/prod", Principal: "svc-a", Action: "read", RequestID: "r1", Decision: "grant", Context: []byte("aaaa")},
		{Secret: "api/key", Principal: "svc-b", Action: "use", RequestID: "r2", Decision: "deny", Context: []byte("bb")},
		{Secret: "db/prod", Principal: "svc-a", Action: "write", RequestID: "r3", Decision: "grant", Context: []byte("c")},
	})
	if err != nil {
		t.Fatalf("RecordBatch failed: %v", err)
	}
	if result.Submitted != 3 || result.Created != 3 || result.Duplicates != 0 {
		t.Fatalf("batch result = %+v, want three created accesses", result)
	}
	if result.Accesses != 3 || len(result.Receipts) != 3 {
		t.Fatalf("batch result = %+v, want three receipts for three accesses", result)
	}
	if ids := a.AccessIDs(); len(ids) != 3 {
		t.Fatalf("access ids = %v, want three entries", ids)
	}
	if principals := a.Principals(); len(principals) != 2 || principals[0] != "svc-a" || principals[1] != "svc-b" {
		t.Fatalf("principals = %v, want [svc-a svc-b]", principals)
	}
	bucket, ok := a.PrincipalBucket("svc-a")
	if !ok {
		t.Fatal("principal bucket svc-a is missing")
	}
	if bucket.Accesses != 2 || bucket.Recorded != 2 || bucket.Reviewed != 0 || bucket.Bytes != 5 {
		t.Fatalf("principal bucket = %+v, want two recorded accesses with five bytes", bucket)
	}
	if count := a.ActionCount("read"); count != 1 {
		t.Fatalf("read action count = %d, want 1", count)
	}
	if count := a.DecisionCount("grant"); count != 2 {
		t.Fatalf("grant decision count = %d, want 2", count)
	}
	if recorded := a.RecordedCount(); recorded != 3 {
		t.Fatalf("recorded count = %d, want 3", recorded)
	}
	if bytes := a.Bytes(); bytes != 7 {
		t.Fatalf("retained bytes = %d, want 7", bytes)
	}
	stats := a.Stats()
	if stats.Batches != 1 || stats.Created != 3 || stats.Observed != 3 || stats.Accesses != 3 || stats.Principals != 2 {
		t.Fatalf("stats = %+v, want one batch with three created accesses", stats)
	}
}

func TestLookupFoldsRepeatAccessIntoSameEntry(t *testing.T) {
	a := impl.NewSecretAccessAudit(testSecretAuditConfig())
	first := auditSecretAccess(t, a, "db/prod-password", "svc-billing", "read", "req-0001", "grant", "ctx-abc")
	second := auditSecretAccess(t, a, "db/prod-password", "svc-billing", "write", "req-0001", "deny", "other-context")
	if second.AccessID != first.AccessID {
		t.Fatalf("repeat access produced %q, want the tracked %q", second.AccessID, first.AccessID)
	}
	if !second.Duplicate || second.Hits != 2 || second.Bytes != 7 {
		t.Fatalf("repeat receipt = %+v, want a duplicate with two hits and seven bytes", second)
	}
	record, ok := a.Lookup("db/prod-password", "svc-billing", "req-0001")
	if !ok {
		t.Fatal("lookup by secret, principal and request found nothing")
	}
	if record.ID != first.AccessID || record.Action != "read" || record.Decision != "grant" || record.Hits != 2 || record.Bytes != 7 {
		t.Fatalf("folded access = %+v, want the first action and decision kept with two hits", record)
	}
	if ids := a.AccessIDs(); len(ids) != 1 {
		t.Fatalf("access ids = %v, want one entry after folding", ids)
	}
	if count := a.ActionCount("write"); count != 0 {
		t.Fatalf("write action count = %d, want 0 after folding", count)
	}
	if count := a.DecisionCount("deny"); count != 0 {
		t.Fatalf("deny decision count = %d, want 0 after folding", count)
	}
	if bytes := a.Bytes(); bytes != 7 {
		t.Fatalf("retained bytes = %d, want 7", bytes)
	}
	stats := a.Stats()
	if stats.Observed != 2 || stats.Created != 1 || stats.Duplicates != 1 || stats.Accesses != 1 {
		t.Fatalf("stats = %+v, want two observations folded into one access", stats)
	}
}

func TestReviewSucceedsOnceThenRejects(t *testing.T) {
	a := impl.NewSecretAccessAudit(testSecretAuditConfig())
	receipt := auditSecretAccess(t, a, "db/prod-password", "svc-billing", "read", "req-0001", "grant", "ctx-abc")
	if _, err := a.Review(receipt.AccessID, ""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty review outcome error = %v, want ErrInvalidInput", err)
	}
	result, err := a.Review(receipt.AccessID, "confirmed")
	if err != nil {
		t.Fatalf("Review failed: %v", err)
	}
	if !result.Reviewed || result.Status != impl.StatusReviewed || result.Outcome != "confirmed" || result.Hits != 1 || result.Bytes != 7 {
		t.Fatalf("review result = %+v, want a confirmed reviewed access with seven bytes", result)
	}
	if recorded, reviewed := a.RecordedCount(), a.ReviewedCount(); recorded != 0 || reviewed != 1 {
		t.Fatalf("recorded/reviewed = %d/%d, want 0/1", recorded, reviewed)
	}
	if stats := a.Stats(); stats.Reviewed != 1 {
		t.Fatalf("reviewed count = %d, want 1", stats.Reviewed)
	}
	if _, err := a.Review(receipt.AccessID, "cleared"); !errors.Is(err, impl.ErrAlreadyReviewed) {
		t.Fatalf("second review error = %v, want ErrAlreadyReviewed", err)
	}
	record, ok := a.Access(receipt.AccessID)
	if !ok || record.Status != impl.StatusReviewed || record.Outcome != "confirmed" || record.Hits != 1 {
		t.Fatalf("access after rejected review = %+v/%v, want the first outcome kept", record, ok)
	}
	if stats := a.Stats(); stats.Reviewed != 1 {
		t.Fatalf("reviewed count after rejected review = %d, want 1", stats.Reviewed)
	}
}

func TestPurgeReviewedKeepsNewestEntries(t *testing.T) {
	a := impl.NewSecretAccessAudit(testSecretAuditConfig())
	first := auditSecretAccess(t, a, "db/prod", "svc-a", "read", "r1", "grant", "aaaa")
	second := auditSecretAccess(t, a, "api/key", "svc-b", "use", "r2", "deny", "bb")
	auditSecretAccess(t, a, "cache/url", "svc-c", "read", "r3", "grant", "c")
	if _, err := a.Review(first.AccessID, "confirmed"); err != nil {
		t.Fatalf("Review(first) failed: %v", err)
	}
	if _, err := a.Review(second.AccessID, "cleared"); err != nil {
		t.Fatalf("Review(second) failed: %v", err)
	}
	result, err := a.PurgeReviewed(1)
	if err != nil {
		t.Fatalf("PurgeReviewed(1) failed: %v", err)
	}
	if result.Dropped != 1 || result.Bytes != 4 {
		t.Fatalf("purge result = %+v, want the oldest reviewed access and four bytes dropped", result)
	}
	if count := a.ReviewedCount(); count != 1 {
		t.Fatalf("reviewed count = %d, want 1", count)
	}
	if count := a.RecordedCount(); count != 1 {
		t.Fatalf("recorded count = %d, want 1", count)
	}
	if bytes := a.Bytes(); bytes != 3 {
		t.Fatalf("retained bytes = %d, want 3", bytes)
	}
	if _, ok := a.Access(first.AccessID); ok {
		t.Fatal("purged access is still visible")
	}
	if count := a.PrincipalCount(); count != 2 {
		t.Fatalf("principal count = %d, want 2", count)
	}
	result, err = a.PurgeReviewed(0)
	if err != nil {
		t.Fatalf("PurgeReviewed(0) failed: %v", err)
	}
	if result.Dropped != 1 || result.Bytes != 2 {
		t.Fatalf("second purge result = %+v, want the remaining reviewed access and two bytes dropped", result)
	}
	if count := a.ReviewedCount(); count != 0 {
		t.Fatalf("reviewed count = %d, want 0", count)
	}
	if count := a.RecordedCount(); count != 1 {
		t.Fatalf("recorded count = %d, want 1", count)
	}
	if count := a.PrincipalCount(); count != 1 {
		t.Fatalf("principal count = %d, want 1", count)
	}
	if bytes := a.Bytes(); bytes != 1 {
		t.Fatalf("retained bytes = %d, want 1", bytes)
	}
	if stats := a.Stats(); stats.Purged != 2 {
		t.Fatalf("purged count = %d, want 2", stats.Purged)
	}
}

func TestRecordRejectsIncompleteAccess(t *testing.T) {
	a := impl.NewSecretAccessAudit(testSecretAuditConfig())
	inputs := []impl.AccessInput{
		{Secret: "", Principal: "svc-a", Action: "read", RequestID: "r1", Decision: "grant", Context: []byte("x")},
		{Secret: "db/prod", Principal: "", Action: "read", RequestID: "r1", Decision: "grant", Context: []byte("x")},
		{Secret: "db/prod", Principal: "svc-a", Action: "", RequestID: "r1", Decision: "grant", Context: []byte("x")},
		{Secret: "db/prod", Principal: "svc-a", Action: "read", RequestID: "", Decision: "grant", Context: []byte("x")},
		{Secret: "db/prod", Principal: "svc-a", Action: "read", RequestID: "r1", Decision: "", Context: []byte("x")},
	}
	for _, input := range inputs {
		if _, err := a.Record(input); !errors.Is(err, impl.ErrInvalidInput) {
			t.Fatalf("incomplete access %+v error = %v, want ErrInvalidInput", input, err)
		}
	}
	if ids := a.AccessIDs(); len(ids) != 0 {
		t.Fatalf("access ids = %v, want none after rejected accesses", ids)
	}
	if stats := a.Stats(); stats.Observed != 0 || stats.Accesses != 0 || stats.Bytes != 0 {
		t.Fatalf("stats = %+v, want no activity after rejected accesses", stats)
	}
}

func TestRecordRejectsOversizedContextAndBatch(t *testing.T) {
	a := impl.NewSecretAccessAudit(testSecretAuditConfig())
	oversized := make([]byte, 65)
	if _, err := a.Record(impl.AccessInput{
		Secret: "db/prod", Principal: "svc-a", Action: "read", RequestID: "r1", Decision: "grant", Context: oversized,
	}); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized context error = %v, want ErrInvalidInput", err)
	}
	if bytes := a.Bytes(); bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0 after oversized context", bytes)
	}
	batch := make([]impl.AccessInput, 9)
	for i := range batch {
		batch[i] = impl.AccessInput{
			Secret:    "db/prod",
			Principal: fmt.Sprintf("svc-%02d", i),
			Action:    "read",
			RequestID: "r1",
			Decision:  "grant",
			Context:   []byte("x"),
		}
	}
	if _, err := a.RecordBatch(batch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized batch error = %v, want ErrInvalidInput", err)
	}
	if stats := a.Stats(); stats.Batches != 0 || stats.Observed != 0 {
		t.Fatalf("stats = %+v, want no batch activity after rejection", stats)
	}
	exact := make([]byte, 64)
	receipt := auditSecretAccess(t, a, "db/prod", "svc-a", "read", "r1", "grant", string(exact))
	if receipt.Bytes != 64 || a.Bytes() != 64 {
		t.Fatalf("receipt/bytes = %d/%d, want 64/64", receipt.Bytes, a.Bytes())
	}
}

func TestUnknownAccessOperationsRejected(t *testing.T) {
	a := impl.NewSecretAccessAudit(testSecretAuditConfig())
	if _, ok := a.Access("A-missing"); ok {
		t.Fatal("missing access is retrievable")
	}
	if _, ok := a.Lookup("ghost", "ghost", "ghost"); ok {
		t.Fatal("lookup of an unknown access succeeded")
	}
	if _, ok := a.PrincipalBucket("ghost"); ok {
		t.Fatal("unknown principal bucket is visible")
	}
	if _, err := a.Review("", "confirmed"); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty review error = %v, want ErrInvalidInput", err)
	}
	if _, err := a.Review("A-missing", "confirmed"); !errors.Is(err, impl.ErrAccessMissing) {
		t.Fatalf("missing review error = %v, want ErrAccessMissing", err)
	}
	if _, err := a.DropPrincipal(""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty principal drop error = %v, want ErrInvalidInput", err)
	}
	if _, err := a.DropPrincipal("ghost"); !errors.Is(err, impl.ErrPrincipalMissing) {
		t.Fatalf("unknown principal drop error = %v, want ErrPrincipalMissing", err)
	}
	if _, err := a.PurgeReviewed(-1); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("negative purge error = %v, want ErrInvalidInput", err)
	}
	if recorded, reviewed := a.RecordedCount(), a.ReviewedCount(); recorded != 0 || reviewed != 0 {
		t.Fatalf("recorded/reviewed = %d/%d, want 0/0 after rejected operations", recorded, reviewed)
	}
}

func TestAccessQuotaStopsExtraAccesses(t *testing.T) {
	cfg := testSecretAuditConfig()
	cfg.MaxAccesses = 3
	a := impl.NewSecretAccessAudit(cfg)
	for i := 0; i < 3; i++ {
		auditSecretAccess(t, a, fmt.Sprintf("db/prod-%d", i), fmt.Sprintf("svc-%d", i), "read", "r1", "grant", "aa")
	}
	if recorded := a.RecordedCount(); recorded != 3 {
		t.Fatalf("recorded count = %d, want 3", recorded)
	}
	_, err := a.Record(impl.AccessInput{
		Secret: "db/prod-9", Principal: "svc-9", Action: "read", RequestID: "r1", Decision: "grant", Context: []byte("aa"),
	})
	if !errors.Is(err, impl.ErrAccessQuota) {
		t.Fatalf("over-quota record error = %v, want ErrAccessQuota", err)
	}
	if ids := a.AccessIDs(); len(ids) != 3 {
		t.Fatalf("access ids = %v, want three entries", ids)
	}
	stats := a.Stats()
	if stats.Accesses != 3 || stats.Created != 3 || stats.Bytes != 6 {
		t.Fatalf("stats = %+v, want three accesses with six bytes", stats)
	}
}

func TestByteBudgetStopsExtraContext(t *testing.T) {
	cfg := testSecretAuditConfig()
	cfg.ByteBudget = 100
	a := impl.NewSecretAccessAudit(cfg)
	first := auditSecretAccess(t, a, "db/prod", "svc-a", "read", "r1", "grant", strings.Repeat("a", 40))
	if bytes := a.Bytes(); bytes != 40 {
		t.Fatalf("retained bytes = %d, want 40", bytes)
	}
	auditSecretAccess(t, a, "api/key", "svc-b", "use", "r2", "deny", strings.Repeat("b", 40))
	if bytes := a.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes = %d, want 80", bytes)
	}
	_, err := a.Record(impl.AccessInput{
		Secret: "cache/url", Principal: "svc-c", Action: "read", RequestID: "r3", Decision: "grant", Context: []byte(strings.Repeat("c", 40)),
	})
	if !errors.Is(err, impl.ErrByteBudget) {
		t.Fatalf("over-budget record error = %v, want ErrByteBudget", err)
	}
	if bytes := a.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after rejection = %d, want 80", bytes)
	}
	if recorded := a.RecordedCount(); recorded != 2 {
		t.Fatalf("recorded count = %d, want 2", recorded)
	}
	repeat := auditSecretAccess(t, a, "db/prod", "svc-a", "read", "r1", "grant", strings.Repeat("z", 40))
	if !repeat.Duplicate || repeat.Hits != 2 || repeat.AccessID != first.AccessID {
		t.Fatalf("repeat receipt = %+v, want a duplicate of the first access", repeat)
	}
	if bytes := a.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after repeat = %d, want 80", bytes)
	}
	stats := a.Stats()
	if stats.Duplicates != 1 || stats.Accesses != 2 || stats.Bytes != 80 {
		t.Fatalf("stats = %+v, want two accesses, one duplicate and eighty bytes", stats)
	}
}

func TestSnapshotRoundTripKeepsAccesses(t *testing.T) {
	a := impl.NewSecretAccessAudit(testSecretAuditConfig())
	first := auditSecretAccess(t, a, "db/prod-password", "svc-billing", "read", "req-0001", "grant", "ctx-abc")
	second := auditSecretAccess(t, a, "api/key", "svc-gateway", "use", "req-0002", "deny", "bb")
	if _, err := a.Review(second.AccessID, "cleared"); err != nil {
		t.Fatalf("Review failed: %v", err)
	}
	if _, err := a.Checkpoint(); err != nil {
		t.Fatalf("Checkpoint failed: %v", err)
	}
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	broken := impl.NewSecretAccessAudit(testSecretAuditConfig())
	if err := broken.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrCorruptSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrCorruptSnapshot", err)
	}
	if ids := broken.AccessIDs(); len(ids) != 0 {
		t.Fatalf("access ids after rejected snapshot = %v, want none", ids)
	}
	next := impl.NewSecretAccessAudit(testSecretAuditConfig())
	if err := next.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if generation := next.Generation(); generation != 2 {
		t.Fatalf("generation after restore = %d, want 2", generation)
	}
	if cfg := next.Config(); cfg.MaxAccesses != 16 || cfg.RetainReviewed != 4 {
		t.Fatalf("config after restore = %+v, want the snapshot bounds", cfg)
	}
	if recorded, reviewed := next.RecordedCount(), next.ReviewedCount(); recorded != 1 || reviewed != 1 {
		t.Fatalf("recorded/reviewed after restore = %d/%d, want 1/1", recorded, reviewed)
	}
	if count := next.PrincipalCount(); count != 2 {
		t.Fatalf("principal count after restore = %d, want 2", count)
	}
	if bytes := next.Bytes(); bytes != 9 {
		t.Fatalf("retained bytes after restore = %d, want 9", bytes)
	}
	recorded, ok := next.Access(first.AccessID)
	if !ok || recorded.Secret != "db/prod-password" || recorded.Status != impl.StatusRecorded || recorded.Hits != 1 {
		t.Fatalf("restored recorded access = %+v/%v, want db/prod-password/recorded", recorded, ok)
	}
	reviewed, ok := next.Access(second.AccessID)
	if !ok || reviewed.Status != impl.StatusReviewed || reviewed.Outcome != "cleared" {
		t.Fatalf("restored reviewed access = %+v/%v, want cleared", reviewed, ok)
	}
	if _, err := next.Review(first.AccessID, "confirmed"); err != nil {
		t.Fatalf("Review after restore failed: %v", err)
	}
	repeat := auditSecretAccess(t, next, "db/prod-password", "svc-billing", "read", "req-0001", "grant", "zz")
	if !repeat.Duplicate || repeat.AccessID != first.AccessID || repeat.Hits != 2 {
		t.Fatalf("repeat after restore = %+v, want the restored access with two hits", repeat)
	}
	if bytes := next.Bytes(); bytes != 9 {
		t.Fatalf("retained bytes after resume = %d, want 9", bytes)
	}
}

func TestConcurrentRecordDistinctAccesses(t *testing.T) {
	a := impl.NewSecretAccessAudit(testSecretAuditConfig())
	const workers = 8
	receipts := make([]impl.AccessReceipt, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			receipts[idx], errs[idx] = a.Record(impl.AccessInput{
				Secret:    "shared/secret",
				Principal: fmt.Sprintf("svc-%02d", idx),
				Action:    "read",
				RequestID: fmt.Sprintf("req-%02d", idx),
				Decision:  "grant",
				Context:   []byte("probe"),
			})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent record on principal %d failed: %v", i, err)
		}
	}
	seen := make(map[string]struct{}, workers)
	for i, receipt := range receipts {
		if receipt.Duplicate {
			t.Fatalf("receipt %d folded a distinct principal: %+v", i, receipt)
		}
		if receipt.Status != impl.StatusRecorded || receipt.Hits != 1 || receipt.Bytes != 5 {
			t.Fatalf("receipt %d = %+v, want a recorded five-byte access", i, receipt)
		}
		seen[receipt.AccessID] = struct{}{}
	}
	if len(seen) != workers {
		t.Fatalf("distinct accesses = %d, want %d", len(seen), workers)
	}
	if count := a.PrincipalCount(); count != workers {
		t.Fatalf("principal count = %d, want %d", count, workers)
	}
	bucket, ok := a.PrincipalBucket("svc-00")
	if !ok || bucket.Accesses != 1 || bucket.Recorded != 1 || bucket.Bytes != 5 {
		t.Fatalf("principal bucket = %+v/%v, want one recorded five-byte access", bucket, ok)
	}
	stats := a.Stats()
	if stats.Observed != workers || stats.Created != workers || stats.Duplicates != 0 || stats.Accesses != workers {
		t.Fatalf("stats = %+v, want %d independently created accesses", stats, workers)
	}
}
