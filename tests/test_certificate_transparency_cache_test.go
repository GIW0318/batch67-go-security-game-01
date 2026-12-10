package task

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-certificate-transparency-cache"
)

func testCTConfig() impl.Config {
	return impl.Config{
		MaxEntries:        16,
		MaxDomains:        8,
		MaxEntryBytes:     64,
		BatchLimit:        8,
		RetainQuarantined: 4,
		ByteBudget:        4096,
	}
}

func recordCTEntry(t *testing.T, c *impl.CertificateTransparencyCache, logID string, index uint64, domain, issuer, leaf string) impl.RecordReceipt {
	t.Helper()
	receipt, err := c.Record(impl.EntryInput{
		LogID:  logID,
		Index:  index,
		Domain: domain,
		Issuer: issuer,
		Leaf:   []byte(leaf),
	})
	if err != nil {
		t.Fatalf("Record(%s/%d/%s) failed: %v", logID, index, domain, err)
	}
	return receipt
}

func TestNewCTCacheStartsEmptyAndPurgesNothing(t *testing.T) {
	c := impl.NewCertificateTransparencyCache(testCTConfig())
	cfg := c.Config()
	if cfg.MaxEntries != 16 || cfg.MaxDomains != 8 || cfg.BatchLimit != 8 || cfg.RetainQuarantined != 4 {
		t.Fatalf("config = %+v, want the configured bounds", cfg)
	}
	if budget := c.Budget(); budget != 4096 {
		t.Fatalf("budget = %d, want 4096", budget)
	}
	if generation := c.Generation(); generation != 1 {
		t.Fatalf("generation = %d, want 1", generation)
	}
	if ids := c.EntryIDs(); len(ids) != 0 {
		t.Fatalf("entries = %v, want none", ids)
	}
	if domains := c.Domains(); len(domains) != 0 {
		t.Fatalf("domains = %v, want none", domains)
	}
	if entries, domains := c.EntryCount(), c.DomainCount(); entries != 0 || domains != 0 {
		t.Fatalf("entry/domain counts = %d/%d, want 0/0", entries, domains)
	}
	if accepted, quarantined := c.AcceptedCount(), c.QuarantinedCount(); accepted != 0 || quarantined != 0 {
		t.Fatalf("accepted/quarantined = %d/%d, want 0/0", accepted, quarantined)
	}
	if stats := c.Stats(); stats.Entries != 0 || stats.Bytes != 0 || stats.Added != 0 {
		t.Fatalf("stats = %+v, want zero activity", stats)
	}
	result, err := c.PurgeQuarantined(0)
	if err != nil {
		t.Fatalf("PurgeQuarantined(0) on an empty cache failed: %v", err)
	}
	if result.Dropped != 0 || result.Bytes != 0 {
		t.Fatalf("empty purge result = %+v, want nothing dropped", result)
	}
}

func TestConfigureRejectsNonPositiveBounds(t *testing.T) {
	c := impl.NewCertificateTransparencyCache(testCTConfig())
	noEntries := testCTConfig()
	noEntries.MaxEntries = 0
	if err := c.Configure(noEntries); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero entries error = %v, want ErrInvalidInput", err)
	}
	noDomains := testCTConfig()
	noDomains.MaxDomains = 0
	if err := c.Configure(noDomains); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero domains error = %v, want ErrInvalidInput", err)
	}
	noLeaf := testCTConfig()
	noLeaf.MaxEntryBytes = 0
	if err := c.Configure(noLeaf); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero entry limit error = %v, want ErrInvalidInput", err)
	}
	noBatch := testCTConfig()
	noBatch.BatchLimit = 0
	if err := c.Configure(noBatch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero batch limit error = %v, want ErrInvalidInput", err)
	}
	noBudget := testCTConfig()
	noBudget.ByteBudget = 0
	if err := c.Configure(noBudget); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if cfg := c.Config(); cfg.MaxEntries != 16 || cfg.MaxDomains != 8 {
		t.Fatalf("config after rejected updates = %+v, want the original bounds", cfg)
	}
	good := testCTConfig()
	good.MaxEntries = 32
	good.MaxDomains = 16
	good.ByteBudget = 8192
	if err := c.Configure(good); err != nil {
		t.Fatalf("Configure(good) failed: %v", err)
	}
	if cfg := c.Config(); cfg.MaxEntries != 32 || cfg.MaxDomains != 16 {
		t.Fatalf("config after accepted update = %+v, want 32 entries and 16 domains", cfg)
	}
	if budget := c.Budget(); budget != 8192 {
		t.Fatalf("budget after accepted update = %d, want 8192", budget)
	}
}

