#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

export GOCACHE="${GOCACHE:-/tmp/uid74295-go-cache}"
export GOPATH="${GOPATH:-/tmp/uid74295-gopath}"
mkdir -p "$GOCACHE" "$GOPATH" artifacts/verification

STAMP="$(date +%Y%m%d-%H%M%S)"
LOG="artifacts/verification/verify-$STAMP.log"
PROFILE_PREFIX="artifacts/verification/profile-$STAMP"

{
  echo "timestamp=$STAMP"
  echo "== go version =="
  go version

  echo "== gofmt =="
  unformatted="$(gofmt -l fiveg_aka_binding.go security_acceptance_test.go tests/test_fiveg_aka_binding_test.go)"
  if [[ -n "$unformatted" ]]; then
    echo "$unformatted"
    exit 1
  fi
  echo "gofmt clean"

  echo "== go vet =="
  go vet ./...

  echo "== contract and acceptance tests =="
  go test ./... -count=1

  echo "== race repeated =="
  go test ./... -count=3 -race

  echo "== 100000-attack acceptance repeated =="
  go test . -run 'TestSecurityAcceptance100K' -count=5 -v

  echo "== concurrency and boundary stress repeated =="
  go test . -run 'TestConcurrentSameVectorSingleWinnerWaves|TestConcurrentMixedLifecycleStress|TestSecurityBoundaryInputs|TestVectorTableSingleLookupPerAuth|TestSnapshotRestoreMergesSecurityFrontier' -count=10 -v

  echo "== benchmark with sampling profiles =="
  go test . -run '^$' \
    -bench 'BenchmarkVerifyAndConsumeFreshVector|BenchmarkDeriveKeysSingleLookup' \
    -benchtime=200000x -benchmem \
    -o /tmp/uid74295-aka-bench.test \
    -cpuprofile "$PROFILE_PREFIX-cpu.out" \
    -memprofile "$PROFILE_PREFIX-mem.out"
  go tool pprof -top -nodecount=25 "$PROFILE_PREFIX-cpu.out"
  go tool pprof -top -nodecount=25 "$PROFILE_PREFIX-mem.out"

  echo "== mutex profile during concurrent waves =="
  go test . -run 'TestConcurrentSameVectorSingleWinnerWaves|TestConcurrentMixedLifecycleStress' \
    -count=1 -o /tmp/uid74295-aka-mutex.test -mutexprofile "$PROFILE_PREFIX-mutex.out"
  go tool pprof -top -nodecount=25 "$PROFILE_PREFIX-mutex.out"

  echo "ALL_VERIFICATION_STEPS_PASSED"
} 2>&1 | tee "$LOG"

echo "verification log: $LOG"
