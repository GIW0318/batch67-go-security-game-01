package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-topic-log-compaction"
)

func testLogConfig() impl.LogConfig {
	return impl.LogConfig{
		MaxRecords:     64,
		MaxKeys:        32,
		MaxSegments:    16,
		SegmentRecords: 4,
		RetainSegments: 1,
		CompactBudget:  8,
	}
}

func newTopicLog(t *testing.T, cfg impl.LogConfig) *impl.TopicLog {
	t.Helper()
	log := impl.NewTopicLog(cfg)
	if log == nil {
		t.Fatal("NewTopicLog returned nil")
	}
	return log
}

func mustAppendValue(t *testing.T, log *impl.TopicLog, key, value string) impl.AppendReceipt {
	t.Helper()
	receipt, err := log.Append(key, []byte(value))
	if err != nil {
		t.Fatalf("Append(%s, %s): %v", key, value, err)
	}
	return receipt
}

func mustDeleteKey(t *testing.T, log *impl.TopicLog, key string) impl.AppendReceipt {
	t.Helper()
	receipt, err := log.Delete(key)
	if err != nil {
		t.Fatalf("Delete(%s): %v", key, err)
	}
	return receipt
}

func mustReadValue(t *testing.T, log *impl.TopicLog, key string) string {
	t.Helper()
	value, ok := log.Read(key)
	if !ok {
		t.Fatalf("Read(%s) reported no live value", key)
	}
	return string(value)
}