func TestSetBudgetAndRetentionValidateBounds(t *testing.T) {
	c := impl.NewCertificateTransparencyCache(testCTConfig())
	if err := c.SetBudget(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if err := c.SetBudget(-8); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("negative budget error = %v, want ErrInvalidInput", err)
	}
	if err := c.SetBudget(2048); err != nil {
		t.Fatalf("SetBudget(2048) failed: %v", err)
	}
	if budget := c.Budget(); budget != 2048 {
		t.Fatalf("budget = %d, want 2048", budget)
	}
	if err := c.SetRetention(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero retention error = %v, want ErrInvalidInput", err)
	}
	if err := c.SetRetention(6); err != nil {
		t.Fatalf("SetRetention(6) failed: %v", err)
	}
	if cfg := c.Config(); cfg.RetainQuarantined != 6 {
		t.Fatalf("retention = %d, want 6", cfg.RetainQuarantined)
	}
	if stats := c.Stats(); stats.Bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0", stats.Bytes)
	}
}

func TestRecordStoresAcceptedEntry(t *testing.T) {
	c := impl.NewCertificateTransparencyCache(testCTConfig())
	receipt := recordCTEntry(t, c, "log-a", 7, "example.com", "ca-one", "leaf-a")
	if receipt.EntryID == "" {
		t.Fatal("receipt carried no entry identifier")
	}
	if receipt.Duplicate || receipt.Status != impl.StatusAccepted || receipt.Entries != 1 || receipt.Domains != 1 || receipt.Bytes != 6 {
		t.Fatalf("receipt = %+v, want one accepted six-byte entry", receipt)
	}
	entry, ok := c.Entry(receipt.EntryID)
	if !ok {
		t.Fatal("recorded entry is not retrievable")
	}
	if entry.LogID != "log-a" || entry.Index != 7 || entry.Domain != "example.com" || entry.Issuer != "ca-one" {
		t.Fatalf("entry = %+v, want log-a/7/example.com/ca-one", entry)
	}
	if entry.Status != impl.StatusAccepted || entry.Bytes != 6 {
		t.Fatalf("entry = %+v, want accepted with six bytes", entry)
	}
	if found, ok := c.Lookup("log-a", 7); !ok || found.EntryID != receipt.EntryID {
		t.Fatalf("lookup = %+v/%v, want %q", found, ok, receipt.EntryID)
	}
	if ids := c.EntryIDs(); len(ids) != 1 || ids[0] != receipt.EntryID {
		t.Fatalf("entry ids = %v, want exactly %q", ids, receipt.EntryID)
	}
	if domains := c.Domains(); len(domains) != 1 || domains[0] != "example.com" {
		t.Fatalf("domains = %v, want [example.com]", domains)
	}
	bucket, ok := c.DomainBucket("example.com")
	if !ok || bucket.Entries != 1 || bucket.Quarantined != 0 || bucket.Bytes != 6 {
		t.Fatalf("domain bucket = %+v/%v, want one accepted entry with six bytes", bucket, ok)
	}
	if accepted, quarantined := c.AcceptedCount(), c.QuarantinedCount(); accepted != 1 || quarantined != 0 {
		t.Fatalf("accepted/quarantined = %d/%d, want 1/0", accepted, quarantined)
	}
	if bytes := c.Bytes(); bytes != 6 {
		t.Fatalf("retained bytes = %d, want 6", bytes)
	}
	stats := c.Stats()
	if stats.Entries != 1 || stats.Recorded != 1 || stats.Added != 1 || stats.Duplicates != 0 || stats.Bytes != 6 || stats.Domains != 1 {
		t.Fatalf("stats = %+v, want one accepted entry with six bytes", stats)
	}
}

