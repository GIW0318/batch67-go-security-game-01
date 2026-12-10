package task

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-ct-sth-verifier"
)

func testSTHConfig() impl.Config {
	return impl.Config{
		MaxSTHs:           16,
		MaxLogs:           8,
		MaxSignatureBytes: 64,
		BatchLimit:        8,
		RetainSuperseded:  4,
		ByteBudget:        4096,
	}
}

func verifyCTSTH(t *testing.T, v *impl.STHVerifier, log string, size uint64, timestamp int64, root, signature string) impl.Verdict {
	t.Helper()
	verdict, err := v.Verify(impl.STHInput{
		Log:       log,
		TreeSize:  size,
		Timestamp: timestamp,
		RootHash:  root,
		Signature: []byte(signature),
	})
	if err != nil {
		t.Fatalf("Verify(%s/%d/%s) failed: %v", log, size, root, err)
	}
	return verdict
}

func TestNewSTHVerifierStartsEmptyAndPurgesNothing(t *testing.T) {
	v := impl.NewSTHVerifier(testSTHConfig())
	cfg := v.Config()
	if cfg.MaxSTHs != 16 || cfg.MaxLogs != 8 || cfg.MaxSignatureBytes != 64 || cfg.BatchLimit != 8 || cfg.RetainSuperseded != 4 {
		t.Fatalf("config = %+v, want the configured bounds", cfg)
	}
	if budget := v.Budget(); budget != 4096 {
		t.Fatalf("budget = %d, want 4096", budget)
	}
	if generation := v.Generation(); generation != 1 {
		t.Fatalf("generation = %d, want 1", generation)
	}
	if ids := v.STHIDs(); len(ids) != 0 {
		t.Fatalf("tree heads = %v, want none", ids)
	}
	if logs := v.Logs(); len(logs) != 0 {
		t.Fatalf("logs = %v, want none", logs)
	}
	if count := v.STHCount(); count != 0 {
		t.Fatalf("tree head count = %d, want 0", count)
	}
	if count := v.AcceptedCount(); count != 0 {
		t.Fatalf("accepted count = %d, want 0", count)
	}
	if count := v.RejectedCount(); count != 0 {
		t.Fatalf("rejected count = %d, want 0", count)
	}
	if stats := v.Stats(); stats.STHs != 0 || stats.Bytes != 0 || stats.Checked != 0 {
		t.Fatalf("stats = %+v, want zero activity", stats)
	}
	result, err := v.PurgeSuperseded(0)
	if err != nil {
		t.Fatalf("PurgeSuperseded(0) on an empty verifier failed: %v", err)
	}
	if result.Dropped != 0 || result.Bytes != 0 {
		t.Fatalf("empty purge result = %+v, want nothing dropped", result)
	}
}

func TestConfigureRejectsNonPositiveBounds(t *testing.T) {
	v := impl.NewSTHVerifier(testSTHConfig())
	noSTHs := testSTHConfig()
	noSTHs.MaxSTHs = 0
	if err := v.Configure(noSTHs); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero sth limit error = %v, want ErrInvalidInput", err)
	}
	noLogs := testSTHConfig()
	noLogs.MaxLogs = 0
	if err := v.Configure(noLogs); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero log limit error = %v, want ErrInvalidInput", err)
	}
	noSignature := testSTHConfig()
	noSignature.MaxSignatureBytes = 0
	if err := v.Configure(noSignature); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero signature limit error = %v, want ErrInvalidInput", err)
	}
	noBatch := testSTHConfig()
	noBatch.BatchLimit = 0
	if err := v.Configure(noBatch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero batch limit error = %v, want ErrInvalidInput", err)
	}
	noBudget := testSTHConfig()
	noBudget.ByteBudget = 0
	if err := v.Configure(noBudget); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if cfg := v.Config(); cfg.MaxSTHs != 16 || cfg.MaxLogs != 8 {
		t.Fatalf("config after rejected updates = %+v, want the original bounds", cfg)
	}
	good := testSTHConfig()
	good.MaxSTHs = 32
	good.MaxLogs = 16
	good.ByteBudget = 8192
	if err := v.Configure(good); err != nil {
		t.Fatalf("Configure(good) failed: %v", err)
	}
	if cfg := v.Config(); cfg.MaxSTHs != 32 || cfg.MaxLogs != 16 {
		t.Fatalf("config after accepted update = %+v, want 32 tree heads and 16 logs", cfg)
	}
	if budget := v.Budget(); budget != 8192 {
		t.Fatalf("budget after accepted update = %d, want 8192", budget)
	}
}

