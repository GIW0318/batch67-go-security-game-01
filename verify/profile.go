package main

import (
	"io"
	"runtime/pprof"
	"runtime/trace"
)

var (
	cpuProfileWriter io.WriteCloser
	traceWriter      io.WriteCloser
)

func startCPUProfile(w io.WriteCloser) error {
	cpuProfileWriter = w
	return pprof.StartCPUProfile(w)
}

func stopCPUProfile() {
	if cpuProfileWriter != nil {
		pprof.StopCPUProfile()
		_ = cpuProfileWriter.Close()
		cpuProfileWriter = nil
	}
}

func startTrace(w io.WriteCloser) error {
	traceWriter = w
	return trace.Start(w)
}

func stopTrace() {
	if traceWriter != nil {
		trace.Stop()
		_ = traceWriter.Close()
		traceWriter = nil
	}
}
