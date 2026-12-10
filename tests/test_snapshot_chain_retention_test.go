package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-snapshot-chain-retention"
)

func testChainConfig() impl.ChainConfig {
	return impl.ChainConfig{
		Retain:       3,
		MaxSnapshots: 6,
		ExpireBudget: 2,
		MaxLinkLen:   16,
		MaxRetired:   8,
	}
}

func newRetentionChain(t *testing.T, cfg impl.ChainConfig) *impl.SnapshotRetentionChain {
	t.Helper()
	chain := impl.NewSnapshotRetentionChain(cfg)
	if chain == nil {
		t.Fatal("NewSnapshotRetentionChain returned nil")
	}
	return chain
}

func mustBaseChain(t *testing.T, chain *impl.SnapshotRetentionChain) impl.ChainPoint {
	t.Helper()
	point, err := chain.Base()
	if err != nil {
		t.Fatalf("Base: %v", err)
	}
	return point
}

func mustIncrChain(t *testing.T, chain *impl.SnapshotRetentionChain, label string) impl.ChainPoint {
	t.Helper()
	point, err := chain.Incr(label)
	if err != nil {
		t.Fatalf("Incr(%q): %v", label, err)
	}
	return point
}

func mustCheckpointChain(t *testing.T, chain *impl.SnapshotRetentionChain) impl.SnapshotRef {
	t.Helper()
	ref, err := chain.Checkpoint()
	if err != nil {
		t.Fatalf("Checkpoint: %v", err)
	}
	return ref
}

