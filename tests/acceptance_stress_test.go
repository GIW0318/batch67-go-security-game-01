package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-game-av-01"
	"gsb/batch67-go-game-av-01/acceptance"
)

func TestAcceptanceLongStream100KFrames200GapsWrap(t *testing.T) {
	report, err := acceptance.RunCorrectness(acceptance.Options{
		Seed:         acceptance.DefaultSeed,
		Frames:       acceptance.DefaultFrames,
		Gaps:         acceptance.DefaultGaps,
		FrameNumBits: 16,
		Slots:        8,
		MaxGap:       16,
		Window:       8,
	})
	if err != nil {
		t.Fatalf("100k acceptance stream failed: %v", err)
	}
	if report.Outputs != acceptance.DefaultFrames || report.ExpectedOutput != acceptance.DefaultFrames {
		t.Fatalf("outputs = %d/%d", report.Outputs, report.ExpectedOutput)
	}
	if report.GapRecords != acceptance.DefaultGaps {
		t.Fatalf("gap records = %d, want %d", report.GapRecords, acceptance.DefaultGaps)
	}
	if report.WrapTransitions < 1 {
		t.Fatalf("wrap transitions = %d, want at least one 16-bit wrap", report.WrapTransitions)
	}
	if report.Stats.Decoded != acceptance.DefaultFrames || report.Stats.Dropped != 0 ||
		report.Stats.Outputs != acceptance.DefaultFrames || report.Stats.Gaps != acceptance.DefaultGaps ||
		report.Stats.Conceals != 0 || report.Stats.Resets != 0 {
		t.Fatalf("unexpected stats: %+v", report.Stats)
	}
	if report.Latency.Median > 50*time.Microsecond || report.Latency.P99 > 50*time.Microsecond {
		t.Fatalf("latency percentile too high: median=%s p99=%s max=%s",
			report.Latency.Median, report.Latency.P99, report.Latency.Max)
	}
	if report.RSSBytes > 256<<20 {
		t.Fatalf("RSS = %.2f MiB exceeds 256 MiB", float64(report.RSSBytes)/(1024*1024))
	}
}

func TestAcceptance8BitWrapLongStream(t *testing.T) {
	report, err := acceptance.RunCorrectness(acceptance.Options{
		Seed:         74358,
		Frames:       20000,
		Gaps:         40,
		FrameNumBits: 8,
		Slots:        8,
		MaxGap:       16,
		Window:       8,
	})
	if err != nil {
		t.Fatalf("8-bit wrap stream failed: %v", err)
	}
	if report.Outputs != 20000 || report.WrapTransitions == 0 {
		t.Fatalf("outputs=%d wraps=%d", report.Outputs, report.WrapTransitions)
	}
}

func TestLongLivedChainPeriodicRandomAccessPoints(t *testing.T) {
	report, err := acceptance.RunCorrectness(acceptance.Options{
		Seed:              74367,
		Frames:            200000,
		Gaps:              40,
		FrameNumBits:      16,
		Slots:             8,
		MaxGap:            16,
		Window:            8,
		PeriodicKeyFrames: 40000,
	})
	if err != nil {
		t.Fatalf("long-lived periodic key stream failed: %v", err)
	}
	if report.Outputs != 200000 || report.Stats.Resets != 4 {
		t.Fatalf("outputs=%d resets=%d, want 200000 and 4 periodic RAP resets",
			report.Outputs, report.Stats.Resets)
	}
	if report.RSSBytes > 256<<20 {
		t.Fatalf("RSS = %.2f MiB exceeds 256 MiB", float64(report.RSSBytes)/(1024*1024))
	}
	if report.Latency.P99 > 50*time.Microsecond {
		t.Fatalf("p99 latency %s exceeds 50us", report.Latency.P99)
	}
}

func TestWrapGapRecordCrossesFrameNumberBoundary(t *testing.T) {
	cfg := dpbConfig()
	cfg.FrameNumBits = 8
	cfg.MaxGap = 10
	m := impl.NewDpbRefChain(cfg)
	mustDecode(t, m, impl.FrameSpec{FrameNum: 255, POC: 0, KeyFrame: true})
	report := mustDecode(t, m, impl.FrameSpec{FrameNum: 2, POC: 1, Refs: []int{0}})
	if report.Missing != 2 || !report.Decodable {
		t.Fatalf("wrap report = %+v", report)
	}
	gaps := m.Gaps()
	if len(gaps) != 1 || gaps[0] != (impl.GapRecord{From: 0, Count: 2}) {
		t.Fatalf("wrap gaps = %+v", gaps)
	}

	cross := impl.NewDpbRefChain(cfg)
	mustDecode(t, cross, impl.FrameSpec{FrameNum: 254, POC: 0, KeyFrame: true})
	mustDecode(t, cross, impl.FrameSpec{FrameNum: 2, POC: 1, Refs: []int{0}})
	gaps = cross.Gaps()
	if len(gaps) != 1 || gaps[0].From != 255 || gaps[0].Count != 3 {
		t.Fatalf("cross-boundary gaps = %+v", gaps)
	}
}

