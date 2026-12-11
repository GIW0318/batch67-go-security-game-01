package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-log-rotate-quota"
)

func testRotateConfig() impl.RotateConfig {
	return impl.RotateConfig{
		MaxSegmentBytes:      200,
		MaxSegmentsPerStream: 4,
		MaxTotalBytes:        2000,
	}
}

func newTestRotator(t *testing.T, cfg impl.RotateConfig) *impl.LogRotator {
	t.Helper()
	return impl.NewLogRotator(cfg)
}

func mustRegister(t *testing.T, r *impl.LogRotator, stream string) {
	t.Helper()
	if err := r.Register(stream); err != nil {
		t.Fatalf("Register(%q) failed: %v", stream, err)
	}
}

func mustAppend(t *testing.T, r *impl.LogRotator, stream string, n int64) impl.Segment {
	t.Helper()
	seg, err := r.Append(stream, n)
	if err != nil {
		t.Fatalf("Append(%q, %d) failed: %v", stream, n, err)
	}
	return seg
}

func TestNewRotatorStartsEmpty(t *testing.T) {
	r := newTestRotator(t, testRotateConfig())
	if got := r.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := r.TotalBytes(); got != 0 {
		t.Fatalf("TotalBytes() = %d, want 0", got)
	}
	mustRegister(t, r, "app")
	seg := mustAppend(t, r, "app", 100)
	if seg.Stream != "app" || seg.Seq != 1 || seg.Bytes != 100 || seg.State != impl.SegmentActive {
		t.Fatalf("segment = %+v, want the active first segment of 100 bytes", seg)
	}
	if got := r.ActiveSeq("app"); got != 1 {
		t.Fatalf("ActiveSeq() = %d, want 1", got)
	}
	if got := r.Stats().Streams; got != 1 {
		t.Fatalf("Stats().Streams = %d, want 1", got)
	}
}