func TestSetBudgetAndRetentionValidateBounds(t *testing.T) {
	v := impl.NewSTHVerifier(testSTHConfig())
	if err := v.SetBudget(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if err := v.SetBudget(-8); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("negative budget error = %v, want ErrInvalidInput", err)
	}
	if err := v.SetBudget(2048); err != nil {
		t.Fatalf("SetBudget(2048) failed: %v", err)
	}
	if budget := v.Budget(); budget != 2048 {
		t.Fatalf("budget = %d, want 2048", budget)
	}
	if err := v.SetRetention(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero retention error = %v, want ErrInvalidInput", err)
	}
	if err := v.SetRetention(6); err != nil {
		t.Fatalf("SetRetention(6) failed: %v", err)
	}
	if cfg := v.Config(); cfg.RetainSuperseded != 6 {
		t.Fatalf("retention = %d, want 6", cfg.RetainSuperseded)
	}
	if bytes := v.Bytes(); bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0", bytes)
	}
}

func TestVerifyAcceptsFirstSTHAndSetsHighWater(t *testing.T) {
	v := impl.NewSTHVerifier(testSTHConfig())
	verdict := verifyCTSTH(t, v, "ct-log-a", 100, 1700000000, "root-aa", "sig1")
	if verdict.STHID == "" {
		t.Fatal("verdict carried no tree head identifier")
	}
	if !verdict.Accepted || verdict.Duplicate || verdict.Status != impl.StatusVerified || verdict.Reason != "" {
		t.Fatalf("verdict = %+v, want one freshly accepted tree head", verdict)
	}
	if verdict.TreeSize != 100 || verdict.HighWater != 100 || verdict.Hits != 1 || verdict.Logs != 1 || verdict.Bytes != 4 {
		t.Fatalf("verdict = %+v, want size 100, high water 100, one hit, one log and four bytes", verdict)
	}
	sth, ok := v.STH(verdict.STHID)
	if !ok {
		t.Fatal("verified tree head is not retrievable")
	}
	if sth.Log != "ct-log-a" || sth.TreeSize != 100 || sth.Timestamp != 1700000000 || sth.RootHash != "root-aa" {
		t.Fatalf("tree head source = %+v, want ct-log-a/100/root-aa", sth)
	}
	if sth.Status != impl.StatusVerified || sth.Hits != 1 || sth.Bytes != 4 {
		t.Fatalf("tree head = %+v, want verified with one hit and four bytes", sth)
	}
	if ids := v.STHIDs(); len(ids) != 1 || ids[0] != verdict.STHID {
		t.Fatalf("tree head ids = %v, want exactly %q", ids, verdict.STHID)
	}
	if count := v.STHCount(); count != 1 {
		t.Fatalf("tree head count = %d, want 1", count)
	}
	if count := v.LogCount(); count != 1 {
		t.Fatalf("log count = %d, want 1", count)
	}
	if high, ok := v.HighWater("ct-log-a"); !ok || high != 100 {
		t.Fatalf("high water = %d/%v, want 100/true", high, ok)
	}
	bucket, ok := v.LogBucket("ct-log-a")
	if !ok {
		t.Fatal("log bucket ct-log-a is missing")
	}
	if bucket.STHs != 1 || bucket.Rejected != 0 || bucket.HighWater != 100 || bucket.Bytes != 4 {
		t.Fatalf("log bucket = %+v, want one accepted tree head at high water 100", bucket)
	}
	if bytes := v.Bytes(); bytes != 4 {
		t.Fatalf("retained bytes = %d, want 4", bytes)
	}
	stats := v.Stats()
	if stats.STHs != 1 || stats.Checked != 1 || stats.Accepted != 1 || stats.Duplicates != 0 || stats.Stale != 0 || stats.Equivocations != 0 || stats.Logs != 1 || stats.Bytes != 4 {
		t.Fatalf("stats = %+v, want one accepted check with four bytes", stats)
	}
}