func TestBoundaryRefsNegativeDuplicateAndBackwards(t *testing.T) {
	cfg := dpbConfig()
	cfg.MaxConceal = 4
	m := impl.NewDpbRefChain(cfg)
	mustDecode(t, m, impl.FrameSpec{FrameNum: 10, POC: 0, KeyFrame: true})

	report := mustDecode(t, m, impl.FrameSpec{FrameNum: 11, POC: 1, Refs: []int{-1, 0, 0}})
	if report.Decodable {
		t.Fatal("negative/duplicate reference was treated as valid")
	}
	if got := m.InvalidSubtree(); len(got) != 1 || got[0] != 1 {
		t.Fatalf("invalid subtree = %v, want [1]", got)
	}
	state, ok := m.Slot(1)
	if !ok || len(state.DependsOn) != 3 || state.DependsOn[0] != -1 {
		t.Fatalf("dependency slice not preserved: %+v ok=%v", state, ok)
	}

	if _, err := m.Decode(impl.FrameSpec{FrameNum: 9, POC: 2}); !errors.Is(err, impl.ErrFrameOrder) {
		t.Fatalf("backwards error = %v, want ErrFrameOrder", err)
	}
	if got := m.Stats(); got.Decoded != 2 || got.Dropped != 1 || m.NextFrameNum() != 11 {
		t.Fatalf("state after backwards rejection changed unexpectedly: %+v cursor=%d", got, m.NextFrameNum())
	}
}

func TestSnapshotRejectsMalformedAndTamperedBytes(t *testing.T) {
	m := newChain()
	mustDecode(t, m, impl.FrameSpec{FrameNum: 10, POC: 0, KeyFrame: true})
	data, err := m.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	cases := map[string][]byte{
		"nil":         nil,
		"short":       []byte("DPB"),
		"bad magic":   append([]byte("DPBREFX"), data[7:]...),
		"truncated":   data[:len(data)-5],
		"tampered":    append(append([]byte(nil), data...), 0),
		"random JSON": []byte("DPBREF1" + string(make([]byte, 16))),
	}
	for name, raw := range cases {
		restored := impl.NewDpbRefChain(dpbConfig())
		if err := restored.Restore(raw); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("%s Restore error = %v, want ErrBadSnapshot", name, err)
		}
	}

	tampered := append([]byte(nil), data...)
	tampered[len(tampered)-1] ^= 0xff
	restored := impl.NewDpbRefChain(dpbConfig())
	if err := restored.Restore(tampered); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("checksum tamper Restore error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentMixedOperationsRaceSafe(t *testing.T) {
	m := impl.NewDpbRefChain(impl.DpbConfig{
		Slots:        32,
		FrameNumBits: 16,
		MaxGap:       100000,
		MaxConceal:   100000,
	})
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for iteration := 0; iteration < 500; iteration++ {
				switch iteration % 6 {
				case 0:
					_, _ = m.Decode(impl.FrameSpec{
						FrameNum: uint64(worker*10000 + iteration),
						POC:      worker*1000 + iteration,
						Refs:     []int{worker % 32},
					})
				case 1:
					_, _ = m.NextOutput()
				case 2:
					_ = m.Stats()
					_ = m.Slots()
					_ = m.Gaps()
					_ = m.InvalidSubtree()
					_ = m.WaitingForKey()
					_ = m.NextFrameNum()
				case 3:
					_ = m.MarkReference(iteration%32, iteration%2 == 0)
					_ = m.ReleaseOutput(iteration % 32)
					_, _ = m.Slot(iteration % 32)
				case 4:
					snapshot, err := m.Snapshot()
					if err == nil {
						_ = m.Restore(snapshot)
					}
				case 5:
					_ = m.Config()
				}
			}
		}(worker)
	}
	wg.Wait()
}

func BenchmarkLongStream100K(b *testing.B) {
	for iteration := 0; iteration < b.N; iteration++ {
		report, err := acceptance.RunCorrectness(acceptance.Options{
			Seed:         int64(iteration + 1),
			Frames:       100000,
			Gaps:         200,
			FrameNumBits: 16,
			Slots:        8,
			MaxGap:       16,
			Window:       8,
		})
		if err != nil {
			b.Fatal(err)
		}
		b.ReportMetric(float64(report.Latency.Average.Nanoseconds()), "ns/decode-avg")
		b.ReportMetric(float64(report.Latency.P99.Nanoseconds()), "ns/decode-p99")
		b.ReportMetric(float64(report.Latency.Max.Nanoseconds()), "ns/decode-max-sample")
	}
}
