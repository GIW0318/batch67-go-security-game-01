package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"sync"
	"sync/atomic"
	"time"

	task "gsb/batch67-go-safety-sys-11"
)

type stressConfig struct {
	classes  []task.SizeClass
	cpus     int
	global   int
	cooldown uint64
}

func acceptanceConfig() stressConfig {
	return stressConfig{
		classes: []task.SizeClass{
			{Name: "slab", Size: 64, PerCPUWatermark: 8, DrainBatch: 8},
			{Name: "cache", Size: 128, PerCPUWatermark: 8, DrainBatch: 4},
		},
		cpus:     8,
		global:   64,
		cooldown: 1000,
	}
}

func (c stressConfig) gateConfig() task.GateConfig {
	return task.GateConfig{
		Classes:               c.classes,
		CPUs:                  c.cpus,
		GlobalQuarantineLimit: c.global,
		CooldownTicks:         c.cooldown,
	}
}

func className(i int) string {
	if i%2 == 0 {
		return "slab"
	}
	return "cache"
}

func logf(format string, args ...any) {
	fmt.Fprintf(os.Stdout, "SQZ_STRESS %s %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(format, args...))
}

func runTargetOne(rounds int) int {
	cfg := acceptanceConfig()
	totalViolations := int64(0)
	for round := 0; round < rounds; round++ {
		g := task.NewSlabQuarantineGate(cfg.gateConfig())
		const released = 64
		const allocOps = 1000
		releasedSet := make(map[uint64]struct{}, released)
		handles := make([]uint64, 0, released)
		for i := 0; i < released; i++ {
			h, err := g.Alloc("slab", i%cfg.cpus)
			if err != nil {
				logf("FATAL round %d alloc: %v", round, err)
				return 2
			}
			releasedSet[h] = struct{}{}
			handles = append(handles, h)
		}
		for i := 0; i < released; i++ {
			h := handles[i]
			freeCPU := (i*3 + 1) % cfg.cpus
			if err := g.Free(h, freeCPU, fmt.Sprintf("stress/t1-r%d:%d", round, i), 100); err != nil {
				logf("FATAL round %d free %d: %v", round, i, err)
				return 2
			}
		}
		violations := 0
		for i := 0; i < allocOps; i++ {
			h, err := g.Alloc("slab", i%cfg.cpus)
			if err != nil {
				logf("FATAL round %d alloc-op %d: %v", round, i, err)
				return 2
			}
			if _, bad := releasedSet[h]; bad {
				violations++
			}
		}
		q := g.Stats().Quarantined
		totalViolations += int64(violations)
		logf("target1 round=%d released=%d alloc_ops=%d reused_blocks=%d quarantined_after=%d", round, released, allocOps, violations, q)
		if violations != 0 {
			logf("TARGET1_FAILED round=%d violations=%d (threshold 0)", round, violations)
			return 1
		}
	}
	logf("SQZ_RESULT mode=target1 rounds=%d total_violations=%d threshold=0 PASS", rounds, totalViolations)
	return 0
}

func runTargetTwo(rounds int) int {
	cfg := acceptanceConfig()
	for round := 0; round < rounds; round++ {
		g := task.NewSlabQuarantineGate(cfg.gateConfig())
		const n = 2000
		type rel struct {
			handle  uint64
			class   string
			freeCPU int
		}
		releases := make([]rel, 0, n)
		countByKey := make(map[string]int)
		for i := 0; i < n; i++ {
			class := className(i)
			h, err := g.Alloc(class, i%cfg.cpus)
			if err != nil {
				logf("FATAL round %d alloc %d: %v", round, i, err)
				return 2
			}
			freeCPU := (i*5 + 2) % cfg.cpus
			releases = append(releases, rel{h, class, freeCPU})
			countByKey[fmt.Sprintf("%s#%d", class, freeCPU)]++
		}
		peak := 0
		for i, r := range releases {
			if err := g.Free(r.handle, r.freeCPU, fmt.Sprintf("stress/t2-r%d:%d", round, i), uint64(i%1000)); err != nil {
				logf("FATAL round %d free %d: %v", round, i, err)
				return 2
			}
			q := g.Stats().Quarantined
			if q > cfg.global {
				logf("TARGET2_FAILED round=%d free=%d global_quarantine=%d cap=%d", round, i, q, cfg.global)
				return 1
			}
			if q > peak {
				peak = q
			}
		}
		for {
			if moved := g.Pressure(); moved == 0 {
				break
			}
		}
		reclaimed := make(map[uint64]struct{}, n)
		for ci := 0; ci < len(cfg.classes); ci++ {
			class := cfg.classes[ci].Name
			for cpu := 0; cpu < cfg.cpus; cpu++ {
				key := fmt.Sprintf("%s#%d", class, cpu)
				for k := 0; k < countByKey[key]; k++ {
					h, err := g.Alloc(class, cpu)
					if err != nil {
						logf("FATAL reclaim %s: %v", key, err)
						return 2
					}
					if _, dup := reclaimed[h]; dup {
						logf("TARGET2_FAILED duplicate handout handle=%d", h)
						return 1
					}
					reclaimed[h] = struct{}{}
				}
			}
		}
		if len(reclaimed) != n {
			logf("TARGET2_FAILED round=%d reclaimed=%d want=%d", round, len(reclaimed), n)
			return 1
		}
		logf("target2 round=%d flooded=%d peak_quarantine=%d cap=%d forced_drains=%d returned=%d reclaimed=%d",
			round, n, peak, cfg.global, g.Stats().ForcedDrains, g.Stats().Returned, len(reclaimed))
	}
	logf("SQZ_RESULT mode=target2 rounds=%d cap=%d peak_observed<=cap PASS", rounds, cfg.global)
	return 0
}

func runConcurrent(duration time.Duration, workers int) int {
	cfg := acceptanceConfig()
	g := task.NewSlabQuarantineGate(cfg.gateConfig())

	var stop int32
	var cycles int64
	var failures int64
	var maxQ int64
	var maxDepth int64

	stopCh := make(chan struct{})
	var reaperWG, workerWG, readerWG sync.WaitGroup

	for r := 0; r < 2; r++ {
		reaperWG.Add(1)
		go func() {
			defer reaperWG.Done()
			for atomic.LoadInt32(&stop) == 0 {
				for _, c := range cfg.classes {
					for cpu := 0; cpu < cfg.cpus; cpu++ {
						if _, err := g.Drain(c.Name, cpu, 1_000_000+uint64(cpu)); err != nil {
							atomic.AddInt64(&failures, 1)
							return
						}
						if d := g.QuarantineDepth(c.Name, cpu); int64(d) > atomic.LoadInt64(&maxDepth) {
							atomic.StoreInt64(&maxDepth, int64(d))
						}
					}
				}
				_ = g.Pressure()
				runtime.Gosched()
			}
		}()
	}

	readerWG.Add(1)
	go func() {
		defer readerWG.Done()
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		var mem runtime.MemStats
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				q := g.Stats().Quarantined
				for {
					old := atomic.LoadInt64(&maxQ)
					if int64(q) <= old || atomic.CompareAndSwapInt64(&maxQ, old, int64(q)) {
						break
					}
				}
				runtime.ReadMemStats(&mem)
				logf("sample goroutines=%d cycles=%d maxQ=%d maxDepth=%d allocMB=%.1f sysMB=%.1f",
					runtime.NumGoroutine(), atomic.LoadInt64(&cycles), atomic.LoadInt64(&maxQ),
					atomic.LoadInt64(&maxDepth), float64(mem.Alloc)/(1<<20), float64(mem.Sys)/(1<<20))
			}
		}
	}()

	for w := 0; w < workers; w++ {
		workerWG.Add(1)
		go func(worker int) {
			defer workerWG.Done()
			cpu := worker % cfg.cpus
			i := 0
			for atomic.LoadInt32(&stop) == 0 {
				class := className(worker + i)
				h, err := g.Alloc(class, cpu)
				if err != nil {
					atomic.AddInt64(&failures, 1)
					logf("FATAL worker %d alloc: %v", worker, err)
					return
				}
				if err := g.Free(h, cpu, fmt.Sprintf("stress/conc-w%d-i%d", worker, i), uint64(i*7+worker+1)); err != nil {
					atomic.AddInt64(&failures, 1)
					logf("FATAL worker %d free handle %d: %v", worker, h, err)
					return
				}
				atomic.AddInt64(&cycles, 1)
				if i%37 == 0 {
					_ = g.Pressure()
				}
				i++
			}
		}(w)
	}

	time.Sleep(duration)
	atomic.StoreInt32(&stop, 1)
	close(stopCh)
	workerWG.Wait()
	reaperWG.Wait()
	readerWG.Wait()

	for {
		if moved := g.Pressure(); moved == 0 {
			break
		}
	}
	finalStats := g.Stats()
	logf("concurrent done duration=%s workers=%d cycles=%d failures=%d terminated=%v maxQ=%d maxDepth=%d finalQuarantined=%d allocs=%d frees=%d forcedDrains=%d doubleFrees=%d",
		duration, workers, atomic.LoadInt64(&cycles), atomic.LoadInt64(&failures), g.Terminated(),
		atomic.LoadInt64(&maxQ), atomic.LoadInt64(&maxDepth), finalStats.Quarantined,
		finalStats.Allocs, finalStats.Frees, finalStats.ForcedDrains, finalStats.DoubleFrees)

	if atomic.LoadInt64(&failures) != 0 || g.Terminated() || atomic.LoadInt64(&maxQ) > int64(cfg.global) || finalStats.Quarantined != 0 {
		logf("CONCURRENT_FAILED")
		return 1
	}
	logf("SQZ_RESULT mode=concurrent duration=%s workers=%d cap=%d PASS", duration, workers, cfg.global)
	return 0
}