func TestVerifyBatchTracksMultipleLogs(t *testing.T) {
	v := impl.NewSTHVerifier(testSTHConfig())
	result, err := v.VerifyBatch([]impl.STHInput{
		{Log: "ct-log-a", TreeSize: 100, Timestamp: 1700000000, RootHash: "root-aa", Signature: []byte("sig1")},
		{Log: "ct-log-a", TreeSize: 200, Timestamp: 1700000100, RootHash: "root-bb", Signature: []byte("sig1")},
		{Log: "ct-log-b", TreeSize: 50, Timestamp: 1700000200, RootHash: "root-cc", Signature: []byte("sig2")},
	})
	if err != nil {
		t.Fatalf("VerifyBatch failed: %v", err)
	}
	if result.Submitted != 3 || result.Accepted != 3 || result.Duplicates != 0 || result.Rejected != 0 {
		t.Fatalf("batch result = %+v, want three accepted checks", result)
	}
	if result.STHs != 3 || len(result.Receipts) != 3 {
		t.Fatalf("batch result = %+v, want three receipts for three tree heads", result)
	}
	if ids := v.STHIDs(); len(ids) != 3 {
		t.Fatalf("tree head ids = %v, want three entries", ids)
	}
	if logs := v.Logs(); len(logs) != 2 || logs[0] != "ct-log-a" || logs[1] != "ct-log-b" {
		t.Fatalf("logs = %v, want [ct-log-a ct-log-b]", logs)
	}
	bucket, ok := v.LogBucket("ct-log-a")
	if !ok {
		t.Fatal("log bucket ct-log-a is missing")
	}
	if bucket.STHs != 2 || bucket.Rejected != 0 || bucket.HighWater != 200 || bucket.Bytes != 8 {
		t.Fatalf("log bucket = %+v, want two tree heads at high water 200", bucket)
	}
	if ids := v.LogSTHIDs("ct-log-a"); len(ids) != 2 {
		t.Fatalf("log tree head ids = %v, want two entries", ids)
	}
	if count := v.STHCount(); count != 3 {
		t.Fatalf("tree head count = %d, want 3", count)
	}
	if bytes := v.Bytes(); bytes != 12 {
		t.Fatalf("retained bytes = %d, want 12", bytes)
	}
	stats := v.Stats()
	if stats.Batches != 1 || stats.Checked != 3 || stats.Accepted != 3 || stats.Logs != 2 || stats.Bytes != 12 {
		t.Fatalf("stats = %+v, want one batch with three accepted checks", stats)
	}
}