func TestRecordBatchAddsDistinctEntries(t *testing.T) {
	c := impl.NewCertificateTransparencyCache(testCTConfig())
	result, err := c.RecordBatch([]impl.EntryInput{
		{LogID: "log-a", Index: 1, Domain: "example.com", Issuer: "ca-one", Leaf: []byte("aaaa")},
		{LogID: "log-b", Index: 2, Domain: "example.com", Issuer: "ca-two", Leaf: []byte("bb")},
		{LogID: "log-a", Index: 3, Domain: "api.example.com", Issuer: "ca-one", Leaf: []byte("c")},
	})
	if err != nil {
		t.Fatalf("RecordBatch failed: %v", err)
	}
	if result.Submitted != 3 || result.Added != 3 || result.Duplicates != 0 || result.Rejected != 0 {
		t.Fatalf("batch result = %+v, want three added entries", result)
	}
	if result.Entries != 3 || len(result.Receipts) != 3 {
		t.Fatalf("batch result = %+v, want three receipts for three entries", result)
	}
	if entries := c.EntryCount(); entries != 3 {
		t.Fatalf("entry count = %d, want 3", entries)
	}
	if domains := c.Domains(); len(domains) != 2 || domains[0] != "api.example.com" || domains[1] != "example.com" {
		t.Fatalf("domains = %v, want [api.example.com example.com]", domains)
	}
	bucket, ok := c.DomainBucket("example.com")
	if !ok || bucket.Entries != 2 || bucket.Quarantined != 0 || bucket.Bytes != 6 {
		t.Fatalf("domain bucket = %+v/%v, want two entries with six bytes", bucket, ok)
	}
	if ids := c.DomainEntryIDs("example.com"); len(ids) != 2 {
		t.Fatalf("domain entry ids = %v, want two entries", ids)
	}
	if bytes := c.Bytes(); bytes != 7 {
		t.Fatalf("retained bytes = %d, want 7", bytes)
	}
	stats := c.Stats()
	if stats.Batches != 1 || stats.Added != 3 || stats.Recorded != 3 || stats.Entries != 3 {
		t.Fatalf("stats = %+v, want one batch with three added entries", stats)
	}
}

func TestLookupFoldsSameLogIndex(t *testing.T) {
	c := impl.NewCertificateTransparencyCache(testCTConfig())
	first := recordCTEntry(t, c, "log-a", 7, "example.com", "ca-one", "leaf-a")
	second := recordCTEntry(t, c, "log-a", 7, "other.example", "ca-two", "different-leaf")
	if second.EntryID != first.EntryID {
		t.Fatalf("repeat log position produced %q, want the tracked %q", second.EntryID, first.EntryID)
	}
	if !second.Duplicate || second.Bytes != 6 || second.Entries != 1 {
		t.Fatalf("repeat receipt = %+v, want a duplicate with six bytes and one entry", second)
	}
	entry, ok := c.Lookup("log-a", 7)
	if !ok || entry.EntryID != first.EntryID || entry.Domain != "example.com" || entry.Issuer != "ca-one" || entry.Bytes != 6 {
		t.Fatalf("folded entry = %+v/%v, want the first observation kept", entry, ok)
	}
	if _, ok := c.DomainBucket("other.example"); ok {
		t.Fatal("folded duplicate created a domain bucket")
	}
	if ids := c.EntryIDs(); len(ids) != 1 {
		t.Fatalf("entry ids = %v, want one entry after dedup", ids)
	}
	if bytes := c.Bytes(); bytes != 6 {
		t.Fatalf("retained bytes = %d, want 6", bytes)
	}
	stats := c.Stats()
	if stats.Recorded != 2 || stats.Added != 1 || stats.Duplicates != 1 || stats.Entries != 1 {
		t.Fatalf("stats = %+v, want two records folded into one entry", stats)
	}
}

