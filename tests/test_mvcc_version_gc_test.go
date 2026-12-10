package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-mvcc-version-gc"
)

func testMVCCConfig() impl.MVCCConfig {
	return impl.MVCCConfig{
		Retention:         3,
		MaxKeys:           4,
		MaxVersionsPerKey: 8,
		CompactBudget:     2,
		MaxReads:          2,
		MaxPending:        2,
	}
}

func newVersionStore(t *testing.T, cfg impl.MVCCConfig) *impl.MVCCVersionLedger {
	t.Helper()
	store := impl.NewMVCCVersionLedger(cfg)
	if store == nil {
		t.Fatal("NewMVCCVersionLedger returned nil")
	}
	return store
}

func mustWriteVersion(t *testing.T, store *impl.MVCCVersionLedger, key, value string) impl.VersionRecord {
	t.Helper()
	record, err := store.Write(key, value)
	if err != nil {
		t.Fatalf("Write(%s, %q): %v", key, value, err)
	}
	return record
}

func TestNewStoreStartsEmpty(t *testing.T) {
	cfg := testMVCCConfig()
	store := newVersionStore(t, cfg)
	if got := store.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := store.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := store.WriteSeq(); got != 0 {
		t.Fatalf("WriteSeq() = %d, want 0", got)
	}
	if got := store.KeyCount(); got != 0 {
		t.Fatalf("KeyCount() = %d, want 0", got)
	}
	if got := store.Keys(); len(got) != 0 {
		t.Fatalf("Keys() = %v, want no keys", got)
	}
	if got := store.ActiveReads(); got != 0 {
		t.Fatalf("ActiveReads() = %d, want 0", got)
	}
	if got := store.PendingCompactions(); got != 0 {
		t.Fatalf("PendingCompactions() = %d, want 0", got)
	}
	if got := store.OldestSnapshot(); got != 1 {
		t.Fatalf("OldestSnapshot() = %d, want the next sequence", got)
	}
	if got := store.Versions("k1"); got != 0 {
		t.Fatalf("Versions(k1) = %d, want 0", got)
	}
	stats := store.Stats()
	if stats.Keys != 0 || stats.Versions != 0 || stats.ActiveReads != 0 || stats.Writes != 0 || stats.Reads != 0 || stats.Removed != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty store at generation 1", stats)
	}
	audit := store.Reconcile()
	if !audit.Consistent || audit.Keys != 0 || audit.Versions != 0 || audit.ActiveReads != 0 || audit.OldestSnapshot != 1 || audit.Generation != 1 {
		t.Fatalf("Reconcile() = %+v, want a consistent empty store", audit)
	}
	record := mustWriteVersion(t, store, "k1", "a")
	if record.Key != "k1" || record.Seq != 1 || record.Value != "a" || record.Generation != 2 {
		t.Fatalf("Write = %+v, want k1 at sequence 1 written at generation 2", record)
	}
	if got := store.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after the write", got)
	}
	if got := store.WriteSeq(); got != 1 {
		t.Fatalf("WriteSeq() = %d, want 1", got)
	}
	if got := store.KeyCount(); got != 1 {
		t.Fatalf("KeyCount() = %d, want 1", got)
	}
	if got := store.Keys(); len(got) != 1 || got[0] != "k1" {
		t.Fatalf("Keys() = %v, want [k1]", got)
	}
	if got := store.Versions("k1"); got != 1 {
		t.Fatalf("Versions(k1) = %d, want 1", got)
	}
	value, err := store.ReadLatest("k1")
	if err != nil {
		t.Fatalf("ReadLatest: %v", err)
	}
	if value.Key != "k1" || value.Seq != 1 || value.Value != "a" {
		t.Fatalf("ReadLatest = %+v, want k1 at sequence 1", value)
	}
	raw, err := store.ReadRaw("k1")
	if err != nil {
		t.Fatalf("ReadRaw: %v", err)
	}
	if len(raw) != 1 || raw[0] != record {
		t.Fatalf("ReadRaw = %+v, want the written version", raw)
	}
	stats = store.Stats()
	if stats.Keys != 1 || stats.Versions != 1 || stats.Writes != 1 || stats.Reads != 1 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one key and one version", stats)
	}
	audit = store.Reconcile()
	if !audit.Consistent || audit.Keys != 1 || audit.Versions != 1 || audit.OldestSnapshot != 2 {
		t.Fatalf("Reconcile() = %+v, want one consistent key", audit)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testMVCCConfig()
	store := newVersionStore(t, cfg)
	wider := impl.MVCCConfig{Retention: 4, MaxKeys: 8, MaxVersionsPerKey: 12, CompactBudget: 4, MaxReads: 4, MaxPending: 4}
	if err := store.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := store.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := store.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	invalid := []struct {
		name string
		cfg  impl.MVCCConfig
	}{
		{"zero retention", impl.MVCCConfig{Retention: 0, MaxKeys: 4, MaxVersionsPerKey: 8, CompactBudget: 2, MaxReads: 2, MaxPending: 2}},
		{"zero keys", impl.MVCCConfig{Retention: 3, MaxKeys: 0, MaxVersionsPerKey: 8, CompactBudget: 2, MaxReads: 2, MaxPending: 2}},
		{"negative versions", impl.MVCCConfig{Retention: 3, MaxKeys: 4, MaxVersionsPerKey: -1, CompactBudget: 2, MaxReads: 2, MaxPending: 2}},
		{"zero budget", impl.MVCCConfig{Retention: 3, MaxKeys: 4, MaxVersionsPerKey: 8, CompactBudget: 0, MaxReads: 2, MaxPending: 2}},
		{"zero reads", impl.MVCCConfig{Retention: 3, MaxKeys: 4, MaxVersionsPerKey: 8, CompactBudget: 2, MaxReads: 0, MaxPending: 2}},
		{"zero pending", impl.MVCCConfig{Retention: 3, MaxKeys: 4, MaxVersionsPerKey: 8, CompactBudget: 2, MaxReads: 2, MaxPending: 0}},
	}
	for _, testCase := range invalid {
		if err := store.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := store.Config(); got != wider {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, wider)
	}
	if got := store.Generation(); got != 2 {
		t.Fatalf("Generation() after rejected configurations = %d, want 2", got)
	}
	if err := store.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := store.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after a second accepted configuration", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testMVCCConfig()
	store := newVersionStore(t, cfg)
	cases := []struct {
		name string
		cfg  impl.MVCCConfig
	}{
		{"empty", impl.MVCCConfig{}},
		{"negative retention", impl.MVCCConfig{Retention: -2, MaxKeys: 4, MaxVersionsPerKey: 8, CompactBudget: 2, MaxReads: 2, MaxPending: 2}},
		{"negative keys", impl.MVCCConfig{Retention: 3, MaxKeys: -3, MaxVersionsPerKey: 8, CompactBudget: 2, MaxReads: 2, MaxPending: 2}},
		{"negative budget", impl.MVCCConfig{Retention: 3, MaxKeys: 4, MaxVersionsPerKey: 8, CompactBudget: -1, MaxReads: 2, MaxPending: 2}},
		{"negative reads", impl.MVCCConfig{Retention: 3, MaxKeys: 4, MaxVersionsPerKey: 8, CompactBudget: 2, MaxReads: -4, MaxPending: 2}},
	}
	for _, testCase := range cases {
		if err := store.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := store.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := store.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := store.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := store.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestWriteAndReadVersions(t *testing.T) {
	store := newVersionStore(t, testMVCCConfig())
	first := mustWriteVersion(t, store, "k1", "v1")
	second := mustWriteVersion(t, store, "k1", "v2")
	third := mustWriteVersion(t, store, "k1", "v3")
	if first.Seq != 1 || second.Seq != 2 || third.Seq != 3 {
		t.Fatalf("Write sequences = %d,%d,%d, want 1,2,3", first.Seq, second.Seq, third.Seq)
	}
	if first.Generation != 2 || second.Generation != 3 || third.Generation != 4 {
		t.Fatalf("Write generations = %d,%d,%d, want 2,3,4", first.Generation, second.Generation, third.Generation)
	}
	for seq, want := range map[uint64]string{1: "v1", 2: "v2", 3: "v3"} {
		value, err := store.Read("k1", seq)
		if err != nil {
			t.Fatalf("Read(k1, %d): %v", seq, err)
		}
		if value.Seq != seq || value.Value != want {
			t.Fatalf("Read(k1, %d) = %+v, want %q", seq, value, want)
		}
	}
	latest, err := store.ReadLatest("k1")
	if err != nil {
		t.Fatalf("ReadLatest: %v", err)
	}
	if latest.Seq != 3 || latest.Value != "v3" {
		t.Fatalf("ReadLatest = %+v, want the newest version", latest)
	}
	raw, err := store.ReadRaw("k1")
	if err != nil {
		t.Fatalf("ReadRaw: %v", err)
	}
	if len(raw) != 3 {
		t.Fatalf("ReadRaw = %+v, want three versions", raw)
	}
	for i, record := range raw {
		if record.Seq != uint64(i+1) || record.Value != fmt.Sprintf("v%d", i+1) {
			t.Fatalf("ReadRaw()[%d] = %+v, want ascending versions", i, record)
		}
	}
	if got := store.Versions("k1"); got != 3 {
		t.Fatalf("Versions(k1) = %d, want 3", got)
	}
	if got := store.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after three writes", got)
	}
	stats := store.Stats()
	if stats.Writes != 3 || stats.Reads != 4 || stats.Keys != 1 || stats.Versions != 3 {
		t.Fatalf("Stats() = %+v, want three writes and four reads", stats)
	}
}

func TestActiveReadTable(t *testing.T) {
	store := newVersionStore(t, testMVCCConfig())
	mustWriteVersion(t, store, "k1", "v1")
	mustWriteVersion(t, store, "k1", "v2")
	mustWriteVersion(t, store, "k1", "v3")
	first, err := store.BeginRead(2)
	if err != nil {
		t.Fatalf("BeginRead(2): %v", err)
	}
	if first.Seq != 2 || first.Active != 1 || first.Generation != 5 {
		t.Fatalf("BeginRead(2) = %+v, want sequence 2 seen by one reader at generation 5", first)
	}
	if got := store.ActiveReads(); got != 1 {
		t.Fatalf("ActiveReads() = %d, want 1", got)
	}
	if got := store.OldestSnapshot(); got != 2 {
		t.Fatalf("OldestSnapshot() = %d, want 2", got)
	}
	second, err := store.BeginRead(3)
	if err != nil {
		t.Fatalf("BeginRead(3): %v", err)
	}
	if second.Seq != 3 || second.Active != 1 || second.Generation != 6 {
		t.Fatalf("BeginRead(3) = %+v, want sequence 3 at generation 6", second)
	}
	if got := store.ActiveReads(); got != 2 {
		t.Fatalf("ActiveReads() = %d, want 2", got)
	}
	if got := store.OldestSnapshot(); got != 2 {
		t.Fatalf("OldestSnapshot() = %d, want the older read to win", got)
	}
	if err := store.EndRead(2); err != nil {
		t.Fatalf("EndRead(2): %v", err)
	}
	if got := store.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7 after the first end", got)
	}
	if got := store.OldestSnapshot(); got != 3 {
		t.Fatalf("OldestSnapshot() = %d, want 3", got)
	}
	if err := store.EndRead(3); err != nil {
		t.Fatalf("EndRead(3): %v", err)
	}
	if got := store.ActiveReads(); got != 0 {
		t.Fatalf("ActiveReads() = %d, want 0", got)
	}
	if got := store.OldestSnapshot(); got != 4 {
		t.Fatalf("OldestSnapshot() = %d, want the next sequence after the last end", got)
	}
	if got := store.Generation(); got != 8 {
		t.Fatalf("Generation() = %d, want 8 after both ends", got)
	}
	stats := store.Stats()
	if stats.ActiveReads != 0 || stats.Versions != 3 || stats.Writes != 3 {
		t.Fatalf("Stats() = %+v, want three versions and no active read", stats)
	}
}