func TestNewChainStartsEmpty(t *testing.T) {
	cfg := testChainConfig()
	chain := newRetentionChain(t, cfg)
	if got := chain.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := chain.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := chain.RetainLimit(); got != cfg.Retain {
		t.Fatalf("RetainLimit() = %d, want %d", got, cfg.Retain)
	}
	if got := chain.Chain(); len(got) != 0 {
		t.Fatalf("Chain() = %+v, want no generations", got)
	}
	if got := chain.Directory(); len(got) != 0 {
		t.Fatalf("Directory() = %+v, want no recoverable points", got)
	}
	if got := chain.Retired(); len(got) != 0 {
		t.Fatalf("Retired() = %+v, want no retired generations", got)
	}
	if got := chain.SnapshotView(); len(got) != 0 {
		t.Fatalf("SnapshotView() = %+v, want no snapshot points", got)
	}
	if _, ok := chain.ChainEntryOf(1); ok {
		t.Fatal("ChainEntryOf(1) reported a generation that was never created")
	}
	if _, ok := chain.SnapshotOf("snap-1"); ok {
		t.Fatal("SnapshotOf reported a snapshot that was never taken")
	}
	stats := chain.Stats()
	if stats.Generations != 0 || stats.Snapshots != 0 || stats.Restores != 0 || stats.Expires != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty chain at generation 1", stats)
	}
	base := mustBaseChain(t, chain)
	if base.Generation != 1 || base.Parent != 0 || base.Label != "base" || base.Depth != 1 {
		t.Fatalf("Base = %+v, want the root generation", base)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testChainConfig()
	chain := newRetentionChain(t, cfg)
	wider := impl.ChainConfig{
		Retain:       4,
		MaxSnapshots: 8,
		ExpireBudget: 4,
		MaxLinkLen:   24,
		MaxRetired:   12,
	}
	if err := chain.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := chain.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := chain.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := chain.RetainLimit(); got != 4 {
		t.Fatalf("RetainLimit() = %d, want 4", got)
	}
	base := mustBaseChain(t, chain)
	if base.Generation != 1 || base.Depth != 1 || base.Label != "base" {
		t.Fatalf("Base = %+v, want the root generation", base)
	}
	if got := chain.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after the base generation", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testChainConfig()
	chain := newRetentionChain(t, cfg)
	cases := []struct {
		name string
		cfg  impl.ChainConfig
	}{
		{"zero retention", impl.ChainConfig{Retain: 0, MaxSnapshots: 2, ExpireBudget: 1, MaxLinkLen: 8, MaxRetired: 2}},
		{"negative retention", impl.ChainConfig{Retain: -1, MaxSnapshots: 2, ExpireBudget: 1, MaxLinkLen: 8, MaxRetired: 2}},
		{"zero snapshots", impl.ChainConfig{Retain: 1, MaxSnapshots: 0, ExpireBudget: 1, MaxLinkLen: 8, MaxRetired: 2}},
		{"zero budget", impl.ChainConfig{Retain: 1, MaxSnapshots: 2, ExpireBudget: 0, MaxLinkLen: 8, MaxRetired: 2}},
		{"zero link limit", impl.ChainConfig{Retain: 1, MaxSnapshots: 2, ExpireBudget: 1, MaxLinkLen: 0, MaxRetired: 2}},
		{"zero retired view", impl.ChainConfig{Retain: 1, MaxSnapshots: 2, ExpireBudget: 1, MaxLinkLen: 8, MaxRetired: 0}},
	}
	for _, testCase := range cases {
		if err := chain.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := chain.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := chain.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := chain.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := chain.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestBaseAndIncrementsBuildChain(t *testing.T) {
	chain := newRetentionChain(t, testChainConfig())
	base := mustBaseChain(t, chain)
	if base.Generation != 1 || base.Parent != 0 || base.Depth != 1 {
		t.Fatalf("Base = %+v, want generation 1 with no parent", base)
	}
	first := mustIncrChain(t, chain, "stage-a")
	if first.Generation != 2 || first.Parent != 1 || first.Label != "stage-a" || first.Depth != 2 {
		t.Fatalf("first Incr = %+v, want generation 2 on top of the base", first)
	}
	second := mustIncrChain(t, chain, "stage-b")
	if second.Generation != 3 || second.Parent != 2 || second.Label != "stage-b" || second.Depth != 3 {
		t.Fatalf("second Incr = %+v, want generation 3 on top of the first", second)
	}
	entries := chain.Chain()
	if len(entries) != 3 {
		t.Fatalf("Chain() = %+v, want three generations", entries)
	}
	if entries[0].Generation != 1 || entries[0].Parent != 0 || entries[0].Label != "base" || entries[0].Snapshot != "" {
		t.Fatalf("Chain()[0] = %+v, want the base generation", entries[0])
	}
	if entries[2].Generation != 3 || entries[2].Parent != 2 || entries[2].Label != "stage-b" {
		t.Fatalf("Chain()[2] = %+v, want the last increment", entries[2])
	}
	stored, ok := chain.ChainEntryOf(2)
	if !ok || stored.Parent != 1 || stored.Label != "stage-a" || stored.Retained {
		t.Fatalf("ChainEntryOf(2) = %+v/%v, want an unretained increment", stored, ok)
	}
	stats := chain.Stats()
	if stats.Generations != 3 || stats.Snapshots != 0 || stats.Retained != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want three generations and no snapshots", stats)
	}
	if got := chain.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after the base and two increments", got)
	}
}

func TestCheckpointFillsDirectory(t *testing.T) {
	chain := newRetentionChain(t, testChainConfig())
	mustBaseChain(t, chain)
	mustIncrChain(t, chain, "stage-a")
	second := mustCheckpointChain(t, chain)
	if second.ID != "snap-2" || second.Generation != 2 || second.Parent != 1 || !second.Retained {
		t.Fatalf("Checkpoint = %+v, want a retained point at generation 2", second)
	}
	mustIncrChain(t, chain, "stage-b")
	mustIncrChain(t, chain, "stage-c")
	fourth := mustCheckpointChain(t, chain)
	if fourth.ID != "snap-4" || fourth.Generation != 4 || fourth.Parent != 3 {
		t.Fatalf("second Checkpoint = %+v, want a point at generation 4", fourth)
	}
	if got := chain.Directory(); len(got) != 2 || got[0] != 2 || got[1] != 4 {
		t.Fatalf("Directory() = %+v, want [2 4]", got)
	}
	view := chain.SnapshotView()
	if len(view) != 2 || view[0].ID != "snap-2" || view[0].Depth != 2 || view[1].ID != "snap-4" || view[1].Depth != 4 {
		t.Fatalf("SnapshotView() = %+v, want two ordered points", view)
	}
	entries := chain.Chain()
	if entries[1].Snapshot != "snap-2" || !entries[1].Retained || entries[3].Snapshot != "snap-4" || !entries[3].Retained {
		t.Fatalf("Chain() = %+v, want both snapshots attached to their generations", entries)
	}
	stats := chain.Stats()
	if stats.Snapshots != 2 || stats.Retained != 2 || stats.Generations != 4 {
		t.Fatalf("Stats() = %+v, want two retained snapshots over four generations", stats)
	}
	if got := chain.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7 after two snapshot points", got)
	}
}