func TestLookupFoldsRepeatSTHIntoSameEntry(t *testing.T) {
	v := impl.NewSTHVerifier(testSTHConfig())
	first := verifyCTSTH(t, v, "ct-log-a", 100, 1700000000, "root-aa", "sig1")
	second := verifyCTSTH(t, v, "ct-log-a", 100, 1700000900, "root-aa", "sig1")
	if second.STHID != first.STHID {
		t.Fatalf("repeat tree head produced %q, want the tracked %q", second.STHID, first.STHID)
	}
	if !second.Duplicate || !second.Accepted || second.Hits != 2 || second.Bytes != 4 || second.HighWater != 100 {
		t.Fatalf("repeat verdict = %+v, want a duplicate with two hits and four bytes", second)
	}
	sth, ok := v.Lookup("ct-log-a", 100, "root-aa")
	if !ok {
		t.Fatal("lookup by log, size and root found nothing")
	}
	if sth.ID != first.STHID || sth.Timestamp != 1700000000 || sth.Hits != 2 || sth.Bytes != 4 {
		t.Fatalf("folded tree head = %+v, want the first observation kept with two hits", sth)
	}
	if _, ok := v.Lookup("ct-log-a", 100, "root-other"); ok {
		t.Fatal("lookup of a different root at the same size succeeded")
	}
	if count := v.STHCount(); count != 1 {
		t.Fatalf("tree head count = %d, want 1", count)
	}
	if count := v.AcceptedCount(); count != 1 {
		t.Fatalf("accepted count = %d, want 1", count)
	}
	bucket, ok := v.LogBucket("ct-log-a")
	if !ok || bucket.STHs != 1 || bucket.Bytes != 4 {
		t.Fatalf("log bucket = %+v/%v, want one four-byte tree head", bucket, ok)
	}
	stats := v.Stats()
	if stats.Checked != 2 || stats.Accepted != 1 || stats.Duplicates != 1 {
		t.Fatalf("stats = %+v, want two checks folded into one acceptance", stats)
	}
}

func TestVerifyRejectsStaleAndEquivocatingSTH(t *testing.T) {
	v := impl.NewSTHVerifier(testSTHConfig())
	verifyCTSTH(t, v, "ct-log-a", 300, 1700000000, "root-ccc", "sig1")
	stale := verifyCTSTH(t, v, "ct-log-a", 200, 1700000100, "root-bbb", "sig1")
	if stale.Accepted || stale.STHID != "" || stale.Reason != "stale" {
		t.Fatalf("stale verdict = %+v, want a rejected stale tree head", stale)
	}
	if stale.TreeSize != 200 || stale.HighWater != 300 {
		t.Fatalf("stale verdict = %+v, want size 200 against high water 300", stale)
	}
	if count := v.RejectedCount(); count != 1 {
		t.Fatalf("rejected count = %d, want 1", count)
	}
	equivocation := verifyCTSTH(t, v, "ct-log-a", 300, 1700000200, "root-ddd", "sig1")
	if equivocation.Accepted || equivocation.STHID != "" || equivocation.Reason != "equivocation" {
		t.Fatalf("equivocation verdict = %+v, want a rejected equivocating tree head", equivocation)
	}
	if equivocation.HighWater != 300 {
		t.Fatalf("equivocation high water = %d, want 300", equivocation.HighWater)
	}
	if count := v.RejectedCount(); count != 2 {
		t.Fatalf("rejected count = %d, want 2", count)
	}
	if count := v.STHCount(); count != 1 {
		t.Fatalf("tree head count = %d, want 1", count)
	}
	bucket, ok := v.LogBucket("ct-log-a")
	if !ok || bucket.STHs != 1 || bucket.Rejected != 2 || bucket.HighWater != 300 {
		t.Fatalf("log bucket = %+v/%v, want one tree head with two rejections at high water 300", bucket, ok)
	}
	if _, ok := v.Lookup("ct-log-a", 300, "root-ddd"); ok {
		t.Fatal("equivocating tree head was tracked")
	}
	if _, ok := v.Lookup("ct-log-a", 200, "root-bbb"); ok {
		t.Fatal("stale tree head was tracked")
	}
	stats := v.Stats()
	if stats.Checked != 3 || stats.Accepted != 1 || stats.Stale != 1 || stats.Equivocations != 1 {
		t.Fatalf("stats = %+v, want one acceptance, one stale and one equivocation", stats)
	}
}

