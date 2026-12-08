#!/usr/bin/env bash
# Repeatable runtime verification for batch67-go-safety-net-12.
# Runs the contract suite repeatedly, the race detector, the threshold
# harness tests, benchmarks + pprof, and the CLI matrix/sampling/soak with
# CPU profile, runtime trace, sample stream and JSON reports.
#
# Usage: bash scripts/run_verification.sh
set -u

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

export GOCACHE="${GOCACHE:-/tmp/gocache}"
export GOPATH="${GOPATH:-/tmp/gopath}"
mkdir -p "$GOCACHE" "$GOPATH" artifacts/verification

ART="$ROOT/artifacts/verification"
TS="$(date +%Y%m%d-%H%M%S)"
LOG="$ART/verify-$TS.log"
FAILURES=0

exec > >(tee "$LOG") 2>&1

section() { printf '\n==================== %s ====================\n' "$*"; }
check() { if [ "$1" -ne 0 ]; then echo "STEP FAILED: $2 (exit $1)"; FAILURES=$((FAILURES+1)); else echo "STEP OK: $2"; fi; }

section "environment"
date -Is
echo "root=$ROOT"
go version
echo "cpus=$(nproc)"
git rev-parse HEAD 2>/dev/null || echo "(no git head)"
echo "GOCACHE=$GOCACHE GOPATH=$GOPATH"

section "gofmt / vet"
UNFMT="$(gofmt -l . 2>/dev/null | grep -v '^artifacts/' || true)"
if [ -n "$UNFMT" ]; then echo "gofmt reports unformatted files:"; echo "$UNFMT"; FAILURES=$((FAILURES+1)); else echo "gofmt clean"; fi
go vet ./...; check $? "go vet ./..."

section "contract suite repeated x30 (tests/)"
go test ./tests -count=30; check $? "go test ./tests -count=30"

section "harness threshold tests repeated x10"
go test ./verification -count=10; check $? "go test ./verification -count=10"

section "full module once"
go test ./... -count=1; check $? "go test ./... -count=1"

section "race detector (full module)"
go test -race ./... -count=1; check $? "go test -race ./... -count=1"

section "verbose harness metrics (single run)"
go test ./verification -run 'TestFixedGateMeetsAcceptanceThresholds|TestNaiveReferenceReproducesThreeDefects|TestSampledReplayStorm' -v -count=1; check $? "verbose threshold tests"

section "benchmarks + CPU profile"
go test ./verification -run='^$' -bench='.' -benchtime=1s -benchmem \
  -cpuprofile="$ART/bench-cpu-$TS.prof" > "$ART/bench-$TS.log" 2>&1
check $? "benchmark run"
rm -f "$ROOT/verification.test" 2>/dev/null || true
cat "$ART/bench-$TS.log" | grep -E 'Benchmark|ok|FAIL' | head -20
if [ -s "$ART/bench-cpu-$TS.prof" ]; then
  go tool pprof -top -nodecount=20 "$ART/bench-cpu-$TS.prof" > "$ART/pprof-top-$TS.txt" 2>&1
  head -28 "$ART/pprof-top-$TS.txt"
  go tool pprof -list='computeCommitLocked|SubmitCommit' "$ART/bench-cpu-$TS.prof" > "$ART/pprof-list-$TS.txt" 2>&1 || true
fi

section "CLI acceptance run (fixed gate: matrix + sampled storm + 20s soak + profiles)"
go run ./cmd/sae-verify --mode fixed \
  --addresses 300 --replays 64 --workers 64 --soak-duration 20s --hot-iterations 8000 \
  --cpuprofile="$ART/cpu-fixed-$TS.prof" \
  --trace="$ART/trace-fixed-$TS.out" \
  --samples="$ART/samples-fixed-$TS.jsonl" \
  --report="$ART/report-fixed-$TS.json"
check $? "sae-verify fixed acceptance"

section "CLI large stress run (1000 addresses, 200 replays, 128 workers, 30s soak)"
go run ./cmd/sae-verify --mode fixed \
  --addresses 1000 --replays 200 --workers 128 --soak-duration 30s --hot-iterations 20000 \
  --cpuprofile="$ART/cpu-stress-$TS.prof" \
  --report="$ART/report-stress-$TS.json"
check $? "sae-verify large stress"

section "CLI baseline reproduction (vulnerable reference, self-check)"
go run ./cmd/sae-verify --mode baseline \
  --addresses 64 --replays 32 --workers 16 \
  --report="$ART/report-baseline-$TS.json"
check $? "sae-verify baseline reproduction"

section "runtime trace validation"
if [ -s "$ART/trace-fixed-$TS.out" ]; then
  timeout 5 go tool trace "$ART/trace-fixed-$TS.out" > "$ART/trace-check-$TS.txt" 2>&1 || true
  head -5 "$ART/trace-check-$TS.txt"
  echo "trace bytes=$(stat -c%s "$ART/trace-fixed-$TS.out")"
fi

section "evidence artifacts"
ls -lh "$ART" | tail -30

section "summary"
echo "log: $LOG"
if [ "$FAILURES" -eq 0 ]; then
  echo "ALL VERIFICATION STEPS PASSED"
else
  echo "$FAILURES STEP(S) FAILED"
fi
exit "$FAILURES"