func TestExpireKeepsRetainedPoints(t *testing.T) {
	chain := newRetentionChain(t, testChainConfig())
	mustBaseChain(t, chain)
	mustIncrChain(t, chain, "stage-a")
	mustCheckpointChain(t, chain)
	mustIncrChain(t, chain, "stage-b")
	mustCheckpointChain(t, chain)
	mustIncrChain(t, chain, "stage-c")
	mustCheckpointChain(t, chain)
	before := chain.Generation()
	report, err := chain.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if report.Examined != 0 || report.Retired != 0 || report.Kept != 3 || report.BudgetLeft != 2 || report.Directory != 3 {
		t.Fatalf("Expire = %+v, want no retirement while three points are retained", report)
	}
	if report.Generation != before {
		t.Fatalf("Expire generation = %d, want %d for a pass that retires nothing", report.Generation, before)
	}
	if got := chain.Directory(); len(got) != 3 || got[0] != 2 || got[1] != 4 || got[2] != 6 {
		t.Fatalf("Directory() = %+v, want [2 4 6]", got)
	}
	if got := chain.Chain(); len(got) != 6 {
		t.Fatalf("Chain() = %+v, want six generations", got)
	}
	if got := chain.Stats().Expires; got != 0 {
		t.Fatalf("Stats().Expires = %d, want 0", got)
	}
}

func TestRestoreTicketCommitRollsBack(t *testing.T) {
	chain := newRetentionChain(t, testChainConfig())
	mustBaseChain(t, chain)
	mustIncrChain(t, chain, "stage-a")
	mustCheckpointChain(t, chain)
	mustIncrChain(t, chain, "stage-b")
	mustIncrChain(t, chain, "stage-c")
	mustCheckpointChain(t, chain)
	mustIncrChain(t, chain, "stage-d")
	before := chain.Generation()
	ticket, err := chain.BeginRestore("snap-4")
	if err != nil {
		t.Fatalf("BeginRestore: %v", err)
	}
	if ticket.ID == "" || ticket.Snapshot != "snap-4" || ticket.Generation != 4 {
		t.Fatalf("BeginRestore = %+v, want a ticket to generation 4", ticket)
	}
	if len(ticket.Chain) != 4 || ticket.Chain[0] != 1 || ticket.Chain[3] != 4 {
		t.Fatalf("BeginRestore chain = %+v, want [1 2 3 4]", ticket.Chain)
	}
	if ticket.StateGen != before {
		t.Fatalf("BeginRestore state generation = %d, want %d", ticket.StateGen, before)
	}
	report, err := chain.CommitRestore()
	if err != nil {
		t.Fatalf("CommitRestore: %v", err)
	}
	if report.Snapshot != "snap-4" || report.Target != 4 || report.Steps != 1 || report.Dropped != 0 {
		t.Fatalf("CommitRestore = %+v, want a rollback that drops one generation", report)
	}
	if report.Chain != 4 || report.Directory != 2 || report.Generation != before+1 {
		t.Fatalf("CommitRestore = %+v, want four generations and two recoverable points", report)
	}
	if _, ok := chain.ChainEntryOf(5); ok {
		t.Fatal("ChainEntryOf(5) still reports a generation dropped by the restore")
	}
	if got := chain.Directory(); len(got) != 2 || got[0] != 2 || got[1] != 4 {
		t.Fatalf("Directory() = %+v, want [2 4]", got)
	}
	stats := chain.Stats()
	if stats.Restores != 1 || stats.Generations != 4 || stats.Snapshots != 2 || stats.Retained != 2 {
		t.Fatalf("Stats() = %+v, want one restore over four generations", stats)
	}
}

