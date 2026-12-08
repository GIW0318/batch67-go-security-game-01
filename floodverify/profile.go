package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"runtime/trace"

	impl "gsb/batch67-go-safety-vuln-05"
)

// RunProfile drives the 4096-entry churn workload while recording a CPU
// profile and an execution trace so the hot path can be inspected with
// `go tool pprof` / `go tool trace`.
func RunProfile(cpuPath, tracePath string) int {
	if err := os.MkdirAll(filepath.Dir(cpuPath), 0o755); err != nil {
		fmt.Printf("[FAIL] create profile dir: %v\n", err)
		return 1
	}
	cfg := impl.FloodConfig{
		PortCount: 8, UplinkPort: 8, MaxEntries: 4096, MaxLearnPerPort: 4096,
		TableHighWaterPermille: 1000, FreezeBaseMs: 1000, FreezeMaxMs: 8000,
		ObservingMs: 200, MaxPenalties: 2, AuthenticatedPorts: []int{2},
	}
	gate, err := impl.NewMacLearningFloodGate(cfg)
	if err != nil {
		fmt.Printf("[FAIL] profile gate: %v\n", err)
		return 1
	}
	for i := 0; i < 64; i++ {
		if err := gate.AddStaticEntry(macStatic(i), 1+i%3); err != nil {
			fmt.Printf("[FAIL] profile static: %v\n", err)
			return 1
		}
	}
	for i := 0; i < 32; i++ {
		if err := gate.AddAuthenticatedEntry(macAuth(i), 2); err != nil {
			fmt.Printf("[FAIL] profile auth: %v\n", err)
			return 1
		}
	}

	cpuFile, err := os.Create(cpuPath)
	if err != nil {
		fmt.Printf("[FAIL] create cpu profile: %v\n", err)
		return 1
	}
	if err := pprof.StartCPUProfile(cpuFile); err != nil {
		cpuFile.Close()
		fmt.Printf("[FAIL] start cpu profile: %v\n", err)
		return 1
	}

	traceFile, err := os.Create(tracePath)
	if err != nil {
		pprof.StopCPUProfile()
		cpuFile.Close()
		fmt.Printf("[FAIL] create trace: %v\n", err)
		return 1
	}
	if err := trace.Start(traceFile); err != nil {
		traceFile.Close()
		pprof.StopCPUProfile()
		cpuFile.Close()
		fmt.Printf("[FAIL] start trace: %v\n", err)
		return 1
	}

	const frames = 120000
	rng := newRand(31337)
	tick := int64(0)
	for i := 0; i < frames; i++ {
		tick++
		frame := impl.Frame{
			SourceMAC:   macAttackSource(rng),
			DestMAC:     macAttackDest(rng),
			IngressPort: 5,
			TickMs:      tick,
		}
		if _, err := gate.ProcessFrame(frame); err != nil {
			trace.Stop()
			pprof.StopCPUProfile()
			traceFile.Close()
			cpuFile.Close()
			fmt.Printf("[FAIL] profile frame %d: %v\n", i, err)
			return 1
		}
	}
	trace.Stop()
	pprof.StopCPUProfile()
	traceFile.Close()
	cpuFile.Close()

	stats := gate.Stats()
	fmt.Printf("profile workload done: frames=%d table=%d evictions=%d blocked=%d\n",
		stats.Frames, stats.TableSize, stats.Evictions, stats.Blocked)
	fmt.Printf("artifacts: %s (%d bytes), %s (%d bytes)\n",
		cpuPath, fileSize(cpuPath), tracePath, fileSize(tracePath))
	fmt.Println("inspect: go tool pprof -top " + cpuPath)
	fmt.Println("inspect: go tool trace " + tracePath)
	return 0
}

func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}