func TestNewLogStartsEmpty(t *testing.T) {
	cfg := testLogConfig()
	log := newTopicLog(t, cfg)
	if got := log.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := log.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := log.RecordCount(); got != 0 {
		t.Fatalf("RecordCount() = %d, want 0", got)
	}
	if got := log.KeyCount(); got != 0 {
		t.Fatalf("KeyCount() = %d, want 0", got)
	}
	if got := log.TombstoneCount(); got != 0 {
		t.Fatalf("TombstoneCount() = %d, want 0", got)
	}
	if got := log.SegmentCount(); got != 0 {
		t.Fatalf("SegmentCount() = %d, want 0", got)
	}
	if got := log.CompactPending(); got != 0 {
		t.Fatalf("CompactPending() = %d, want 0", got)
	}
	if got := log.Watermark(); got != 0 {
		t.Fatalf("Watermark() = %d, want 0", got)
	}
	if got := log.Segments(); len(got) != 0 {
		t.Fatalf("Segments() = %+v, want no segment", got)
	}
	if _, ok := log.Segment(1); ok {
		t.Fatal("Segment(1) reported a segment that was never opened")
	}
	if _, ok := log.Read("k1"); ok {
		t.Fatal("Read reported a value that was never appended")
	}
	stat := log.OffsetStat()
	want := impl.OffsetStat{Consistent: true, Generation: 1}
	if stat != want {
		t.Fatalf("OffsetStat() = %+v, want %+v", stat, want)
	}
	report := log.Reconcile()
	wantReport := impl.ReconcileReport{Consistent: true, Generation: 1}
	if report != wantReport {
		t.Fatalf("Reconcile() = %+v, want %+v", report, wantReport)
	}
	stats := log.Stats()
	if stats != (impl.LogStats{Generation: 1}) {
		t.Fatalf("Stats() = %+v, want an empty log at generation 1", stats)
	}
	if got := mustAppendValue(t, log, "k1", "v1"); got != (impl.AppendReceipt{Seq: 1, Segment: 1, Records: 1, Generation: 2}) {
		t.Fatalf("Append(k1, v1) = %+v, want the first record of segment 1", got)
	}
	if got := log.RecordCount(); got != 1 {
		t.Fatalf("RecordCount() = %d, want 1", got)
	}
	if got := log.KeyCount(); got != 1 {
		t.Fatalf("KeyCount() = %d, want 1", got)
	}
	if got := log.SegmentCount(); got != 1 {
		t.Fatalf("SegmentCount() = %d, want 1", got)
	}
	if got := log.Segments(); len(got) != 1 || got[0] != (impl.SegmentSummary{Number: 1, Records: 1, Live: true}) {
		t.Fatalf("Segments() = %+v, want one live segment", got)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testLogConfig()
	log := newTopicLog(t, cfg)
	wider := cfg
	wider.MaxRecords = 128
	wider.MaxKeys = 64
	wider.MaxSegments = 32
	wider.SegmentRecords = 8
	wider.RetainSegments = 2
	wider.CompactBudget = 16
	if err := log.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := log.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := log.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	broken := wider
	broken.RetainSegments = wider.MaxSegments + 1
	if err := log.Configure(broken); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure with a retained tail above the segment limit = %v, want ErrInvalidArgument", err)
	}
	if got := log.Config(); got != wider {
		t.Fatalf("Config() after the rejected configuration = %+v, want %+v", got, wider)
	}
	if got := log.Generation(); got != 2 {
		t.Fatalf("Generation() after the rejected configuration = %d, want 2", got)
	}
	if err := log.Configure(cfg); err != nil {
		t.Fatalf("Configure back to the narrower bounds: %v", err)
	}
	if got := log.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := log.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after two accepted configurations", got)
	}
	narrow := cfg
	narrow.SegmentRecords = 2
	if err := log.Configure(narrow); err != nil {
		t.Fatalf("Configure with smaller segments: %v", err)
	}
	if got := log.Config(); got != narrow {
		t.Fatalf("Config() = %+v, want %+v", got, narrow)
	}
	if got := log.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after three accepted configurations", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testLogConfig()
	log := newTopicLog(t, cfg)
	cases := []struct {
		name string
		cfg  impl.LogConfig
	}{
		{"zero records", impl.LogConfig{MaxRecords: 0, MaxKeys: 8, MaxSegments: 4, SegmentRecords: 2, RetainSegments: 1, CompactBudget: 2}},
		{"negative keys", impl.LogConfig{MaxRecords: 8, MaxKeys: -1, MaxSegments: 4, SegmentRecords: 2, RetainSegments: 1, CompactBudget: 2}},
		{"zero segments", impl.LogConfig{MaxRecords: 8, MaxKeys: 8, MaxSegments: 0, SegmentRecords: 2, RetainSegments: 1, CompactBudget: 2}},
		{"zero segment records", impl.LogConfig{MaxRecords: 8, MaxKeys: 8, MaxSegments: 4, SegmentRecords: 0, RetainSegments: 1, CompactBudget: 2}},
		{"zero retained segments", impl.LogConfig{MaxRecords: 8, MaxKeys: 8, MaxSegments: 4, SegmentRecords: 2, RetainSegments: 0, CompactBudget: 2}},
		{"negative budget", impl.LogConfig{MaxRecords: 8, MaxKeys: 8, MaxSegments: 4, SegmentRecords: 2, RetainSegments: 1, CompactBudget: -3}},
		{"retained tail above segments", impl.LogConfig{MaxRecords: 8, MaxKeys: 8, MaxSegments: 4, SegmentRecords: 2, RetainSegments: 5, CompactBudget: 2}},
	}
	for _, testCase := range cases {
		if err := log.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := log.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := log.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := log.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := log.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestAppendAndReadDistinctKeys(t *testing.T) {
	cfg := testLogConfig()
	log := newTopicLog(t, cfg)
	if got := mustAppendValue(t, log, "a", "a1"); got != (impl.AppendReceipt{Seq: 1, Segment: 1, Records: 1, Generation: 2}) {
		t.Fatalf("Append(a) = %+v, want the first record of segment 1", got)
	}
	if got := mustAppendValue(t, log, "b", "b1"); got != (impl.AppendReceipt{Seq: 2, Segment: 1, Records: 2, Generation: 3}) {
		t.Fatalf("Append(b) = %+v, want the second record of segment 1", got)
	}
	if got := mustAppendValue(t, log, "c", "c1"); got != (impl.AppendReceipt{Seq: 3, Segment: 1, Records: 3, Generation: 4}) {
		t.Fatalf("Append(c) = %+v, want the third record of segment 1", got)
	}
	if got := mustAppendValue(t, log, "d", "d1"); got != (impl.AppendReceipt{Seq: 4, Segment: 1, Records: 4, Generation: 5}) {
		t.Fatalf("Append(d) = %+v, want the fourth record of segment 1", got)
	}
	if got := mustAppendValue(t, log, "e", "e1"); got != (impl.AppendReceipt{Seq: 5, Segment: 2, Records: 5, Generation: 6}) {
		t.Fatalf("Append(e) = %+v, want the first record of segment 2", got)
	}
	for _, testCase := range []struct{ key, value string }{{"a", "a1"}, {"b", "b1"}, {"c", "c1"}, {"d", "d1"}, {"e", "e1"}} {
		if got := mustReadValue(t, log, testCase.key); got != testCase.value {
			t.Fatalf("Read(%s) = %q, want %q", testCase.key, got, testCase.value)
		}
	}
	if value, ok := log.Read("z"); ok || value != nil {
		t.Fatalf("Read(z) = %q/%v, want no value", value, ok)
	}
	if got := log.RecordCount(); got != 5 {
		t.Fatalf("RecordCount() = %d, want 5", got)
	}
	if got := log.KeyCount(); got != 5 {
		t.Fatalf("KeyCount() = %d, want 5", got)
	}
	if got := log.TombstoneCount(); got != 0 {
		t.Fatalf("TombstoneCount() = %d, want 0", got)
	}
	if got := log.SegmentCount(); got != 2 {
		t.Fatalf("SegmentCount() = %d, want 2", got)
	}
	if got := log.CompactPending(); got != 0 {
		t.Fatalf("CompactPending() = %d, want 0", got)
	}
	segments := log.Segments()
	wantSegments := []impl.SegmentSummary{{Number: 1, Records: 4, Live: true}, {Number: 2, Records: 1, Live: true}}
	if len(segments) != len(wantSegments) || segments[0] != wantSegments[0] || segments[1] != wantSegments[1] {
		t.Fatalf("Segments() = %+v, want %+v", segments, wantSegments)
	}
	if got, ok := log.Segment(2); !ok || got != wantSegments[1] {
		t.Fatalf("Segment(2) = %+v/%v, want the second segment", got, ok)
	}
	if _, ok := log.Segment(3); ok {
		t.Fatal("Segment(3) reported a segment that was never opened")
	}
	stat := log.OffsetStat()
	wantStat := impl.OffsetStat{AppendOffset: 5, LiveRecords: 5, Consistent: true, Generation: 6}
	if stat != wantStat {
		t.Fatalf("OffsetStat() = %+v, want %+v", stat, wantStat)
	}
	report := log.Reconcile()
	wantReport := impl.ReconcileReport{Segments: 2, Records: 5, Indexed: 5, AppendOffset: 5, Lag: 5, Consistent: true, Generation: 6}
	if report != wantReport {
		t.Fatalf("Reconcile() = %+v, want %+v", report, wantReport)
	}
	stats := log.Stats()
	wantStats := impl.LogStats{Records: 5, Keys: 5, Segments: 2, Appends: 5, Generation: 6}
	if stats != wantStats {
		t.Fatalf("Stats() = %+v, want %+v", stats, wantStats)
	}
}

func TestDeleteAppendsTombstone(t *testing.T) {
	cfg := testLogConfig()
	cfg.SegmentRecords = 2
	cfg.RetainSegments = 1
	log := newTopicLog(t, cfg)
	mustAppendValue(t, log, "x", "x1")
	mustAppendValue(t, log, "y", "y1")
	mustAppendValue(t, log, "z", "z1")
	if got := mustDeleteKey(t, log, "y"); got != (impl.AppendReceipt{Seq: 4, Segment: 2, Superseded: true, Records: 4, Generation: 5}) {
		t.Fatalf("Delete(y) = %+v, want a tombstone in segment 2 at generation 5", got)
	}
	if got := log.RecordCount(); got != 4 {
		t.Fatalf("RecordCount() = %d, want 4", got)
	}
	if got := log.KeyCount(); got != 2 {
		t.Fatalf("KeyCount() = %d, want 2 live keys", got)
	}
	if got := log.TombstoneCount(); got != 1 {
		t.Fatalf("TombstoneCount() = %d, want 1", got)
	}
	if got := log.SegmentCount(); got != 2 {
		t.Fatalf("SegmentCount() = %d, want 2", got)
	}
	if got := log.CompactPending(); got != 1 {
		t.Fatalf("CompactPending() = %d, want the superseded record outside the tail", got)
	}
	if got := mustReadValue(t, log, "x"); got != "x1" {
		t.Fatalf("Read(x) = %q, want x1", got)
	}
	if got := mustReadValue(t, log, "z"); got != "z1" {
		t.Fatalf("Read(z) = %q, want z1", got)
	}
	report, err := log.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	want := impl.CompactReport{
		RecordsBefore:  4,
		RecordsAfter:   3,
		Examined:       2,
		Dropped:        1,
		SegmentsBefore: 2,
		SegmentsAfter:  2,
		CompactOffset:  1,
		Generation:     6,
	}
	if report != want {
		t.Fatalf("Compact() = %+v, want %+v", report, want)
	}
	if got := log.RecordCount(); got != 3 {
		t.Fatalf("RecordCount() after the pass = %d, want 3", got)
	}
	if got := log.TombstoneCount(); got != 1 {
		t.Fatalf("TombstoneCount() after the pass = %d, want the tail tombstone", got)
	}
	if got := log.CompactPending(); got != 0 {
		t.Fatalf("CompactPending() after the pass = %d, want 0", got)
	}
	again, err := log.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	wantAgain := impl.CompactReport{
		RecordsBefore:  3,
		RecordsAfter:   3,
		Examined:       1,
		Dropped:        0,
		SegmentsBefore: 2,
		SegmentsAfter:  2,
		CompactOffset:  1,
		Generation:     6,
	}
	if again != wantAgain {
		t.Fatalf("second Compact() = %+v, want %+v", again, wantAgain)
	}
	stats := log.Stats()
	if stats.Compactions != 2 || stats.Dropped != 1 || stats.Rejected != 0 || stats.Generation != 6 {
		t.Fatalf("Stats() = %+v, want two passes and one dropped record", stats)
	}
}

func TestBeginCommitCompact(t *testing.T) {
	cfg := testLogConfig()
	cfg.SegmentRecords = 2
	cfg.RetainSegments = 1
	log := newTopicLog(t, cfg)
	mustAppendValue(t, log, "k1", "v1")
	mustAppendValue(t, log, "k2", "v2")
	mustAppendValue(t, log, "k3", "v3")
	mustAppendValue(t, log, "k4", "v4")
	token, err := log.BeginCompact()
	if err != nil {
		t.Fatalf("BeginCompact: %v", err)
	}
	if token.ID == "" || token.Offset != 4 || token.Segments != 2 || token.Eligible != 2 || token.Pending != 0 || token.Generation != 5 {
		t.Fatalf("BeginCompact = %+v, want a preparation over segment 1 at generation 5", token)
	}
	if got := log.Generation(); got != 5 {
		t.Fatalf("Generation() after the preparation = %d, want 5", got)
	}
	if _, err := log.BeginCompact(); !errors.Is(err, impl.ErrCompactOpen) {
		t.Fatalf("second BeginCompact = %v, want ErrCompactOpen", err)
	}
	report, err := log.CommitCompact(token)
	if err != nil {
		t.Fatalf("CommitCompact: %v", err)
	}
	want := impl.CompactReport{
		RecordsBefore:  4,
		RecordsAfter:   4,
		Examined:       2,
		Dropped:        0,
		SegmentsBefore: 2,
		SegmentsAfter:  2,
		CompactOffset:  0,
		Generation:     5,
	}
	if report != want {
		t.Fatalf("CommitCompact() = %+v, want %+v", report, want)
	}
	if _, err := log.CommitCompact(token); !errors.Is(err, impl.ErrCompactMissing) {
		t.Fatalf("second CommitCompact = %v, want ErrCompactMissing", err)
	}
	second, err := log.BeginCompact()
	if err != nil {
		t.Fatalf("BeginCompact: %v", err)
	}
	if err := log.AbortCompact(second); err != nil {
		t.Fatalf("AbortCompact: %v", err)
	}
	if _, err := log.CommitCompact(second); !errors.Is(err, impl.ErrCompactMissing) {
		t.Fatalf("CommitCompact after the abort = %v, want ErrCompactMissing", err)
	}
	if err := log.AbortCompact(second); !errors.Is(err, impl.ErrCompactMissing) {
		t.Fatalf("second AbortCompact = %v, want ErrCompactMissing", err)
	}
	if got := log.RecordCount(); got != 4 {
		t.Fatalf("RecordCount() = %d, want 4", got)
	}
	if got := log.Generation(); got != 5 {
		t.Fatalf("Generation() = %d, want 5 after a pass that dropped nothing", got)
	}
	stats := log.Stats()
	if stats.Compactions != 1 || stats.Dropped != 0 || stats.Rejected != 4 || stats.Generation != 5 {
		t.Fatalf("Stats() = %+v, want one committed pass and four rejections", stats)
	}
}

func TestAdvanceWatermarkAndReconcile(t *testing.T) {
	cfg := testLogConfig()
	log := newTopicLog(t, cfg)
	mustAppendValue(t, log, "a", "a1")
	mustAppendValue(t, log, "b", "b1")
	mustAppendValue(t, log, "c", "c1")
	mustAppendValue(t, log, "d", "d1")
	if err := log.AdvanceWatermark(0); !errors.Is(err, impl.ErrOffsetOrder) {
		t.Fatalf("AdvanceWatermark(0) = %v, want ErrOffsetOrder", err)
	}
	if err := log.AdvanceWatermark(2); err != nil {
		t.Fatalf("AdvanceWatermark(2): %v", err)
	}
	if got := log.Watermark(); got != 2 {
		t.Fatalf("Watermark() = %d, want 2", got)
	}
	if err := log.AdvanceWatermark(2); !errors.Is(err, impl.ErrOffsetOrder) {
		t.Fatalf("AdvanceWatermark(2) again = %v, want ErrOffsetOrder", err)
	}
	if err := log.AdvanceWatermark(5); !errors.Is(err, impl.ErrOffsetAhead) {
		t.Fatalf("AdvanceWatermark(5) = %v, want ErrOffsetAhead", err)
	}
	if got := log.Generation(); got != 6 {
		t.Fatalf("Generation() = %d, want 6 after one accepted move", got)
	}
	if err := log.AdvanceWatermark(4); err != nil {
		t.Fatalf("AdvanceWatermark(4): %v", err)
	}
	stat := log.OffsetStat()
	wantStat := impl.OffsetStat{AppendOffset: 4, LiveRecords: 4, Watermark: 4, Consistent: true, Generation: 7}
	if stat != wantStat {
		t.Fatalf("OffsetStat() = %+v, want %+v", stat, wantStat)
	}
	report := log.Reconcile()
	wantReport := impl.ReconcileReport{Segments: 1, Records: 4, Indexed: 4, AppendOffset: 4, Watermark: 4, Lag: 0, Consistent: true, Generation: 7}
	if report != wantReport {
		t.Fatalf("Reconcile() = %+v, want %+v", report, wantReport)
	}
	stats := log.Stats()
	if stats.Watermark != 4 || stats.Generation != 7 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want the watermark at 4 and two rejections", stats)
	}
}

