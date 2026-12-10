package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-raft-log-truncate-fence"
)

func testFenceConfig() impl.FenceConfig {
	return impl.FenceConfig{
		MaxEntries:    16,
		MaxBatch:      4,
		SnapshotChunk: 2,
		MaxEntryLen:   12,
		MaxLogBytes:   256,
	}
}

func newFencedLog(t *testing.T, cfg impl.FenceConfig) *impl.FencedRaftLog {
	t.Helper()
	log := impl.NewFencedRaftLog(cfg)
	if log == nil {
		t.Fatal("NewFencedRaftLog returned nil")
	}
	return log
}

func mustAppendLog(t *testing.T, log *impl.FencedRaftLog, term uint64, payloads ...string) impl.AppendReport {
	t.Helper()
	report, err := log.Append(term, payloads)
	if err != nil {
		t.Fatalf("Append(%d, %v): %v", term, payloads, err)
	}
	return report
}

func mustVoteLog(t *testing.T, log *impl.FencedRaftLog, term uint64, candidate string) impl.VoteReport {
	t.Helper()
	report, err := log.Vote(term, candidate)
	if err != nil {
		t.Fatalf("Vote(%d, %s): %v", term, candidate, err)
	}
	return report
}

func TestNewLogStartsEmpty(t *testing.T) {
	cfg := testFenceConfig()
	log := newFencedLog(t, cfg)
	if got := log.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := log.Term(); got != 1 {
		t.Fatalf("Term() = %d, want 1", got)
	}
	if got := log.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := log.LastIndex(); got != 0 {
		t.Fatalf("LastIndex() = %d, want 0", got)
	}
	if got := log.SnapshotIndex(); got != 0 {
		t.Fatalf("SnapshotIndex() = %d, want 0", got)
	}
	if got := log.SnapshotTerm(); got != 0 {
		t.Fatalf("SnapshotTerm() = %d, want 0", got)
	}
	if got := log.CommitIndex(); got != 0 {
		t.Fatalf("CommitIndex() = %d, want 0", got)
	}
	if log.Leader() {
		t.Fatal("Leader() = true, want a follower")
	}
	if got := log.VotedFor(); got != "" {
		t.Fatalf("VotedFor() = %q, want no vote", got)
	}
	if got := log.EntryView(); len(got) != 0 {
		t.Fatalf("EntryView() = %+v, want an empty log", got)
	}
	if _, ok := log.Entry(1); ok {
		t.Fatal("Entry(1) reported an entry that was never appended")
	}
	if got := log.Entries(1, 4); len(got) != 0 {
		t.Fatalf("Entries(1, 4) = %+v, want none", got)
	}
	stats := log.Stats()
	if stats.Entries != 0 || stats.Term != 1 || stats.Commit != 0 || stats.Appends != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty log at term 1", stats)
	}
	parity, err := log.Verify()
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !parity.Consistent || !parity.Contiguous || parity.Entries != 0 || parity.Last != 0 || parity.Commit != 0 {
		t.Fatalf("Verify() = %+v, want a consistent empty log", parity)
	}
	first := mustAppendLog(t, log, 1, "alpha")
	if first.From != 1 || first.To != 1 || first.Entries != 1 || first.LastIndex != 1 || first.Term != 1 || first.Generation != 2 {
		t.Fatalf("Append = %+v, want one entry at index 1", first)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testFenceConfig()
	log := newFencedLog(t, cfg)
	wider := impl.FenceConfig{
		MaxEntries:    32,
		MaxBatch:      8,
		SnapshotChunk: 4,
		MaxEntryLen:   24,
		MaxLogBytes:   512,
	}
	if err := log.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := log.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := log.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := log.Term(); got != 1 {
		t.Fatalf("Term() = %d, want the term fence untouched by Configure", got)
	}
	report := mustAppendLog(t, log, 1, "aa", "bb")
	if report.From != 1 || report.To != 2 || report.Entries != 2 || report.LastIndex != 2 || report.Generation != 3 {
		t.Fatalf("Append = %+v, want two entries at generation 3", report)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testFenceConfig()
	log := newFencedLog(t, cfg)
	cases := []struct {
		name string
		cfg  impl.FenceConfig
	}{
		{"zero entries", impl.FenceConfig{MaxEntries: 0, MaxBatch: 2, SnapshotChunk: 1, MaxEntryLen: 8, MaxLogBytes: 64}},
		{"zero batch", impl.FenceConfig{MaxEntries: 8, MaxBatch: 0, SnapshotChunk: 1, MaxEntryLen: 8, MaxLogBytes: 64}},
		{"zero chunk", impl.FenceConfig{MaxEntries: 8, MaxBatch: 2, SnapshotChunk: 0, MaxEntryLen: 8, MaxLogBytes: 64}},
		{"zero entry limit", impl.FenceConfig{MaxEntries: 8, MaxBatch: 2, SnapshotChunk: 1, MaxEntryLen: 0, MaxLogBytes: 64}},
		{"zero byte budget", impl.FenceConfig{MaxEntries: 8, MaxBatch: 2, SnapshotChunk: 1, MaxEntryLen: 8, MaxLogBytes: 0}},
		{"negative byte budget", impl.FenceConfig{MaxEntries: 8, MaxBatch: 2, SnapshotChunk: 1, MaxEntryLen: 8, MaxLogBytes: -1}},
	}
	for _, testCase := range cases {
		if err := log.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := log.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := log.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := log.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := log.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestAppendAdvancesLastIndex(t *testing.T) {
	log := newFencedLog(t, testFenceConfig())
	first := mustAppendLog(t, log, 1, "alpha", "bravo")
	if first.From != 1 || first.To != 2 || first.Entries != 2 || first.LastIndex != 2 || first.Generation != 2 {
		t.Fatalf("first Append = %+v, want two entries at generation 2", first)
	}
	second := mustAppendLog(t, log, 1, "charlie")
	if second.From != 3 || second.To != 3 || second.Entries != 1 || second.LastIndex != 3 || second.Generation != 3 {
		t.Fatalf("second Append = %+v, want one entry at index 3", second)
	}
	if got := log.LastIndex(); got != 3 {
		t.Fatalf("LastIndex() = %d, want 3", got)
	}
	entry, ok := log.Entry(2)
	if !ok || entry.Index != 2 || entry.Term != 1 || entry.Payload != "bravo" {
		t.Fatalf("Entry(2) = %+v/%v, want bravo at term 1", entry, ok)
	}
	if _, ok := log.Entry(4); ok {
		t.Fatal("Entry(4) reported an index that was never appended")
	}
	if _, ok := log.Entry(0); ok {
		t.Fatal("Entry(0) reported index zero")
	}
	if got := log.EntryView(); len(got) != 3 || got[0].Payload != "alpha" || got[2].Payload != "charlie" {
		t.Fatalf("EntryView() = %+v, want three ordered entries", got)
	}
	if got := log.Entries(2, 5); len(got) != 2 || got[0].Index != 2 || got[1].Index != 3 {
		t.Fatalf("Entries(2, 5) = %+v, want entries 2 and 3", got)
	}
	if got := log.Entries(2, 1); len(got) != 1 || got[0].Index != 2 {
		t.Fatalf("Entries(2, 1) = %+v, want exactly one entry", got)
	}
	stats := log.Stats()
	if stats.Entries != 3 || stats.Appends != 3 || stats.Rejected != 0 || stats.Term != 1 {
		t.Fatalf("Stats() = %+v, want three appended entries", stats)
	}
	parity, err := log.Verify()
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !parity.Consistent || !parity.Contiguous || parity.Entries != 3 || parity.Last != 3 || parity.Snapshot != 0 {
		t.Fatalf("Verify() = %+v, want three contiguous entries", parity)
	}
}

func TestVoteGrantsOncePerTerm(t *testing.T) {
	log := newFencedLog(t, testFenceConfig())
	first := mustVoteLog(t, log, 3, "cand-a")
	if !first.Granted || first.Term != 3 || first.Candidate != "cand-a" || first.VotedFor != "cand-a" {
		t.Fatalf("Vote(3, cand-a) = %+v, want a granted vote at term 3", first)
	}
	if got := log.Term(); got != 3 {
		t.Fatalf("Term() = %d, want the vote to move the fence to 3", got)
	}
	if _, err := log.Vote(3, "cand-b"); !errors.Is(err, impl.ErrVoteReplayed) {
		t.Fatalf("Vote(3, cand-b) = %v, want ErrVoteReplayed", err)
	}
	if _, err := log.Vote(3, "cand-a"); !errors.Is(err, impl.ErrVoteReplayed) {
		t.Fatalf("repeated Vote(3, cand-a) = %v, want ErrVoteReplayed", err)
	}
	second := mustVoteLog(t, log, 4, "cand-b")
	if !second.Granted || second.Term != 4 || second.VotedFor != "cand-b" {
		t.Fatalf("Vote(4, cand-b) = %+v, want a granted vote at term 4", second)
	}
	if got := log.VotedFor(); got != "cand-b" {
		t.Fatalf("VotedFor() = %q, want cand-b", got)
	}
	stats := log.Stats()
	if stats.Votes != 2 || stats.Rejected != 2 || stats.Term != 4 {
		t.Fatalf("Stats() = %+v, want two granted votes and two rejections", stats)
	}
	if got := log.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after two accepted votes", got)
	}
}

func TestCommitAndBecomeLeader(t *testing.T) {
	log := newFencedLog(t, testFenceConfig())
	mustAppendLog(t, log, 1, "alpha", "bravo", "charlie")
	commit, err := log.Commit(2, 1)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if commit.Index != 2 || commit.Previous != 0 || commit.Term != 1 || commit.Generation != 3 {
		t.Fatalf("Commit = %+v, want index 2 at generation 3", commit)
	}
	if got := log.CommitIndex(); got != 2 {
		t.Fatalf("CommitIndex() = %d, want 2", got)
	}
	leader, err := log.BecomeLeader(2)
	if err != nil {
		t.Fatalf("BecomeLeader: %v", err)
	}
	if leader.Term != 2 || leader.Previous != 1 || leader.LastIndex != 3 || leader.Generation != 4 {
		t.Fatalf("BecomeLeader = %+v, want term 2 with three entries", leader)
	}
	if !log.Leader() {
		t.Fatal("Leader() = false, want a leader")
	}
	if got := log.VotedFor(); got != "" {
		t.Fatalf("VotedFor() = %q, want the vote cleared by the leadership change", got)
	}
	appended := mustAppendLog(t, log, 2, "delta")
	if appended.From != 4 || appended.To != 4 || appended.LastIndex != 4 || appended.Generation != 5 {
		t.Fatalf("Append under the new term = %+v, want index 4 at generation 5", appended)
	}
	stats := log.Stats()
	if stats.Entries != 4 || stats.Term != 2 || stats.Commit != 2 || stats.Appends != 4 {
		t.Fatalf("Stats() = %+v, want four entries in term 2", stats)
	}
	parity, err := log.Verify()
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !parity.Consistent || !parity.Contiguous || parity.Entries != 4 || parity.Last != 4 || parity.Commit != 2 {
		t.Fatalf("Verify() = %+v, want four contiguous entries with commit 2", parity)
	}
}

func TestBeginAndCommitTruncate(t *testing.T) {
	log := newFencedLog(t, testFenceConfig())
	mustAppendLog(t, log, 1, "alpha", "bravo", "charlie", "delta")
	ticket, err := log.BeginTruncate(4)
	if err != nil {
		t.Fatalf("BeginTruncate: %v", err)
	}
	if ticket.ID == "" || ticket.From != 4 || ticket.Term != 1 || ticket.LastIndex != 4 {
		t.Fatalf("BeginTruncate = %+v, want a ticket from index 4 at term 1", ticket)
	}
	if got := log.LastIndex(); got != 4 {
		t.Fatalf("LastIndex() after BeginTruncate = %d, want the log untouched", got)
	}
	report, err := log.CommitTruncate()
	if err != nil {
		t.Fatalf("CommitTruncate: %v", err)
	}
	if report.From != 4 || report.Removed != 1 || report.Term != 1 || report.LastIndex != 3 || report.Generation != 3 {
		t.Fatalf("CommitTruncate = %+v, want one entry removed at generation 3", report)
	}
	if _, ok := log.Entry(4); ok {
		t.Fatal("Entry(4) still reports a truncated entry")
	}
	if got := log.LastIndex(); got != 3 {
		t.Fatalf("LastIndex() = %d, want 3", got)
	}
	if _, err := log.BeginTruncate(4); !errors.Is(err, impl.ErrIndexOutOfRange) {
		t.Fatalf("BeginTruncate past the last index = %v, want ErrIndexOutOfRange", err)
	}
	if _, err := log.CommitTruncate(); !errors.Is(err, impl.ErrNoTruncate) {
		t.Fatalf("CommitTruncate without a ticket = %v, want ErrNoTruncate", err)
	}
	stats := log.Stats()
	if stats.Truncates != 1 || stats.Rejected != 2 || stats.Entries != 3 {
		t.Fatalf("Stats() = %+v, want one accepted truncation", stats)
	}
}

func TestAppendRejectsBadInput(t *testing.T) {
	cfg := testFenceConfig()
	log := newFencedLog(t, cfg)
	if _, err := log.Append(1, nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Append with no payloads = %v, want ErrInvalidArgument", err)
	}
	if _, err := log.Append(1, []string{"a", "b", "c", "d", "e"}); !errors.Is(err, impl.ErrBatchTooLarge) {
		t.Fatalf("Append above the batch limit = %v, want ErrBatchTooLarge", err)
	}
	if _, err := log.Append(1, []string{"0123456789012"}); !errors.Is(err, impl.ErrEntryTooLarge) {
		t.Fatalf("Append above the entry limit = %v, want ErrEntryTooLarge", err)
	}
	if _, err := log.Append(0, []string{"a"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Append under term zero = %v, want ErrInvalidArgument", err)
	}
	for i := 0; i < cfg.MaxEntries; i += cfg.MaxBatch {
		mustAppendLog(t, log, 1, "a", "b", "c", "d")
	}
	if _, err := log.Append(1, []string{"x"}); !errors.Is(err, impl.ErrLogFull) {
		t.Fatalf("Append beyond the log capacity = %v, want ErrLogFull", err)
	}
	if got := log.LastIndex(); got != uint64(cfg.MaxEntries) {
		t.Fatalf("LastIndex() = %d, want %d", got, cfg.MaxEntries)
	}
	stats := log.Stats()
	if stats.Rejected != 5 || stats.Entries != cfg.MaxEntries || stats.Appends != int64(cfg.MaxEntries) {
		t.Fatalf("Stats() = %+v, want five rejections and a full log", stats)
	}
}

func TestTruncateRejectsInvalidRange(t *testing.T) {
	log := newFencedLog(t, testFenceConfig())
	mustAppendLog(t, log, 1, "alpha", "bravo", "charlie")
	commit, err := log.Commit(2, 1)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if commit.Index != 2 {
		t.Fatalf("Commit = %+v, want index 2", commit)
	}
	if _, err := log.BeginTruncate(2); !errors.Is(err, impl.ErrIndexOutOfRange) {
		t.Fatalf("BeginTruncate on a committed index = %v, want ErrIndexOutOfRange", err)
	}
	if _, err := log.BeginTruncate(4); !errors.Is(err, impl.ErrIndexOutOfRange) {
		t.Fatalf("BeginTruncate past the last index = %v, want ErrIndexOutOfRange", err)
	}
	if _, err := log.BeginTruncate(0); !errors.Is(err, impl.ErrIndexOutOfRange) {
		t.Fatalf("BeginTruncate at index zero = %v, want ErrIndexOutOfRange", err)
	}
	if err := log.AbortTruncate(); !errors.Is(err, impl.ErrNoTruncate) {
		t.Fatalf("AbortTruncate without a ticket = %v, want ErrNoTruncate", err)
	}
	if got := log.Stats().Rejected; got != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", got)
	}
	if got := log.LastIndex(); got != 3 {
		t.Fatalf("LastIndex() = %d, want the rejected truncations to leave the log alone", got)
	}
	ticket, err := log.BeginTruncate(3)
	if err != nil {
		t.Fatalf("BeginTruncate(3): %v", err)
	}
	if ticket.From != 3 {
		t.Fatalf("BeginTruncate(3) = %+v, want index 3", ticket)
	}
	report, err := log.CommitTruncate()
	if err != nil {
		t.Fatalf("CommitTruncate: %v", err)
	}
	if report.Removed != 1 || report.LastIndex != 2 {
		t.Fatalf("CommitTruncate = %+v, want one entry removed", report)
	}
}

func TestDoubleTruncateAndAbort(t *testing.T) {
	log := newFencedLog(t, testFenceConfig())
	mustAppendLog(t, log, 1, "alpha", "bravo", "charlie", "delta")
	if _, err := log.BeginTruncate(3); err != nil {
		t.Fatalf("BeginTruncate: %v", err)
	}
	if _, err := log.BeginTruncate(3); !errors.Is(err, impl.ErrTruncatePending) {
		t.Fatalf("second BeginTruncate = %v, want ErrTruncatePending", err)
	}
	if err := log.AbortTruncate(); err != nil {
		t.Fatalf("AbortTruncate: %v", err)
	}
	if _, err := log.CommitTruncate(); !errors.Is(err, impl.ErrNoTruncate) {
		t.Fatalf("CommitTruncate after an abort = %v, want ErrNoTruncate", err)
	}
	if _, err := log.BeginTruncate(3); err != nil {
		t.Fatalf("second BeginTruncate: %v", err)
	}
	report, err := log.CommitTruncate()
	if err != nil {
		t.Fatalf("CommitTruncate: %v", err)
	}
	if report.From != 3 || report.Removed != 2 || report.LastIndex != 2 {
		t.Fatalf("CommitTruncate = %+v, want two entries removed", report)
	}
	stats := log.Stats()
	if stats.Truncates != 1 || stats.Rejected != 2 || stats.Entries != 2 {
		t.Fatalf("Stats() = %+v, want one accepted truncation and two rejections", stats)
	}
}

func TestLogCapacityQuota(t *testing.T) {
	cfg := testFenceConfig()
	cfg.MaxEntries = 4
	log := newFencedLog(t, cfg)
	mustAppendLog(t, log, 1, "a", "b", "c", "d")
	if got := log.LastIndex(); got != 4 {
		t.Fatalf("LastIndex() = %d, want 4", got)
	}
	if _, err := log.Append(1, []string{"e"}); !errors.Is(err, impl.ErrLogFull) {
		t.Fatalf("Append beyond the capacity = %v, want ErrLogFull", err)
	}
	if got := log.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
	if _, err := log.BeginTruncate(4); err != nil {
		t.Fatalf("BeginTruncate: %v", err)
	}
	if report, err := log.CommitTruncate(); err != nil || report.LastIndex != 3 {
		t.Fatalf("CommitTruncate = %+v/%v, want the last index back at 3", report, err)
	}
	reopened := mustAppendLog(t, log, 1, "e")
	if reopened.From != 4 || reopened.LastIndex != 4 {
		t.Fatalf("Append after freeing a slot = %+v, want index 4", reopened)
	}
}

func TestBatchQuota(t *testing.T) {
	cfg := testFenceConfig()
	cfg.MaxBatch = 2
	cfg.MaxLogBytes = 32
	cfg.MaxEntryLen = 12
	log := newFencedLog(t, cfg)
	if _, err := log.Append(1, []string{"a", "b", "c"}); !errors.Is(err, impl.ErrBatchTooLarge) {
		t.Fatalf("Append above the batch quota = %v, want ErrBatchTooLarge", err)
	}
	first := mustAppendLog(t, log, 1, "aaaaaaaaaaaa", "bbbbbbbbbbbb")
	if first.Entries != 2 || first.LastIndex != 2 {
		t.Fatalf("Append = %+v, want two twelve byte entries", first)
	}
	if _, err := log.Append(1, []string{"cccccccccccc"}); !errors.Is(err, impl.ErrLogBytes) {
		t.Fatalf("Append above the byte budget = %v, want ErrLogBytes", err)
	}
	stats := log.Stats()
	if stats.Rejected != 2 || stats.Entries != 2 {
		t.Fatalf("Stats() = %+v, want two rejections and two entries", stats)
	}
	if got := log.LastIndex(); got != 2 {
		t.Fatalf("LastIndex() = %d, want 2", got)
	}
}

func TestSnapshotRoundTripKeepsLogAndTerm(t *testing.T) {
	cfg := testFenceConfig()
	log := newFencedLog(t, cfg)
	mustAppendLog(t, log, 2, "alpha", "bravo")
	commit, err := log.Commit(1, 2)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if commit.Index != 1 || commit.Term != 2 {
		t.Fatalf("Commit = %+v, want index 1 in term 2", commit)
	}
	data, err := log.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewFencedRaftLog(impl.FenceConfig{
		MaxEntries:    8,
		MaxBatch:      2,
		SnapshotChunk: 1,
		MaxEntryLen:   8,
		MaxLogBytes:   128,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Term(); got != 2 {
		t.Fatalf("Term() after restore = %d, want 2", got)
	}
	if got := fresh.CommitIndex(); got != 1 {
		t.Fatalf("CommitIndex() after restore = %d, want 1", got)
	}
	if got := fresh.LastIndex(); got != 2 {
		t.Fatalf("LastIndex() after restore = %d, want 2", got)
	}
	if got := fresh.SnapshotIndex(); got != 0 {
		t.Fatalf("SnapshotIndex() after restore = %d, want 0", got)
	}
	if got := fresh.EntryView(); len(got) != 2 || got[0].Payload != "alpha" || got[1].Payload != "bravo" {
		t.Fatalf("EntryView() after restore = %+v, want both entries", got)
	}
	if entry, ok := fresh.Entry(1); !ok || entry.Payload != "alpha" {
		t.Fatalf("Entry(1) after restore = %+v/%v, want alpha", entry, ok)
	}
	if got := fresh.Stats().Appends; got != 2 {
		t.Fatalf("Stats().Appends after restore = %d, want 2", got)
	}
	continued := mustAppendLog(t, fresh, 2, "charlie")
	if continued.From != 3 || continued.LastIndex != 3 || continued.Generation != 4 {
		t.Fatalf("Append after restore = %+v, want index 3 at generation 4", continued)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	log := newFencedLog(t, testFenceConfig())
	mustAppendLog(t, log, 1, "abcd")
	good, err := log.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-raft-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := log.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := log.LastIndex(); got != 1 {
			t.Fatalf("LastIndex() after rejected payload %d = %d, want 1", i, got)
		}
		if entry, ok := log.Entry(1); !ok || entry.Payload != "abcd" {
			t.Fatalf("Entry(1) after rejected payload %d = %+v/%v, want abcd", i, entry, ok)
		}
		if got := log.Term(); got != 1 {
			t.Fatalf("Term() after rejected payload %d = %d, want 1", i, got)
		}
		if got := log.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
	}
	continued := mustAppendLog(t, log, 1, "ef")
	if continued.From != 2 || continued.LastIndex != 2 || continued.Generation != 3 {
		t.Fatalf("Append after rejected payloads = %+v, want index 2", continued)
	}
}

func TestParallelAppendsToSeparateEntries(t *testing.T) {
	cfg := testFenceConfig()
	cfg.MaxEntries = 8
	log := newFencedLog(t, cfg)
	const writers = 6
	var wg sync.WaitGroup
	failures := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			payload := fmt.Sprintf("entry-%d", index)
			if _, err := log.Append(1, []string{payload}); err != nil {
				failures <- fmt.Errorf("Append(%s): %w", payload, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel append: %v", err)
	}
	if got := log.LastIndex(); got != writers {
		t.Fatalf("LastIndex() = %d, want %d", got, writers)
	}
	payloads := make(map[string]bool, writers)
	for index, entry := range log.EntryView() {
		if entry.Index != uint64(index+1) || entry.Term != 1 {
			t.Fatalf("EntryView()[%d] = %+v, want index %d at term 1", index, entry, index+1)
		}
		payloads[entry.Payload] = true
	}
	for i := 0; i < writers; i++ {
		payload := fmt.Sprintf("entry-%d", i)
		if !payloads[payload] {
			t.Fatalf("EntryView() is missing %s", payload)
		}
	}
	stats := log.Stats()
	if stats.Entries != writers || stats.Appends != int64(writers) || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want %d independent entries", stats, writers)
	}
	if got := log.Generation(); got != uint64(writers)+1 {
		t.Fatalf("Generation() = %d, want %d", got, writers+1)
	}
	parity, err := log.Verify()
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !parity.Consistent || !parity.Contiguous || parity.Entries != writers || parity.Last != writers {
		t.Fatalf("Verify() = %+v, want %d contiguous entries", parity, writers)
	}
}
