#!/usr/bin/env bash
# Reproducible acceptance pipeline for batch67-go-safety-auth-02.
# Runs the original suite, race checks, the independent oracle differential
# suite, boundary matrix, perf/memory gates and mixed concurrency stress.
set -u
cd "$(dirname "$0")"

export GOCACHE="${GOCACHE:-$PWD/.buildcache}"
export GOPATH="${GOPATH:-$PWD/.gopath}"
export TMPDIR="${TMPDIR:-$PWD/.tmp}"
export GOTMPDIR="${GOTMPDIR:-$PWD/.tmp}"
export GOTOOLCHAIN=local
export GOFLAGS=-mod=mod
mkdir -p "$GOCACHE" "$GOPATH" "$TMPDIR" artifacts/runs

STAMP="$(date +%Y%m%d-%H%M%S)"
LOG="artifacts/runs/pipeline-$STAMP.log"
exec > >(tee "$LOG") 2>&1

echo "### acceptance pipeline $STAMP"
go version
echo "### go build ./..."
go build ./... && echo BUILD_OK
echo "### go vet ./..."
go vet ./... && echo VET_OK
echo "### go test ./... -count=1"
go test ./... -count=1
echo "### go test -race ./... -count=1"
go test -race ./... -count=1
echo "### verify scenarios"
go run ./verify scenarios
echo "### verify edge"
go run ./verify edge
echo "### verify oracle (200x100 seed 74268)"
go run ./verify oracle 200 100 74268
echo "### verify oracle-heavy (3000 wide chains)"
go run ./verify oracle-heavy 3000 74268
echo "### verify bench (20000 cold)"
go run ./verify bench 20000
echo "### verify bench-heavy (384-node boundary, 3000)"
go run ./verify bench-heavy 3000
echo "### verify mem"
go run ./verify mem
echo "### verify stress 15s x 32 workers"
go run ./verify stress 15 32
echo "### verify repro"
go run ./verify repro
echo "### pipeline complete; log=$LOG"