func TestAppendRejectsInvalidInput(t *testing.T) {
	cfg := testLogConfig()
	cfg.MaxKeys = 2
	log := newTopicLog(t, cfg)
	if _, err := log.Append("", []byte("v")); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Append with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, err := log.Append("k", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Append with a nil payload = %v, want ErrInvalidArgument", err)
	}
	if _, err := log.Append("k", []byte{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Append with an empty payload = %v, want ErrInvalidArgument", err)
	}
	mustAppendValue(t, log, "k1", "v1")
	mustAppendValue(t, log, "k2", "v2")
	if _, err := log.Append("k3", []byte("v3")); !errors.Is(err, impl.ErrCapacity) {
		t.Fatalf("Append beyond the key ceiling = %v, want ErrCapacity", err)
	}
	if _, err := log.Delete(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Delete with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, err := log.Delete("k9"); !errors.Is(err, impl.ErrKeyMissing) {
		t.Fatalf("Delete of an unknown key = %v, want ErrKeyMissing", err)
	}
	if got := log.RecordCount(); got != 2 {
		t.Fatalf("RecordCount() = %d, want 2", got)
	}
	if got := log.KeyCount(); got != 2 {
		t.Fatalf("KeyCount() = %d, want 2", got)
	}
	if got := log.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3", got)
	}
	stats := log.Stats()
	if stats.Rejected != 6 || stats.Appends != 2 || stats.Deletes != 0 {
		t.Fatalf("Stats() = %+v, want two appends and six rejections", stats)
	}
}

func TestDeleteRejectsUnknownAndRepeatedKey(t *testing.T) {
	cfg := testLogConfig()
	log := newTopicLog(t, cfg)
	mustAppendValue(t, log, "x", "x1")
	if got := mustDeleteKey(t, log, "x"); got != (impl.AppendReceipt{Seq: 2, Segment: 1, Superseded: true, Records: 2, Generation: 3}) {
		t.Fatalf("Delete(x) = %+v, want a tombstone at generation 3", got)
	}
	if _, err := log.Delete("x"); !errors.Is(err, impl.ErrKeyMissing) {
		t.Fatalf("second Delete(x) = %v, want ErrKeyMissing", err)
	}
	if _, err := log.Delete("y"); !errors.Is(err, impl.ErrKeyMissing) {
		t.Fatalf("Delete of an unknown key = %v, want ErrKeyMissing", err)
	}
	if got := log.RecordCount(); got != 2 {
		t.Fatalf("RecordCount() = %d, want 2", got)
	}
	if got := log.KeyCount(); got != 0 {
		t.Fatalf("KeyCount() = %d, want no live key", got)
	}
	if got := log.TombstoneCount(); got != 1 {
		t.Fatalf("TombstoneCount() = %d, want 1", got)
	}
	if got := log.SegmentCount(); got != 1 {
		t.Fatalf("SegmentCount() = %d, want 1", got)
	}
	if got := log.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3", got)
	}
	stats := log.Stats()
	if stats.Rejected != 2 || stats.Appends != 1 || stats.Deletes != 1 || stats.Tombstones != 1 {
		t.Fatalf("Stats() = %+v, want one delete and two rejections", stats)
	}
}