func TestCompactKeepsRetentionAndBudget(t *testing.T) {
	cfg := testMVCCConfig()
	cfg.Retention = 2
	cfg.CompactBudget = 4
	cfg.MaxVersionsPerKey = 8
	store := newVersionStore(t, cfg)
	for i := 1; i <= 4; i++ {
		mustWriteVersion(t, store, "k1", fmt.Sprintf("v%d", i))
	}
	report, err := store.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.Examined != 4 || report.Removed != 2 || report.Remaining != 2 || report.OldestSnapshot != 5 || report.BudgetLeft != 2 || report.Generation != 6 {
		t.Fatalf("Compact = %+v, want two old versions removed at generation 6", report)
	}
	if got := store.Versions("k1"); got != 2 {
		t.Fatalf("Versions(k1) = %d, want 2", got)
	}
	raw, err := store.ReadRaw("k1")
	if err != nil {
		t.Fatalf("ReadRaw: %v", err)
	}
	if len(raw) != 2 || raw[0].Seq != 3 || raw[1].Seq != 4 {
		t.Fatalf("ReadRaw = %+v, want sequences 3 and 4", raw)
	}
	latest, err := store.ReadLatest("k1")
	if err != nil {
		t.Fatalf("ReadLatest: %v", err)
	}
	if latest.Seq != 4 || latest.Value != "v4" {
		t.Fatalf("ReadLatest = %+v, want v4", latest)
	}
	again, err := store.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if again.Removed != 0 || again.Remaining != 2 || again.Examined != 2 || again.BudgetLeft != cfg.CompactBudget || again.Generation != 6 {
		t.Fatalf("second Compact = %+v, want no change at generation 6", again)
	}
	stats := store.Stats()
	if stats.Removed != 2 || stats.Compactions != 1 || stats.Writes != 4 {
		t.Fatalf("Stats() = %+v, want two removed versions in one pass", stats)
	}
}

