#!/usr/bin/env bash
# Full terminal verification for batch67-go-safety-sys-11.
# Runs formatting/vet, the shipped contract suite, race repeats, the two
# acceptance targets under high repetition, benchmark profiles, an execution
# trace and long-running pressure modes. Logs land in artifacts/verification/.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

export GOCACHE="${GOCACHE:-/tmp/uid74311-go-cache}"
export GOPATH="${GOPATH:-/tmp/uid74311-gopath}"
export GOTMPDIR="${GOTMPDIR:-/tmp}"
mkdir -p "$GOCACHE" "$GOPATH" "$GOTMPDIR" artifacts/verification

STAMP="$(date +%Y%m%d-%H%M%S)"
LOG="artifacts/verification/verify-$STAMP.log"
LATEST="artifacts/verification/verify-latest.log"
V="artifacts/verification"

{
  echo "timestamp=$STAMP"
  echo "host=$(uname -a)"
  echo "cpus=$(nproc)"
  echo "== go version =="
  go version
  echo "GOCACHE=$GOCACHE GOPATH=$GOPATH"

  echo "== gofmt =="
  unformatted="$(gofmt -l slab_quarantine_gate.go tests/ cmd/slab-stress/ scripts/ 2>/dev/null || true)"
  if [[ -n "$unformatted" ]]; then
    echo "gofmt findings:"
    echo "$unformatted"
    exit 1
  fi
  echo "gofmt clean"

  echo "== go vet =="
  go vet ./...
  echo "vet ok"

  echo "== build stress tool =="
  go build -o /tmp/uid74311-slab-stress ./cmd/slab-stress
  echo "stress tool built"

  echo "== shipped contract tests (verbose, count=1) =="
  go test ./... -count=1 -v

  echo "== full suite repeated x10 =="
  go test ./... -count=10

  echo "== race detector repeated x3 =="
  go test ./... -count=3 -race

  echo "== acceptance target tests repeated x20 =="
  go test ./tests/ -run 'TestSQZ' -count=20

  echo "== target one: 100 rounds x (64 releases + 1000 cooldown allocs) =="
  /tmp/uid74311-slab-stress --mode=target1 --rounds=100

  echo "== target two: 30 rounds x 2000-object flood, cap 64 =="
  /tmp/uid74311-slab-stress --mode=target2 --rounds=30

  echo "== benchmarks with CPU/heap profiles =="
  go test ./tests/ -run '^$' \
    -o /tmp/uid74311-bench.test \
    -bench 'BenchmarkSQZAllocFreeCycle|BenchmarkSQZConcurrentMixed' \
    -benchtime=200000x -benchmem \
    -cpuprofile "$V/bench-$STAMP-cpu.pprof" \
    -memprofile "$V/bench-$STAMP-heap.pprof"
  echo "--- cpu profile top ---"
  go tool pprof -top -nodecount=20 "$V/bench-$STAMP-cpu.pprof" || true
  echo "--- heap profile top ---"
  go tool pprof -top -nodecount=20 "$V/bench-$STAMP-heap.pprof" || true

  echo "== execution trace of acceptance scenarios =="
  go test ./tests/ \
    -o /tmp/uid74311-acceptance.test \
    -run 'TestSQZTargetOneCooldownProtection1000|TestSQZTargetTwoGlobalCap64|TestSQZConcurrentMixedLifecycle|TestSQZConcurrentDoubleFreeStorm' \
    -count=1 -trace "$V/acceptance-$STAMP.trace.out"
  ls -lh "$V/acceptance-$STAMP.trace.out"

  echo "== concurrent pressure 20s / 24 workers with trace+profiles =="
  /tmp/uid74311-slab-stress --mode=concurrent --duration=20s --workers=24 \
    --trace "$V/pressure-$STAMP.trace.out" \
    --cpuprofile "$V/pressure-$STAMP-cpu.pprof" \
    --memprofile "$V/pressure-$STAMP-heap.pprof" \
    --mutexprofile "$V/pressure-$STAMP-mutex.pprof"
  echo "--- pressure cpu top ---"
  go tool pprof -top -nodecount=15 "$V/pressure-$STAMP-cpu.pprof" || true
  echo "--- pressure mutex top ---"
  go tool pprof -top -nodecount=15 "$V/pressure-$STAMP-mutex.pprof" || true

  echo "== race-enabled standalone pressure 6s / 16 workers =="
  go build -race -o /tmp/uid74311-slab-stress-race ./cmd/slab-stress
  /tmp/uid74311-slab-stress-race --mode=concurrent --duration=6s --workers=16

  echo "ALL_VERIFICATION_STEPS_PASSED"
} 2>&1 | tee "$LOG"
cp "$LOG" "$LATEST"
echo "log: $LOG"