func TestCompactBudgetIsEnforced(t *testing.T) {
	cfg := testLogConfig()
	cfg.SegmentRecords = 2
	cfg.RetainSegments = 1
	cfg.CompactBudget = 2
	log := newTopicLog(t, cfg)
	mustAppendValue(t, log, "a", "a1")
	mustAppendValue(t, log, "b", "b1")
	mustDeleteKey(t, log, "a")
	mustDeleteKey(t, log, "b")
	mustAppendValue(t, log, "c", "c1")
	if got := log.CompactPending(); got != 4 {
		t.Fatalf("CompactPending() = %d, want four records outside the tail", got)
	}
	first, err := log.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	wantFirst := impl.CompactReport{
		RecordsBefore:  5,
		RecordsAfter:   3,
		Examined:       2,
		Dropped:        2,
		SegmentsBefore: 3,
		SegmentsAfter:  2,
		Retired:        1,
		CompactOffset:  2,
		Generation:     7,
	}
	if first != wantFirst {
		t.Fatalf("first Compact() = %+v, want %+v", first, wantFirst)
	}
	if got := log.SegmentCount(); got != 2 {
		t.Fatalf("SegmentCount() = %d, want the emptied segment retired", got)
	}
	if summary, ok := log.Segment(1); !ok || summary.Live {
		t.Fatalf("Segment(1) = %+v/%v, want the retired first segment", summary, ok)
	}
	if got := log.CompactPending(); got != 2 {
		t.Fatalf("CompactPending() after the first pass = %d, want the two tail tombstones", got)
	}
	second, err := log.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	wantSecond := impl.CompactReport{
		RecordsBefore:  3,
		RecordsAfter:   1,
		Examined:       2,
		Dropped:        2,
		SegmentsBefore: 2,
		SegmentsAfter:  1,
		Retired:        1,
		CompactOffset:  4,
		Generation:     8,
	}
	if second != wantSecond {
		t.Fatalf("second Compact() = %+v, want %+v", second, wantSecond)
	}
	if got := log.RecordCount(); got != 1 {
		t.Fatalf("RecordCount() = %d, want the single live record", got)
	}
	if got := log.KeyCount(); got != 1 {
		t.Fatalf("KeyCount() = %d, want 1", got)
	}
	if got := log.TombstoneCount(); got != 0 {
		t.Fatalf("TombstoneCount() = %d, want 0", got)
	}
	if got := mustReadValue(t, log, "c"); got != "c1" {
		t.Fatalf("Read(c) = %q, want c1", got)
	}
	if got := log.CompactPending(); got != 0 {
		t.Fatalf("CompactPending() after the second pass = %d, want 0", got)
	}
	if got := log.Segments(); len(got) != 1 || got[0] != (impl.SegmentSummary{Number: 3, Records: 1, Live: true}) {
		t.Fatalf("Segments() = %+v, want the third segment only", got)
	}
	stats := log.Stats()
	if stats.Compactions != 2 || stats.Dropped != 4 || stats.Rejected != 0 || stats.Generation != 8 {
		t.Fatalf("Stats() = %+v, want two passes that dropped four records", stats)
	}
}

