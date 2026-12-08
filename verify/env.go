package main

import (
	"runtime"
)

func goVersion() string { return runtime.Version() }

func numCPU() int { return runtime.NumCPU() }
