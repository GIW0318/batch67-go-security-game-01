#!/usr/bin/env bash
# Reproducible terminal validation for batch67-go-safety-net-02
# (CGA address generation + neighbor advertisement validation).
#
# It runs, against the current source tree:
#   1. gofmt / go vet
#   2. the 15 official tests, repeated 20x, and the whole tree under -race
#   3. the deterministic edge-case contract tests under -race (repeated 10x)
#   4. the 100,000-event attack acceptance (goal 2) + generation sampling (goal 1)
#   5. a -race instrumented acceptance sampling run
#
# Caches, binaries and logs are kept under .runtime/ (git-ignored).
# Overrides: FULL_RUNS=2 RACE_BASELINE_RATE=1 bash validation/run_validation.sh
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${REPO_ROOT}"

RUNTIME="${REPO_ROOT}/.runtime"
LOG_DIR="${RUNTIME}/logs"
mkdir -p "${RUNTIME}/gocache" "${RUNTIME}/gotmp" "${RUNTIME}/gopath" "${LOG_DIR}" "${RUNTIME}/race-runs-final"
export GOCACHE="${RUNTIME}/gocache"
export GOTMPDIR="${RUNTIME}/gotmp"
export GOPATH="${RUNTIME}/gopath"

FULL_RUNS="${FULL_RUNS:-2}"
RACE_BASELINE_RATE="${RACE_BASELINE_RATE:-1}"

section() { printf '\n==================== %s ====================\n' "$*"; }

section "environment"
go version
uname -a
printf 'CPUs=%s\n' "$(nproc)"

section "gofmt (no output below means clean)"
unformatted="$(gofmt -l *.go validation 2>/dev/null || true)"
if [[ -n "${unformatted}" ]]; then
  echo "${unformatted}"
  echo "gofmt: files need formatting (run: gofmt -w *.go validation)" >&2
  exit 1
fi
echo "gofmt clean"

section "go vet ./..."
go vet ./...

section "official tests x20"
go test ./tests/... -count=20

section "all packages under -race"
go test -race ./... -count=1

section "edge-case contract tests x10 under -race"
go test -race ./validation/contract/... -count=10

section "build acceptance harness"
go build -o "${RUNTIME}/cga-acceptance-final" ./validation/cga_acceptance
go build -race -o "${RUNTIME}/cga-acceptance-race" ./validation/cga_acceptance

section "full 100k acceptance x${FULL_RUNS}"
for i in $(seq 1 "${FULL_RUNS}"); do
  echo "--- full acceptance run ${i}/${FULL_RUNS} ---"
  "${RUNTIME}/cga-acceptance-final" \
    --generations 2000 \
    --advertisements 100000 \
    --workers 32 \
    --events-per-worker 250 \
    --outdir validation/runs \
    >"${LOG_DIR}/script-acceptance-${i}.stdout" \
    2>"${LOG_DIR}/script-acceptance-${i}.stderr"
  tail -1 "${LOG_DIR}/script-acceptance-${i}.stdout"
done

section "race-instrumented acceptance sampling (20k attacks)"
"${RUNTIME}/cga-acceptance-race" \
  --generations 300 \
  --advertisements 20000 \
  --workers 32 \
  --events-per-worker 100 \
  --baseline-rate "${RACE_BASELINE_RATE}" \
  --outdir "${RUNTIME}/race-runs-final" \
  >"${LOG_DIR}/script-race-acceptance.stdout" \
  2>"${LOG_DIR}/script-race-acceptance.stderr"
if grep -q 'DATA RACE' "${LOG_DIR}/script-race-acceptance.stderr"; then
  echo "DATA RACE detected in race acceptance" >&2
  exit 1
fi
tail -1 "${LOG_DIR}/script-race-acceptance.stdout"

section "ALL VALIDATION STEPS PASSED"
echo "Reports: validation/runs/latest-acceptance.json"
echo "Trace:   validation/runs/trace-*.jsonl"
echo "Logs:    ${LOG_DIR}/"