func TestRecordAndSegmentLimits(t *testing.T) {
	cfg := testLogConfig()
	cfg.MaxRecords = 4
	cfg.MaxKeys = 4
	cfg.MaxSegments = 2
	cfg.SegmentRecords = 1
	cfg.RetainSegments = 1
	log := newTopicLog(t, cfg)
	mustAppendValue(t, log, "a", "a1")
	mustAppendValue(t, log, "b", "b1")
	if _, err := log.Append("c", []byte("c1")); !errors.Is(err, impl.ErrSegmentLimit) {
		t.Fatalf("Append beyond the segment limit = %v, want ErrSegmentLimit", err)
	}
	if got := log.RecordCount(); got != 2 {
		t.Fatalf("RecordCount() = %d, want 2", got)
	}
	if got := log.SegmentCount(); got != 2 {
		t.Fatalf("SegmentCount() = %d, want 2", got)
	}
	tight := testLogConfig()
	tight.MaxRecords = 2
	tight.MaxKeys = 8
	tight.MaxSegments = 8
	tight.SegmentRecords = 1
	second := newTopicLog(t, tight)
	mustAppendValue(t, second, "a", "a1")
	mustAppendValue(t, second, "b", "b1")
	if _, err := second.Append("c", []byte("c1")); !errors.Is(err, impl.ErrCapacity) {
		t.Fatalf("Append beyond the record ceiling = %v, want ErrCapacity", err)
	}
	if got := second.RecordCount(); got != 2 {
		t.Fatalf("RecordCount() = %d, want 2", got)
	}
	if got := second.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3", got)
	}
	stats := second.Stats()
	if stats.Rejected != 1 || stats.Appends != 2 {
		t.Fatalf("Stats() = %+v, want two appends and one rejection", stats)
	}
}