func TestPurgeSupersededKeepsNewestPerLog(t *testing.T) {
	v := impl.NewSTHVerifier(testSTHConfig())
	verifyCTSTH(t, v, "ct-log-a", 100, 1700000000, "root-aa", "sig1")
	verifyCTSTH(t, v, "ct-log-a", 200, 1700000100, "root-bb", "sig1")
	verifyCTSTH(t, v, "ct-log-a", 300, 1700000200, "root-cc", "sig1")
	verifyCTSTH(t, v, "ct-log-b", 50, 1700000300, "root-dd", "sig2")
	if bytes := v.Bytes(); bytes != 16 {
		t.Fatalf("retained bytes = %d, want 16", bytes)
	}
	result, err := v.PurgeSuperseded(1)
	if err != nil {
		t.Fatalf("PurgeSuperseded(1) failed: %v", err)
	}
	if result.Dropped != 2 || result.Bytes != 8 {
		t.Fatalf("purge result = %+v, want two tree heads and eight bytes dropped", result)
	}
	if count := v.STHCount(); count != 2 {
		t.Fatalf("tree head count = %d, want 2", count)
	}
	if bytes := v.Bytes(); bytes != 8 {
		t.Fatalf("retained bytes = %d, want 8", bytes)
	}
	if high, ok := v.HighWater("ct-log-a"); !ok || high != 300 {
		t.Fatalf("high water = %d/%v, want 300/true", high, ok)
	}
	bucket, ok := v.LogBucket("ct-log-a")
	if !ok || bucket.STHs != 1 || bucket.HighWater != 300 || bucket.Bytes != 4 {
		t.Fatalf("log bucket = %+v/%v, want one tree head at high water 300", bucket, ok)
	}
	if bucket, ok := v.LogBucket("ct-log-b"); !ok || bucket.STHs != 1 || bucket.Bytes != 4 {
		t.Fatalf("log bucket = %+v/%v, want the log-b tree head kept", bucket, ok)
	}
	if stats := v.Stats(); stats.Purged != 2 {
		t.Fatalf("purged count = %d, want 2", stats.Purged)
	}
	result, err = v.PurgeSuperseded(0)
	if err != nil {
		t.Fatalf("PurgeSuperseded(0) failed: %v", err)
	}
	if result.Dropped != 2 || result.Bytes != 8 {
		t.Fatalf("second purge result = %+v, want two tree heads and eight bytes dropped", result)
	}
	if count := v.STHCount(); count != 0 {
		t.Fatalf("tree head count = %d, want 0", count)
	}
	if bytes := v.Bytes(); bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0", bytes)
	}
	if count := v.LogCount(); count != 2 {
		t.Fatalf("log count = %d, want 2 with the high water retained", count)
	}
	if high, ok := v.HighWater("ct-log-a"); !ok || high != 300 {
		t.Fatalf("high water after purge = %d/%v, want 300/true", high, ok)
	}
	if stats := v.Stats(); stats.Purged != 4 {
		t.Fatalf("purged count = %d, want 4", stats.Purged)
	}
}

func TestVerifyRejectsIncompleteSource(t *testing.T) {
	v := impl.NewSTHVerifier(testSTHConfig())
	inputs := []impl.STHInput{
		{Log: "", TreeSize: 100, Timestamp: 1700000000, RootHash: "root-aa", Signature: []byte("sig")},
		{Log: "ct-log-a", TreeSize: 0, Timestamp: 1700000000, RootHash: "root-aa", Signature: []byte("sig")},
		{Log: "ct-log-a", TreeSize: 100, Timestamp: 0, RootHash: "root-aa", Signature: []byte("sig")},
		{Log: "ct-log-a", TreeSize: 100, Timestamp: 1700000000, RootHash: "", Signature: []byte("sig")},
		{Log: "ct-log-a", TreeSize: 100, Timestamp: 1700000000, RootHash: "root-aa", Signature: nil},
	}
	for _, input := range inputs {
		if _, err := v.Verify(input); !errors.Is(err, impl.ErrInvalidInput) {
			t.Fatalf("incomplete source %+v error = %v, want ErrInvalidInput", input, err)
		}
	}
	if ids := v.STHIDs(); len(ids) != 0 {
		t.Fatalf("tree head ids = %v, want none after rejected sources", ids)
	}
	if stats := v.Stats(); stats.Checked != 0 || stats.STHs != 0 || stats.Bytes != 0 {
		t.Fatalf("stats = %+v, want no activity after rejected sources", stats)
	}
}

