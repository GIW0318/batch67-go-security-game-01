// Command stress drives the psychoacoustic bit allocator through long,
// reproducible runs and reports the two acceptance targets plus concurrency
// stability. It is a measurement harness, not a unit test: the same binary is
// invoked repeatedly from the terminal to sample, stress and trace behaviour.
package main

import (
	"flag"
	"fmt"
	"math/rand"
	"os"
	"runtime"
	"runtime/pprof"
	"sync"
	"sync/atomic"
	"time"

	task "gsb/batch67-go-game-av-06"
)

const (
	linesPerBand = task.LinesPerBand
	acceptFrames = 10_000
)

type frameGen struct {
	rng       *rand.Rand
	bands     int
	lowActive int
}

func newFrameGen(seed int64, bands int) *frameGen {
	return &frameGen{rng: rand.New(rand.NewSource(seed)), bands: bands, lowActive: bands/2 + 1}
}

// next builds one frame. The upper half of the spectrum (the quiet
// high-frequency tail) is deliberately silent so we can prove it never gets
// funded and never raises an audible noise floor.
func (g *frameGen) next(id int) task.AudioFrame {
	n := g.bands * linesPerBand
	lines := make([]int64, n)
	tonal := make([]bool, n)
	for band := 0; band < g.bands; band++ {
		base := band * linesPerBand
		if band >= g.lowActive {
			continue // quiet high-frequency tail: both lines stay at zero
		}
		for k := 0; k < linesPerBand; k++ {
			lines[base+k] = int64(g.rng.Intn(900) + 1)
			tonal[base+k] = g.rng.Intn(2) == 0
		}
	}
	return task.AudioFrame{FrameID: id, Lines: lines, Tonal: tonal}
}

func noiseFloor(energy int64, scale int) int64 {
	return energy / int64(int64(1)<<uint(scale))
}

type target1Report struct {
	frames           int
	violations       int
	maxConsecutiveOK int
	quietTailFunded  int
}

// runTarget1 measures masking/allowed-noise violations over a long generous
// stream. Funded bands must keep their noise floor at or below the allowed
// floor; zeroed energetic bands are recorded as violations too because they
// emit unmasked quantisation noise.
func runTarget1(frames int, seed int64, verbose bool) target1Report {
	const bands = 8
	cfg := task.AllocConfig{BandCount: bands, FrameBits: 220, BorrowLimit: 40, ReserveCap: 120}
	a := task.NewPsychoacousticBitAlloc(cfg)
	gen := newFrameGen(seed, bands)
	rep := target1Report{frames: frames}
	run := 0
	for id := 1; id <= frames; id++ {
		res, err := a.SubmitFrame(gen.next(id))
		if err != nil {
			fmt.Fprintf(os.Stderr, "target1 frame %d unexpected error: %v\n", id, err)
			os.Exit(2)
		}
		frameBad := 0
		for _, b := range res.Bands {
			if b.Energy == 0 {
				if b.Bits != 0 || !b.Zeroed {
					rep.quietTailFunded++
				}
				continue
			}
			if b.Zeroed || noiseFloor(b.Energy, b.Scale) > b.Allowed {
				frameBad++
				if verbose {
					fmt.Fprintf(os.Stderr, "  violation frame=%d band=%d energy=%d allowed=%d scale=%d zeroed=%v\n",
						id, b.Band, b.Energy, b.Allowed, b.Scale, b.Zeroed)
				}
			}
			if b.Band >= gen.lowActive {
				rep.quietTailFunded++
			}
		}
		if frameBad == 0 {
			run++
			if run > rep.maxConsecutiveOK {
				rep.maxConsecutiveOK = run
			}
		} else {
			rep.violations += frameBad
			run = 0
		}
	}
	return rep
}

type target2Report struct {
	frames            int
	overruns          int
	worstZeroFraction float64
	maxZeroed         int
	coarsenedFrames   int
}

// runTarget2 halves the per-frame base budget and verifies that no frame ever
// overruns its settled budget and that zeroed energetic bands stay at or below
// 50% of the band count.
func runTarget2(frames int, seed int64) target2Report {
	const bands = 8
	baseBudget := 60
	cfg := task.AllocConfig{BandCount: bands, FrameBits: baseBudget / 2, BorrowLimit: 10, ReserveCap: 40}
	a := task.NewPsychoacousticBitAlloc(cfg)
	gen := newFrameGen(seed, bands)
	rep := target2Report{frames: frames}
	for id := 1; id <= frames; id++ {
		res, err := a.SubmitFrame(gen.next(id))
		if err != nil {
			fmt.Fprintf(os.Stderr, "target2 frame %d unexpected error: %v\n", id, err)
			os.Exit(2)
		}
		if res.TotalBits > res.Budget {
			rep.overruns++
		}
		zeroed := 0
		for _, b := range res.Bands {
			if b.Zeroed && b.Energy > 0 {
				zeroed++
			}
		}
		if zeroed > rep.maxZeroed {
			rep.maxZeroed = zeroed
		}
		if frac := float64(zeroed) / float64(bands); frac > rep.worstZeroFraction {
			rep.worstZeroFraction = frac
		}
		if res.Coarsened {
			rep.coarsenedFrames++
		}
	}
	return rep
}

