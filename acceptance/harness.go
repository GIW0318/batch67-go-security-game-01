package acceptance

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	dpb "gsb/batch67-go-game-av-01"
)

const (
	DefaultFrames = 100000
	DefaultGaps   = 200
	DefaultSeed   = int64(74357)
)

// Options controls one deterministic long-stream acceptance run.
type Options struct {
	Seed              int64
	Frames            int
	Gaps              int
	FrameNumBits      uint
	Slots             int
	MaxGap            uint64
	Window            int
	PeriodicKeyFrames int
}

// LatencyReport contains per-Decode wall-time samples.
type LatencyReport struct {
	Count   int
	Min     time.Duration
	Median  time.Duration
	P95     time.Duration
	P99     time.Duration
	P999    time.Duration
	Max     time.Duration
	Average time.Duration
	Samples []int64
}

// Report is the measured result of one long-stream run.
type Report struct {
	Options         Options
	Elapsed         time.Duration
	Outputs         int
	ExpectedOutput  int
	GapRecords      int
	WrapTransitions uint64
	Stats           dpb.DpbStats
	Latency         LatencyReport
	RSSBytes        uint64
	HeapInuse       uint64
	HeapSys         uint64
	NumGC           uint32
	OccupiedSlots   int
}

// RunCorrectness executes the 100k-frame style stream and checks the complete
// display order/count oracle. Every gap is small enough for the configured
// limit; dependencies always name retained slots.
func RunCorrectness(opts Options) (*Report, error) {
	if opts.Frames <= 0 {
		opts.Frames = DefaultFrames
	}
	if opts.Gaps < 0 || opts.Gaps > opts.Frames-1 {
		return nil, fmt.Errorf("invalid gap count %d for %d frames", opts.Gaps, opts.Frames)
	}
	if opts.FrameNumBits == 0 || opts.FrameNumBits > 16 {
		opts.FrameNumBits = 16
	}
	if opts.Slots <= 0 {
		opts.Slots = 32
	}
	if opts.MaxGap == 0 {
		opts.MaxGap = 16
	}
	if opts.Window <= 0 {
		opts.Window = 8
	}

	chain := dpb.NewDpbRefChain(dpb.DpbConfig{
		Slots:        opts.Slots,
		FrameNumBits: opts.FrameNumBits,
		MaxGap:       opts.MaxGap,
		MaxConceal:   opts.Frames + 1,
	})
	rng := rand.New(rand.NewSource(opts.Seed))
	gapSkip := make(map[int]uint64, opts.Gaps)
	if opts.Gaps > 0 {
		positions := rng.Perm(opts.Frames - 1)
		for i := 0; i < opts.Gaps; i++ {
			gapSkip[positions[i]+1] = uint64(1 + rng.Intn(7))
		}
	}

	modulus := uint64(1) << opts.FrameNumBits
	batchCount := (opts.Frames + opts.Window - 1) / opts.Window
	batchSlots := make([][]int, batchCount)
	batchPermutations := make([][]int, batchCount)
	outputPOCs := make([]int, 0, opts.Frames)
	latencySamples := make([]int64, 0, opts.Frames)

	coordinate := uint64(0)
	previousSlot := -1
	started := time.Now()

	for frameIndex := 0; frameIndex < opts.Frames; frameIndex++ {
		if frameIndex > 0 {
			if skip, ok := gapSkip[frameIndex]; ok {
				coordinate += skip + 1
			} else {
				coordinate++
			}
		}

		batchIndex := frameIndex / opts.Window
		position := frameIndex % opts.Window
		batchSize := opts.Window
		if batchIndex*opts.Window+batchSize > opts.Frames {
			batchSize = opts.Frames - batchIndex*opts.Window
		}
		if position == 0 {
			batchSlots[batchIndex] = make([]int, 0, batchSize)
			batchPermutations[batchIndex] = rng.Perm(batchSize)
		}

		poc := batchIndex*opts.Window + batchPermutations[batchIndex][position]
		frameNum := coordinate % modulus
		spec := dpb.FrameSpec{FrameNum: frameNum, POC: poc}
		isKeyFrame := frameIndex == 0 ||
			(opts.PeriodicKeyFrames > 0 && frameIndex%opts.PeriodicKeyFrames == 0)
		if isKeyFrame {
			spec.KeyFrame = true
		} else {
			spec.Refs = []int{previousSlot}
		}

		decodeStart := time.Now()
		report, err := chain.Decode(spec)
		latencySamples = append(latencySamples, time.Since(decodeStart).Nanoseconds())
		if err != nil {
			return nil, fmt.Errorf("frame %d (num=%d poc=%d) Decode: %w", frameIndex, frameNum, poc, err)
		}
		if report.Slot < 0 || report.Slot >= opts.Slots {
			return nil, fmt.Errorf("frame %d allocated invalid slot %d", frameIndex, report.Slot)
		}
		if !report.Decodable {
			return nil, fmt.Errorf("frame %d (num=%d) unexpectedly undecodable", frameIndex, frameNum)
		}
		batchSlots[batchIndex] = append(batchSlots[batchIndex], report.Slot)
		previousSlot = report.Slot

		if position != batchSize-1 {
			continue
		}

		expectedPOCs := make([]int, batchSize)
		for offset := range expectedPOCs {
			expectedPOCs[offset] = batchIndex*opts.Window + offset
		}
		batchPOCs := make([]int, 0, batchSize)
		for {
			slot, ok := chain.NextOutput()
			if !ok {
				break
			}
			state, ok := chain.Slot(slot)
			if !ok {
				return nil, fmt.Errorf("NextOutput returned occupied-check failure for slot %d", slot)
			}
			batchPOCs = append(batchPOCs, state.POC)
			if err := chain.ReleaseOutput(slot); err != nil {
				return nil, fmt.Errorf("release batch %d slot %d: %w", batchIndex, slot, err)
			}
		}
		if !equalInts(batchPOCs, expectedPOCs) {
			return nil, fmt.Errorf("batch %d output order/count mismatch: got %v want %v", batchIndex, batchPOCs, expectedPOCs)
		}
		outputPOCs = append(outputPOCs, batchPOCs...)

		for _, slot := range batchSlots[batchIndex] {
			if err := chain.MarkReference(slot, false); err != nil {
				return nil, fmt.Errorf("mark batch slot %d recyclable: %w", slot, err)
			}
		}
	}
	elapsed := time.Since(started)

	if len(outputPOCs) != opts.Frames {
		return nil, fmt.Errorf("output count %d, want %d", len(outputPOCs), opts.Frames)
	}
	for i, poc := range outputPOCs {
		if poc != i {
			return nil, fmt.Errorf("global output order mismatch at %d: POC %d", i, poc)
		}
	}

	stats := chain.Stats()
	if stats.Decoded != opts.Frames {
		return nil, fmt.Errorf("Decoded stats=%d want %d", stats.Decoded, opts.Frames)
	}
	if stats.Dropped != 0 {
		return nil, fmt.Errorf("Dropped stats=%d want 0", stats.Dropped)
	}
	if stats.Outputs != opts.Frames {
		return nil, fmt.Errorf("Outputs stats=%d want %d", stats.Outputs, opts.Frames)
	}
	if stats.Gaps != opts.Gaps {
		return nil, fmt.Errorf("Gap stats=%d want %d", stats.Gaps, opts.Gaps)
	}
	if opts.PeriodicKeyFrames == 0 && len(chain.Gaps()) != opts.Gaps {
		return nil, fmt.Errorf("Gaps records=%d want %d", len(chain.Gaps()), opts.Gaps)
	}
	if stats.Conceals != 0 || stats.Resets != 0 {
		expectedResets := 0
		if opts.PeriodicKeyFrames > 0 {
			expectedResets = (opts.Frames - 1) / opts.PeriodicKeyFrames
		}
		if stats.Conceals != 0 || stats.Resets != expectedResets {
			return nil, fmt.Errorf("unexpected recovery stats conceals=%d resets=%d want resets=%d",
				stats.Conceals, stats.Resets, expectedResets)
		}
	}

	runtime.GC()
	var memStats runtime.MemStats
	runtime.ReadMemStats(&memStats)
	return &Report{
		Options:         opts,
		Elapsed:         elapsed,
		Outputs:         len(outputPOCs),
		ExpectedOutput:  opts.Frames,
		GapRecords:      len(chain.Gaps()),
		WrapTransitions: countWrapTransitions(opts.Frames, gapSkip, modulus),
		Stats:           stats,
		Latency:         summarizeLatency(latencySamples),
		RSSBytes:        readRSSBytes(),
		HeapInuse:       memStats.HeapInuse,
		HeapSys:         memStats.HeapSys,
		NumGC:           memStats.NumGC,
		OccupiedSlots:   len(chain.Slots()),
	}, nil
}

