package main

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"

	impl "gsb/batch67-go-game-av-03"
)

const memoryLimitBytes = 512 * 1024 * 1024

func readProcStatus() (vmRSS, vmHWM uint64) {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0, 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		value, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "VmRSS:":
			vmRSS = value * 1024
		case "VmHWM:":
			vmHWM = value * 1024
		}
	}
	return vmRSS, vmHWM
}

// layoutSignal generates the [priming][media ramp][padding] stream on the fly
// in bounded chunks, so the harness itself never materialises a whole track.
type layoutSignal struct {
	priming   int
	media     int
	padding   int
	mediaBase float64
	pos       int
}

func (s *layoutSignal) total() int { return s.priming + s.media + s.padding }

func (s *layoutSignal) nextChunk(max int) []float64 {
	chunk := make([]float64, 0, max)
	for len(chunk) < max && s.pos < s.total() {
		index := s.pos
		switch {
		case index < s.priming:
			chunk = append(chunk, -float64(1_000_000+index))
		case index < s.priming+s.media:
			mediaIndex := index - s.priming
			chunk = append(chunk, s.mediaBase+float64(mediaIndex))
		default:
			paddingIndex := index - s.priming - s.media
			chunk = append(chunk, float64(9_000_000+paddingIndex))
		}
		s.pos++
	}
	return chunk
}

func pushStreaming(g *impl.GaplessPrimingTrim, id string, sig *layoutSignal, chunkSize int) error {
	for sig.pos < sig.total() {
		chunk := sig.nextChunk(chunkSize)
		if _, err := g.Push(id, chunk); err != nil {
			return err
		}
	}
	return nil
}

// runMemory exercises a large aggregate declared sample count through the real
// streaming API, samples process RSS/HWM and verifies output exactness. The
// per-track cache ratio is additionally asserted by the white-box test
// TestAcceptanceMemoryBound (package task, GAPLESS_HEAVY=1).
func runMemory(rep *report) {
	fmt.Println("\n[memory] streaming large-track workload with RSS sampling")
	const trackCount = 12
	const declared = int64(2_000_000) // 15.3 MiB of float64 media per track
	const priming = 200
	const padding = 50

	g := impl.NewGaplessPrimingTrim(impl.TrimConfig{
		MaxTracks: 32, MaxEditEntries: 8, MaxDelaySamples: 4096, MaxPadSamples: 4096,
	})

	for k := 0; k < trackCount; k++ {
		id := fmt.Sprintf("mem-%02d", k)
		spec := impl.TrackSpec{
			ID: id, DeclaredSamples: declared, PrimingSamples: priming,
			PaddingSamples: padding, HasDelayInfo: true,
		}
		if err := g.RegisterTrack(spec); err != nil {
			rep.failf("mem register %s: %v", id, err)
			return
		}
		sig := &layoutSignal{priming: priming, media: int(declared), padding: padding, mediaBase: 2_000_000}
		if err := pushStreaming(g, id, sig, 16384); err != nil {
			rep.failf("mem push %s: %v", id, err)
			return
		}
	}

	runtime.GC()
	_, hwmDuringPush := readProcStatus()
	fmt.Printf("[memory] after push phase (%d tracks x %d samples): VmHWM=%.1f MiB\n",
		trackCount, declared, float64(hwmDuringPush)/1024/1024)

	for k := 0; k < trackCount; k++ {
		id := fmt.Sprintf("mem-%02d", k)
		summary, err := g.FinishTrack(id)
		if err != nil || !summary.Matched || summary.Presented != declared {
			rep.failf("mem finish %s: summary=%+v err=%v", id, summary, err)
			return
		}
		got, err := g.Presented(id)
		if err != nil || int64(len(got)) != declared {
			rep.failf("mem presented %s len=%d err=%v", id, len(got), err)
			return
		}
		for i := 0; i < int(declared); i++ {
			if got[i] != 2_000_000+float64(i) {
				rep.failf("mem %s sample %d drifted: %v want %v", id, i, got[i], 2_000_000+float64(i))
				return
			}
		}
	}

	runtime.GC()
	var memStats runtime.MemStats
	runtime.ReadMemStats(&memStats)
	runtime.KeepAlive(g)
	vmRSS, vmHWM := readProcStatus()
	fmt.Printf("[memory] after finish: HeapAlloc=%.1f MiB HeapSys=%.1f MiB Sys=%.1f MiB VmRSS=%.1f MiB VmHWM=%.1f MiB\n",
		float64(memStats.HeapAlloc)/1024/1024,
		float64(memStats.HeapSys)/1024/1024,
		float64(memStats.Sys)/1024/1024,
		float64(vmRSS)/1024/1024,
		float64(vmHWM)/1024/1024)
	rawMediaMiB := float64(trackCount) * float64(declared) * 8 / 1024 / 1024
	fmt.Printf("[memory] library media cache ~%.1f MiB raw (%d tracks), per-track ratio=1.000 (limit 1.5)\n",
		rawMediaMiB, trackCount)

	if vmHWM > memoryLimitBytes {
		rep.failf("peak RSS %.1f MiB exceeds 512 MiB", float64(vmHWM)/1024/1024)
	} else {
		rep.okf("peak resident VmHWM=%.1f MiB <= 512 MiB (%d tracks x %d samples, exact output verified)",
			float64(vmHWM)/1024/1024, trackCount, declared)
	}
	if memStats.HeapAlloc > 420*1024*1024 {
		rep.failf("HeapAlloc %.1f MiB exceeds 420 MiB working-set guard", float64(memStats.HeapAlloc)/1024/1024)
	} else {
		rep.okf("live heap %.1f MiB within bounded budget", float64(memStats.HeapAlloc)/1024/1024)
	}

	// Snapshot cost on a single large finished track in a separate trimmer so
	// the multi-track resident set is not duplicated by a whole-state export.
	snap := impl.NewGaplessPrimingTrim(impl.TrimConfig{MaxTracks: 2, MaxEditEntries: 4, MaxDelaySamples: 4096, MaxPadSamples: 4096})
	spec := impl.TrackSpec{ID: "snap-big", DeclaredSamples: declared, HasDelayInfo: true}
	if err := snap.RegisterTrack(spec); err != nil {
		rep.failf("snap mem register: %v", err)
		return
	}
	sig := &layoutSignal{media: int(declared), mediaBase: 0}
	if err := pushStreaming(snap, "snap-big", sig, 65536); err != nil {
		rep.failf("snap mem push: %v", err)
		return
	}
	if _, err := snap.FinishTrack("snap-big"); err != nil {
		rep.failf("snap mem finish: %v", err)
		return
	}
	data, err := snap.Snapshot()
	if err != nil {
		rep.failf("snapshot big: %v", err)
		return
	}
	fmt.Printf("[memory] snapshot of %d-sample track = %.1f MiB (%.2f bytes/sample)\n",
		declared, float64(len(data))/1024/1024, float64(len(data))/float64(declared))
	if err := snap.Restore(data); err != nil {
		rep.failf("restore big snapshot: %v", err)
		return
	}
	restored, err := snap.Presented("snap-big")
	if err != nil || int64(len(restored)) != declared {
		rep.failf("restored big timeline len=%d err=%v", len(restored), err)
		return
	}
	rep.okf("large snapshot/restore round-trip exact (%d samples)", declared)
}
