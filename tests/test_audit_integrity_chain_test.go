package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-audit-integrity-chain"
)

func auditTestConfig() impl.Config {
	return impl.Config{
		MaxShards:            8,
		MaxEntriesPerShard:   4,
		MaxEntries:           16,
		RetentionGenerations: 1,
	}
}

func mustCreateShard(t *testing.T, c *impl.AuditIntegrityChain, shardID, tenant, description string) impl.ShardRecord {
	t.Helper()
	record, err := c.CreateShard(impl.ShardSpec{ShardID: shardID, Tenant: tenant, Description: description})
	if err != nil {
		t.Fatalf("CreateShard(%q): %v", shardID, err)
	}
	return record
}

func mustAppendEntry(t *testing.T, c *impl.AuditIntegrityChain, entryID, shardID, kind, payload string) impl.EntryRecord {
	t.Helper()
	record, err := c.AppendEntry(impl.EntrySpec{EntryID: entryID, ShardID: shardID, Kind: kind, Payload: payload})
	if err != nil {
		t.Fatalf("AppendEntry(%q, %q): %v", entryID, shardID, err)
	}
	return record
}

func mustSealShard(t *testing.T, c *impl.AuditIntegrityChain, shardID string) impl.ShardRecord {
	t.Helper()
	record, err := c.SealShard(shardID)
	if err != nil {
		t.Fatalf("SealShard(%q): %v", shardID, err)
	}
	return record
}