func TestTwoPhaseCompactCommitsOnce(t *testing.T) {
	cfg := testMVCCConfig()
	cfg.Retention = 1
	cfg.CompactBudget = 2
	cfg.MaxPending = 1
	store := newVersionStore(t, cfg)
	for i := 1; i <= 4; i++ {
		mustWriteVersion(t, store, "k1", fmt.Sprintf("v%d", i))
	}
	token, err := store.BeginCompact()
	if err != nil {
		t.Fatalf("BeginCompact: %v", err)
	}
	if token.ID == "" || token.Watermark != 5 || token.Candidates != 3 {
		t.Fatalf("BeginCompact = %+v, want three candidates at watermark 5", token)
	}
	if got := store.PendingCompactions(); got != 1 {
		t.Fatalf("PendingCompactions() = %d, want 1", got)
	}
	if got := store.Generation(); got != 5 {
		t.Fatalf("Generation() after BeginCompact = %d, want 5", got)
	}
	if _, err := store.BeginCompact(); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("second BeginCompact = %v, want ErrPendingLimit", err)
	}
	report, err := store.CommitCompact(token)
	if err != nil {
		t.Fatalf("CommitCompact: %v", err)
	}
	if report.Removed != 2 || report.Remaining != 2 || report.BudgetLeft != 0 || report.Generation != 6 {
		t.Fatalf("CommitCompact = %+v, want two versions removed at generation 6", report)
	}
	if got := store.PendingCompactions(); got != 0 {
		t.Fatalf("PendingCompactions() after the commit = %d, want 0", got)
	}
	if got := store.Versions("k1"); got != 2 {
		t.Fatalf("Versions(k1) = %d, want 2", got)
	}
	second, err := store.BeginCompact()
	if err != nil {
		t.Fatalf("BeginCompact: %v", err)
	}
	if second.Candidates != 1 {
		t.Fatalf("BeginCompact = %+v, want one candidate left", second)
	}
	if err := store.AbortCompact(second); err != nil {
		t.Fatalf("AbortCompact: %v", err)
	}
	if got := store.PendingCompactions(); got != 0 {
		t.Fatalf("PendingCompactions() after the abort = %d, want 0", got)
	}
	if _, err := store.CommitCompact(second); !errors.Is(err, impl.ErrCompactMissing) {
		t.Fatalf("CommitCompact after the abort = %v, want ErrCompactMissing", err)
	}
	stats := store.Stats()
	if stats.Removed != 2 || stats.Compactions != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one accepted compaction and two rejections", stats)
	}
}