func run() int {
	mode := flag.String("mode", "target1", "stress mode: target1|target2|concurrent|soak")
	rounds := flag.Int("rounds", 50, "rounds for target1/target2")
	duration := flag.Duration("duration", 20*time.Second, "duration for concurrent/soak")
	workers := flag.Int("workers", 16, "worker goroutines for concurrent/soak")
	tracePath := flag.String("trace", "", "write runtime trace to file")
	cpuProfile := flag.String("cpuprofile", "", "write CPU profile to file")
	memProfile := flag.String("memprofile", "", "write memory profile to file")
	mutexProfile := flag.String("mutexprofile", "", "write mutex profile to file")
	flag.Parse()

	var traceFile *os.File
	if *tracePath != "" {
		f, err := os.Create(*tracePath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "trace create: %v\n", err)
			return 2
		}
		traceFile = f
		if err := trace.Start(f); err != nil {
			fmt.Fprintf(os.Stderr, "trace start: %v\n", err)
			return 2
		}
	}
	var cpuFile *os.File
	if *cpuProfile != "" {
		f, err := os.Create(*cpuProfile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "cpu profile create: %v\n", err)
			return 2
		}
		cpuFile = f
		if err := pprof.StartCPUProfile(f); err != nil {
			fmt.Fprintf(os.Stderr, "cpu profile start: %v\n", err)
			return 2
		}
	}
	if *mutexProfile != "" {
		runtime.SetMutexProfileFraction(1)
	}

	var rc int
	switch *mode {
	case "target1":
		rc = runTargetOne(*rounds)
	case "target2":
		rc = runTargetTwo(*rounds)
	case "concurrent":
		rc = runConcurrent(*duration, *workers)
	case "soak":
		d := *duration
		if d == 20*time.Second {
			d = 60 * time.Second
		}
		rc = runConcurrent(d, *workers)
	default:
		fmt.Fprintf(os.Stderr, "unknown mode %q\n", *mode)
		rc = 2
	}

	pprof.StopCPUProfile()
	if cpuFile != nil {
		cpuFile.Close()
	}
	trace.Stop()
	if traceFile != nil {
		traceFile.Close()
	}
	if *mutexProfile != "" {
		f, err := os.Create(*mutexProfile)
		if err == nil {
			if profile := pprof.Lookup("mutex"); profile != nil {
				_ = profile.WriteTo(f, 0)
			}
			f.Close()
		}
	}
	if *memProfile != "" {
		f, err := os.Create(*memProfile)
		if err == nil {
			runtime.GC()
			_ = pprof.WriteHeapProfile(f)
			f.Close()
		}
	}
	return rc
}

func main() {
	os.Exit(run())
}
