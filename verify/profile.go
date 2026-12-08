package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"runtime/trace"
)

// RunProfile 在真实差分+基准负载下采集 CPU/堆 profile 与 execution trace，
// 产物写入 outDir，供 pprof 与 go tool trace 采样分析。
func RunProfile(outDir string) error {
	if outDir == "" {
		outDir = "artifacts/acceptance"
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	cpuPath := filepath.Join(outDir, "verify-cpu.pprof")
	tracePath := filepath.Join(outDir, "verify-trace.out")
	memPath := filepath.Join(outDir, "verify-mem.pprof")

	cpuFile, err := os.Create(cpuPath)
	if err != nil {
		return err
	}
	defer cpuFile.Close()
	if err := pprof.StartCPUProfile(cpuFile); err != nil {
		return err
	}
	traceFile, err := os.Create(tracePath)
	if err != nil {
		return err
	}
	defer traceFile.Close()
	if err := trace.Start(traceFile); err != nil {
		return err
	}

	fmt.Println("profile workload: protocol oracle 300 trials + geometry 3000 frames + frame32 bench 2000")
	protocol := RunProtocolOracle(300, 20261209)
	geometry := RunGeometrySampling(3000, 20261209)
	bench := RunFrame32Bench(2000)

	pprof.StopCPUProfile()
	trace.Stop()
	if err := cpuFile.Sync(); err != nil {
		return err
	}
	memFile, err := os.Create(memPath)
	if err != nil {
		return err
	}
	defer memFile.Close()
	if err := pprof.WriteHeapProfile(memFile); err != nil {
		return err
	}

	fmt.Printf("profile artifacts:\n  %s\n  %s\n  %s\n", cpuPath, tracePath, memPath)
	fmt.Printf("profile workload mismatches total=%d (protocol=%d geometry=%d)\n",
		protocol.mismatchTotal()+geometry.GeometryMismatches, protocol.mismatchTotal(), geometry.GeometryMismatches)
	fmt.Printf("profile bench p99=%s hits/s=%.0f largeOK=%v\n", bench.P99, bench.HitsPerSecond, bench.LargeBatchOK)
	if protocol.mismatchTotal() != 0 || geometry.GeometryMismatches != 0 || !bench.AllOutcomes32 || !bench.LargeBatchOK {
		return fmt.Errorf("profile workload recorded acceptance failures")
	}
	return nil
}
