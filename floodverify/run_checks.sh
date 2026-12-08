#!/usr/bin/env bash
# Reproducible terminal verification for mac_learning_flood_gate.
# Usage: bash floodverify/run_checks.sh [full|fast]
set -u
cd "$(dirname "$0")/.."
export GOCACHE="${GOCACHE:-$PWD/.buildcache}"
export GOTMPDIR="${GOTMPDIR:-$PWD/.tmp}"
mkdir -p "$GOCACHE" "$GOTMPDIR" artifacts
MODE="${1:-full}"
LOG=artifacts/run-checks-$(date +%Y%m%d-%H%M%S).log
exec > >(tee "$LOG") 2>&1
echo "== go version =="; go version
echo "== gofmt =="; test -z "$(gofmt -l .)" && echo "gofmt clean"
echo "== go vet =="; go vet ./...
echo "== original contract tests (race, count=3) =="
go test -race ./tests/ -count=3
echo "== full module tests incl. verification suite =="
go test ./... -count=1
echo "== race on everything =="
go test -race ./... -count=1
echo "== reproduction A/B =="
go run ./floodverify repro
echo "== edge matrix =="
go run ./floodverify edge
if [ "$MODE" = "full" ]; then
  echo "== full acceptance labs =="
  go run ./floodverify accept
  echo "== 20s concurrent stress =="
  go run ./floodverify stress 20s
  echo "== race 12s stress =="
  go run -race ./floodverify stress 12s
  echo "== profile =="
  go run ./floodverify profile
  echo "== benchmark cpu sample =="
  go test -run='^$' -bench=BenchmarkProcessFrameChurn -benchtime=200000x \
    -cpuprofile=artifacts/cpu-bench.prof ./floodverify
  go tool pprof -top -nodecount=15 artifacts/cpu-bench.prof | head -30
fi
echo "ALL CHECKS DONE; log: $LOG"