func TestWriteRejectsInvalidAndExcess(t *testing.T) {
	cfg := testMVCCConfig()
	cfg.MaxKeys = 1
	cfg.MaxVersionsPerKey = 2
	store := newVersionStore(t, cfg)
	mustWriteVersion(t, store, "k1", "v1")
	mustWriteVersion(t, store, "k1", "v2")
	if _, err := store.Write("k1", "v3"); !errors.Is(err, impl.ErrVersionLimit) {
		t.Fatalf("Write beyond the version ceiling = %v, want ErrVersionLimit", err)
	}
	if _, err := store.Write("k2", "v1"); !errors.Is(err, impl.ErrKeyLimit) {
		t.Fatalf("Write beyond the key ceiling = %v, want ErrKeyLimit", err)
	}
	if _, err := store.Write("", "v1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Write with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, err := store.Write("k1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Write with an empty value = %v, want ErrInvalidArgument", err)
	}
	if got := store.KeyCount(); got != 1 {
		t.Fatalf("KeyCount() = %d, want 1", got)
	}
	if got := store.Versions("k1"); got != 2 {
		t.Fatalf("Versions(k1) = %d, want 2", got)
	}
	if got := store.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after rejected writes", got)
	}
	stats := store.Stats()
	if stats.Writes != 2 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want two writes and four rejections", stats)
	}
}

