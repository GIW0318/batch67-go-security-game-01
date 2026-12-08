#!/usr/bin/env bash
# Mutation reproduction: build a throwaway copy of the module, inject one
# known defect, and require the shipped + acceptance tests to FAIL. Proves the
# verification harness has teeth against the exact failure classes in the
# brief and that the implemented root-cause fixes are what keep the targets.
set -u

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
export GOCACHE="${GOCACHE:-/tmp/uid74311-go-cache}"
export GOPATH="${GOPATH:-/tmp/uid74311-gopath}"
mkdir -p "$GOCACHE" "$GOPATH" artifacts/verification /tmp/uid74311-mutation

STAMP="$(date +%Y%m%d-%H%M%S)"
LOG="artifacts/verification/mutation-repro-$STAMP.log"
LATEST="artifacts/verification/mutation-repro-latest.log"
TEST_REGEX='TestCrossCPU|TestDoubleFree|TestDrainCooldown|TestQuarantined|TestGlobalLimit|TestTerminated|TestSQZ'

MODES=(attribution doublefree cooldown isolation)
caught=0
survived=0

{
  echo "mutation reproduction stamp=$STAMP"
  echo "go=$(go version)"
  for mode in "${MODES[@]}"; do
    work="/tmp/uid74311-mutation/$STAMP-$mode"
    rm -rf "$work"
    mkdir -p "$work/tests"
    cp "$ROOT/go.mod" "$ROOT/slab_quarantine_gate.go" "$work/"
    cp "$ROOT/tests/"*_test.go "$work/tests/"
    python3 "$ROOT/scripts/mutate.py" "$mode" "$work/slab_quarantine_gate.go"
    echo "=============================================================="
    echo "MUTATION=$mode workdir=$work"
    if ( cd "$work" && go test ./tests/ -run "$TEST_REGEX" -count=1 ) >"/tmp/uid74311-mutation/$mode.log" 2>&1; then
      echo "RESULT=$mode SURVIVED (no test caught it)"
      tail -5 "/tmp/uid74311-mutation/$mode.log" | sed 's/^/  /'
      survived=$((survived + 1))
    else
      echo "RESULT=$mode CAUGHT (target tests failed under the injected defect)"
      grep -E -- '--- FAIL|FAIL\s|target one violated|hard cap|want|mis-attribution|cooldown' "/tmp/uid74311-mutation/$mode.log" | head -8 | sed 's/^/  /'
      caught=$((caught + 1))
    fi
  done
  echo "=============================================================="
  echo "mutation summary: caught=$caught survived=$survived total=${#MODES[@]}"
  if [[ "$survived" -ne 0 ]]; then
    echo "MUTATION_REPRO_FAILED"
    exit 1
  fi
  echo "MUTATION_REPRO_PASSED"
} 2>&1 | tee "$LOG"
cp "$LOG" "$LATEST"
echo "log: $LOG"
