#!/usr/bin/env bash
set -u

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

export GOCACHE="${GOCACHE:-/tmp/uid74295-go-cache}"
export GOPATH="${GOPATH:-/tmp/uid74295-gopath}"
mkdir -p "$GOCACHE" "$GOPATH" artifacts/verification /tmp/uid74295-mutation

STAMP="$(date +%Y%m%d-%H%M%S)"
WORK_ROOT="/tmp/uid74295-mutation/$STAMP-$$"
mkdir -p "$WORK_ROOT"

apply_mutation() {
  local mode="$1"
  local dir="$WORK_ROOT/$mode"
  local test_run='TestSecurityAcceptance100K'
  if [[ "$mode" == "atomic" ]]; then
    test_run='TestConcurrentSameVectorSingleWinnerWaves'
  fi
  mkdir -p "$dir/tests"
  cp "$ROOT/fiveg_aka_binding.go" "$ROOT/security_acceptance_test.go" "$ROOT/go.mod" "$dir/"
  cp "$ROOT/tests/test_fiveg_aka_binding_test.go" "$dir/tests/"

  python3 - "$dir/fiveg_aka_binding.go" "$mode" <<'PY'
import pathlib
import sys

path = pathlib.Path(sys.argv[1])
mode = sys.argv[2]
source = path.read_text()

if mode == "network":
    replacements = [
        (
            "if v.ServingNetwork != servingNetwork || stored.ServingNetwork != servingNetwork {",
            "if false && (v.ServingNetwork != servingNetwork || stored.ServingNetwork != servingNetwork) {",
        ),
        (
            "if !constantEqual(v.Token, expectedToken) || !constantEqual(stored.Token, expectedToken) {",
            "if false && (!constantEqual(v.Token, expectedToken) || !constantEqual(stored.Token, expectedToken)) {",
        ),
    ]
elif mode == "window":
    replacements = [
        (
            "if stored.Sequence <= terminal.AcceptedSequence || stored.Sequence > upper {",
            "if false && (stored.Sequence <= terminal.AcceptedSequence || stored.Sequence > upper) {",
        ),
    ]
elif mode == "atomic":
    replacements = [
        (
            "record.Status = vectorConsumed",
            "record.Status = vectorPending",
        ),
        (
            "terminal.AcceptedSequence = stored.Sequence",
            "_ = stored.Sequence",
        ),
    ]
else:
    raise SystemExit(f"unknown mutation mode: {mode}")

for old, new in replacements:
    count = source.count(old)
    if count < 1:
        raise SystemExit(f"mutation anchor count for {mode}: {count}")
    source = source.replace(old, new, 1)

path.write_text(source)
PY

  local log="$ROOT/artifacts/verification/mutation-$mode-$STAMP.log"
  (
    cd "$dir"
    GOCACHE="$GOCACHE" GOPATH="$GOPATH" go test . -run "$test_run" -count=1
  ) >"$log" 2>&1
  local rc=$?

  echo "mutation=$mode test_exit=$rc log=artifacts/verification/mutation-$mode-$STAMP.log"
  if [[ $rc -eq 0 ]]; then
    echo "MUTATION_NOT_DETECTED: $mode"
    return 1
  fi
  grep -E 'false accepts|cross-network attack|below-window attack|above-window attack|duplicate pool|winners=|FAIL|panic|DATA RACE' "$log" | head -40 || true
  return 0
}

failed=0
for mode in network window atomic; do
  if ! apply_mutation "$mode"; then
    failed=1
  fi
done

if [[ $failed -ne 0 ]]; then
  echo "MUTATION_REPRO_FAILED"
  exit 1
fi
echo "MUTATION_REPRO_OK: all three vulnerable gates were detected by the 100k probe"