func TestQuarantineEntrySucceedsOnceThenRejects(t *testing.T) {
	c := impl.NewCertificateTransparencyCache(testCTConfig())
	receipt := recordCTEntry(t, c, "log-a", 7, "example.com", "ca-one", "leaf-a")
	verdict, err := c.Quarantine(receipt.EntryID, "precert-mismatch")
	if err != nil {
		t.Fatalf("Quarantine failed: %v", err)
	}
	if !verdict.Quarantined || verdict.Status != impl.StatusQuarantined || verdict.Reason != "precert-mismatch" || verdict.Bytes != 6 {
		t.Fatalf("verdict = %+v, want a quarantined six-byte entry with the reason", verdict)
	}
	if accepted, quarantined := c.AcceptedCount(), c.QuarantinedCount(); accepted != 0 || quarantined != 1 {
		t.Fatalf("accepted/quarantined = %d/%d, want 0/1", accepted, quarantined)
	}
	if stats := c.Stats(); stats.Quarantined != 1 {
		t.Fatalf("quarantined count = %d, want 1", stats.Quarantined)
	}
	if _, err := c.Quarantine(receipt.EntryID, "second-reason"); !errors.Is(err, impl.ErrAlreadyQuarantined) {
		t.Fatalf("second quarantine error = %v, want ErrAlreadyQuarantined", err)
	}
	entry, ok := c.Entry(receipt.EntryID)
	if !ok || entry.Status != impl.StatusQuarantined {
		t.Fatalf("entry after rejected quarantine = %+v/%v, want still quarantined", entry, ok)
	}
	bucket, ok := c.DomainBucket("example.com")
	if !ok || bucket.Entries != 1 || bucket.Quarantined != 1 || bucket.Bytes != 6 {
		t.Fatalf("domain bucket = %+v/%v, want one quarantined entry", bucket, ok)
	}
	if stats := c.Stats(); stats.Quarantined != 1 {
		t.Fatalf("quarantined count after rejected quarantine = %d, want 1", stats.Quarantined)
	}
}

func TestReleaseRestoresAcceptedEntry(t *testing.T) {
	c := impl.NewCertificateTransparencyCache(testCTConfig())
	receipt := recordCTEntry(t, c, "log-a", 7, "example.com", "ca-one", "leaf-a")
	if _, err := c.Release(receipt.EntryID); !errors.Is(err, impl.ErrNotQuarantined) {
		t.Fatalf("release of an accepted entry error = %v, want ErrNotQuarantined", err)
	}
	if _, err := c.Quarantine(receipt.EntryID, ""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty reason error = %v, want ErrInvalidInput", err)
	}
	if _, err := c.Quarantine(receipt.EntryID, "precert-mismatch"); err != nil {
		t.Fatalf("Quarantine failed: %v", err)
	}
	verdict, err := c.Release(receipt.EntryID)
	if err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if !verdict.Released || verdict.Status != impl.StatusAccepted || verdict.Reason != "" || verdict.Bytes != 6 {
		t.Fatalf("release verdict = %+v, want an accepted six-byte entry", verdict)
	}
	if accepted, quarantined := c.AcceptedCount(), c.QuarantinedCount(); accepted != 1 || quarantined != 0 {
		t.Fatalf("accepted/quarantined = %d/%d, want 1/0", accepted, quarantined)
	}
	if stats := c.Stats(); stats.Released != 1 || stats.Quarantined != 1 {
		t.Fatalf("stats = %+v, want one quarantine and one release", stats)
	}
}