func TestConfigureReplacesRotatorLimits(t *testing.T) {
	r := newTestRotator(t, testRotateConfig())
	cfg := impl.RotateConfig{
		MaxSegmentBytes:      300,
		MaxSegmentsPerStream: 5,
		MaxTotalBytes:        5000,
	}
	if err := r.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := r.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 3; i++ {
		stream := fmt.Sprintf("s-%d", i)
		mustRegister(t, r, stream)
		mustAppend(t, r, stream, 100)
	}
	if got := r.StreamCount(); got != 3 {
		t.Fatalf("StreamCount() = %d, want 3", got)
	}
	if got := r.TotalBytes(); got != 300 {
		t.Fatalf("TotalBytes() = %d, want 300", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	r := newTestRotator(t, testRotateConfig())
	cases := []impl.RotateConfig{
		{MaxSegmentBytes: 0, MaxSegmentsPerStream: 4, MaxTotalBytes: 2000},
		{MaxSegmentBytes: 200, MaxSegmentsPerStream: 0, MaxTotalBytes: 2000},
		{MaxSegmentBytes: 200, MaxSegmentsPerStream: 4, MaxTotalBytes: 0},
	}
	for i, cfg := range cases {
		if err := r.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := r.Config(); got != testRotateConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestAppendCreatesActiveSegment(t *testing.T) {
	r := newTestRotator(t, testRotateConfig())
	mustRegister(t, r, "app")
	mustAppend(t, r, "app", 60)
	seg := mustAppend(t, r, "app", 40)
	if seg.Bytes != 100 || seg.State != impl.SegmentActive || seg.Seq != 1 {
		t.Fatalf("segment = %+v, want the active segment at 100 bytes", seg)
	}
	if got := r.SegmentCount("app"); got != 1 {
		t.Fatalf("SegmentCount() = %d, want 1", got)
	}
	if got := r.TotalBytes(); got != 100 {
		t.Fatalf("TotalBytes() = %d, want 100", got)
	}
	if got := r.BytesByStream("app"); got != 100 {
		t.Fatalf("BytesByStream() = %d, want 100", got)
	}
	if got := r.Stats().Appended; got != 2 {
		t.Fatalf("Stats().Appended = %d, want 2", got)
	}
}

func TestAppendRotatesAtSegmentSize(t *testing.T) {
	cfg := testRotateConfig()
	cfg.MaxSegmentBytes = 100
	r := newTestRotator(t, cfg)
	mustRegister(t, r, "app")
	mustAppend(t, r, "app", 60)
	seg := mustAppend(t, r, "app", 60)
	if seg.Seq != 2 || seg.Bytes != 60 || seg.State != impl.SegmentActive {
		t.Fatalf("segment = %+v, want the second active segment", seg)
	}
	if got := r.SegmentCount("app"); got != 2 {
		t.Fatalf("SegmentCount() = %d, want 2", got)
	}
	first, ok := r.SegmentOf("app", 1)
	if !ok || first.State != impl.SegmentSealed || first.Bytes != 60 {
		t.Fatalf("first segment = %+v/%v, want the sealed 60-byte segment", first, ok)
	}
	if got := r.TotalBytes(); got != 120 {
		t.Fatalf("TotalBytes() = %d, want 120", got)
	}
	if got := r.ActiveSeq("app"); got != 2 {
		t.Fatalf("ActiveSeq() = %d, want 2", got)
	}
	if got := r.Stats().Rotated; got != 1 {
		t.Fatalf("Stats().Rotated = %d, want 1", got)
	}
}

func TestRotateSealsActiveSegment(t *testing.T) {
	r := newTestRotator(t, testRotateConfig())
	mustRegister(t, r, "app")
	mustAppend(t, r, "app", 60)
	sealed, err := r.Rotate("app")
	if err != nil {
		t.Fatalf("Rotate failed: %v", err)
	}
	if sealed.Seq != 1 || sealed.Bytes != 60 || sealed.State != impl.SegmentSealed {
		t.Fatalf("segment = %+v, want the sealed first segment", sealed)
	}
	if _, ok := r.ActiveSegment("app"); ok {
		t.Fatalf("ActiveSegment() found one, want none after rotation")
	}
	if got := r.ActiveSeq("app"); got != 0 {
		t.Fatalf("ActiveSeq() = %d, want 0", got)
	}
	next := mustAppend(t, r, "app", 10)
	if next.Seq != 2 || next.State != impl.SegmentActive {
		t.Fatalf("segment = %+v, want a new active segment", next)
	}
	if got := r.Stats().Rotated; got != 1 {
		t.Fatalf("Stats().Rotated = %d, want 1", got)
	}
}

func TestDropOldestReleasesBytes(t *testing.T) {
	r := newTestRotator(t, testRotateConfig())
	mustRegister(t, r, "app")
	mustAppend(t, r, "app", 60)
	if _, err := r.Rotate("app"); err != nil {
		t.Fatalf("Rotate failed: %v", err)
	}
	mustAppend(t, r, "app", 40)
	if _, err := r.Rotate("app"); err != nil {
		t.Fatalf("Rotate failed: %v", err)
	}
	if got := r.TotalBytes(); got != 100 {
		t.Fatalf("TotalBytes() = %d, want 100", got)
	}
	dropped, err := r.DropOldest("app")
	if err != nil {
		t.Fatalf("DropOldest failed: %v", err)
	}
	if dropped.Seq != 1 || dropped.State != impl.SegmentDropped {
		t.Fatalf("segment = %+v, want the dropped first segment", dropped)
	}
	if got := r.TotalBytes(); got != 40 {
		t.Fatalf("TotalBytes() = %d, want 40", got)
	}
	if _, ok := r.SegmentOf("app", 1); ok {
		t.Fatalf("segment 1 still present after DropOldest")
	}
	if got := r.Stats().Dropped; got != 1 {
		t.Fatalf("Stats().Dropped = %d, want 1", got)
	}
}

func TestRegisterRejectsDuplicateStream(t *testing.T) {
	r := newTestRotator(t, testRotateConfig())
	mustRegister(t, r, "app")
	if err := r.Register("app"); !errors.Is(err, impl.ErrDuplicateStream) {
		t.Fatalf("duplicate stream error = %v, want ErrDuplicateStream", err)
	}
	if err := r.Register(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty stream error = %v, want ErrInvalidArgument", err)
	}
	if got := r.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want 1", got)
	}
}

func TestAppendRejectsUnknownStream(t *testing.T) {
	r := newTestRotator(t, testRotateConfig())
	if _, err := r.Append("missing", 10); !errors.Is(err, impl.ErrStreamNotFound) {
		t.Fatalf("append unknown error = %v, want ErrStreamNotFound", err)
	}
	if _, err := r.Rotate("missing"); !errors.Is(err, impl.ErrStreamNotFound) {
		t.Fatalf("rotate unknown error = %v, want ErrStreamNotFound", err)
	}
	if _, err := r.DropOldest("missing"); !errors.Is(err, impl.ErrStreamNotFound) {
		t.Fatalf("drop unknown error = %v, want ErrStreamNotFound", err)
	}
}

func TestAppendRejectsBadSizes(t *testing.T) {
	r := newTestRotator(t, testRotateConfig())
	mustRegister(t, r, "app")
	for _, n := range []int64{0, -5} {
		if _, err := r.Append("app", n); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("size %d error = %v, want ErrInvalidArgument", n, err)
		}
	}
	if _, err := r.Append("app", 201); !errors.Is(err, impl.ErrAppendTooLarge) {
		t.Fatalf("oversized append error = %v, want ErrAppendTooLarge", err)
	}
	if got := r.TotalBytes(); got != 0 {
		t.Fatalf("TotalBytes() = %d, want 0", got)
	}
	if got := r.SegmentCount("app"); got != 0 {
		t.Fatalf("SegmentCount() = %d, want 0", got)
	}
}

func TestSegmentLookupAndEmptyRotation(t *testing.T) {
	r := newTestRotator(t, testRotateConfig())
	mustRegister(t, r, "app")
	if _, ok := r.SegmentOf("app", 99); ok {
		t.Fatalf("SegmentOf(99) = true, want false")
	}
	if _, ok := r.SegmentOf("missing", 1); ok {
		t.Fatalf("SegmentOf on unknown stream = true, want false")
	}
	if _, err := r.Rotate("app"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("rotate without segments error = %v, want ErrInvalidArgument", err)
	}
	if _, err := r.DropOldest("app"); !errors.Is(err, impl.ErrNoSegmentToDrop) {
		t.Fatalf("drop without sealed segments error = %v, want ErrNoSegmentToDrop", err)
	}
}

func TestTotalByteQuotaEnforced(t *testing.T) {
	cfg := testRotateConfig()
	cfg.MaxTotalBytes = 100
	r := newTestRotator(t, cfg)
	mustRegister(t, r, "app")
	mustAppend(t, r, "app", 80)
	if _, err := r.Append("app", 30); !errors.Is(err, impl.ErrByteQuota) {
		t.Fatalf("quota error = %v, want ErrByteQuota", err)
	}
	if got := r.TotalBytes(); got != 80 {
		t.Fatalf("TotalBytes() = %d, want 80", got)
	}
	if got := r.BytesByStream("app"); got != 80 {
		t.Fatalf("BytesByStream() = %d, want 80", got)
	}
	if _, err := r.Rotate("app"); err != nil {
		t.Fatalf("Rotate failed: %v", err)
	}
	if _, err := r.DropOldest("app"); err != nil {
		t.Fatalf("DropOldest failed: %v", err)
	}
	seg := mustAppend(t, r, "app", 30)
	if seg.Seq != 2 || seg.Bytes != 30 {
		t.Fatalf("segment = %+v, want a new 30-byte segment", seg)
	}
	if got := r.TotalBytes(); got != 30 {
		t.Fatalf("TotalBytes() = %d, want 30", got)
	}
}

func TestSegmentCapRetainsNewest(t *testing.T) {
	cfg := testRotateConfig()
	cfg.MaxSegmentBytes = 100
	cfg.MaxSegmentsPerStream = 2
	cfg.MaxTotalBytes = 1000
	r := newTestRotator(t, cfg)
	mustRegister(t, r, "app")
	mustAppend(t, r, "app", 60)
	mustAppend(t, r, "app", 60)
	seg := mustAppend(t, r, "app", 60)
	if seg.Seq != 3 || seg.State != impl.SegmentActive {
		t.Fatalf("segment = %+v, want the third active segment", seg)
	}
	if got := r.SegmentCount("app"); got != 2 {
		t.Fatalf("SegmentCount() = %d, want 2", got)
	}
	if _, ok := r.SegmentOf("app", 1); ok {
		t.Fatalf("segment 1 still present, want it dropped by retention")
	}
	if got := r.TotalBytes(); got != 120 {
		t.Fatalf("TotalBytes() = %d, want 120", got)
	}
	if got := r.Stats().Dropped; got != 1 {
		t.Fatalf("Stats().Dropped = %d, want 1", got)
	}
}

func TestSnapshotRestoresStreamsAndSegments(t *testing.T) {
	r := newTestRotator(t, testRotateConfig())
	mustRegister(t, r, "s1")
	mustAppend(t, r, "s1", 60)
	if _, err := r.Rotate("s1"); err != nil {
		t.Fatalf("Rotate failed: %v", err)
	}
	mustAppend(t, r, "s1", 40)
	mustRegister(t, r, "s2")
	mustAppend(t, r, "s2", 80)
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewLogRotator(testRotateConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.TotalBytes(); got != 180 {
		t.Fatalf("TotalBytes() = %d, want 180", got)
	}
	if got := restored.SegmentCount("s1"); got != 2 {
		t.Fatalf("SegmentCount(s1) = %d, want 2", got)
	}
	first, ok := restored.SegmentOf("s1", 1)
	if !ok || first.State != impl.SegmentSealed || first.Bytes != 60 {
		t.Fatalf("restored segment = %+v/%v, want the sealed first segment", first, ok)
	}
	if got := restored.ActiveSeq("s1"); got != 2 {
		t.Fatalf("ActiveSeq(s1) = %d, want 2", got)
	}
	if got := restored.ActiveSeq("s2"); got != 1 {
		t.Fatalf("ActiveSeq(s2) = %d, want 1", got)
	}
	if got := restored.BytesByStream("s2"); got != 80 {
		t.Fatalf("BytesByStream(s2) = %d, want 80", got)
	}
	order := restored.Order()
	if len(order) != 2 || order[0] != "s1" || order[1] != "s2" {
		t.Fatalf("Order() = %v, want [s1 s2]", order)
	}
}

func TestConcurrentAppendDifferentStreams(t *testing.T) {
	r := newTestRotator(t, testRotateConfig())
	const workers = 8
	for i := 0; i < workers; i++ {
		mustRegister(t, r, fmt.Sprintf("con-%02d", i))
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			stream := fmt.Sprintf("con-%02d", i)
			if _, err := r.Append(stream, 10); err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = r.Append(stream, 10)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("stream %d append failed: %v", i, err)
		}
	}
	if got := r.StreamCount(); got != workers {
		t.Fatalf("StreamCount() = %d, want %d", got, workers)
	}
	if got := r.TotalBytes(); got != int64(workers*20) {
		t.Fatalf("TotalBytes() = %d, want %d", got, workers*20)
	}
	if got := r.Stats().Appended; got != workers*2 {
		t.Fatalf("Stats().Appended = %d, want %d", got, workers*2)
	}
	for i := 0; i < workers; i++ {
		if got := r.BytesByStream(fmt.Sprintf("con-%02d", i)); got != 20 {
			t.Fatalf("stream %d bytes = %d, want 20", i, got)
		}
	}
}
