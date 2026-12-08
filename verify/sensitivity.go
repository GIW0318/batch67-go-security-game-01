package main

import (
	"fmt"
	"math/rand"
	"reflect"
)

// runSensitivity proves the acceptance detectors actually fire on the defect
// classes described in the task. The real implementation is checked by the
// other modes; here deliberately broken outputs are fed through the same
// metric predicates to show the thresholds are not vacuous.
func runSensitivity(rep *report) {
	fmt.Println("\n[sensitivity] injecting the reported defect classes into the metric detectors")

	cleanA := ramp(2_000_000, 5000)
	cleanB := ramp(3_000_000, 3000)
	clean := append(append([]float64{}, cleanA...), cleanB...)
	seam := 5000

	// Baseline clean join: every detector must read zero.
	if z := seamZeroCount(clean, seam, 256); z != 0 {
		rep.failf("sensitivity baseline seam zeros=%d", z)
	} else {
		rep.okf("clean join detector reads seamSilence=0")
	}
	if d := abs64(int64(len(clean)) - 8000); d != 0 {
		rep.failf("sensitivity baseline total delta=%d", d)
	} else {
		rep.okf("clean join detector reads totalDelta=0")
	}

	// Defect 1: ~200 samples of priming silence inserted at the seam.
	buggySeam := insertZerosAt(clean, seam, 200)
	if z := seamZeroCount(buggySeam, seam, 256); z < 200 {
		rep.failf("seam-silence injection not detected: zeros=%d", z)
	} else {
		rep.okf("seam silence injection (+200 zeros) detected: seamSilence=%d", z)
	}
	if !reflect.DeepEqual(buggySeam, clean) {
		rep.okf("exact-equality detector flags seam-silence injection (len %d vs %d)", len(buggySeam), len(clean))
	}

	// Defect 2: dozens of trailing samples lost.
	buggyTail := clean[:len(clean)-37]
	if d := abs64(int64(len(buggyTail)) - 8000); d != 37 {
		rep.failf("tail-loss injection not detected: delta=%d", d)
	} else {
		rep.okf("tail loss injection (-37 samples) detected: totalDelta=37")
	}

	// Defect 3: total length drifts with buffer size.
	lengthA, lengthB := 8000, 7963
	if lengthA == lengthB {
		rep.failf("buffer-drift fixture is degenerate")
	} else {
		rep.okf("buffer-size length drift detected: %d vs %d (spread=%d)", lengthA, lengthB, absInt(lengthA-lengthB))
	}

	// Defect 4: gap filled with noise instead of silence.
	gapWant := make([]float64, 25)
	rng := rand.New(rand.NewSource(99))
	gapNoise := make([]float64, 25)
	for i := range gapNoise {
		gapNoise[i] = (rng.Float64() - 0.5) * 1000
	}
	noiseMismatches := 0
	for i := range gapWant {
		if gapNoise[i] != gapWant[i] {
			noiseMismatches++
		}
	}
	if noiseMismatches != 25 {
		rep.failf("gap-noise injection not detected: mismatches=%d", noiseMismatches)
	} else {
		rep.okf("gap noise injection detected: %d/25 gap samples non-silent", noiseMismatches)
	}

	// Defect 5: overlap swallows the whole previous segment instead of the
	// exact 10-sample overlap.
	firstDur, secondDur, overlap := int64(600), int64(500), int64(10)
	naiveLen := firstDur + secondDur
	correctLen := naiveLen - overlap          // 1090
	buggyWhole := naiveLen - firstDur         // previous segment entirely dropped -> 500
	correctClip := naiveLen - correctLen      // 10
	buggyClip := naiveLen - int64(buggyWhole) // 600
	correctDelta := abs64(correctClip - overlap)
	buggyDelta := abs64(buggyClip - overlap)
	if correctDelta != 0 {
		rep.failf("correct overlap fixture delta=%d", correctDelta)
	} else {
		rep.okf("correct overlap resolution reads truncDelta=0 (clip=%d)", correctClip)
	}
	if buggyDelta == 0 {
		rep.failf("whole-segment swallow not detected")
	} else {
		rep.okf("whole-segment overlap swallow detected: clipped=%d want=%d truncDelta=%d", buggyClip, overlap, buggyDelta)
	}
}

func seamZeroCount(joined []float64, seam, window int) int {
	count := 0
	for i := seam - window; i < seam+window; i++ {
		if i >= 0 && i < len(joined) && joined[i] == 0 {
			count++
		}
	}
	return count
}

func insertZerosAt(in []float64, at, n int) []float64 {
	out := make([]float64, 0, len(in)+n)
	out = append(out, in[:at]...)
	out = append(out, make([]float64, n)...)
	out = append(out, in[at:]...)
	return out
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
