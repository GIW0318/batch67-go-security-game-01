#!/usr/bin/env bash
# End-to-end verification for the OpenRedirectChainGate task.
# Repeatedly runs unit tests, race detector, benchmarks, fuzzing,
# WHATWG differential sampling and the load/audit harness, saving every
# log and machine-readable report under artifacts/verify/.
set -u
set -o pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$ROOT"

export GOCACHE="${GOCACHE:-/tmp/gocache-uid74319}"
export GOPATH="${GOPATH:-/tmp/gopath-uid74319}"
mkdir -p "$GOCACHE" "$GOPATH"

OUT="artifacts/verify"
LOG="$OUT/logs"
mkdir -p "$LOG"

STEPS_FILE="$LOG/step-status.txt"
: > "$STEPS_FILE"
FAILURES=0

run_step() {
  local name="$1"; shift
  local logfile="$LOG/${name}.log"
  echo "==> [$name] $*"
  local start end code
  start=$(date +%s)
  "$@" >"$logfile" 2>&1
  code=$?
  end=$(date +%s)
  printf '%-28s exit=%d %ss log=%s\n' "$name" "$code" "$((end-start))" "$logfile" | tee -a "$STEPS_FILE"
  if [ "$code" -ne 0 ]; then
    FAILURES=$((FAILURES+1))
    echo "    !! step $name failed (tail of log):"
    tail -n 25 "$logfile" | sed 's/^/       /'
  fi
  return 0
}

run_step gofmt gofmt -l .
if [ -s "$LOG/gofmt.log" ]; then
  echo "gofmt reported unformatted files:"; cat "$LOG/gofmt.log"; FAILURES=$((FAILURES+1))
fi
run_step vet go vet ./...

run_step unit go test ./... -count=1
run_step race go test -race ./... -count=1
if grep -q "WARNING: DATA RACE" "$LOG/race.log" 2>/dev/null; then
  echo "DATA RACE detected in race.log"; FAILURES=$((FAILURES+1))
fi

run_step latency-test go test ./verify/ -run '^TestChainLatencyBudget$' -count=1 -v
run_step bench go test ./verify/ -run '^$' -bench 'BenchmarkEvaluate|BenchmarkNormalize' -benchtime=1s -count=1
run_step fuzz go test ./verify/ -run '^$' -fuzz=FuzzNormalizeTarget -fuzztime=30s

run_step oracle-gen-1 node verify/oracle/gen_corpus.mjs "$OUT/oracle-corpus.jsonl" 20000 20261209
run_step oracle-diff-1 go run ./cmd/oraclediff -corpus "$OUT/oracle-corpus.jsonl" -out "$OUT/oracle-diff-report.json"
run_step oracle-gen-2 node verify/oracle/gen_corpus.mjs "$OUT/oracle-corpus-seed777.jsonl" 30000 777
run_step oracle-diff-2 go run ./cmd/oraclediff -corpus "$OUT/oracle-corpus-seed777.jsonl" -out "$OUT/oracle-diff-report-seed777.json"
run_step oracle-gen-3 node verify/oracle/gen_corpus.mjs "$OUT/oracle-corpus-seed999.jsonl" 30000 999
run_step oracle-diff-3 go run ./cmd/oraclediff -corpus "$OUT/oracle-corpus-seed999.jsonl" -out "$OUT/oracle-diff-report-seed999.json"

run_step audit go run ./cmd/audit \
  -out "$OUT/audit-report.json" -cases "$OUT/audit-cases.jsonl" \
  -chains 60000 -workers 16 -latency-samples 5000 \
  -cpuprofile "$OUT/cpu.prof" -memprofile "$OUT/mem.prof" -trace "$OUT/trace.out"

run_step audit-race go run -race ./cmd/audit \
  -out "$OUT/audit-report-race.json" -cases "$OUT/audit-cases-race.jsonl" \
  -chains 20000 -workers 8 -latency-samples 1000 -race-clean
if grep -q "WARNING: DATA RACE" "$LOG/audit-race.log" 2>/dev/null; then
  echo "DATA RACE detected in audit-race.log"; FAILURES=$((FAILURES+1))
fi

