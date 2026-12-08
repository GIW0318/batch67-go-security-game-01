#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

export GOCACHE="${GOCACHE:-/tmp/gsb-gocache}"
export GOPATH="${GOPATH:-/tmp/gsb-gopath}"
mkdir -p "$GOCACHE" "$GOPATH" artifacts

echo "[1/4] go test ./..."
go test ./... -count=1

echo "[2/4] repeated tests and race detector"
go test ./... -count=20
go test -race ./... -count=1

echo "[3/4] build load tester"
go build -o /tmp/srp-loadtest ./cmd/srp-loadtest

TOTAL="${TOTAL:-50000}"
ACCOUNTS="${ACCOUNTS:-500}"
WORKERS="${WORKERS:-96}"
RATE_PER_ACCOUNT="${RATE_PER_ACCOUNT:-120}"
GROUP="${GROUP:-rfc3526-2048}"

echo "[4/4] mixed load: total=$TOTAL accounts=$ACCOUNTS workers=$WORKERS rate=$RATE_PER_ACCOUNT/min group=$GROUP"
/tmp/srp-loadtest \
  --total "$TOTAL" \
  --accounts "$ACCOUNTS" \
  --workers "$WORKERS" \
  --group "$GROUP" \
  --rate-per-account "$RATE_PER_ACCOUNT" \
  --report "artifacts/load-${TOTAL}-acceptance.json" \
  --cpu-profile "artifacts/cpu-${TOTAL}-acceptance.pprof" \
  --mem-profile "artifacts/heap-${TOTAL}-acceptance.pprof" \
  --trace "artifacts/trace-${TOTAL}-acceptance.trace"

echo "ACCEPTANCE_SCRIPT_OK"
