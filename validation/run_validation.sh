#!/usr/bin/env bash
# Reproducible terminal validation for batch67-go-safety-net-01
# (SAE commit exchange: anti-clog tokens, subgroup element validation,
# commit pinning and confirm advancement under concurrency and window switches).
#
# It runs, against the current source tree:
#   1. gofmt / go vet
#   2. the 15 official tests, repeated 20x
#   3. the whole tree under -race
#   4. the deterministic edge-case contract tests under -race (repeated 10x)
#   5. in-package benchmarks with CPU/mem profiles
#   6. the 100,000 mixed-request acceptance (goal 2) + window/ops sampling (goal 1)
#   7. a -race instrumented 20k acceptance sampling run
#
# Caches, binaries and logs are kept under .runtime/ (git-ignored).
# Overrides: FULL_RUNS=3 bash validation/run_validation.sh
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
df -h "${REPO_ROOT}" | tail -1

section "gofmt (no output below means clean)"
unformatted="$(find . -name '*.go' -not -path './.runtime/*' -print0 | xargs -0 gofmt -l)"
if [[ -n "${unformatted}" ]]; then
  echo "${unformatted}"
  echo "gofmt: files need formatting (run: gofmt -w <files>)" >&2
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

section "in-package benchmarks (cpu/mem profiles)"
go test -bench=. -benchtime=500ms -run='^$' \
  -cpuprofile "${RUNTIME}/bench-cpu.prof" \
  -memprofile "${RUNTIME}/bench-mem.prof" . | tee "${LOG_DIR}/bench.log"

section "build acceptance harness (normal + race)"
go build -o "${RUNTIME}/sae-acceptance-final" ./validation/sae_acceptance
go build -race -o "${RUNTIME}/sae-acceptance-race" ./validation/sae_acceptance

section "full 100k acceptance x${FULL_RUNS}"
for i in $(seq 1 "${FULL_RUNS}"); do
  echo "--- full acceptance run ${i}/${FULL_RUNS} ---"
  "${RUNTIME}/sae-acceptance-final" \
    --associations 20000 \
    --attacks 100000 \
    --workers 32 \
    --events-per-worker 250 \
    --outdir validation/runs \
    --cpuprofile "${RUNTIME}/sae-cpu-run${i}.prof" \
    --trace-out "${RUNTIME}/sae-trace-run${i}.out" \
    >"${LOG_DIR}/acceptance-${i}.stdout" \
    2>"${LOG_DIR}/acceptance-${i}.stderr"
  tail -1 "${LOG_DIR}/acceptance-${i}.stdout"
  grep -E '^\[|serial=|cold ops|total=' "${LOG_DIR}/acceptance-${i}.stderr" | tail -6 || true
done

section "race-instrumented acceptance sampling (20k attacks)"
"${RUNTIME}/sae-acceptance-race" \
  --associations 500 \
  --attacks 20000 \
  --workers 32 \
  --events-per-worker 100 \
  --baseline-rate "${RACE_BASELINE_RATE}" \
  --outdir "${RUNTIME}/race-runs-final" \
  >"${LOG_DIR}/race-acceptance.stdout" \
  2>"${LOG_DIR}/race-acceptance.stderr"
if grep -q 'DATA RACE' "${LOG_DIR}/race-acceptance.stderr"; then
  echo "DATA RACE detected in race acceptance" >&2
  exit 1
fi
tail -1 "${LOG_DIR}/race-acceptance.stdout"
grep -E '^\[|total=' "${LOG_DIR}/race-acceptance.stderr" | tail -4 || true

section "ALL VALIDATION STEPS PASSED"
echo "Latest report: validation/runs/latest-acceptance.json"
echo "Traces:        validation/runs/trace-*.jsonl and ${RUNTIME}/sae-trace-run*.out"
echo "Profiles:      ${RUNTIME}/*.prof"
echo "Logs:          ${LOG_DIR}/"