func TestReadRejectsUnknownKeyAndSequence(t *testing.T) {
	store := newVersionStore(t, testMVCCConfig())
	mustWriteVersion(t, store, "k1", "v1")
	if _, err := store.Read("nope", 1); !errors.Is(err, impl.ErrKeyMissing) {
		t.Fatalf("Read on an unknown key = %v, want ErrKeyMissing", err)
	}
	if _, err := store.Read("k1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Read at sequence 0 = %v, want ErrInvalidArgument", err)
	}
	if _, err := store.Read("k1", 2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Read beyond the write sequence = %v, want ErrInvalidArgument", err)
	}
	if _, err := store.ReadLatest("nope"); !errors.Is(err, impl.ErrKeyMissing) {
		t.Fatalf("ReadLatest on an unknown key = %v, want ErrKeyMissing", err)
	}
	value, err := store.Read("k1", 1)
	if err != nil {
		t.Fatalf("Read(k1, 1): %v", err)
	}
	if value.Value != "v1" {
		t.Fatalf("Read(k1, 1) = %+v, want v1", value)
	}
	if got := store.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after rejected reads", got)
	}
	stats := store.Stats()
	if stats.Reads != 1 || stats.ReadMisses != 2 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want one read, two misses and four rejections", stats)
	}
}

func TestReadTableRejections(t *testing.T) {
	cfg := testMVCCConfig()
	cfg.MaxReads = 1
	store := newVersionStore(t, cfg)
	mustWriteVersion(t, store, "k1", "v1")
	mustWriteVersion(t, store, "k1", "v2")
	if _, err := store.BeginRead(1); err != nil {
		t.Fatalf("BeginRead(1): %v", err)
	}
	if _, err := store.BeginRead(2); !errors.Is(err, impl.ErrReadLimit) {
		t.Fatalf("BeginRead beyond the read ceiling = %v, want ErrReadLimit", err)
	}
	if err := store.EndRead(3); !errors.Is(err, impl.ErrReadMissing) {
		t.Fatalf("EndRead of an inactive sequence = %v, want ErrReadMissing", err)
	}
	if err := store.EndRead(1); err != nil {
		t.Fatalf("EndRead(1): %v", err)
	}
	if _, err := store.BeginRead(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginRead(0) = %v, want ErrInvalidArgument", err)
	}
	if got := store.ActiveReads(); got != 0 {
		t.Fatalf("ActiveReads() = %d, want 0", got)
	}
	if got := store.OldestSnapshot(); got != 3 {
		t.Fatalf("OldestSnapshot() = %d, want 3", got)
	}
	if got := store.Generation(); got != 5 {
		t.Fatalf("Generation() = %d, want 5 after begin and end", got)
	}
	stats := store.Stats()
	if stats.Rejected != 3 || stats.Writes != 2 {
		t.Fatalf("Stats() = %+v, want three rejections", stats)
	}
}