func TestRecordRejectsIncompleteEntry(t *testing.T) {
	c := impl.NewCertificateTransparencyCache(testCTConfig())
	inputs := []impl.EntryInput{
		{LogID: "", Index: 1, Domain: "example.com", Issuer: "ca-one", Leaf: []byte("x")},
		{LogID: "log-a", Index: 1, Domain: "", Issuer: "ca-one", Leaf: []byte("x")},
		{LogID: "log-a", Index: 1, Domain: "example.com", Issuer: "", Leaf: []byte("x")},
		{LogID: "log-a", Index: 1, Domain: "example.com", Issuer: "ca-one", Leaf: nil},
	}
	for _, input := range inputs {
		if _, err := c.Record(input); !errors.Is(err, impl.ErrInvalidInput) {
			t.Fatalf("incomplete entry %+v error = %v, want ErrInvalidInput", input, err)
		}
	}
	if ids := c.EntryIDs(); len(ids) != 0 {
		t.Fatalf("entry ids = %v, want none after rejected entries", ids)
	}
	if stats := c.Stats(); stats.Recorded != 0 || stats.Entries != 0 || stats.Bytes != 0 {
		t.Fatalf("stats = %+v, want no activity after rejected entries", stats)
	}
}

func TestRecordRejectsOversizedLeafAndBatch(t *testing.T) {
	c := impl.NewCertificateTransparencyCache(testCTConfig())
	oversized := make([]byte, 65)
	if _, err := c.Record(impl.EntryInput{
		LogID: "log-a", Index: 7, Domain: "example.com", Issuer: "ca-one", Leaf: oversized,
	}); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized leaf error = %v, want ErrInvalidInput", err)
	}
	if bytes := c.Bytes(); bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0 after oversized leaf", bytes)
	}
	batch := make([]impl.EntryInput, 9)
	for i := range batch {
		batch[i] = impl.EntryInput{
			LogID:  "log-a",
			Index:  uint64(i),
			Domain: fmt.Sprintf("host-%02d.example", i),
			Issuer: "ca-one",
			Leaf:   []byte("x"),
		}
	}
	if _, err := c.RecordBatch(batch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized batch error = %v, want ErrInvalidInput", err)
	}
	if stats := c.Stats(); stats.Batches != 0 || stats.Recorded != 0 {
		t.Fatalf("stats = %+v, want no batch activity after rejection", stats)
	}
	exact := make([]byte, 64)
	receipt, err := c.Record(impl.EntryInput{
		LogID: "log-a", Index: 7, Domain: "example.com", Issuer: "ca-one", Leaf: exact,
	})
	if err != nil {
		t.Fatalf("Record with exactly the leaf limit failed: %v", err)
	}
	if receipt.Bytes != 64 || c.Bytes() != 64 {
		t.Fatalf("receipt/bytes = %d/%d, want 64/64", receipt.Bytes, c.Bytes())
	}
}

func TestUnknownEntryOperationsRejected(t *testing.T) {
	c := impl.NewCertificateTransparencyCache(testCTConfig())
	if _, ok := c.Entry("CT-missing"); ok {
		t.Fatal("missing entry is retrievable")
	}
	if _, ok := c.Lookup("log-ghost", 9); ok {
		t.Fatal("lookup of an unknown log position succeeded")
	}
	if _, ok := c.DomainBucket("ghost.example"); ok {
		t.Fatal("unknown domain bucket is visible")
	}
	if _, err := c.Quarantine("", "reason"); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty entry quarantine error = %v, want ErrInvalidInput", err)
	}
	if _, err := c.Quarantine("CT-missing", "reason"); !errors.Is(err, impl.ErrEntryMissing) {
		t.Fatalf("missing quarantine error = %v, want ErrEntryMissing", err)
	}
	if _, err := c.Release("CT-missing"); !errors.Is(err, impl.ErrEntryMissing) {
		t.Fatalf("missing release error = %v, want ErrEntryMissing", err)
	}
	if _, err := c.DropDomain(""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty domain drop error = %v, want ErrInvalidInput", err)
	}
	if _, err := c.DropDomain("ghost.example"); !errors.Is(err, impl.ErrEntryMissing) {
		t.Fatalf("unknown domain drop error = %v, want ErrEntryMissing", err)
	}
	if accepted, quarantined := c.AcceptedCount(), c.QuarantinedCount(); accepted != 0 || quarantined != 0 {
		t.Fatalf("accepted/quarantined = %d/%d, want 0/0 after rejected operations", accepted, quarantined)
	}
}