func TestVerifyRejectsOversizedSignatureAndBatch(t *testing.T) {
	v := impl.NewSTHVerifier(testSTHConfig())
	oversized := strings.Repeat("s", 65)
	if _, err := v.Verify(impl.STHInput{
		Log: "ct-log-a", TreeSize: 100, Timestamp: 1700000000, RootHash: "root-aa", Signature: []byte(oversized),
	}); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized signature error = %v, want ErrInvalidInput", err)
	}
	if bytes := v.Bytes(); bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0 after oversized signature", bytes)
	}
	batch := make([]impl.STHInput, 9)
	for i := range batch {
		batch[i] = impl.STHInput{
			Log:       fmt.Sprintf("ct-log-%02d", i),
			TreeSize:  uint64(100 + i),
			Timestamp: 1700000000,
			RootHash:  "root-batch",
			Signature: []byte("sig"),
		}
	}
	if _, err := v.VerifyBatch(batch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized batch error = %v, want ErrInvalidInput", err)
	}
	if stats := v.Stats(); stats.Batches != 0 || stats.Checked != 0 {
		t.Fatalf("stats = %+v, want no batch activity after rejection", stats)
	}
	exact := strings.Repeat("s", 64)
	verdict := verifyCTSTH(t, v, "ct-log-a", 100, 1700000000, "root-aa", exact)
	if verdict.Bytes != 64 || v.Bytes() != 64 {
		t.Fatalf("verdict/bytes = %d/%d, want 64/64", verdict.Bytes, v.Bytes())
	}
}

func TestUnknownSTHOperationsRejected(t *testing.T) {
	v := impl.NewSTHVerifier(testSTHConfig())
	if _, ok := v.STH("S-missing"); ok {
		t.Fatal("missing tree head is retrievable")
	}
	if _, ok := v.Lookup("ghost", 1, "root"); ok {
		t.Fatal("lookup of an unknown source succeeded")
	}
	if _, ok := v.LogBucket("ghost"); ok {
		t.Fatal("unknown log bucket is visible")
	}
	if _, ok := v.HighWater("ghost"); ok {
		t.Fatal("unknown log high water is visible")
	}
	if _, err := v.DropLog(""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty log drop error = %v, want ErrInvalidInput", err)
	}
	if _, err := v.DropLog("ghost"); !errors.Is(err, impl.ErrLogMissing) {
		t.Fatalf("unknown log drop error = %v, want ErrLogMissing", err)
	}
	if _, err := v.PurgeSuperseded(-1); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("negative purge error = %v, want ErrInvalidInput", err)
	}
	if count := v.STHCount(); count != 0 {
		t.Fatalf("tree head count = %d, want 0 after rejected operations", count)
	}
	if count := v.LogCount(); count != 0 {
		t.Fatalf("log count = %d, want 0 after rejected operations", count)
	}
}

func TestSTHQuotaStopsExtraEntries(t *testing.T) {
	cfg := testSTHConfig()
	cfg.MaxSTHs = 3
	v := impl.NewSTHVerifier(cfg)
	verifyCTSTH(t, v, "ct-log-a", 100, 1700000000, "root-aa", "sig1")
	verifyCTSTH(t, v, "ct-log-a", 200, 1700000100, "root-bb", "sig1")
	verifyCTSTH(t, v, "ct-log-a", 300, 1700000200, "root-cc", "sig1")
	if count := v.STHCount(); count != 3 {
		t.Fatalf("tree head count = %d, want 3", count)
	}
	_, err := v.Verify(impl.STHInput{
		Log: "ct-log-a", TreeSize: 400, Timestamp: 1700000300, RootHash: "root-dd", Signature: []byte("sig1"),
	})
	if !errors.Is(err, impl.ErrSTHQuota) {
		t.Fatalf("over-quota verify error = %v, want ErrSTHQuota", err)
	}
	if ids := v.STHIDs(); len(ids) != 3 {
		t.Fatalf("tree head ids = %v, want three entries", ids)
	}
	stats := v.Stats()
	if stats.STHs != 3 || stats.Accepted != 3 || stats.Bytes != 12 {
		t.Fatalf("stats = %+v, want three tree heads with twelve bytes", stats)
	}
}