func TestIncrRejectsBeforeBase(t *testing.T) {
	chain := newRetentionChain(t, testChainConfig())
	if _, err := chain.Incr("stage-a"); !errors.Is(err, impl.ErrChainMissing) {
		t.Fatalf("Incr before a base = %v, want ErrChainMissing", err)
	}
	if _, err := chain.Checkpoint(); !errors.Is(err, impl.ErrChainMissing) {
		t.Fatalf("Checkpoint before a base = %v, want ErrChainMissing", err)
	}
	if _, err := chain.BeginRestore("snap-1"); !errors.Is(err, impl.ErrSnapshotMissing) {
		t.Fatalf("BeginRestore with an unknown snapshot = %v, want ErrSnapshotMissing", err)
	}
	if _, err := chain.CommitRestore(); !errors.Is(err, impl.ErrNoRestore) {
		t.Fatalf("CommitRestore without a ticket = %v, want ErrNoRestore", err)
	}
	if err := chain.AbortRestore(); !errors.Is(err, impl.ErrNoRestore) {
		t.Fatalf("AbortRestore without a ticket = %v, want ErrNoRestore", err)
	}
	mustBaseChain(t, chain)
	if _, err := chain.Base(); !errors.Is(err, impl.ErrChainExists) {
		t.Fatalf("second Base = %v, want ErrChainExists", err)
	}
	if got := chain.Stats().Rejected; got != 6 {
		t.Fatalf("Stats().Rejected = %d, want 6", got)
	}
	if got := chain.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want only the accepted base", got)
	}
}

func TestCheckpointRejectsDuplicateAndUnknown(t *testing.T) {
	chain := newRetentionChain(t, testChainConfig())
	mustBaseChain(t, chain)
	mustIncrChain(t, chain, "stage-a")
	mustCheckpointChain(t, chain)
	if _, err := chain.Checkpoint(); !errors.Is(err, impl.ErrSnapshotExists) {
		t.Fatalf("second Checkpoint at the same generation = %v, want ErrSnapshotExists", err)
	}
	mustIncrChain(t, chain, "stage-b")
	third := mustCheckpointChain(t, chain)
	if third.ID != "snap-3" || third.Generation != 3 {
		t.Fatalf("Checkpoint = %+v, want a point at generation 3", third)
	}
	if _, err := chain.BeginRestore("snap-9"); !errors.Is(err, impl.ErrSnapshotMissing) {
		t.Fatalf("BeginRestore with an unknown snapshot = %v, want ErrSnapshotMissing", err)
	}
	if got := chain.Stats().Rejected; got != 2 {
		t.Fatalf("Stats().Rejected = %d, want 2", got)
	}
	if got := chain.Stats().Snapshots; got != 2 {
		t.Fatalf("Stats().Snapshots = %d, want 2", got)
	}
}

func TestRestoreTicketLifecycle(t *testing.T) {
	chain := newRetentionChain(t, testChainConfig())
	mustBaseChain(t, chain)
	mustIncrChain(t, chain, "stage-a")
	mustCheckpointChain(t, chain)
	mustIncrChain(t, chain, "stage-b")
	if _, err := chain.BeginRestore("snap-2"); err != nil {
		t.Fatalf("BeginRestore: %v", err)
	}
	if _, err := chain.BeginRestore("snap-2"); !errors.Is(err, impl.ErrRestorePending) {
		t.Fatalf("second BeginRestore = %v, want ErrRestorePending", err)
	}
	if err := chain.AbortRestore(); err != nil {
		t.Fatalf("AbortRestore: %v", err)
	}
	if _, err := chain.CommitRestore(); !errors.Is(err, impl.ErrNoRestore) {
		t.Fatalf("CommitRestore after an abort = %v, want ErrNoRestore", err)
	}
	if _, err := chain.BeginRestore("snap-2"); err != nil {
		t.Fatalf("second BeginRestore: %v", err)
	}
	report, err := chain.CommitRestore()
	if err != nil {
		t.Fatalf("CommitRestore: %v", err)
	}
	if report.Target != 2 || report.Steps != 1 || report.Dropped != 0 || report.Chain != 2 || report.Directory != 1 {
		t.Fatalf("CommitRestore = %+v, want a rollback to generation 2", report)
	}
	stats := chain.Stats()
	if stats.Restores != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one restore and one rejection", stats)
	}
	if got := chain.Directory(); len(got) != 1 || got[0] != 2 {
		t.Fatalf("Directory() = %+v, want [2]", got)
	}
}

