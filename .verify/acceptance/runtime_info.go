package main

import (
	"runtime"
)

func goVersion() string { return runtime.Version() }
func goOS() string      { return runtime.GOOS }
func goArch() string    { return runtime.GOARCH }
func gomaxprocs() int   { return runtime.GOMAXPROCS(0) }
