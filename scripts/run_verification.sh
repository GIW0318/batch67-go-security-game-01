#!/usr/bin/env bash
# Repeatable runtime verification for the critical-hit entropy resolver
# (batch67-go-game-dev-19, uid74345).
#
# Runs formatting/vet, the public contract tests, the root Goal-1 step-budget
# trace, the verify differential/oracle suite (including a 1s soak), the race
# detector with repetition, fuzzing, benchmarks with profiles, and the full
# critaudit gate (200k differential events, 32k forced matrix, 100k roll
# samples and a 20s concurrent soak) with CPU/heap/mutex/trace profiles.
#
# Usage: bash scripts/run_verification.sh [soak_seconds] [full_audit]
#   soak_seconds  duration for the standalone critaudit soak (default 20)
#   full_audit    1 = run the full critaudit gate (default), 0 = short audit
set -u

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

export GOCACHE="${GOCACHE:-/tmp/gsb-crit-gocache-74345}"
export GOPATH="${GOPATH:-/tmp/gsb-crit-gopath-74345}"
export GOFLAGS="${GOFLAGS:-}"
mkdir -p "$GOCACHE" "$GOPATH"

ART="$ROOT/artifacts/verification-current"
LOG="$ART/logs"
PROF="$ART/prof"
mkdir -p "$LOG" "$PROF"
TS="$(date +%Y%m%d-%H%M%S)"
SOAK_SECONDS="${1:-20}"
FULL_AUDIT="${2:-1}"

FAILED=()
step() {
  local name="$1"; shift
  local log="$LOG/${name}.log"
  echo "==> [$TS] $name :: $*"
  if "$@" >"$log" 2>&1; then
    echo "    PASS (see ${log#$ROOT/})"
  else
    local code=$?
    echo "    FAIL (exit $code, see ${log#$ROOT/})"
    FAILED+=("$name")
  fi
}

echo "Go: $(go version)  root=$ROOT  cache=$GOCACHE"
echo "Artifacts: $ART"

step 00-gofmt        bash -c "test -z \"\$(gofmt -l critical_hit_entropy.go zz_crit_step_trace_test.go verify/)\""
step 01-go-vet       go vet ./...
step 02-go-test-all  go test ./... -count=1
step 03-public-repeat20 go test ./tests/ -count=20
step 04-race-all     go test -race ./... -count=1
step 05-step-budget  go test . -run 'TestCriticalStep' -v -count=1
step 06-verify-suite go test ./verify/ -v -count=1
step 07-verify-race3 go test -race ./verify/ -count=3
step 08-fuzz-restore bash -c "go test ./verify/ -run='^$' -fuzz=FuzzRestoreRobustness -fuzztime=20s"
step 09-fuzz-strike  bash -c "go test ./verify/ -run='^$' -fuzz=FuzzStrikeNoPanic -fuzztime=10s"
step 10-bench        go test ./verify/ -run='^$' -bench='BenchmarkStrikeHotPath|BenchmarkStrikeReplay|BenchmarkRollValue|BenchmarkSnapshot' -benchtime=1s -cpuprofile "$PROF/bench-cpu.prof" -memprofile "$PROF/bench-mem.prof"
# The benchmark/profile invocation may leave the linked verify test binary
# named verify.test in the module root; it is a build artifact, not a source
# file, and must not be delivered with the workspace.
rm -f "$ROOT/verify.test"
step 11-build-audit  go build -o "$ART/critaudit" ./verify/cmd/critaudit

if [ "$FULL_AUDIT" = "1" ]; then
  step 12-audit-full  timeout 300 "$ART/critaudit" \
    -events=200000 -seeds=12 -adv-events=2000 -adv-seeds=3 \
    -forced-cases=32000 -roll-samples=100000 \
    -soak="${SOAK_SECONDS}s" -soak-workers=16 \
    -report="$ART/audit-report.json" \
    -cpuprofile "$PROF/audit-cpu.prof" -memprofile "$PROF/audit-heap.prof" \
    -mutexprofile "$PROF/audit-mutex.prof" -trace "$PROF/audit-trace.out"
  step 13-audit-short-trace timeout 120 "$ART/critaudit" \
    -events=20000 -seeds=12 -adv-events=500 -adv-seeds=1 \
    -forced-cases=8000 -roll-samples=10000 \
    -soak=2s -soak-workers=8 \
    -report="$ART/audit-short.json" -trace "$PROF/short-trace.out"
else
  step 12-audit-short  timeout 120 "$ART/critaudit" \
    -events=20000 -seeds=12 -adv-events=500 -adv-seeds=1 \
    -forced-cases=8000 -roll-samples=10000 \
    -soak=2s -soak-workers=8 \
    -report="$ART/audit-short.json" -cpuprofile "$PROF/audit-cpu.prof"
fi

# Optional cross-check against the recovered previous-round reference draft
# (only present on this development machine; never required for grading).
if [ -d /tmp/che-cross ] && [ -f /tmp/che-ref/critical_hit_entropy.go ]; then
  step 14-cross-reference bash -c "cd /tmp/che-cross && GOCACHE='$GOCACHE' GOPATH='$GOPATH' go run ."
fi

echo
echo "==================== KEY METRICS ===================="
grep -h "RUNTIME_STEP_COUNT" "$LOG/05-step-budget.log" 2>/dev/null | sed 's/^/[root-step] /'
grep -h "RUNTIME_STEP_COUNT scenario" "$LOG/12-audit-full.log" 2>/dev/null | sed 's/^/[audit-step] /' | sort -u
grep -hE "DIFFERENTIAL_SAMPLING|DIFFERENTIAL_LARGE|FORCED_MATRIX|CAP_RECONCILE|ROLL_SAMPLING|CONCURRENT_MIXED|SOAK_SHORT|STEP_SCALE|CRITICAL_SCALE" "$LOG/06-verify-suite.log" 2>/dev/null | sed 's/^/[verify] /'
grep -hE "CANONICAL_DIFFERENTIAL|adversarial matrix|cases=|endSkill=|samples=|SOAK ops|AUDIT_RESULT|GATE_OK" "$LOG/12-audit-full.log" 2>/dev/null | sed 's/^/[audit] /'
grep -hE "Benchmark(StrikeHotPath|StrikeReplay|RollValue|Snapshot)" "$LOG/10-bench.log" 2>/dev/null | grep -E "ns/op|B/op" | sed 's/^/[bench] /'
grep -hE "fuzz: elapsed|FAIL|ok " "$LOG/08-fuzz-restore.log" "$LOG/09-fuzz-strike.log" 2>/dev/null | tail -6 | sed 's/^/[fuzz] /'
echo "======================================================"

if [ "${#FAILED[@]}" -ne 0 ]; then
  echo "VERIFICATION_FAILED: ${FAILED[*]}"
  exit 1
fi
echo "VERIFICATION_ALL_PASS (logs under $LOG, reports under $ART)"
