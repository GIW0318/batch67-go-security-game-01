#!/usr/bin/env bash
# Repeatable runtime verification for the lifesteal conversion warden.
# Runs the public contract, the Goal-1 step budget trace, the Goal-2
# differential oracle (incl. 500k events), the race detector, benchmarks with
# CPU profile, the defect-reproduction CLI and a timed concurrent soak.
#
# Usage: bash scripts/run_verification.sh [soak_seconds]
set -u

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

export GOCACHE="${GOCACHE:-/tmp/life-gocache}"
export GOPATH="${GOPATH:-/tmp/life-gopath}"
mkdir -p "$GOCACHE" "$GOPATH"

ART="$ROOT/artifacts/verification"
LOG="$ART/logs"
mkdir -p "$LOG"
TS="$(date +%Y%m%d-%H%M%S)"
SOAK_SECONDS="${1:-15}"

FAILED=()
step() {
  local name="$1"; shift
  local log="$LOG/${name}.log"
  echo "==> [$TS] $name :: $*"
  if "$@" >"$log" 2>&1; then
    echo "    PASS (see $log)"
  else
    local code=$?
    echo "    FAIL (exit $code, see $log)"
    FAILED+=("$name")
  fi
}

echo "Go: $(go version)  root=$ROOT  cache=$GOCACHE"

step 01-go-test-all        go test ./... -count=1
step 02-public-count5      go test ./tests/ -count=5
step 03-race-all           go test ./... -race -count=1
step 04-step-budget        go test . -run 'TestLifeStep' -v -count=1
step 05-verify-suite       go test ./verify/ -v -count=1
step 06-large-accuracy     go test ./verify/ -run TestGoal2LargeScaleZeroDeviation -v -count=1
step 07-vet                go vet ./...
step 08-bench              go test ./verify/ -bench 'BenchmarkSettleSingle|BenchmarkFrame64|BenchmarkSettleScaling' -run '^$' -benchtime 300x -cpuprofile "$ART/bench-cpu.prof" -memprofile "$ART/bench-mem.prof"
step 09-repro              go run ./verify/cmd/repro -out "$ART"
step 10-soak               timeout 120 go run ./verify/cmd/soak -duration "${SOAK_SECONDS}s" -workers 32 -out "$ART"

echo
echo "==================== KEY METRICS ===================="
grep -h "RUNTIME_STEP_COUNT" "$LOG/04-step-budget.log" | sed 's/^/[step] /'
grep -h "SCALE n=" "$LOG/04-step-budget.log" | sed 's/^/[scale] /'
grep -h "LARGE_ACCURACY" "$LOG/06-large-accuracy.log" | sed 's/^/[goal2] /'
grep -hE "Goal1 steps|Goal2 real-vs|Naive baseline|REPRO_ACCEPTANCE_PASS" "$LOG/09-repro.log" | sed 's/^/[repro] /'
grep -hE "SOAK done|SOAK_ACCEPTANCE_PASS" "$LOG/10-soak.log" | sed 's/^/[soak] /'
grep -hE "Benchmark(SettleSingle|Frame64|SettleScaling)" "$LOG/08-bench.log" | grep -E "bench|ns/op|events/s" | head -20 | sed 's/^/[bench] /'
echo "======================================================"

if [ "${#FAILED[@]}" -ne 0 ]; then
  echo "VERIFICATION_FAILED: ${FAILED[*]}"
  exit 1
fi
echo "VERIFICATION_ALL_PASS (logs under $LOG)"