// runConcurrency hammers one allocator from many goroutines while another
// stream snapshots/restores onto independent allocators, looking for crashes,
// data races (run under -race), deadlocks or unbounded growth.
func runConcurrency(duration time.Duration, goroutines int) (int64, int64) {
	const bands = 4
	cfg := task.AllocConfig{BandCount: bands, FrameBits: 80, BorrowLimit: 16, ReserveCap: 48}
	shared := task.NewPsychoacousticBitAlloc(cfg)
	var ops, failures int64
	stop := make(chan struct{})
	var wg sync.WaitGroup

	lines := func(id int) task.AudioFrame {
		return task.AudioFrame{
			FrameID: id,
			Lines:   []int64{int64(id % 500), 10, 20, 30, 0, 0, 5, 7},
			Tonal:   []bool{true, false, false, true, false, false, true, false},
		}
	}

	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(off int) {
			defer wg.Done()
			id := off * 1_000_000
			for {
				select {
				case <-stop:
					return
				default:
				}
				id++
				if _, err := shared.SubmitFrame(lines(id)); err != nil {
					// Frame ordering contention between goroutines is expected:
					// only genuine, non-ordering failures count.
					if err != task.ErrFrameOrder {
						atomic.AddInt64(&failures, 1)
					}
				}
				_ = shared.Stats()
				_ = shared.Reserve()
				atomic.AddInt64(&ops, 1)
			}
		}(g)
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		local := task.NewPsychoacousticBitAlloc(cfg)
		for id := 1; ; id++ {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := local.SubmitFrame(lines(id)); err != nil {
				atomic.AddInt64(&failures, 1)
			}
			data, err := local.Snapshot()
			if err != nil {
				atomic.AddInt64(&failures, 1)
				continue
			}
			spare := task.NewPsychoacousticBitAlloc(cfg)
			if err := spare.Restore(data); err != nil {
				atomic.AddInt64(&failures, 1)
			}
		}
	}()

	time.Sleep(duration)
	close(stop)
	wg.Wait()
	return atomic.LoadInt64(&ops), atomic.LoadInt64(&failures)
}

func main() {
	var (
		frames   = flag.Int("frames", acceptFrames, "frames per target stream")
		seed     = flag.Int64("seed", 20261209, "deterministic RNG seed")
		concDur  = flag.Duration("concurrency", 3*time.Second, "concurrent hammer duration")
		workers  = flag.Int("workers", runtime.NumCPU()*2, "concurrent submit goroutines")
		cpuprof  = flag.String("cpuprofile", "", "write CPU profile to file")
		heapprof = flag.String("heapprofile", "", "write heap profile to file")
		verbose  = flag.Bool("v", false, "log every target-1 violation")
	)
	flag.Parse()

	if *cpuprof != "" {
		f, err := os.Create(*cpuprof)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		_ = pprof.StartCPUProfile(f)
		defer func() { pprof.StopCPUProfile(); _ = f.Close() }()
	}

	var base, peak runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&base)

	fail := false

	t1 := runTarget1(*frames, *seed, *verbose)
	fmt.Printf("TARGET 1 masking/allowed-noise over %d frames\n", t1.frames)
	fmt.Printf("  violation bands        : %d (accept 0)\n", t1.violations)
	fmt.Printf("  longest clean run      : %d frames (accept >= %d)\n", t1.maxConsecutiveOK, acceptFrames)
	fmt.Printf("  quiet HF bands funded  : %d (accept 0)\n", t1.quietTailFunded)
	if t1.violations != 0 || t1.maxConsecutiveOK < acceptFrames || t1.quietTailFunded != 0 {
		fail = true
	}

	t2 := runTarget2(*frames, *seed+1)
	fmt.Printf("TARGET 2 halved-budget accounting over %d frames\n", t2.frames)
	fmt.Printf("  budget overrun frames  : %d (accept 0)\n", t2.overruns)
	fmt.Printf("  worst zeroed fraction  : %.3f (accept <= 0.500), max zeroed bands=%d\n", t2.worstZeroFraction, t2.maxZeroed)
	fmt.Printf("  coarsened frames       : %d\n", t2.coarsenedFrames)
	if t2.overruns != 0 || t2.worstZeroFraction > 0.5 {
		fail = true
	}

	ops, failures := runConcurrency(*concDur, *workers)
	runtime.ReadMemStats(&peak)
	fmt.Printf("CONCURRENCY hammer for %s with %d workers\n", *concDur, *workers)
	fmt.Printf("  submit/read ops        : %d\n", ops)
	fmt.Printf("  unexpected failures    : %d (accept 0)\n", failures)
	fmt.Printf("  goroutines now         : %d (accept back to baseline)\n", runtime.NumGoroutine())
	fmt.Printf("  heap growth            : %d KiB\n", int64(peak.HeapAlloc-base.HeapAlloc)/1024)
	if failures != 0 {
		fail = true
	}

	if *heapprof != "" {
		f, err := os.Create(*heapprof)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		runtime.GC()
		if err := pprof.WriteHeapProfile(f); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		_ = f.Close()
	}

	if fail {
		fmt.Println("RESULT: FAIL")
		os.Exit(1)
	}
	fmt.Println("RESULT: PASS")
}