func TestEntryQuotaStopsExtraEntries(t *testing.T) {
	cfg := testCTConfig()
	cfg.MaxEntries = 3
	c := impl.NewCertificateTransparencyCache(cfg)
	for i := 0; i < 3; i++ {
		recordCTEntry(t, c, "log-a", uint64(i), fmt.Sprintf("host-%02d.example", i), "ca-one", "aa")
	}
	if entries := c.EntryCount(); entries != 3 {
		t.Fatalf("entry count = %d, want 3", entries)
	}
	_, err := c.Record(impl.EntryInput{
		LogID: "log-a", Index: 9, Domain: "host-09.example", Issuer: "ca-one", Leaf: []byte("aa"),
	})
	if !errors.Is(err, impl.ErrEntryQuota) {
		t.Fatalf("over-quota record error = %v, want ErrEntryQuota", err)
	}
	if ids := c.EntryIDs(); len(ids) != 3 {
		t.Fatalf("entry ids = %v, want three entries", ids)
	}
	stats := c.Stats()
	if stats.Entries != 3 || stats.Added != 3 || stats.Bytes != 6 {
		t.Fatalf("stats = %+v, want three entries with six bytes", stats)
	}
}

func TestByteBudgetStopsExtraLeaf(t *testing.T) {
	cfg := testCTConfig()
	cfg.ByteBudget = 100
	c := impl.NewCertificateTransparencyCache(cfg)
	first := recordCTEntry(t, c, "log-a", 1, "example.com", "ca-one", strings.Repeat("a", 40))
	if bytes := c.Bytes(); bytes != 40 {
		t.Fatalf("retained bytes = %d, want 40", bytes)
	}
	recordCTEntry(t, c, "log-b", 2, "api.example.com", "ca-two", strings.Repeat("b", 40))
	if bytes := c.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes = %d, want 80", bytes)
	}
	_, err := c.Record(impl.EntryInput{
		LogID: "log-c", Index: 3, Domain: "admin.example", Issuer: "ca-one", Leaf: []byte(strings.Repeat("c", 40)),
	})
	if !errors.Is(err, impl.ErrPayloadBudget) {
		t.Fatalf("over-budget record error = %v, want ErrPayloadBudget", err)
	}
	if bytes := c.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after rejection = %d, want 80", bytes)
	}
	if entries := c.EntryCount(); entries != 2 {
		t.Fatalf("entry count = %d, want 2", entries)
	}
	repeat := recordCTEntry(t, c, "log-a", 1, "example.com", "ca-one", strings.Repeat("z", 40))
	if !repeat.Duplicate || repeat.EntryID != first.EntryID {
		t.Fatalf("repeat receipt = %+v, want a duplicate of the first entry", repeat)
	}
	if bytes := c.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after repeat = %d, want 80", bytes)
	}
	stats := c.Stats()
	if stats.Duplicates != 1 || stats.Entries != 2 || stats.Bytes != 80 {
		t.Fatalf("stats = %+v, want two entries, one duplicate and eighty bytes", stats)
	}
}