func TestReadThroughLiveAndUnknownSegments(t *testing.T) {
	cfg := testLogConfig()
	cfg.SegmentRecords = 2
	cfg.RetainSegments = 1
	log := newTopicLog(t, cfg)
	mustAppendValue(t, log, "k1", "v1")
	mustAppendValue(t, log, "k2", "v2")
	mustAppendValue(t, log, "k3", "v3")
	cases := []struct {
		segment uint64
		key     string
		value   string
	}{
		{1, "k1", "v1"},
		{1, "k2", "v2"},
		{2, "k3", "v3"},
	}
	for _, testCase := range cases {
		value, err := log.ReadThrough(testCase.segment, testCase.key)
		if err != nil {
			t.Fatalf("ReadThrough(%d, %s): %v", testCase.segment, testCase.key, err)
		}
		if string(value) != testCase.value {
			t.Fatalf("ReadThrough(%d, %s) = %q, want %q", testCase.segment, testCase.key, value, testCase.value)
		}
	}
	if _, err := log.ReadThrough(3, "k3"); !errors.Is(err, impl.ErrHandleMissing) {
		t.Fatalf("ReadThrough of an unknown segment = %v, want ErrHandleMissing", err)
	}
	if _, err := log.ReadThrough(0, "k1"); !errors.Is(err, impl.ErrHandleMissing) {
		t.Fatalf("ReadThrough of segment zero = %v, want ErrHandleMissing", err)
	}
	if _, err := log.ReadThrough(1, "zz"); !errors.Is(err, impl.ErrKeyMissing) {
		t.Fatalf("ReadThrough of an unknown key = %v, want ErrKeyMissing", err)
	}
	if _, err := log.ReadThrough(1, ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ReadThrough with an empty key = %v, want ErrInvalidArgument", err)
	}
	if got := log.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after read-only calls", got)
	}
}

