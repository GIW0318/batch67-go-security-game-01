#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

export GOCACHE="${GOCACHE:-/tmp/uid74302-gocache}"
export GOTMPDIR="${GOTMPDIR:-/tmp}"
mkdir -p "$GOCACHE" "$GOTMPDIR" artifacts/acceptance

OUT="artifacts/acceptance"
{
  echo "generated_at=$(date -Iseconds)"
  go version
  echo "nproc=$(nproc)"
  echo "GOCACHE=$GOCACHE"
  echo "GOTMPDIR=$GOTMPDIR"
} > "$OUT/environment.txt"

echo "[1/9] formatting"
gofmt -l macos_tcc_consent_gate.go tests/acceptance/acceptance_test.go tests/test_macos_tcc_consent_gate_test.go > "$OUT/gofmt.txt"
if [ -s "$OUT/gofmt.txt" ]; then
  cat "$OUT/gofmt.txt"
  exit 1
fi

echo "[2/9] vet and all unit tests"
go vet ./... 2>&1 | tee "$OUT/vet.log"
go test ./... -count=1 -v 2>&1 | tee "$OUT/unit.log"

echo "[3/9] five deterministic rounds of 100,000 mixed accesses"
go test ./tests/acceptance -run '^TestAcceptanceMixed100kZeroFalseAllow$' -count=5 -v 2>&1 | tee "$OUT/acceptance-count5.log"

echo "[4/9] 64-worker scan/budget/edge/stress tests under race"
go test ./tests/acceptance \
  -run 'TestAcceptance(ScanAtMostOneRecordUnder64Workers|PendingBudgetHoldsUnder64Concurrent|BoundaryAndDuplicateEdges|LongMixedStress64)$' \
  -race -count=1 -v 2>&1 | tee "$OUT/concurrency-race.log"

echo "[5/9] full race and 20 repeated runs"
go test ./... -race -count=1 2>&1 | tee "$OUT/race.log"
go test ./... -count=20 2>&1 | tee "$OUT/repeat-count20.log"

echo "[6/9] long 64x2000 mixed stress under race"
GSB_TCC_STRESS_LONG=1 \
  go test ./tests/acceptance -run '^TestAcceptanceLongMixedStress64$' -race -count=1 -v 2>&1 \
  | tee "$OUT/stress-long-race.log"

echo "[7/9] direct-key benchmark, three samples"
go test ./tests/acceptance -run '^$' \
  -bench '^BenchmarkAcceptanceDirectKeyLookup4096$' \
  -benchtime=100000x -count=3 -benchmem 2>&1 | tee "$OUT/bench.log"

echo "[8/9] trace, CPU/memory profiles and coverage"
go test ./tests/acceptance -run '^TestAcceptanceMixed100kZeroFalseAllow$' -count=1 \
  -coverpkg=gsb/batch67-go-safety-sys-02 \
  -trace "$OUT/trace.out" \
  -cpuprofile "$OUT/cpu.pprof" \
  -memprofile "$OUT/mem.pprof" \
  -coverprofile "$OUT/cover.out" 2>&1 | tee "$OUT/profile-run.log"
go tool cover -func "$OUT/cover.out" | tee "$OUT/cover-func.txt"
go tool pprof -top -nodecount=25 "$OUT/cpu.pprof" > "$OUT/cpu-top.txt" 2>&1 || true
go tool pprof -list='Request' "$OUT/cpu.pprof" > "$OUT/cpu-request-list.txt" 2>&1 || true
go tool pprof -top -nodecount=25 "$OUT/mem.pprof" > "$OUT/mem-top.txt" 2>&1 || true

echo "[9/9] go tool trace HTTP smoke"
set +e
timeout 5s go tool trace -http=127.0.0.1:18099 "$OUT/trace.out" > "$OUT/trace-server.log" 2>&1 &
trace_pid=$!
sleep 1
trace_http=$(curl -sS -o /dev/null -w '%{http_code}' http://127.0.0.1:18099/ 2>/dev/null || echo 000)
kill "$trace_pid" 2>/dev/null || true
wait "$trace_pid" 2>/dev/null || true
set -e
echo "trace_http=$trace_http" | tee "$OUT/trace-smoke.txt"

echo "Acceptance artifacts are in $OUT"