run_step gctrace env GODEBUG=gctrace=1 go run ./cmd/audit \
  -out /tmp/audit-gc-report.json -cases /tmp/audit-gc-cases.jsonl \
  -chains 10000 -workers 8 -latency-samples 1000

run_step pprof-top go tool pprof -top -nodecount=20 "$OUT/cpu.prof"

TRACE_PORT=16093
( go tool trace -http=127.0.0.1:${TRACE_PORT} "$OUT/trace.out" >"$LOG/trace-server.log" 2>&1 & )
TRACE_OK=0
for i in $(seq 1 10); do
  code=$(curl --noproxy '*' -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:${TRACE_PORT}/" 2>/dev/null || true)
  if [ "$code" = "200" ]; then TRACE_OK=1; break; fi
  sleep 0.5
done
pkill -f "go tool trace -http=127.0.0.1:${TRACE_PORT}" 2>/dev/null || true
if [ "$TRACE_OK" = "1" ]; then
  echo "trace viewer HTTP 200: $OUT/trace.out" | tee "$LOG/trace-check.log"
else
  echo "trace viewer did not serve" | tee "$LOG/trace-check.log"
  FAILURES=$((FAILURES+1))
fi

{
  echo "Verification summary ($(date '+%Y-%m-%d %H:%M:%S %Z'))"
  echo "=================================================="
  echo "Step status:"
  cat "$STEPS_FILE"
  echo ""
  echo "Audit report headline:"
  python3 - "$OUT/audit-report.json" <<'PY'
import json, sys
r = json.load(open(sys.argv[1]))
h = r["hopTotals"]
print(f"  hop corpus denied={h['deniedProbes']} caught={h['caught']} leaks={h['leaks']} "
      f"legal={h['legalProbes']} falseRejects={h['legalFalseRejects']} reasonMismatch={h['reasonMismatches']}")
print(f"  chain corpus passed={sum(1 for c in r['chainResults'] if c['pass'])}/{len(r['chainResults'])}")
n = r["naiveRepro"]
print(f"  naive reproduction: hopLeaks={n['hopCorpusLeaks']} firstHopOnlyChainLeaks={n['chainFirstHopOnlyLeaks']} "
    f"generationMixLeak={n['generationMixLeak']} vs fixedGateLeaks={n['fixedGateLeaks']}")
l = r["latency"]
print(f"  latency n={l['samples']} p50={l['p50Us']:.2f}us p99={l['p99Us']:.2f}us ({l['p99Ms']:.4f}ms) max={l['maxUs']:.2f}us budget={l['budgetMs']:.0f}ms pass={l['pass']}")
ld = r["load"]
print(f"  load chains={ld['totalChains']} workers={ld['workers']} throughput={ld['chainsPerSec']:.0f} chains/s "
      f"violations={ld['violations']} errors={ld['unexpectedErrors']} panics={ld['panics']} maxHop={ld['maxHopCount']}")
s = r["stability"]
print(f"  stability goroutines {s['goroutinesBefore']}->{s['goroutinesAfter']} "
      f"heapAlloc {s['heapAllocBeforeBytes']}->{s['heapAllocAfterBytes']} GC={s['numGc']}")
print(f"  thresholds: {json.dumps(r['thresholds'])}")
print(f"  AUDIT PASS={r['pass']}")
PY
  echo ""
  for f in "$OUT"/oracle-diff-report*.json; do
    python3 - "$f" <<'PY'
import json, sys, os
r = json.load(open(sys.argv[1]))
print(f"  oracle diff {os.path.basename(sys.argv[1])}: total={r['total']} bothAllow={r['bothAllow']} bothDeny={r['bothDeny']} "
      f"policyStrict={r['policyStrictDeny']} policyEmpty={r['policyEmptyDeny']} "
      f"leaks={r['leakViolations']} falseReject={r['unexpectedFalseRejects']} tripleMismatch={r['tripleMismatches']} pass={r['pass']}")
PY
  done
} | tee "$OUT/SUMMARY.txt"

echo ""
if [ "$FAILURES" -ne 0 ]; then
  echo "VERIFICATION FAILED with $FAILURES step failure(s); see $LOG/"
  exit 1
fi
echo "VERIFICATION ALL STEPS PASSED; summary at $OUT/SUMMARY.txt"
