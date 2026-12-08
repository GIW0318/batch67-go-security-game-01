#!/usr/bin/env bash
# Reproduce the ladder-climb arbiter acceptance verification.
# Runs the shipped unit tests, the race-enabled suite and the sampling /
# stress / trace harness. A writable Go cache is selected because the default
# relay HOME cache may be mounted read-only.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

export GOCACHE="${GOCACHE:-/tmp/ladder-gocache}"
export GOPATH="${GOPATH:-/tmp/ladder-gopath}"
mkdir -p "$GOCACHE" "$GOPATH" artifacts/verify

echo "== [1/4] gofmt / vet =="
test -z "$(gofmt -l .)"
go vet ./...

echo "== [2/4] shipped tests: go test ./... =="
go test ./... -count=1

echo "== [3/4] race detector: go test -race ./... =="
go test -race ./... -count=1

echo "== [4/4] acceptance harness (sampling + trace + contention + stress) =="
TRACE="${TRACE:-artifacts/ladder_trace.jsonl}"
go run ./verify -mode=all -trace="$TRACE" -workers "${WORKERS:-32}" -iters "${ITERS:-2000}"

if [[ "${LONG_STRESS:-0}" == "1" ]]; then
  echo "== long race stress (20s, 48 workers) =="
  go run -race ./verify -mode=stress -workers 48 -seconds "${STRESS_SECONDS:-20}"
fi

echo "VERIFY.SH OK — trace: $TRACE"