func TestSnapshotQuota(t *testing.T) {
	cfg := testChainConfig()
	cfg.MaxSnapshots = 2
	chain := newRetentionChain(t, cfg)
	mustBaseChain(t, chain)
	mustIncrChain(t, chain, "stage-a")
	mustCheckpointChain(t, chain)
	mustIncrChain(t, chain, "stage-b")
	mustCheckpointChain(t, chain)
	mustIncrChain(t, chain, "stage-c")
	if _, err := chain.Checkpoint(); !errors.Is(err, impl.ErrSnapshotLimit) {
		t.Fatalf("Checkpoint beyond the snapshot limit = %v, want ErrSnapshotLimit", err)
	}
	if got := chain.Directory(); len(got) != 2 || got[0] != 2 || got[1] != 3 {
		t.Fatalf("Directory() = %+v, want [2 3]", got)
	}
	if got := chain.Stats().Snapshots; got != 2 {
		t.Fatalf("Stats().Snapshots = %d, want 2", got)
	}
	if got := chain.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
}

func TestExpireBudget(t *testing.T) {
	cfg := testChainConfig()
	cfg.Retain = 2
	cfg.ExpireBudget = 1
	chain := newRetentionChain(t, cfg)
	mustBaseChain(t, chain)
	mustIncrChain(t, chain, "stage-a")
	mustCheckpointChain(t, chain)
	mustIncrChain(t, chain, "stage-b")
	mustCheckpointChain(t, chain)
	mustIncrChain(t, chain, "stage-c")
	mustCheckpointChain(t, chain)
	mustIncrChain(t, chain, "stage-d")
	mustCheckpointChain(t, chain)
	first, err := chain.Expire()
	if err != nil {
		t.Fatalf("first Expire: %v", err)
	}
	if first.Examined != 1 || first.Retired != 1 || first.Kept != 3 || first.BudgetLeft != 0 || first.Directory != 3 {
		t.Fatalf("first Expire = %+v, want one point retired within a one point budget", first)
	}
	second, err := chain.Expire()
	if err != nil {
		t.Fatalf("second Expire: %v", err)
	}
	if second.Examined != 1 || second.Retired != 1 || second.Kept != 2 || second.Directory != 2 {
		t.Fatalf("second Expire = %+v, want the second oldest point retired", second)
	}
	third, err := chain.Expire()
	if err != nil {
		t.Fatalf("third Expire: %v", err)
	}
	if third.Examined != 0 || third.Retired != 0 || third.Kept != 2 || third.BudgetLeft != 1 {
		t.Fatalf("third Expire = %+v, want no further retirement", third)
	}
	if got := chain.Directory(); len(got) != 2 || got[0] != 4 || got[1] != 5 {
		t.Fatalf("Directory() = %+v, want [4 5]", got)
	}
	stats := chain.Stats()
	if stats.Expires != 2 || stats.Retired != 2 {
		t.Fatalf("Stats() = %+v, want two expiring passes", stats)
	}
}

