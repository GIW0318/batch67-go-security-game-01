#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

export GOCACHE="${GOCACHE:-/tmp/gsb-fastopen-go-cache}"
export GOPATH="${GOPATH:-/tmp/gsb-fastopen-gopath}"
mkdir -p "$GOCACHE" "$GOPATH"

STAMP="${STAMP:-$(date +%Y%m%d-%H%M%S)}"
OUT="artifacts/validation/$STAMP"
mkdir -p "$OUT"
ln -sfn "$STAMP" artifacts/validation/latest

N="${N:-100000}"
LANES="${LANES:-16}"
ITERATIONS="${ITERATIONS:-500}"
RACE_PAIRS="${RACE_PAIRS:-500}"
RACE_N="${RACE_N:-20000}"
RACE_LANES="${RACE_LANES:-8}"
RACE_PAIRS_SMALL="${RACE_PAIRS_SMALL:-100}"

{
  echo "timestamp=$STAMP"
  date -Is
  go version
  uname -a
  echo "cpus=$(nproc)"
  echo "gocache=$GOCACHE gopath=$GOPATH"

  echo "== 1. gofmt =="
  unformatted="$(gofmt -l .)"
  if [[ -n "$unformatted" ]]; then
    echo "$unformatted"
    exit 1
  fi
  echo "gofmt clean"

  echo "== 2. go vet =="
  go vet ./...

  echo "== 3. official contract plus runtime tests (verbose) =="
  go test ./... -count=1 -v

  echo "== 4. all tests under race detector =="
  go test -race ./... -count=1

  echo "== 5. repeated test sweep x20 =="
  go test ./... -count=20

  echo "== 6. naive vulnerable-model reproduction =="
  go run ./verification/naive

  echo "== 7. production acceptance at full threshold load =="
  go build -o "$OUT/fastopen-acceptance" ./acceptance
  "$OUT/fastopen-acceptance" \
    -n "$N" -lanes "$LANES" -iterations "$ITERATIONS" -race-pairs "$RACE_PAIRS" \
    -report "$OUT/acceptance-report.json" \
    -cpuprofile "$OUT/acceptance-cpu.prof" \
    -memprofile "$OUT/acceptance-mem.prof" \
    -mutexprofile "$OUT/acceptance-mutex.prof" \
    -trace "$OUT/acceptance-trace.out"

  echo "== 8. acceptance under race detector =="
  go build -race -o "$OUT/fastopen-acceptance-race" ./acceptance
  "$OUT/fastopen-acceptance-race" \
    -n "$RACE_N" -lanes "$RACE_LANES" -iterations 100 -race-pairs "$RACE_PAIRS_SMALL" \
    -report "$OUT/acceptance-race-report.json" \
    -cpuprofile "$OUT/acceptance-race-cpu.prof" \
    -trace "$OUT/acceptance-race-trace.out"

  echo "== 9. benchmarks with CPU/memory/mutex profiles and trace =="
  go test ./tests -run '^$' \
    -o "$OUT/tests-bench.test" \
    -bench 'BenchmarkAccept' \
    -benchtime=200000x \
    -benchmem \
    -count=1 \
    -cpuprofile "$OUT/bench-cpu.prof" \
    -memprofile "$OUT/bench-mem.prof" \
    -mutexprofile "$OUT/bench-mutex.prof" \
    -trace "$OUT/bench-trace.out"

  go tool pprof -top -nodecount=30 "$OUT/bench-cpu.prof" > "$OUT/pprof-bench-cpu-top.txt"
  go tool pprof -top -nodecount=30 "$OUT/bench-mem.prof" > "$OUT/pprof-bench-mem-top.txt"
  go tool pprof -top -nodecount=30 "$OUT/bench-mutex.prof" > "$OUT/pprof-bench-mutex-top.txt"
  go tool pprof -top -nodecount=30 "$OUT/acceptance-cpu.prof" > "$OUT/pprof-acceptance-cpu-top.txt"
  go tool pprof -top -nodecount=30 "$OUT/acceptance-mutex.prof" > "$OUT/pprof-acceptance-mutex-top.txt"

  echo "== 10. execution trace profiles and parse sanity =="
  go tool trace -pprof=sync "$OUT/fastopen-acceptance" "$OUT/acceptance-trace.out" > "$OUT/trace-sync.prof"
  go tool pprof -top -nodecount=20 "$OUT/trace-sync.prof" > "$OUT/pprof-trace-sync-top.txt"
  go tool trace -pprof=sched "$OUT/fastopen-acceptance" "$OUT/acceptance-trace.out" > "$OUT/trace-sched.prof"
  go tool pprof -top -nodecount=20 "$OUT/trace-sched.prof" > "$OUT/pprof-trace-sched-top.txt"
  go tool trace -d=1 "$OUT/acceptance-trace.out" >/dev/null

  echo "ALL_VALIDATION_STEPS_PASSED"
} 2>&1 | tee "$OUT/full-validation.log"