func TestKeyCapacityIsEnforced(t *testing.T) {
	cfg := testMVCCConfig()
	cfg.MaxKeys = 2
	store := newVersionStore(t, cfg)
	mustWriteVersion(t, store, "k1", "v1")
	mustWriteVersion(t, store, "k2", "v1")
	if _, err := store.Write("k3", "v1"); !errors.Is(err, impl.ErrKeyLimit) {
		t.Fatalf("Write beyond the key ceiling = %v, want ErrKeyLimit", err)
	}
	if got := store.KeyCount(); got != 2 {
		t.Fatalf("KeyCount() = %d, want 2", got)
	}
	if got := store.Keys(); len(got) != 2 || got[0] != "k1" || got[1] != "k2" {
		t.Fatalf("Keys() = %v, want [k1 k2]", got)
	}
	if got := store.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3", got)
	}
	stats := store.Stats()
	if stats.Writes != 2 || stats.Rejected != 1 || stats.Versions != 2 {
		t.Fatalf("Stats() = %+v, want two writes and one rejection", stats)
	}
}

func TestCompactBudgetIsEnforced(t *testing.T) {
	cfg := testMVCCConfig()
	cfg.Retention = 1
	cfg.CompactBudget = 1
	cfg.MaxVersionsPerKey = 8
	store := newVersionStore(t, cfg)
	for i := 1; i <= 4; i++ {
		mustWriteVersion(t, store, "k1", fmt.Sprintf("v%d", i))
	}
	first, err := store.Compact()
	if err != nil {
		t.Fatalf("first Compact: %v", err)
	}
	if first.Removed != 1 || first.Remaining != 3 || first.Examined != 4 || first.BudgetLeft != 0 || first.Generation != 6 {
		t.Fatalf("first Compact = %+v, want one version removed at generation 6", first)
	}
	second, err := store.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if second.Removed != 1 || second.Remaining != 2 || second.Examined != 3 || second.Generation != 7 {
		t.Fatalf("second Compact = %+v, want one version removed at generation 7", second)
	}
	third, err := store.Compact()
	if err != nil {
		t.Fatalf("third Compact: %v", err)
	}
	if third.Removed != 1 || third.Remaining != 1 || third.Examined != 2 || third.Generation != 8 {
		t.Fatalf("third Compact = %+v, want one version removed at generation 8", third)
	}
	empty, err := store.Compact()
	if err != nil {
		t.Fatalf("empty Compact: %v", err)
	}
	if empty.Removed != 0 || empty.Remaining != 1 || empty.Examined != 1 || empty.BudgetLeft != 1 || empty.Generation != 8 {
		t.Fatalf("empty Compact = %+v, want no change at generation 8", empty)
	}
	latest, err := store.ReadLatest("k1")
	if err != nil {
		t.Fatalf("ReadLatest: %v", err)
	}
	if latest.Seq != 4 || latest.Value != "v4" {
		t.Fatalf("ReadLatest = %+v, want the newest version kept", latest)
	}
	stats := store.Stats()
	if stats.Removed != 3 || stats.Compactions != 3 || stats.Versions != 1 {
		t.Fatalf("Stats() = %+v, want three versions removed over three passes", stats)
	}
}