func countWrapTransitions(frames int, gaps map[int]uint64, modulus uint64) uint64 {
	coordinate := uint64(0)
	previousEpoch := uint64(0)
	wraps := uint64(0)
	for i := 1; i < frames; i++ {
		if skip, ok := gaps[i]; ok {
			coordinate += skip + 1
		} else {
			coordinate++
		}
		epoch := coordinate / modulus
		if epoch != previousEpoch {
			wraps += epoch - previousEpoch
			previousEpoch = epoch
		}
	}
	return wraps
}

func equalInts(got, want []int) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func summarizeLatency(samples []int64) LatencyReport {
	if len(samples) == 0 {
		return LatencyReport{}
	}
	sorted := append([]int64(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	var sum int64
	for _, sample := range samples {
		sum += sample
	}
	return LatencyReport{
		Count:   len(samples),
		Min:     time.Duration(sorted[0]),
		Median:  percentileDuration(sorted, 0.50),
		P95:     percentileDuration(sorted, 0.95),
		P99:     percentileDuration(sorted, 0.99),
		P999:    percentileDuration(sorted, 0.999),
		Max:     time.Duration(sorted[len(sorted)-1]),
		Average: time.Duration(sum / int64(len(samples))),
		Samples: samples,
	}
}

func percentileDuration(sorted []int64, quantile float64) time.Duration {
	index := int(math.Ceil(quantile*float64(len(sorted)))) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return time.Duration(sorted[index])
}

func readRSSBytes() uint64 {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "VmRSS:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0
		}
		value, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return 0
		}
		return value * 1024
	}
	return 0
}
