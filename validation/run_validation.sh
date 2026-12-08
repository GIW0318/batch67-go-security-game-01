#!/usr/bin/env bash
# End-to-end verification for the workshop subscription warden.
# Runs the official contract tests (repeated + race), the goal-1/goal-2
# acceptance harness (normal + race), a 64-item commit benchmark and a heavy
# stress/profile run. All caches and artifacts stay under .runtime/.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

export GOCACHE="${GOCACHE:-$ROOT/.runtime/gocache}"
export GOTMPDIR="${GOTMPDIR:-$ROOT/.runtime/tmp}"
export GOMODCACHE="${GOMODCACHE:-$ROOT/.runtime/gomodcache}"
mkdir -p "$GOCACHE" "$GOTMPDIR" "$GOMODCACHE" "$ROOT/.runtime/bin" "$ROOT/.runtime/runs" "$ROOT/.runtime/logs"

LOG="$ROOT/.runtime/logs/validation-$(date +%Y%m%d-%H%M%S).log"
exec > >(tee "$LOG") 2>&1
echo "== validation started $(date -Is) =="
echo "go: $(go version)"
echo "GOCACHE=$GOCACHE"

step() { echo; echo "######## $* ########"; }

step "1/9 gofmt"
unformatted="$(gofmt -l workshop_subscription_warden.go tests validation || true)"
if [ -n "$unformatted" ]; then
  echo "gofmt unformatted files:"; echo "$unformatted"; exit 1
fi
echo "gofmt clean"

step "2/9 go vet"
go vet ./...

step "3/9 official + extra contract tests (count=1)"
go test ./... -count=1

step "4/9 contract tests repeated x20 (order/idempotency flake check)"
go test ./tests/... -count=20

step "5/9 race detector on all packages"
go test -race ./... -count=1

step "6/9 race detector on contract suite x3 (concurrency interleavings)"
go test -race ./tests/... -count=3

step "7/9 build acceptance harness"
go build -o .runtime/bin/acceptance ./validation/workshop_acceptance
go build -race -o .runtime/bin/acceptance-race ./validation/workshop_acceptance

step "8/9 acceptance gates (goal1 >=90%/0-overrun, goal2 64x<200ms/0-partial, chaos, edges, naive repro)"
.runtime/bin/acceptance \
  -rounds 300 -sweep-trials 3000 -workers 16 -chaos-ops 30000 \
  -report .runtime/runs/accept-final.json \
  -cpuprofile .runtime/runs/accept-final.cpu.prof \
  -trace .runtime/runs/accept-final.trace.out

echo "-- race-instrumented acceptance (reduced load) --"
.runtime/bin/acceptance-race \
  -rounds 60 -sweep-trials 400 -workers 8 -chaos-ops 8000 \
  -report .runtime/runs/accept-race.json

step "9/9 benchmark + heavy stress with sampling"
go test ./tests/ -run '^$' -bench 'BenchmarkWorkshopCommit64' -benchtime=500ms \
  -cpuprofile .runtime/runs/bench-commit.cpu.prof -count=1 \
  | tee .runtime/logs/bench-commit.log

.runtime/bin/acceptance \
  -rounds 2000 -sweep-trials 20000 -workers 32 -chaos-ops 200000 \
  -report .runtime/runs/accept-heavy.json \
  -cpuprofile .runtime/runs/accept-heavy.cpu.prof \
  -trace .runtime/runs/accept-heavy.trace.out

echo; echo "== pprof top: benchmark Commit64 =="
go tool pprof -top -nodecount=20 .runtime/runs/bench-commit.cpu.prof || true
echo; echo "== pprof top: heavy acceptance =="
go tool pprof -top -nodecount=25 .runtime/runs/accept-heavy.cpu.prof || true

echo; echo "== report flags =="
grep -H '"passed"' .runtime/runs/accept-final.json .runtime/runs/accept-race.json .runtime/runs/accept-heavy.json

echo; echo "== validation finished $(date -Is); log: $LOG =="
echo "VALIDATION_SCRIPT_DONE"