func TestSnapshotRoundTrip(t *testing.T) {
	cfg := testChainConfig()
	chain := newRetentionChain(t, cfg)
	mustBaseChain(t, chain)
	mustIncrChain(t, chain, "stage-a")
	mustCheckpointChain(t, chain)
	mustIncrChain(t, chain, "stage-b")
	mustIncrChain(t, chain, "stage-c")
	mustCheckpointChain(t, chain)
	data, err := chain.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewSnapshotRetentionChain(impl.ChainConfig{
		Retain:       1,
		MaxSnapshots: 2,
		ExpireBudget: 1,
		MaxLinkLen:   8,
		MaxRetired:   2,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 7 {
		t.Fatalf("Generation() after restore = %d, want 7", got)
	}
	if got := fresh.Directory(); len(got) != 2 || got[0] != 2 || got[1] != 4 {
		t.Fatalf("Directory() after restore = %+v, want [2 4]", got)
	}
	if got := fresh.Chain(); len(got) != 4 {
		t.Fatalf("Chain() after restore = %+v, want four generations", got)
	}
	entry, ok := fresh.SnapshotOf("snap-4")
	if !ok || !entry.Retained || entry.Generation != 4 {
		t.Fatalf("SnapshotOf(snap-4) after restore = %+v/%v, want a retained point", entry, ok)
	}
	if got := fresh.Stats().Snapshots; got != 2 {
		t.Fatalf("Stats().Snapshots after restore = %d, want 2", got)
	}
	continued := mustIncrChain(t, fresh, "stage-d")
	if continued.Generation != 5 || continued.Parent != 4 {
		t.Fatalf("Incr after restore = %+v, want generation 5 on top of 4", continued)
	}
	point := mustCheckpointChain(t, fresh)
	if point.ID != "snap-5" {
		t.Fatalf("Checkpoint after restore = %+v, want snap-5", point)
	}
	if got := fresh.Directory(); len(got) != 3 || got[0] != 2 || got[2] != 5 {
		t.Fatalf("Directory() after restore = %+v, want [2 4 5]", got)
	}
	if report, err := fresh.Expire(); err != nil || report.Retired != 0 {
		t.Fatalf("Expire after restore = %+v/%v, want nothing retired", report, err)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	chain := newRetentionChain(t, testChainConfig())
	mustBaseChain(t, chain)
	mustIncrChain(t, chain, "stage-a")
	mustCheckpointChain(t, chain)
	good, err := chain.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-chain-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := chain.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := chain.Chain(); len(got) != 2 {
			t.Fatalf("Chain() after rejected payload %d = %+v, want two generations", i, got)
		}
		if got := chain.Directory(); len(got) != 1 || got[0] != 2 {
			t.Fatalf("Directory() after rejected payload %d = %+v, want [2]", i, got)
		}
		if got := chain.Generation(); got != 4 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 4", i, got)
		}
	}
	continued := mustIncrChain(t, chain, "stage-b")
	if continued.Generation != 3 || continued.Parent != 2 {
		t.Fatalf("Incr after rejected payloads = %+v, want generation 3", continued)
	}
}

func TestParallelIncrementsDistinctLabels(t *testing.T) {
	chain := newRetentionChain(t, testChainConfig())
	mustBaseChain(t, chain)
	const writers = 6
	var wg sync.WaitGroup
	failures := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			label := fmt.Sprintf("label-%d", index)
			if _, err := chain.Incr(label); err != nil {
				failures <- fmt.Errorf("Incr(%s): %w", label, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel increment: %v", err)
	}
	entries := chain.Chain()
	if len(entries) != writers+1 {
		t.Fatalf("Chain() = %+v, want %d generations", entries, writers+1)
	}
	labels := make(map[string]bool, writers+1)
	for index, entry := range entries {
		if index > 0 && entry.Parent != entries[index-1].Generation {
			t.Fatalf("Chain()[%d] = %+v, want a parent that follows the previous generation", index, entry)
		}
		labels[entry.Label] = true
	}
	if !labels["base"] {
		t.Fatal("Chain() lost the base generation")
	}
	for i := 0; i < writers; i++ {
		label := fmt.Sprintf("label-%d", i)
		if !labels[label] {
			t.Fatalf("Chain() is missing %s", label)
		}
	}
	stats := chain.Stats()
	if stats.Generations != writers+1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want %d accepted generations", stats, writers+1)
	}
	if got := chain.Generation(); got != uint64(writers)+2 {
		t.Fatalf("Generation() = %d, want %d", got, writers+2)
	}
}