func TestByteBudgetStopsExtraSignatures(t *testing.T) {
	cfg := testSTHConfig()
	cfg.ByteBudget = 100
	v := impl.NewSTHVerifier(cfg)
	first := verifyCTSTH(t, v, "ct-log-a", 100, 1700000000, "root-aa", strings.Repeat("a", 40))
	if bytes := v.Bytes(); bytes != 40 {
		t.Fatalf("retained bytes = %d, want 40", bytes)
	}
	verifyCTSTH(t, v, "ct-log-a", 200, 1700000100, "root-bb", strings.Repeat("b", 40))
	if bytes := v.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes = %d, want 80", bytes)
	}
	_, err := v.Verify(impl.STHInput{
		Log: "ct-log-a", TreeSize: 300, Timestamp: 1700000200, RootHash: "root-cc", Signature: []byte(strings.Repeat("c", 40)),
	})
	if !errors.Is(err, impl.ErrByteBudget) {
		t.Fatalf("over-budget verify error = %v, want ErrByteBudget", err)
	}
	if bytes := v.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after rejection = %d, want 80", bytes)
	}
	if count := v.STHCount(); count != 2 {
		t.Fatalf("tree head count = %d, want 2", count)
	}
	repeat := verifyCTSTH(t, v, "ct-log-a", 100, 1700000000, "root-aa", strings.Repeat("z", 40))
	if !repeat.Duplicate || repeat.Hits != 2 || repeat.STHID != first.STHID {
		t.Fatalf("repeat verdict = %+v, want a duplicate of the first tree head", repeat)
	}
	if bytes := v.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after repeat = %d, want 80", bytes)
	}
	stats := v.Stats()
	if stats.Duplicates != 1 || stats.STHs != 2 || stats.Bytes != 80 {
		t.Fatalf("stats = %+v, want two tree heads, one duplicate and eighty bytes", stats)
	}
}