func TestSnapshotRoundTripKeepsVersions(t *testing.T) {
	cfg := testMVCCConfig()
	store := newVersionStore(t, cfg)
	mustWriteVersion(t, store, "k1", "v1")
	mustWriteVersion(t, store, "k1", "v2")
	if _, err := store.BeginRead(2); err != nil {
		t.Fatalf("BeginRead(2): %v", err)
	}
	data, err := store.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewMVCCVersionLedger(impl.MVCCConfig{Retention: 3, MaxKeys: 2, MaxVersionsPerKey: 4, CompactBudget: 1, MaxReads: 1, MaxPending: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 4 {
		t.Fatalf("Generation() after restore = %d, want 4", got)
	}
	if got := fresh.WriteSeq(); got != 2 {
		t.Fatalf("WriteSeq() after restore = %d, want 2", got)
	}
	if got := fresh.KeyCount(); got != 1 {
		t.Fatalf("KeyCount() after restore = %d, want 1", got)
	}
	if got := fresh.Versions("k1"); got != 2 {
		t.Fatalf("Versions(k1) after restore = %d, want 2", got)
	}
	if got := fresh.ActiveReads(); got != 1 {
		t.Fatalf("ActiveReads() after restore = %d, want 1", got)
	}
	if got := fresh.OldestSnapshot(); got != 2 {
		t.Fatalf("OldestSnapshot() after restore = %d, want 2", got)
	}
	first, err := fresh.Read("k1", 1)
	if err != nil {
		t.Fatalf("Read(k1, 1) after restore: %v", err)
	}
	if first.Seq != 1 || first.Value != "v1" {
		t.Fatalf("Read(k1, 1) after restore = %+v, want v1", first)
	}
	second, err := fresh.Read("k1", 2)
	if err != nil {
		t.Fatalf("Read(k1, 2) after restore: %v", err)
	}
	if second.Seq != 2 || second.Value != "v2" {
		t.Fatalf("Read(k1, 2) after restore = %+v, want v2", second)
	}
	raw, err := fresh.ReadRaw("k1")
	if err != nil {
		t.Fatalf("ReadRaw after restore: %v", err)
	}
	if len(raw) != 2 || raw[0].Seq != 1 || raw[1].Seq != 2 {
		t.Fatalf("ReadRaw after restore = %+v, want two versions", raw)
	}
	third := mustWriteVersion(t, fresh, "k1", "v3")
	if third.Seq != 3 || third.Generation != 5 {
		t.Fatalf("Write after restore = %+v, want sequence 3 at generation 5", third)
	}
	report, err := fresh.Compact()
	if err != nil {
		t.Fatalf("Compact after restore: %v", err)
	}
	if report.Removed != 0 || report.Remaining != 3 || report.OldestSnapshot != 2 || report.BudgetLeft != cfg.CompactBudget || report.Generation != 5 {
		t.Fatalf("Compact after restore = %+v, want the retention to keep all three versions", report)
	}
	stats := fresh.Stats()
	if stats.Writes != 3 || stats.Versions != 3 || stats.ActiveReads != 1 {
		t.Fatalf("Stats() after restore = %+v, want three versions and one active read", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	store := newVersionStore(t, testMVCCConfig())
	mustWriteVersion(t, store, "k1", "v1")
	data, err := store.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(data))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-version-snapshot"),
		data[:len(data)/2],
		data[:len(data)-1],
	}
	for i, payload := range payloads {
		if err := store.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := store.Versions("k1"); got != 1 {
			t.Fatalf("Versions(k1) after rejected payload %d = %d, want 1", i, got)
		}
		if got := store.WriteSeq(); got != 1 {
			t.Fatalf("WriteSeq() after rejected payload %d = %d, want 1", i, got)
		}
		if got := store.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
	}
	next := mustWriteVersion(t, store, "k1", "v2")
	if next.Seq != 2 || next.Generation != 3 {
		t.Fatalf("Write after rejected payloads = %+v, want sequence 2 at generation 3", next)
	}
	stats := store.Stats()
	if stats.Writes != 2 || stats.Rejected != 0 || stats.Versions != 2 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live store untouched", stats)
	}
}

func TestParallelKeysWriteAndRead(t *testing.T) {
	cfg := testMVCCConfig()
	cfg.MaxKeys = 8
	store := newVersionStore(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			key := fmt.Sprintf("k%d", index)
			value := fmt.Sprintf("v%d", index)
			if _, err := store.Write(key, value); err != nil {
				failures <- fmt.Errorf("Write(%s): %w", key, err)
				return
			}
			got, err := store.ReadLatest(key)
			if err != nil {
				failures <- fmt.Errorf("ReadLatest(%s): %w", key, err)
				return
			}
			if got.Value != value {
				failures <- fmt.Errorf("ReadLatest(%s) = %q, want %q", key, got.Value, value)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel key: %v", err)
	}
	if got := store.WriteSeq(); got != workers {
		t.Fatalf("WriteSeq() = %d, want %d", got, workers)
	}
	if got := store.KeyCount(); got != workers {
		t.Fatalf("KeyCount() = %d, want %d", got, workers)
	}
	if got := store.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7 after six writes", got)
	}
	audit := store.Reconcile()
	if !audit.Consistent || audit.Keys != workers || audit.Versions != workers || audit.OldestSnapshot != 7 {
		t.Fatalf("Reconcile() = %+v, want six consistent keys", audit)
	}
	stats := store.Stats()
	if stats.Writes != workers || stats.Reads != workers || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six writes and six reads", stats)
	}
}