func TestSnapshotRoundTripKeepsEntries(t *testing.T) {
	c := impl.NewCertificateTransparencyCache(testCTConfig())
	a := recordCTEntry(t, c, "log-a", 1, "example.com", "ca-one", "aaaa")
	b := recordCTEntry(t, c, "log-b", 2, "api.example.com", "ca-two", "bb")
	if _, err := c.Quarantine(b.EntryID, "precert-mismatch"); err != nil {
		t.Fatalf("Quarantine failed: %v", err)
	}
	if _, err := c.Checkpoint(); err != nil {
		t.Fatalf("Checkpoint failed: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	broken := impl.NewCertificateTransparencyCache(testCTConfig())
	if err := broken.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrCorruptSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrCorruptSnapshot", err)
	}
	if ids := broken.EntryIDs(); len(ids) != 0 {
		t.Fatalf("entry ids after rejected snapshot = %v, want none", ids)
	}
	next := impl.NewCertificateTransparencyCache(testCTConfig())
	if err := next.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if generation := next.Generation(); generation != 2 {
		t.Fatalf("generation after restore = %d, want 2", generation)
	}
	if cfg := next.Config(); cfg.MaxEntries != 16 || cfg.RetainQuarantined != 4 {
		t.Fatalf("config after restore = %+v, want the snapshot bounds", cfg)
	}
	if entries, domains := next.EntryCount(), next.DomainCount(); entries != 2 || domains != 2 {
		t.Fatalf("entry/domain counts after restore = %d/%d, want 2/2", entries, domains)
	}
	if accepted, quarantined := next.AcceptedCount(), next.QuarantinedCount(); accepted != 1 || quarantined != 1 {
		t.Fatalf("accepted/quarantined after restore = %d/%d, want 1/1", accepted, quarantined)
	}
	if bytes := next.Bytes(); bytes != 6 {
		t.Fatalf("retained bytes after restore = %d, want 6", bytes)
	}
	entry, ok := next.Lookup("log-a", 1)
	if !ok || entry.EntryID != a.EntryID || entry.Domain != "example.com" || entry.Status != impl.StatusAccepted {
		t.Fatalf("restored entry = %+v/%v, want log-a accepted", entry, ok)
	}
	held, ok := next.Entry(b.EntryID)
	if !ok || held.Domain != "api.example.com" || held.Status != impl.StatusQuarantined {
		t.Fatalf("restored quarantined entry = %+v/%v, want api.example.com quarantined", held, ok)
	}
	if _, err := next.Release(b.EntryID); err != nil {
		t.Fatalf("Release after restore failed: %v", err)
	}
	repeat := recordCTEntry(t, next, "log-a", 1, "example.com", "ca-one", "zz")
	if !repeat.Duplicate || repeat.EntryID != a.EntryID || repeat.Entries != 2 {
		t.Fatalf("repeat after restore = %+v, want the restored entry", repeat)
	}
	if bytes := next.Bytes(); bytes != 6 {
		t.Fatalf("retained bytes after resume = %d, want 6", bytes)
	}
}

func TestConcurrentRecordDistinctEntries(t *testing.T) {
	c := impl.NewCertificateTransparencyCache(testCTConfig())
	const workers = 8
	receipts := make([]impl.RecordReceipt, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			receipts[idx], errs[idx] = c.Record(impl.EntryInput{
				LogID:  "log-concurrent",
				Index:  uint64(idx),
				Domain: fmt.Sprintf("host-%02d.example", idx),
				Issuer: "ca-one",
				Leaf:   []byte("probe"),
			})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent record on entry %d failed: %v", i, err)
		}
	}
	seen := make(map[string]struct{}, workers)
	for i, receipt := range receipts {
		if receipt.Duplicate {
			t.Fatalf("receipt %d folded a distinct entry: %+v", i, receipt)
		}
		if receipt.Status != impl.StatusAccepted || receipt.Bytes != 5 {
			t.Fatalf("receipt %d = %+v, want an accepted five-byte entry", i, receipt)
		}
		seen[receipt.EntryID] = struct{}{}
	}
	if len(seen) != workers {
		t.Fatalf("distinct entries = %d, want %d", len(seen), workers)
	}
	if entries := c.EntryCount(); entries != workers {
		t.Fatalf("entry count = %d, want %d", entries, workers)
	}
	if domains := c.DomainCount(); domains != workers {
		t.Fatalf("domain count = %d, want %d", domains, workers)
	}
	stats := c.Stats()
	if stats.Recorded != workers || stats.Added != workers || stats.Duplicates != 0 || stats.Entries != workers {
		t.Fatalf("stats = %+v, want %d independently added entries", stats, workers)
	}
}