func TestSnapshotRoundTripKeepsLog(t *testing.T) {
	cfg := testLogConfig()
	cfg.SegmentRecords = 2
	cfg.RetainSegments = 1
	cfg.CompactBudget = 4
	log := newTopicLog(t, cfg)
	mustAppendValue(t, log, "a", "a1")
	mustAppendValue(t, log, "b", "b1")
	mustAppendValue(t, log, "c", "c1")
	mustDeleteKey(t, log, "b")
	if err := log.AdvanceWatermark(3); err != nil {
		t.Fatalf("AdvanceWatermark: %v", err)
	}
	if got := log.Generation(); got != 6 {
		t.Fatalf("Generation() = %d, want 6", got)
	}
	data, err := log.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewTopicLog(impl.LogConfig{
		MaxRecords:     2,
		MaxKeys:        2,
		MaxSegments:    2,
		SegmentRecords: 2,
		RetainSegments: 1,
		CompactBudget:  1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 6 {
		t.Fatalf("Generation() after restore = %d, want 6", got)
	}
	if got := fresh.RecordCount(); got != 4 {
		t.Fatalf("RecordCount() after restore = %d, want 4", got)
	}
	if got := fresh.KeyCount(); got != 2 {
		t.Fatalf("KeyCount() after restore = %d, want 2", got)
	}
	if got := fresh.TombstoneCount(); got != 1 {
		t.Fatalf("TombstoneCount() after restore = %d, want 1", got)
	}
	if got := fresh.SegmentCount(); got != 2 {
		t.Fatalf("SegmentCount() after restore = %d, want 2", got)
	}
	if got := fresh.Watermark(); got != 3 {
		t.Fatalf("Watermark() after restore = %d, want 3", got)
	}
	for _, testCase := range []struct{ key, value string }{{"a", "a1"}, {"c", "c1"}} {
		value, ok := fresh.Read(testCase.key)
		if !ok || string(value) != testCase.value {
			t.Fatalf("Read(%s) after restore = %q/%v, want %q", testCase.key, value, ok, testCase.value)
		}
	}
	stat := fresh.OffsetStat()
	wantStat := impl.OffsetStat{AppendOffset: 4, LiveRecords: 4, Superseded: 1, Tombstones: 1, Watermark: 3, Consistent: true, Generation: 6}
	if stat != wantStat {
		t.Fatalf("OffsetStat() after restore = %+v, want %+v", stat, wantStat)
	}
	next := mustAppendValue(t, fresh, "d", "d1")
	if next != (impl.AppendReceipt{Seq: 5, Segment: 3, Records: 5, Generation: 7}) {
		t.Fatalf("Append after restore = %+v, want segment 3 at generation 7", next)
	}
	compacted, err := fresh.Compact()
	if err != nil {
		t.Fatalf("Compact after restore: %v", err)
	}
	wantCompact := impl.CompactReport{
		RecordsBefore:  5,
		RecordsAfter:   3,
		Examined:       4,
		Dropped:        2,
		SegmentsBefore: 3,
		SegmentsAfter:  3,
		CompactOffset:  2,
		Generation:     8,
	}
	if compacted != wantCompact {
		t.Fatalf("Compact after restore = %+v, want %+v", compacted, wantCompact)
	}
	if err := fresh.AdvanceWatermark(5); err != nil {
		t.Fatalf("AdvanceWatermark after restore: %v", err)
	}
	if got := fresh.Generation(); got != 9 {
		t.Fatalf("Generation() = %d, want 9", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	cfg := testLogConfig()
	log := newTopicLog(t, cfg)
	mustAppendValue(t, log, "a", "a1")
	mustAppendValue(t, log, "b", "b1")
	good, err := log.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-topic-log-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := log.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := log.RecordCount(); got != 2 {
			t.Fatalf("RecordCount() after rejected payload %d = %d, want 2", i, got)
		}
		if got := log.KeyCount(); got != 2 {
			t.Fatalf("KeyCount() after rejected payload %d = %d, want 2", i, got)
		}
		if got := log.SegmentCount(); got != 1 {
			t.Fatalf("SegmentCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := log.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", i, got)
		}
	}
	if got := mustAppendValue(t, log, "c", "c1"); got != (impl.AppendReceipt{Seq: 3, Segment: 1, Records: 3, Generation: 4}) {
		t.Fatalf("Append after rejected payloads = %+v, want the third record at generation 4", got)
	}
	stats := log.Stats()
	if stats.Rejected != 4 || stats.Appends != 3 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want three appends and four rejections", stats)
	}
}

func TestParallelDistinctAppends(t *testing.T) {
	cfg := testLogConfig()
	cfg.MaxRecords = 32
	cfg.MaxKeys = 16
	cfg.MaxSegments = 32
	cfg.SegmentRecords = 4
	cfg.RetainSegments = 1
	log := newTopicLog(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			key := fmt.Sprintf("k%d", worker)
			value := fmt.Sprintf("v%d", worker)
			if _, err := log.Append(key, []byte(value)); err != nil {
				failures <- fmt.Errorf("Append(%s): %w", key, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel append: %v", err)
	}
	if got := log.RecordCount(); got != workers {
		t.Fatalf("RecordCount() = %d, want %d", got, workers)
	}
	if got := log.KeyCount(); got != workers {
		t.Fatalf("KeyCount() = %d, want %d", got, workers)
	}
	if got := log.SegmentCount(); got != 2 {
		t.Fatalf("SegmentCount() = %d, want 2", got)
	}
	if got := log.Generation(); got != workers+1 {
		t.Fatalf("Generation() = %d, want %d", got, workers+1)
	}
	for i := 0; i < workers; i++ {
		key := fmt.Sprintf("k%d", i)
		want := fmt.Sprintf("v%d", i)
		if got := mustReadValue(t, log, key); got != want {
			t.Fatalf("Read(%s) = %q, want %q", key, got, want)
		}
	}
	stats := log.Stats()
	if stats.Appends != workers || stats.Rejected != 0 || stats.Records != workers {
		t.Fatalf("Stats() = %+v, want %d accepted appends", stats, workers)
	}
}
