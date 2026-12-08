#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

export GOCACHE="${GOCACHE:-$ROOT/.gocache}"
export GOTMPDIR="${GOTMPDIR:-$ROOT/.gotmp}"
export GOPATH="${GOPATH:-$ROOT/.gopath}"
mkdir -p "$GOCACHE" "$GOTMPDIR" "$GOPATH" artifacts/uid74270-runs

STAMP="$(date +%Y%m%d-%H%M%S)"
LOG="artifacts/uid74270-runs/pipeline-$STAMP.log"
exec > >(tee "$LOG") 2>&1

echo "===== uid74270 acceptance pipeline ====="
date '+%F %T %z'
go version
echo "GOCACHE=$GOCACHE"
echo "GOTMPDIR=$GOTMPDIR"
echo "GOMAXPROCS=$(nproc 2>/dev/null || echo unknown)"

echo "===== gofmt check ====="
UNFORMATTED="$(gofmt -l pace_document_channel.go tests .verify/acceptance)"
if [[ -n "$UNFORMATTED" ]]; then
  echo "$UNFORMATTED"
  echo "STAGE_FAIL gofmt"
  exit 1
fi
echo "STAGE_OK gofmt clean"

echo "===== go vet ./... ====="
go vet ./...
echo "STAGE_OK go vet ./..."

echo "===== official tests repeated ====="
go test -count=20 ./...
echo "STAGE_OK go test -count=20 ./..."

echo "===== official tests race ====="
go test -race -count=2 ./...
echo "STAGE_OK go test -race -count=2 ./..."

echo "===== official tests shuffled ====="
go test -shuffle=on -count=10 ./...
echo "STAGE_OK go test -shuffle=on -count=10 ./..."

echo "===== build acceptance harness ====="
go build -o .verify/acceptance/acceptance ./.verify/acceptance
echo "STAGE_OK build acceptance"

echo "===== full acceptance (targets + perf + boundaries + repro + soak) ====="
ACCEPT_DURATION="${ACCEPT_DURATION:-6s}"
SAMPLES="${SAMPLES:-20000}"
WORKERS="${WORKERS:-12}"
RACE_SOAK_DURATION="${RACE_SOAK_DURATION:-12s}"
LONG_SOAK_DURATION="${LONG_SOAK_DURATION:-30s}"
export ACCEPT_DURATION SAMPLES WORKERS RACE_SOAK_DURATION LONG_SOAK_DURATION
./.verify/acceptance/acceptance --mode=all --duration="$ACCEPT_DURATION" --samples="$SAMPLES" --workers="$WORKERS" --artifacts=artifacts
cp artifacts/uid74270-acceptance-report.json "artifacts/uid74270-runs/acceptance-full-$STAMP.json"
echo "STAGE_OK acceptance all"

echo "===== deterministic trace ====="
./.verify/acceptance/acceptance --mode=trace --artifacts=artifacts
echo "STAGE_OK trace"

echo "===== race concurrent soak ====="
go build -race -o .verify/acceptance/acceptance-race ./.verify/acceptance
./.verify/acceptance/acceptance-race --mode=soak --duration="$RACE_SOAK_DURATION" --workers="$WORKERS" --artifacts=artifacts
cp artifacts/uid74270-acceptance-report.json "artifacts/uid74270-runs/acceptance-race-soak-$STAMP.json"
echo "STAGE_OK race soak"

echo "===== CPU profile top ====="
go tool pprof -top -nodecount=20 artifacts/uid74270-seal-cpu.prof > "artifacts/uid74270-runs/cpu-top-$STAMP.txt"
cat "artifacts/uid74270-runs/cpu-top-$STAMP.txt"

if [[ "${LONG_SOAK:-0}" == "1" ]]; then
  echo "===== long soak ${LONG_SOAK_DURATION:-30s} ====="
  ./.verify/acceptance/acceptance --mode=soak --duration="$LONG_SOAK_DURATION" --workers="$WORKERS" --artifacts=artifacts
  cp artifacts/uid74270-acceptance-report.json "artifacts/uid74270-runs/acceptance-long-soak-$STAMP.json"
  echo "STAGE_OK long soak"
fi

echo "===== DONE $(date '+%F %T %z') LOG=$LOG ====="
echo "VERIFICATION-ALL-STAGES-PASSED"
