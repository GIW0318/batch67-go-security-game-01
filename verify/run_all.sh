#!/usr/bin/env bash
# Full terminal verification pipeline for batch67-go-safety-vuln-07.
# Runs the provided suite, the added acceptance suite under the race
# detector, repeated runs, benchmarks, the reproduction/acceptance matrix and
# the concurrent soak/load harness with profiling artifacts.
set -u

cd "$(dirname "$0")/.." || exit 2
export GOCACHE="${GOCACHE:-/tmp/gocache-uid74320}"
export GOPATH="${GOPATH:-/tmp/gopath-uid74320}"
mkdir -p artifacts/verification

STAMP="$(date +%Y%m%d-%H%M%S)"
LOG="artifacts/verification/full-run-${STAMP}.log"
FAILURES=0

exec > >(tee "$LOG") 2>&1

step() {
	local name="$1"
	shift
	printf '\n===== STEP: %s =====\n' "$name"
	"$@"
	local rc=$?
	if [ "$rc" -ne 0 ]; then
		echo "STEP FAILED: $name (exit $rc)"
		FAILURES=$((FAILURES + 1))
	fi
}

echo "## verification run ${STAMP}"
	step environment bash -c 'go version; uname -srm; echo cpus=$(nproc)'
	step gofmt bash -c 'out=$(gofmt -l .); if [ -n "$out" ]; then echo "unformatted:"; echo "$out"; exit 1; fi; echo gofmt-clean'
	step vet go vet ./...
	step unit-tests go test ./... -count=1
	step race-tests go test -race ./... -count=1
	step repeat-tests go test ./... -count=5
	step benchmarks go test -run '^$' -bench 'BenchmarkFullPage32Scripts64KiB|BenchmarkSingleEvaluateSmall' -benchtime=200x ./verify/acceptance/
	step repro-seed-default go run ./verify/repro -seed 20261209 -out artifacts/verification/repro-report.json
	step repro-seed-alt go run ./verify/repro -seed 42 -out artifacts/verification/repro-seed42.json
	step load-soak go run ./verify/load -duration=20s -workers=64 -trace-burst=4s -out artifacts/verification
	step pprof-cpu-top go tool pprof -top -nodecount=12 artifacts/verification/cpu.prof
	step pprof-mutex-top go tool pprof -top -nodecount=8 artifacts/verification/mutex.prof

	echo
	if [ "$FAILURES" -eq 0 ]; then
		echo "ALL VERIFICATION STEPS PASSED"
	else
		echo "VERIFICATION HAD $FAILURES FAILED STEP(S)"
	fi
echo "log saved: $LOG"
exit "$FAILURES"