func TestSnapshotRoundTripKeepsSTHs(t *testing.T) {
	v := impl.NewSTHVerifier(testSTHConfig())
	a := verifyCTSTH(t, v, "ct-log-a", 100, 1700000000, "root-aa", "sig1")
	b := verifyCTSTH(t, v, "ct-log-a", 200, 1700000100, "root-bb", "sig1")
	verifyCTSTH(t, v, "ct-log-b", 50, 1700000200, "root-cc", "sig2")
	if _, err := v.Checkpoint(); err != nil {
		t.Fatalf("Checkpoint failed: %v", err)
	}
	data, err := v.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	broken := impl.NewSTHVerifier(testSTHConfig())
	if err := broken.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrCorruptSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrCorruptSnapshot", err)
	}
	if ids := broken.STHIDs(); len(ids) != 0 {
		t.Fatalf("tree head ids after rejected snapshot = %v, want none", ids)
	}
	next := impl.NewSTHVerifier(testSTHConfig())
	if err := next.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if generation := next.Generation(); generation != 2 {
		t.Fatalf("generation after restore = %d, want 2", generation)
	}
	if cfg := next.Config(); cfg.MaxSTHs != 16 || cfg.RetainSuperseded != 4 {
		t.Fatalf("config after restore = %+v, want the snapshot bounds", cfg)
	}
	if count := next.STHCount(); count != 3 {
		t.Fatalf("tree head count after restore = %d, want 3", count)
	}
	if count := next.LogCount(); count != 2 {
		t.Fatalf("log count after restore = %d, want 2", count)
	}
	if bytes := next.Bytes(); bytes != 12 {
		t.Fatalf("retained bytes after restore = %d, want 12", bytes)
	}
	if high, ok := next.HighWater("ct-log-a"); !ok || high != 200 {
		t.Fatalf("high water after restore = %d/%v, want 200/true", high, ok)
	}
	sth, ok := next.STH(a.STHID)
	if !ok || sth.Log != "ct-log-a" || sth.TreeSize != 100 || sth.Status != impl.StatusVerified || sth.Hits != 1 {
		t.Fatalf("restored tree head = %+v/%v, want ct-log-a/100/verified", sth, ok)
	}
	bucket, ok := next.LogBucket("ct-log-a")
	if !ok || bucket.STHs != 2 || bucket.HighWater != 200 || bucket.Bytes != 8 {
		t.Fatalf("log bucket after restore = %+v/%v, want two tree heads at high water 200", bucket, ok)
	}
	repeat := verifyCTSTH(t, next, "ct-log-a", 100, 1700000000, "root-aa", "sig1")
	if !repeat.Duplicate || repeat.STHID != a.STHID || repeat.Hits != 2 {
		t.Fatalf("repeat after restore = %+v, want the restored tree head with two hits", repeat)
	}
	advanced := verifyCTSTH(t, next, "ct-log-a", 300, 1700000300, "root-dd", "sig1")
	if !advanced.Accepted || advanced.HighWater != 300 {
		t.Fatalf("advanced verdict = %+v, want a fresh acceptance at high water 300", advanced)
	}
	if bytes := next.Bytes(); bytes != 16 {
		t.Fatalf("retained bytes after resume = %d, want 16", bytes)
	}
	if count := next.STHCount(); count != 4 {
		t.Fatalf("tree head count after resume = %d, want 4", count)
	}
	if b.STHID == advanced.STHID {
		t.Fatalf("advanced tree head reused %q, want a new identifier", b.STHID)
	}
}

func TestConcurrentVerifyDistinctSTHs(t *testing.T) {
	v := impl.NewSTHVerifier(testSTHConfig())
	const workers = 8
	verdicts := make([]impl.Verdict, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			verdicts[idx], errs[idx] = v.Verify(impl.STHInput{
				Log:       fmt.Sprintf("ct-log-%02d", idx),
				TreeSize:  100,
				Timestamp: 1700000000,
				RootHash:  "root-probe",
				Signature: []byte("probe"),
			})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent verify on log %d failed: %v", i, err)
		}
	}
	seen := make(map[string]struct{}, workers)
	for i, verdict := range verdicts {
		if verdict.Duplicate {
			t.Fatalf("verdict %d folded a distinct log: %+v", i, verdict)
		}
		if !verdict.Accepted || verdict.Status != impl.StatusVerified || verdict.Hits != 1 || verdict.Bytes != 5 {
			t.Fatalf("verdict %d = %+v, want a verified five-byte tree head", i, verdict)
		}
		seen[verdict.STHID] = struct{}{}
	}
	if len(seen) != workers {
		t.Fatalf("distinct tree heads = %d, want %d", len(seen), workers)
	}
	if count := v.STHCount(); count != workers {
		t.Fatalf("tree head count = %d, want %d", count, workers)
	}
	if count := v.LogCount(); count != workers {
		t.Fatalf("log count = %d, want %d", count, workers)
	}
	if bytes := v.Bytes(); bytes != 5*workers {
		t.Fatalf("retained bytes = %d, want %d", bytes, 5*workers)
	}
	stats := v.Stats()
	if stats.Checked != workers || stats.Accepted != workers || stats.Duplicates != 0 || stats.Logs != workers {
		t.Fatalf("stats = %+v, want %d independently accepted checks", stats, workers)
	}
}
