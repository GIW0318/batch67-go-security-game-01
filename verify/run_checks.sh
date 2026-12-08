#!/usr/bin/env bash
# Repeatable terminal verification for batch67-go-game-render-10.
# Runs the official contract suite (repeated + race) and the independent
# acceptance/repro/stress/bench harness in ./verify. Logs land in
# artifacts/verify/. Override GOCACHE if your environment already has one.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="$ROOT/artifacts/verify"
mkdir -p "$OUT"
export GOCACHE="${GOCACHE:-/tmp/gocache-uid74356}"
export GOTMPDIR="${GOTMPDIR:-/tmp}"
mkdir -p "$GOCACHE" "$GOTMPDIR"
cd "$ROOT"

log() { echo "[$(date +%H:%M:%S)] $*"; }

log "toolchain: $(go version)"
{
  echo "generated_at=$(date -Iseconds)"
  go version
  echo "nproc=$(nproc)"
  echo "GOCACHE=$GOCACHE"
} > "$OUT/environment.txt"

log "[1/8] gofmt check (root + verify)"
unformatted="$(gofmt -l refraction_depth_guard.go verify/*.go)"
if [ -n "$unformatted" ]; then
  echo "$unformatted" | tee "$OUT/gofmt.txt"
  echo "gofmt reported unformatted files" >&2
  exit 1
fi
: > "$OUT/gofmt.txt"

log "[2/8] go vet"
go vet ./... 2>&1 | tee "$OUT/vet-root.log"
( cd verify && go vet ./... ) 2>&1 | tee "$OUT/vet-verify.log"

log "[3/8] official suite, single run"
go test ./... -count=1 -v 2>&1 | tee "$OUT/official-count1.log" | grep -E "^(--- (PASS|FAIL)|PASS|FAIL|ok)"

log "[4/8] official suite x20"
go test ./... -count=20 2>&1 | tee "$OUT/official-count20.log"

log "[5/8] official suite under race"
go test -race ./... -count=1 2>&1 | tee "$OUT/official-race.log"

log "[6/8] harness unit/contract tests (normal + race)"
( cd verify && go test ./... -count=1 -v ) 2>&1 | tee "$OUT/verify-test.log" | grep -E "^(--- (PASS|FAIL)|PASS|FAIL|ok)"
( cd verify && go test -race ./... -count=1 ) 2>&1 | tee "$OUT/verify-race.log"

log "[7/8] acceptance + before/after repro + stress + bench"
( cd verify && go run . acceptance --out "$OUT" ) 2>&1 | tee "$OUT/acceptance-console.txt"
( cd verify && go run . repro --out "$OUT" ) 2>&1 | tee "$OUT/repro-console.txt"
( cd verify && go run . stress --workers "${STRESS_WORKERS:-32}" --iters "${STRESS_ITERS:-800}" --out "$OUT" ) 2>&1 | tee "$OUT/stress-console.txt"
( cd verify && go run . bench ) 2>&1 | tee "$OUT/bench-console.txt"

log "[8/8] benchmark with CPU profile"
( cd verify && go test -run '^$' -bench 'BenchmarkRefractFrame' -benchtime=2s -cpuprofile "$OUT/cpu.prof" -count=1 . ) 2>&1 | tee "$OUT/bench-profile.log"
go tool pprof -top -nodecount=20 "$OUT/cpu.prof" > "$OUT/pprof-top.txt" 2>&1 || true

log "ALL CHECKS COMPLETE. Evidence in $OUT"