func TestConfigureRejectsDegenerateBounds(t *testing.T) {
	c := impl.NewAuditIntegrityChain(auditTestConfig())
	if err := c.Configure(impl.Config{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	if got := c.Config(); got != auditTestConfig() {
		t.Fatalf("Config after rejected configure = %+v, want the original bounds", got)
	}
}

func TestConfigureAppliesTighterShardAndEntryLimits(t *testing.T) {
	cfg := impl.Config{
		MaxShards:            2,
		MaxEntriesPerShard:   1,
		MaxEntries:           2,
		RetentionGenerations: 1,
	}
	c := impl.NewAuditIntegrityChain(auditTestConfig())
	if err := c.Configure(cfg); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	if got := c.Config(); got != cfg {
		t.Fatalf("Config after configure = %+v, want %+v", got, cfg)
	}
	mustCreateShard(t, c, "shard-one", "alpha", "One")
	mustCreateShard(t, c, "shard-two", "alpha", "Two")
	if _, err := c.CreateShard(impl.ShardSpec{ShardID: "shard-three", Tenant: "beta", Description: "Three"}); !errors.Is(err, impl.ErrShardCapacity) {
		t.Fatalf("over-capacity shard error = %v, want ErrShardCapacity", err)
	}
	mustAppendEntry(t, c, "entry-one", "shard-one", "login", "user=alice")
	if _, err := c.AppendEntry(impl.EntrySpec{EntryID: "entry-two", ShardID: "shard-one", Kind: "login", Payload: "user=bob"}); !errors.Is(err, impl.ErrShardEntryCapacity) {
		t.Fatalf("over-capacity shard entry error = %v, want ErrShardEntryCapacity", err)
	}
	mustAppendEntry(t, c, "entry-two", "shard-two", "logout", "user=alice")
	if _, err := c.AppendEntry(impl.EntrySpec{EntryID: "entry-three", ShardID: "shard-two", Kind: "logout", Payload: "user=bob"}); !errors.Is(err, impl.ErrShardEntryCapacity) {
		t.Fatalf("over-capacity shard entry error = %v, want ErrShardEntryCapacity", err)
	}
	mustSealShard(t, c, "shard-one")
	if _, err := c.ArchiveShard("shard-one"); err != nil {
		t.Fatalf("ArchiveShard: %v", err)
	}
	mustCreateShard(t, c, "shard-three", "beta", "Three")
	mustAppendEntry(t, c, "entry-three", "shard-three", "grant", "user=carol")
	if _, err := c.AppendEntry(impl.EntrySpec{EntryID: "entry-four", ShardID: "shard-three", Kind: "grant", Payload: "user=dave"}); !errors.Is(err, impl.ErrEntryCapacity) {
		t.Fatalf("over-capacity entry error = %v, want ErrEntryCapacity", err)
	}
	if got := c.ShardCount(); got != 2 {
		t.Fatalf("ShardCount = %d, want 2", got)
	}
	if got := c.OpenShardCount(); got != 1 {
		t.Fatalf("OpenShardCount = %d, want 1", got)
	}
	if got := c.SealedShardCount(); got != 1 {
		t.Fatalf("SealedShardCount = %d, want 1", got)
	}
	if got := c.TenantCount(); got != 2 {
		t.Fatalf("TenantCount = %d, want 2", got)
	}
	if got := c.EntryCount(); got != 2 {
		t.Fatalf("EntryCount = %d, want 2", got)
	}
	stats := c.Stats()
	if stats.Shards != 2 || stats.OpenShards != 1 || stats.SealedShards != 1 || stats.Tenants != 2 || stats.Entries != 2 {
		t.Fatalf("stats = %+v, want two live shards and two entries", stats)
	}
	if stats.Created != 3 || stats.Appends != 3 || stats.Seals != 1 || stats.Archived != 1 || stats.Revision != 8 {
		t.Fatalf("stats = %+v, want three shards, three appends and one archive at revision 8", stats)
	}
}

func TestRotateGenerationStampsShardsAndEntries(t *testing.T) {
	c := impl.NewAuditIntegrityChain(auditTestConfig())
	first := mustCreateShard(t, c, "shard-first", "alpha", "First")
	if first.State != impl.ShardOpen || first.EntryCount != 0 || first.Revision != 1 || first.Generation != 1 {
		t.Fatalf("first shard = %+v, want an open shard at revision 1 generation 1", first)
	}
	firstEntry := mustAppendEntry(t, c, "entry-first", "shard-first", "login", "user=alice")
	if firstEntry.Sequence != 1 || firstEntry.Revision != 2 || firstEntry.Generation != 1 || firstEntry.Digest == "" {
		t.Fatalf("first entry = %+v, want sequence 1 at revision 2 generation 1", firstEntry)
	}
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	if got := c.Generation(); got != 2 {
		t.Fatalf("Generation = %d, want 2", got)
	}
	secondEntry := mustAppendEntry(t, c, "entry-second", "shard-first", "logout", "user=alice")
	if secondEntry.Sequence != 2 || secondEntry.Revision != 3 || secondEntry.Generation != 2 {
		t.Fatalf("second entry = %+v, want sequence 2 at revision 3 generation 2", secondEntry)
	}
	second := mustCreateShard(t, c, "shard-second", "beta", "Second")
	if second.Revision != 4 || second.Generation != 2 {
		t.Fatalf("second shard = %+v, want revision 4 at generation 2", second)
	}
	stored, ok := c.Shard("shard-first")
	if !ok || stored.Revision != 3 || stored.Generation != 1 || stored.EntryCount != 2 {
		t.Fatalf("first shard after rotation = %+v/%v, want generation 1 with two entries", stored, ok)
	}
	if got := c.Revision(); got != 4 {
		t.Fatalf("Revision = %d, want 4", got)
	}
	stats := c.Stats()
	if stats.Shards != 2 || stats.OpenShards != 2 || stats.Entries != 2 || stats.Created != 2 || stats.Appends != 2 {
		t.Fatalf("stats = %+v, want two shards with two entries", stats)
	}
	if stats.Generation != 2 || stats.Revision != 4 || stats.SealedShards != 0 || stats.Tenants != 2 {
		t.Fatalf("stats = %+v, want generation 2 at revision 4", stats)
	}
}

func TestCreateShardAndAppendEntry(t *testing.T) {
	c := impl.NewAuditIntegrityChain(auditTestConfig())
	shard := mustCreateShard(t, c, "shard-main", "alpha", "Primary audit")
	if shard.ShardID != "shard-main" || shard.Tenant != "alpha" || shard.Description != "Primary audit" || shard.State != impl.ShardOpen {
		t.Fatalf("shard = %+v, want the submitted identity in the open state", shard)
	}
	entry := mustAppendEntry(t, c, "entry-main", "shard-main", "login", "user=alice")
	if entry.EntryID != "entry-main" || entry.ShardID != "shard-main" || entry.Tenant != "alpha" {
		t.Fatalf("entry = %+v, want the submitted identity", entry)
	}
	if entry.Sequence != 1 || entry.Kind != "login" || entry.Payload != "user=alice" || entry.Digest == "" {
		t.Fatalf("entry = %+v, want a first chained entry with a digest", entry)
	}
	if entry.Revision != 2 || entry.Generation != 1 {
		t.Fatalf("entry = %+v, want revision 2 at generation 1", entry)
	}
	stored, ok := c.Shard("shard-main")
	if !ok || stored.EntryCount != 1 || stored.HeadDigest != entry.Digest || stored.Revision != 2 {
		t.Fatalf("shard after append = %+v/%v, want one entry and the head digest", stored, ok)
	}
	looked, ok := c.Entry("entry-main")
	if !ok || looked.Digest != entry.Digest {
		t.Fatalf("Entry = %+v/%v, want the appended entry", looked, ok)
	}
	head, ok := c.HeadDigest("shard-main")
	if !ok || head != entry.Digest {
		t.Fatalf("HeadDigest = %q/%v, want the entry digest", head, ok)
	}
	if got := c.EntryCount(); got != 1 {
		t.Fatalf("EntryCount = %d, want 1", got)
	}
	if got := c.EntryCountByShard("shard-main"); got != 1 {
		t.Fatalf("EntryCountByShard = %d, want 1", got)
	}
	stats := c.Stats()
	if stats.Created != 1 || stats.Appends != 1 || stats.Entries != 1 || stats.Revision != 2 {
		t.Fatalf("stats = %+v, want one shard and one append at revision 2", stats)
	}
}

func TestAppendChainsDigests(t *testing.T) {
	c := impl.NewAuditIntegrityChain(auditTestConfig())
	mustCreateShard(t, c, "shard-chain", "alpha", "Chain")
	first := mustAppendEntry(t, c, "entry-chain-one", "shard-chain", "login", "user=alice")
	second := mustAppendEntry(t, c, "entry-chain-two", "shard-chain", "read", "resource=report")
	third := mustAppendEntry(t, c, "entry-chain-three", "shard-chain", "logout", "user=alice")
	if first.Sequence != 1 || second.Sequence != 2 || third.Sequence != 3 {
		t.Fatalf("sequences = %d, %d, %d, want 1, 2, 3", first.Sequence, second.Sequence, third.Sequence)
	}
	if first.Digest == "" || second.Digest == "" || third.Digest == "" {
		t.Fatal("chained entries must carry digests")
	}
	if first.Digest == second.Digest || second.Digest == third.Digest || first.Digest == third.Digest {
		t.Fatal("chained entries must not share a digest")
	}
	head, ok := c.HeadDigest("shard-chain")
	if !ok || head != third.Digest {
		t.Fatalf("HeadDigest = %q/%v, want the third digest", head, ok)
	}
	entries := c.Entries("shard-chain")
	if len(entries) != 3 || entries[0].Sequence != 1 || entries[1].Sequence != 2 || entries[2].Sequence != 3 {
		t.Fatalf("Entries = %+v, want three entries ordered by sequence", entries)
	}
	ok, err := c.VerifyShard("shard-chain")
	if err != nil {
		t.Fatalf("VerifyShard: %v", err)
	}
	if !ok {
		t.Fatal("VerifyShard reported a broken chain")
	}
	if got := c.EntryCountByShard("shard-chain"); got != 3 {
		t.Fatalf("EntryCountByShard = %d, want 3", got)
	}
	stats := c.Stats()
	if stats.Appends != 3 || stats.Entries != 3 || stats.Revision != 4 {
		t.Fatalf("stats = %+v, want three appends at revision 4", stats)
	}
}

func TestSealShardFreezesChain(t *testing.T) {
	c := impl.NewAuditIntegrityChain(auditTestConfig())
	mustCreateShard(t, c, "shard-seal", "alpha", "Seal")
	first := mustAppendEntry(t, c, "entry-seal-one", "shard-seal", "login", "user=alice")
	last := mustAppendEntry(t, c, "entry-seal-two", "shard-seal", "logout", "user=alice")
	if first.Digest == last.Digest {
		t.Fatal("entries must carry distinct digests")
	}
	sealed := mustSealShard(t, c, "shard-seal")
	if sealed.State != impl.ShardSealed || sealed.EntryCount != 2 || sealed.HeadDigest != last.Digest {
		t.Fatalf("sealed shard = %+v, want the frozen head over two entries", sealed)
	}
	if sealed.Revision != 4 || sealed.Generation != 1 {
		t.Fatalf("sealed shard = %+v, want revision 4 at generation 1", sealed)
	}
	if _, err := c.AppendEntry(impl.EntrySpec{EntryID: "entry-seal-three", ShardID: "shard-seal", Kind: "login", Payload: "user=bob"}); !errors.Is(err, impl.ErrShardSealed) {
		t.Fatalf("append to sealed shard error = %v, want ErrShardSealed", err)
	}
	if _, err := c.SealShard("shard-seal"); !errors.Is(err, impl.ErrShardSealed) {
		t.Fatalf("repeated seal error = %v, want ErrShardSealed", err)
	}
	head, ok := c.HeadDigest("shard-seal")
	if !ok || head != last.Digest {
		t.Fatalf("HeadDigest after seal = %q/%v, want the frozen head", head, ok)
	}
	ok, err := c.VerifyShard("shard-seal")
	if err != nil {
		t.Fatalf("VerifyShard: %v", err)
	}
	if !ok {
		t.Fatal("VerifyShard reported a broken sealed chain")
	}
	if got := c.OpenShardCount(); got != 0 {
		t.Fatalf("OpenShardCount = %d, want 0", got)
	}
	if got := c.SealedShardCount(); got != 1 {
		t.Fatalf("SealedShardCount = %d, want 1", got)
	}
	stats := c.Stats()
	if stats.Seals != 1 || stats.SealedShards != 1 || stats.OpenShards != 0 || stats.Revision != 4 {
		t.Fatalf("stats = %+v, want one seal at revision 4", stats)
	}
}

func TestArchiveShardReleasesEntries(t *testing.T) {
	c := impl.NewAuditIntegrityChain(auditTestConfig())
	mustCreateShard(t, c, "shard-archive", "alpha", "Archive")
	mustAppendEntry(t, c, "entry-archive", "shard-archive", "login", "user=alice")
	mustSealShard(t, c, "shard-archive")
	archived, err := c.ArchiveShard("shard-archive")
	if err != nil {
		t.Fatalf("ArchiveShard: %v", err)
	}
	if archived.State != impl.ShardArchived || archived.EntryCount != 1 || archived.HeadDigest == "" {
		t.Fatalf("archived shard = %+v, want the sealed proof retained", archived)
	}
	if _, ok := c.Shard("shard-archive"); ok {
		t.Fatal("archived shard is still reported as live")
	}
	if _, ok := c.Entry("entry-archive"); ok {
		t.Fatal("archived shard kept its entry")
	}
	if got := c.EntryCount(); got != 0 {
		t.Fatalf("EntryCount = %d, want 0", got)
	}
	if got := c.EntryCountByShard("shard-archive"); got != 0 {
		t.Fatalf("EntryCountByShard = %d, want 0", got)
	}
	if got := c.ShardsByTenant("alpha"); len(got) != 0 {
		t.Fatalf("ShardsByTenant = %+v, want none", got)
	}
	if got := c.TenantCount(); got != 0 {
		t.Fatalf("TenantCount = %d, want 0", got)
	}
	if _, err := c.AppendEntry(impl.EntrySpec{EntryID: "entry-late", ShardID: "shard-archive", Kind: "login", Payload: "user=bob"}); !errors.Is(err, impl.ErrShardArchived) {
		t.Fatalf("append to archived shard error = %v, want ErrShardArchived", err)
	}
	if _, err := c.SealShard("shard-archive"); !errors.Is(err, impl.ErrShardArchived) {
		t.Fatalf("seal archived shard error = %v, want ErrShardArchived", err)
	}
	if _, err := c.ArchiveShard("shard-archive"); !errors.Is(err, impl.ErrShardArchived) {
		t.Fatalf("repeated archive error = %v, want ErrShardArchived", err)
	}
	if _, err := c.VerifyShard("shard-archive"); !errors.Is(err, impl.ErrShardArchived) {
		t.Fatalf("verify archived shard error = %v, want ErrShardArchived", err)
	}
	stats := c.Stats()
	if stats.Shards != 0 || stats.Archived != 1 || stats.Entries != 0 || stats.Revision != 4 {
		t.Fatalf("stats = %+v, want one archived shard at revision 4", stats)
	}
}

func TestRejectEmptyAndUnknownInputs(t *testing.T) {
	c := impl.NewAuditIntegrityChain(auditTestConfig())
	if _, err := c.CreateShard(impl.ShardSpec{Tenant: "alpha", Description: "No ID"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty shard id error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.CreateShard(impl.ShardSpec{ShardID: "shard-no-tenant", Description: "No tenant"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty tenant error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.CreateShard(impl.ShardSpec{ShardID: "shard-no-description", Tenant: "alpha"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty description error = %v, want ErrInvalidArgument", err)
	}
	mustCreateShard(t, c, "shard-dup", "alpha", "Dup")
	if _, err := c.CreateShard(impl.ShardSpec{ShardID: "shard-dup", Tenant: "beta", Description: "Again"}); !errors.Is(err, impl.ErrShardExists) {
		t.Fatalf("duplicate shard error = %v, want ErrShardExists", err)
	}
	if _, err := c.AppendEntry(impl.EntrySpec{ShardID: "shard-dup", Kind: "login", Payload: "user=x"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty entry id error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.AppendEntry(impl.EntrySpec{EntryID: "entry-no-kind", ShardID: "shard-dup", Payload: "user=x"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty kind error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.AppendEntry(impl.EntrySpec{EntryID: "entry-no-payload", ShardID: "shard-dup", Kind: "login"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty payload error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.AppendEntry(impl.EntrySpec{EntryID: "entry-x", ShardID: "shard-missing", Kind: "login", Payload: "user=x"}); !errors.Is(err, impl.ErrShardNotFound) {
		t.Fatalf("unknown shard append error = %v, want ErrShardNotFound", err)
	}
	mustAppendEntry(t, c, "entry-dup", "shard-dup", "login", "user=alice")
	if _, err := c.AppendEntry(impl.EntrySpec{EntryID: "entry-dup", ShardID: "shard-dup", Kind: "read", Payload: "user=bob"}); !errors.Is(err, impl.ErrEntryExists) {
		t.Fatalf("duplicate entry error = %v, want ErrEntryExists", err)
	}
	if _, ok := c.Entry("entry-missing"); ok {
		t.Fatal("unknown entry unexpectedly resolved")
	}
	if got := c.Entries("shard-missing"); len(got) != 0 {
		t.Fatalf("Entries(missing) = %+v, want none", got)
	}
	if _, err := c.SealShard("shard-missing"); !errors.Is(err, impl.ErrShardNotFound) {
		t.Fatalf("unknown seal error = %v, want ErrShardNotFound", err)
	}
	if _, err := c.ArchiveShard("shard-dup"); !errors.Is(err, impl.ErrShardNotSealed) {
		t.Fatalf("archive open shard error = %v, want ErrShardNotSealed", err)
	}
	if _, err := c.VerifyShard("shard-missing"); !errors.Is(err, impl.ErrShardNotFound) {
		t.Fatalf("verify unknown shard error = %v, want ErrShardNotFound", err)
	}
	if got := c.ShardCount(); got != 1 {
		t.Fatalf("ShardCount after rejected inputs = %d, want 1", got)
	}
	if got := c.EntryCount(); got != 1 {
		t.Fatalf("EntryCount after rejected inputs = %d, want 1", got)
	}
	stats := c.Stats()
	if stats.Created != 1 || stats.Appends != 1 || stats.Seals != 0 || stats.Revision != 2 {
		t.Fatalf("stats = %+v, want one shard and one entry at revision 2", stats)
	}
}

func TestShardCapacityStopsAtLimit(t *testing.T) {
	cfg := auditTestConfig()
	cfg.MaxShards = 2
	c := impl.NewAuditIntegrityChain(cfg)
	mustCreateShard(t, c, "shard-cap-one", "alpha", "One")
	mustCreateShard(t, c, "shard-cap-two", "alpha", "Two")
	if _, err := c.CreateShard(impl.ShardSpec{ShardID: "shard-cap-three", Tenant: "alpha", Description: "Three"}); !errors.Is(err, impl.ErrShardCapacity) {
		t.Fatalf("over-capacity shard error = %v, want ErrShardCapacity", err)
	}
	mustAppendEntry(t, c, "entry-cap-one", "shard-cap-one", "login", "user=alice")
	mustSealShard(t, c, "shard-cap-one")
	if _, err := c.ArchiveShard("shard-cap-one"); err != nil {
		t.Fatalf("ArchiveShard: %v", err)
	}
	mustCreateShard(t, c, "shard-cap-three", "beta", "Three")
	mustAppendEntry(t, c, "entry-cap-two", "shard-cap-two", "login", "user=bob")
	mustAppendEntry(t, c, "entry-cap-three", "shard-cap-three", "login", "user=carol")
	if got := c.ShardCount(); got != 2 {
		t.Fatalf("ShardCount after replacement = %d, want 2", got)
	}
	if got := c.EntryCount(); got != 2 {
		t.Fatalf("EntryCount after replacement = %d, want 2", got)
	}
	if _, err := c.CreateShard(impl.ShardSpec{ShardID: "shard-cap-one", Tenant: "alpha", Description: "Again"}); !errors.Is(err, impl.ErrShardExists) {
		t.Fatalf("reuse before compaction error = %v, want ErrShardExists", err)
	}
	stats := c.Stats()
	if stats.Created != 3 || stats.Appends != 3 || stats.Seals != 1 || stats.Archived != 1 || stats.Shards != 2 || stats.Entries != 2 || stats.Revision != 8 {
		t.Fatalf("stats = %+v, want three shards and two entries at revision 8", stats)
	}
}

func TestEntryCapacityStopsAtLimit(t *testing.T) {
	cfg := auditTestConfig()
	cfg.MaxEntries = 2
	c := impl.NewAuditIntegrityChain(cfg)
	mustCreateShard(t, c, "shard-entry-one", "alpha", "One")
	mustCreateShard(t, c, "shard-entry-two", "beta", "Two")
	mustAppendEntry(t, c, "entry-one", "shard-entry-one", "login", "user=alice")
	mustAppendEntry(t, c, "entry-two", "shard-entry-two", "login", "user=bob")
	if _, err := c.AppendEntry(impl.EntrySpec{EntryID: "entry-three", ShardID: "shard-entry-two", Kind: "login", Payload: "user=carol"}); !errors.Is(err, impl.ErrEntryCapacity) {
		t.Fatalf("over-capacity entry error = %v, want ErrEntryCapacity", err)
	}
	mustSealShard(t, c, "shard-entry-one")
	if _, err := c.ArchiveShard("shard-entry-one"); err != nil {
		t.Fatalf("ArchiveShard: %v", err)
	}
	mustAppendEntry(t, c, "entry-three", "shard-entry-two", "login", "user=carol")
	if got := c.EntryCount(); got != 2 {
		t.Fatalf("EntryCount after reuse = %d, want 2", got)
	}
	stats := c.Stats()
	if stats.Appends != 3 || stats.Entries != 2 || stats.Archived != 1 || stats.Revision != 7 {
		t.Fatalf("stats = %+v, want three appends and one archive at revision 7", stats)
	}
}

func TestShardEntryCapacityStopsAtLimit(t *testing.T) {
	cfg := auditTestConfig()
	cfg.MaxEntriesPerShard = 2
	c := impl.NewAuditIntegrityChain(cfg)
	mustCreateShard(t, c, "shard-limit", "alpha", "Limit")
	mustAppendEntry(t, c, "entry-limit-one", "shard-limit", "login", "user=alice")
	mustAppendEntry(t, c, "entry-limit-two", "shard-limit", "read", "user=alice")
	if _, err := c.AppendEntry(impl.EntrySpec{EntryID: "entry-limit-three", ShardID: "shard-limit", Kind: "logout", Payload: "user=alice"}); !errors.Is(err, impl.ErrShardEntryCapacity) {
		t.Fatalf("over-capacity shard entry error = %v, want ErrShardEntryCapacity", err)
	}
	mustSealShard(t, c, "shard-limit")
	if _, err := c.ArchiveShard("shard-limit"); err != nil {
		t.Fatalf("ArchiveShard: %v", err)
	}
	mustCreateShard(t, c, "shard-limit-two", "beta", "Two")
	mustAppendEntry(t, c, "entry-limit-three", "shard-limit-two", "login", "user=bob")
	mustAppendEntry(t, c, "entry-limit-four", "shard-limit-two", "logout", "user=bob")
	if got := c.EntryCount(); got != 2 {
		t.Fatalf("EntryCount = %d, want 2", got)
	}
	if got := c.EntryCountByShard("shard-limit-two"); got != 2 {
		t.Fatalf("EntryCountByShard = %d, want 2", got)
	}
	stats := c.Stats()
	if stats.Appends != 4 || stats.Entries != 2 || stats.Archived != 1 || stats.Revision != 8 {
		t.Fatalf("stats = %+v, want four appends at revision 8", stats)
	}
}

func TestShardIndexByTenant(t *testing.T) {
	c := impl.NewAuditIntegrityChain(auditTestConfig())
	mustCreateShard(t, c, "shard-alpha-one", "alpha", "Alpha One")
	mustCreateShard(t, c, "shard-alpha-two", "alpha", "Alpha Two")
	mustCreateShard(t, c, "shard-beta-one", "beta", "Beta One")
	mustSealShard(t, c, "shard-alpha-two")
	alpha := c.ShardsByTenant("alpha")
	if len(alpha) != 2 || alpha[0].ShardID != "shard-alpha-one" || alpha[1].ShardID != "shard-alpha-two" {
		t.Fatalf("ShardsByTenant(alpha) = %+v, want both alpha shards ordered", alpha)
	}
	if got := c.ShardsByTenant("beta"); len(got) != 1 || got[0].ShardID != "shard-beta-one" {
		t.Fatalf("ShardsByTenant(beta) = %+v, want shard-beta-one", got)
	}
	if got := c.ShardsByTenant("missing"); len(got) != 0 {
		t.Fatalf("ShardsByTenant(missing) = %+v, want none", got)
	}
	if got := c.ShardCountByTenant("alpha"); got != 2 {
		t.Fatalf("ShardCountByTenant(alpha) = %d, want 2", got)
	}
	if got := c.ShardCountByTenant("missing"); got != 0 {
		t.Fatalf("ShardCountByTenant(missing) = %d, want 0", got)
	}
	if got := c.TenantCount(); got != 2 {
		t.Fatalf("TenantCount = %d, want 2", got)
	}
	if got := c.OpenShardCount(); got != 2 {
		t.Fatalf("OpenShardCount = %d, want 2", got)
	}
	if got := c.SealedShardCount(); got != 1 {
		t.Fatalf("SealedShardCount = %d, want 1", got)
	}
	if _, err := c.ArchiveShard("shard-alpha-two"); err != nil {
		t.Fatalf("ArchiveShard: %v", err)
	}
	if got := c.ShardsByTenant("alpha"); len(got) != 1 || got[0].ShardID != "shard-alpha-one" {
		t.Fatalf("ShardsByTenant(alpha) after archive = %+v, want shard-alpha-one", got)
	}
	if got := c.ShardCountByTenant("alpha"); got != 1 {
		t.Fatalf("ShardCountByTenant(alpha) after archive = %d, want 1", got)
	}
	stats := c.Stats()
	if stats.Shards != 2 || stats.OpenShards != 2 || stats.SealedShards != 0 || stats.Tenants != 2 || stats.Archived != 1 {
		t.Fatalf("stats = %+v, want two open shards over two tenants", stats)
	}
}

func TestCompactReclaimsArchivedShards(t *testing.T) {
	c := impl.NewAuditIntegrityChain(auditTestConfig())
	mustCreateShard(t, c, "shard-compact", "alpha", "Compact")
	mustAppendEntry(t, c, "entry-compact", "shard-compact", "login", "user=alice")
	mustSealShard(t, c, "shard-compact")
	if _, err := c.ArchiveShard("shard-compact"); err != nil {
		t.Fatalf("ArchiveShard: %v", err)
	}
	mustCreateShard(t, c, "shard-keep", "alpha", "Keep")
	mustAppendEntry(t, c, "entry-keep", "shard-keep", "login", "user=bob")
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	report, err := c.Compact()
	if err != nil {
		t.Fatalf("Compact at the retention boundary: %v", err)
	}
	if report.ReclaimedShards != 0 || report.RemainingShards != 1 || report.RemainingTenants != 1 || report.Generation != 2 {
		t.Fatalf("compaction report at the boundary = %+v, want nothing reclaimed", report)
	}
	if got := c.RotateGeneration(); got != 3 {
		t.Fatalf("second RotateGeneration = %d, want 3", got)
	}
	report, err = c.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if report.ReclaimedShards != 1 || report.RemainingShards != 1 || report.RemainingTenants != 1 || report.Generation != 3 {
		t.Fatalf("compaction report past the window = %+v, want one shard reclaimed", report)
	}
	if _, ok := c.Shard("shard-compact"); ok {
		t.Fatal("reclaimed shard is still reported as live")
	}
	reinstalled := mustCreateShard(t, c, "shard-compact", "alpha", "Reinstalled")
	if reinstalled.Revision != 7 || reinstalled.Generation != 3 {
		t.Fatalf("reinstalled shard = %+v, want revision 7 at generation 3", reinstalled)
	}
	mustAppendEntry(t, c, "entry-reinstalled", "shard-compact", "login", "user=carol")
	if got := c.ShardCount(); got != 2 {
		t.Fatalf("ShardCount after reinstall = %d, want 2", got)
	}
	if got := c.EntryCount(); got != 2 {
		t.Fatalf("EntryCount after reinstall = %d, want 2", got)
	}
	stats := c.Stats()
	if stats.Compactions != 2 || stats.ReclaimedShards != 1 || stats.Shards != 2 || stats.Revision != 8 {
		t.Fatalf("stats = %+v, want two compactions and two live shards", stats)
	}
	if last := c.LastCompaction(); last.ReclaimedShards != 1 || last.Generation != 3 {
		t.Fatalf("LastCompaction = %+v, want the latest pass", last)
	}
}

func TestSnapshotRestorePreservesChains(t *testing.T) {
	c := impl.NewAuditIntegrityChain(auditTestConfig())
	mustCreateShard(t, c, "shard-snap-one", "alpha", "Snapshot One")
	first := mustAppendEntry(t, c, "entry-snap-one", "shard-snap-one", "login", "user=alice")
	last := mustAppendEntry(t, c, "entry-snap-two", "shard-snap-one", "logout", "user=alice")
	mustSealShard(t, c, "shard-snap-one")
	mustCreateShard(t, c, "shard-snap-two", "beta", "Snapshot Two")
	mustAppendEntry(t, c, "entry-snap-three", "shard-snap-two", "grant", "user=bob")
	mustSealShard(t, c, "shard-snap-two")
	if _, err := c.ArchiveShard("shard-snap-two"); err != nil {
		t.Fatalf("ArchiveShard: %v", err)
	}
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	restored := impl.NewAuditIntegrityChain(auditTestConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.ShardCount(); got != 1 {
		t.Fatalf("restored ShardCount = %d, want 1", got)
	}
	if got := restored.EntryCount(); got != 2 {
		t.Fatalf("restored EntryCount = %d, want 2", got)
	}
	if got := restored.TenantCount(); got != 1 {
		t.Fatalf("restored TenantCount = %d, want 1", got)
	}
	if got := restored.OpenShardCount(); got != 0 {
		t.Fatalf("restored OpenShardCount = %d, want 0", got)
	}
	if got := restored.SealedShardCount(); got != 1 {
		t.Fatalf("restored SealedShardCount = %d, want 1", got)
	}
	if got := restored.Revision(); got != 8 {
		t.Fatalf("restored Revision = %d, want 8", got)
	}
	if got := restored.Generation(); got != 2 {
		t.Fatalf("restored Generation = %d, want 2", got)
	}
	shard, ok := restored.Shard("shard-snap-one")
	if !ok || shard.State != impl.ShardSealed || shard.EntryCount != 2 || shard.HeadDigest != last.Digest || shard.Revision != 4 || shard.Generation != 1 {
		t.Fatalf("restored shard = %+v/%v, want the snapshotted sealed shard", shard, ok)
	}
	storedFirst, ok := restored.Entry("entry-snap-one")
	if !ok || storedFirst.Sequence != 1 || storedFirst.Digest != first.Digest || storedFirst.Revision != 2 || storedFirst.Generation != 1 {
		t.Fatalf("restored first entry = %+v/%v, want the snapshotted entry", storedFirst, ok)
	}
	storedLast, ok := restored.Entry("entry-snap-two")
	if !ok || storedLast.Sequence != 2 || storedLast.Digest != last.Digest || storedLast.Revision != 3 {
		t.Fatalf("restored last entry = %+v/%v, want sequence 2", storedLast, ok)
	}
	if _, ok := restored.Entry("entry-snap-three"); ok {
		t.Fatal("restored chain reports the archived entry as live")
	}
	if _, ok := restored.Shard("shard-snap-two"); ok {
		t.Fatal("restored chain reports the archived shard as live")
	}
	if got := restored.ShardsByTenant("beta"); len(got) != 0 {
		t.Fatalf("restored ShardsByTenant(beta) = %+v, want none", got)
	}
	if got := restored.ShardsByTenant("alpha"); len(got) != 1 || got[0].ShardID != "shard-snap-one" {
		t.Fatalf("restored ShardsByTenant(alpha) = %+v, want shard-snap-one", got)
	}
	ok, err = restored.VerifyShard("shard-snap-one")
	if err != nil {
		t.Fatalf("VerifyShard after restore: %v", err)
	}
	if !ok {
		t.Fatal("VerifyShard reported a broken restored chain")
	}
	if _, err := restored.AppendEntry(impl.EntrySpec{EntryID: "entry-late", ShardID: "shard-snap-one", Kind: "login", Payload: "user=carol"}); !errors.Is(err, impl.ErrShardSealed) {
		t.Fatalf("append to restored sealed shard error = %v, want ErrShardSealed", err)
	}
	created := mustCreateShard(t, restored, "shard-snap-three", "alpha", "Snapshot Three")
	if created.Revision != 9 || created.Generation != 2 {
		t.Fatalf("created shard after restore = %+v, want revision 9 at generation 2", created)
	}
	mustAppendEntry(t, restored, "entry-snap-four", "shard-snap-three", "login", "user=dave")
	mustAppendEntry(t, restored, "entry-snap-five", "shard-snap-three", "logout", "user=dave")
	mustSealShard(t, restored, "shard-snap-three")
	if _, err := restored.CreateShard(impl.ShardSpec{ShardID: "shard-snap-two", Tenant: "beta", Description: "Again"}); !errors.Is(err, impl.ErrShardExists) {
		t.Fatalf("restored tombstone error = %v, want ErrShardExists", err)
	}
	if got := restored.EntryCount(); got != 4 {
		t.Fatalf("EntryCount after restore work = %d, want 4", got)
	}
	stats := restored.Stats()
	if stats.Created != 3 || stats.Appends != 5 || stats.Seals != 3 || stats.Archived != 1 || stats.Shards != 2 || stats.Entries != 4 || stats.Revision != 12 {
		t.Fatalf("restored stats = %+v, want three shards and five appends at revision 12", stats)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(garbage) error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.ShardCount(); got != 2 {
		t.Fatalf("ShardCount after rejected restore = %d, want 2", got)
	}
	if got := restored.EntryCount(); got != 4 {
		t.Fatalf("EntryCount after rejected restore = %d, want 4", got)
	}
	if got := restored.Revision(); got != 12 {
		t.Fatalf("Revision after rejected restore = %d, want 12", got)
	}
	if stored, ok := restored.Entry("entry-snap-one"); !ok || stored.Digest != first.Digest {
		t.Fatalf("entry after rejected restore = %+v/%v, want the original chain", stored, ok)
	}
}

func TestConcurrentSealDistinctShards(t *testing.T) {
	c := impl.NewAuditIntegrityChain(auditTestConfig())
	const workerCount = 8
	for i := 0; i < workerCount; i++ {
		shardID := fmt.Sprintf("shard-concurrent-%02d", i)
		mustCreateShard(t, c, shardID, "alpha", fmt.Sprintf("Shard %02d", i))
		mustAppendEntry(t, c, fmt.Sprintf("entry-concurrent-%02d", i), shardID, "login", fmt.Sprintf("user=%02d", i))
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	failures := make(chan error, workerCount)
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			record, err := c.SealShard(fmt.Sprintf("shard-concurrent-%02d", index))
			if err != nil {
				failures <- fmt.Errorf("SealShard(%d): %w", index, err)
				return
			}
			if record.State != impl.ShardSealed || record.EntryCount != 1 || record.HeadDigest == "" {
				failures <- fmt.Errorf("sealed shard %d = %+v", index, record)
				return
			}
			if record.Revision < 17 || record.Revision > 24 {
				failures <- fmt.Errorf("seal revision %d = %d, want between 17 and 24", index, record.Revision)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent seal: %v", err)
	}
	if got := c.ShardCount(); got != workerCount {
		t.Fatalf("ShardCount = %d, want %d", got, workerCount)
	}
	if got := c.SealedShardCount(); got != workerCount {
		t.Fatalf("SealedShardCount = %d, want %d", got, workerCount)
	}
	if got := c.OpenShardCount(); got != 0 {
		t.Fatalf("OpenShardCount = %d, want 0", got)
	}
	if got := c.EntryCount(); got != workerCount {
		t.Fatalf("EntryCount = %d, want %d", got, workerCount)
	}
	for i := 0; i < workerCount; i++ {
		shardID := fmt.Sprintf("shard-concurrent-%02d", i)
		shard, ok := c.Shard(shardID)
		if !ok || shard.State != impl.ShardSealed || shard.EntryCount != 1 {
			t.Fatalf("shard %d = %+v/%v, want a sealed shard", i, shard, ok)
		}
		ok, err := c.VerifyShard(shardID)
		if err != nil {
			t.Fatalf("VerifyShard(%q): %v", shardID, err)
		}
		if !ok {
			t.Fatalf("VerifyShard(%q) reported a broken chain", shardID)
		}
	}
	stats := c.Stats()
	if stats.Seals != workerCount || stats.SealedShards != workerCount || stats.OpenShards != 0 || stats.Shards != workerCount {
		t.Fatalf("stats = %+v, want %d sealed shards", stats, workerCount)
	}
	if stats.Appends != workerCount || stats.Entries != workerCount || stats.Revision != 24 {
		t.Fatalf("stats = %+v, want revision 24 and %d entries", stats, workerCount)
	}
}
